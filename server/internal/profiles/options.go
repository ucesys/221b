package profiles

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/options"
)

// --- The nightly pass's limits (MX-43; after M3, the owner, December 17,
// 2026) ---
//
// The cap of 2,000 profiles a cluster was a guess, fixed in code, and it
// dropped the last namespaces' workloads without a word. Both limits are
// options now, read at each pass's start: how many profiles a cluster
// keeps, and how long a pass may ask the cluster's store.

// The options and what they take. A pass's budget ends an hour before
// StaleAfter at the latest: a longer pass would be taken for one whose
// replica stopped.
const (
	OptionPerCluster  = "observability.profiles_per_cluster"
	DefaultPerCluster = 20_000
	MinPerCluster     = 100
	MaxPerCluster     = 100_000

	OptionPassMinutes  = "observability.pass_minutes"
	DefaultPassMinutes = 60
	MinPassMinutes     = 5
	MaxPassMinutes     = 300
)

// The options' own page.
const (
	OptionPage = "Administration › Observability › Profiles"
	OptionLink = "#/admin/observability/profiles"
)

// OptionSet is the set of both limits, saved together.
const OptionSet = "observability.profiles"

// OptionGroup is the nightly pass's limits, in All options.
var OptionGroup = &options.Group{ID: "metric-profiles", Name: "Profiles", Sets: []options.Set{{
	ID: OptionSet, Name: "The nightly pass of the profiles", Page: OptionPage, Link: OptionLink,
	Options: []options.Option{{
		ID: OptionPerCluster, Name: "Profiles a cluster", Kind: options.Int, Default: DefaultPerCluster,
		Bounded: true, Min: MinPerCluster, Max: MaxPerCluster, Unit: "profiles",
		Description: "The most profiles Lestrade keeps of each cluster: what each watched metric on a node, a claim or a workload usually does. Past it the places are shared evenly among the namespaces, and what was left out is counted on the Profiles page. Read when a nightly pass begins; a lower number takes effect over the next three passes.",
	}, {
		ID: OptionPassMinutes, Name: "Nightly pass time budget", Kind: options.Int, Default: DefaultPassMinutes,
		Bounded: true, Min: MinPassMinutes, Max: MaxPassMinutes, Unit: "minutes",
		Description: "How long a cluster's nightly pass may ask its metrics store. When it ends, the pass keeps what it worked out and says how many parts it did not reach; the next pass begins with those, and their profiles stay as they were.",
	}},
}}}

// Limits are a pass's: the most profiles the cluster keeps, and how long
// the pass may ask the store.
type Limits struct {
	PerCluster int
	Budget     time.Duration
}

// DefaultLimits are the limits as built in.
func DefaultLimits() Limits {
	return Limits{PerCluster: DefaultPerCluster, Budget: DefaultPassMinutes * time.Minute}
}

// OptionReader reads an option that is a whole number
// (options.Registry.Int).
type OptionReader func(ctx context.Context, id string) (int, error)

// Limits are the options as they are now.
func (read OptionReader) Limits(ctx context.Context) (Limits, error) {
	n, err := read(ctx, OptionPerCluster)
	if err != nil {
		return DefaultLimits(), err
	}
	m, err := read(ctx, OptionPassMinutes)
	if err != nil {
		return DefaultLimits(), err
	}
	return Limits{PerCluster: n, Budget: time.Duration(m) * time.Minute}, nil
}
