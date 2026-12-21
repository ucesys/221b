package lestrade

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
)

// --- A person's actions on an anomaly (after M3, the owner, December 16,
// 2026) ---
//
// From Observability › Anomalies a person may open a case for an anomaly
// (no AI), ask for one Alert diagnosis run of it whatever the job's
// severity setting, dismiss it with a reason and restore it. What a person
// did is the outcome Wiggins learns from: kept with the anomaly's triage,
// and given back to Wiggins with the next triages of the same check.

// The refusals of the actions.
var (
	// ErrActionRefused is an action that is refused, in its own words.
	ErrActionRefused = errors.New("refused")
	// ErrNoTriageKept is a console that keeps no triages.
	ErrNoTriageKept = errors.New("this console keeps no triages")
)

// refusal is ErrActionRefused in its own words.
type refusal string

func (r refusal) Error() string        { return string(r) }
func (r refusal) Is(target error) bool { return target == ErrActionRefused }

// CaseExists is OpenCase's refusal where a case is open on the anomaly, its
// object, its workload or its node: the case to go to.
type CaseExists struct {
	Case   string
	Number int
}

func (e CaseExists) Error() string {
	return "a case is open on this anomaly's object, its workload or its node already: " + e.Case
}
func (e CaseExists) Is(target error) bool { return target == ErrActionRefused }

// latestAnswered is an anomaly's newest answered triage; false for none.
func (w *Watch) latestAnswered(ctx context.Context, id string) (Triage, bool) {
	store := w.triages()
	if store == nil {
		return Triage{}, false
	}
	list, err := store.TriagesOf(ctx, id)
	if err != nil {
		return Triage{}, false
	}
	for _, t := range list {
		if t.State == TriageAnswered {
			return t, true
		}
	}
	return Triage{}, false
}

// learn keeps a person's outcome with the anomaly's newest answered
// triage, with whether it goes against its verdict; nothing when the
// anomaly was not triaged, or the outcome says nothing of its verdict.
func (w *Watch) learn(ctx context.Context, id, kind, by, caseKey string, at time.Time, only func(verdict string) bool) {
	t, ok := w.latestAnswered(ctx, id)
	if !ok || only != nil && !only(t.Verdict) {
		return
	}
	o := TriageOutcome{Kind: kind, Overruled: Overrules(t.Verdict, kind), By: by, At: at, Case: caseKey}
	if err := w.triages().AddOutcome(ctx, t.ID, o); err != nil {
		w.o.Logger.Warn("a person's outcome cannot be kept with its triage", "triage", t.ID, "err", err)
	}
}

// anomalyOf reads an anomaly of kind anomaly for an action.
func (w *Watch) actionAnomaly(ctx context.Context, id string) (Anomaly, error) {
	if w.o.Anomalies == nil {
		return Anomaly{}, ErrNoTriageKept
	}
	a, ok, err := w.o.Anomalies.Anomaly(ctx, id)
	if err != nil {
		return a, err
	}
	if !ok || a.Kind != AlertKindAnomaly {
		return a, refusal("no anomaly has this id")
	}
	return a, nil
}

// OpenCase opens a case for an anomaly for a person, with no AI: as Lestrade
// opens a trend's, at P3, with its evidence snapshot, the anomaly linked to
// it. Where a case is open on the anomaly, its object, its workload or its
// node, it is refused with that case (CaseExists). A case opened from one
// Wiggins dismissed or watched is an outcome it learns from.
func (w *Watch) OpenCase(ctx context.Context, id string, by casework.Caller) (string, int, error) {
	a, err := w.actionAnomaly(ctx, id)
	if err != nil {
		return "", 0, err
	}
	if w.o.ObservationCases == nil {
		return "", 0, refusal("the cases are not running on this console")
	}
	if a.Case != "" {
		if n, ok := caseNumberOf(a.Case); ok {
			return "", 0, CaseExists{Case: a.Case, Number: n}
		}
	}
	in := w.observation(&a, a.Check, nil, a.Severity)
	key, n, existing, err := w.o.ObservationCases.OpenForAnomaly(ctx, in, casework.AnomalyOpener{Person: &by})
	if err != nil {
		return "", 0, err
	}
	if existing {
		return "", 0, CaseExists{Case: key, Number: n}
	}
	now := w.o.Now().UTC()
	if err := w.o.Anomalies.SetAnomalyCase(ctx, a.ID, key, false); err != nil {
		w.o.Logger.Warn("an anomaly's case cannot be kept", "anomaly", a.ID, "err", err)
	}
	a.Case = key
	scrape := time.Duration(0)
	if _, sc, err := w.querier(ctx, a.Cluster); err == nil {
		scrape = sc
	}
	snap := findingCharts(&a, nil, casework.EvidenceAnomaly, scrape, now)
	for i := range snap {
		snap[i].By = by.Label()
	}
	w.snapshot(ctx, a.Cluster, key, snap)
	w.learn(ctx, a.ID, OutcomeCaseOpened, by.Label(), key, now, func(v string) bool { return v == VerdictWatch || v == VerdictDismiss })
	return key, n, nil
}

// caseNumberOf reads C-12.
func caseNumberOf(id string) (int, bool) {
	rest, ok := strings.CutPrefix(id, "C-")
	if !ok || rest == "" {
		return 0, false
	}
	n := 0
	for _, c := range rest {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// Diagnose starts one Alert diagnosis run of an anomaly a person asked for,
// whatever the job's severity setting, within its budget, once at a time;
// the run shows on the row as the diagnoses do. It is refused with the
// reason when the job is off or its budget spent.
func (w *Watch) Diagnose(ctx context.Context, id string) error {
	a, err := w.actionAnomaly(ctx, id)
	if err != nil {
		return err
	}
	if w.o.DiagnoseAsked == nil {
		return refusal("the jobs are not running on this console")
	}
	key := AnomalyKey(a.Kind, a.Cluster, a.ID)
	ev := jobs.Event{Kind: jobs.EventAlert, Cluster: a.Cluster, Key: key, Ref: key, Severity: a.Severity,
		Label: fmt.Sprintf("Anomaly %s on %s at %s, diagnosis asked by a person", a.Check, a.Object.Name, stamp(a.Began, w.o.Location)),
		Data: jobs.Alert{Cluster: a.Cluster, Key: a.Kind + ":" + a.ID, Kind: a.Kind, ObjectKind: a.Object.Kind, Severity: a.Severity, Name: a.Object.Name,
			Namespace: a.Object.Namespace, Node: a.Object.Node, Status: "Anomaly", Reason: a.Check, Message: strings.TrimSpace(a.Sentence + " " + a.Finding.Basis)}}
	if err := w.o.DiagnoseAsked(ctx, ev); err != nil {
		return refusal(jobs.DiagnoseRefusal(err))
	}
	if err := w.o.Anomalies.AnomalyDiagnosed(ctx, a.ID, w.o.Now().UTC()); err != nil {
		w.o.Logger.Warn("when an anomaly's diagnosis started cannot be kept", "anomaly", a.ID, "err", err)
	}
	return nil
}

// MaxDismissReason bounds what a person writes of a dismissal's reason, in
// bytes.
const MaxDismissReason = 1000

// Dismiss dismisses an anomaly for a person, open or ended (MX-70), for a
// reason of a kind (a Dismiss constant; "" is DismissOther), with their own
// words, which only DismissOther needs: it is listed only behind Show
// dismissed. A dismissal is an outcome Wiggins learns from, and one as
// Expected for this workload teaches its profile too (MX-46) and sets its
// risk to low, with who marked it and when (MX-68): the highest it reached
// stays.
func (w *Watch) Dismiss(ctx context.Context, id, by, kind, reason string) (Dismissal, error) {
	reason = strings.TrimSpace(reason)
	if kind == "" {
		kind = DismissOther
	}
	words, known := dismissWords[kind]
	if !known {
		return Dismissal{}, refusal(fmt.Sprintf("%q is no kind of reason: it is normal, accepted, too-small or other", kind))
	}
	if reason == "" && words == "" {
		return Dismissal{}, refusal("say why it is dismissed")
	}
	if len(reason) > MaxDismissReason {
		return Dismissal{}, refusal(fmt.Sprintf("keep the reason under %d characters", MaxDismissReason))
	}
	switch {
	case words != "" && reason != "":
		reason = words + ": " + reason
	case words != "":
		reason = words + "."
	}
	a, err := w.actionAnomaly(ctx, id)
	if err != nil {
		return Dismissal{}, err
	}
	store := w.triages()
	if store == nil {
		return Dismissal{}, ErrNoTriageKept
	}
	// One Wiggins dismissed that still needs a person, rated high, is
	// theirs to dismiss (MX-70): their dismissal takes the place of
	// Wiggins'.
	now := w.o.Now().UTC()
	if a.Dismissed != nil && !HeldForAPerson(a, now) {
		return Dismissal{}, refusal("this anomaly is dismissed already")
	}
	d := Dismissal{At: now, By: by, ByKind: DismissedByPerson, Reason: reason, ReasonKind: kind}
	done, err := store.DismissAnomaly(ctx, a.ID, d)
	if err != nil {
		return Dismissal{}, err
	}
	if !done {
		return Dismissal{}, refusal("this anomaly is dismissed already")
	}
	if d.expected() {
		// Kept again at its next look when this fails: rate keeps a
		// person's mark.
		if err := w.o.Anomalies.SetAnomalyRisk(ctx, a.ID, MarkedRisk(d, w.o.Location)); err != nil {
			w.o.Logger.Warn("a marked anomaly's risk cannot be set to low: its next look does", "anomaly", a.ID, "err", err)
		}
	}
	w.learn(ctx, a.ID, OutcomeDismissed, by, "", d.At, nil)
	return d, nil
}

// Restore restores a dismissed anomaly for a person: it is listed again.
// A restore of one Wiggins dismissed is an outcome it learns from. It says
// what the dismissal was.
func (w *Watch) Restore(ctx context.Context, id, by string) (Dismissal, error) {
	a, err := w.actionAnomaly(ctx, id)
	if err != nil {
		return Dismissal{}, err
	}
	store := w.triages()
	if store == nil {
		return Dismissal{}, ErrNoTriageKept
	}
	if a.Dismissed == nil {
		return Dismissal{}, refusal("this anomaly is not dismissed: there is nothing to restore")
	}
	d, done, err := store.RestoreAnomaly(ctx, a.ID)
	if err != nil {
		return Dismissal{}, err
	}
	if !done {
		return Dismissal{}, refusal("this anomaly is not dismissed: there is nothing to restore")
	}
	if d.ByKind == DismissedByWiggins {
		w.learn(ctx, a.ID, OutcomeRestored, by, "", w.o.Now().UTC(), func(v string) bool { return v == VerdictDismiss })
	}
	return d, nil
}

// lift undoes a person's Expected on an anomaly harmed since (MX-68), as
// Restore does, by Lestrade: it is listed again, and the audit log says
// what harmed it. It says whether the anomaly is no longer dismissed.
func (w *Watch) lift(ctx context.Context, a *Anomaly, h Harm) bool {
	store := w.triages()
	if store == nil {
		return false
	}
	d, done, err := store.RestoreAnomaly(ctx, a.ID)
	if err != nil {
		w.o.Logger.Warn("a marked anomaly that was harmed cannot be listed again: the next look tries again", "anomaly", a.ID, "err", err)
		return false
	}
	a.Dismissed = nil
	if !done {
		return true
	}
	if w.o.Audit != nil {
		w.o.Audit.Record(audit.Event{Action: ActionAnomalyRestore, Who: Who, Cluster: a.Cluster, Target: "anomaly:" + a.ID, Outcome: audit.OutcomeOK,
			Detail: fmt.Sprintf("anomaly %s restored by Lestrade (no AI), dismissed by %s: %s — harmed since: %s — %s", a.Named(), d.By, d.ReasonWords(), h.Words(), a.Sentence)})
	}
	return true
}

// TriagesOf are an anomaly's triages, the newest first.
func (w *Watch) TriagesOf(ctx context.Context, id string) ([]Triage, error) {
	store := w.triages()
	if store == nil {
		return nil, nil
	}
	return store.TriagesOf(ctx, id)
}

// LatestTriages are the newest triage of each anomaly named.
func (w *Watch) LatestTriages(ctx context.Context, ids []string) (map[string]Triage, error) {
	store := w.triages()
	if store == nil {
		return map[string]Triage{}, nil
	}
	return store.LatestTriages(ctx, ids)
}

// CaseClosed hears a case a person closed (casework.ClosedHook): one that
// Wiggins opened, closed as not a problem, is an outcome it learns from.
func (w *Watch) CaseClosed(ctx context.Context, caseKey string, outcome issues.Outcome, by string, at time.Time) {
	store := w.triages()
	if store == nil || outcome.Canonical() != issues.OutcomeNoAction {
		return
	}
	list, err := store.TriagesOfCase(ctx, caseKey)
	if err != nil {
		w.o.Logger.Warn("the triages of a closed case cannot be read", "case", caseKey, "err", err)
		return
	}
	for _, t := range list {
		if t.Verdict != VerdictCase {
			continue
		}
		o := TriageOutcome{Kind: OutcomeClosedNotAProblem, Overruled: true, By: by, At: at, Case: caseKey}
		if err := store.AddOutcome(ctx, t.ID, o); err != nil {
			w.o.Logger.Warn("a closed case's outcome cannot be kept with its triage", "triage", t.ID, "err", err)
		}
	}
}
