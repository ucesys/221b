package home

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Step is the one step that moves a problem for the person looking. The
// page words its moments of time, in the person's own time zone.
type Step struct {
	// Do is review, check, reply, take, decide, fix or open.
	Do string `json:"do"`
	// What is what a review is of: change (a proposed change), run, script,
	// command or console.
	What string `json:"what,omitempty"`
	// Kind, ID and Ref are the thing the button opens.
	Kind Kind   `json:"kind"`
	ID   string `json:"id"`
	Ref  string `json:"ref,omitempty"`
	// Why is said beside the button, with no moment in it.
	Why string `json:"why,omitempty"`
	// Since is since when it waits; Due when a reply or a fix (DueWhat) is
	// due, or was; OpensAt when 221B opens a case by itself.
	Since   *time.Time `json:"since,omitempty"`
	Due     *time.Time `json:"due,omitempty"`
	DueWhat string     `json:"dueWhat,omitempty"`
	OpensAt *time.Time `json:"opensAt,omitempty"`
	// Cases are those that Take it gives to the person, and Alerts what it
	// opens a case from first.
	Cases  []string `json:"cases,omitempty"`
	Alerts []any    `json:"alerts,omitempty"`
}

// problem makes a group's row.
func (g *group) problem(changes []Change, byObject map[string][]int, p Person, now, since time.Time) Problem {
	slices.SortFunc(g.things, byAge)
	slices.SortFunc(g.cases, better)
	lead := g.leading()
	oldest := g.things[0]
	r := Problem{Key: oldest.ID, LeadKey: lead.ID, Began: oldest.Began, New: oldest.Began.After(since), Lead: lead.Kind, Ref: lead.Ref, By: lead.By, Title: g.title(lead),
		Cluster: lead.Cluster, Env: lead.Env, Objects: g.objects(lead), Moments: []Moment{}}
	if r.Cluster == "" {
		for _, t := range g.things {
			if t.Cluster != "" {
				r.Cluster, r.Env = t.Cluster, t.Env
				break
			}
		}
	}
	for _, t := range g.things {
		r.things = append(r.things, t.ID)
		if s := severity(t); rank(s) > rank(r.Severity) {
			r.Severity = s
		}
		switch t.Kind {
		case Alert:
			r.Counts.Alerts++
		case Anomaly:
			r.Counts.Anomalies++
		case Warning:
			r.Counts.Warnings++
		case Proposal, Request:
			if len(g.cases) > 0 && t.Ref != "" {
				r.Holds = append(r.Holds, t.Ref)
			}
		}
		for _, c := range t.SameCause {
			if !slices.Contains(r.SameCause, c) {
				r.SameCause = append(r.SameCause, c)
			}
		}
	}
	for _, c := range g.cases {
		r.Cases = append(r.Cases, CaseRef{ID: c.Ref, Number: c.Number, Priority: c.Priority, Mine: c.Mine, Assignee: c.Assignee, Reporter: c.Reporter})
	}
	for _, n := range g.nodes {
		r.Pods += n.Pods
	}
	for _, by := range []string{"node", "case", "workload", "event"} {
		if g.tied[by] && len(g.things) > 1 {
			r.Tied = append(r.Tied, by)
		}
	}
	r.Next = g.next(now)
	mine := g.changes(changes, byObject)
	r.Counts.Changes = len(mine)
	r.Moments = g.moments(mine, r.Next != nil)
	r.Step = g.step(lead, p)
	return r
}

// leading is what a row is called by: its case; a node that is down; else
// the most severe of what started it, an alert before an opinion.
func (g *group) leading() *Thing {
	if c := g.lead(); c != nil {
		return c
	}
	if len(g.nodes) > 0 {
		return g.nodes[0]
	}
	order := map[Kind]int{Connection: 0, Alert: 1, Anomaly: 2, Warning: 3, Proposal: 4, Request: 5}
	var from []*Thing
	for _, t := range g.things {
		if starts(t) {
			from = append(from, t)
		}
	}
	return slices.MinFunc(from, func(a, b *Thing) int {
		return cmp.Or(cmp.Compare(rank(severity(b)), rank(severity(a))), cmp.Compare(order[a.Kind], order[b.Kind]), byAge(a, b))
	})
}

// nodeNames are the names of the nodes that are down, in the order of their
// numbers.
func (g *group) nodeNames() []string {
	var out []string
	for _, n := range g.nodes {
		out = append(out, n.Node)
	}
	slices.SortFunc(out, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
	})
	return out
}

func (g *group) title(lead *Thing) string {
	names := g.nodeNames()
	switch n := len(names); {
	case n > 3:
		return fmt.Sprintf("%s, %s and %d more nodes stopped reporting", names[0], names[1], n-2)
	case n == 3:
		return fmt.Sprintf("%s, %s and %s stopped reporting", names[0], names[1], names[2])
	case n == 2:
		return fmt.Sprintf("%s and %s stopped reporting", names[0], names[1])
	}
	return lead.Title
}

func (g *group) objects(lead *Thing) []Object {
	if len(g.nodes) > 0 {
		out := []Object{}
		for _, n := range g.nodeNames() {
			out = append(out, Object{Kind: "Node", Name: n})
		}
		return out
	}
	list := lead.Objects
	if len(lead.Workloads) > 0 && lead.Kind != Case {
		list = lead.Workloads
	}
	if len(list) == 0 && lead.Kind == Case {
		for _, t := range g.things {
			if t.Kind != Case && len(t.Workloads) > 0 {
				list = t.Workloads
				break
			}
		}
	}
	return append([]Object{}, list...)
}

// changes are the day's changes on the row's own objects: the nodes that
// are down, not every pod on them.
func (g *group) changes(all []Change, byObject map[string][]int) []Change {
	keys := map[string]bool{}
	add := func(t *Thing) {
		for _, k := range about(t) {
			keys[k] = true
		}
		if t.Kind == Request || t.Kind == Proposal {
			return
		}
		for _, o := range t.Objects {
			if k := strings.ToLower(o.Kind); o.Name != "" && k != "namespace" && k != "cluster" {
				keys[objectKey(t.Cluster, o)] = true
			}
		}
	}
	if len(g.nodes) > 0 {
		for _, t := range slices.Concat(g.nodes, g.cases) {
			add(t)
		}
	} else {
		for _, t := range g.things {
			add(t)
		}
	}
	var at []int
	for k := range keys {
		at = append(at, byObject[k]...)
	}
	slices.Sort(at)
	var out []Change
	for _, i := range slices.Compact(at) {
		out = append(out, all[i])
	}
	slices.SortStableFunc(out, func(a, b Change) int { return a.At.Compare(b.At) })
	return out
}

// next is what is expected of the row first: what an early warning
// predicts, or the case that 221B opens by itself.
func (g *group) next(now time.Time) *Expect {
	var out *Expect
	for _, t := range g.things {
		if t.Expect != nil && t.Expect.By.After(now) && (out == nil || t.Expect.By.Before(out.By)) {
			out = t.Expect
		}
	}
	if out != nil || len(g.cases) > 0 {
		return out
	}
	if t := g.opens(); t != nil && t.OpensAt.After(now) {
		text := "221B opens a case, if it still fires"
		if t.Down {
			text = "221B opens a case for " + t.Node + ", if it is still down"
		}
		return &Expect{By: t.OpensAt, Text: text}
	}
	return nil
}

// opens is the alert the safety net opens a case for first.
func (g *group) opens() *Thing {
	var out *Thing
	for _, t := range g.things {
		if !t.OpensAt.IsZero() && (out == nil || t.OpensAt.Before(out.OpensAt)) {
			out = t
		}
	}
	return out
}

// moments are at most six, what is expected counted: what began, and the
// changes on the same objects. The pods on a node that is down are one.
func (g *group) moments(changes []Change, next bool) []Moment {
	type moment struct {
		Moment
		weight int
	}
	var all []moment
	var pods []*Thing
	for _, t := range g.things {
		m := Moment{At: t.Began, Kind: string(t.Kind), Severity: t.Severity, Text: cmp.Or(t.Text, t.Title)}
		switch t.Kind {
		case Case:
			if t.Reporter == "" {
				continue
			}
			m.Kind, m.Severity, m.Text = "report", "", t.Reporter+" reports it"
		case Proposal, Request:
			continue
		case Alert:
			if len(g.nodes) > 0 && !slices.Contains(g.nodes, t) {
				pods = append(pods, t)
				continue
			}
		}
		w := rank(m.Severity)
		if m.Kind == "report" {
			w = 3
		}
		all = append(all, moment{m, w})
	}
	if len(pods) == 1 {
		t := pods[0]
		all = append(all, moment{Moment{At: t.Began, Kind: string(Alert), Severity: t.Severity, Text: cmp.Or(t.Text, t.Title)}, 1})
	} else if len(pods) > 1 {
		on := "it"
		if len(g.nodes) > 1 {
			on = "them"
		}
		sev := Low
		for _, t := range pods {
			if rank(t.Severity) > rank(sev) {
				sev = t.Severity
			}
		}
		all = append(all, moment{Moment{At: pods[0].Began, Kind: string(Alert), Severity: sev, Text: fmt.Sprintf("%d alerts of the pods on %s", len(pods), on)}, 3})
	}
	for _, c := range changes {
		all = append(all, moment{Moment{At: c.At, Kind: "change", Text: c.Text, Full: c.Full, Link: c.Link}, 2})
	}
	slices.SortStableFunc(all, func(a, b moment) int { return a.At.Compare(b.At) })
	room := maxMoments
	if next {
		room--
	}
	if len(all) > room {
		// What began it stays, then what weighs most, the newest first.
		rest := slices.Clone(all[1:])
		slices.SortStableFunc(rest, func(a, b moment) int { return cmp.Or(cmp.Compare(b.weight, a.weight), b.At.Compare(a.At)) })
		all = append(all[:1:1], rest[:room-1]...)
		slices.SortStableFunc(all, func(a, b moment) int { return a.At.Compare(b.At) })
	}
	out := make([]Moment, 0, len(all))
	for _, m := range all {
		out = append(out, m.Moment)
	}
	return out
}

// step is the first that fits of the design's table, and one the person may
// take.
func (g *group) step(lead *Thing, p Person) Step {
	at := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		return &t
	}
	open := Step{Do: "open", Kind: lead.Kind, ID: lead.ID, Ref: lead.Ref}
	if lead.Kind == Case {
		open.Due, open.DueWhat = at(lead.Due), lead.DueWhat
		switch {
		case lead.Mine:
			open.Why = "It is yours"
		case lead.Assignee != "":
			open.Why = lead.Assignee + " has it"
		default:
			open.Why = "Nobody has it"
		}
	}
	switch lead.Kind {
	case Alert:
		open.Why = "No case yet"
		if len(lead.Cases) > 0 {
			// A case the person has not on Home covers it. Which one is for
			// who may read the cases.
			open.Why = "A case covers it"
			if p.ReadsCases {
				open.Why = fmt.Sprintf("C-%d covers it", lead.Cases[0].Number)
			}
		} else if t := g.opens(); t != nil {
			open.OpensAt = at(t.OpensAt)
		}
	case Anomaly, Warning:
		open.Since = at(lead.Began)
		open.Why = "Waits for a decision"
		if lead.Says != "" {
			open.Why = "Wiggins says: " + lead.Says
		}
	case Connection:
		open.Why, open.Since = "It cannot be reached", at(lead.Began)
	}
	if !p.Writes {
		return open
	}
	// What waits for this person, a change for the row's case first.
	var waits *Thing
	for _, t := range g.things {
		if (t.Kind != Proposal && t.Kind != Request) || !t.Waits || t.Own {
			continue
		}
		if waits == nil || t.Kind == Proposal && waits.Kind != Proposal {
			waits = t
		}
	}
	if waits != nil {
		s := Step{Do: "review", What: waits.Does, Kind: waits.Kind, ID: waits.ID, Ref: waits.Ref, Why: "Waits for your approval", Since: at(waits.Began)}
		if waits.Kind == Proposal {
			s.What, s.Why = "change", waits.Ref+" waits for your approval"
		}
		return s
	}
	if lead.Kind == Connection {
		if p.SuperAdmin {
			open.Do = "check"
		}
		return open
	}
	if lead.Kind == Case {
		if lead.Mine && lead.Reporter != "" && !lead.Replied {
			open.Do, open.Why = "reply", "Nobody has replied"
			return open
		}
		if p.Cases {
			for _, c := range g.cases {
				if c.Assignee == "" && !c.Mine {
					open.Cases = append(open.Cases, c.Ref)
				}
			}
			if len(open.Cases) > 0 {
				open.Do, open.Why = "take", "Nobody has it"
				if lead.Mine || lead.Assignee != "" {
					// The row's first case has someone: the others have not.
					open.Why = "Nobody has " + andMore(open.Cases)
				}
				// A node down with others may have no case yet.
				open.Alerts = g.newCases()
				return open
			}
		}
		if lead.Mine && lead.Fix {
			open.Do, open.Why = "fix", "A fix is suggested"
		}
		return open
	}
	switch lead.Kind {
	case Alert:
		if !p.Cases {
			return open
		}
		if len(g.nodes) > 0 {
			open.Alerts = g.newCases()
		} else if len(lead.Cases) == 0 && lead.NewCase != nil {
			open.Alerts = []any{lead.NewCase}
		}
		if len(open.Alerts) > 0 {
			open.Do = "take"
		}
	case Anomaly, Warning:
		open.Do = "decide"
	}
	return open
}

// andMore names the first two of a list, and counts the rest.
func andMore(list []string) string {
	switch n := len(list); {
	case n == 1:
		return list[0]
	case n == 2:
		return list[0] + " and " + list[1]
	default:
		return fmt.Sprintf("%s, %s and %d more", list[0], list[1], n-2)
	}
}

// newCases are what a case is opened with for each node that is down and
// that no case covers.
func (g *group) newCases() []any {
	var out []any
	for _, n := range g.nodes {
		if len(n.Cases) == 0 && n.NewCase != nil && !slices.ContainsFunc(g.cases, func(c *Thing) bool {
			return slices.ContainsFunc(c.Objects, func(o Object) bool { return strings.EqualFold(o.Kind, "Node") && o.Name == n.Node })
		}) {
			out = append(out, n.NewCase)
		}
	}
	return out
}
