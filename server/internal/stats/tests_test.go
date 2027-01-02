package stats

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
)

// The eight tests on made series where the answer is known (MX-10,
// MX-11): each fires with a finding that says what, on what, when it began
// and on what basis; each stays fine where nothing happened.

// mustFire runs a test and checks the finding names its object, its kind
// and check, its onset (within tol) and a basis.
func mustFire(t *testing.T, name string, test TestFunc, in Input, onset time.Time, tol time.Duration) *Finding {
	t.Helper()
	r := test(in)
	if r.State != Fired || r.Finding == nil {
		t.Fatalf("%s: %s, %q", name, r.State, r.Reason)
	}
	f := r.Finding
	if f.Object != in.Object || f.Check != in.Check || f.Metric != in.Metric || f.Query != in.Query {
		t.Errorf("%s: what it is about: %+v", name, f)
	}
	if d := f.Onset.Sub(onset); d < -tol || d > tol {
		t.Errorf("%s: onset %v, want %v", name, f.Onset, onset)
	}
	if f.Basis == "" || f.Detail == "" || r.Reason != f.Detail {
		t.Errorf("%s: no words: %+v", name, f)
	}
	if f.Window.To != in.Now || f.Window.From.After(f.Onset) {
		t.Errorf("%s: window %v to %v, onset %v", name, f.Window.From, f.Window.To, f.Onset)
	}
	t.Logf("%s: %s | %s", name, f.Detail, f.Basis)
	return f
}

func mustNotFire(t *testing.T, name string, test TestFunc, in Input, want string) Result {
	t.Helper()
	r := test(in)
	if r.State != want || r.Finding != nil {
		t.Fatalf("%s: %s, %q, want %s", name, r.State, r.Reason, want)
	}
	if r.Reason == "" {
		t.Errorf("%s: no reason", name)
	}
	return r
}

func profileOf(pts []metrics.Point, counter bool) *Profile {
	pr := Classify(pts, pstep, counter, nil, pts[len(pts)-1].T)
	return &pr
}

func input(check, metric string, now time.Time, pts []metrics.Point, pr *Profile) Input {
	return Input{Object: executor, Metric: metric, Query: metric + `{container="executor"}`, Check: check,
		Points: pts, Profile: pr, Now: now, Scrape: 30 * time.Second}
}

func TestConstantBreak(t *testing.T) {
	history := made(t0, pstep, days(14), func(int) float64 { return 0 })
	pr := profileOf(history, true)
	now := history[len(history)-1].T.Add(time.Hour)
	recent := made(now.Add(-30*time.Minute), 30*time.Second, 61, func(i int) float64 {
		if i >= 50 {
			return 1
		}
		return 0
	})
	in := input("metric.constant-break", "fabric_connection_drops_total", now, recent, pr)
	f := mustFire(t, "a drop", ConstantBreak, in, now.Add(-5*time.Minute), 0)
	if f.Value != 1 || f.Baseline != 0 || f.Profile != ProfileConstant || !strings.Contains(f.Basis, "constant at 0 over 14 days") {
		t.Errorf("the break: %+v", f)
	}
	in.Points = until(recent, now.Add(-6*time.Minute))
	mustNotFire(t, "before it", ConstantBreak, in, Fine)
	in.Profile = profileOf(made(t0, pstep, days(2), func(i int) float64 { return float64(i % 7) }), false)
	mustNotFire(t, "a profile that is not constant", ConstantBreak, in, Fine)
	in.Profile = nil
	mustNotFire(t, "no profile", ConstantBreak, in, NoData)
	in.Profile, in.Points = pr, nil
	mustNotFire(t, "no points", ConstantBreak, in, NoData)
}

func TestRateAboveHistory(t *testing.T) {
	q := kinds()[ProfileQuietCounter]
	pr := profileOf(q.points, true)
	now := q.points[len(q.points)-1].T.Add(2 * time.Hour)
	base := q.points[len(q.points)-1].V
	recent := made(now.Add(-2*time.Hour), pstep, 25, func(i int) float64 {
		if i >= 17 {
			return base + float64(i-16) // one a look for the last 40 minutes
		}
		return base
	})
	in := input("workload.restarts", "kube_pod_container_status_restarts_total", now, recent, pr)
	f := mustFire(t, "a burst", RateAboveHistory, in, now.Add(-35*time.Minute), 0)
	if f.Value != 8 || f.Baseline != 2 {
		t.Errorf("the rise %v against %v", f.Value, f.Baseline)
	}
	// A reset in the hour is counted as Prometheus counts it.
	reset := append([]metrics.Point(nil), recent...)
	for i := 20; i < len(reset); i++ {
		reset[i].V = float64(i - 19)
	}
	in.Points = reset
	mustFire(t, "a burst across a restart", RateAboveHistory, in, now.Add(-35*time.Minute), 0)
	// Two in the hour is within its history.
	in.Points = made(now.Add(-2*time.Hour), pstep, 25, func(i int) float64 {
		if i >= 23 {
			return base + 2
		}
		return base
	})
	mustNotFire(t, "two in an hour", RateAboveHistory, in, Fine)
	// What it rose by while the store did not scrape is not the hour's: six
	// hours of a slow rise, and one step since the points came back.
	gap := append(made(now.Add(-7*time.Hour), pstep, 3, func(int) float64 { return base }), made(now.Add(-20*time.Minute), pstep, 5, func(int) float64 { return base + 12 })...)
	in.Points = gap
	mustNotFire(t, "after an outage of the store", RateAboveHistory, in, Fine)
	in.Profile = profileOf(made(t0, pstep, days(2), func(int) float64 { return 3 }), false)
	mustNotFire(t, "not a counter", RateAboveHistory, in, Fine)
}

func TestSeasonalDeparture(t *testing.T) {
	s := kinds()[ProfileSeasonal]
	pr := profileOf(s.points, false)
	if pr.Kind != ProfileSeasonal {
		t.Fatalf("the profile: %s", pr.Kind)
	}
	r := noise(51)
	// Four days and two hours: the last two hours run 80 above the rhythm.
	n := days(4) + 24
	pts := made(t0, pstep, n, func(i int) float64 {
		v := 200 + 120*sinDay(i) + r.NormFloat64()*6
		if i >= n-24 {
			v += 80
		}
		return v
	})
	now := pts[len(pts)-1].T
	in := input("app.sessions", "http_sessions_active", now, pts, pr)
	f := mustFire(t, "two hours above", SeasonalDeparture, in, pts[n-24].T, pstep)
	if f.Value < f.Baseline+60 || !strings.Contains(f.Basis, "4 earlier days") {
		t.Errorf("the departure: %+v", f)
	}
	in.Points, in.Now = pts[:n-24], pts[n-25].T
	mustNotFire(t, "before it", SeasonalDeparture, in, Fine)
	in.Points, in.Now = pts[:n-21], pts[n-22].T
	mustNotFire(t, "only 10 minutes of it", SeasonalDeparture, in, Fine)
	// Fewer than 3 earlier days.
	in.Points, in.Now = pts[n-days(2):], now
	mustNotFire(t, "two days of points", SeasonalDeparture, in, Fine)
	in.Points, in.Profile = pts, profileOf(kinds()[ProfileOscillating].points, false)
	mustNotFire(t, "a profile with no season", SeasonalDeparture, in, Fine)
}

// sinDay is a day's rhythm at the profile's step.
func sinDay(i int) float64 { return math.Sin(2 * math.Pi * float64(i) / 288) }

// A series at 0 nearly always has no level and no spread: its move is
// measured by the furthest it went, not left unseen.
func TestALevelShiftOfASeriesNearlyAlwaysAtZero(t *testing.T) {
	history := made(t0.Add(-14*24*time.Hour), pstep, days(14), func(i int) float64 {
		if i%200 == 7 {
			return 0.4
		}
		return 0
	})
	pr := profileOf(history, false)
	if pr.Median != 0 || pr.MAD != 0 || pr.Kind == ProfileConstant {
		t.Fatalf("the profile: %+v", pr)
	}
	step := func(to float64) []metrics.Point {
		return made(t0, pstep, 85, func(i int) float64 {
			if i >= 72 {
				return to
			}
			return 0
		})
	}
	pts := step(0.3)
	in := input("workload.cpu-throttling", "container_cpu_cfs_throttled_periods_total", pts[84].T, pts, pr)
	f := mustFire(t, "a jump from 0", LevelShift, in, pts[72].T, 0)
	if f.Value != 0.3 || f.Baseline != 0 || !strings.Contains(f.Basis, "10% of the furthest it went") {
		t.Errorf("the shift: %+v", f)
	}
	in.Points = step(0.01)
	mustNotFire(t, "a move too small beside what it did before", LevelShift, in, Fine)
	in.Points = step(0)
	mustNotFire(t, "still at 0", LevelShift, in, Fine)
}

func TestLevelShift(t *testing.T) {
	r := noise(61)
	// Seven hours at the steady lane's step; it steps an hour before now.
	pts := made(t0, pstep, 85, func(i int) float64 {
		if i >= 72 {
			return 0.15 + r.NormFloat64()*0.006
		}
		return 0.05 + r.NormFloat64()*0.002
	})
	now := pts[len(pts)-1].T
	in := input("app.latency", "http_request_duration_seconds", now, pts, nil)
	// With no profile there is no usual range to leave (after M3).
	mustNotFire(t, "no profile", LevelShift, in, NoData)
	// With a profile, judged against it.
	quiet := made(t0.Add(-48*time.Hour), pstep, days(2), func(int) float64 { return 0.05 + r.NormFloat64()*0.002 })
	in.Profile = profileOf(quiet, false)
	f := mustFire(t, "against its profile", LevelShift, in, pts[72].T, 0)
	if !near(f.Value, 0.15, 0.005) || !near(f.Baseline, 0.05, 0.002) || !strings.Contains(f.Detail, "The level moved from 50.1 ms to 153 ms") {
		t.Errorf("the shift: %+v", f)
	}
	if f.Profile != in.Profile.Kind || !strings.Contains(f.Basis, "its profile's, over 2 days of history") || !strings.Contains(f.Basis, "above its usual range of") {
		t.Errorf("the profile in its basis: %+v", f)
	}
	// Only ten minutes of it, with a profile: not held yet.
	in.Points, in.Now = pts[:75], pts[74].T
	mustNotFire(t, "ten minutes", LevelShift, in, Fine)
	// Twenty minutes of it, with a profile: the change point test cannot
	// place it yet, and the onset is where it left its usual level.
	in.Points, in.Now = pts[:77], pts[76].T
	f = mustFire(t, "twenty minutes", LevelShift, in, pts[72].T, 0)
	if !strings.Contains(f.Basis, "does not place it yet") && !strings.Contains(f.Basis, "change point test p") {
		t.Errorf("its basis: %s", f.Basis)
	}
	// No step at all.
	in.Points, in.Now = pts[:72], pts[71].T
	mustNotFire(t, "no shift", LevelShift, in, Fine)
	in.Profile = nil
	mustNotFire(t, "no shift, no profile", LevelShift, in, NoData)
	// A small step outside its usual range is still under the 10% of the
	// level it needs.
	small := made(t0, pstep, 85, func(i int) float64 {
		if i >= 72 {
			return 100.5
		}
		return 100
	})
	in.Points, in.Now = small, small[84].T
	in.Profile = &Profile{Kind: ProfileOscillating, Median: 100, MAD: 0.05, Low: 99.9, High: 100.1, Samples: 576,
		HistoryStart: t0.Add(-48 * time.Hour), HistoryEnd: t0}
	mustNotFire(t, "a step of 0.5%", LevelShift, in, Fine)
}

func TestRisingFloor(t *testing.T) {
	step := 30 * time.Second
	pr := &Profile{Kind: ProfileOscillating, Cycle: 20 * time.Minute, Samples: 1000, Median: 2.5 * gib}
	start := t0
	pod := func(name string, from time.Time, n int) metrics.Series {
		return metrics.Series{Labels: map[string]string{"pod": name}, Points: made(from, step, n, func(i int) float64 {
			return sawtooth(2*gib, 3*gib, 20*time.Minute, step)(i) + 0.2*gib*float64(i/40)
		})}
	}
	// Three replicas from the start, three hours; the floor rises 0.2 GiB
	// a cycle: 0.6 GiB an hour.
	peers := []metrics.Series{pod("engine-executor-0", start, 360), pod("engine-executor-1", start, 360), pod("engine-executor-2", start, 360)}
	now := start.Add(180 * time.Minute)
	in := input("workload.memory-floor", "container_memory_working_set_bytes", now, peers[0].Points, pr)
	in.Peers = peers
	in.Limit = &Limit{Value: 8 * gib, Text: "the 8 GiB memory limit"}
	f := mustFire(t, "three replicas", RisingFloor, in, start.Add(20*time.Minute), 20*time.Minute)
	if f.Slope == nil || !near(f.Slope.PerHour, 0.6*gib, 0.01*gib) || f.Slope.Low > 0.6*gib || f.Slope.High < 0.6*gib {
		t.Fatalf("its slope: %+v", f.Slope)
	}
	if f.Peers == nil || f.Peers.Of != 3 || f.Peers.Showing != 3 || f.Peers.Words != "all 3 replicas show it" {
		t.Errorf("its peers: %+v", f.Peers)
	}
	if !strings.Contains(f.Basis, "periods rising; trend test passed, p ") || !strings.Contains(f.Basis, "the same slope on every replica") {
		t.Errorf("its basis: %s", f.Basis)
	}
	if !strings.HasPrefix(f.Detail, "The lowest value in each 20 minutes rose in each of the last") || !strings.Contains(f.Detail, "by about 0.6 GiB an hour") {
		t.Errorf("its detail: %s", f.Detail)
	}
	if f.Arrives == nil || f.Limit == nil || !f.Arrives.From.After(now) {
		t.Errorf("its arrival: %+v", f.Arrives)
	}
	// Floors given as the store gives them (min_over_time at the cycle).
	in.Floors = FloorsOf(peers[0].Points, 20*time.Minute, false)
	in.Points = nil
	mustFire(t, "the floors given", RisingFloor, in, start.Add(20*time.Minute), 20*time.Minute)
	in.Floors, in.Points = nil, peers[0].Points
	// A replica that started an hour in: the floors of its first 40
	// minutes are its warm-up, and dropped.
	late := pod("engine-executor-3", start.Add(time.Hour), 240)
	in.Peers = append(append([]metrics.Series(nil), peers...), late)
	f = mustFire(t, "a late replica", RisingFloor, in, start.Add(20*time.Minute), 20*time.Minute)
	if !strings.Contains(f.Basis, "warm-up after a start left out") || f.Peers.Of != 4 {
		t.Errorf("the warm-up: %s; %+v", f.Basis, f.Peers)
	}
	// One replica restarts and the same slope comes back.
	restarted := pod("engine-executor-1", start, 360)
	for i := 180; i < 360; i++ {
		restarted.Points[i].V = sawtooth(2*gib, 3*gib, 20*time.Minute, step)(i) + 0.2*gib*float64((i-180)/40)
	}
	in.Peers = []metrics.Series{peers[0], restarted, peers[2]}
	f = mustFire(t, "a restart", RisingFloor, in, start.Add(20*time.Minute), 20*time.Minute)
	if !strings.Contains(f.Peers.Words, "the same slope returned after a restart") {
		t.Errorf("the restart: %+v", f.Peers)
	}
	// A flat floor, five floors, and a floor that falls do not fire.
	flat := made(start, step, 360, sawtooth(2*gib, 3*gib, 20*time.Minute, step))
	in.Points, in.Peers = flat, nil
	mustNotFire(t, "a flat floor", RisingFloor, in, Fine)
	in.Points, in.Now = peers[0].Points[:200], start.Add(100*time.Minute)
	mustNotFire(t, "five floors", RisingFloor, in, Fine)
	// While the rollout is under way it holds; after, it reads only since.
	in.Points, in.Now = peers[0].Points, now
	in.Changes = []Span{{From: now.Add(-5 * time.Minute), Reason: SpanChange}}
	in.ChangeWords = "rollout of StatefulSet engine-executor"
	r := mustNotFire(t, "a rollout under way", RisingFloor, in, Fine)
	if !strings.Contains(r.Reason, "rollout of StatefulSet engine-executor") {
		t.Errorf("held: %q", r.Reason)
	}
	in.Changes = []Span{{From: start.Add(-time.Minute), To: start.Add(5 * time.Minute), Reason: SpanChange}}
	f = mustFire(t, "since the rollout", RisingFloor, in, start.Add(20*time.Minute), 20*time.Minute)
	if f.CoincidesWith != "rollout of StatefulSet engine-executor" {
		t.Errorf("coincides with %q", f.CoincidesWith)
	}
	in.Changes = []Span{{From: start.Add(150 * time.Minute), To: start.Add(155 * time.Minute), Reason: SpanChange}}
	mustNotFire(t, "too little since a change", RisingFloor, in, Fine)
}

func TestNotComingBack(t *testing.T) {
	osc := kinds()[ProfileOscillating]
	pr := profileOf(osc.points, false)
	if pr.LongestMedianGap <= 0 || pr.LongestMedianGap > 30*time.Minute {
		t.Fatalf("the profile's gap %v", pr.LongestMedianGap)
	}
	now := osc.points[len(osc.points)-1].T.Add(3 * time.Hour)
	// It saws, then for the last 2 hours stays above its median.
	pts := made(now.Add(-4*time.Hour), pstep, 49, func(i int) float64 {
		if i >= 25 {
			return 3.2*gib + float64(i%4)*0.1*gib
		}
		return sawtooth(2*gib, 3*gib, 20*time.Minute, pstep)(i)
	})
	in := input("workload.memory-floor", "container_memory_working_set_bytes", now, pts, pr)
	f := mustFire(t, "two hours above", NotComingBack, in, pts[25].T, 0)
	if !strings.Contains(f.Detail, "stayed above its usual") || f.Baseline != pr.Median {
		t.Errorf("its detail: %+v", f)
	}
	in.Points, in.Now = pts[:37], pts[36].T // an hour above: under the hour it needs
	mustNotFire(t, "an hour above", NotComingBack, in, Fine)
	in.Profile = nil
	mustNotFire(t, "no profile", NotComingBack, in, NoData)
}

func TestFlatTop(t *testing.T) {
	step := 30 * time.Second
	// Threads of a pool that rise and fall between 40 and 80 every twenty
	// minutes for a day, then sit at 200 of 200 for 25 minutes.
	tri := func(i int) float64 {
		k := i % 40
		if k < 20 {
			return 40 + 2*float64(k)
		}
		return 80 - 2*float64(k-20)
	}
	history := made(t0, pstep, days(2), func(i int) float64 { return tri(i * 10) })
	pr := profileOf(history, false)
	pr.Cycle = 20 * time.Minute
	now := t0.Add(72 * time.Hour)
	pts := made(now.Add(-2*time.Hour), step, 241, func(i int) float64 {
		if i >= 190 {
			return 200
		}
		return tri(i)
	})
	in := Input{Object: firetest.Object{Cluster: "lakehouse", Kind: "Deployment", Namespace: "ingest", Name: "gateway"}, Metric: "threads_active",
		Query: "threads_active", Check: "app.pool", Points: pts, Profile: pr, Now: now, Scrape: step}
	in.Limit = &Limit{Value: 200}
	f := mustFire(t, "at its limit", FlatTop, in, pts[190].T, 0)
	if f.Value != 200 || f.Limit == nil || !strings.Contains(f.Detail, "Flat at 200 for 25 minutes, at its limit of 200") {
		t.Errorf("its detail: %+v", f)
	}
	in.Limit = nil
	f = mustFire(t, "at its highest", FlatTop, in, pts[190].T, 0)
	if !strings.Contains(f.Detail, "the highest it reached in 2 days of history") || f.Baseline != pr.Median {
		t.Errorf("its detail: %+v", f)
	}
	// Still moving: not flat.
	in.Points = pts[:190]
	in.Now = pts[189].T
	mustNotFire(t, "moving", FlatTop, in, Fine)
	// Flat, but low: under its 99th percentile and with no limit.
	low := made(now.Add(-time.Hour), step, 121, func(int) float64 { return 60 })
	in.Points, in.Now = low, now
	mustNotFire(t, "flat and low", FlatTop, in, Fine)
	// A constant series is always flat.
	in.Profile = profileOf(made(t0, pstep, days(2), func(int) float64 { return 60 }), false)
	mustNotFire(t, "a constant", FlatTop, in, Fine)
	in.Points = nil
	mustNotFire(t, "no points", FlatTop, in, NoData)
}

func TestTrendToLimit(t *testing.T) {
	// Floors one each 20 minutes, rising 0.2 GiB each.
	floorsFrom := func(level float64, n int, end time.Time) []metrics.Point {
		start := end.Add(-time.Duration(n-1) * 20 * time.Minute)
		return made(start, 20*time.Minute, n, func(i int) float64 { return level + 0.2*gib*float64(i) })
	}
	now := t0.Add(10 * time.Hour)
	in := Input{Object: executor, Metric: "container_memory_working_set_bytes", Query: `container_memory_working_set_bytes{container="executor"}`,
		Check: "workload.memory-floor", Now: now, Scrape: 30 * time.Second, Limit: &Limit{Value: 8 * gib, Text: "the 8 GiB memory limit"},
		Profile: &Profile{Kind: ProfileOscillating, Cycle: 20 * time.Minute, Samples: 1000}}
	// Reaches 8 GiB in about 6 hours: a warning.
	in.Floors = floorsFrom(4.4*gib-1.2*gib, 7, now)
	f := mustFire(t, "six hours", TrendToLimit, in, in.Floors[0].T, 0)
	if f.Severity != SeverityWarning || f.Arrives == nil || !near(f.Arrives.From.Sub(now).Hours(), 6, 0.01) {
		t.Fatalf("six hours: %s %+v", f.Severity, f.Arrives)
	}
	if !strings.Contains(f.Detail, "reaches the 8 GiB memory limit in 6 hours") {
		t.Errorf("its detail: %s", f.Detail)
	}
	// Within the hour: an error.
	in.Floors = floorsFrom(7.6*gib-1.2*gib, 7, now)
	if f := mustFire(t, "within the hour", TrendToLimit, in, in.Floors[0].T, 0); f.Severity != SeverityError {
		t.Errorf("within the hour: %s", f.Severity)
	}
	// Three days away: fine, saying when.
	slow := made(now.Add(-6*20*time.Minute), 20*time.Minute, 7, func(i int) float64 { return 2*gib + 0.02*gib*float64(i) })
	in.Floors = slow
	r := mustNotFire(t, "three days", TrendToLimit, in, Fine)
	if !strings.Contains(r.Reason, "days") {
		t.Errorf("three days: %q", r.Reason)
	}
	// A range that reaches 0 is never raised: noise as large as the rise.
	in.Floors = made(now.Add(-6*20*time.Minute), 20*time.Minute, 7, func(i int) float64 {
		return 4*gib + []float64{0, 0.5, 0.1, 0.6, 0.2, 0.7, 0.3}[i]*gib
	})
	mustNotFire(t, "a range reaching 0", TrendToLimit, in, Fine)
	// Free memory falling toward 0.
	in.Floors = made(now.Add(-6*20*time.Minute), 20*time.Minute, 7, func(i int) float64 { return 3*gib - 0.2*gib*float64(i) })
	in.Limit = &Limit{Value: 0, Text: "0 bytes free", Below: true}
	in.Metric, in.Query = "node_memory_MemAvailable_bytes", "node_memory_MemAvailable_bytes"
	f = mustFire(t, "falling", TrendToLimit, in, in.Floors[0].T, 0)
	if !near(f.Arrives.From.Sub(now).Hours(), 3, 0.01) || !strings.Contains(f.Detail, "falls about 0.6 GiB an hour") {
		t.Errorf("falling: %s %+v", f.Detail, f.Arrives)
	}
	in.Limit = nil
	mustNotFire(t, "no limit", TrendToLimit, in, Fine)
}

// Arrival is read from a trend's line and its slope's range.
func TestArrival(t *testing.T) {
	now := t0.Add(2 * time.Hour)
	r := noise(13)
	tr := TrendOf(made(t0, 20*time.Minute, 7, func(i int) float64 { return 2*gib + 0.2*gib*float64(i) + r.NormFloat64()*0.02*gib }))
	a, ok := Arrival(tr, Limit{Value: 8 * gib}, now)
	// From 3.2 GiB at 0.6 GiB an hour, 8 hours: within the range, which
	// the slope's range of about ±5% keeps narrow.
	if eight := now.Add(8 * time.Hour); !ok || a.From.After(eight) || a.To.Before(eight) || a.From.Before(now.Add(7*time.Hour)) || a.To.After(now.Add(9*time.Hour)) {
		t.Fatalf("arrival %v to %v (slope %+v)", a.From.Sub(now), a.To.Sub(now), tr.Slope)
	}
	if a, ok := Arrival(tr, Limit{Value: gib}, now); !ok || !a.From.Equal(now) || !a.To.Equal(now) {
		t.Errorf("already past: %+v %v", a, ok)
	}
	if _, ok := Arrival(tr, Limit{Value: 0, Below: true}, now); ok {
		t.Error("moving away from a limit below arrives")
	}
}

// Every test answers no data for a series with no points, and holds while
// a change is under way.
func TestEveryTestAnswersNoDataAndHolds(t *testing.T) {
	if len(Tests) != 9 {
		t.Fatalf("%d tests", len(Tests))
	}
	for _, kind := range append(slices.Clone(firetest.ProfileTestDetectors), FindingLeak) {
		test := Tests[kind]
		if test == nil {
			t.Errorf("no test for %s", kind)
			continue
		}
		in := Input{Object: executor, Metric: "m", Check: "c", Now: t0}
		if r := test(in); r.State != NoData || r.Finding != nil {
			t.Errorf("%s with no points: %+v", kind, r)
		}
		in.Points = made(t0.Add(-time.Hour), time.Minute, 61, func(int) float64 { return 1 })
		in.Changes = []Span{{From: t0.Add(-time.Minute), To: t0.Add(time.Minute), Reason: SpanChange}}
		if r := test(in); r.State != Fine || !strings.Contains(r.Reason, "held while") {
			t.Errorf("%s during a change: %+v", kind, r)
		}
	}
}

// A series that leaves its profile yields a finding, by the test its
// profile chooses (docs/observability.md, "Every series has a
// character"); too little history chooses none.
func TestASeriesThatLeavesItsProfileYieldsAFinding(t *testing.T) {
	ks := kinds()
	r := noise(91)
	for _, c := range []struct {
		kind string
		test TestFunc
		// leave is what the series does after its history ends at end.
		leave func(s []metrics.Point, end time.Time) ([]metrics.Point, *Limit)
	}{
		{ProfileConstant, ConstantBreak, func(_ []metrics.Point, end time.Time) ([]metrics.Point, *Limit) {
			return made(end.Add(pstep), pstep, 6, func(i int) float64 { return float64(i / 3) }), nil
		}},
		{ProfileQuietCounter, RateAboveHistory, func(s []metrics.Point, end time.Time) ([]metrics.Point, *Limit) {
			last := s[len(s)-1].V
			return made(end.Add(pstep), pstep, 24, func(i int) float64 { return last + float64(max(0, i-15)) }), nil
		}},
		{ProfileSeasonal, SeasonalDeparture, func(s []metrics.Point, end time.Time) ([]metrics.Point, *Limit) {
			n := len(s)
			return append(append([]metrics.Point(nil), s...), made(end.Add(pstep), pstep, 6, func(i int) float64 {
				return 200 + 120*math.Sin(2*math.Pi*float64(n+i)/288) + 90
			})...), nil
		}},
		{ProfileOscillating, LevelShift, func(s []metrics.Point, end time.Time) ([]metrics.Point, *Limit) {
			tail := append([]metrics.Point(nil), s[len(s)-36:]...)
			return append(tail, made(end.Add(pstep), pstep, 12, func(i int) float64 {
				return sawtooth(4*gib, 5*gib, 20*time.Minute, pstep)(i)
			})...), nil
		}},
		{ProfileNoisy, LevelShift, func(s []metrics.Point, end time.Time) ([]metrics.Point, *Limit) {
			tail := append([]metrics.Point(nil), s[len(s)-36:]...)
			return append(tail, made(end.Add(pstep), pstep, 12, func(int) float64 { return 40 + r.NormFloat64()*0.3 })...), nil
		}},
		{ProfileTrending, TrendToLimit, func(s []metrics.Point, end time.Time) ([]metrics.Point, *Limit) {
			return s, &Limit{Value: 150}
		}},
	} {
		s := ks[c.kind]
		end := s.points[len(s.points)-1].T
		pr := Classify(s.points, pstep, s.counter, nil, end)
		if pr.Kind != c.kind {
			t.Fatalf("%s classified %s", c.kind, pr.Kind)
		}
		pts, lim := c.leave(s.points, end)
		now := pts[len(pts)-1].T
		res := c.test(Input{Object: executor, Metric: "m", Check: "c", Points: pts, Profile: &pr, Limit: lim, Now: now, Scrape: 30 * time.Second})
		if res.State != Fired || res.Finding.Onset.IsZero() || res.Finding.Basis == "" || res.Finding.Object != executor {
			t.Errorf("%s, left: %s, %q", c.kind, res.State, res.Reason)
			continue
		}
		if res.Finding.Profile != c.kind {
			t.Errorf("%s: the finding names the profile %q", c.kind, res.Finding.Profile)
		}
		t.Logf("%s → %s: %s", c.kind, res.Finding.Kind, res.Finding.Detail)
	}
	// Too little history: the tests that need a profile say so.
	short := ks[ProfileTooLittleHistory].points
	pr := Classify(short, pstep, false, nil, short[len(short)-1].T)
	for _, test := range []TestFunc{ConstantBreak, RateAboveHistory, SeasonalDeparture, LevelShift, NotComingBack} {
		if res := test(Input{Points: short, Profile: &pr, Now: short[len(short)-1].T}); res.State != NoData || !strings.Contains(res.Reason, "too little history") {
			t.Errorf("too little history: %s, %q", res.State, res.Reason)
		}
	}
}

// A counter's burst no larger than those people dismissed on the object is
// not raised again there; a larger one is.
func TestABurstPeopleDismissedIsNotRaisedAgain(t *testing.T) {
	q := kinds()[ProfileQuietCounter]
	pr := profileOf(q.points, true)
	now := q.points[len(q.points)-1].T.Add(2 * time.Hour)
	base := q.points[len(q.points)-1].V
	recent := made(now.Add(-2*time.Hour), pstep, 25, func(i int) float64 { return base + float64(max(0, i-16)) })
	in := input("workload.restarts", "kube_pod_container_status_restarts_total", now, recent, pr)
	in.LeastHere = 7 // it is 8 in the hour, 6 above the most of its history
	mustNotFire(t, "a move of 6 under the 7 here", RateAboveHistory, in, Fine)
	in.LeastHere = 5
	mustFire(t, "a move of 6 over the 5 here", RateAboveHistory, in, now.Add(-35*time.Minute), 0)
}
