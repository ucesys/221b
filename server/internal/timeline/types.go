// Package timeline is Observability › Timeline (Phase 14 M3, MX-16;
// decisions 27 to 30 of the M3 contract): one ordered view, for a cluster
// or an object over a window, of the changes made to it, what Kubernetes
// and the store saw, what the watch found, the alerts and the cases, each
// with where it came from, and the chart of what moved.
//
// This file holds the types the parts of M3 agreed on (the contract
// commit). The Builder is this package's own work; the agents' tool
// incident_timeline and the Timeline's API use it.
package timeline

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/stats"
)

// What a Request shows (Request.Show): the page's Everything, Changes,
// Alerts and Anomalies.
const (
	ShowEverything = "everything"
	ShowChanges    = "changes"
	ShowAlerts     = "alerts"
	ShowAnomalies  = "anomalies"
)

// The kinds of line (Event.Kind). At the same minute they are in this
// order, cause before effect (decision 28): a change, Kubernetes, a
// metric, a trend, an anomaly or an early warning, an alert, a case.
const (
	KindChange       = "change"        // a Helm revision, a Watson command, an approved change, a script run or a fix
	KindKubernetes   = "kubernetes"    // a restart with its reason, a generation or replica change, a node condition or cordon
	KindMetric       = "metric"        // a metric moment: a trend's onset, a series that moved
	KindTrend        = "trend"         // a trend raised
	KindAnomaly      = "anomaly"       // an anomaly raised
	KindEarlyWarning = "early-warning" // an early warning raised
	KindAlert        = "alert"         // an alert of the history (pod, node, claim)
	KindClusterAlert = "cluster-alert" // the cluster's own alert, from ALERTS
	KindCase         = "case"          // a case opened on the object
)

// Where a line comes from (Event.Source), as the table says it.
const (
	SourceRecord             = "221B record"
	SourceKubeStateMetrics   = "kube-state-metrics"
	SourcePrometheus         = "Prometheus"
	SourceObservability      = "Observability"
	SourceObservabilityAlert = "Observability › Alerts"
	SourcePrometheusAlert    = "Prometheus alert"
)

// Request is what a timeline is asked for: a cluster or one of its
// objects, over a window (at most 7 days), showing some of its lines.
type Request struct {
	// Cluster is the cluster's id. Object is what it is about; an Object
	// of empty Kind is the whole cluster.
	Cluster string
	Object  firetest.Object
	// From and To are the window.
	From, To time.Time
	// Show is one of the Show constants; "" is ShowEverything.
	Show string
	// CatalogueOnly reads no application metric for the metric moments,
	// only the catalogue's: the agents' incident_timeline under *Hide
	// application metrics from AI* (Phase 14 M3, part D; added to the
	// contract's type).
	CatalogueOnly bool
}

// Event is one line of the timeline, or a mark on its chart.
type Event struct {
	// At is when it happened; About says it is known only to within a
	// scrape (a kube-state-metrics change seen between two scrapes).
	At    time.Time
	About bool
	// Kind is one of the Kind constants, Text what happened in words,
	// Source one of the Source constants.
	Kind, Text, Source string
	// Link is where it opens in the console (#/observability/…, #/aiops/…);
	// "" for none. Ref is its record: an alert_history_id, a case as
	// people read it (C-12), a change's or a run's id; "" for none.
	Link, Ref string
	// Object is what it is about.
	Object firetest.Object
}

// Answer is a timeline (at most 200 lines).
type Answer struct {
	Request
	// Chart is the series of the earliest metric moment, drawn as its
	// finding reads it, with its limit (decision 29); with no moment, the
	// object's memory (a claim's space used), and More its vCPU, below it
	// (MX-44). Nil for none, and NoChart says why in one line.
	Chart *metrics.ChartAnswer
	More  []metrics.ChartAnswer
	// ChartWords says what the charts show where the window holds no
	// metric finding; "" where the chart is a finding's.
	ChartWords string
	NoChart    string
	// Shaded is the span from the onset to the end; nil for none.
	Shaded *stats.Span
	// Marks are the moments drawn on the chart, dashed; Events the lines
	// of the table, in order (decision 28).
	Marks  []Event
	Events []Event
	// Cut lists the sources that could not be read, and why.
	Cut []string
	// Reach is how far back the cluster's store reaches (part R's
	// metrics.Reach): the span of the window before it is drawn hatched;
	// nil where the store says nothing of it.
	Reach *metrics.Reach
}

// Viewer is who a timeline is built for: a person, through their own
// scoper and their rights, or the console itself.
type Viewer struct {
	// Querier asks the cluster's store as the viewer: narrowed to what a
	// person may see, or the console's own.
	Querier firetest.Querier
	// May says whether the viewer may see an object, for the console's
	// own records (the history, cases, changes). Nil sees none of them:
	// the console's own Viewer gives one that answers true.
	May func(firetest.Object) bool
}

// Builder builds a timeline.
type Builder interface {
	// Build is the timeline req asks for, as v may see it.
	Build(ctx context.Context, v Viewer, req Request) (Answer, error)
}
