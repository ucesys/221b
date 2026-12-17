package casework

import (
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
)

// The case of an anomaly or a trend, and the snapshot of a case's evidence
// (Phase 14 M3, MX-24, MX-28; decisions 19, 20, 24 and 25 of the M3
// contract): an anomaly on an object with an open case joins that case at
// once; a trend opens or joins one as it is raised (P2, P1 once it is an
// error); and a case keeps a few charts of the series that explain it, so
// that it still shows them after the store has forgotten the data.
//
// This file holds the types the parts of M3 agreed on (the contract
// commit): lestrade.ObservationCases and lestrade.Evidence name them.
// Opening, joining and the snapshot are this package's own work, as
// methods of *Service of the shapes those interfaces give, modelled on
// OpenForEarlyWarning; the snapshot's rows are the Cases domain's
// (case_evidence_charts, case_evidence_series, case_evidence_points).

// Why a chart was taken into a case's snapshot
// (case_evidence_charts.reason).
const (
	EvidenceEarlyWarning = "early-warning" // when an early warning opened or joined the case
	EvidenceTrend        = "trend"         // when a trend did
	EvidenceAnomaly      = "anomaly"       // when an anomaly did
	EvidenceTimeline     = "timeline"      // a person's Add to case, on the Timeline
	EvidenceCompleted    = "completed"     // extended to the case's completion
)

// How a line of a snapshot's chart is drawn (case_evidence_series.line_role).
const (
	EvidenceLineMain    = "main"    // the series itself
	EvidenceLineLimit   = "limit"   // its limit
	EvidenceLineRequest = "request" // its request
)

// ObservationInput is what an anomaly or a trend opens or joins a case
// with.
type ObservationInput struct {
	// Cluster is the cluster's id.
	Cluster string
	// Key is anomaly:<cluster>/<id> or trend:<cluster>/<id>, where id is
	// the alert_history_id: the key the Alert diagnosis job's run and the
	// acknowledgment take too.
	Key string
	// Number is what people call it by, A-123; "" for none.
	Number string
	// Check is the check name (workload.memory-floor), Title says it for
	// people, Kind is the finding kind (stats.Finding…).
	Check string
	Title string
	Kind  string
	// Severity is warning, or error (a trend within the hour).
	Severity string
	// Sentence is what was found and Basis on what basis, as the finding
	// says them; Checks what to look at first.
	Sentence string
	Basis    string
	Checks   []string
	// Objects are what it is about; the case is joined where one is open
	// on any of them, their workloads or their nodes.
	Objects []firetest.Object
	// Began is when it began (the finding's onset).
	Began time.Time
}

// EvidenceChartInput is one chart to take into a case's snapshot
// (decision 24: at most 4 charts a case, 10 lines a chart, 300 points a
// line, a window of at most 7 days).
type EvidenceChartInput struct {
	// Cluster is the cluster's id.
	Cluster string
	// Chart is what to draw, its queries as the catalogue or the finding
	// writes them, never narrowed: the snapshot keeps them so, and asks
	// them through the Querier it is given.
	Chart metrics.Chart
	// Object is what it is about.
	Object firetest.Object
	// From and To are its window, Step its step: max(scrape, window/299).
	From, To time.Time
	Step     time.Duration
	// Reason is one of the Evidence constants; AlertHistoryID the row it
	// is taken for ("" for none); By who took it (Lestrade, or the person
	// on the Timeline).
	Reason         string
	AlertHistoryID string
	By             string
}
