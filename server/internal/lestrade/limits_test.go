package lestrade

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The profiles' limits and the steady lane's time (MX-43) ---

// A steady look longer than its interval is timed on each cluster, said
// once in the log, and counted in the day's record with the longest; one
// within it is only counted.
func TestASteadyLookLongerThanItsIntervalIsSaid(t *testing.T) {
	var logged bytes.Buffer
	slow := true
	m := newM3(t, t0.Add(time.Hour), nil, func(o *Options) {
		o.Steady = 30 * time.Millisecond
		o.Logger = slog.New(slog.NewTextHandler(&logged, nil))
		o.Clusters = func() []Cluster { return []Cluster{{ID: "c1", Name: "one"}, {ID: "c2", Name: "two"}} }
		ask := o.Querier
		o.Querier = func(ctx context.Context, cluster string) (firetest.Querier, time.Duration, error) {
			if slow && cluster == "c2" {
				time.Sleep(50 * time.Millisecond)
			}
			return ask(ctx, cluster)
		}
	})
	ctx := context.Background()
	m.w.Steady(ctx)
	if n := strings.Count(logged.String(), "a steady look took longer than its interval"); n != 1 || !strings.Contains(logged.String(), "c2 ") {
		t.Fatalf("said %d times: %s", n, logged.String())
	}
	m.w.Steady(ctx)
	r := m.w.Report(ctx)
	if !strings.Contains(r, "- Looks: 2; longer than their 30ms: 2\n") || !strings.Contains(r, "- The longest on one cluster: ") || !strings.Contains(r, " on c2, at 2026-12-01 15:02 UTC.") {
		t.Fatalf("the day's record:\n%s", r)
	}
	// The next day's record starts again; a look within its interval.
	slow, m.w.o.Steady = false, time.Hour
	m.w.Steady(ctx)
	if r := m.w.Report(ctx); !strings.Contains(r, "- Looks: 1; longer than their 60 minutes: 0\n") || strings.Contains(r, "The longest on one cluster") {
		t.Fatalf("the next day's record:\n%s", r)
	}
	if r := m.w.Report(ctx); strings.Contains(r, "### The steady lane") {
		t.Fatalf("a day with no steady look:\n%s", r)
	}
}

// A look that ends before every cluster was looked at leaves the rest to
// the next, which begins with them: no cluster is the one always left out.
func TestTheNextLookBeginsWithTheClusterTheLastDidNotReach(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	var stop context.CancelFunc
	m := newM3(t, t0.Add(time.Hour), nil, func(o *Options) {
		o.Clusters = func() []Cluster { return []Cluster{{ID: "c1"}, {ID: "c2"}, {ID: "c3"}} }
		ask := o.Querier
		o.Querier = func(ctx context.Context, cluster string) (firetest.Querier, time.Duration, error) {
			mu.Lock()
			defer mu.Unlock()
			asked = append(asked, cluster)
			if stop != nil {
				stop()
			}
			return ask(ctx, cluster)
		}
	})
	for _, want := range []string{"c1", "c2", "c3", "c1"} {
		var ctx context.Context
		ctx, stop = context.WithCancel(context.Background())
		asked = nil
		m.w.Steady(ctx)
		if !slices.Equal(asked, []string{want}) {
			t.Fatalf("the look reached %v, want %s", asked, want)
		}
	}
	if r := m.w.Report(context.Background()); !strings.Contains(r, "- Looks: 4; longer than their 5 minutes: 4\n") {
		t.Fatalf("looks cut short are not counted:\n%s", r)
	}
	// One with the time for all of them begins where the last stopped, and
	// the one after as they are listed.
	stop = nil
	for _, want := range [][]string{{"c2", "c3", "c1"}, {"c1", "c2", "c3"}} {
		asked = nil
		m.w.Steady(context.Background())
		if !slices.Equal(asked, want) {
			t.Fatalf("the look reached %v, want %v", asked, want)
		}
	}
}

// countingStore counts the reads of a cluster's profiles.
type countingStore struct {
	profiles.Store
	lists, constants int
}

func (c *countingStore) List(ctx context.Context, cluster string) ([]stats.Profile, error) {
	c.lists++
	return c.Store.List(ctx, cluster)
}

func (c *countingStore) Constants(ctx context.Context, cluster string) ([]stats.Profile, error) {
	c.constants++
	return c.Store.Constants(ctx, cluster)
}

// A look of the steady lane reads a cluster's profiles once, however many
// signatures are profile tests; the fast lane, every 30 seconds, reads the
// constant series alone.
func TestALookReadsTheProfilesOnce(t *testing.T) {
	var s *countingStore
	m := newM3(t, t0.Add(2*time.Hour), map[string]time.Time{"leak-after-rollout": t0}, func(o *Options) {
		s = &countingStore{Store: o.Profiles}
		o.Profiles = s
	})
	for _, n := range []string{"one", "two", "three"} {
		m.store.Watch(signatures.Signature{ID: "sig-" + n, Check: "engine.leak-" + n, State: signatures.StateLive},
			signatures.Version{ID: "ver-" + n, Detector: firetest.DetectorRisingFloor, Metric: "container_memory_working_set_bytes", AppliesKind: "Deployment", Severity: "warning"})
	}
	m.w.Steady(context.Background())
	if s.lists != 1 || s.constants != 0 {
		t.Errorf("a steady look read the profiles %d times, the constant series %d", s.lists, s.constants)
	}
	s.lists = 0
	m.w.Look(context.Background())
	if s.lists != 0 || s.constants != 1 {
		t.Errorf("a fast look read every profile %d times, the constant series %d", s.lists, s.constants)
	}
}

// The nightly pass goes by the limits as the options say when it begins,
// and the day's record links to the page that reviews it.
func TestTheNightlyPassGoesByItsLimits(t *testing.T) {
	ctx := context.Background()
	limits := profiles.Limits{PerCluster: 1, Budget: time.Hour}
	m := newM3(t, t0.Add(2*time.Hour), map[string]time.Time{"leak-after-rollout": t0, "constant-break": t0.Add(24 * time.Hour)}, func(o *Options) {
		o.WatchedNamespaces = func(context.Context, string) ([]string, error) { return []string{"storage"}, nil }
		o.Classify = stats.Classify
		o.ProfileLimits = func(context.Context) (profiles.Limits, error) { return limits, nil }
	})
	c := Cluster{ID: "c1", Name: "one"}
	m.w.RunPass(ctx, c)
	if n, last, _ := m.profiles.Watched(ctx, "c1"); n != 1 || last.Capped == 0 {
		t.Fatalf("a cap of one: %d %+v", n, last)
	}
	limits.PerCluster = 100
	m.clock.set(t0.Add(3 * time.Hour))
	m.w.RunPass(ctx, c)
	if n, last, _ := m.profiles.Watched(ctx, "c1"); n < 2 || last.Capped != 0 {
		t.Fatalf("a cap of 100: %d %+v", n, last)
	}
	if r := m.w.Report(ctx); !strings.Contains(r, "[Administration › Observability › Profiles](#/admin/observability/profiles)") {
		t.Fatalf("the day's record does not lead to the page:\n%s", r)
	}
}
