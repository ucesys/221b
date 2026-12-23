package firetest

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// zero is the moment the scenarios of a test are anchored at.
var zero = time.Date(2026, 11, 30, 9, 10, 0, 0, time.UTC)

// clock is a simulated clock a test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// store is a simulated Prometheus running scenarios (by name) and scripts
// (by their text, under "script-N"), anchored at zero, asked as the
// console asks it: a client bound to the console's own scoper.
type store struct {
	p   *promsim.Prometheus
	c   *clock
	q   Querier
	rec *recorder
}

func newStore(t *testing.T, scenarios []string, scripts ...string) *store {
	t.Helper()
	c := &clock{t: zero.Add(time.Hour)}
	p, err := promsim.New(promsim.Options{Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range scenarios {
		if err := p.Start(s, zero); err != nil {
			t.Fatal(err)
		}
	}
	for i, src := range scripts {
		if err := p.Load("script-"+string(rune('a'+i)), src, zero); err != nil {
			t.Fatal(err)
		}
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
	rec := &recorder{q: Bind(client, sc)}
	return &store{p: p, c: c, q: rec, rec: rec}
}

// recorder keeps what was asked, to check how the store is asked.
type recorder struct {
	q      Querier
	mu     sync.Mutex
	ranges []metrics.Range
	asked  []string
}

func (r *recorder) Query(ctx context.Context, query string, at time.Time) (metrics.Result, error) {
	r.mu.Lock()
	r.asked = append(r.asked, query)
	r.mu.Unlock()
	return r.q.Query(ctx, query, at)
}

func (r *recorder) QueryRange(ctx context.Context, query string, rg metrics.Range) (metrics.Result, error) {
	r.mu.Lock()
	r.ranges = append(r.ranges, rg)
	r.asked = append(r.asked, query)
	r.mu.Unlock()
	return r.q.QueryRange(ctx, query, rg)
}

// fabricDrop is the design's signature, engine.fabric-drop.
func fabricDrop() Spec {
	return Spec{Check: "engine.fabric-drop", Detector: DetectorInvariantBreak, Metric: "fabric_connection_drops_total",
		AppliesKind: "StatefulSet", Outcomes: []OutcomeSpec{{Kind: OutcomeRestarted}, {Kind: OutcomeGone}}}
}

func evaluate(t *testing.T, s *store, spec Spec, at time.Time) Verdict {
	t.Helper()
	v, err := Evaluate(context.Background(), s.q, spec, at, 30*time.Second)
	if err != nil {
		t.Fatalf("at %s: %v", at.Sub(zero), err)
	}
	return v
}

func hitNames(v Verdict) []string {
	var out []string
	for _, h := range v.Hits {
		out = append(out, h.Object.Namespace+"/"+h.Object.Name)
	}
	slices.Sort(out)
	return out
}

func TestTheWindowIsFourScrapesAndTwoMinutesAtLeast(t *testing.T) {
	for scrape, want := range map[time.Duration]time.Duration{0: 2 * time.Minute, 15 * time.Second: 2 * time.Minute, 30 * time.Second: 2 * time.Minute, time.Minute: 4 * time.Minute, 45 * time.Second: 3 * time.Minute} {
		if got := Window(scrape); got != want {
			t.Errorf("Window(%s) = %s, want %s", scrape, got, want)
		}
	}
	expr, err := Expr(fabricDrop(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := `(fabric_connection_drops_total - fabric_connection_drops_total offset 4m > 0 and increase(fabric_connection_drops_total[4m]) > 0) or increase(fabric_connection_drops_total[4m]) > 0 or ((fabric_connection_drops_total > 0 unless fabric_connection_drops_total offset 4m) unless on (job, instance) (up offset 4m == 0))`
	if expr != want {
		t.Fatalf("the test at a minute's scrape:\n%s\nwant\n%s", expr, want)
	}
}

// MX-12: the fabric drop fires on the executor that dropped, and only
// after the drop.
func TestTheFabricDropFiresMX12(t *testing.T) {
	s := newStore(t, []string{"fabric-drop"})
	if v := evaluate(t, s, fabricDrop(), zero.Add(-30*time.Second)); v.State != VerdictFine || v.Reason != "" || len(v.Hits) != 0 {
		t.Fatalf("before the drop: %+v", v)
	}
	at := zero.Add(30 * time.Second)
	v := evaluate(t, s, fabricDrop(), at)
	if v.State != VerdictFired || len(v.Hits) != 1 {
		t.Fatalf("after the drop: %+v", v)
	}
	h := v.Hits[0]
	want := Object{Kind: "Pod", Namespace: "analytics", Name: "executor-3", Node: "w-02", WorkloadKind: "StatefulSet", WorkloadName: "executor"}
	if h.Object != want {
		t.Errorf("the object is %+v, want %+v", h.Object, want)
	}
	if h.Labels["__name__"] != "fabric_connection_drops_total" || h.Labels["pod"] != "executor-3" || h.Value <= 0 || !h.At.Equal(at) {
		t.Errorf("the hit: %+v", h)
	}
	// A restart is not a drop: twelve minutes later the counter starts
	// again from 0, and nothing fires.
	for m := 12; m <= 16; m++ {
		if v := evaluate(t, s, fabricDrop(), zero.Add(time.Duration(m)*time.Minute)); v.State != VerdictFine {
			t.Fatalf("%d minutes after the drop: %+v", m, v)
		}
	}
}

// The rise a hit carries is the counter's own, a whole count: increase()
// alone extrapolates to the window's edges, and its 1.17 made the warning
// say "rose by 1.17" for one drop. Lestrade looks between scrapes.
func TestTheFabricDropCarriesTheWholeRise(t *testing.T) {
	s := newStore(t, []string{"fabric-drop"})
	for _, after := range []time.Duration{10 * time.Second, 40 * time.Second, 70 * time.Second} {
		v := evaluate(t, s, fabricDrop(), zero.Add(after))
		if v.State != VerdictFired || len(v.Hits) != 1 || v.Hits[0].Value != 1 {
			t.Fatalf("%s after the drop of one: %+v", after, v)
		}
	}
}

// MX-12: a counter that first appears with its first count fires, through
// the second arm: increase() alone does not see it.
func TestTheCounterThatFirstAppearsFiresMX12(t *testing.T) {
	s := newStore(t, []string{"counter-first-appears"})
	v := evaluate(t, s, fabricDrop(), zero.Add(30*time.Second))
	if v.State != VerdictFired || !slices.Equal(hitNames(v), []string{"web/executor-4"}) || v.Hits[0].Value != 1 {
		t.Fatalf("the first count: %+v", v)
	}
	if v := evaluate(t, s, fabricDrop(), zero.Add(-30*time.Second)); v.State != VerdictFine {
		t.Fatalf("before it: %+v", v)
	}
}

// runs replays the test every 30 s between from and to, and counts each
// series' runs of hits: a firing is the moment one begins.
func runs(t *testing.T, s *store, spec Spec, from, to time.Time) map[string]int {
	t.Helper()
	out := map[string]int{}
	firing := map[string]bool{}
	for at := from; !at.After(to); at = at.Add(30 * time.Second) {
		v := evaluate(t, s, spec, at)
		now := map[string]bool{}
		for _, h := range v.Hits {
			k := h.Object.Namespace + "/" + h.Object.Name
			now[k] = true
			if !firing[k] {
				out[k]++
			}
		}
		firing = now
	}
	return out
}

// MX-12: the same drop with nothing after it fires once, and the counter
// that stays at 1 does not fire again.
func TestTheQuietDropFiresOnceMX12(t *testing.T) {
	s := newStore(t, []string{"fabric-drop-quiet"})
	got := runs(t, s, fabricDrop(), zero.Add(-time.Hour), zero.Add(29*time.Minute))
	if len(got) != 1 || got["batch/executor-3"] != 1 {
		t.Fatalf("firings %v, want batch/executor-3 once", got)
	}
}

// MX-12: the rolling restart makes the peers drop, and each restart is a
// firing (what the watch does with them during a change is Lestrade's).
func TestTheRolloutFiresOnThePeersMX12(t *testing.T) {
	s := newStore(t, []string{"fabric-drop-rollout"})
	v := evaluate(t, s, fabricDrop(), zero.Add(30*time.Second))
	if v.State != VerdictFired || len(v.Hits) != 5 || slices.Contains(hitNames(v), "ingest/executor-5") {
		t.Fatalf("the first restart: %v", hitNames(v))
	}
	for _, h := range v.Hits {
		if h.Object.WorkloadKind != "StatefulSet" || h.Object.WorkloadName != "executor" || h.Object.Node == "" {
			t.Errorf("%s: %+v", h.Object.Name, h.Object)
		}
	}
}

// MX-12: one switch under forty executors: fourteen fire, eleven of them on
// w-07 and w-08, each with its node from kube_pod_info.
func TestTheSwitchFailureFiresFourteenMX12(t *testing.T) {
	s := newStore(t, []string{"switch-failure"})
	v := evaluate(t, s, fabricDrop(), zero.Add(30*time.Second))
	if v.State != VerdictFired || len(v.Hits) != 14 {
		t.Fatalf("%d fired, want 14", len(v.Hits))
	}
	on := 0
	for _, h := range v.Hits {
		if h.Object.Node == "w-07" || h.Object.Node == "w-08" {
			on++
		}
		if h.Object.WorkloadName == "" {
			t.Errorf("%s has no workload", h.Object.Name)
		}
	}
	if on != 11 {
		t.Fatalf("%d on w-07 and w-08, want 11", on)
	}
}

// A target that comes back after an outage brings back every counter it
// has: they did not first appear. The design's second arm alone takes them
// for new (as it did on a real Prometheus 3.12); the test leaves them out.
func TestATargetThatComesBackDoesNotFire(t *testing.T) {
	const script = `# An executor whose target is down for five minutes from the zero, its counter at 3 before and after.
history 1h
load 30s
  fabric_connection_drops_total{namespace="shop", pod="executor-0", job="executor", instance="192.0.2.71:9400"} 3x119 stale _x9 3x20
  up{namespace="shop", pod="executor-0", job="executor", instance="192.0.2.71:9400"} 1x119 0x9 1x20
`
	s := newStore(t, nil, script)
	design := `fabric_connection_drops_total > 0 unless fabric_connection_drops_total offset 2m`
	res, err := s.q.Query(context.Background(), design, zero.Add(5*time.Minute+30*time.Second))
	if err != nil || len(res.Series) != 1 {
		t.Fatalf("the design's arm on the return: %v %v", res.Series, err)
	}
	spec := Spec{Detector: DetectorInvariantBreak, Metric: "fabric_connection_drops_total"}
	if got := runs(t, s, spec, zero.Add(-10*time.Minute), zero.Add(10*time.Minute)); len(got) != 0 {
		t.Fatalf("the return fired: %v", got)
	}
}

// MX-13: a signature whose metric has no series is not evaluated, and
// says why; so is one with nothing it applies to.
func TestNoSeriesIsNotEvaluatedWithTheReasonMX13(t *testing.T) {
	s := newStore(t, []string{"fabric-drop"})
	at := zero.Add(30 * time.Second)
	none := Spec{Detector: DetectorInvariantBreak, Metric: "engine_heartbeats_missed_total"}
	v := evaluate(t, s, none, at)
	if v.State != VerdictNoData || v.NoData != NoSeries || v.Reason != "not evaluated on this cluster: no such series (engine_heartbeats_missed_total matches none)" || len(v.Hits) != 0 {
		t.Fatalf("no series: %+v", v)
	}
	elsewhere := fabricDrop()
	elsewhere.AppliesNamespace = "billing"
	v = evaluate(t, s, elsewhere, at)
	if v.State != VerdictNoData || v.NoData != NoObject || !strings.HasPrefix(v.Reason, "not evaluated on this cluster: nothing it applies to") || !strings.Contains(v.Reason, "billing") {
		t.Fatalf("another namespace: %+v", v)
	}
	deployments := fabricDrop()
	deployments.AppliesKind = "Deployment"
	v = evaluate(t, s, deployments, at)
	if v.State != VerdictNoData || v.NoData != NoObject || !strings.Contains(v.Reason, "no pod of a Deployment") {
		t.Fatalf("another kind: %+v", v)
	}
	// Where it applies, quiet is fine and evaluated.
	mine := fabricDrop()
	mine.AppliesNamespace = "analytics"
	if v := evaluate(t, s, mine, zero.Add(-time.Minute)); v.State != VerdictFine || v.NoData != "" {
		t.Fatalf("quiet: %+v", v)
	}
	if v := evaluate(t, s, mine, at); v.State != VerdictFired {
		t.Fatalf("in its namespace: %+v", v)
	}
	// A condition none of whose selectors matches a series.
	q := Spec{Detector: DetectorQuery, Condition: `rate(engine_heartbeats_missed_total[5m]) > 0`}
	if v := evaluate(t, s, q, at); v.State != VerdictNoData || v.NoData != NoSeries {
		t.Fatalf("a condition with no series: %+v", v)
	}
}

// MX-13: the target that stops being scraped fires the built-in signature,
// on its node, from the scrape that failed; the other targets do not.
func TestATargetThatStopsBeingScrapedFiresTheBuiltInMX13(t *testing.T) {
	s := newStore(t, []string{"target-gone"})
	v, err := TargetsGone(context.Background(), s.q, zero.Add(-30*time.Second), 30*time.Second)
	if err != nil || v.State != VerdictFine {
		t.Fatalf("before: %+v %v", v, err)
	}
	builtin := Spec{Check: TargetNotScraped, Detector: DetectorTargetNotScraped}
	for _, at := range []time.Time{zero, zero.Add(time.Minute)} {
		v := evaluate(t, s, builtin, at)
		if v.State != VerdictFired || len(v.Hits) != 1 {
			t.Fatalf("at %s: %+v", at.Sub(zero), v)
		}
		h := v.Hits[0]
		if h.Labels["instance"] != "192.0.2.13:9100" || h.Labels["__name__"] != "up" || h.Object.Kind != "Node" || h.Value != 0 {
			t.Fatalf("the hit: %+v", h)
		}
	}
	// Once the window has passed it is no longer a change: the watch has
	// the firing.
	if v := evaluate(t, s, builtin, zero.Add(3*time.Minute)); v.State != VerdictFine {
		t.Fatalf("after the window: %+v", v)
	}
	// A store that lists no target is not evaluated.
	empty := newStore(t, nil, "# Nothing scraped.\nload 30s\n  node_load1{instance=\"192.0.2.9:9100\"} 1x10\n")
	v, err = TargetsGone(context.Background(), empty.q, zero, 30*time.Second)
	if err != nil || v.State != VerdictNoData || v.NoData != NoSeries || !strings.HasPrefix(v.Reason, "not evaluated on this cluster: no such series") {
		t.Fatalf("no targets: %+v %v", v, err)
	}
}

// The node of node exporter's target comes from kube_node_info, by the
// target's address.
func TestANodeExportersTargetIsItsNode(t *testing.T) {
	const script = `# A node exporter that stops answering, and the node's address.
history 1h
load 30s
  up{job="node-exporter", instance="192.0.2.31:9100", namespace="monitoring", pod="node-exporter-x1"} 1x119 0x20
  kube_node_info{node="w-31", internal_ip="192.0.2.31", job="kube-state-metrics", instance="192.0.2.50:8080"} 1x140
`
	s := newStore(t, nil, script)
	v, err := TargetsGone(context.Background(), s.q, zero.Add(30*time.Second), 30*time.Second)
	if err != nil || len(v.Hits) != 1 {
		t.Fatalf("%+v %v", v, err)
	}
	if o := v.Hits[0].Object; o.Kind != "Node" || o.Name != "w-31" || o.Node != "w-31" {
		t.Fatalf("the object: %+v", o)
	}
}

// A detector that is the signature's own PromQL condition, narrowed to the
// namespace it applies to.
func TestAConditionFires(t *testing.T) {
	s := newStore(t, []string{"fabric-drop", "fabric-drop-quiet"})
	spec := Spec{Detector: DetectorQuery, Condition: `fabric_connection_drops_total > 0`, AppliesNamespace: "analytics"}
	v := evaluate(t, s, spec, zero.Add(time.Minute))
	if v.State != VerdictFired || !slices.Equal(hitNames(v), []string{"analytics/executor-3"}) {
		t.Fatalf("%+v", v)
	}
	if v.Hits[0].Object.WorkloadName != "executor" {
		t.Fatalf("the object: %+v", v.Hits[0].Object)
	}
	spec.AppliesNamespace = ""
	if v := evaluate(t, s, spec, zero.Add(time.Minute)); !slices.Equal(hitNames(v), []string{"analytics/executor-3", "batch/executor-3"}) {
		t.Fatalf("every namespace: %v", hitNames(v))
	}
	if _, err := Evaluate(context.Background(), s.q, Spec{Detector: DetectorQuery, Condition: "rate("}, zero, 0); err == nil {
		t.Fatal("a condition that is not PromQL was evaluated")
	}
	if _, err := Evaluate(context.Background(), s.q, Spec{Detector: "flat-top", Metric: "x"}, zero, 0); err == nil {
		t.Fatal("an unknown detector was evaluated")
	}
}

// A pod's controller is read through its ReplicaSet to its Deployment, and
// through its Job to its CronJob.
func TestAPodsControllerIsItsDeploymentOrCronJob(t *testing.T) {
	const script = `# A Deployment's pod and a CronJob's, each with a counter that went up.
history 1h
load 30s
  errors_total{namespace="shop", pod="api-7c9d-x2"} 0x119 1x20
  errors_total{namespace="shop", pod="report-2911-q7"} 0x119 1x20
  kube_pod_info{namespace="shop", pod="api-7c9d-x2", node="w-41", created_by_kind="ReplicaSet", created_by_name="api-7c9d", uid="u1"} 1x140
  kube_pod_info{namespace="shop", pod="report-2911-q7", node="w-42", created_by_kind="Job", created_by_name="report-2911", uid="u2"} 1x140
  kube_replicaset_owner{namespace="shop", replicaset="api-7c9d", owner_kind="Deployment", owner_name="api", owner_is_controller="true"} 1x140
  kube_job_owner{namespace="shop", job_name="report-2911", owner_kind="CronJob", owner_name="report", owner_is_controller="true"} 1x140
`
	s := newStore(t, nil, script)
	v := evaluate(t, s, Spec{Detector: DetectorInvariantBreak, Metric: "errors_total"}, zero.Add(30*time.Second))
	got := map[string]Object{}
	for _, h := range v.Hits {
		got[h.Object.Name] = h.Object
	}
	if o := got["api-7c9d-x2"]; o.WorkloadKind != "Deployment" || o.WorkloadName != "api" || o.Node != "w-41" {
		t.Errorf("the Deployment's pod: %+v", o)
	}
	if o := got["report-2911-q7"]; o.WorkloadKind != "CronJob" || o.WorkloadName != "report" || o.Node != "w-42" {
		t.Errorf("the CronJob's pod: %+v", o)
	}
	v = evaluate(t, s, Spec{Detector: DetectorInvariantBreak, Metric: "errors_total", AppliesKind: "Deployment"}, zero.Add(30*time.Second))
	if !slices.Equal(hitNames(v), []string{"shop/api-7c9d-x2"}) {
		t.Fatalf("applied to Deployments: %v", hitNames(v))
	}
}

// Bind sends every query through its scoper; without one nothing is sent.
func TestBindNarrowsEveryQuery(t *testing.T) {
	sc := &seeing{}
	tr, _ := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Cluster: "c", Address: "http://192.0.2.1:9"}, nil, 0)
	q := Bind(metrics.NewClient(tr, metrics.Limits{CacheFor: -1}, nil, nil, nil), sc)
	if _, err := q.Query(context.Background(), "up", zero); !errors.Is(err, errSeen) {
		t.Fatalf("query: %v", err)
	}
	if _, err := q.QueryRange(context.Background(), "up", metrics.Range{Start: zero, End: zero.Add(time.Minute), Step: 30 * time.Second}); !errors.Is(err, errSeen) {
		t.Fatalf("range: %v", err)
	}
	if !slices.Equal(sc.seen, []string{"up", "up"}) {
		t.Fatalf("the scoper saw %v", sc.seen)
	}
	unbound := Bind(metrics.NewClient(tr, metrics.Limits{}, nil, nil, nil), nil)
	if _, err := unbound.Query(context.Background(), "up", zero); !errors.Is(err, metrics.ErrNoScoper) {
		t.Fatalf("no scoper: %v", err)
	}
}

var errSeen = errors.New("seen and refused")

type seeing struct{ seen []string }

func (s *seeing) Scope(_ context.Context, q string) (string, error) {
	s.seen = append(s.seen, q)
	return "", errSeen
}
