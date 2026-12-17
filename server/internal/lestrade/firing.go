package lestrade

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/signatures"
)

// A firing is a row of alert_history of kind early-warning
// (signatures.AlertKind) and its row of signature_firings: what one
// signature found on one object at one look. A warning is the firings of
// one signature grouped as one (decision 6): its first firing heads it,
// and its key is that firing's alert_history_id. The warning is computed
// from its firings; nothing else is kept of it but what it told and its
// case.

// Why a warning ended (signature_firings.ended_reason).
const (
	EndedOutcome      = "outcome"      // what the signature predicts was seen
	EndedHold         = "hold"         // its hold time passed with no news
	EndedAcknowledged = "acknowledged" // someone acknowledged it
)

// The states of a warning, as Observability › Anomalies says them.
const (
	StateWaiting      = "waiting"      // raised, waiting for the outcome
	StateOutcome      = "outcome"      // ended: the outcome was seen
	StateHeld         = "held"         // ended: its hold time passed
	StateAcknowledged = "acknowledged" // ended: acknowledged
	StateRecorded     = "recorded"     // fired during a planned change and raised nothing
	StatePilot        = "pilot"        // a pilot's: scored, raised nothing
)

// Firing is one firing.
type Firing struct {
	// ID is its alert_history_id; Group the warning's, its first firing's
	// (its own ID for that one).
	ID      string
	Group   string
	Cluster string
	// Number is what people call its warning by, A-123 (NumberText;
	// MX-46): a warning's first firing has it, as the store gave it; 0 on
	// the others, and on a pilot's.
	Number int64
	// SignatureID and VersionID are what fired; Check is the signature's
	// check name, kept as the row's reason.
	SignatureID string
	VersionID   string
	Check       string
	// Severity is the signature's: error or warning.
	Severity string
	// Object is what it fired on.
	Object firetest.Object
	// Value is the one value it keeps (fired_value): the increase, or a
	// new series' value.
	Value float64
	// Sentence is what it said when it was raised, for the channels and
	// the case (the row's message).
	Sentence string
	// Pilot is a pilot's firing; Raised says it raised a warning: false
	// for a pilot's and for one recorded during a change.
	Pilot  bool
	Raised bool
	// DuringChange says a planned change was under way on the object or
	// its node: ChangeKind is a planned.Kind…, ChangeRef its record (a
	// card's, a run's or a fix's id; "" for one read from the cache or a
	// Watson command), ChangeWords the change as planned says it.
	DuringChange bool
	ChangeKind   string
	ChangeRef    string
	ChangeWords  string
	// Began is the look that found it; Seen the last look that found it
	// still; Ended when its warning ended (nil while it is active). A
	// firing that raised nothing ends as it begins.
	Began time.Time
	Seen  time.Time
	Ended *time.Time
	// HoldsUntil is when its warning ends with no news (decision 7);
	// OutcomeDue when its result is given if no outcome was seen.
	HoldsUntil time.Time
	OutcomeDue time.Time
	// EndedReason is one of the Ended constants; "" while active, and for
	// one that raised nothing.
	EndedReason string
	// Result is signatures.Result…, "" while pending; with when, the
	// outcome seen and what someone did.
	Result          string
	ResultAt        *time.Time
	OutcomeSeenKind string
	OutcomeSeenAt   *time.Time
	ActedRef        string
	// Case is the case its warning opened or joined (C-12); "" for none.
	Case string
}

// numbered says whether a firing has a number: the first of a warning that
// is listed, so not a pilot's.
func (f Firing) numbered() bool { return f.ID == f.Group && !f.Pilot }

// Key is the warning's alert key on its cluster, as the acknowledgments
// keep it: early-warning:<id>.
func Key(id string) string { return signatures.AlertKind + ":" + id }

// EventKey is the warning's key across clusters, the Alert diagnosis
// job's run's and its case's: early-warning:<cluster>/<id>.
func EventKey(cluster, id string) string { return signatures.AlertKind + ":" + cluster + "/" + id }

// Path is the warning's page in the console, after its address.
func Path(id string) string { return "#/observability/anomalies/" + id }

// Touch marks a firing found again at a look, and extends its hold.
type Touch struct {
	ID   string
	Seen time.Time
	// HoldsUntil is its new hold; zero leaves it.
	HoldsUntil time.Time
}

// Pending is a firing that waits for its result, with its version's
// outcomes.
type Pending struct {
	Firing
	Outcomes []firetest.OutcomeSpec
}

// Told is how a warning's channel was told.
type Told struct {
	ChannelID string
	// Name is the channel's name now; "" when it is gone.
	Name  string
	At    time.Time
	Error string
}

// Warning is a warning with its firings, what it told and the version
// that fired.
type Warning struct {
	// Firings are its firings, its first first.
	Firings []Firing
	Told    []Told
	// Signature is what fired (its state now), Version the version that
	// fired, with its score now.
	Signature signatures.Signature
	Version   signatures.Version
}

// Head is the warning's first firing.
func (w Warning) Head() Firing { return w.Firings[0] }

// HoldsUntil is when the warning ends with no news: the latest of its
// firings' holds.
func (w Warning) HoldsUntil() time.Time {
	var t time.Time
	for _, f := range w.Firings {
		if f.HoldsUntil.After(t) {
			t = f.HoldsUntil
		}
	}
	return t
}

// Ended is when the warning ended as of a moment: when it was ended, or
// when its hold passed at or before the moment; nil while active then.
func (w Warning) Ended(at time.Time) *time.Time {
	h := w.Head()
	if h.Ended != nil && !h.Ended.After(at) {
		e := *h.Ended
		return &e
	}
	if !h.Raised {
		return nil
	}
	if hold := w.HoldsUntil(); !hold.After(at) {
		return &hold
	}
	return nil
}

// State is the warning's state as of a moment.
func (w Warning) State(at time.Time) string {
	h := w.Head()
	switch {
	case h.Pilot:
		return StatePilot
	case !h.Raised:
		return StateRecorded
	}
	if w.Ended(at) == nil {
		return StateWaiting
	}
	if h.Ended != nil && !h.Ended.After(at) {
		switch h.EndedReason {
		case EndedOutcome:
			return StateOutcome
		case EndedAcknowledged:
			return StateAcknowledged
		}
	}
	return StateHeld
}

// Active says the warning was raised and active at a moment.
func (w Warning) Active(at time.Time) bool {
	h := w.Head()
	return h.Raised && !h.Began.After(at) && w.Ended(at) == nil
}

// Query is what Warnings lists: the warnings of some clusters (every one
// when none is named) as of a moment, never a pilot's.
type Query struct {
	Clusters []string
	At       time.Time
	// Ended adds the raised warnings that ended in the day before the
	// moment; DuringChange the firings recorded during a planned change
	// in the day before it.
	Ended        bool
	DuringChange bool
	// Since, when set, asks instead for the raised warnings that were
	// active at any moment from Since to At (Ended and DuringChange say
	// nothing then), each with all its firings, so that its state may be
	// said as it is now. On keeps those that fired on an object, its
	// workload or its node, as related says it (MX-45).
	Since time.Time
	On    *firetest.Object
}

// BesideBefore is how long before an anomaly's onset the early warnings
// beside it begin: one that was still active then counts (MX-45).
const BesideBefore = 30 * time.Minute

// Beside is the query of the early warnings beside an anomaly or a trend:
// those raised on its object, its workload or its node that were active
// at any moment from a little before its onset to its end, or to now.
func Beside(a Anomaly, now time.Time) Query {
	onset := a.Finding.Onset
	if onset.IsZero() || !a.Began.IsZero() && onset.After(a.Began) {
		onset = a.Began
	}
	to := now
	if a.Ended != nil && a.Ended.Before(to) {
		to = *a.Ended
	}
	obj := a.Object
	return Query{Clusters: []string{a.Cluster}, At: to, Since: onset.Add(-BesideBefore), On: &obj}
}

// On are the warning's firings on an object, its workload or its node.
func (w Warning) On(o firetest.Object) []Firing {
	var out []Firing
	for _, f := range w.Firings {
		if related(o, f.Object) {
			out = append(out, f)
		}
	}
	return out
}

// Within is how far back a Query's Ended and DuringChange reach.
const Within = 24 * time.Hour

// maxWarnings bounds a list: more warnings at once than this is a storm
// the newest of which say enough.
const maxWarnings = 500

// keep says whether a warning belongs in a query's answer, as of its
// moment.
func (q Query) keep(w Warning) bool {
	h := w.Head()
	if h.Pilot || h.Began.After(q.At) || len(q.Clusters) > 0 && !slices.Contains(q.Clusters, h.Cluster) {
		return false
	}
	if q.On != nil && len(asOf(w, q.At).On(*q.On)) == 0 {
		return false
	}
	if !q.Since.IsZero() {
		e := w.Ended(q.At)
		return h.Raised && (e == nil || !e.Before(q.Since))
	}
	if !h.Raised {
		return q.DuringChange && h.Began.After(q.At.Add(-Within))
	}
	if w.Active(q.At) {
		return true
	}
	e := w.Ended(q.At)
	return q.Ended && e != nil && e.After(q.At.Add(-Within))
}

// said is a warning as a query's answer says it: as of its moment, or
// whole for one that asks for a span.
func (q Query) said(w Warning) Warning {
	if !q.Since.IsZero() {
		return w
	}
	return asOf(w, q.At)
}

// asOf keeps of a warning the firings that had begun at a moment.
func asOf(w Warning, at time.Time) Warning {
	w.Firings = slices.DeleteFunc(slices.Clone(w.Firings), func(f Firing) bool { return f.Began.After(at) })
	return w
}

// Store keeps the firings (database.md, *Writing a domain's repository*):
// in the database (PG) or in memory for the tests (Memory). Both keep the
// same promises, tested by one set of tests.
type Store interface {
	// Recent are a cluster's firings that are active, or began or were
	// seen since a moment.
	Recent(ctx context.Context, cluster string, since time.Time) ([]Firing, error)
	// Open are the raised firings of every cluster that have not ended.
	Open(ctx context.Context) ([]Firing, error)
	// Pending are the firings that wait for their result, with their
	// versions' outcomes.
	Pending(ctx context.Context) ([]Pending, error)
	// Add records firings, each its row of alert_history and its row of
	// signature_firings, in one transaction; a warning's first firing
	// comes before the others of its warning, and is given its Number in
	// list.
	Add(ctx context.Context, list []Firing) error
	// Touch marks firings found again, and extends their holds.
	Touch(ctx context.Context, list []Touch) error
	// End ends every active firing of a warning at a moment, for a
	// reason; false when it had ended already.
	End(ctx context.Context, group string, at time.Time, reason string) (bool, error)
	// SetCase keeps the case a warning opened or joined.
	SetCase(ctx context.Context, group, caseKey string) error
	// AddDeliveries keeps how a warning's channels were told.
	AddDeliveries(ctx context.Context, group string, list []cards.Delivery) error
	// Warnings lists the warnings a query asks for, the newest first.
	Warnings(ctx context.Context, q Query) ([]Warning, error)
	// Warning is the warning of one of its firings; false when there is
	// none.
	Warning(ctx context.Context, id string) (Warning, bool, error)
}

// sameWorkload says whether two objects share a workload.
func sameWorkload(a, b firetest.Object) bool {
	return a.WorkloadName != "" && a.WorkloadKind == b.WorkloadKind && a.WorkloadName == b.WorkloadName && a.Namespace == b.Namespace
}

// sameNode says whether two objects are on one node, or are it.
func sameNode(a, b firetest.Object) bool { return a.Node != "" && a.Node == b.Node }

// sameObject says whether two firings' objects are one.
func sameObject(a, b firetest.Object) bool {
	return a.Kind == b.Kind && a.Namespace == b.Namespace && a.Name == b.Name
}

// objectText is an object as the cases and the exceptions name objects:
// "analytics/Pod/executor-3", "Node/w-07".
func objectText(o firetest.Object) string {
	if o.Namespace == "" || o.Kind == "Node" {
		return o.Kind + "/" + o.Name
	}
	return o.Namespace + "/" + o.Kind + "/" + o.Name
}

// objectNames are the names an exception may give a firing's object: the
// object, its workload and its node.
func objectNames(o firetest.Object) []string {
	out := []string{objectText(o)}
	if o.WorkloadName != "" && o.WorkloadKind != "" {
		out = append(out, objectText(firetest.Object{Kind: o.WorkloadKind, Namespace: o.Namespace, Name: o.WorkloadName}))
	}
	if o.Node != "" && o.Kind != "Node" {
		out = append(out, "Node/"+o.Node)
	}
	return out
}

// sortFirings orders a warning's firings: the first first, then by when,
// then by object.
func sortFirings(list []Firing) {
	slices.SortFunc(list, func(a, b Firing) int {
		if (a.ID == a.Group) != (b.ID == b.Group) {
			if a.ID == a.Group {
				return -1
			}
			return 1
		}
		if c := a.Began.Compare(b.Began); c != 0 {
			return c
		}
		return strings.Compare(objectText(a.Object), objectText(b.Object))
	})
}
