package planned

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/fixes"
	"github.com/ucesys/221b/server/internal/watson"
)

// --- What the console's own records say ---
//
// Watson's commands are read from the audit log, where each change it runs
// leaves watson.approve when approved and watson.result when it ends
// (watson.lapse or watson.refuse for one that never ran): the log is kept
// across restarts and replicas, which Watson's own list is not, and a
// deletion through the console is one of these commands. A proposed change
// is read from its card, an Automation run from its record, a fix from the
// fixes saved from cases.

// act is a change in the console's records, on the places it names: none
// where it names nothing that is a pod, a workload, a node, a release or
// another of Kubernetes' own kinds in a namespace, which is then on no
// object's timeline, and under way on none.
type act struct {
	Change
	places []place
	// others says a command also names what is no place (Act.Others).
	others bool
	// named is what the record says it was about, where it is no place.
	named string
	// who approved a Watson command, which its lapse or refusal names.
	who audit.Who
}

// recordCache keeps what was read of the records for recordsFor.
type recordCache struct {
	auditAt time.Time
	audit   []audit.Event
	auditE  error
	runsAt  time.Time
	runs    []automation.Run
	runsE   error
	fixesAt time.Time
	fixes   []fixes.Fix
	fixesE  error
	cards   map[string]cachedCards
}

type cachedCards struct {
	at    time.Time
	list  []cards.Card
	err   error
	ready bool
}

// acts are a cluster's changes in the records; withFixes adds the fixes
// recorded on cases, which say what was done and nothing of a change under
// way. An error reading one source is logged and the others still answer.
func (t *Tracker) acts(ctx context.Context, cluster string, withFixes bool) []act {
	out, err := t.actsErr(ctx, cluster, withFixes)
	if err != nil {
		t.quiet.Failed(t.o.Logger, "the console's records of changes could not all be read", err)
	}
	return out
}

func (t *Tracker) actsErr(ctx context.Context, cluster string, withFixes bool) ([]act, error) {
	now := t.o.Now()
	ev, auditErr := t.auditEvents(ctx, now)
	cs, cardsErr := t.cardsOf(ctx, cluster, now)
	runs, runsErr := t.runs(ctx, now)
	var fx []fixes.Fix
	var fixesErr error
	if withFixes {
		fx, fixesErr = t.fixList(ctx, now)
	}
	t.mu.Lock()
	m := t.memoryLocked(cluster)
	out := watsonActs(ev, cluster, m)
	out = append(out, cardActs(cs, m)...)
	out = append(out, runActs(runs, cluster)...)
	if withFixes {
		out = append(out, fixActs(fx, cluster, m)...)
	}
	t.mu.Unlock()
	return out, errors.Join(auditErr, cardsErr, runsErr, fixesErr)
}

func (t *Tracker) auditEvents(ctx context.Context, now time.Time) ([]audit.Event, error) {
	if t.o.Audit == nil {
		return nil, nil
	}
	t.recMu.Lock()
	defer t.recMu.Unlock()
	if !t.rec.auditAt.IsZero() && now.Sub(t.rec.auditAt) < recordsFor && now.Sub(t.rec.auditAt) >= 0 {
		return t.rec.audit, t.rec.auditE
	}
	t.rec.audit, t.rec.auditE = t.o.Audit(ctx)
	t.rec.auditAt = now
	return t.rec.audit, t.rec.auditE
}

func (t *Tracker) runs(ctx context.Context, now time.Time) ([]automation.Run, error) {
	if t.o.Runs == nil {
		return nil, nil
	}
	t.recMu.Lock()
	defer t.recMu.Unlock()
	if !t.rec.runsAt.IsZero() && now.Sub(t.rec.runsAt) < recordsFor && now.Sub(t.rec.runsAt) >= 0 {
		return t.rec.runs, t.rec.runsE
	}
	t.rec.runs, t.rec.runsE = t.o.Runs(ctx)
	t.rec.runsAt = now
	return t.rec.runs, t.rec.runsE
}

func (t *Tracker) fixList(ctx context.Context, now time.Time) ([]fixes.Fix, error) {
	if t.o.Fixes == nil {
		return nil, nil
	}
	t.recMu.Lock()
	defer t.recMu.Unlock()
	if !t.rec.fixesAt.IsZero() && now.Sub(t.rec.fixesAt) < recordsFor && now.Sub(t.rec.fixesAt) >= 0 {
		return t.rec.fixes, t.rec.fixesE
	}
	t.rec.fixes, t.rec.fixesE = t.o.Fixes(ctx)
	t.rec.fixesAt = now
	return t.rec.fixes, t.rec.fixesE
}

func (t *Tracker) cardsOf(ctx context.Context, cluster string, now time.Time) ([]cards.Card, error) {
	if t.o.Cards == nil {
		return nil, nil
	}
	t.recMu.Lock()
	defer t.recMu.Unlock()
	if t.rec.cards == nil {
		t.rec.cards = map[string]cachedCards{}
	}
	c := t.rec.cards[cluster]
	if c.ready && now.Sub(c.at) < recordsFor && now.Sub(c.at) >= 0 {
		return c.list, c.err
	}
	list, err := t.o.Cards(ctx, cluster)
	t.rec.cards[cluster] = cachedCards{at: now, list: list, err: err, ready: true}
	return list, err
}

// commandOf reads the command a Watson record names: its detail begins
// command="<the command, its parameters' values hidden>", and the rest
// follows it.
func commandOf(detail string) (line, rest string, ok bool) {
	const pre = "command="
	if !strings.HasPrefix(detail, pre) {
		return "", "", false
	}
	q, err := strconv.QuotedPrefix(detail[len(pre):])
	if err != nil {
		return "", "", false
	}
	line, err = strconv.Unquote(q)
	return line, detail[len(pre)+len(q):], err == nil
}

// durable is how the record of a proposed change's command says so: the
// card is read for it, and the command is not counted twice.
const durable = `approval="a durable card's"`

// watsonActs are a cluster's Watson commands that change something, from
// the audit log (newest first): each from its approval to its end.
func watsonActs(events []audit.Event, cluster string, m *memory) []act {
	var out []act
	open := map[string][]int{}
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Cluster != cluster || e.Restored != "" {
			continue
		}
		line, rest, ok := commandOf(e.Detail)
		if !ok {
			continue
		}
		switch e.Action {
		case watson.ActionApprove:
			if strings.Contains(rest, durable) {
				continue
			}
			c, err := watson.Parse(line)
			if err != nil || !c.Change || c.DryRun() {
				continue
			}
			places, others := commandPlaces(c, m)
			kind := KindWatsonCommand
			if deletes(c) {
				kind = KindConsoleDelete
			}
			ch := Change{Kind: kind, Words: "Watson: " + line, Began: e.Time}
			if onSecret(places) {
				ch.Words, ch.Search = "Watson: "+secretWords(c), recordedStart(line)
			}
			out = append(out, act{Change: ch, places: places, others: others, who: e.Who})
			open[line] = append(open[line], len(out)-1)
		case watson.ActionResult, watson.ActionLapse, watson.ActionRefuse:
			q := open[line]
			if len(q) == 0 {
				continue
			}
			first := q[0]
			// A result ends the first such command approved, whoever
			// stopped it; a lapse or a refusal is the approver's only when
			// it names them (a card that lapsed before anyone approved it
			// names who asked).
			if e.Action != watson.ActionResult && (e.Who.Name != out[first].who.Name || e.Who.Subject != out[first].who.Subject) {
				continue
			}
			out[first].Ended = e.Time
			open[line] = q[1:]
		}
	}
	return out
}

// deletes says whether a command deletes what it names.
func deletes(c *watson.Command) bool {
	switch c.Tool {
	case "kubectl":
		return len(c.Verb) > 0 && c.Verb[0] == "delete"
	case "helm":
		return len(c.Verb) > 0 && (c.Verb[0] == "uninstall" || c.Verb[0] == "delete" || c.Verb[0] == "del" || c.Verb[0] == "un")
	}
	return false
}

// onSecret says a command acts on a Secret, or on every one in a
// namespace.
func onSecret(places []place) bool {
	for _, p := range places {
		if p.kind == "Secret" {
			return true
		}
	}
	return false
}

// secretWords say a command on a Secret for the Timeline (MX-49): its
// tool, verb, the objects it names and its flags, with the value of every
// KEY=VALUE it sets (a label's, an annotation's, which can hold the
// Secret's data) and of every flag hidden, and its namespace. A word that
// is not plain (a quote, a space) is hidden whole. The record keeps the
// command as Watson recorded it (DB-74), for those who may open it.
func secretWords(c *watson.Command) string {
	words := append([]string{c.Tool}, c.Verb...)
	for _, a := range c.Args {
		if k, _, set := strings.Cut(a, "="); set {
			if plainWord(k) {
				words = append(words, k+"="+watson.Hidden)
			} else {
				words = append(words, watson.Hidden)
			}
			continue
		}
		if !plainWord(a) {
			a = watson.Hidden
		}
		words = append(words, a)
	}
	if c.Namespace != "" {
		words = append(words, "-n", c.Namespace)
	}
	return strings.Join(words, " ")
}

// plainWord says a word holds only what names a kind, an object, a key or
// a flag.
func plainWord(w string) bool {
	if w == "" {
		return false
	}
	for _, r := range w {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("-_./:@+,", r):
		default:
			return false
		}
	}
	return true
}

// recordedStart is the start of a command as the audit log records it, up
// to its first word that sets a value or is quoted: what finds the record
// in the log's search, with nothing the command sets in it.
func recordedStart(line string) string {
	var out []string
	for _, w := range strings.Fields(line) {
		if strings.ContainsAny(w, "=\"'\\`#") {
			break
		}
		out = append(out, w)
	}
	return strings.Join(out, " ")
}

// commandPlaces are what a command acts on: the objects kubectl names
// (TYPE NAME…, TYPE/NAME…, a type with no name for every one of it in the
// namespace, as with -l or --all), the nodes of cordon, uncordon, drain and
// taint, the release of helm upgrade, rollback and uninstall. Others says
// it also names what is no place: an object of no namespace but a node, or
// of a custom kind (MX-49).
func commandPlaces(c *watson.Command, m *memory) (out []place, others bool) {
	ns := c.Namespace
	if ns == "" {
		ns = "default"
	}
	if len(c.Verb) == 0 {
		return nil, false
	}
	if c.Tool == "helm" {
		switch c.Verb[0] {
		case "upgrade", "install", "rollback", "uninstall", "delete", "del", "un":
			if len(c.Positionals) > 0 {
				return []place{{kind: kindRelease, ns: ns, name: c.Positionals[0]}}, false
			}
		}
		return nil, false
	}
	var words []string
	for _, p := range c.Positionals {
		// The labels, annotations, taints, images and environment a
		// command sets are not what it names.
		if strings.Contains(p, "=") || strings.Contains(p, ":") || (strings.HasSuffix(p, "-") && len(p) > 1) {
			continue
		}
		words = append(words, p)
	}
	switch c.Verb[0] {
	case "cordon", "uncordon", "drain":
		for _, n := range words {
			out = append(out, place{kind: "Node", name: n})
		}
		return out, false
	}
	if len(words) == 0 {
		return nil, false
	}
	add := func(kind, name string) {
		p, ok := named(kind, ns, name, m)
		if !ok {
			others = true
			return
		}
		out = append(out, p)
	}
	if strings.Contains(words[0], "/") {
		for _, w := range words {
			t, n, _ := strings.Cut(w, "/")
			add(commandKind(t), n)
		}
		return out, others
	}
	for _, t := range strings.Split(words[0], ",") {
		k := commandKind(t)
		if len(words) == 1 {
			add(k, "")
			continue
		}
		for _, n := range words[1:] {
			add(k, n)
		}
	}
	return out, others
}

// named is the place a command names; false for none the console knows: a
// kind of no namespace but a node, a custom kind, every node.
func named(kind, ns, name string, m *memory) (place, bool) {
	switch kind {
	case "", kindRelease:
		return place{}, false
	case "Node":
		if name == "" {
			return place{}, false
		}
		return place{kind: "Node", name: name}, true
	case "Pod":
		return m.podPlace(ns, name), true
	}
	return place{kind: kind, ns: ns, name: name}, true
}

// cardActs are the proposed changes approved, running or done, each from
// its last approval to when it was applied or failed, on the objects its
// plans name and its commands act on.
func cardActs(list []cards.Card, m *memory) []act {
	var out []act
	for _, c := range list {
		if (c.State != cards.Approved && c.State != cards.Applied && c.State != cards.Failed) || len(c.Approvals) == 0 {
			continue
		}
		a := act{Change: Change{Kind: KindApprovedChange, Words: "proposed change " + c.ID + ": " + c.Title, Ref: c.ID, Began: c.Approvals[len(c.Approvals)-1].At}}
		switch c.State {
		case cards.Applied:
			a.Ended = c.AppliedAt()
		case cards.Failed:
			a.Ended = c.Updated
		}
		seen := map[string]bool{}
		addPlace := func(p place) {
			k := p.kind + "/" + p.ns + "/" + p.name
			if !seen[k] {
				seen[k] = true
				a.places = append(a.places, p)
			}
		}
		for _, p := range c.Plans {
			for _, tg := range p.Targets {
				if pl, ok := targetPlace(tg); ok {
					if pl.kind == "Pod" {
						pl = m.podPlace(pl.ns, pl.name)
					}
					addPlace(pl)
				}
			}
		}
		for _, ac := range c.Actions {
			if ac.Kind != cards.KindKubectl && ac.Kind != cards.KindHelm {
				continue
			}
			line, _ := ac.Args["command"].(string)
			if cmd, err := watson.Parse(line); err == nil && cmd.Change {
				places, others := commandPlaces(cmd, m)
				for _, p := range places {
					addPlace(p)
				}
				a.others = a.others || others
			}
		}
		out = append(out, a)
	}
	return out
}

// runActs are Automation's parts on each node of a cluster's runs that
// started: from the node's start to its end, a node still running with
// none. A dry run changes nothing.
func runActs(runs []automation.Run, cluster string) []act {
	var out []act
	for _, r := range runs {
		if r.Cluster != cluster || r.DryRun {
			continue
		}
		for _, n := range r.Nodes {
			if n.Started == nil || n.Node == "" {
				continue
			}
			a := act{Change: Change{Kind: KindAutomationRun, Words: fmt.Sprintf("Automation run #%d of %s on node %s", r.ID, r.Script, n.Node),
				Ref: strconv.Itoa(r.ID), Began: *n.Started}, places: []place{{kind: "Node", name: n.Node}}}
			switch {
			case n.Ended != nil:
				a.Ended = *n.Ended
			case r.State != automation.RunRunning:
				// The run ended without the node's end: interrupted.
				a.Ended = r.Beat
				if r.Ended != nil {
					a.Ended = *r.Ended
				}
			}
			out = append(out, a)
		}
	}
	return out
}

// fixActs are the fixes recorded on cases about an object, each at the
// moment its case was closed as fixed.
func fixActs(list []fixes.Fix, cluster string, m *memory) []act {
	var out []act
	for _, f := range list {
		var places []place
		named := ""
		if p, ok := caseObjectPlace(f.Resource); ok {
			if p.kind == "Pod" {
				p = m.podPlace(p.ns, p.name)
			}
			places = []place{p}
		} else {
			named = strings.TrimSpace(f.Resource)
		}
		for _, s := range f.Cases {
			cl := s.Cluster
			if cl == "" {
				cl = f.Cluster
			}
			if cl != cluster || s.At.IsZero() {
				continue
			}
			out = append(out, act{Change: Change{Kind: KindCaseFix, Words: "fix " + f.ID + " recorded on case " + s.Case, Ref: f.ID, Began: s.At, Ended: s.At}, places: places, named: named})
		}
	}
	return out
}
