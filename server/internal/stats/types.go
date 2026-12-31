// Package stats is the statistics of Observability (Phase 14 M3, MX-10 to
// MX-12; docs/observability.md, "How a series is watched"): the profile of
// a series, the tests that say it left its profile, and the comparisons
// the agents' tools make (what changed, odd one out, what moved together).
// It is pure: no I/O, no clock, no logging. Whoever calls it reads the
// store and gives it the points; it answers in findings, never samples.
//
// This file holds the types and the shapes of the functions the parts of
// M3 agreed on (the contract commit). The functions themselves are this
// package's own work: each is declared here as a function type, and the
// function that implements it has exactly that type, so that the parts
// that call it can use a fake until it is built.
package stats

import (
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
)

// The kinds of profile (series_profiles.profile_kind), tested in this
// order (decision 6 of the M3 contract), but for too-little-history, which
// is a profile with under 24 hours of history.
const (
	// ProfileConstant: its least and greatest are equal.
	ProfileConstant = "constant"
	// ProfileQuietCounter: a counter whose increase is 0 in at least 90%
	// of hours.
	ProfileQuietCounter = "quiet-counter"
	// ProfileTrending: a significant Mann–Kendall trend over its hourly
	// medians.
	ProfileTrending = "trending"
	// ProfileSeasonal: its autocorrelation at 24 hours or 7 days is at
	// least 0.5 on hourly means (it needs 3 days).
	ProfileSeasonal = "seasonal"
	// ProfileOscillating: it has a cycle, or crosses its median at least
	// every 2 hours.
	ProfileOscillating = "oscillating"
	// ProfileNoisy: anything else.
	ProfileNoisy = "noisy"
	// ProfileTooLittleHistory: under 24 hours of history.
	ProfileTooLittleHistory = "too-little-history"
)

// The kinds of finding (metric_anomalies.finding_kind): the eight tests,
// named as the detectors of a signature that is a profile test.
const (
	FindingConstantBreak     = firetest.DetectorConstantBreak
	FindingRateAboveHistory  = firetest.DetectorRateAboveHistory
	FindingSeasonalDeparture = firetest.DetectorSeasonalDeparture
	FindingLevelShift        = firetest.DetectorLevelShift
	FindingRisingFloor       = firetest.DetectorRisingFloor
	FindingNotComingBack     = firetest.DetectorNotComingBack
	FindingFlatTop           = firetest.DetectorFlatTop
	FindingTrendToLimit      = firetest.DetectorTrendToLimit
	FindingLeak              = firetest.DetectorLeak
)

// What a test answers (Result.State), as a signature's firing test does.
const (
	Fine   = firetest.VerdictFine
	Fired  = firetest.VerdictFired
	NoData = firetest.VerdictNoData
)

// Why a series is profiled (series_profiles.watched_for).
const (
	// WatchedCatalogue: an item of the curated catalogue (profiles.Item).
	WatchedCatalogue = "catalogue"
	// WatchedSignature: a metric a signature names.
	WatchedSignature = "signature"
	// WatchedNamespace: a constant series of a watched namespace.
	WatchedNamespace = "namespace"
)

// Why a span is known to be abnormal (Span.Reason,
// series_profile_exclusions.reason; decision 14).
const (
	SpanEarlyWarning = "early-warning" // a firing of a signature on the object
	SpanAnomaly      = "anomaly"       // a confirmed anomaly on it
	SpanAlert        = "alert"         // a pod, node or claim alert on it or its node
	SpanCase         = "case"          // a case open on it
	SpanChange       = "change"        // a planned change, plus planned.Settle
)

// The ways a series moved (Change.Direction, Odd.Direction).
const (
	Up   = "up"
	Down = "down"
)

// Span is a stretch of time, and why it matters: an abnormal span left
// out of a profile, a finding's window, a trend's arrival.
type Span struct {
	From, To time.Time
	// Reason is one of the Span constants for an abnormal span; "" for a
	// window.
	Reason string
	// Ref is what it was: an alert_history_id, a case as people read it
	// (C-12), a change's record; "" for none.
	Ref string
}

// Limit is what a series is measured against (the container's memory
// limit, a disk's size).
type Limit struct {
	Value float64
	// Text says it in words ("the 8 GiB memory limit").
	Text string
	// Below means the series falls toward the limit (free memory, free
	// disk); false, it rises toward it.
	Below bool
}

// Slope is a trend's slope, per hour, by Theil–Sen, with its 90% range by
// Sen's rank method (decision 2).
type Slope struct {
	PerHour, Low, High float64
}

// Peers says how many siblings of the object (the replicas of its
// workload) show what it shows.
type Peers struct {
	// Of is how many siblings there are, the object among them; Showing
	// how many show it.
	Of, Showing int
	// Words says it ("5 of 6 replicas; the same slope after a restart").
	Words string
}

// Profile is a row of series_profiles with its exclusions: the profile of
// one metric on a workload, node or claim, whose pods' series are pooled
// (decision 12). ClassifyFunc gives the profile's own fields; the nightly
// pass (package profiles) fills what it is of and its basis.
type Profile struct {
	// ID is series_profile_id, PassID the pass that last renewed it
	// (series_profile_pass_id; "" once that pass is gone). Both "" for a
	// profile worked out on the fly.
	ID     string
	PassID string
	// Object is what it is a profile of: its Cluster (cluster_id), Kind
	// (object_kind: Deployment, StatefulSet, DaemonSet, Node,
	// PersistentVolumeClaim or Cluster), Namespace and Name; its other
	// fields are not kept.
	Object firetest.Object
	// WatchedFor is one of the Watched constants; CatalogueKey the
	// catalogue item (workload.memory-floor), "" for the others.
	WatchedFor   string
	CatalogueKey string
	// Metric is the metric's name; Query the series as the catalogue
	// writes it, never narrowed (series_query).
	Metric string
	Query  string

	// Kind is one of the Profile constants (profile_kind); Counter says
	// the metric is a counter.
	Kind    string
	Counter bool
	// Constant is the value of a constant profile; nil for the others.
	Constant *float64
	// Median and MAD (× 1.4826) are its usual level and spread; Low and
	// High its 1st and 99th percentiles; Min and Max its least and
	// greatest.
	Median, MAD float64
	Low, High   float64
	Min, Max    float64
	// MaxHourlyIncrease is a counter's greatest increase in an hour.
	MaxHourlyIncrease float64
	// Cycle and Season are the series' own cycle and season, and
	// LongestMedianGap the longest it went without crossing its median;
	// zero for none.
	Cycle            time.Duration
	Season           time.Duration
	LongestMedianGap time.Duration
	// SlopePerHour is its Theil–Sen slope over the history.
	SlopePerHour float64
	// Limit is what it is measured against; nil when none is known.
	Limit *Limit

	// HistoryStart and HistoryEnd are the history it was worked out from;
	// Samples and Series what that history held, and Excluded how much of
	// it was left out as abnormal.
	HistoryStart time.Time
	HistoryEnd   time.Time
	Samples      int
	Series       int
	Excluded     time.Duration
	// ProfiledAt is when it was worked out.
	ProfiledAt time.Time
	// Exclusions are the abnormal spans left out, in order
	// (series_profile_exclusions).
	Exclusions []Span
}

// Finding is what a test found (MX-10): what fired, on what, when it
// began and on what basis. It never holds a sample: no field is a slice of
// points or numbers. Its MarshalJSON, which the agents read, is the
// design's shape: object, metric, kind, check, window, onset, detail,
// limit, reachesLimitIn ("5 to 7 hours"), peers, coincidesWith, profile,
// basis. The Anomalies API maps the typed fields itself.
type Finding struct {
	// Kind is one of the Finding constants (rising-floor); Check the check
	// name it is found under (workload.memory-floor, metric.constant-break,
	// or a signature's).
	Kind, Check string
	// Object is what it is about (analytics/StatefulSet/engine-executor).
	Object firetest.Object
	// Metric is the metric's name; Query the series as the catalogue
	// writes it, never narrowed.
	Metric, Query string
	// Window is the span looked at; Onset when what was found began.
	Window Span
	Onset  time.Time
	// Detail says what was found, Basis on what basis, each in words a
	// person can check against a chart ("6 of 6 periods rising; trend
	// test passed, p 0.003; the same slope on every replica").
	Detail, Basis string
	// Value is the level now, and Baseline the usual level: two numbers,
	// not samples.
	Value, Baseline float64
	// Slope is a trend's slope; nil for none.
	Slope *Slope
	// Limit is what it is measured against; nil for none known.
	Limit *Limit
	// Arrives is when a trend reaches its limit, earliest to latest; nil
	// for none.
	Arrives *Span
	// Peers says how many siblings show it; nil when it has none.
	Peers *Peers
	// CoincidesWith names the planned change it coincides with ("rollout
	// of StatefulSet engine-executor"); "" for none.
	CoincidesWith string
	// Profile is the kind of the profile it left; "" for none.
	Profile string
	// Severity is "" for none; a trend is warning, or error when it
	// arrives within the hour.
	Severity string
	// Leak is what the leak test found; nil for another finding (MX-63).
	Leak *Leak
	// Together is what the workload's other metric did meanwhile; nil
	// when it was not read (MX-61).
	Together *Together
}

// Input is what a test is given: the object's series at the lane's step,
// and what is known of it.
type Input struct {
	// Object is what the series is about; Metric its metric's name, Query
	// the series as the catalogue writes it, Check the check name to find
	// it under.
	Object firetest.Object
	Metric string
	Query  string
	Check  string
	// Unit is the series' unit as the catalogue gives it (a metrics.Unit
	// constant: vcpu, bytes, ratio, ...); "" reads it from the metric's
	// name. A rate of container_cpu_usage_seconds_total is vCPU, not
	// seconds.
	Unit string
	// Points are the object's series at the lane's step.
	Points []metrics.Point
	// Floors are one point a cycle, asked in PromQL as
	// min_over_time(q[cycle]).
	Floors []metrics.Point
	// Peers are the object's siblings, one series each.
	Peers []metrics.Series
	// PeerFloors are the siblings' own floors, one series each, one point
	// a cycle, as Floors are pooled from; nil when they were not read, and
	// the leak test then takes each sibling's floors from its points
	// (MX-63).
	PeerFloors []metrics.Series
	// Profile is the object's profile; nil when it has none. Limit is what
	// the series is measured against; nil when none is known.
	Profile *Profile
	Limit   *Limit
	// Now is the moment of the look, Scrape how often the store scrapes.
	Now    time.Time
	Scrape time.Duration
	// Changes are the planned changes on the object, its workload or its
	// node over the points (Reason SpanChange); ChangeWords names the last
	// in words. A test reads only the points since a change and names it
	// (decision 21).
	Changes     []Span
	ChangeWords string
	// Earlier are the series' points on its earlier seasons, read apart
	// for a seasonal departure: the lane's window one, two and three
	// seasons back (after M3). Reach is the oldest moment the store holds,
	// zero when it is not known, so that a test with too few earlier days
	// can say why.
	Earlier []metrics.Point
	Reach   time.Time
	// Companion is the workload's other metric over the same points, its
	// pods pooled: vCPU for memory and threads, memory for vCPU; nil when
	// it has none (MX-61, MX-63). CompanionName names it ("vCPU").
	Companion     []metrics.Point
	CompanionName string
	// Restarts are when the object's pods restarted or were killed over
	// the points (MX-63).
	Restarts []time.Time
	// Thresholds are the detection's figures; the zero value is
	// DefaultThresholds.
	Thresholds Thresholds
	// LeastHere is the least move that is raised on this object by this
	// check, above the thresholds', since people dismissed most of what it
	// raised there (Phase 14 M4); 0 for none.
	LeastHere float64
}

// Result is a test's answer: State is Fine, Fired or NoData, Reason why
// in words ("too little history: 3 hours"), and Finding what fired (nil
// unless Fired).
type Result struct {
	State, Reason string
	Finding       *Finding
}

// ClassifyFunc is the shape of Classify: the profile of points at a step,
// counter or not, with the abnormal spans left out, as of now (decision
// 6). It fills the profile's own fields (Kind to Limit, and the basis);
// what the profile is of is the caller's.
type ClassifyFunc func(points []metrics.Point, step time.Duration, counter bool, abnormal []Span, now time.Time) Profile

// TestFunc is the shape of each test: ConstantBreak, RateAboveHistory,
// SeasonalDeparture, LevelShift, RisingFloor, NotComingBack, FlatTop and
// TrendToLimit, one for each finding kind (decisions 4 and 7 to 10).
type TestFunc func(in Input) Result

// Change is a metric that moved between a baseline and a window, as
// RankChanges ranks it (decision 11).
type Change struct {
	// Labels are the series' labels; Metric its metric's name.
	Labels map[string]string
	Metric string
	// Size is the robust z: |median of the window − median of the
	// baseline| / max(1.4826 × MAD of the baseline, ε).
	Size float64
	// Direction is Up or Down.
	Direction string
	// Before and After are the medians of the baseline and the window.
	Before, After float64
	// Onset is when it moved (Pettitt's change point, decision 3).
	Onset time.Time
}

// RankChangesFunc is the shape of RankChanges: the series of window ranked
// by how far each moved from the same series of baseline, the largest
// first, for series at a step.
type RankChangesFunc func(window, baseline []metrics.Series, step time.Duration) []Change

// Odd is a series that stands out among its peers, as ComparePeers finds
// it: robust z > 3.5, among at least 3 peers.
type Odd struct {
	// Name is the value of the label the peers are told apart by.
	Name string
	// Value is its level, PeersMedian the peers' median, Z its robust z.
	Value, PeersMedian, Z float64
	// Direction is Up or Down.
	Direction string
}

// ComparePeersFunc is the shape of ComparePeers: the series that stand
// out among series, told apart by the label by.
type ComparePeersFunc func(series []metrics.Series, by string) []Odd

// Correlation is a series that moved with a target, as Correlate finds
// it: Spearman on first differences, reported at |ρ| ≥ 0.6.
type Correlation struct {
	// Labels are the series' labels; Metric its metric's name.
	Labels map[string]string
	Metric string
	// Rho is Spearman's ρ; Lag the lag at which it was found. A positive
	// lag means the other series moved first.
	Rho float64
	Lag time.Duration
}

// CorrelateFunc is the shape of Correlate: the series of others that move
// with target, at lags of up to maxLag steps either way.
type CorrelateFunc func(target metrics.Series, others []metrics.Series, step time.Duration, maxLag int) []Correlation

// CycleFunc is the shape of Cycle: a series' own cycle from its points at
// a step, rounded up to a bucket (decision 5); false when it has none.
type CycleFunc func(points []metrics.Point, step time.Duration) (time.Duration, bool)
