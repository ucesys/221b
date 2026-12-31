package lestrade

import (
	"context"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
)

// --- Anomaly triage (after M3, the owner, December 16, 2026) ---
//
// A confirmed anomaly with no open case on its object, judged by a usable
// profile, is triaged by Wiggins, a light agent with no tools, in the
// Anomaly triage job: case, watch or dismiss. Each triage is a row of
// anomaly_triages, kept with its anomaly; what a person did that says
// whether Wiggins was right is a row of anomaly_triage_outcomes; and an
// anomaly dismissed, by a person or by Wiggins, says so in its row of
// metric_anomalies and is listed only behind Show dismissed.

// The states of a triage (anomaly_triages.state).
const (
	// TriageWaiting: to be asked, or its provider did not answer (Error
	// says so): the next steady look starts it again.
	TriageWaiting = "waiting"
	// TriageAsked: handed to the job, or a run is on it.
	TriageAsked = "asked"
	// TriageAnswered: Wiggins gave a verdict that checked.
	TriageAnswered = "answered"
	// TriageFailed: Wiggins could not answer: two answers did not check.
	TriageFailed = "failed"
	// TriageCapped: not asked, a cap was reached (Error says which): the
	// anomaly is only listed.
	TriageCapped = "capped"
)

// The verdicts (anomaly_triages.verdict).
const (
	VerdictCase    = "case"
	VerdictWatch   = "watch"
	VerdictDismiss = "dismiss"
)

// The kinds of a person's outcome (anomaly_triage_outcomes.outcome_kind).
const (
	// OutcomeDismissed: a person dismissed the anomaly.
	OutcomeDismissed = "dismissed"
	// OutcomeCaseOpened: a person opened a case from an anomaly Wiggins
	// dismissed or watched.
	OutcomeCaseOpened = "case-opened"
	// OutcomeRestored: a person restored an anomaly Wiggins dismissed.
	OutcomeRestored = "restored"
	// OutcomeClosedNotAProblem: a person closed a case Wiggins opened as
	// not a problem (the case's outcome noAction).
	OutcomeClosedNotAProblem = "closed-not-a-problem"
)

// Who dismissed an anomaly (metric_anomalies.dismissed_by_kind).
const (
	DismissedByPerson  = "person"
	DismissedByWiggins = "wiggins"
)

// WigginsName is how the records name Wiggins.
const WigginsName = "Wiggins"

// The audit log's actions of a person on an anomaly, and of a triage.
const (
	ActionAnomalyCase     = "anomaly.case"
	ActionAnomalyDiagnose = "anomaly.diagnose"
	ActionAnomalyDismiss  = "anomaly.dismiss"
	ActionAnomalyRestore  = "anomaly.restore"
	// ActionAnomalyTriage is a verdict a live triage acted on.
	ActionAnomalyTriage = "anomaly.triage"
)

// The kinds of a person's reason to dismiss (metric_anomalies.
// dismissed_reason_kind; MX-46).
const (
	// DismissNormal: Expected for this workload (MX-68; "normal" as it is
	// kept). Its risk is set to low, and the next nightly passes count the
	// anomaly's hours in the usual range (Abnormal).
	DismissNormal = "normal"
	// DismissAccepted: known and accepted.
	DismissAccepted = "accepted"
	// DismissTooSmall: too small to matter.
	DismissTooSmall = "too-small"
	// DismissOther: another reason, in the person's words.
	DismissOther = "other"
)

// dismissWords are the kinds in words; DismissOther has none of its own.
var dismissWords = map[string]string{DismissNormal: ExpectedWords, DismissAccepted: "Known and accepted", DismissTooSmall: "Too small to matter", DismissOther: ""}

// normalWordsBefore are the words DismissNormal was said in before MX-68,
// as the dismissals kept then begin.
const normalWordsBefore = "Normal for this workload"

// Dismissal is an anomaly's dismissal: when, by whom (a person by the
// label the records name them by, or Wiggins), and why: the reason in
// words, and for a person's its kind (a Dismiss constant; "" for one kept
// before the kinds were).
type Dismissal struct {
	At         time.Time
	By         string
	ByKind     string
	Reason     string
	ReasonKind string
}

// teaches says whether a dismissal teaches the profile: a person's, as
// Expected for this workload. Wiggins' teaches nothing.
func (d *Dismissal) teaches() bool {
	return d.expected()
}

// expected says whether a dismissal is a person's Expected for this
// workload, which sets the anomaly's risk to low (MX-68).
func (d *Dismissal) expected() bool {
	return d != nil && d.ByKind == DismissedByPerson && d.ReasonKind == DismissNormal
}

// ReasonWords are a dismissal's reason as people and Wiggins read it: one
// kept as Normal for this workload, before MX-68, in today's words.
func (d Dismissal) ReasonWords() string {
	if d.ReasonKind == DismissNormal {
		if rest, ok := strings.CutPrefix(d.Reason, normalWordsBefore); ok {
			return ExpectedWords + rest
		}
	}
	return d.Reason
}

// Triage is one triage of an anomaly: a row of anomaly_triages, with the
// outcomes a person gave since.
type Triage struct {
	// ID is its anomaly_triage_id; Anomaly the anomaly's alert_history_id.
	ID      string
	Anomaly string
	// Created is when it was made, Asked when it was last handed to the
	// job, Answered when Wiggins answered; nil before.
	Created  time.Time
	Asked    *time.Time
	Answered *time.Time
	// State is a Triage constant; Mode the job's then, pilot or live.
	State string
	Mode  string
	// The answer, checked: Verdict a Verdict constant, Reason why,
	// Confidence low, medium or high, and for a case its Title and
	// Priority (P2, P3 or P4).
	Verdict    string
	Reason     string
	Confidence string
	Title      string
	Priority   string
	// What it ran on and cost, how often it was asked, the run that asked
	// last (run-12), why it waits, failed or was capped, and the case a
	// live verdict opened (C-12).
	Model    string
	Provider string
	CostUSD  float64
	Attempts int
	RunKey   string
	Error    string
	Case     string
	// Second is the second opinion asked in a pilot; nil for none.
	Second *SecondVerdict
	// Outcomes are what people did since, the oldest first.
	Outcomes []TriageOutcome
}

// SecondVerdict is a second opinion: its verdict and why, what it ran on,
// or why it has none.
type SecondVerdict struct {
	Verdict  string
	Reason   string
	Model    string
	Provider string
	Error    string
}

// TriageOutcome is what a person did with a triaged anomaly.
type TriageOutcome struct {
	ID        string
	Kind      string
	Overruled bool
	By        string
	At        time.Time
	Case      string
}

// Overrules says whether a person's outcome goes against a verdict: a
// dismissal or a case closed as not a problem against a case; a case
// opened against a watch or a dismiss; a restore against a dismiss.
func Overrules(verdict, outcome string) bool {
	switch outcome {
	case OutcomeDismissed, OutcomeClosedNotAProblem:
		return verdict == VerdictCase
	case OutcomeCaseOpened:
		return verdict == VerdictWatch || verdict == VerdictDismiss
	case OutcomeRestored:
		return verdict == VerdictDismiss
	}
	return false
}

// PastTriage is an earlier triage of the same check on the same object or
// workload, with its anomaly's words, for Wiggins to learn from.
type PastTriage struct {
	Triage
	// Object is its anomaly's object, Began when it began, Sentence what
	// it said; Dismissed its dismissal now, nil for none.
	Object    firetest.Object
	Began     time.Time
	Sentence  string
	Dismissed *Dismissal
}

// PastDismissal is an anomaly of the same check on the same object or
// workload that a person dismissed and Wiggins never answered on, with the
// person's reason, for Wiggins to learn from (MX-46).
type PastDismissal struct {
	Object   firetest.Object
	Began    time.Time
	Sentence string
	Dismissal
}

// TriageCounts are the triages made since a moment, by state and verdict,
// with the outcomes people gave since and how often a second opinion
// agreed.
type TriageCounts struct {
	Verdicts  map[string]int
	Failed    int
	Waiting   int
	Capped    int
	Outcomes  int
	Overruled int
	Compared  int
	Agreed    int
}

// TriageStore keeps the triages, their outcomes and the anomalies'
// dismissals; PG and Memory implement it beside the anomalies.
type TriageStore interface {
	// AddTriage records a new triage, giving it its ID.
	AddTriage(ctx context.Context, t Triage) (Triage, error)
	// SaveTriage writes a triage's state, answer, cost and second opinion.
	SaveTriage(ctx context.Context, t Triage) error
	// Triage is one, with its outcomes; false when there is none.
	Triage(ctx context.Context, id string) (Triage, bool, error)
	// TriagesOf are an anomaly's triages, the newest first, with their
	// outcomes.
	TriagesOf(ctx context.Context, anomaly string) ([]Triage, error)
	// LatestTriages are the newest triage of each anomaly named that has
	// one.
	LatestTriages(ctx context.Context, anomalies []string) (map[string]Triage, error)
	// TriagedSince says whether an anomaly of the cluster's check on the
	// object, open or ended, was triaged at or after since.
	TriagedSince(ctx context.Context, cluster, check string, obj firetest.Object, since time.Time) (bool, error)
	// TriagesAsked counts the triages made at or after since that were
	// not capped: what the count cap counts.
	TriagesAsked(ctx context.Context, since time.Time) (int, error)
	// WaitingTriages are a cluster's triages waiting to be asked, or
	// asked before stale with no answer, of anomalies not ended.
	WaitingTriages(ctx context.Context, cluster string, stale time.Time) ([]Triage, error)
	// PastTriages are the answered triages of other anomalies of the
	// cluster's check on the object or its workload, the newest first, at
	// most limit.
	PastTriages(ctx context.Context, cluster, check string, obj firetest.Object, exclude string, limit int) ([]PastTriage, error)
	// PastDismissals are the other anomalies of the cluster's check on the
	// object or its workload that a person dismissed and that have no
	// answered triage, the newest dismissal first, at most limit.
	PastDismissals(ctx context.Context, cluster, check string, obj firetest.Object, exclude string, limit int) ([]PastDismissal, error)
	// TriagesOfCase are the triages whose live verdict opened a case.
	TriagesOfCase(ctx context.Context, caseKey string) ([]Triage, error)
	// AddOutcome keeps a person's outcome with a triage.
	AddOutcome(ctx context.Context, triage string, o TriageOutcome) error
	// CountTriages counts the triages made at or after since, and the
	// outcomes given on them.
	CountTriages(ctx context.Context, since time.Time) (TriageCounts, error)
	// DismissAnomaly dismisses an anomaly, open or ended; false when it was
	// dismissed already or is not there. A person's dismissal takes the
	// place of Wiggins' (MX-70): Wiggins' never takes a person's.
	DismissAnomaly(ctx context.Context, id string, d Dismissal) (bool, error)
	// RestoreAnomaly undoes its dismissal, and says what it was; false
	// when it was not dismissed.
	RestoreAnomaly(ctx context.Context, id string) (Dismissal, bool, error)
	// LatestExpected is the anomaly of the cluster's check on the object,
	// other than exclude, that a person dismissed as Expected for this
	// workload (DismissNormal) at or after since, the latest dismissal;
	// false for none (MX-69).
	LatestExpected(ctx context.Context, cluster, check string, obj firetest.Object, since time.Time, exclude string) (Anomaly, bool, error)
	// LessSensitive are the checks and objects of a cluster whose confirmed
	// anomalies begun at or after since people mostly dismissed (Phase 14
	// M4; sensitivity.go), by check and object.
	LessSensitive(ctx context.Context, cluster string, since time.Time) ([]LessSensitive, error)
}

var (
	_ TriageStore = (*Memory)(nil)
	_ TriageStore = (*PG)(nil)
)
