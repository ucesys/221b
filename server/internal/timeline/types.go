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
// Kubernetes, Alerts and Anomalies. Changes are what someone or something
// changed; what happened to a container or a node by itself, a restart or
// a node's condition, is under Kubernetes (MX-47).
const (
	ShowEverything = "everything"
	ShowChanges    = "changes"
	ShowKubernetes = "kubernetes"
	ShowAlerts     = "alerts"
	ShowAnomalies  = "anomalies"
)

// Shows are what a Request may show, in the page's order.
var Shows = []string{ShowEverything, ShowChanges, ShowKubernetes, ShowAlerts, ShowAnomalies}

// The kinds of line (Event.Kind). At the same minute they are in this
// order, cause before effect (decision 28): a change, Kubernetes, a
// metric, a trend, an anomaly or an early warning, an alert, a case.
const (
	KindChange       = "change"        // a Helm revision, a Watson command, an approved change, a script run or a fix; a rollout, replicas changed, a pod deleted, a node cordoned
	KindKubernetes   = "kubernetes"    // a restart with its reason, a node's condition
	KindMetric       = "metric"        // a metric moment: a trend's onset, a series that moved
	KindTrend        = "trend"         // a trend raised
	KindAnomaly      = "anomaly"       // an anomaly raised
	KindEarlyWarning = "early-warning" // an early warning raised
	KindAlert        = "alert"         // an alert of the history (pod, node, claim)
	KindClusterAlert = "cluster-alert" // the cluster's own alert, from ALERTS
	KindCase         = "case"          // a case opened on the object
)

// Where a line comes from (Event.Source), as the table says it. An alert's
// source is in the same two words as the Source column of Observability ›
// Alerts: Kubernetes for what 221B sees in the cluster, Prometheus for the
// rules of the cluster's own (MX-47).
const (
	SourceRecord             = "221B record"
	SourceKubeStateMetrics   = "kube-state-metrics"
	SourcePrometheus         = "Prometheus"
	SourceObservability      = "Observability"
	SourceObservabilityAlert = "Kubernetes"
	SourcePrometheusAlert    = "Prometheus"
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
	// Severity is the line's on one scale for every kind (MX-75): one of
	// the Severity constants, or "" for a change, a metric moment and what
	// Kubernetes saw that is neither an out-of-memory kill nor a node not
	// ready. SeverityWord is the word it was read from, as its source says
	// it: "critical (Prometheus)", "P1", "high risk".
	Severity, SeverityWord string
	// Metric is the metric an anomaly or a trend is on, whose figures the
	// Text has; "" for any other line.
	Metric string
}

// The severities of a line (Event.Severity), one scale for every kind
// (MX-75).
const (
	SeverityHigh   = "high"   // high risk, critical, error, failed, P0 or P1, an out-of-memory kill, a node not ready
	SeverityMedium = "medium" // medium risk, warning, a pod pending, P2
	SeverityLow    = "low"    // low risk, info, P3
)

// Answer is a timeline (at most 200 lines).
type Answer struct {
	Request
	// Chart is the series of the earliest metric moment, drawn as its
	// finding reads it, with its limit (decision 29); with no moment, the
	// object's memory (a claim's space used), and More its vCPU, below it
	// (MX-44); the whole cluster's are its vCPU and its memory in use
	// against what its nodes can give (MX-72). Nil for none, and NoChart
	// says why in one line. A chart's title names its metric and its object,
	// its subtitle the object's namespace and workload (MX-76).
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
	// MayRecord says whether the viewer may see the console's own record of
	// a change, by its kind (planned.KindWatsonCommand, …), wherever the
	// console shows it: the rule for a line on no object the console knows,
	// and for a link to the record. Nil sees none of them.
	MayRecord func(kind string) bool
}

// Builder builds a timeline.
type Builder interface {
	// Build is the timeline req asks for, as v may see it.
	Build(ctx context.Context, v Viewer, req Request) (Answer, error)
}
