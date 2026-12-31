package lestrade

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The detection's precision on the steady lane (MX-61 to MX-65; the
// owner, December 21, 2026) ---
//
// The workloads of orders, each pod's working set, vCPU and restarts, and
// the claims of orders, on the simulated store from 30 hours before the
// look, judged by the statistics' own tests.

// precisionAt is the moment of the looks.
var precisionAt = time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)

const precisionStep = time.Minute

// orders builds the simulated store of a test.
type orders struct {
	// note is told each range question a look asks; nil for none.
	note func(query string, r metrics.Range)
	// before is run before the steady look; nil for none.
	before   func(m *m3)
	from, at time.Time
	gens     []promsim.Generated
}

func newOrders() *orders {
	return &orders{from: precisionAt.Add(-30 * time.Hour), at: precisionAt}
}

func (o *orders) points() int { return int(o.at.Sub(o.from)/precisionStep) + 1 }

func (o *orders) gauge(ls map[string]string, f func(t time.Time) float64) {
	o.gens = append(o.gens, promsim.Generated{Labels: ls, From: o.from, Step: precisionStep,
		Value: func(t time.Time) (float64, bool) { return f(t), true }})
}

// counter is a counter whose rate is rate, its sum taken at each step.
func (o *orders) counter(ls map[string]string, rate func(t time.Time) float64) {
	n := o.points()
	cum := make([]float64, n)
	for i := 1; i < n; i++ {
		cum[i] = cum[i-1] + rate(o.from.Add(time.Duration(i)*precisionStep))*precisionStep.Seconds()
	}
	from := o.from
	o.gens = append(o.gens, promsim.Generated{Labels: ls, From: from, Step: precisionStep,
		Value: func(t time.Time) (float64, bool) {
			i := int(t.Sub(from) / precisionStep)
			if i < 0 || i >= n {
				return 0, false
			}
			return cum[i], true
		}})
}

// pod is one pod of a Deployment: its working set of memory, its vCPU's
// rate, and its memory limit when limit is set.
func (o *orders) pod(workload, name string, memory, vcpu func(t time.Time) float64, limit float64) {
	own := func(metric string) map[string]string {
		return map[string]string{"__name__": metric, "namespace": "orders", "pod": name, "container": "app", "job": "kubelet"}
	}
	o.gauge(own("container_memory_working_set_bytes"), memory)
	o.counter(own("container_cpu_usage_seconds_total"), vcpu)
	o.gauge(map[string]string{"__name__": "kube_pod_info", "namespace": "orders", "pod": name, "created_by_kind": "ReplicaSet",
		"created_by_name": workload + "-5f7c9", "node": "worker-001", "job": "kube-state-metrics"}, func(time.Time) float64 { return 1 })
	if limit > 0 {
		o.gauge(map[string]string{"__name__": "kube_pod_container_resource_limits", "namespace": "orders", "pod": name, "container": "app",
			"resource": "memory", "unit": "byte", "job": "kube-state-metrics"}, func(time.Time) float64 { return limit })
	}
}

// restarts are a pod's restarts counter, one more at each moment of at.
func (o *orders) restarts(name string, at ...time.Time) {
	o.gauge(map[string]string{"__name__": "kube_pod_container_status_restarts_total", "namespace": "orders", "pod": name, "container": "app",
		"job": "kube-state-metrics"}, func(t time.Time) float64 {
		n := 0
		for _, a := range at {
			if !t.Before(a) {
				n++
			}
		}
		return float64(n)
	})
}

// claim is a claim's space used, and its capacity.
func (o *orders) claim(name string, used func(t time.Time) float64, capacity float64) {
	ls := func(metric string) map[string]string {
		return map[string]string{"__name__": metric, "namespace": "orders", "persistentvolumeclaim": name, "job": "kubelet"}
	}
	o.gauge(ls("kubelet_volume_stats_used_bytes"), used)
	o.gauge(ls("kubelet_volume_stats_capacity_bytes"), func(time.Time) float64 { return capacity })
}

// look runs the nightly pass at pass (none when it is zero) and a steady
// look at the moment of the looks, and returns the anomalies raised in
// orders by object.
func (o *orders) look(t *testing.T, pass time.Time) map[string]Anomaly {
	t.Helper()
	start := o.at
	if !pass.IsZero() {
		start = pass
	}
	m := newM3(t, start, nil, func(opt *Options) {
		opt.ObservationCases, opt.Evidence, opt.Verdicts, opt.Notifier = nil, nil, nil, nil
		opt.Tests, opt.Classify, opt.Cycle = stats.Tests, stats.Classify, stats.Cycle
		p, q := simStore(t, opt.Now, nil)
		p.AddGenerated("orders", o.gens, nil)
		opt.Querier = func(context.Context, string) (firetest.Querier, time.Duration, error) {
			return notedQuerier{q, o.note}, precisionStep, nil
		}
	})
	if !pass.IsZero() {
		m.w.RunPass(context.Background(), Cluster{ID: "c1"})
	}
	if o.before != nil {
		o.before(m)
	}
	m.steadyAt(o.at.Add(20 * time.Second))
	found := map[string]Anomaly{}
	for _, a := range m.anomalies(AlertKindAnomaly) {
		if a.Object.Namespace == "orders" {
			found[a.Object.Name+" "+a.Check] = a
		}
	}
	return found
}

// notedQuerier tells note each range question.
type notedQuerier struct {
	firetest.Querier
	note func(query string, r metrics.Range)
}

func (q notedQuerier) QueryRange(ctx context.Context, query string, r metrics.Range) (metrics.Result, error) {
	if q.note != nil {
		q.note(query, r)
	}
	return q.Querier.QueryRange(ctx, query, r)
}

// working is a working set of base, bumped by a tenth for a minute in
// every five by its collector, rising perHour from start up to top (0 for
// none).
func working(base, perHour float64, start time.Time, top float64) func(time.Time) float64 {
	return func(t time.Time) float64 {
		v := base
		if t.After(start) {
			v += perHour * t.Sub(start).Hours()
		}
		if top > 0 && v > top {
			v = top
		}
		if t.Minute()%5 == 2 {
			v += 0.1 * base
		}
		return v
	}
}

// busy is a rate of base, a tenth more for ten minutes from each half
// hour.
func busy(base float64) func(time.Time) float64 {
	return func(t time.Time) float64 {
		if m := t.Minute() % 30; m < 10 {
			return 1.1 * base
		}
		return base
	}
}

func steadyMemory(base float64) func(time.Time) float64 { return working(base, 0, precisionAt, 0) }

func TestALeakOnOneOfThreeReplicasIsRaisedOnTheLaneMX63(t *testing.T) {
	o := newOrders()
	o.pod("engine", "engine-5f7c9-a1b2c", steadyMemory(laneGiB), busy(0.2), 0)
	o.pod("engine", "engine-5f7c9-d3e4f", steadyMemory(laneGiB), busy(0.2), 0)
	o.pod("engine", "engine-5f7c9-g5h6i", working(laneGiB, 0.1*laneGiB, precisionAt.Add(-10*time.Hour), 0), busy(0.2), 0)
	found := o.look(t, time.Time{})
	a, ok := found["engine workload.memory-floor"]
	if !ok {
		t.Fatalf("no leak on engine: %+v", found)
	}
	f := a.Finding
	if f.Kind != stats.FindingLeak || f.Leak == nil || f.Leak.Stage != stats.LeakClimbing || f.Leak.Pods != 1 || f.Leak.PodsOf != 3 {
		t.Fatalf("engine: %s %+v | %s", f.Kind, f.Leak, f.Basis)
	}
	if f.Peers == nil || f.Peers.Of != 3 || f.Peers.Showing != 1 {
		t.Fatalf("its peers: %+v", f.Peers)
	}
	t.Logf("%s | %s", f.Detail, f.Basis)
}

func TestTheSameClimbOnAllThreeReplicasIsNoLeakOnTheLaneMX63(t *testing.T) {
	o := newOrders()
	for _, name := range []string{"engine-5f7c9-a1b2c", "engine-5f7c9-d3e4f", "engine-5f7c9-g5h6i"} {
		o.pod("engine", name, working(laneGiB, 0.1*laneGiB, precisionAt.Add(-10*time.Hour), 0), busy(0.2), 0)
	}
	if found := o.look(t, time.Time{}); len(found) != 0 {
		for k, a := range found {
			t.Errorf("%s: %s | %s", k, a.Finding.Kind, a.Finding.Basis)
		}
	}
}

func TestMemoryThatClimbsWithItsVCPUIsNoLeakOnTheLaneMX63(t *testing.T) {
	start := precisionAt.Add(-10 * time.Hour)
	rising := func(t time.Time) float64 {
		v := 0.2
		if t.After(start) {
			v += 0.04 * t.Sub(start).Hours()
		}
		return busy(v)(t)
	}
	o := newOrders()
	o.pod("checkout", "checkout-5f7c9-a1b2c", working(laneGiB, 0.1*laneGiB, start, 0), rising, 0)
	o.pod("billing", "billing-5f7c9-a1b2c", working(laneGiB, 0.1*laneGiB, start, 0), busy(0.2), 0)
	found := o.look(t, time.Time{})
	if a, ok := found["checkout workload.memory-floor"]; ok {
		t.Errorf("checkout, its vCPU climbing with its memory: %s | %s", a.Finding.Kind, a.Finding.Basis)
	}
	a, ok := found["billing workload.memory-floor"]
	if !ok || a.Finding.Kind != stats.FindingLeak || a.Finding.Leak.PodsOf != 1 || a.Finding.Leak.FollowsVCPU {
		t.Fatalf("billing, its vCPU steady: %+v", found)
	}
}

func TestAPlateauWithNoClimbBeforeItIsNotRaisedOnTheLaneMX63(t *testing.T) {
	o := newOrders()
	o.pod("cache", "cache-5f7c9-a1b2c", func(time.Time) float64 { return 1.95 * laneGiB }, busy(0.2), 2*laneGiB)
	if found := o.look(t, time.Time{}); len(found) != 0 {
		for k, a := range found {
			t.Errorf("%s: %s | %s", k, a.Finding.Kind, a.Finding.Basis)
		}
	}
}

func TestASawtoothAcrossARestartIsTheSawtoothStageOnTheLaneMX63(t *testing.T) {
	restart := precisionAt.Add(-5 * time.Hour)
	memory := func(t time.Time) float64 {
		if t.Before(restart) {
			return working(laneGiB, 0.1*laneGiB, precisionAt.Add(-14*time.Hour), 0)(t)
		}
		return working(laneGiB, 0.1*laneGiB, restart, 0)(t)
	}
	o := newOrders()
	o.pod("indexer", "indexer-5f7c9-a1b2c", memory, busy(0.2), 0)
	o.restarts("indexer-5f7c9-a1b2c", restart.Add(time.Minute))
	a, ok := o.look(t, time.Time{})["indexer workload.memory-floor"]
	if !ok || a.Finding.Kind != stats.FindingLeak || a.Finding.Leak.Stage != stats.LeakSawtooth || a.Finding.Leak.Restarts != 1 {
		t.Fatalf("indexer: %+v", a)
	}
	t.Logf("%s | %s", a.Finding.Detail, a.Finding.Basis)
}

func TestAClimbToItsLimitThatStaysIsAtCeilingOnTheLaneMX63(t *testing.T) {
	// 1 GiB, 0.1 GiB more an hour from 12 hours ago, to 1.95 GiB under its
	// 2 GiB limit, where it has stayed since 2.5 hours ago.
	o := newOrders()
	o.pod("cache", "cache-5f7c9-a1b2c", working(laneGiB, 0.1*laneGiB, precisionAt.Add(-12*time.Hour), 1.95*laneGiB), busy(0.2), 2*laneGiB)
	a, ok := o.look(t, time.Time{})["cache workload.memory-floor"]
	if !ok || a.Finding.Kind != stats.FindingLeak || a.Finding.Leak.Stage != stats.LeakAtCeiling || math.Abs(a.Finding.Leak.Ceiling-1.95*laneGiB) > 0.02*laneGiB {
		t.Fatalf("cache: %+v", a)
	}
	t.Logf("%s | %s", a.Finding.Detail, a.Finding.Basis)
}

// The workloads' vCPU and memory from 30 hours before the look, a pass
// 55 minutes before it and a move 50 minutes before it: payments' vCPU
// from 0.02 to 0.07 on its one pod, and on each of search's three pods
// vCPU from 0.1 to 0.5 and memory from 1 GiB to 1.6 GiB.
func movesWorld(t *testing.T) map[string]Anomaly { return movesWorldAfter(t, nil) }

// movesWorldAfter is movesWorld with before run ahead of the look.
func movesWorldAfter(t *testing.T, before func(m *m3)) map[string]Anomaly {
	move := precisionAt.Add(-50 * time.Minute)
	step := func(from, to float64) func(time.Time) float64 {
		return func(t time.Time) float64 {
			if t.Before(move) {
				return busy(from)(t)
			}
			return busy(to)(t)
		}
	}
	o := newOrders()
	o.before = before
	o.pod("payments", "payments-5f7c9-a1b2c", steadyMemory(laneGiB), step(0.02, 0.07), 0)
	memory := func(t time.Time) float64 {
		if t.Before(move) {
			return steadyMemory(laneGiB)(t)
		}
		return steadyMemory(1.6 * laneGiB)(t)
	}
	for _, name := range []string{"search-5f7c9-a1b2c", "search-5f7c9-d3e4f", "search-5f7c9-g5h6i"} {
		o.pod("search", name, memory, step(0.1, 0.5), 0)
	}
	return o.look(t, precisionAt.Add(-55*time.Minute))
}

func TestAVCPUMoveUnderATenthIsNotRaisedOnTheLaneMX62(t *testing.T) {
	found := movesWorld(t)
	if a, ok := found["payments workload.cpu"]; ok {
		t.Errorf("payments, 0.05 vCPU more: %s | %s", a.Finding.Kind, a.Finding.Basis)
	}
	if a, ok := found["search workload.cpu"]; !ok || a.Finding.Kind != stats.FindingLevelShift {
		t.Fatalf("search, 0.4 vCPU more: %+v", found)
	}
}

func TestMemoryAndVCPURisingTogetherOnTheLaneMX61(t *testing.T) {
	a, ok := movesWorld(t)["search workload.cpu"]
	if !ok {
		t.Fatal("no level shift on search")
	}
	tg := a.Finding.Together
	if tg == nil || !tg.Same || tg.Other != "memory" || tg.Change < 0.5 || tg.Change > 0.7 {
		t.Fatalf("what its memory did: %+v", tg)
	}
}

func TestAFindingOnAThreePodWorkloadCarriesItsPeersMX64(t *testing.T) {
	a, ok := movesWorld(t)["search workload.cpu"]
	if !ok {
		t.Fatal("no level shift on search")
	}
	if p := a.Finding.Peers; p == nil || p.Of != 3 || p.Showing != 3 {
		t.Fatalf("its peers: %+v", p)
	}
}

func TestAVolumeFlatAtAQuarterOfItsCapacityIsNotRaisedOnTheLaneMX65(t *testing.T) {
	// 20 GiB give or take 1 GiB over two hours, for a day and more, then
	// flat at 25 GiB of its 100 GiB for the last two hours.
	flatFrom := precisionAt.Add(-2 * time.Hour)
	used := func(t time.Time) float64 {
		if !t.Before(flatFrom) {
			return 25 * laneGiB
		}
		return 20*laneGiB + laneGiB*math.Sin(2*math.Pi*t.Sub(precisionAt).Hours()/2)
	}
	o := newOrders()
	o.claim("data-search-0", used, 100*laneGiB)
	// Its namespace is one the store has pods in.
	o.pod("search", "search-5f7c9-a1b2c", steadyMemory(laneGiB), busy(0.2), 0)
	if a, ok := o.look(t, precisionAt.Add(-2*time.Hour-5*time.Minute))["data-search-0 volume.space"]; ok {
		t.Fatalf("a volume flat at a quarter of its capacity: %s | %s", a.Finding.Kind, a.Finding.Basis)
	}
}
