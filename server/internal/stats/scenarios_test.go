package stats

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// The scenarios replayed (MX-12): each runs on the simulated Prometheus,
// asked as the console asks it (firetest.Bind with the console's own
// scoper), and the tests are given what the store answers.

// zero is the moment a scenario is anchored at.
var zero = time.Date(2026, 12, 4, 9, 10, 0, 0, time.UTC)

// settle is how long after a change it still counts as under way
// (planned.Settle).
const settle = 5 * time.Minute

type simClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *simClock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *simClock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// replay is a scenario running on the simulated store, and the console's
// querier of it.
type replay struct {
	t *testing.T
	c *simClock
	q firetest.Querier
}

func replayOf(t *testing.T, scenario string) *replay {
	t.Helper()
	c := &simClock{t: zero}
	p, err := promsim.New(promsim.Options{Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(scenario, zero); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Cluster: "c", Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	client := metrics.NewClient(tr, metrics.Limits{CacheFor: -1}, nil, nil, c.now)
	sc, err := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{Exporters: []string{"monitoring", "kube-system"}})
	if err != nil {
		t.Fatal(err)
	}
	return &replay{t: t, c: c, q: firetest.Bind(client, sc)}
}

// at moves the store's clock.
func (r *replay) at(t time.Time) { r.c.set(t) }

// series asks a range of the store, as of its clock.
func (r *replay) series(query string, from, to time.Time, step time.Duration) []metrics.Series {
	r.t.Helper()
	res, err := r.q.QueryRange(context.Background(), query, metrics.Range{Start: from, End: to, Step: step})
	if err != nil {
		r.t.Fatalf("%s: %v", query, err)
	}
	return res.Series
}

// one is the only series of a range.
func (r *replay) one(query string, from, to time.Time, step time.Duration) []metrics.Point {
	r.t.Helper()
	ss := r.series(query, from, to, step)
	if len(ss) != 1 {
		r.t.Fatalf("%s: %d series", query, len(ss))
	}
	return ss[0].Points
}

// value is a query's one value now.
func (r *replay) value(query string, at time.Time) float64 {
	r.t.Helper()
	res, err := r.q.Query(context.Background(), query, at)
	if err != nil || len(res.Series) != 1 || len(res.Series[0].Points) != 1 {
		r.t.Fatalf("%s: %v %+v", query, err, res)
	}
	return res.Series[0].Points[0].V
}

// The leak (leak-after-rollout): after the rollout at the zero the new
// pod's floor rises 0.6 GiB an hour toward the 8 GiB limit. Three hours
// on, the floor test finds a rising floor with 0.6 GiB an hour within its
// range, and the trend test an arrival range at the limit.
func TestTheLeakAfterTheRollout(t *testing.T) {
	r := replayOf(t, "leak-after-rollout")
	now := zero.Add(3 * time.Hour)
	r.at(now)
	const sel = `container_memory_working_set_bytes{namespace="analytics", container="engine"}`
	// The cycle, from the old pod's two hours at the scrape step.
	old := r.one(`container_memory_working_set_bytes{pod="query-engine-6d4f9-k2x7p"}`, zero.Add(-2*time.Hour), zero.Add(-30*time.Second), 30*time.Second)
	cycle, ok := Cycle(old, 30*time.Second)
	if !ok || cycle != 20*time.Minute {
		t.Fatalf("the cycle: %v %v", cycle, ok)
	}
	// The rollout, as the store shows it: the Deployment's generation
	// moves at the zero.
	gen := r.one(`changes(kube_deployment_metadata_generation{namespace="analytics", deployment="query-engine"}[1m]) > 0`, zero.Add(-2*time.Hour), now, 30*time.Second)
	rollout := Span{From: gen[0].T, To: gen[0].T.Add(settle), Reason: SpanChange, Ref: "analytics/Deployment/query-engine"}
	if d := rollout.From.Sub(zero); d < 0 || d > time.Minute {
		t.Fatalf("the rollout at %v", rollout.From)
	}
	from := zero.Add(-2 * time.Hour)
	floors := r.one(`max(min_over_time(`+sel+`[20m]))`, from, now, cycle)
	peers := r.series(`min_over_time(`+sel+`[20m])`, from, now, cycle)
	limit := r.value(`max(kube_pod_container_resource_limits{namespace="analytics", resource="memory", container="engine"})`, now)
	if limit != 8*gib || len(peers) != 2 {
		t.Fatalf("the limit %v, %d pods", limit, len(peers))
	}
	in := Input{
		Object: firetest.Object{Cluster: "c", Kind: "Deployment", Namespace: "analytics", Name: "query-engine"},
		Metric: "container_memory_working_set_bytes", Query: sel, Check: "workload.memory-floor",
		Floors: floors, Peers: peers, Profile: &Profile{Kind: ProfileTooLittleHistory, Cycle: cycle},
		Limit: &Limit{Value: limit, Text: "the 8 GiB memory limit"}, Now: now, Scrape: 30 * time.Second,
		Changes: []Span{rollout}, ChangeWords: "rollout of Deployment query-engine",
	}
	res := RisingFloor(in)
	if res.State != Fired {
		t.Fatalf("rising floor: %s, %s", res.State, res.Reason)
	}
	f := res.Finding
	t.Logf("rising floor: %s | %s", f.Detail, f.Basis)
	if f.Slope == nil || f.Slope.Low > 0.6*gib || f.Slope.High < 0.6*gib || !near(f.Slope.PerHour, 0.6*gib, 0.05*gib) {
		t.Errorf("0.6 GiB an hour is not within %+v", f.Slope)
	}
	if f.Arrives == nil || f.Limit == nil || f.Limit.Value != 8*gib {
		t.Errorf("no arrival at the limit: %+v %+v", f.Arrives, f.Limit)
	}
	if f.CoincidesWith != "rollout of Deployment query-engine" || f.Onset.Before(rollout.To) {
		t.Errorf("the rollout: %q, onset %v", f.CoincidesWith, f.Onset)
	}
	// The new pod's warm-up after its start is left out: its first floors
	// are not read.
	if !strings.Contains(f.Basis, "warm-up after a start left out") || f.Onset.Before(zero.Add(40*time.Minute)) {
		t.Errorf("the warm-up: %s, onset %v", f.Basis, f.Onset)
	}
	res = TrendToLimit(in)
	if res.State != Fired {
		t.Fatalf("trend to the limit: %s, %s", res.State, res.Reason)
	}
	f = res.Finding
	t.Logf("trend: %s | %s", f.Detail, f.Basis)
	if f.Arrives == nil || !f.Arrives.From.After(now) || f.Arrives.To.Before(f.Arrives.From) {
		t.Fatalf("its arrival: %+v", f.Arrives)
	}
	// At the floor's level now and 0.6 GiB an hour, the limit is about 7
	// hours away; the range holds it.
	level := f.Value
	at := now.Add(hours((8*gib - level) / (0.6 * gib)))
	if at.Before(f.Arrives.From.Add(-20*time.Minute)) || at.After(f.Arrives.To.Add(20*time.Minute)) {
		t.Errorf("at 0.6 GiB an hour it arrives %v, outside %v to %v", at, f.Arrives.From, f.Arrives.To)
	}
	if f.Severity != SeverityWarning || !strings.Contains(f.Detail, "reaches the 8 GiB memory limit in") {
		t.Errorf("its severity %q, detail %q", f.Severity, f.Detail)
	}
	// Before the rollout, the old pod's floor did not rise.
	r.at(zero)
	in.Floors = r.one(`max(min_over_time(`+sel+`[20m]))`, from, zero.Add(-time.Minute), cycle)
	in.Peers, in.Changes, in.Now = nil, nil, zero.Add(-time.Minute)
	if res := RisingFloor(in); res.State != Fine {
		t.Errorf("before the rollout: %s, %s", res.State, res.Reason)
	}
}

// The flat top (flat-top): the gateway's pool sits at 200 of 200.
func TestTheFlatTop(t *testing.T) {
	r := replayOf(t, "flat-top")
	now := zero.Add(25 * time.Minute)
	r.at(now)
	step := 30 * time.Second
	pts := r.one(`threads_active{namespace="ingest"}`, zero.Add(-3*time.Hour), now, step)
	history := until(pts, zero.Add(-time.Hour))
	cycle, ok := Cycle(history, step)
	if !ok || cycle != 20*time.Minute {
		t.Fatalf("its cycle: %v %v", cycle, ok)
	}
	limit := r.value(`threads_max{namespace="ingest"}`, now)
	pr := Classify(history, step, false, nil, zero.Add(-time.Hour))
	pr.Cycle = cycle
	in := Input{Object: firetest.Object{Cluster: "c", Kind: "Deployment", Namespace: "ingest", Name: "gateway"},
		Metric: "threads_active", Query: `threads_active{namespace="ingest"}`, Check: "app.pool",
		Points: pts, Profile: &pr, Limit: &Limit{Value: limit}, Now: now, Scrape: step}
	res := FlatTop(in)
	if res.State != Fired {
		t.Fatalf("flat top: %s, %s", res.State, res.Reason)
	}
	f := res.Finding
	t.Logf("flat top: %s | %s", f.Detail, f.Basis)
	if f.Value != 200 || f.Limit == nil || f.Limit.Value != 200 || !strings.Contains(f.Detail, "Flat at 200 for") || !strings.Contains(f.Basis, "at 100% of its limit") {
		t.Errorf("at 200 of 200: %+v", f)
	}
	if d := f.Onset.Sub(zero); d < -time.Minute || d > time.Minute {
		t.Errorf("its onset %v", f.Onset)
	}
	// Before the climb it is not flat.
	r.at(zero.Add(-10 * time.Minute))
	in.Points, in.Now = r.one(`threads_active{namespace="ingest"}`, zero.Add(-3*time.Hour), zero.Add(-10*time.Minute), step), zero.Add(-10*time.Minute)
	if res := FlatTop(in); res.State != Fine {
		t.Errorf("before the climb: %s, %s", res.State, res.Reason)
	}
}

// The shifted level (level-shift): the p99 latency steps from 50 to 150
// ms an hour before the zero; read at the steady lane's step against a
// profile of its first six hours, the onset is found within one step.
// With no profile there is no usual range to leave, and nothing is raised
// (after M3).
func TestTheShiftedLevel(t *testing.T) {
	r := replayOf(t, "level-shift")
	r.at(zero)
	const sel = `http_request_duration_seconds{namespace="payments", quantile="0.99"}`
	step := 5 * time.Minute
	pts := r.one(sel, zero.Add(-7*time.Hour), zero, step)
	in := Input{Object: firetest.Object{Cluster: "c", Kind: "Deployment", Namespace: "payments", Name: "ledger-api"},
		Metric: "http_request_duration_seconds", Query: sel, Check: "app.latency", Points: pts, Now: zero, Scrape: 30 * time.Second}
	if res := LevelShift(in); res.State != NoData || res.Finding != nil {
		t.Fatalf("with no profile: %s, %s", res.State, res.Reason)
	}
	// Against a profile of its first six hours.
	pr := Classify(until(pts, zero.Add(-61*time.Minute)), step, false, nil, zero.Add(-61*time.Minute))
	pr.Kind, pr.HistoryStart = ProfileNoisy, pr.HistoryEnd.Add(-14*24*time.Hour) // as a day's history would make it
	in.Profile = &pr
	res := LevelShift(in)
	if res.State != Fired {
		t.Fatalf("level shift: %s, %s", res.State, res.Reason)
	}
	f := res.Finding
	t.Logf("level shift: %s | %s", f.Detail, f.Basis)
	if d := f.Onset.Sub(zero.Add(-time.Hour)); d < -step || d > step || f.Profile != ProfileNoisy {
		t.Errorf("its onset %v, an hour before the zero is %v; its profile %s", f.Onset, zero.Add(-time.Hour), f.Profile)
	}
	if !near(f.Value, 0.15, 0.01) || !near(f.Baseline, 0.05, 0.005) {
		t.Errorf("from %v to %v", f.Baseline, f.Value)
	}
	// At the scrape step too.
	in.Points = r.one(sel, zero.Add(-7*time.Hour), zero, 30*time.Second)
	if res := LevelShift(in); res.State != Fired || res.Finding.Onset.Sub(zero.Add(-time.Hour)).Abs() > 30*time.Second {
		t.Errorf("at the scrape step: %s %+v", res.State, res.Finding)
	}
	// Before the step, nothing.
	r.at(zero.Add(-61 * time.Minute))
	in.Points, in.Now = r.one(sel, zero.Add(-7*time.Hour), zero.Add(-61*time.Minute), step), zero.Add(-61*time.Minute)
	if res := LevelShift(in); res.State != Fine {
		t.Errorf("before the step: %s, %s", res.State, res.Reason)
	}
}

// Seasonal days (seasonal-days): four days of a daily rhythm; on the last
// day the sessions run above the same hours of the days before.
func TestTheSeasonalDays(t *testing.T) {
	r := replayOf(t, "seasonal-days")
	step := 5 * time.Minute
	const sel = `http_sessions_active{namespace="storefront"}`
	// Its last sample is a step before the zero; the departure is its
	// last two hours.
	departure := zero.Add(-2 * time.Hour)
	r.at(zero)
	all := r.one(sel, zero.Add(-4*24*time.Hour), zero, step)
	// Its profile, the departure marked abnormal, is the profile of the
	// days without it: seasonal, a day's season.
	abnormal := []Span{{From: departure, To: zero, Reason: SpanAnomaly}}
	pr := Classify(all, step, false, abnormal, zero)
	without := Classify(until(all, departure.Add(-time.Nanosecond)), step, false, nil, zero)
	if pr.Kind != ProfileSeasonal || pr.Season != 24*time.Hour || pr.Kind != without.Kind || !near(pr.Median, without.Median, 1e-9) {
		t.Fatalf("its profile %s %v, without the departure %s", pr.Kind, pr.Season, without.Kind)
	}
	now := departure.Add(30 * time.Minute)
	r.at(now)
	in := Input{Object: firetest.Object{Cluster: "c", Kind: "Deployment", Namespace: "storefront", Name: "web"},
		Metric: "http_sessions_active", Query: sel, Check: "app.sessions", Profile: &pr, Now: now, Scrape: 30 * time.Second,
		Points: r.one(sel, zero.Add(-4*24*time.Hour), now, step)}
	res := SeasonalDeparture(in)
	if res.State != Fired {
		t.Fatalf("seasonal departure: %s, %s", res.State, res.Reason)
	}
	f := res.Finding
	t.Logf("seasonal departure: %s | %s", f.Detail, f.Basis)
	if d := f.Onset.Sub(departure); d < -step || d > step {
		t.Errorf("its onset %v, the departure began %v", f.Onset, departure)
	}
	if !strings.Contains(f.Basis, "3 earlier days") || f.Value < f.Baseline+50 {
		t.Errorf("its basis: %+v", f)
	}
	// Before it, the same hour as on the other days.
	early := departure.Add(-10 * time.Minute)
	r.at(early)
	in.Points, in.Now = r.one(sel, zero.Add(-4*24*time.Hour), early, step), early
	if res := SeasonalDeparture(in); res.State != Fine {
		t.Errorf("before the departure: %s, %s", res.State, res.Reason)
	}
}

// The quiet counter (quiet-counter): a retry now and then for two days,
// then one every five minutes.
func TestTheQuietCounter(t *testing.T) {
	r := replayOf(t, "quiet-counter")
	step := 5 * time.Minute
	const sel = `invoice_retries_total{namespace="billing"}`
	r.at(zero)
	history := r.one(sel, zero.Add(-2*24*time.Hour), zero.Add(-time.Hour), step)
	pr := Classify(history, step, true, nil, zero.Add(-time.Hour))
	if pr.Kind != ProfileQuietCounter || pr.MaxHourlyIncrease != 2 {
		t.Fatalf("its profile: %s, at most %v an hour", pr.Kind, pr.MaxHourlyIncrease)
	}
	in := Input{Object: firetest.Object{Cluster: "c", Kind: "Deployment", Namespace: "billing", Name: "invoice-worker"},
		Metric: "invoice_retries_total", Query: sel, Check: "app.retries", Profile: &pr, Now: zero, Scrape: 30 * time.Second,
		Points: r.one(sel, zero.Add(-2*time.Hour), zero, step)}
	res := RateAboveHistory(in)
	if res.State != Fired {
		t.Fatalf("rate above history: %s, %s", res.State, res.Reason)
	}
	f := res.Finding
	t.Logf("rate above history: %s | %s", f.Detail, f.Basis)
	if f.Value != 8 || f.Baseline != 2 {
		t.Errorf("rose by %v against %v", f.Value, f.Baseline)
	}
	if d := f.Onset.Sub(zero.Add(-35 * time.Minute)); d < -step || d > step {
		t.Errorf("its onset %v", f.Onset)
	}
	r.at(zero.Add(-45 * time.Minute))
	in.Points, in.Now = r.one(sel, zero.Add(-2*time.Hour), zero.Add(-45*time.Minute), step), zero.Add(-45*time.Minute)
	if res := RateAboveHistory(in); res.State != Fine {
		t.Errorf("before it: %s, %s", res.State, res.Reason)
	}
}
