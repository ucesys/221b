// Package firetest is the firing test of a signature, its outcomes and its
// backtest (Phase 14 M2, MX-12, MX-13, MX-18; docs/observability.md, "How a
// series is watched" and "Signatures"): the queries that say whether a
// signature fired, on what, and whether what it predicts followed. It asks
// the store through a Querier and keeps nothing: Lestrade records the
// firings, the signatures' repository the backtests.
//
// This file holds the types and the shapes of the functions the parts of M2
// agreed on (the contract commit). The functions themselves are this
// package's own work: each is declared here as a function type, and the
// function that implements it has exactly that type, so that the parts
// that call it can use a fake until it is built.
package firetest

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// Querier asks one cluster's store as the console itself: a
// *metrics.Client bound to the console's own scoper,
// promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true},
// store), so that the watch sees every namespace and the node and volume
// families, and a shared store is still narrowed to the cluster. Only the
// console's own work asks through it, never a person's question.
//
// This package provides the binding, Bind(c *metrics.Client, s
// metrics.Scoper) Querier; the scoper is built from the cluster's source by
// whoever binds it (Lestrade, the backtest's caller).
type Querier interface {
	// Query is a value at a moment (now at zero).
	Query(ctx context.Context, query string, at time.Time) (metrics.Result, error)
	// QueryRange is a query over time, within the client's caps (11,000
	// points a series: a long window is asked in chunks, or at a coarser
	// step with max_over_time, decision 12).
	QueryRange(ctx context.Context, query string, r metrics.Range) (metrics.Result, error)
}

// Object is what a firing, an outcome or a change is about, once and for
// every package of M2: firetest, planned and lestrade use this type.
type Object struct {
	// Cluster is the cluster's id.
	Cluster string
	// Kind is the Kubernetes kind: Pod, Node, PersistentVolumeClaim, or a
	// workload's kind for a series about the workload itself.
	Kind string
	// Namespace is "" for a node.
	Namespace string
	Name      string
	// Node is the node a pod runs on, or the node itself; "" when not
	// known.
	Node string
	// WorkloadKind and WorkloadName are a pod's controller, through a
	// ReplicaSet to its Deployment and through a Job to its CronJob
	// (StatefulSet, engine-executor); both "" for none or not known.
	WorkloadKind string
	WorkloadName string
}

// The detectors a signature names (signature_versions.detector).
const (
	// DetectorInvariantBreak: a metric that is normally constant changed:
	// a counter that went up within the window, or a series that was not
	// there a window ago and now is, above zero.
	DetectorInvariantBreak = "invariant-break"
	// DetectorQuery: the signature's own PromQL condition matched.
	DetectorQuery = "query"
	// DetectorTargetNotScraped: a target that was being scraped no longer
	// is (the built-in signature target.not-scraped).
	DetectorTargetNotScraped = "target-not-scraped"
)

// TargetNotScraped is the check name of the built-in signature that
// watches the targets themselves (MX-13).
const TargetNotScraped = "target.not-scraped"

// The outcomes a signature predicts (signature_version_outcomes.outcome_kind).
const (
	OutcomeRestarted    = "restarted"      // a container of the object restarted
	OutcomeOOMKilled    = "oom-killed"     // a container was killed for memory
	OutcomeNotReady     = "not-ready"      // the object stopped being ready
	OutcomeGone         = "gone"           // the pod was deleted, or its series ended
	OutcomeNodeNotReady = "node-not-ready" // the object's node stopped being ready
	OutcomeQuery        = "query"          // the signature's own PromQL condition
)

// Spec is what the firing test needs of a signature's version: the
// fields of signature_versions that say what it watches and when it fires,
// with its outcomes. Lestrade and the signatures' repository build it from
// a signatures.Version; this package does not import signatures, which
// imports it.
type Spec struct {
	// Check is the signature's check name (engine.fabric-drop).
	Check string
	// Detector is one of the Detector constants.
	Detector string
	// Metric is the metric it watches; "" for DetectorTargetNotScraped.
	Metric string
	// Condition is the PromQL condition of DetectorQuery; "" otherwise.
	Condition string
	// AppliesKind, AppliesNamespace and AppliesSelector say which objects
	// it applies to: a kind (StatefulSet), a namespace and a label
	// selector (app.kubernetes.io/component=executor); each "" for any.
	AppliesKind      string
	AppliesNamespace string
	AppliesSelector  string
	// Outcomes are what it predicts on the object; any one seen counts.
	Outcomes []OutcomeSpec
}

// OutcomeSpec is one outcome a signature predicts.
type OutcomeSpec struct {
	// Kind is one of the Outcome constants.
	Kind string
	// Query is the PromQL condition of OutcomeQuery; "" otherwise.
	Query string
}

// The answers of a test (MX-13): every test answers one of three.
const (
	VerdictFine   = "fine"
	VerdictFired  = "fired"
	VerdictNoData = "no-data"
)

// Why a test had no data (Verdict.NoData), as signature_cluster_states
// keeps it.
const (
	// NoSeries: the metric matches no series on the cluster.
	NoSeries = "no-series"
	// NoObject: the cluster has nothing the signature applies to.
	NoObject = "no-object"
)

// Verdict is a test's answer at one moment.
type Verdict struct {
	// State is VerdictFine, VerdictFired or VerdictNoData.
	State string
	// Reason says why, in words a person reads on the signature's row
	// ("not evaluated on this cluster: no such series"); "" when fine.
	Reason string
	// NoData is NoSeries or NoObject when State is VerdictNoData; "" else.
	NoData string
	// Hits are what fired, one a series, when State is VerdictFired.
	Hits []Hit
}

// Hit is one series that fired.
type Hit struct {
	// Object is what the series is about, as far as its labels and
	// kube-state-metrics' kube_pod_info in the store say; Lestrade
	// completes it from the cluster's cache through metrics.Resolver,
	// where the cache has the object.
	Object Object
	// Labels are the series' labels, its metric's name under __name__.
	Labels map[string]string
	// Value is the value that fired it: the increase, or the new series'
	// value. It is the one value a firing keeps (fired_value).
	Value float64
	// At is the moment of the evaluation that found it.
	At time.Time
}

// EvaluateFunc is the shape of Evaluate: the firing test of spec at the
// moment at, for a cluster whose store scrapes every scrape. The window is
// the larger of four scrape intervals and two minutes (decision 11). It
// answers no data, with the reason, where the metric matches no series or
// the cluster has nothing the signature applies to; an error is the
// store's, not the signature's.
type EvaluateFunc func(ctx context.Context, q Querier, spec Spec, at time.Time, scrape time.Duration) (Verdict, error)

// TargetsGoneFunc is the shape of TargetsGone: the built-in signature
// target.not-scraped at the moment at, the targets that were being scraped
// within the window and no longer are (MX-13). Each hit is a target, its
// object the pod or node it scrapes.
type TargetsGoneFunc func(ctx context.Context, q Querier, at time.Time, scrape time.Duration) (Verdict, error)

// Seen is an outcome seen on an object.
type Seen struct {
	// Kind is one of the Outcome constants.
	Kind string
	// At is when it was seen first.
	At time.Time
	// Detail says what was seen, in words ("restarted 1 time", "deleted").
	Detail string
}

// Outcomes look for a signature's outcomes on an object, now (from the
// cluster's cache and the store) and in the past (from the history of
// alerts as far as it reaches, and kube-state-metrics' history in the
// store).
type Outcomes interface {
	// Seen is the first of specs seen on obj, or its node for
	// OutcomeNodeNotReady, between from and to; false when none was.
	Seen(ctx context.Context, cluster string, obj Object, specs []OutcomeSpec, from, to time.Time) (Seen, bool, error)
}

// Result is a backtest's four numbers (MX-18).
type Result struct {
	// Fired is how many times the version would have fired.
	Fired int
	// DuringChange is how many of those fell during a planned change, as
	// kube-state-metrics' history shows it, and are left out of the rest.
	DuringChange int
	// Followed is how many of the rest the outcome followed within the
	// signature's within.
	Followed int
	// MedianLead is the median warning those gave: from the firing to the
	// outcome; zero when none was followed.
	MedianLead time.Duration
	// TooLittle says the store holds too little history to say anything;
	// Reason then says how much it holds.
	TooLittle bool
	Reason    string
}

// BacktestFunc is the shape of Backtest: spec's test replayed over the
// store's history from from to to, each firing's outcomes looked for
// through outcomes within within of it, for a store that scrapes every
// scrape. It asks the store in chunks, or at a coarser step with
// max_over_time, within the client's cap of 11,000 points a series
// (decision 12).
type BacktestFunc func(ctx context.Context, q Querier, spec Spec, outcomes Outcomes, within time.Duration, from, to time.Time, scrape time.Duration) (Result, error)
