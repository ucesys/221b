package lestrade

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	// The package is imported as mstats here: watch.go declares a type
	// named stats, the day's counts, and a file cannot import a name the
	// package declares.
	mstats "github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/verdicts"
)

// Anomalies and trends (Phase 14 M3, MX-24; decisions 15 and 17 to 21 of
// the M3 contract): what the steady and slow lanes find when a watched
// series leaves its profile or is on course to its limit. Each is a row of
// alert_history of kind anomaly or trend, plus its row of
// metric_anomalies. An anomaly raises nothing until it is confirmed (by
// lasting, or by a second sign); a trend arriving within a day is raised
// at once, and becomes an error within the hour.
//
// This file holds the types and the interfaces the parts of M3 agreed on
// (the contract commit). The lanes, the store and the raising are this
// package's own work; the cases' interfaces are casework's, the verdicts'
// the verdicts package's.

// The kinds of their rows of alert_history (alert_history.alert_kind).
const (
	AlertKindAnomaly = "anomaly"
	AlertKindTrend   = "trend"
)

// The types of their rows under Observability › Anomalies (the row's
// type), beside M2's early-warning and recorded-during-change.
const (
	TypeAnomaly = "anomaly"
	TypeTrend   = "trend"
)

// The states of an anomaly or a trend, as Observability › Anomalies says
// them. The last three are also why one ended (metric_anomalies.ended_reason).
const (
	// AnomalyUnconfirmed: found, not confirmed; listed only behind Show
	// unconfirmed, and raising nothing (decision 17).
	AnomalyUnconfirmed = "unconfirmed"
	// AnomalyConfirmed: confirmed, or a trend raised; active.
	AnomalyConfirmed = "confirmed"
	// AnomalyVerdictPending: a constant break waiting for the judge's
	// verdict on its metric (decision 22).
	AnomalyVerdictPending = "verdict-pending"
	// AnomalyReturned: ended, back within its profile (2 steady looks) or,
	// for a trend, no longer found (2 slow looks).
	AnomalyReturned = "returned"
	// AnomalyNoData: ended because its object's series stopped: no point
	// in the last StaleAfter at two looks in a row, while the cluster's
	// other series went on (MX-55). The object was scaled to zero, deleted
	// or is no longer scraped; nothing says it came back to usual.
	AnomalyNoData = "no-data"
	// AnomalyAcknowledged: ended by an acknowledgment.
	AnomalyAcknowledged = "acknowledged"
	// AnomalyArrived: a trend that reached its limit.
	AnomalyArrived = "arrived"
)

// What confirmed an anomaly (metric_anomalies.confirmed_by; decision 18).
const (
	ConfirmedLasted       = "lasted"        // found at 3 consecutive steady looks, over at least 10 minutes
	ConfirmedSecondMetric = "second-metric" // another metric's anomaly on the object, its workload or its node
	ConfirmedEarlyWarning = "early-warning" // an early warning there
	ConfirmedAlert        = "alert"         // an open pod, node or claim alert there
	ConfirmedEvent        = "event"         // a Warning event in the cache
	ConfirmedVerdict      = "verdict"       // a credible verdict, for a constant break
)

// The lanes the watch runs (jobs.Job.Lanes; decision 15), each on its own
// interval, fixed in code.
const (
	// LaneFast: every 30 s, M2's lane, and the constant breaks of the
	// watched namespaces.
	LaneFast = "fast"
	// LaneSteady: every 5 minutes, the signatures that fire after a time
	// and the profile tests.
	LaneSteady = "steady"
	// LaneSlow: every 30 minutes, trend-to-limit.
	LaneSlow = "slow"
	// LaneNightly: the profiles' pass.
	LaneNightly = "nightly"
)

// The audit log's actions of anomalies and trends.
const (
	// ActionAnomalyRaise is an anomaly raised (confirmed), by Lestrade (no AI).
	ActionAnomalyRaise = "anomaly.raise"
	// ActionTrendRaise is a trend raised, by Lestrade (no AI).
	ActionTrendRaise = "trend.raise"
	// ActionAnomalyAck is an anomaly or a trend acknowledged, by a person.
	ActionAnomalyAck = "anomaly.ack"
)

// Anomaly is an anomaly or a trend: its row of alert_history and its row
// of metric_anomalies.
type Anomaly struct {
	// ID is its alert_history_id; Number what people call it by, A-123
	// (NumberText; MX-46); Cluster the cluster's id.
	ID      string
	Number  int64
	Cluster string
	// Kind is AlertKindAnomaly or AlertKindTrend (alert_kind); Check the
	// check name (the row's reason); Severity the worst it reached;
	// Sentence what it said (the row's message).
	Kind     string
	Check    string
	Severity string
	Sentence string
	// Object is what it is about (the row's object, and the workload and
	// node of metric_anomalies); ObjectUID the object's UID, "" for none.
	Object    firetest.Object
	ObjectUID string
	// Finding is what was found: its Object, Check and Severity are the
	// row's.
	Finding mstats.Finding
	// ProfileID is the profile it left (series_profile_id) and VerdictID
	// the verdict on its metric (metric_verdict_id); "" for none.
	ProfileID string
	VerdictID string
	// Confirmed says it was confirmed, when, by what (a Confirmed
	// constant), and Looks how many steady looks found it.
	Confirmed   bool
	ConfirmedAt *time.Time
	ConfirmedBy string
	Looks       int
	// Risk is how much it matters, as its last look rated it (MX-46).
	Risk Risk
	// PeakRisk is the highest level Lestrade rated it at any look
	// (MX-70): a person's mark lowers Risk, never this. "" for none.
	PeakRisk string
	// Points are its own series over its window, at most SketchPoints, in
	// time order, and Usual the usual range they are drawn against (nil
	// for none), as its last look kept them (MX-52; metric_anomaly_points).
	// None for a constant's break and for one of before them.
	Points []metrics.Point
	Usual  *Usual
	// Began is the look that found it, Seen the last look that found it
	// still, Ended when it ended (nil while it holds), and EndedReason why
	// (AnomalyReturned, AnomalyNoData, AnomalyAcknowledged or
	// AnomalyArrived; "" while it holds).
	Began       time.Time
	Seen        time.Time
	Ended       *time.Time
	EndedReason string
	// ChangeKind and ChangeRef are the planned change it coincides with
	// (a planned.Kind… and its record; the words are Finding.CoincidesWith);
	// "" for none.
	ChangeKind string
	ChangeRef  string
	// Case is the case it opened or joined (C-12; "" for none), and
	// CaseJoined says it joined one open already; DiagnosisStarted when
	// its diagnosis started (nil: not started).
	Case             string
	CaseJoined       bool
	DiagnosisStarted *time.Time
	// Verdict is the judge's verdict on its metric; nil for none.
	Verdict *verdicts.Verdict
	// Told are the channels a trend that became an error was told
	// (metric_anomaly_deliveries).
	Told []Told
	// Dismissed is its dismissal, by a person or by Wiggins (after M3);
	// nil while it is not dismissed. A dismissed anomaly is listed only
	// behind Show dismissed.
	Dismissed *Dismissal
	// Event is the cluster event it is part of (MX-64;
	// event_alert_history_id): the ID of the first anomaly of its cluster
	// whose same check fired with an onset within EventWithin of the
	// others', that one's own ID for the first; "" when it fired alone.
	Event string
}

// AnomalyQuery is what Anomalies lists: the anomalies and trends of some
// clusters (every one when none is named) active at a moment. Ended adds
// those that ended, and Unconfirmed those not confirmed, in the Within
// before the moment, as for warnings.
type AnomalyQuery struct {
	Clusters    []string
	At          time.Time
	Ended       bool
	Unconfirmed bool
	// Dismissed adds those dismissed, by a person or by Wiggins (after M3).
	Dismissed bool
}

// AnomalyStore is what the other parts read and end of the anomalies and
// trends: the Anomalies API, the Timeline and the agents' tools. The
// watch's own store has more (adding, touching, confirming) under a name
// of its own, and implements this.
type AnomalyStore interface {
	// Anomalies lists what a query asks for, the newest first.
	Anomalies(ctx context.Context, q AnomalyQuery) ([]Anomaly, error)
	// Anomaly is one, by its alert_history_id; false when there is none.
	Anomaly(ctx context.Context, id string) (Anomaly, bool, error)
	// EndAnomaly ends one at a moment, for a reason (AnomalyReturned,
	// AnomalyNoData, AnomalyAcknowledged or AnomalyArrived); false when it had ended
	// already.
	EndAnomaly(ctx context.Context, id string, at time.Time, reason string) (bool, error)
	// Between are those of a cluster on objs (every object when none),
	// active at any moment from from to to: for the timeline.
	Between(ctx context.Context, cluster string, objs []firetest.Object, from, to time.Time) ([]Anomaly, error)
}

// ObservationCases opens or joins the case of an anomaly or a trend, and
// says which cases are open on objects (decisions 14, 19 and 20).
// *casework.Service implements it.
type ObservationCases interface {
	// OpenForObservation opens a case for in (P2, P1 for an error), or
	// joins the one open on one of its objects, their workloads or their
	// nodes. It returns the case as people read it (C-12) and its number,
	// and joined is true when the case was open already.
	OpenForObservation(ctx context.Context, in casework.ObservationInput) (caseKey string, number int, joined bool, err error)
	// JoinOpen adds in as evidence to the case open on one of its
	// objects, their workloads or their nodes, and opens none; joined is
	// false (and caseKey "") when none is open.
	JoinOpen(ctx context.Context, in casework.ObservationInput) (caseKey string, joined bool, err error)
	// OpenForAnomaly opens an anomaly's case for a person or for Wiggins
	// (after M3), at the priority given (P3 when none); existing is true,
	// with nothing opened, when a case is open on it, one of its objects,
	// their workloads or their nodes already.
	OpenForAnomaly(ctx context.Context, in casework.ObservationInput, by casework.AnomalyOpener) (caseKey string, number int, existing bool, err error)
	// SpansOn reads the cases of a cluster open at any moment from from to to
	// once, and gives what finds those on an object, its workload or its
	// node, each a span of reason mstats.SpanCase whose Ref is the case: for
	// the profiles' exclusions, which ask it of every object.
	SpansOn(ctx context.Context, cluster string, from, to time.Time) (func(...firetest.Object) []mstats.Span, error)
}

// Evidence takes charts into a case's snapshot (MX-28; decisions 24 and
// 25). *casework.Service implements it.
type Evidence interface {
	// Snapshot asks each chart through q and keeps its lines and points
	// in the case caseKey (C-12), as written, never as narrowed.
	Snapshot(ctx context.Context, q firetest.Querier, caseKey string, charts []casework.EvidenceChartInput) error
}

// Verdicts is the AI judge's answers on metric names (MX-26; decisions 22
// and 23). The verdicts package's service implements it.
type Verdicts interface {
	// Note records a break of metric (its help text and type, as the
	// store's metadata says them) on a cluster at a moment, and queues
	// the question within the day's cap when the metric was never asked.
	// It returns the metric's verdict as it stands.
	Note(ctx context.Context, cluster, metric, help, typ string, at time.Time) (verdicts.Verdict, error)
	// Of is the verdict on metric; false when there is none.
	Of(ctx context.Context, metric string) (verdicts.Verdict, bool, error)
}
