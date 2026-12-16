package lestrade

import (
	"context"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// A departure from the same hour on the steady lane (after M3): the lane
// reads at most a day, and the departure needs the same moments on 3
// earlier days, so it was never found. Two StatefulSets of shop use vCPU
// on a daily rhythm, 0.2 vCPU at the zero's hour and 0.8 twelve hours
// from it, for five days; for the last two hours sessions-api uses 0.3
// vCPU more than at the same hour on the days before, and steady-api
// follows its rhythm. The nightly pass, before the departure, finds both
// seasonal. Only sessions-api's is a departure, raised from the earlier
// days the look reads three seasons back: with its own day's window, the
// same hour on 4 earlier days.

// askedQueries records the range queries a look asks.
type askedQueries struct {
	firetest.Querier
	mu     sync.Mutex
	ranges []metrics.Range
}

func (a *askedQueries) QueryRange(ctx context.Context, q string, r metrics.Range) (metrics.Result, error) {
	a.mu.Lock()
	a.ranges = append(a.ranges, r)
	a.mu.Unlock()
	return a.Querier.QueryRange(ctx, q, r)
}

// earlierAsked counts the range queries that end a season or more before
// at: the earlier seasons' reads.
func (a *askedQueries) earlierAsked(at time.Time) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, r := range a.ranges {
		if !r.End.After(at.Add(-24 * time.Hour)) {
			n++
		}
	}
	return n
}

// seasonalOnTheLane runs the nightly pass three hours before at and a
// steady look at at over shop's two StatefulSets, with the statistics'
// own tests; reach, when set, is the store's reach the watch is told.
func seasonalOnTheLane(t *testing.T, at time.Time, reach time.Time) (map[string]Anomaly, *askedQueries) {
	t.Helper()
	day := 24 * time.Hour
	asked := &askedQueries{}
	m := newM3(t, at.Add(-3*time.Hour), nil, func(o *Options) {
		o.ObservationCases, o.Evidence, o.Verdicts, o.Notifier = nil, nil, nil, nil
		o.Tests, o.Classify, o.Cycle = stats.Tests, stats.Classify, stats.Cycle
		if !reach.IsZero() {
			o.Reach = func(context.Context, string) (time.Time, bool) { return reach, true }
		}
		p, q := simStore(t, o.Now, nil)
		asked.Querier = q
		p.AddGenerated("seasonal", seasonalSeries(at), nil)
		o.Querier = func(context.Context, string) (firetest.Querier, time.Duration, error) {
			return asked, 30 * time.Second, nil
		}
	})
	m.w.RunPass(context.Background(), Cluster{ID: "c1"})
	list, err := m.profiles.List(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, pr := range list {
		if pr.Object.Namespace == "shop" && pr.CatalogueKey == "workload.cpu" {
			n++
			if pr.Kind != stats.ProfileSeasonal || pr.Season != day {
				t.Fatalf("%s's profile: %s, season %v", pr.Object.Name, pr.Kind, pr.Season)
			}
		}
	}
	if n != 2 {
		t.Fatalf("%d profiles of shop's vCPU", n)
	}
	asked.mu.Lock()
	asked.ranges = nil
	asked.mu.Unlock()
	m.steadyAt(at.Add(20 * time.Second))
	found := map[string]Anomaly{}
	for _, a := range m.anomalies(AlertKindAnomaly) {
		if a.Object.Namespace == "shop" && a.Check == "workload.cpu" {
			found[a.Object.Name] = a
		}
	}
	return found, asked
}

func TestADepartureFromTheSameHourOnTheSteadyLane(t *testing.T) {
	at := time.Date(2026, 12, 6, 6, 0, 0, 0, time.UTC)
	found, asked := seasonalOnTheLane(t, at, time.Time{})
	if a, ok := found["steady-api"]; ok {
		t.Errorf("steady-api follows its rhythm: %s | %s", a.Finding.Kind, a.Finding.Basis)
	}
	a, ok := found["sessions-api"]
	if !ok {
		t.Fatalf("no departure on sessions-api: %+v", found)
	}
	f := a.Finding
	if f.Kind != stats.FindingSeasonalDeparture || f.Profile != stats.ProfileSeasonal || !strings.Contains(f.Basis, "the same hour on 4 earlier days") {
		t.Fatalf("sessions-api: %s (%s) | %s", f.Kind, f.Profile, f.Basis)
	}
	if d := f.Onset.Sub(at.Add(-2 * time.Hour)); d < 0 || d > 10*time.Minute {
		t.Errorf("its onset %v, the departure began at %v", f.Onset, at.Add(-2*time.Hour))
	}
	if !f.Window.From.After(at.Add(-25 * time.Hour)) {
		t.Errorf("its window is the lane's, not the earlier days': from %v", f.Window.From)
	}
	t.Logf("sessions-api: %s | %s", f.Detail, f.Basis)
	// One query a season back for both objects.
	if n := asked.earlierAsked(at); n != earlierSeasons {
		t.Errorf("%d queries of the earlier seasons, want %d", n, earlierSeasons)
	}
}

func TestADepartureIsNotJudgedBeyondTheStoresReach(t *testing.T) {
	// The store reaches 3 days and 4 hours back: enough for the nightly
	// pass to find the rhythm, not for the lane's window three days back,
	// so no earlier season is asked, and nothing is raised.
	at := time.Date(2026, 12, 6, 6, 0, 0, 0, time.UTC)
	found, asked := seasonalOnTheLane(t, at, at.Add(-76*time.Hour))
	if len(found) != 0 {
		t.Errorf("raised beyond the store's reach: %+v", found)
	}
	if n := asked.earlierAsked(at); n != 0 {
		t.Errorf("%d queries of the earlier seasons", n)
	}
}

func TestTheEarlierSeasonsAreReadForSoManyObjectsALook(t *testing.T) {
	at := time.Date(2026, 12, 6, 6, 0, 0, 0, time.UTC)
	was := seasonalPerLook
	seasonalPerLook = 1
	t.Cleanup(func() { seasonalPerLook = was })
	_, asked := seasonalOnTheLane(t, at, time.Time{})
	// One object of the two, still one query a season back.
	if n := asked.earlierAsked(at); n != earlierSeasons {
		t.Errorf("%d queries of the earlier seasons, want %d", n, earlierSeasons)
	}
	seasonalPerLook = 0
	_, asked = seasonalOnTheLane(t, at, time.Time{})
	if n := asked.earlierAsked(at); n != 0 {
		t.Errorf("with none allowed, %d queries of the earlier seasons", n)
	}
}

// seasonalSeries are shop's two StatefulSets over five days to at: their
// vCPU counters, whose rate is 0.5 − 0.3 cos(2π(t−at)/day), 0.3 more for
// sessions-api over the last two hours; their sessions, 200 − 120
// cos(2π(t−at)/day), 80 more for sessions-api over the last two hours;
// and their pods.
func seasonalSeries(at time.Time) []promsim.Generated {
	day := 24 * time.Hour
	from := at.Add(-5 * day)
	w := 2 * math.Pi / day.Seconds()
	used := func(t time.Time) float64 {
		return 0.5*t.Sub(from).Seconds() - 0.3/w*(math.Sin(w*t.Sub(at).Seconds())-math.Sin(w*from.Sub(at).Seconds()))
	}
	departing := func(t time.Time) float64 { return max(0, t.Sub(at.Add(-2*time.Hour)).Seconds()) }
	var gens []promsim.Generated
	for _, sts := range []string{"sessions-api", "steady-api"} {
		more := sts == "sessions-api"
		pod := map[string]string{"namespace": "shop", "pod": sts + "-0", "container": "api", "job": "kubelet"}
		with := func(name string) map[string]string {
			ls := map[string]string{"__name__": name}
			for k, v := range pod {
				ls[k] = v
			}
			return ls
		}
		gens = append(gens,
			promsim.Generated{Labels: with("container_cpu_usage_seconds_total"), From: from, Step: 30 * time.Second,
				Value: func(t time.Time) (float64, bool) {
					if more {
						return used(t) + 0.3*departing(t), true
					}
					return used(t), true
				}},
			promsim.Generated{Labels: with("http_sessions_active"), From: from, Step: 30 * time.Second,
				Value: func(t time.Time) (float64, bool) {
					v := 200 - 120*math.Cos(w*t.Sub(at).Seconds())
					if more && departing(t) > 0 {
						v += 80
					}
					return v, true
				}},
			promsim.Generated{Labels: map[string]string{"__name__": "kube_pod_info", "namespace": "shop", "pod": sts + "-0", "created_by_kind": "StatefulSet",
				"created_by_name": sts, "node": "worker-001", "job": "kube-state-metrics"}, From: from, Step: 30 * time.Second,
				Value: func(time.Time) (float64, bool) { return 1, true }})
	}
	return gens
}

// A seasonal departure's backtest replays it with its earlier seasons
// too: over the last hour, sessions-api departs at every step, and
// steady-api at none.
func TestTheReplayOfADepartureReadsItsEarlierSeasons(t *testing.T) {
	at := time.Date(2026, 12, 6, 6, 0, 0, 0, time.UTC)
	clock := &simClock{t: at.Add(time.Minute)}
	p, q := simStore(t, clock.now, nil)
	p.AddGenerated("seasonal", seasonalSeries(at), nil)
	spec := firetest.Spec{Check: "shop.sessions", Detector: firetest.DetectorSeasonalDeparture, Metric: "http_sessions_active", AppliesKind: "StatefulSet"}
	hits, err := ReplayProfileTests(stats.Tests, stats.Classify)(context.Background(), q, spec, at.Add(-time.Hour), at, SteadyEvery, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 13 {
		t.Fatalf("hits: %d %+v", len(hits), hits)
	}
	for _, h := range hits {
		if h.Object.Name != "sessions-api" {
			t.Fatalf("a hit on %s", h.Object.Name)
		}
	}
}
