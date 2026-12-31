// Package profiles keeps the profiles of the metrics the watch watches
// (Phase 14 M3, MX-11; docs/observability.md, "How a series is watched"):
// the curated catalogue of what matters for workloads, nodes and claims,
// the nightly pass that works out a profile for each metric on each
// object from its recent history without the spans known to be abnormal,
// and the repository that keeps them (series_profile_passes,
// series_profiles, series_profile_exclusions).
//
// This file holds the types and the interfaces the parts of M3 agreed on
// (the contract commit). The catalogue, the pass and the repository are
// this package's own work; the repository is under a name of its own and
// implements Reader.
package profiles

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/stats"
)

// What a catalogue item is about (Item.ObjectKind).
const (
	ObjectWorkload = "workload" // a Deployment, StatefulSet or DaemonSet, its pods pooled
	ObjectNode     = "node"
	ObjectVolume   = "volume" // a PersistentVolumeClaim
)

// CheckConstantBreak is the check a watched namespace's constant series
// that changed is found under. The catalogue's own keys are the check
// names its findings are found under (decision 16: workload.memory-floor,
// node.filesystem, volume.space…); they are this package's Catalogue.
const CheckConstantBreak = "metric.constant-break"

// The states of a nightly pass (series_profile_passes.state).
const (
	PassRunning = "running"
	PassDone    = "done"
	// PassPartial: some catalogue items or namespaces could not be read.
	PassPartial = "partial"
	// PassFailed: none could.
	PassFailed = "failed"
)

// Item is one entry of the curated catalogue (decision 16).
type Item struct {
	// Key is its check name (workload.memory-floor); Title says it for
	// people ("Memory floor").
	Key   string
	Title string
	// ObjectKind is one of the Object constants.
	ObjectKind string
	// Metric is the metric it reads (container_memory_working_set_bytes).
	Metric string
	// AppMetric is the application's own metric the query reads where the
	// store has none of Metric (process_open_fds); "" for none.
	AppMetric string
	// Query is the series to profile, a template that this package fills
	// with one namespace at a time (for a node or a claim item, as it
	// says); LimitQuery the limit's series, "" for none.
	Query      string
	LimitQuery string
	// Tests are the finding kinds run on it (stats.Finding…), Checks what
	// a person should look at first when it fires.
	Tests  []string
	Checks []string
	// Added by part B, beyond the contract's fields: By is what its
	// series are labelled by, which says their object (a By constant);
	// Unit its values' (a metrics.Unit…); Counter says the series is a
	// counter; LimitBelow says it falls toward its limit (free memory,
	// free disk), which is 0 when LimitQuery is ""; LimitText names the
	// limit in words.
	By         string
	Unit       string
	Counter    bool
	LimitBelow bool
	LimitText  string
}

// CatalogueFunc is the shape of Catalogue: the curated catalogue, in the
// order the pass profiles it (nodes, claims, then workloads).
type CatalogueFunc func() []Item

// Pass is a row of series_profile_passes: one nightly pass on a cluster.
type Pass struct {
	// ID is series_profile_pass_id; Cluster the cluster's id.
	ID      string
	Cluster string
	// Started is when it began, Ended when it ended (nil while it runs).
	Started time.Time
	Ended   *time.Time
	// State is one of the Pass constants.
	State string
	// Profiled, Removed and Capped count the profiles it wrote, those it
	// deleted (not renewed in three passes) and the series it left out
	// for the cap; Queries the queries it asked.
	Profiled int
	Removed  int
	Capped   int
	Queries  int
	// Error says why it was partial or failed; "" otherwise.
	Error string
}

// Reader is what the other parts read of the profiles: the agents' tools
// (describe_metric), the Timeline, Lestrade's lanes and Administration ›
// Observability › Early warnings. The repository implements it; a reader
// that filters by what a person may see does so itself, by the objects.
type Reader interface {
	// Profile is the profile of metric on obj under the catalogue item
	// catalogueKey ("" for a signature's metric or a watched namespace's);
	// false when there is none.
	Profile(ctx context.Context, cluster, catalogueKey, metric string, obj firetest.Object) (stats.Profile, bool, error)
	// Of are every profile of obj: its catalogue items, its signatures'
	// metrics and its constant series.
	Of(ctx context.Context, cluster string, obj firetest.Object) ([]stats.Profile, error)
	// Watched is how many profiles a cluster has, and its last pass (nil
	// when none ran).
	Watched(ctx context.Context, cluster string) (count int, last *Pass, err error)
}
