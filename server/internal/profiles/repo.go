package profiles

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/stats"
)

// Store keeps the profiles and the nightly passes (database.md, *Writing a
// domain's repository*): in the database (PG) or in memory for the tests
// (Memory). Both keep the same promises, tested by one set of tests. It
// is the profiles' repository, and implements Reader.
type Store interface {
	Reader
	// List are every profile of a cluster, in the order of the cap
	// (the catalogue, then the signatures' metrics, then the watched
	// namespaces'), each with its exclusions.
	List(ctx context.Context, cluster string) ([]stats.Profile, error)
	// Newest is when a cluster's profiles were last worked out: the
	// newest profile's profiled_at, or the last pass's start when that is
	// later; zero for neither.
	Newest(ctx context.Context, cluster string) (time.Time, error)
	// StartPass records a pass begun (state running); EndPass ends it
	// with its state, counts and error, and keeps a cluster's newest
	// KeepPasses passes only.
	StartPass(ctx context.Context, p Pass) error
	EndPass(ctx context.Context, p Pass) error
	// FailStale ends as failed the passes of a cluster still running that
	// began before a moment: a replica that stopped in the middle of one.
	FailStale(ctx context.Context, cluster string, before, at time.Time) error
	// Passes are a cluster's last n passes that ended done or partial,
	// the newest first.
	Passes(ctx context.Context, cluster string, n int) ([]Pass, error)
	// Upsert writes profiles in place, by what they are of (the cluster,
	// the catalogue item, the metric and the object), with their
	// exclusions; a new one is given its ID.
	Upsert(ctx context.Context, list []stats.Profile) error
	// Remove deletes a cluster's profiles last worked out before a moment,
	// and says how many.
	Remove(ctx context.Context, cluster string, before time.Time) (int, error)
}

// KeepPasses is how many passes of a cluster are kept: enough to say the
// last few nights, and to tell which profiles were not renewed in three.
const KeepPasses = 14

// profileKey is what a profile is of: its unique key.
type profileKey struct {
	cluster, catalogue, metric, kind, namespace, name string
}

func keyOf(p stats.Profile) profileKey {
	return profileKey{p.Object.Cluster, p.CatalogueKey, p.Metric, p.Object.Kind, p.Object.Namespace, p.Object.Name}
}

// sameObject says whether two objects are one: kind, namespace and name.
func sameObject(a, b firetest.Object) bool {
	return a.Kind == b.Kind && a.Namespace == b.Namespace && a.Name == b.Name
}

// watchedOrder is the cap's order of what a profile is watched for.
var watchedOrder = map[string]int{stats.WatchedCatalogue: 0, stats.WatchedSignature: 1, stats.WatchedNamespace: 2}

// catalogueOrder is each catalogue item's place.
var catalogueOrder = func() map[string]int {
	m := map[string]int{}
	for i, it := range catalogue {
		m[it.Key] = i
	}
	return m
}()

// compareProfiles orders profiles as List lists them.
func compareProfiles(a, b stats.Profile) int {
	return cmp.Or(
		cmp.Compare(watchedOrder[a.WatchedFor], watchedOrder[b.WatchedFor]),
		cmp.Compare(catalogueOrder[a.CatalogueKey], catalogueOrder[b.CatalogueKey]),
		cmp.Compare(a.Object.Namespace, b.Object.Namespace),
		cmp.Compare(a.Object.Kind, b.Object.Kind),
		cmp.Compare(a.Object.Name, b.Object.Name),
		cmp.Compare(a.Metric, b.Metric),
	)
}

// Memory is the profiles in memory, for the tests.
type Memory struct {
	mu       sync.Mutex
	profiles map[profileKey]stats.Profile
	passes   []Pass
	ids      int
}

// NewMemory is an empty store in memory.
func NewMemory() *Memory { return &Memory{profiles: map[profileKey]stats.Profile{}} }

var _ Store = (*Memory)(nil)

func cloneProfile(p stats.Profile) stats.Profile {
	p.Exclusions = slices.Clone(p.Exclusions)
	if p.Constant != nil {
		c := *p.Constant
		p.Constant = &c
	}
	if p.Limit != nil {
		l := *p.Limit
		p.Limit = &l
	}
	return p
}

func (m *Memory) List(_ context.Context, cluster string) ([]stats.Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []stats.Profile
	for _, p := range m.profiles {
		if p.Object.Cluster == cluster {
			out = append(out, cloneProfile(p))
		}
	}
	slices.SortFunc(out, compareProfiles)
	return out, nil
}

func (m *Memory) Profile(_ context.Context, cluster, catalogueKey, metric string, obj firetest.Object) (stats.Profile, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.profiles[profileKey{cluster, catalogueKey, metric, obj.Kind, obj.Namespace, obj.Name}]
	if !ok {
		return stats.Profile{}, false, nil
	}
	return cloneProfile(p), true, nil
}

func (m *Memory) Of(_ context.Context, cluster string, obj firetest.Object) ([]stats.Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []stats.Profile
	for _, p := range m.profiles {
		if p.Object.Cluster == cluster && sameObject(p.Object, obj) {
			out = append(out, cloneProfile(p))
		}
	}
	slices.SortFunc(out, compareProfiles)
	return out, nil
}

func (m *Memory) Watched(_ context.Context, cluster string) (int, *Pass, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, p := range m.profiles {
		if p.Object.Cluster == cluster {
			n++
		}
	}
	var last *Pass
	for _, p := range m.passes {
		if p.Cluster == cluster && (last == nil || p.Started.After(last.Started)) {
			c := clonePass(p)
			last = &c
		}
	}
	return n, last, nil
}

func clonePass(p Pass) Pass {
	if p.Ended != nil {
		e := *p.Ended
		p.Ended = &e
	}
	return p
}

func (m *Memory) Newest(_ context.Context, cluster string) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var t time.Time
	for _, p := range m.profiles {
		if p.Object.Cluster == cluster && p.ProfiledAt.After(t) {
			t = p.ProfiledAt
		}
	}
	for _, p := range m.passes {
		if p.Cluster == cluster && p.Started.After(t) {
			t = p.Started
		}
	}
	return t, nil
}

func (m *Memory) StartPass(_ context.Context, p Pass) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.State = PassRunning
	p.Started = p.Started.UTC()
	m.passes = append(m.passes, clonePass(p))
	return nil
}

func (m *Memory) EndPass(_ context.Context, p Pass) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.passes {
		if m.passes[i].ID == p.ID {
			kept := m.passes[i]
			p.Cluster, p.Started = kept.Cluster, kept.Started
			m.passes[i] = clonePass(p)
		}
	}
	// A cluster's newest KeepPasses passes are kept; a profile renewed by
	// one removed keeps no pass.
	for _, kept := range m.passes {
		if kept.ID == p.ID {
			m.trim(kept.Cluster)
			break
		}
	}
	return nil
}

// trim keeps a cluster's newest KeepPasses passes.
func (m *Memory) trim(cluster string) {
	var mine []Pass
	for _, p := range m.passes {
		if p.Cluster == cluster {
			mine = append(mine, p)
		}
	}
	if len(mine) <= KeepPasses {
		return
	}
	slices.SortFunc(mine, func(a, b Pass) int { return b.Started.Compare(a.Started) })
	gone := map[string]bool{}
	for _, p := range mine[KeepPasses:] {
		gone[p.ID] = true
	}
	m.passes = slices.DeleteFunc(m.passes, func(p Pass) bool { return gone[p.ID] })
	for k, p := range m.profiles {
		if gone[p.PassID] {
			p.PassID = ""
			m.profiles[k] = p
		}
	}
}

func (m *Memory) FailStale(_ context.Context, cluster string, before, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, p := range m.passes {
		if p.Cluster == cluster && p.State == PassRunning && p.Started.Before(before) {
			e := at.UTC()
			m.passes[i].State, m.passes[i].Ended, m.passes[i].Error = PassFailed, &e, StaleError
		}
	}
	return nil
}

// StaleError is what a pass left running by a replica that stopped says.
const StaleError = "the replica that ran it stopped before it ended"

func (m *Memory) Passes(_ context.Context, cluster string, n int) ([]Pass, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Pass
	for _, p := range m.passes {
		if p.Cluster == cluster && (p.State == PassDone || p.State == PassPartial) {
			out = append(out, clonePass(p))
		}
	}
	slices.SortFunc(out, func(a, b Pass) int { return b.Started.Compare(a.Started) })
	if len(out) > n {
		out = out[:n]
	}
	return out, nil
}

func (m *Memory) Upsert(_ context.Context, list []stats.Profile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range list {
		k := keyOf(p)
		if old, ok := m.profiles[k]; ok {
			p.ID = old.ID
		}
		if p.ID == "" {
			m.ids++
			p.ID = memoryID(m.ids)
		}
		m.profiles[k] = cloneProfile(p)
	}
	return nil
}

// memoryID is a profile's id in memory, shaped as a UUID.
func memoryID(n int) string {
	const hex = "0123456789abcdef"
	b := []byte("00000000-0000-4000-8000-000000000000")
	for i := len(b) - 1; n > 0 && i >= 0; i-- {
		if b[i] == '-' {
			continue
		}
		b[i] = hex[n%16]
		n /= 16
	}
	return string(b)
}

func (m *Memory) Remove(_ context.Context, cluster string, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, p := range m.profiles {
		if p.Object.Cluster == cluster && p.ProfiledAt.Before(before) {
			delete(m.profiles, k)
			n++
		}
	}
	return n, nil
}
