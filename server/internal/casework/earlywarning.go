package casework

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/issues"
)

// The case of an early warning (Phase 14 M2, MX-23; docs/observability.md,
// "How it reaches people"): opened the moment the warning is raised, so
// that there is a place for the diagnosis, or joined where a case is open
// on the warning's object or its node.
//
// This file holds the type the parts of M2 agreed on (the contract
// commit): lestrade.CaseOpener names it. Opening is this package's own
// work, as *Service's method OpenForEarlyWarning, of the shape
// lestrade.CaseOpener gives, modelled on openForAlert.

// EarlyWarningInput is what an early warning opens or joins a case with.
type EarlyWarningInput struct {
	// Cluster is the cluster's id.
	Cluster string
	// Key is the warning's alert key, early-warning:<cluster>/<id>, where
	// id is the warning's first firing's alert_history_id: the key the
	// Alert diagnosis job's run and the acknowledgment take too.
	Key string
	// Number is what people call the warning by, A-123; "" for none.
	Number string
	// Check is the signature's check name (engine.fabric-drop), Title its
	// title.
	Check string
	Title string
	// Severity is the signature's: error or warning.
	Severity string
	// Sentence is what happened, Basis what it has meant before, and
	// Checks what to look at first, as the warning says them.
	Sentence string
	Basis    string
	Checks   []string
	// Objects are what it fired on, all of them for a grouped warning;
	// the case is joined where one is open on any of them or their nodes.
	Objects []firetest.Object
	// KnownIssue is the signature's known issue (KI-12); "" for none.
	KnownIssue string
	// Began is the warning's first firing.
	Began time.Time
}

// ewCaller and ewWho are Lestrade, the watch, opening a case: no agent and
// no AI, as the cases and the audit log name it (MX-21).
var (
	ewCaller = issues.Caller{Person: issues.Person{ID: "system:lestrade", Name: "Lestrade (no AI)", System: true}, Operator: true}
	ewWho    = audit.Who{Subject: "221b", Name: "Lestrade (no AI)"}
)

// Why an early warning joined an open case.
const (
	ewWhyObject = "an early warning on the same object"
	ewWhyNode   = "an early warning on the same node"
)

// earlyWarningPriority is the priority of an early warning's case: P1 for
// a signature of severity error, P2 for one of warning. A warning
// predicts a failure that has not happened yet, so it is not the P0 of an
// alert still going (AlertPriority), and it is not below what a person
// should look at today.
func earlyWarningPriority(severity string) int {
	if severity == "error" {
		return 1
	}
	return 2
}

// objectOfFiring is a firing's object as the cases name objects:
// "analytics/Pod/executor-3", "Node/w-07".
func objectOfFiring(o firetest.Object) string {
	if o.Kind == "" || o.Name == "" {
		return ""
	}
	if o.Namespace == "" || o.Kind == "Node" {
		return o.Kind + "/" + o.Name
	}
	return o.Namespace + "/" + o.Kind + "/" + o.Name
}

// OpenForEarlyWarning opens the case of an early warning (MX-23), or adds
// it as evidence to the case already open on one of its objects or their
// nodes, as an alert of a pod joins its node's case (CF-117). It returns
// the case's id as people read it (C-12) and its number, and joined is
// true when the case was open already. A signature that is a known issue
// records each warning on it: the case is created closed as the known
// issue, as a New Case naming one is (CF-12). The case's analysis starts
// as any case's does; the Alert diagnosis job is started by the warning
// itself (lestrade), not here.
func (s *Service) OpenForEarlyWarning(ctx context.Context, in EarlyWarningInput) (string, int, bool, error) {
	in.Cluster, in.Key = strings.TrimSpace(in.Cluster), strings.TrimSpace(in.Key)
	if in.Cluster == "" || in.Key == "" || len(in.Objects) == 0 {
		return "", 0, false, fmt.Errorf("%w: an early warning names its cluster, its key and an object", ErrInvalid)
	}
	title := firstOf(strings.TrimSpace(in.Title), in.Check)
	name := "Early warning: " + title
	covers, err := s.AlertCovers(ctx, in.Cluster)
	if err != nil {
		return "", 0, false, err
	}
	// A case open on one of its objects, else on one of their nodes.
	for _, why := range []string{ewWhyObject, ewWhyNode} {
		for _, o := range in.Objects {
			var c CoverCase
			found := false
			switch why {
			case ewWhyObject:
				if list := covers.For(in.Key, objectOfFiring(o)); len(list) > 0 {
					c, found = list[0], true
				}
			case ewWhyNode:
				if o.Node != "" {
					c, found = covers.Node(in.Cluster, o.Node)
				}
			}
			if !found {
				continue
			}
			res, err := s.attachEarlyWarning(ctx, c.Number, in, name, objectOfFiring(o), why)
			if err != nil {
				s.o.Logger.Warn("an early warning could not join its open case: it opens its own", "cluster", in.Cluster, "warning", in.Key, "case", c.ID, "err", err)
				continue
			}
			if res == issues.SignalAttached || res == issues.SignalHeld {
				return c.ID, c.Number, true, nil
			}
		}
	}
	object := objectOfFiring(in.Objects[0])
	p := earlyWarningPriority(in.Severity)
	nc := NewCase{FromAlert: &AlertInput{Cluster: in.Cluster, Key: in.Key, Name: clip(name, 200), Severity: in.Severity, Object: object, Summary: earlyWarningDetail(in)},
		Priority: &p, Type: issues.TypeAvailability, KnownIssue: strings.TrimSpace(in.KnownIssue)}
	op := opener{issue: ewCaller, actor: issues.ActorOf(ewCaller.Person), who: ewWho,
		opened: fmt.Sprintf("Opened by Lestrade, the watch (no AI): the early warning %s fired on %s", clip(title, 200), objectsWords(in.Objects)),
		what:   fmt.Sprintf("by Lestrade (no AI) from the early warning %s on %s", clip(title, 200), objectsWords(in.Objects))}
	info, analyse, err := s.open(ctx, nc, op)
	if err != nil && nc.KnownIssue != "" && (errors.Is(err, ErrInvalid) || errors.Is(err, ErrNotFound)) {
		// A known issue that is no more (removed since the signature named
		// it) does not keep the warning from its case.
		s.o.Logger.Warn("an early warning's known issue cannot take it: it opens a case of its own", "cluster", in.Cluster, "warning", in.Key, "known", nc.KnownIssue, "err", err)
		nc.KnownIssue = ""
		info, analyse, err = s.open(ctx, nc, op)
	}
	if err != nil {
		return "", 0, false, err
	}
	if analyse {
		s.startAnalysis(ctx, info.Number, op.actor)
		s.launch(info)
	}
	return info.ID, info.Number, false, nil
}

// earlyWarningDetail is the case's detail: what happened, what it has
// meant before, what to check first and every object it fired on.
func earlyWarningDetail(in EarlyWarningInput) string {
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
		b.WriteString("\n\nObjects in this warning:")
		for _, o := range in.Objects {
			b.WriteString("\n- " + objectOfFiring(o))
			if o.Node != "" && o.Kind != "Node" {
				b.WriteString(" on node " + o.Node)
			}
		}
	}
	if in.Check != "" {
		b.WriteString("\n\nSignature " + in.Check + ", raised by Lestrade, the watch (no AI).")
	}
	return clip(b.String(), MaxDetail)
}

// objectsWords names a warning's objects: the one, or the first and how
// many more.
func objectsWords(list []firetest.Object) string {
	if len(list) == 0 {
		return "nothing"
	}
	first := objectOfFiring(list[0])
	if len(list) == 1 {
		return first
	}
	return fmt.Sprintf("%s and %d more", first, len(list)-1)
}

// attachEarlyWarning attaches an early warning to an open case as its
// evidence, as attachAlert does an alert (CF-117): a row of the case's
// signals, its seen count up one, a line of its history and the audit
// log.
func (s *Service) attachEarlyWarning(ctx context.Context, n int, in EarlyWarningInput, name, object, why string) (issues.Attach, error) {
	by := issues.ActorOf(ewCaller.Person)
	res := issues.SignalHeld
	r, err := s.apply(ctx, n, by, func(tx *issues.Tx, r *issues.Case) error {
		if !r.Status.Open() {
			return fmt.Errorf("%w: %s is closed", ErrState, caseID(n))
		}
		res = issues.AttachSignal(r, issues.Signal{Cluster: in.Cluster, Key: in.Key, Name: clip(name, 200), Object: object,
			ByKey: ewCaller.ID, By: ewCaller.Name, Why: why}, tx.Now())
		return nil
	})
	if err != nil || res != issues.SignalAttached {
		return res, err
	}
	text := clip(name, 200) + bracketed(object)
	s.note(ctx, n, Event{At: s.now(), What: fmt.Sprintf("Early warning %s attached: %s", text, why), By: by})
	s.record(audit.Event{Action: ActionAttach, Who: ewWho, Cluster: r.Cluster, Target: caseID(n), Outcome: audit.OutcomeOK,
		Detail: fmt.Sprintf("the early warning %s attached to case %s: %s", text, caseID(n), why)})
	return res, nil
}
