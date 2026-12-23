package profiles

import (
	"context"
	"math"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The nightly pass on the simulated Prometheus (MX-11) ---
//
// The pass runs as Lestrade's nightly lane wires it, against the
// simulator's store through the metrics client bound as the console
// itself. The statistics are part A's: here a stand-in classifies (a
// series of one value is constant, any other oscillating) and records
// what it was given, so that what the pass left out can be checked.

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// sim is the simulated store with scenarios running, each from its zero,
// and the console's querier of it.
func sim(t *testing.T, c *clock, scenarios map[string]time.Time) firetest.Querier {
	t.Helper()
	p, err := promsim.New(promsim.Options{Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	for s, zero := range scenarios {
		if err := p.Start(s, zero); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{})
	if err != nil {
		t.Fatal(err)
	}
	return firetest.Bind(metrics.NewClient(tr, metrics.Limits{}, nil, nil, c.now), sc)
}

// classified is what the stand-in for part A's Classify was given.
type classified struct {
	mu    sync.Mutex
	calls []classifyCall
}

type classifyCall struct {
	points   []metrics.Point
	abnormal []stats.Span
}

func (c *classified) classify(points []metrics.Point, step time.Duration, counter bool, abnormal []stats.Span, now time.Time) stats.Profile {
	c.mu.Lock()
	c.calls = append(c.calls, classifyCall{points: slices.Clone(points), abnormal: slices.Clone(abnormal)})
	c.mu.Unlock()
	if len(points) < 2 {
		return stats.Profile{Kind: stats.ProfileTooLittleHistory}
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	var vs []float64
	for _, p := range points {
		lo, hi = min(lo, p.V), max(hi, p.V)
		vs = append(vs, p.V)
	}
	pr := stats.Profile{Kind: stats.ProfileOscillating, Median: Median(vs), Min: lo, Max: hi}
	if lo == hi {
		v := lo
		pr.Kind, pr.Constant = stats.ProfileConstant, &v
	}
	return pr
}

// everyTwentyMinutes is a stand-in for part A's Cycle.
func everyTwentyMinutes([]metrics.Point, time.Duration) (time.Duration, bool) {
	return 20 * time.Minute, true
}

func passer(s Store, c *clock, q firetest.Querier, cl *classified, o PassOptions) *Passer {
	o.Store, o.Classify, o.Cycle, o.Now = s, cl.classify, everyTwentyMinutes, c.now
	o.Querier = func(context.Context, string) (firetest.Querier, time.Duration, error) {
		return q, 30 * time.Second, nil
	}
	return NewPasser(o)
}

// limitsOf gives a pass its limits.
func limitsOf(perCluster int, budget time.Duration) func(context.Context) (Limits, error) {
	return func(context.Context) (Limits, error) { return Limits{PerCluster: perCluster, Budget: budget}, nil }
}

var (
	queryEngine = firetest.Object{Cluster: "c1", Kind: "Deployment", Namespace: "analytics", Name: "query-engine"}
	minio       = firetest.Object{Cluster: "c1", Kind: "StatefulSet", Namespace: "storage", Name: "minio"}
)

// The pass on promsim writes the expected profiles: the leak's workload's
// memory floor, pooled over its two pods across the rollout (the
// ReplicaSets of a Deployment are one workload), with its cycle and its
// 8 GiB limit; and the watched namespace's constant series, at its value.
// A firing span on one of the workload's pods is listed in its
// exclusions, and no point within it reached the classification (MX-11).
func TestThePassOnTheSimulatorWritesTheExpectedProfiles(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			c := &clock{t: t0.Add(2 * time.Hour)}
			q := sim(t, c, map[string]time.Time{"leak-after-rollout": t0, "constant-break": t0.Add(24 * time.Hour)}) // minio breaks a day later
			cl := &classified{}
			s := mk(t)
			span := stats.Span{From: t0.Add(30 * time.Minute), To: t0.Add(time.Hour), Reason: stats.SpanEarlyWarning, Ref: "00000000-0000-4000-8000-0000000000ab"}
			pod := firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "analytics", Name: "query-engine-7c8b5-m9q4z", WorkloadKind: "Deployment", WorkloadName: "query-engine"}
			elsewhere := firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "analytics", Name: "other-0"}
			p := passer(s, c, q, cl, PassOptions{
				Watched: func(context.Context, string) ([]string, error) { return []string{"storage"}, nil },
				Abnormal: func(_ context.Context, cluster string, from, to time.Time) ([]ObjectSpan, error) {
					return []ObjectSpan{{Object: pod, Span: span}, {Object: elsewhere, Span: stats.Span{From: from, To: to, Reason: stats.SpanAlert}}}, nil
				},
			})
			got, err := p.Run(context.Background(), "c1")
			if err != nil {
				t.Fatal(err)
			}
			if got.State != PassDone || got.Profiled != 2 || got.Capped != 0 || got.Queries == 0 || got.Error != "" {
				t.Fatalf("the pass: %+v", got)
			}
			mem, ok, err := s.Profile(context.Background(), "c1", "workload.memory-floor", "container_memory_working_set_bytes", queryEngine)
			if err != nil || !ok {
				t.Fatalf("the memory floor's profile: %v %v", ok, err)
			}
			if mem.WatchedFor != stats.WatchedCatalogue || mem.Kind != stats.ProfileOscillating || mem.Series != 2 || mem.Cycle != 20*time.Minute ||
				mem.Limit == nil || mem.Limit.Value != 8*(1<<30) || mem.PassID != got.ID || !mem.ProfiledAt.Equal(t0.Add(2*time.Hour)) {
				t.Fatalf("the memory floor's profile: %+v", mem)
			}
			if mem.Query != `sum by (namespace, pod) (container_memory_working_set_bytes{namespace="analytics",pod=~"query-engine-[bcdfghjklmnpqrstvwxz2456789]{1,10}-[bcdfghjklmnpqrstvwxz2456789]{5}",container!="",container!="POD"})` {
				t.Fatalf("its query: %s", mem.Query)
			}
			// The firing span on its pod is listed and left out; the alert on
			// a pod of another workload is not.
			if len(mem.Exclusions) != 1 || mem.Exclusions[0].Reason != stats.SpanEarlyWarning || !mem.Exclusions[0].From.Equal(span.From) || mem.Excluded != 30*time.Minute {
				t.Fatalf("its exclusions: %+v (%s)", mem.Exclusions, mem.Excluded)
			}
			var leak *classifyCall
			for i, call := range cl.calls {
				if len(call.abnormal) == 1 && call.abnormal[0].Ref == span.Ref {
					leak = &cl.calls[i]
				}
			}
			if leak == nil || len(leak.points) == 0 {
				t.Fatalf("the classification was not given the workload's span: %d calls", len(cl.calls))
			}
			for _, pt := range leak.points {
				if !pt.T.Before(span.From) && !pt.T.After(span.To) {
					t.Fatalf("a point within the firing span reached the classification: %s", pt.T)
				}
			}
			// The watched namespace's constant series, at its value.
			con, ok, err := s.Profile(context.Background(), "c1", "", "minio_heal_objects_errors_total", minio)
			if err != nil || !ok {
				t.Fatalf("the constant series' profile: %v %v", ok, err)
			}
			if con.WatchedFor != stats.WatchedNamespace || con.Kind != stats.ProfileConstant || con.Constant == nil || *con.Constant != 0 || con.Series != 2 {
				t.Fatalf("the constant series' profile: %+v", con)
			}
			if n, last, err := s.Watched(context.Background(), "c1"); err != nil || n != 2 || last == nil || last.ID != got.ID || last.State != PassDone {
				t.Fatalf("watched: %d %+v %v", n, last, err)
			}
		})
	}
}

// A series that broke within the history is no constant series: the pass
// after minio-1's break watches minio's no more, unless the break fell in
// a span known to be abnormal there (decision 14).
func TestABrokenSeriesIsConstantOnlyOutsideItsAbnormalSpans(t *testing.T) {
	c := &clock{t: t0.Add(30 * time.Minute)}
	q := sim(t, c, map[string]time.Time{"constant-break": t0})
	s := NewMemory()
	watched := func(context.Context, string) ([]string, error) { return []string{"storage"}, nil }
	if got, err := passer(s, c, q, &classified{}, PassOptions{Watched: watched}).Run(context.Background(), "c1"); err != nil || got.Profiled != 0 {
		t.Fatalf("after the break: %+v %v", got, err)
	}
	m1 := firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "storage", Name: "minio-1", WorkloadKind: "StatefulSet", WorkloadName: "minio"}
	abnormal := func(context.Context, string, time.Time, time.Time) ([]ObjectSpan, error) {
		return []ObjectSpan{{Object: m1, Span: stats.Span{From: t0.Add(-5 * time.Minute), To: t0.Add(30 * time.Minute), Reason: stats.SpanAlert}}}, nil
	}
	got, err := passer(s, c, q, &classified{}, PassOptions{Watched: watched, Abnormal: abnormal}).Run(context.Background(), "c1")
	if err != nil || got.Profiled != 1 {
		t.Fatalf("with the break in an abnormal span: %+v %v", got, err)
	}
	if p, ok, _ := s.Profile(context.Background(), "c1", "", "minio_heal_objects_errors_total", minio); !ok || p.Kind != stats.ProfileConstant || len(p.Exclusions) != 1 {
		t.Fatalf("the profile: %+v", p)
	}
}

// A profile not renewed in three passes goes; the cap holds, in the
// catalogue's order first, and what it left out is counted (decision 13).
func TestAProfileNotRenewedInThreePassesGoesAndTheCapHolds(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			c := &clock{t: t0.Add(2 * time.Hour)}
			q := sim(t, c, map[string]time.Time{"leak-after-rollout": t0, "constant-break": t0.Add(24 * time.Hour)}) // minio breaks a day later
			s := mk(t)
			ctx := context.Background()
			watched := func(context.Context, string) ([]string, error) { return []string{"storage"}, nil }
			// The cap at one: the catalogue's profile is kept, the namespace's
			// counted.
			capped := passer(s, c, q, &classified{}, PassOptions{Watched: watched, Limits: limitsOf(1, time.Hour)})
			got, err := capped.Run(ctx, "c1")
			if err != nil || got.Profiled != 1 || got.Capped != 1 || got.State != PassDone {
				t.Fatalf("capped: %+v %v", got, err)
			}
			if _, ok, _ := s.Profile(ctx, "c1", "workload.memory-floor", "container_memory_working_set_bytes", queryEngine); !ok {
				t.Fatal("the catalogue's profile was not kept first")
			}
			if _, ok, _ := s.Profile(ctx, "c1", "", "minio_heal_objects_errors_total", minio); ok {
				t.Fatal("a profile past the cap was kept")
			}
			// Then the namespace is no longer watched: its profile, renewed by
			// the first full pass, is not renewed by the next three.
			c.set(t0.Add(2*time.Hour + time.Minute))
			if got, err := passer(s, c, q, &classified{}, PassOptions{Watched: watched}).Run(ctx, "c1"); err != nil || got.Profiled != 2 {
				t.Fatalf("the full pass: %+v %v", got, err)
			}
			unwatched := passer(s, c, q, &classified{}, PassOptions{})
			for i, want := range []struct{ removed, left int }{{0, 2}, {0, 2}, {1, 1}} {
				c.set(t0.Add(2*time.Hour + time.Duration(i+2)*time.Minute))
				got, err := unwatched.Run(ctx, "c1")
				if err != nil || got.Removed != want.removed {
					t.Fatalf("pass %d after: %+v %v", i+1, got, err)
				}
				if n, _, _ := s.Watched(ctx, "c1"); n != want.left {
					t.Fatalf("pass %d after: %d profiles, want %d", i+1, n, want.left)
				}
			}
			if _, ok, _ := s.Profile(ctx, "c1", "", "minio_heal_objects_errors_total", minio); ok {
				t.Fatal("the profile not renewed in three passes is still there")
			}
		})
	}
}

// Without the statistics a pass fails, saying so; a store that cannot be
// asked begins none.
func TestAPassWithoutTheStatisticsFails(t *testing.T) {
	c := &clock{t: t0}
	s := NewMemory()
	p := NewPasser(PassOptions{Store: s, Now: c.now, Querier: func(context.Context, string) (firetest.Querier, time.Duration, error) {
		return sim(t, c, map[string]time.Time{"leak-after-rollout": t0}), 0, nil
	}})
	got, err := p.Run(context.Background(), "c1")
	if err != nil || got.State != PassFailed || got.Error != ErrNotWired.Error() {
		t.Fatalf("%+v %v", got, err)
	}
	if _, last, _ := s.Watched(context.Background(), "c1"); last == nil || last.State != PassFailed {
		t.Fatalf("not recorded: %+v", last)
	}
}

// The history is 14 days, or the store's reach where shorter (part R's).
func TestTheHistoryIsTheStoresReachWhereShorter(t *testing.T) {
	c := &clock{t: t0.Add(2 * time.Hour)}
	q := sim(t, c, map[string]time.Time{"leak-after-rollout": t0})
	s := NewMemory()
	reach := t0.Add(-30 * time.Minute)
	p := passer(s, c, q, &classified{}, PassOptions{Reach: func(context.Context, string) (time.Time, bool) { return reach, true }})
	if _, err := p.Run(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	mem, ok, _ := s.Profile(context.Background(), "c1", "workload.memory-floor", "container_memory_working_set_bytes", queryEngine)
	if !ok || mem.HistoryStart.Before(reach) {
		t.Fatalf("read from before the reach: %+v", mem)
	}
}

// The kubelet of kube-prometheus-stack 87 exports container_threads but no
// container_threads_max: the threads' profile is worked out with no limit
// known, and the pass does not fail for it.
func TestTheThreadsAreProfiledWithNoLimitKnown(t *testing.T) {
	c := &clock{t: t0.Add(time.Hour)}
	p, err := promsim.New(promsim.Options{Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	script := `history 2h
load 30s
  container_threads{namespace="analytics", pod="engine-executor-0", container="executor", job="kubelet"} 40+0x360
  kube_pod_info{namespace="analytics", pod="engine-executor-0", node="w-01", created_by_kind="StatefulSet", created_by_name="engine-executor", job="kube-state-metrics"} 1x360
`
	if err := p.Load("threads", script, t0); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	sc, _ := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{})
	q := firetest.Bind(metrics.NewClient(tr, metrics.Limits{}, nil, nil, c.now), sc)
	s := NewMemory()
	got, err := passer(s, c, q, &classified{}, PassOptions{}).Run(context.Background(), "c1")
	if err != nil || got.State != PassDone || got.Profiled != 1 {
		t.Fatalf("the pass: %+v %v", got, err)
	}
	wl := firetest.Object{Cluster: "c1", Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}
	pr, ok, _ := s.Profile(context.Background(), "c1", "workload.threads", "container_threads", wl)
	if !ok || pr.Limit != nil {
		t.Fatalf("the threads' profile: %v %+v", ok, pr.Limit)
	}
}
