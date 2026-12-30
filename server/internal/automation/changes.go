package automation

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ChangesKey holds parameter changes (AT29).
const ChangesKey = "changes.json"

// A change's states, and what a script's use of its values means.
const (
	ChangeWaiting  = "waiting"
	ChangeApproved = "approved"
	ChangeRejected = "rejected"
	// ChangeExpired is a run request nobody decided in time (FU-05a).
	ChangeExpired  = "expired"
	ChangeApplied  = "applied"
	ImpactSafe     = "safe"
	ImpactApproval = "approval"
	maxChanges     = 100
)

// ImpactItem is one approved version a change touches.
type ImpactItem struct {
	Script   string `json:"script"`
	Version  int    `json:"version"`
	Decision string `json:"decision"`
	Why      string `json:"why"`
	// By is rule, for what the console worked out, or sherlock.
	By string `json:"by"`
}

// VariableChange is a change to a fleet's parameters. On a production cluster
// one that needs approval waits: the current values stay in effect, and
// the versions it touches are suspended on that fleet until it is decided.
type VariableChange struct {
	ID        int            `json:"id"`
	Cluster   string         `json:"cluster"`
	Fleet     string         `json:"fleet"`
	FleetName string         `json:"fleetName,omitempty"`
	By        Who            `json:"by"`
	At        time.Time      `json:"at"`
	Reason    string         `json:"reason,omitempty"`
	Changed   []string       `json:"changed"`
	Before    FleetVariables `json:"before"`
	After     FleetVariables `json:"after"`
	Impact    []ImpactItem   `json:"impact"`
	// Note says what could not be weighed: Sherlock was off, or failed.
	Note      string     `json:"note,omitempty"`
	State     string     `json:"state"`
	DecidedBy *Who       `json:"decidedBy,omitempty"`
	DecidedAt *time.Time `json:"decidedAt,omitempty"`
	// Comment is the reason given with a rejection.
	Comment string `json:"comment,omitempty"`
	// Overtaken says why a waiting change can no longer be approved: a
	// newer one on its fleet. It is worked out when read, never kept.
	Overtaken string `json:"overtaken,omitempty"`
}

// NeedsApproval says whether any script needs the change approved.
func (c VariableChange) NeedsApproval() bool {
	for _, i := range c.Impact {
		if i.Decision == ImpactApproval {
			return true
		}
	}
	return false
}

// ChangedVariables names what differs between two sets of values, the
// fleet's and every node's. The ceiling counts: raising it changes what
// scripts may do.
func ChangedVariables(a, b FleetVariables) []string {
	seen := map[string]bool{}
	diff := func(x, y map[string]string) {
		for k, v := range x {
			if w, ok := y[k]; !ok || w != v {
				seen[k] = true
			}
		}
		for k := range y {
			if _, ok := x[k]; !ok {
				seen[k] = true
			}
		}
	}
	diff(a.Values, b.Values)
	nodes := map[string]bool{}
	for n := range a.Nodes {
		nodes[n] = true
	}
	for n := range b.Nodes {
		nodes[n] = true
	}
	for n := range nodes {
		diff(a.Nodes[n], b.Nodes[n])
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Impact lists the approved versions that read a changed value, and what
// the console alone can tell: a sensitive value always needs approval, and
// so does one a condition reads, since it changes what the script does.
// Sherlock may move one to needs approval, never back.
func Impact(scripts []Script, fp FleetVariables, changed []string) []ImpactItem {
	sensitive := map[string]bool{}
	for _, s := range fp.Sensitive {
		sensitive[s] = true
	}
	out := []ImpactItem{}
	for _, s := range scripts {
		for _, v := range s.Versions {
			if v.State != StateApproved {
				continue
			}
			var uses []string
			decision, why := ImpactSafe, "the value is passed through"
			for _, name := range changed {
				if _, ok := v.Header.Param(name); !ok {
					continue
				}
				uses = append(uses, name)
				cond := ConditionRE(name)
				switch {
				case sensitive[name]:
					decision, why = ImpactApproval, name+" is marked sensitive"
				case cond.MatchString(v.Text) && decision == ImpactSafe:
					decision, why = ImpactApproval, "a condition reads "+name
				}
			}
			if len(uses) > 0 {
				out = append(out, ImpactItem{Script: s.Name, Version: v.N, Decision: decision, Why: why, By: "rule"})
			}
		}
	}
	return out
}

// ConditionRE matches a line where a condition reads the parameter: if,
// elif, while, until, case, test, [ or [[, anywhere on the line, so a
// test after && or || counts too, with the parameter as $NAME, ${NAME},
// ${#NAME} or inside $(( )); the parameter run as a command (a flag
// such as "$WIPE" && rm, $FORCE || exit 0, if $DRY; then); an expansion
// that tests it (${NAME:-…}, ${NAME:+…}, ${NAME:?…}, ${NAME:=…}); and
// arithmetic that reads it ((( ))). When unsure it matches: a value that
// changes what a script does needs approval.
func ConditionRE(name string) *regexp.Regexp {
	n := regexp.QuoteMeta(name)
	ref := `(\$\{?[#!]?` + n + `\b|\(\([^\n]*\b` + n + `\b)`
	cond := `(^|[;&|(!{]|\b(then|do|else))\s*((if|elif|while|until|case|test)\b|\[\[?(\s|$)).*` + ref
	command := `(^|[;&|(!{]|\b(then|do|else|if|elif|while|until))\s*"?\$\{?` + n + `\}?"?\s*($|[;&|)]|\bthen\b)`
	expansion := `\$\{` + n + `:?[-+=?]`
	arithmetic := `\(\([^\n]*\b` + n + `\b`
	return regexp.MustCompile(`(?m)(` + cond + `|` + command + `|` + expansion + `|` + arithmetic + `)`)
}

// Weighed is Sherlock's word on a script: safe or approval, and why.
type Weighed struct{ Decision, Why string }

// RaiseImpact applies Sherlock's opinion: it can only make an item
// stricter. A script it says nothing readable of needs approval where
// strict (production), and stays as the console's rule has it elsewhere.
func RaiseImpact(items []ImpactItem, said map[string]Weighed, strict bool) []ImpactItem {
	out := append([]ImpactItem(nil), items...)
	for i := range out {
		if out[i].Decision != ImpactSafe {
			continue
		}
		w, ok := said[fmt.Sprintf("%s v%d", out[i].Script, out[i].Version)]
		switch {
		case ok && w.Decision == ImpactApproval:
			out[i].Decision, out[i].Why, out[i].By = ImpactApproval, w.Why, "sherlock"
		case (!ok || w.Decision != ImpactSafe) && strict:
			out[i].Decision, out[i].Why = ImpactApproval, "Sherlock's answer did not say whether it is safe, and on production that needs approval"
		}
	}
	return out
}

type changesRecord struct {
	Next    int              `json:"next"`
	Changes []VariableChange `json:"changes"`
	// NextRun and Runs are the runs that wait for their values' approval
	// (FU-05).
	NextRun int          `json:"nextRun,omitempty"`
	Runs    []WaitingRun `json:"runs,omitempty"`
}

// Changes lists a cluster's parameter changes, newest first.
func (st *Store) Changes(ctx context.Context, cluster string) ([]VariableChange, error) {
	var rec changesRecord
	if _, err := st.load(ctx, ChangesKey, &rec); err != nil {
		return nil, err
	}
	out := []VariableChange{}
	for i := len(rec.Changes) - 1; i >= 0; i-- {
		if rec.Changes[i].Cluster == cluster {
			c := rec.Changes[i]
			c.Overtaken = Overtaken(rec.Changes, c)
			out = append(out, c)
		}
	}
	return out, nil
}

// AllChanges lists every change kept, on every cluster, oldest first.
func (st *Store) AllChanges(ctx context.Context) ([]VariableChange, error) {
	var rec changesRecord
	if _, err := st.load(ctx, ChangesKey, &rec); err != nil {
		return nil, err
	}
	out := append([]VariableChange{}, rec.Changes...)
	for i := range out {
		out[i].Overtaken = Overtaken(rec.Changes, out[i])
	}
	return out, nil
}

// WaitingChanges lists what waits for a decision, on every cluster.
func (st *Store) WaitingChanges(ctx context.Context) ([]VariableChange, error) {
	var rec changesRecord
	if _, err := st.load(ctx, ChangesKey, &rec); err != nil {
		return nil, err
	}
	out := []VariableChange{}
	for _, c := range rec.Changes {
		if c.State == ChangeWaiting {
			c.Overtaken = Overtaken(rec.Changes, c)
			out = append(out, c)
		}
	}
	return out, nil
}

// NewChange records a change.
func (st *Store) NewChange(ctx context.Context, c VariableChange) (VariableChange, error) {
	c.At = st.now().UTC()
	if st.decideIn == nil {
		// Not between a decision's check and its effect.
		st.decideMu.Lock()
		defer st.decideMu.Unlock()
	}
	err := change(ctx, st, ChangesKey, 256<<10, func(rec *changesRecord) error {
		rec.Next++
		c.ID = rec.Next
		rec.Changes = append(rec.Changes, c)
		if n := len(rec.Changes) - maxChanges; n > 0 {
			kept := rec.Changes[:0:0]
			for _, x := range rec.Changes {
				if n > 0 && x.State != ChangeWaiting {
					n--
					continue
				}
				kept = append(kept, x)
			}
			rec.Changes = kept
		}
		return nil
	})
	if err != nil {
		return c, err
	}
	// As it is kept: a sensitive value it sets is its digest from here on
	// (DB-71), and what is answered never holds the value.
	var rec changesRecord
	if _, err := st.load(ctx, ChangesKey, &rec); err != nil {
		return VariableChange{ID: c.ID, Cluster: c.Cluster, Fleet: c.Fleet, State: c.State}, err
	}
	for _, x := range rec.Changes {
		if x.ID == c.ID {
			x.Overtaken = Overtaken(rec.Changes, x)
			return x, nil
		}
	}
	return VariableChange{ID: c.ID, Cluster: c.Cluster, Fleet: c.Fleet, State: c.State}, nil
}

// DecideChange approves or rejects a waiting change; whoever asked for it
// cannot approve it, and a rejection says why. Approving applies what the
// change alters (Items) and leaves the rest of the fleet's variables as
// they are. Of the changes on a fleet that alter the same thing only the
// newest can be approved, and only while what it alters is still as it
// was when it was asked for; a newer change that alters something else
// does not hold it.
func (st *Store) DecideChange(ctx context.Context, cluster string, id int, approve bool, comment string, who Who) (VariableChange, error) {
	comment = strings.TrimSpace(comment)
	if !approve && comment == "" {
		return VariableChange{}, fmt.Errorf("%w: say why it is rejected", ErrInvalid)
	}
	if len(comment) > MaxComment {
		return VariableChange{}, fmt.Errorf("%w: a comment is at most %d characters", ErrInvalid, MaxComment)
	}
	// A decision is one critical section: what it checks, what it applies
	// and how it marks the change, so a rejection (or a newer change) cannot
	// come between an approval's check and its effect. In the database
	// that is one transaction with the turns of both documents' writers.
	if st.decideIn != nil {
		return st.decideIn(ctx, cluster, id, approve, comment, who)
	}
	st.decideMu.Lock()
	defer st.decideMu.Unlock()
	if approve {
		var rec changesRecord
		if _, err := st.load(ctx, ChangesKey, &rec); err != nil {
			return VariableChange{}, err
		}
		c, err := approvable(rec, cluster, id, who)
		if err != nil {
			return VariableChange{}, err
		}
		// The values first: should marking it approved then fail, approving
		// it again finds them in and only marks it.
		// A change is what it alters: the fleet's values, marks, ceiling and
		// reboot time it names, and the own values of the nodes it names.
		// Those are compared and set, and nothing else of the fleet's. The
		// values it sets are the asker's: the change names who approved
		// them.
		err = change(SetBy(ctx, c.By), st, VariablesKey, maxVariablesBytes, func(vr *variablesRecord) error {
			set, err := approveOver(vr, c)
			if err == nil && !set {
				return errNoChange
			}
			return err
		})
		if err != nil {
			return VariableChange{}, err
		}
	}
	var out VariableChange
	err := change(ctx, st, ChangesKey, 256<<10, func(rec *changesRecord) error {
		for i := range rec.Changes {
			c := &rec.Changes[i]
			if c.ID != id || c.Cluster != cluster {
				continue
			}
			if err := st.decide(c, approve, comment, who); err != nil {
				return err
			}
			out = *c
			return nil
		}
		return ErrNotFound
	})
	return out, err
}

// decide marks a change approved or rejected, once its state is checked.
func (st *Store) decide(c *VariableChange, approve bool, comment string, who Who) error {
	if c.State != ChangeWaiting {
		return fmt.Errorf("%w: change %d is %s", ErrInvalid, c.ID, c.State)
	}
	if approve && who.Same(c.By) {
		return fmt.Errorf("%w: you asked for this change", ErrOwnWork)
	}
	now := st.now().UTC()
	c.State, c.DecidedBy, c.DecidedAt, c.Comment = ChangeRejected, &who, &now, comment
	if approve {
		c.State = ChangeApproved
	}
	return nil
}

// approveOver is what approving c does to the variables, rec, and why it
// cannot: the items the change alters are set, as they were when it was
// asked for, and nothing else of the fleet's. It says whether there was
// anything left to set.
func approveOver(rec *variablesRecord, c VariableChange) (bool, error) {
	rec.nodesOwn()
	items := Items(c.Before, c.After)
	nodes := NamedNodes(c.Before, c.After)
	cur := View(rec.Clusters[c.Cluster], c.Fleet, nodes)
	done, moved := weigh(cur, items)
	switch {
	case done:
		return false, nil
	case len(moved) > 0:
		return false, busyError(fmt.Sprintf("Change %d can't be approved: fleet %s's parameters have changed since it was asked for (%s differ). Reject it, and ask again from the current values.", c.ID, c.fleetName(), strings.Join(moved, ", ")))
	}
	rec.put(c.Cluster, c.Fleet, applyItems(cur, items), nodes)
	return true, nil
}

// approvable is the waiting change id, when who may approve it and no
// newer change on its fleet overtook it.
func approvable(rec changesRecord, cluster string, id int, who Who) (VariableChange, error) {
	var c *VariableChange
	for i := range rec.Changes {
		if rec.Changes[i].ID == id && rec.Changes[i].Cluster == cluster {
			c = &rec.Changes[i]
		}
	}
	switch {
	case c == nil:
		return VariableChange{}, ErrNotFound
	case c.State != ChangeWaiting:
		return VariableChange{}, fmt.Errorf("%w: change %d is %s", ErrInvalid, id, c.State)
	case who.Same(c.By):
		return VariableChange{}, fmt.Errorf("%w: you asked for this change", ErrOwnWork)
	}
	if n := NewerChange(rec.Changes, *c); n != nil {
		return VariableChange{}, busyError(n.overtakes(*c))
	}
	return *c, nil
}

// NewerChange is the newest change on c's fleet asked for after c that
// alters something c alters too, a rejected one aside, which changed
// nothing; nil when there is none. A change is what it alters (DB-34), so
// a newer change of the fleet that names none of c's values, marks,
// ceiling or reboot times neither undoes c nor is undone by it. A name's
// value and its sensitive mark are one thing here: whoever approves the
// mark's change approves it of the value they were shown (the tenth
// cluster test's F2).
func NewerChange(changes []VariableChange, c VariableChange) *VariableChange {
	mine := map[string]bool{}
	for _, it := range Items(c.Before, c.After) {
		mine[alters(it)] = true
	}
	var newer *VariableChange
	for i := range changes {
		x := &changes[i]
		if x.Cluster != c.Cluster || x.Fleet != c.Fleet || x.ID <= c.ID || x.State == ChangeRejected || (newer != nil && x.ID < newer.ID) {
			continue
		}
		for _, it := range Items(x.Before, x.After) {
			if mine[alters(it)] {
				newer = x
				break
			}
		}
	}
	return newer
}

// alters names the thing an item alters, for telling whether two changes
// alter the same thing: a fleet's value and the sensitive mark of its
// name are one, every other kind is its own.
func alters(it ChangeItem) string {
	kind := it.Kind
	if kind == "sensitive" {
		kind = "value"
	}
	return kind + "\x00" + it.Node + "\x00" + it.Name
}

// Overtaken says why an older change can no longer be approved, "" when it
// can; the page shows it on the change.
func Overtaken(changes []VariableChange, c VariableChange) string {
	if c.State != ChangeWaiting {
		return ""
	}
	if n := NewerChange(changes, c); n != nil {
		return n.overtakes(c)
	}
	return ""
}

// overtakes explains that c, older, cannot be approved because of n.
func (n VariableChange) overtakes(c VariableChange) string {
	state, undo := "applied", "approving an older one would undo the newer one"
	switch n.State {
	case ChangeWaiting:
		state, undo = "waiting for approval", fmt.Sprintf("approving this one would be undone when change %d is approved", n.ID)
	case ChangeApproved:
		state = "approved"
	}
	return fmt.Sprintf("Change %d can't be approved: change %d on fleet %s is newer (by %s, %s, %s). It alters something this change alters too, and of such changes only the newest can be approved, so %s. Reject change %d, and ask for it again if it is still needed.",
		c.ID, n.ID, c.fleetName(), n.By.Name, n.At.UTC().Format("2 Jan 15:04 UTC"), state, undo, c.ID)
}

func (c VariableChange) fleetName() string {
	if c.FleetName != "" {
		return c.FleetName
	}
	return c.Fleet
}

// Suspended names the waiting change that holds a version on a fleet, or 0.
func Suspended(changes []VariableChange, fleet, script string, version int) int {
	for _, c := range changes {
		if c.State != ChangeWaiting || c.Fleet != fleet {
			continue
		}
		for _, i := range c.Impact {
			if i.Script == script && i.Version == version && i.Decision == ImpactApproval {
				return c.ID
			}
		}
	}
	return 0
}
