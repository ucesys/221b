package casework

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The case of an anomaly or a trend (Phase 14 M3, MX-24; decisions 19
// and 20 of the M3 contract) ---
//
// An anomaly on an object, its workload or its node with an open case
// joins that case at once as its evidence (JoinOpen), confirmed or not,
// and starts nothing more. A trend opens or joins a case as it is raised
// (OpenForObservation): P2 while it is a warning, P1 once it is an error
// (arriving within the hour), so that the snapshot has a place. Modelled
// on OpenForEarlyWarning: Lestrade (no AI) opens it, and a join is a row
// of the case's signals. These are lestrade.ObservationCases.

// Why an anomaly or a trend joined an open case.
const (
	obsWhyObject   = "on the same object"
	obsWhyWorkload = "on the same workload"
	obsWhyNode     = "on the same node"
)

// observationPriority is the priority of a trend's or an anomaly's case:
// P1 for an error, P2 for a warning, as an early warning's.
func observationPriority(severity string) int { return earlyWarningPriority(severity) }

// what names an observation by its key: a trend, or an anomaly.
func (in ObservationInput) what() string {
	if strings.HasPrefix(in.Key, "trend:") {
		return "trend"
	}
	return "anomaly"
}

// observationName is the case's and the signal's name: "Trend: Memory
// floor rising".
func observationName(in ObservationInput) string {
	what := in.what()
	return strings.ToUpper(what[:1]) + what[1:] + ": " + firstOf(strings.TrimSpace(in.Title), in.Check)
}

// observationCase is an open case an observation joins, and why.
type observationCase struct {
	CoverCase
	object, why string
	// own says it is the case the observation opened itself.
	own bool
}

// workloadOf is an object's workload as the cases name objects:
// "analytics/StatefulSet/engine-executor"; "" for none.
func workloadOf(o firetest.Object) string {
	switch {
	case o.WorkloadKind != "" && o.WorkloadName != "" && o.Namespace != "":
		return o.Namespace + "/" + o.WorkloadKind + "/" + o.WorkloadName
	case slices.Contains([]string{"Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job", "CronJob"}, o.Kind):
		return objectOfFiring(o)
	}
	return ""
}

// openCaseOf finds the open case an observation joins: the one it opened
// or that holds it already, else one open on one of its objects, on their
// workloads, or on their nodes, in that order, newest first.
func (s *Service) openCaseOf(ctx context.Context, in ObservationInput) (observationCase, bool, error) {
	lines, err := s.o.Issues.Index(ctx)
	if err != nil {
		return observationCase{}, false, err
	}
	var open []issues.Line
	for _, l := range lines {
		if l.Open() {
			open = append(open, l)
		}
	}
	slices.SortFunc(open, func(a, b issues.Line) int { return b.Number - a.Number })
	cover := func(l issues.Line) CoverCase {
		return CoverCase{ID: caseID(l.Number), Number: l.Number, Title: l.Title, Priority: l.Priority}
	}
	same := func(l issues.Line, object string) bool {
		return object != "" && l.Cluster == in.Cluster && strings.EqualFold(normObject(l.Object), normObject(object))
	}
	// The case that holds it: one it joined, or one it opened (about its
	// first object, from its key).
	for _, l := range open {
		if slices.Contains(l.Signals, in.Cluster+"/"+in.Key) {
			return observationCase{CoverCase: cover(l), own: true}, true, nil
		}
		if same(l, objectOfFiring(in.Objects[0])) {
			if w, _, err := s.loadWork(ctx, l.Number); err == nil && w.Source.AlertKey == in.Key {
				return observationCase{CoverCase: cover(l), own: true}, true, nil
			}
		}
	}
	for _, step := range []string{obsWhyObject, obsWhyWorkload, obsWhyNode} {
		for _, o := range in.Objects {
			var object string
			switch step {
			case obsWhyObject:
				object = objectOfFiring(o)
			case obsWhyWorkload:
				if w := workloadOf(o); w != objectOfFiring(o) {
					object = w
				}
			case obsWhyNode:
				node := o.Node
				if o.Kind == "Node" {
					node = firstOf(node, o.Name)
				}
				if node == "" || o.Kind == "Node" {
					continue
				}
				object = "Node/" + node
			}
			for _, l := range open {
				if same(l, object) || step == obsWhyNode && l.CorrelationKey == issues.NodeKey(in.Cluster, strings.TrimPrefix(object, "Node/")) {
					return observationCase{CoverCase: cover(l), object: objectOfFiring(o), why: step}, true, nil
				}
			}
		}
	}
	return observationCase{}, false, nil
}

// OpenForObservation opens the case of a trend or an anomaly, or joins the
// one open on one of its objects, their workloads or their nodes
// (decisions 19 and 20). It returns the case's id as people read it, its
// number, and whether it was open already. The same observation again is
// held by its case; once it is an error its case is P1. The Alert
// diagnosis job is started by Lestrade, not here.
func (s *Service) OpenForObservation(ctx context.Context, in ObservationInput) (string, int, bool, error) {
	in.Cluster, in.Key = strings.TrimSpace(in.Cluster), strings.TrimSpace(in.Key)
	if in.Cluster == "" || in.Key == "" || len(in.Objects) == 0 {
		return "", 0, false, fmt.Errorf("%w: an anomaly or a trend names its cluster, its key and an object", ErrInvalid)
	}
	c, found, err := s.openCaseOf(ctx, in)
	if err != nil {
		return "", 0, false, err
	}
	if found {
		if err := s.joinObservation(ctx, c, in); err != nil {
			s.o.Logger.Warn("an anomaly or a trend could not join its open case: it opens its own", "cluster", in.Cluster, "key", in.Key, "case", c.ID, "err", err)
		} else {
			return c.ID, c.Number, true, nil
		}
	}
	name := observationName(in)
	object := objectOfFiring(in.Objects[0])
	p := observationPriority(in.Severity)
	typ := issues.TypePerformance
	if in.what() == "trend" {
		typ = issues.TypeCapacity
	}
	nc := NewCase{FromAlert: &AlertInput{Cluster: in.Cluster, Key: in.Key, Name: clip(name, 200), Severity: in.Severity, Object: object, Summary: observationDetail(in)},
		Priority: &p, Type: typ}
	op := opener{issue: ewCaller, actor: issues.ActorOf(ewCaller.Person), who: ewWho,
		opened: fmt.Sprintf("Opened by Lestrade, the watch (no AI): the %s %s on %s", in.what(), clip(firstOf(in.Title, in.Check), 200), objectsWords(in.Objects)),
		what:   fmt.Sprintf("by Lestrade (no AI) from the %s %s on %s", in.what(), clip(firstOf(in.Title, in.Check), 200), objectsWords(in.Objects))}
	info, analyse, err := s.open(ctx, nc, op)
	if err != nil {
		return "", 0, false, err
	}
	if analyse {
		s.startAnalysis(ctx, info.Number, op.actor)
		s.launch(info)
	}
	return info.ID, info.Number, false, nil
}

// JoinOpen adds an anomaly to the case open on one of its objects, their
// workloads or their nodes as its evidence, confirmed or not, and starts
// nothing more (decision 19). joined is false, with no case, when none is
// open there.
func (s *Service) JoinOpen(ctx context.Context, in ObservationInput) (string, bool, error) {
	in.Cluster, in.Key = strings.TrimSpace(in.Cluster), strings.TrimSpace(in.Key)
	if in.Cluster == "" || in.Key == "" || len(in.Objects) == 0 {
		return "", false, fmt.Errorf("%w: an anomaly or a trend names its cluster, its key and an object", ErrInvalid)
	}
	c, found, err := s.openCaseOf(ctx, in)
	if err != nil || !found {
		return "", false, err
	}
	if err := s.joinObservation(ctx, c, in); err != nil {
		return "", false, err
	}
	return c.ID, true, nil
}

// joinObservation adds an observation to an open case as its evidence: a
// row of its signals, its seen count up one, a line of its history and
// the audit log, as an early warning's join. The case it opened, or that
// holds it, takes it again as nothing new; an error raises it to P1.
func (s *Service) joinObservation(ctx context.Context, c observationCase, in ObservationInput) error {
	by := issues.ActorOf(ewCaller.Person)
	name := clip(observationName(in), 200)
	res := issues.SignalHeld
	raised := false
	r, err := s.apply(ctx, c.Number, by, func(tx *issues.Tx, r *issues.Case) error {
		if !r.Status.Open() {
			return fmt.Errorf("%w: %s is closed", ErrState, caseID(c.Number))
		}
		res, raised = issues.SignalHeld, false
		if !c.own {
			res = issues.AttachSignal(r, issues.Signal{Cluster: in.Cluster, Key: in.Key, Name: name, Object: c.object,
				ByKey: ewCaller.ID, By: ewCaller.Name, Why: observationWhy(in, c.why)}, tx.Now())
			if res == issues.SignalRefused || res == issues.SignalFull {
				return fmt.Errorf("%w: %s takes no more evidence", ErrState, caseID(c.Number))
			}
		}
		if in.Severity == "error" && r.Priority > observationPriority("error") {
			r.Priority, r.PriorityBy, raised = observationPriority("error"), "alert", true
		}
		return nil
	})
	if err != nil {
		return err
	}
	text := name + bracketed(c.object)
	if res == issues.SignalAttached {
		why := observationWhy(in, c.why)
		s.note(ctx, c.Number, Event{At: s.now(), What: fmt.Sprintf("%s attached: %s", text, why), By: by})
		s.record(audit.Event{Action: ActionAttach, Who: ewWho, Cluster: r.Cluster, Target: caseID(c.Number), Outcome: audit.OutcomeOK,
			Detail: fmt.Sprintf("the %s %s attached to case %s: %s", in.what(), text, caseID(c.Number), why)})
	}
	if raised {
		s.note(ctx, c.Number, Event{At: s.now(), What: fmt.Sprintf("P1: %s is now an error", text), By: by})
	}
	return nil
}

// observationWhy says why an observation joined a case: "a trend on the
// same workload".
func observationWhy(in ObservationInput, why string) string {
	if in.Number != "" {
		return in.what() + " " + in.Number + ", " + why
	}
	if in.what() == "anomaly" {
		return "an anomaly " + why
	}
	return "a trend " + why
}

// observationDetail is the case's detail: what was found, on what basis,
// what to check first and every object it is about.
func observationDetail(in ObservationInput) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(in.Sentence))
	if in.Basis != "" {
		b.WriteString("\n\n" + strings.TrimSpace(in.Basis))
	}
	if len(in.Checks) > 0 {
		b.WriteString("\n\nCheck first:")
		for i, c := range in.Checks {
			fmt.Fprintf(&b, "\n%d. %s", i+1, c)
		}
	}
	if len(in.Objects) > 1 {
		b.WriteString("\n\nObjects:")
		for _, o := range in.Objects {
			b.WriteString("\n- " + objectOfFiring(o))
			if o.Node != "" && o.Kind != "Node" {
				b.WriteString(" on node " + o.Node)
			}
		}
	}
	if !in.Began.IsZero() {
		b.WriteString("\n\nBegan " + in.Began.UTC().Format("2006-01-02 15:04") + " UTC.")
	}
	if in.Check != "" {
		b.WriteString("\n\nCheck " + in.Check + ", found by Lestrade, the watch (no AI)" + numberedAs(in.what(), in.Number) + ".")
	}
	return clip(b.String(), MaxDetail)
}

// numberedAs names what opened a case as Observability › Anomalies lists
// it: ", as anomaly A-12"; "" when it has no number.
func numberedAs(what, number string) string {
	if number == "" {
		return ""
	}
	return ", as " + what + " " + number
}

// Spans are the spans the cases on the objects were open in, within from
// to to (decision 14: left out of a profile): a case about one of them,
// their workloads or their nodes, from when it opened to when it closed,
// or to to while it is open; each with the case's id.
func (s *Service) Spans(ctx context.Context, cluster string, objs []firetest.Object, from, to time.Time) ([]stats.Span, error) {
	on, err := s.SpansOn(ctx, cluster, from, to)
	if err != nil {
		return nil, err
	}
	return on(objs...), nil
}

// SpansOn reads the cluster's cases open within from to to once, and gives
// what finds their spans on objects, as Spans does: the profiles' nightly
// pass asks it of every object of a cluster.
func (s *Service) SpansOn(ctx context.Context, cluster string, from, to time.Time) (func(...firetest.Object) []stats.Span, error) {
	lines, err := s.o.Issues.Index(ctx)
	if err != nil {
		return nil, err
	}
	on := map[string][]stats.Span{}
	for _, l := range lines {
		if l.Cluster != cluster {
			continue
		}
		began, ended := l.Created, to
		if l.ClosedAt != nil && !l.Open() {
			ended = *l.ClosedAt
		}
		if began.Before(from) {
			began = from
		}
		if ended.After(to) {
			ended = to
		}
		if !ended.After(began) {
			continue
		}
		k := strings.ToLower(normObject(l.Object))
		on[k] = append(on[k], stats.Span{From: began.UTC(), To: ended.UTC(), Reason: stats.SpanCase, Ref: caseID(l.Number)})
	}
	return func(objs ...firetest.Object) []stats.Span {
		var out []stats.Span
		seen := map[string]bool{}
		for _, o := range objs {
			node := o.Node
			if o.Kind == "Node" {
				node = firstOf(node, o.Name)
			}
			names := []string{objectOfFiring(o), workloadOf(o)}
			if node != "" {
				names = append(names, "Node/"+node)
			}
			for _, n := range names {
				k := strings.ToLower(normObject(n))
				if n == "" || seen[k] {
					continue
				}
				seen[k] = true
				out = append(out, on[k]...)
			}
		}
		slices.SortFunc(out, func(a, b stats.Span) int { return a.From.Compare(b.From) })
		return out
	}, nil
}
