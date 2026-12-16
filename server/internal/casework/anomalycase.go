package casework

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/issues"
)

// --- The case of an anomaly a person or Wiggins opens (after M3, the
// owner, December 16, 2026) ---
//
// A confirmed anomaly with no open case starts no case by itself: Wiggins
// triages it, and in Live a verdict of case opens one; a person may open
// one from Observability › Anomalies. Either opens it as Lestrade opens a
// trend's (OpenForObservation), at the priority given, with the anomaly's
// key as its source, so the snapshot and the analysis go as for any case.
// Where a case is open on the anomaly, its object, its workload or its
// node already, none is opened.

// AnomalyOpener is who opens an anomaly's case: a person, or Wiggins.
type AnomalyOpener struct {
	// Person is who opened it; nil is Wiggins.
	Person *Caller
	// Priority is the case's, 0 for P0 to 4; nil is P3.
	Priority *int
	// Title is the case's title; "" names it from the anomaly.
	Title string
	// Why is what the case's history says of why: Wiggins' reason.
	Why string
}

// wigginsCaller and wigginsWho are Wiggins opening a case, as the cases
// and the audit log name it.
var (
	wigginsCaller = issues.Caller{Person: issues.Person{ID: "system:wiggins", Name: "Wiggins (AI triage)", System: true}, Operator: true}
	wigginsWho    = audit.Who{Subject: "221b", Name: "Wiggins (AI triage)"}
)

// AnomalyPriority is an anomaly's case's priority when none is given: P3.
const AnomalyPriority = 3

// OpenForAnomaly opens the case of an anomaly for a person or for Wiggins.
// It returns the case as people read it and its number; existing is true,
// with nothing opened, when a case is open on the anomaly, one of its
// objects, their workloads or their nodes already.
func (s *Service) OpenForAnomaly(ctx context.Context, in ObservationInput, by AnomalyOpener) (caseKey string, number int, existing bool, err error) {
	in.Cluster, in.Key = strings.TrimSpace(in.Cluster), strings.TrimSpace(in.Key)
	if in.Cluster == "" || in.Key == "" || len(in.Objects) == 0 {
		return "", 0, false, fmt.Errorf("%w: an anomaly names its cluster, its key and an object", ErrInvalid)
	}
	if c, found, err := s.openCaseOf(ctx, in); err != nil {
		return "", 0, false, err
	} else if found {
		return c.ID, c.Number, true, nil
	}
	p := AnomalyPriority
	if by.Priority != nil {
		p = *by.Priority
	}
	if p < 0 || p > 4 {
		return "", 0, false, fmt.Errorf("%w: a case's priority is P0 to P4", ErrInvalid)
	}
	name := observationName(in)
	if t := strings.TrimSpace(by.Title); t != "" {
		name = t
	}
	detail := observationDetail(in)
	if w := strings.TrimSpace(by.Why); w != "" {
		detail += "\n\nWiggins' triage: " + w
	}
	what := clip(firstOf(in.Title, in.Check), 200)
	op := opener{issue: wigginsCaller, actor: issues.ActorOf(wigginsCaller.Person), who: wigginsWho,
		opened: fmt.Sprintf("Opened by Wiggins (AI triage) from the anomaly %s on %s", what, objectsWords(in.Objects)),
		what:   fmt.Sprintf("by Wiggins (AI triage) from the anomaly %s on %s", what, objectsWords(in.Objects))}
	if c := by.Person; c != nil {
		op = opener{issue: c.issue(), actor: c.actor(), who: who(c.Person), from: c.From,
			opened: fmt.Sprintf("Opened by %s from the anomaly %s on %s", c.Label(), what, objectsWords(in.Objects)),
			what:   fmt.Sprintf("by %s from the anomaly %s on %s", c.Label(), what, objectsWords(in.Objects))}
	}
	nc := NewCase{FromAlert: &AlertInput{Cluster: in.Cluster, Key: in.Key, Name: clip(name, 200), Severity: in.Severity, Object: objectOfFiring(in.Objects[0]), Summary: detail},
		Priority: &p, Type: issues.TypePerformance}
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

// --- A case closed as not a problem (after M3) ---

// ClosedHook hears a case a person closed, with its outcome, who and when:
// Wiggins learns from a case it opened that a person closed as not a
// problem.
type ClosedHook func(ctx context.Context, caseKey string, outcome issues.Outcome, by string, at time.Time)

type closedRef struct{ f ClosedHook }

// SetClosedHook sets who hears the cases people close; nil hears none.
func (s *Service) SetClosedHook(f ClosedHook) {
	if f == nil {
		s.closedHook.Store(nil)
		return
	}
	s.closedHook.Store(&closedRef{f: f})
}

// tellClosed tells the hook a case was closed.
func (s *Service) tellClosed(ctx context.Context, caseKey string, outcome issues.Outcome, by string) {
	if r := s.closedHook.Load(); r != nil {
		r.f(context.WithoutCancel(ctx), caseKey, outcome, by, s.now())
	}
}
