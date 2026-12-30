package home

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// group is a row being made: its things, the cases in it and what tied them.
type group struct {
	things []*Thing
	cases  []*Thing
	nodes  []*Thing
	tied   map[string]bool
}

func (g *group) take(t *Thing, by string) {
	g.things = append(g.things, t)
	if t.Kind == Case {
		g.cases = append(g.cases, t)
	}
	if by != "" {
		if g.tied == nil {
			g.tied = map[string]bool{}
		}
		g.tied[by] = true
	}
}

// better orders two cases, the one whose row a thing goes to first: the
// more severe, then the older.
func better(a, b *Thing) int {
	return cmp.Or(cmp.Compare(a.Priority, b.Priority), a.Began.Compare(b.Began), cmp.Compare(a.Number, b.Number))
}

// lead is a group's case, the most severe and then the oldest; nil for none.
func (g *group) lead() *Thing {
	if len(g.cases) == 0 {
		return nil
	}
	return slices.MinFunc(g.cases, better)
}

// firstOf orders two rows that both fit a thing: the more severe case
// first, one with a case before one without, then the older.
func firstOf(a, b *group) int {
	la, lb := a.lead(), b.lead()
	switch {
	case la != nil && lb != nil:
		if c := better(la, lb); c != 0 {
			return c
		}
	case la != nil:
		return -1
	case lb != nil:
		return 1
	}
	fa, fb := first(a.things), first(b.things)
	return byAge(fa, fb)
}

func byAge(a, b *Thing) int {
	return cmp.Or(a.Began.Compare(b.Began), strings.Compare(a.ID, b.ID))
}

func first(things []*Thing) *Thing { return slices.MinFunc(things, byAge) }

// tie puts each thing into one group, by the first rule that fits it: the
// same node, the same case, the same workload, the same event. What each
// rule goes by is worked out before anything joins by it, so that what
// joined pulls in nothing more and the order of the things does not count.
func tie(in []Thing) []*group {
	things := make([]*Thing, 0, len(in))
	seen := make(map[string]bool, len(in))
	for i := range in {
		if t := &in[i]; !seen[t.ID] {
			seen[t.ID] = true
			things = append(things, t)
		}
	}
	slices.SortFunc(things, byAge)

	groups, left := byNode(things)

	// The same case: every other open case starts a row.
	ofCase := map[int]*group{}
	caseOf := map[int]*Thing{}
	for _, g := range groups {
		for _, c := range g.cases {
			ofCase[c.Number], caseOf[c.Number] = g, c
		}
	}
	rest := left[:0:0]
	for _, t := range left {
		if t.Kind != Case {
			rest = append(rest, t)
			continue
		}
		g := &group{}
		g.take(t, "")
		groups = append(groups, g)
		ofCase[t.Number], caseOf[t.Number] = g, t
	}
	left, rest = rest, nil
	held := map[*group][]*Thing{}
	for _, t := range left {
		var best *Thing
		for _, c := range t.Cases {
			if x := caseOf[c.Number]; x != nil && (best == nil || better(x, best) < 0) {
				best = x
			}
		}
		if best == nil {
			rest = append(rest, t)
			continue
		}
		g := ofCase[best.Number]
		g.take(t, "case")
		if t.Kind == Proposal || t.Kind == Request {
			held[g] = append(held[g], t)
		}
	}

	// The same workload: first the rows whose case, or a change for that
	// case, is about it; then whatever is left, with each other.
	left, rest = rest, nil
	anchors := map[string][]*group{}
	for _, g := range groups {
		for _, t := range slices.Concat(g.cases, held[g]) {
			for _, k := range about(t) {
				if !slices.Contains(anchors[k], g) {
					anchors[k] = append(anchors[k], g)
				}
			}
		}
	}
	for _, t := range left {
		var fit []*group
		for _, k := range about(t) {
			fit = append(fit, anchors[k]...)
		}
		if len(fit) == 0 {
			rest = append(rest, t)
			continue
		}
		slices.MinFunc(fit, firstOfCase).take(t, "workload")
	}
	groups = append(groups, byWorkload(rest)...)

	return byEvent(groups)
}

// firstOfCase orders rows by their cases alone, which do not change as
// things join.
func firstOfCase(a, b *group) int { return better(a.lead(), b.lead()) }

// byNode makes a row of the nodes of a cluster that went down together, of
// what was found on them, and of the case about each. The things come the
// oldest first.
func byNode(things []*Thing) (groups []*group, left []*Thing) {
	type down struct {
		t   *Thing
		row int
	}
	var nodes []*down
	ofNode := map[string]*down{}
	type start struct {
		row int
		at  time.Time
	}
	open := map[string]start{}
	rows := 0
	for _, t := range things {
		if t.Kind != Alert || !t.Down || t.Node == "" || ofNode[nodeKey(t.Cluster, t.Node)] != nil {
			continue
		}
		s, ok := open[t.Cluster]
		if !ok || t.Began.Sub(s.at) > NodesTogether {
			s = start{rows, t.Began}
			open[t.Cluster] = s
			rows++
		}
		n := &down{t, s.row}
		nodes = append(nodes, n)
		ofNode[nodeKey(t.Cluster, t.Node)] = n
	}
	if len(nodes) == 0 {
		return nil, things
	}

	// The case about each node: one that names it, or that holds its alert.
	// Where there are several, the most severe and then the oldest; the
	// others stay rows of their own. One case about nodes of two rows makes
	// them one.
	byNumber := map[int]*Thing{}
	aboutNode := map[string][]*Thing{}
	for _, t := range things {
		if t.Kind != Case {
			continue
		}
		byNumber[t.Number] = t
		for _, o := range t.Objects {
			if strings.EqualFold(o.Kind, "Node") {
				k := nodeKey(t.Cluster, o.Name)
				aboutNode[k] = append(aboutNode[k], t)
			}
		}
	}
	taken := map[*Thing]*down{}
	for _, n := range nodes {
		list := slices.Clone(aboutNode[nodeKey(n.t.Cluster, n.t.Node)])
		for _, c := range n.t.Cases {
			if x := byNumber[c.Number]; x != nil {
				list = append(list, x)
			}
		}
		if len(list) == 0 {
			continue
		}
		c := slices.MinFunc(list, better)
		if other := taken[c]; other != nil && other.row != n.row {
			from, to := max(other.row, n.row), min(other.row, n.row)
			for _, x := range nodes {
				if x.row == from {
					x.row = to
				}
			}
		} else if other == nil {
			taken[c] = n
		}
	}

	at := map[int]*group{}
	for _, n := range nodes {
		g := at[n.row]
		if g == nil {
			g = &group{}
			at[n.row] = g
			groups = append(groups, g)
		}
		g.nodes = append(g.nodes, n.t)
	}
	for _, t := range things {
		n := taken[t]
		if n == nil && t.Node != "" && (t.Kind == Alert || t.Kind == Anomaly || t.Kind == Warning) {
			n = ofNode[nodeKey(t.Cluster, t.Node)]
		}
		if n == nil {
			left = append(left, t)
			continue
		}
		at[n.row].take(t, "node")
	}
	return groups, left
}

func nodeKey(cluster, node string) string { return cluster + "|" + node }

// byWorkload makes the rows of what no case holds: things about the same
// workload share one, and a change shares it with each workload it changes.
func byWorkload(things []*Thing) []*group {
	parent := make([]int, len(things))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		if parent[i] != i {
			parent[i] = find(parent[i])
		}
		return parent[i]
	}
	holder := map[string]int{}
	for i, t := range things {
		for _, k := range about(t) {
			if j, ok := holder[k]; ok {
				a, b := find(i), find(j)
				parent[max(a, b)] = min(a, b)
			} else {
				holder[k] = i
			}
		}
	}
	var groups []*group
	at := map[int]*group{}
	for i, t := range things {
		root := find(i)
		g := at[root]
		if g == nil {
			g = &group{}
			at[root] = g
			groups = append(groups, g)
			g.take(t, "")
			continue
		}
		g.take(t, "workload")
	}
	return groups
}

// byEvent joins an anomaly that is still alone to the others of its event
// of the cluster: to the row that holds one, or to those that are alone
// too.
func byEvent(groups []*group) []*group {
	alone := func(g *group) string {
		if len(g.things) == 1 && g.things[0].Kind == Anomaly && g.things[0].Event != "" {
			return g.things[0].Cluster + "|" + g.things[0].Event
		}
		return ""
	}
	holds := map[string][]*group{}
	for _, g := range groups {
		if alone(g) != "" {
			continue
		}
		for _, t := range g.things {
			if t.Kind == Anomaly && t.Event != "" {
				k := t.Cluster + "|" + t.Event
				if !slices.Contains(holds[k], g) {
					holds[k] = append(holds[k], g)
				}
			}
		}
	}
	to := map[string]*group{}
	for k, list := range holds {
		to[k] = slices.MinFunc(list, firstOf)
	}
	out := groups[:0:0]
	for _, g := range groups {
		k := alone(g)
		if k == "" {
			out = append(out, g)
			continue
		}
		if x := to[k]; x != nil {
			x.take(g.things[0], "event")
			continue
		}
		to[k] = g
		out = append(out, g)
	}
	return out
}
