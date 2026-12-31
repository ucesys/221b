// Package learning is what a completed case teaches (Phase 14 M4, MX-29 to
// MX-31; docs/observability.md, "Learning from cases"): the fingerprint a
// case keeps of what moved before its problem, the past cases a new
// anomaly resembles, the signature the Troubleshooter suggests from a
// case, and the figures of the Auditor's weekly Capacity review.
//
// Nothing is trained: a fingerprint is measured from the cluster's own
// store with the curated catalogue, by plain comparisons whose figures a
// person can check on a chart, and an agent only writes a signature from
// it, which a backtest and a SuperAdmin judge.
package learning

import (
	"context"
	"errors"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
)

// The ways a metric shifts.
const (
	Up   = "up"
	Down = "down"
)

// Shift is one metric of an object that left its usual level.
type Shift struct {
	// Check is its item of the catalogue (workload.memory-floor), Metric
	// its metric's name.
	Check, Metric string
	// Direction is Up or Down; Began when it left its usual level.
	Direction string
	Began     time.Time
	// Size is how far it moved, in spreads of what it did before; Before
	// and After are its two levels.
	Size, Before, After float64
}

// Fingerprint is what a completed case keeps: which metrics of its object
// shifted, which way, in the order they began.
type Fingerprint struct {
	// Number is the case's.
	Number  int
	Cluster string
	Object  firetest.Object
	// ProblemBegan is when the problem began, as the RCA says it, else
	// when the case was opened; From and To the window that was read.
	ProblemBegan, From, To time.Time
	Measured               time.Time
	Shifts                 []Shift
}

// Similar is a past case an anomaly resembles.
type Similar struct {
	// Number is the case's; Score how alike the two are, 0 to 1; Shared
	// the checks that moved the same way in both, in the case's order.
	Number   int
	Score    float64
	Shared   []string
	Compared time.Time
}

// The kinds of a capacity finding.
const (
	CapacityTrend   = "trend"
	CapacityRequest = "request"
	CapacityNode    = "node"
)

// CapacityFinding is one thing the Capacity review measured: a limit more
// than a day away, a request far from its use, a node always full or
// always empty.
type CapacityFinding struct {
	Cluster string
	Kind    string
	Object  firetest.Object
	// Check is the catalogue's item of a trend (volume.space), "vcpu" or
	// "memory" of a request or a node.
	Check string
	// Now is the level now, or the usual use, and Against what it is held
	// against, both in Unit ("bytes", "vcpu", "ratio", "count").
	Now, Against float64
	Unit         string
	// PerHour is a trend's slope toward its limit; From and To when it
	// reaches it, earliest to latest.
	PerHour  float64
	From, To time.Time
	Detail   string
	// WindowFrom and WindowTo are the history it was read from.
	WindowFrom, WindowTo time.Time
	RunKey               string
	Found                time.Time
}

// ErrNoCase is a fingerprint of a case there is not.
var ErrNoCase = errors.New("there is no such case")

// Store keeps the fingerprints, the similar cases and what the Capacity
// review found.
type Store interface {
	// PutFingerprint keeps a case's fingerprint in place of the one it
	// had; one with no shifts only takes that away.
	PutFingerprint(ctx context.Context, f Fingerprint) error
	// Fingerprints are those of the cases about one of the kinds of
	// object, the newest first.
	Fingerprints(ctx context.Context, kinds ...string) ([]Fingerprint, error)
	// SetSimilar keeps the cases an anomaly resembles, in order, in place
	// of those it had.
	SetSimilar(ctx context.Context, anomaly string, list []Similar) error
	// SimilarOf are the cases an anomaly resembles, the most alike first.
	SimilarOf(ctx context.Context, anomaly string) ([]Similar, error)
	// ReplaceCapacity keeps what a review found on a cluster in place of
	// what the one before did.
	ReplaceCapacity(ctx context.Context, cluster string, list []CapacityFinding) error
	// Capacity is what the last review found on the clusters.
	Capacity(ctx context.Context, clusters []string) ([]CapacityFinding, error)
}
