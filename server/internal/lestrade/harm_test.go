package lestrade

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- Rated by harm (MX-60, MX-61, MX-63, MX-65, MX-67; the owner,
// December 21, 2026) ---

// riskCase is a finding rated with a harm, and what it must be.
type riskCase struct {
	name  string
	f     stats.Finding
	p     *stats.Profile
	h     Harm
	th    stats.Thresholds
	level string
	why   string
}

func checkRisks(t *testing.T, list []riskCase) {
	t.Helper()
	for _, c := range list {
		if got := rate(c.f, c.p, c.h, c.th); got.Level != c.level || !strings.Contains(got.Reason, c.why) {
			t.Errorf("%s: %+v, want %s with %q", c.name, got, c.level, c.why)
		}
	}
}

// a mature profile, of ten days, that the finding left well above.
var (
	matureProfile = &stats.Profile{Kind: stats.ProfileOscillating, Low: 10, High: 20, Median: 15, HistoryStart: t0.Add(-10 * 24 * time.Hour), HistoryEnd: t0}
	farAbove      = stats.Finding{Kind: stats.FindingLevelShift, Check: "workload.memory-floor", Metric: "container_memory_working_set_bytes", Value: 60, Baseline: 15}
)

// Medium or high needs a sign of harm; a move however large with none is
// low, and says what was looked at (MX-60).
func TestTheRiskIsRatedByHarmMX60(t *testing.T) {
	checkRisks(t, []riskCase{
		{"far above, nothing harmed", farAbove, matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskLow,
			"Above its usual range. Nothing was harmed: no vCPU throttling, restart, out-of-memory kill, node pressure or open alert was found on it."},
		{"a constant break, nothing harmed", stats.Finding{Kind: stats.FindingConstantBreak, Value: 1}, matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskLow, "constant. Nothing was harmed"},
		{"killed for memory", farAbove, matureProfile, Harm{Read: true, Restarts: 1, RestartedPods: []string{"query-engine-7c8b5-m9q4z"}, OOMKilled: []string{"query-engine-7c8b5-m9q4z"}},
			stats.Thresholds{}, RiskHigh, "Killed for running out of memory in the last hour: query-engine-7c8b5-m9q4z."},
		{"throttled", farAbove, matureProfile, Harm{Read: true, Throttled: 0.4, ThrottledPod: "query-engine-7c8b5-m9q4z"}, stats.Thresholds{}, RiskMedium,
			"Its vCPU was throttled in 40% of its periods over the last 15 minutes (pod query-engine-7c8b5-m9q4z)."},
		{"restarted", farAbove, matureProfile, Harm{Read: true, Restarts: 2, RestartedPods: []string{"a-0", "a-1"}}, stats.Thresholds{}, RiskMedium, "Restarted in the last hour: a-0 and a-1."},
		{"a restart is said once with its kill", farAbove, matureProfile, Harm{Read: true, Restarts: 1, RestartedPods: []string{"a-0"}, OOMKilled: []string{"a-0"}}, stats.Thresholds{}, RiskHigh, "a-0."},
		{"its node under pressure", farAbove, matureProfile, Harm{Read: true, Pressure: []string{"MemoryPressure on node w-03, where a-0 runs"}}, stats.Thresholds{}, RiskMedium,
			"MemoryPressure on node w-03, where a-0 runs."},
		{"an alert open on it", farAbove, matureProfile, Harm{Read: true, Alerts: []string{"pod alert on a-0, failed: CrashLoopBackOff"}}, stats.Thresholds{}, RiskMedium,
			"An alert is open on it: pod alert on a-0, failed: CrashLoopBackOff."},
		{"a kill with a limit near: both said, the highest first", stats.Finding{Kind: stats.FindingFlatTop, Value: 95, Limit: &stats.Limit{Value: 100, Text: "the memory limit"}},
			&stats.Profile{Kind: stats.ProfileNoisy, Low: 90, High: 99}, Harm{Read: true, OOMKilled: []string{"a-0"}}, stats.Thresholds{}, RiskHigh,
			"Killed for running out of memory in the last hour: a-0. Within 10% of the memory limit, which is usual for it."},
		{"the signs could not be read", farAbove, matureProfile, Harm{Read: false, Unread: "its store cannot be asked"}, stats.Thresholds{}, RiskLow, "(Its store cannot be asked.)"},
	})
	// Each sign alone, on a finding inside its usual range: none is low.
	for _, h := range []Harm{{Throttled: 0.3, ThrottledPod: "p"}, {Restarts: 1, RestartedPods: []string{"p"}}, {Pressure: []string{"PIDPressure on the node"}}, {Alerts: []string{"x"}}} {
		in := stats.Finding{Kind: stats.FindingLevelShift, Value: 15}
		if r := rate(in, matureProfile, h, stats.Thresholds{}); r.Level != RiskMedium {
			t.Errorf("%+v harms nothing: %+v", h, r)
		}
	}
}

// vCPU and memory that moved together are its load: low unless harmed;
// both falling to near zero may be a stall, low too (MX-61).
func TestVCPUAndMemoryTogetherAreItsLoadMX61(t *testing.T) {
	cpu := stats.Finding{Kind: stats.FindingLevelShift, Check: "workload.cpu", Metric: "container_cpu_usage_seconds_total", Value: 0.7, Baseline: 0.01}
	cpuProf := &stats.Profile{Kind: stats.ProfileNoisy, Low: 0.005, High: 0.02, HistoryStart: t0.Add(-9 * 24 * time.Hour), HistoryEnd: t0}
	rose, fell := cpu, cpu
	rose.Together = &stats.Together{Other: "memory", Change: 0.35, Same: true}
	fell.Value, fell.Baseline = 0.2, 0.5
	fell.Together = &stats.Together{Other: "memory", Change: -0.4, Same: true}
	stalled := fell
	stalled.Value = 0.01
	stalled.Together = &stats.Together{Other: "memory", Change: -0.95, Same: true}
	apart := cpu
	apart.Together = &stats.Together{Other: "memory", Change: 0.02, Same: false}
	mem := farAbove
	mem.Together = &stats.Together{Other: "vCPU", Change: 0.5, Same: true}
	threads := farAbove
	threads.Check, threads.Metric = "workload.threads", "container_threads"
	threads.Together = &stats.Together{Other: "vCPU", Change: 0.3, Same: true}
	full := mem
	full.Value, full.Limit = 95, &stats.Limit{Value: 100, Text: "the memory limit"}
	checkRisks(t, []riskCase{
		{"rose together", rose, cpuProf, Harm{Read: true}, stats.Thresholds{}, RiskLow, "vCPU and memory rose together: most likely its load. Nothing was harmed"},
		{"fell together", fell, cpuProf, Harm{Read: true}, stats.Thresholds{}, RiskLow, "vCPU and memory fell together: most likely its load."},
		{"fell together to near zero", stalled, cpuProf, Harm{Read: true}, stats.Thresholds{}, RiskLow, "vCPU and memory fell together to near zero while its pods run: it may have stalled."},
		{"its memory with its vCPU", mem, matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskLow, "Memory and vCPU rose together: most likely its load."},
		{"the threads of its process with its vCPU", threads, matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskLow, "The threads of the process and vCPU rose together: most likely its load."},
		{"the other did not follow", apart, cpuProf, Harm{Read: true}, stats.Thresholds{}, RiskLow, "Above its usual range."},
		{"together, but throttled", rose, cpuProf, Harm{Read: true, Throttled: 0.5, ThrottledPod: "p"}, stats.Thresholds{}, RiskMedium, "throttled"},
		{"together, but at its limit", full, matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskHigh, "Within 10% of the memory limit"},
	})
}

// A leak's stage sets its risk; every replica showing the same is its load
// or a change, low unless harmed, and no longer raises it (MX-63).
func TestALeaksStageAndTheReplicasMX63(t *testing.T) {
	leak := func(stage string, climb time.Duration) stats.Finding {
		return stats.Finding{Kind: stats.FindingLeak, Check: "workload.memory-floor", Metric: "container_memory_working_set_bytes", Value: 18, Baseline: 12,
			Leak: &stats.Leak{Stage: stage, ClimbFor: climb, Restarts: 2, Pods: 1, PodsOf: 3}}
	}
	all := stats.Finding{Kind: stats.FindingLevelShift, Value: 60, Baseline: 15, Peers: &stats.Peers{Of: 4, Showing: 4}}
	one := stats.Finding{Kind: stats.FindingLevelShift, Value: 60, Baseline: 15, Peers: &stats.Peers{Of: 1, Showing: 1}}
	checkRisks(t, []riskCase{
		{"sawtooth", leak(stats.LeakSawtooth, 20*time.Hour), matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskHigh, "It leaks: it climbed, its pods restarted or were killed (2 times), and it climbs again."},
		{"at its ceiling", leak(stats.LeakAtCeiling, 20*time.Hour), matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskHigh, "It leaks: it climbed to a ceiling and stays there."},
		{"arriving", leak(stats.LeakArriving, 8*time.Hour), matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskHigh, "on course to its ceiling within 24 hours"},
		{"climbing long", leak(stats.LeakClimbing, 13*time.Hour), matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskMedium, "It leaks: its floor has climbed for 13 hours, 12 hours or longer."},
		{"climbing a while", leak(stats.LeakClimbing, 7*time.Hour), matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskLow, "Its floor has climbed for 7 hours, under the 12 hours that rate a leak medium."},
		{"climbing past a shorter option", leak(stats.LeakClimbing, 7*time.Hour), matureProfile, Harm{Read: true}, stats.Thresholds{LeakMediumAfter: 6 * time.Hour, ProfileDays: 7}, RiskMedium, "6 hours or longer"},
		{"climbing with too little history", leak(stats.LeakSawtooth, 7*time.Hour), &stats.Profile{Kind: stats.ProfileTooLittleHistory}, Harm{Read: true}, stats.Thresholds{}, RiskHigh, "It leaks"},
		{"all replicas show it", all, matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskLow, "All 4 replicas show it: its load or a change. Nothing was harmed"},
		{"all replicas, one restarted", all, matureProfile, Harm{Read: true, Restarts: 1, RestartedPods: []string{"a-1"}}, stats.Thresholds{}, RiskMedium, "Restarted"},
		{"a single pod is no replicas", one, matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskLow, "Above its usual range."},
	})
}

// Too little history, or a profile of fewer than ProfileDays, is low
// unless harmed, and says so (MX-65).
func TestAYoungProfileIsLowUnlessHarmedMX65(t *testing.T) {
	young := &stats.Profile{Kind: stats.ProfileNoisy, Low: 10, High: 20, HistoryStart: t0.Add(-3*24*time.Hour - time.Hour), HistoryEnd: t0}
	near := farAbove
	near.Value, near.Limit = 95, &stats.Limit{Value: 100, Text: "the memory limit"}
	checkRisks(t, []riskCase{
		{"3 days of 7", farAbove, young, Harm{Read: true}, stats.Thresholds{}, RiskLow, "Its profile has 3 days of history, under the 7 needed: only a sign of harm rates it above low."},
		{"3 days of 2", farAbove, young, Harm{Read: true}, stats.Thresholds{ProfileDays: 2, LeakMediumAfter: time.Hour}, RiskLow, "Above its usual range."},
		{"3 days, throttled", farAbove, young, Harm{Read: true, Throttled: 0.3, ThrottledPod: "p"}, stats.Thresholds{}, RiskMedium, "throttled"},
		{"3 days, near its limit", near, young, Harm{Read: true}, stats.Thresholds{}, RiskHigh, "Within 10% of the memory limit"},
		{"too little history", farAbove, &stats.Profile{Kind: stats.ProfileTooLittleHistory}, Harm{Read: true}, stats.Thresholds{}, RiskLow, "Too little history to judge it by: only a sign of harm rates it above low."},
		{"too little history, killed", farAbove, &stats.Profile{Kind: stats.ProfileTooLittleHistory}, Harm{Read: true, OOMKilled: []string{"p"}}, stats.Thresholds{}, RiskHigh, "Killed"},
	})
}

// The harm a look read is tied to its objects: a workload's to its pods
// and the nodes they run on, a node's to its own pressure, an alert to the
// object it is on (MX-60).
func TestTheHarmOfAnObjectMX60(t *testing.T) {
	look := &harmLook{read: true,
		throttled: map[harmPod]float64{{"analytics", "query-engine-7c8b5-m9q4z"}: 0.4, {"analytics", "query-engine-7c8b5-x2x2x"}: 0.6, {"analytics", "other-6d4f9-abcde"}: 0.9},
		restarts:  map[harmPod]int{{"analytics", "query-engine-7c8b5-m9q4z"}: 2, {"ingest", "query-engine-7c8b5-m9q4z"}: 1},
		oom:       map[harmPod]bool{{"analytics", "query-engine-7c8b5-m9q4z"}: true},
		pressure:  map[string][]string{"w-03": {"DiskPressure", "MemoryPressure"}},
		podNodes:  map[harmPod]string{{"analytics", "query-engine-7c8b5-x2x2x"}: "w-03", {"analytics", "other-6d4f9-abcde"}: "w-03"},
		alerts: []alerthistory.Alert{{Kind: "pod", ObjectKind: "Pod", Namespace: "analytics", Name: "query-engine-7c8b5-x2x2x", Severity: "failed", Reason: "CrashLoopBackOff"},
			{Kind: "node", ObjectKind: "Node", Name: "w-03", Severity: "error", Reason: "DiskPressure"},
			{Kind: "pvc", ObjectKind: "PersistentVolumeClaim", Namespace: "analytics", Name: "data-engine-0", Severity: "warning", Reason: "Nearly full"}}}
	h := look.of(leakEngine)
	if h.Throttled != 0.6 || h.ThrottledPod != "query-engine-7c8b5-x2x2x" || h.Restarts != 2 || fmt.Sprint(h.OOMKilled) != "[query-engine-7c8b5-m9q4z]" ||
		fmt.Sprint(h.Pressure) != "[DiskPressure on node w-03, where query-engine-7c8b5-x2x2x runs MemoryPressure on node w-03, where query-engine-7c8b5-x2x2x runs]" ||
		fmt.Sprint(h.Alerts) != "[pod alert on query-engine-7c8b5-x2x2x, failed: CrashLoopBackOff]" || !h.Harmed() {
		t.Errorf("the workload's harm: %+v", h)
	}
	if h := look.of(firetest.Object{Kind: "Node", Name: "w-03"}); h.Throttled != 0 || h.Restarts != 0 ||
		fmt.Sprint(h.Pressure) != "[DiskPressure on the node MemoryPressure on the node]" || fmt.Sprint(h.Alerts) != "[node alert on w-03, error: DiskPressure]" {
		t.Errorf("the node's harm: %+v", h)
	}
	if h := look.of(firetest.Object{Kind: "PersistentVolumeClaim", Namespace: "analytics", Name: "data-engine-0"}); len(h.Pressure) != 0 || len(h.Alerts) != 1 {
		t.Errorf("the claim's harm: %+v", h)
	}
	if h := look.of(firetest.Object{Kind: "Deployment", Namespace: "analytics", Name: "reporter"}); h.Harmed() || !h.Read {
		t.Errorf("an unharmed workload: %+v", h)
	}
	if w := (Harm{Read: true}).Words(); !strings.HasPrefix(w, "none found: no vCPU throttled") {
		t.Errorf("no harm in words: %s", w)
	}
}

// harmScript is three workloads' memory, one sample a minute from three
// hours before the zero: query-engine in analytics, throttled and killed
// for memory 30 minutes after the zero; the gateway in ingest, on a node
// under memory pressure; and the reporter, harmed by nothing.
func harmScript() string {
	pod := func(ns, name, node string) string {
		return fmt.Sprintf(`namespace=%q, pod=%q, container="main", job="kubelet", node=%q`, ns, name, node)
	}
	info := func(ns, name, rs, node string) string {
		return fmt.Sprintf(`kube_pod_info{namespace=%q, pod=%q, node=%q, created_by_kind="ReplicaSet", created_by_name=%q, job="kube-state-metrics"}`, ns, name, node, rs)
	}
	ksm := func(ns, name string) string {
		return fmt.Sprintf(`namespace=%q, pod=%q, container="main", job="kube-state-metrics"`, ns, name)
	}
	const engine, gateway, reporter = "query-engine-7c8b5-m9q4z", "gateway-5f7d8-qw4rt", "reporter-6d4f9-bcdfg"
	node := `job="kube-state-metrics", namespace="monitoring", pod="kube-state-metrics-6b9f7-ks1"`
	return fmt.Sprintf(`# Three workloads: one throttled and killed for memory, one on a node under pressure, one harmed by nothing.
history 3h
meta container_memory_working_set_bytes gauge Current working set of the container in bytes.
load 1m
  container_memory_working_set_bytes{%[1]s} 2147483648x300
  container_memory_working_set_bytes{%[2]s} 1073741824x300
  container_memory_working_set_bytes{%[3]s} 1073741824x300
  %[4]s 1x300
  %[5]s 1x300
  %[6]s 1x300
  container_cpu_cfs_periods_total{%[1]s} 0+100x300
  container_cpu_cfs_throttled_periods_total{%[1]s} 0+40x300
  container_cpu_cfs_periods_total{%[3]s} 0+100x300
  container_cpu_cfs_throttled_periods_total{%[3]s} 0+5x300
  kube_pod_container_status_restarts_total{%[7]s} 0x209 1x90
  kube_pod_container_status_last_terminated_reason{%[7]s, reason="OOMKilled"} 0x209 1x90
  kube_pod_container_status_restarts_total{%[8]s} 0x300
  kube_node_status_condition{node="w-03", condition="MemoryPressure", status="true", %[9]s} 1x300
  kube_node_status_condition{node="w-02", condition="MemoryPressure", status="true", %[9]s} 0x300
  kube_node_status_condition{node="w-02", condition="Ready", status="true", %[9]s} 1x300
`, pod("analytics", engine, "w-02"), pod("ingest", gateway, "w-03"), pod("analytics", reporter, "w-02"),
		info("analytics", engine, "query-engine-7c8b5", "w-02"), info("ingest", gateway, "gateway-5f7d8", "w-03"), info("analytics", reporter, "reporter-6d4f9", "w-02"),
		ksm("analytics", engine), ksm("analytics", reporter), node)
}

// countingQuerier counts the questions asked of a store that name a
// metric.
type countingQuerier struct {
	firetest.Querier
	mu    sync.Mutex
	asked map[string]int
}

func (c *countingQuerier) Query(ctx context.Context, query string, at time.Time) (metrics.Result, error) {
	c.mu.Lock()
	for _, m := range []string{"container_cpu_cfs_throttled_periods_total", "kube_pod_container_status_restarts_total", "kube_node_status_condition"} {
		if strings.Contains(query, m) {
			c.asked[m]++
		}
	}
	c.mu.Unlock()
	return c.Querier.Query(ctx, query, at)
}

func (c *countingQuerier) count(metric string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asked[metric]
}

// withCountedScript has the watch read a store that holds the script, from
// the zero t0, through a querier that counts what it is asked.
func withCountedScript(t *testing.T, script string, c *countingQuerier) func(*Options) {
	return func(o *Options) {
		p, err := promsim.New(promsim.Options{Now: o.Now})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Load("harm", script, t0); err != nil {
			t.Fatal(err)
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
		c.Querier, c.asked = firetest.Bind(metrics.NewClient(tr, metrics.Limits{}, nil, nil, o.Now), sc), map[string]int{}
		o.Querier = func(_ context.Context, _ string) (firetest.Querier, time.Duration, error) { return c, time.Minute, nil }
	}
}

// The steady lane reads the signs of harm from the store once a look,
// whatever the number of anomalies, and rates each anomaly by those on its
// object: query-engine's out-of-memory kill is high, the gateway's node
// pressure medium, the reporter, which moved as far, low (MX-60).
func TestTheLaneRatesByTheHarmItReadsMX60(t *testing.T) {
	at := t0.Add(time.Hour)
	c := &countingQuerier{}
	m := newM3(t, at, nil, withCountedScript(t, harmScript(), c))
	m.tests.set(stats.FindingLevelShift, func(in stats.Input) *stats.Finding {
		if in.Check != "workload.memory-floor" {
			return nil
		}
		f := shift
		return &f
	})
	m.steadyAt(at)
	risks := map[string]Risk{}
	for _, a := range m.anomalies(AlertKindAnomaly) {
		risks[a.Object.Name] = a.Risk
	}
	if r := risks["query-engine"]; r.Level != RiskHigh || !strings.Contains(r.Reason, "Killed for running out of memory in the last hour: query-engine-7c8b5-m9q4z.") ||
		!strings.Contains(r.Reason, "Its vCPU was throttled in 40% of its periods over the last 15 minutes (pod query-engine-7c8b5-m9q4z).") {
		t.Errorf("query-engine: %+v", r)
	}
	if r := risks["gateway"]; r.Level != RiskMedium || r.Reason != "MemoryPressure on node w-03, where gateway-5f7d8-qw4rt runs." {
		t.Errorf("the gateway: %+v", r)
	}
	if r := risks["reporter"]; r.Level != RiskLow || !strings.Contains(r.Reason, "Nothing was harmed") {
		t.Errorf("the reporter: %+v", r)
	}
	if len(risks) != 3 {
		t.Fatalf("the anomalies: %+v", risks)
	}
	// One question of each sign for the look, not one an anomaly.
	if a, b, n := c.count("container_cpu_cfs_throttled_periods_total"), c.count("kube_pod_container_status_restarts_total"), c.count("kube_node_status_condition"); a != 1 || b != 2 || n != 1 {
		t.Fatalf("asked %d throttling, %d restarts (and kills), %d pressure questions for one look", a, b, n)
	}
	m.steadyAt(at.Add(5 * time.Minute))
	if a := c.count("container_cpu_cfs_throttled_periods_total"); a != 2 {
		t.Fatalf("asked %d throttling questions over two looks", a)
	}
}

// An anomaly an earlier release rated medium is rated again at the next
// look that finds it, with nothing harmed low (MX-60): what was deployed
// drops at once.
func TestAnOpenAnomalyIsRatedAgainAtTheNextLookMX60(t *testing.T) {
	ctx := context.Background()
	at := t0.Add(time.Hour)
	m := newM3(t, at, map[string]time.Time{"leak-after-rollout": t0}, nil)
	old, _, err := m.store.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning", Object: leakEngine, Finding: shift,
		Began: at.Add(-5 * time.Minute), Seen: at.Add(-5 * time.Minute), Looks: 1, Risk: Risk{RiskMedium, "It moved by at least its usual level, and has no usual range to compare with yet."}})
	if err != nil {
		t.Fatal(err)
	}
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	m.steadyAt(at)
	a, _, _ := m.store.Anomaly(ctx, old.ID)
	if a.Risk.Level != RiskLow || !strings.Contains(a.Risk.Reason, "Nothing was harmed") || a.Looks != 2 {
		t.Fatalf("the open anomaly at the next look: %+v, %d looks", a.Risk, a.Looks)
	}
}

// Wiggins is given what the risk was rated by: the signs of harm on the
// object as the packet is made, the leak's stage, what the other metric
// did and how many replicas show it; its second opinion, Claude Haiku, the
// same packet (MX-67).
func TestWigginsIsGivenTheHarmMX67(t *testing.T) {
	w := newTriage(t, nil)
	second := jobs.SecondOpinion{Provider: "anthropic", Model: "claude-haiku-5-5"}
	if _, err := w.jobs.Update(context.Background(), jobs.KindAnomalyTriage, jobs.Change{Second: &second}, ada); err != nil {
		t.Fatal(err)
	}
	f := shift
	f.Kind = stats.FindingLeak
	f.Leak = &stats.Leak{Stage: stats.LeakClimbing, ClimbFor: 14 * time.Hour, Pods: 1, PodsOf: 3}
	f.Together = &stats.Together{Other: "vCPU", Change: 0.02}
	f.Peers = &stats.Peers{Of: 3, Showing: 1, Words: "1 of 3 replicas"}
	was := shift
	shift = f
	defer func() { shift = was }()
	a := w.confirm(t0.Add(time.Hour))
	calls := w.runner.asked()
	if len(calls) != 2 || calls[1].Model != "claude-haiku-5-5" || calls[1].Task != calls[0].Task {
		t.Fatalf("Wiggins and its second opinion were not asked the same: %+v", calls)
	}
	got := quoted(calls[0].Task, "anomaly")
	for _, want := range []string{
		"found by: leak (a leak)",
		"risk, rated with no AI: medium. It leaks: its floor has climbed for 14 hours, 12 hours or longer. An alert is open on it: pod alert on query-engine-7c8b5-m9q4z, failed: OOMKilled.",
		"signs of harm on it now: An alert is open on it: pod alert on query-engine-7c8b5-m9q4z, failed: OOMKilled.",
		"leak: stage climbing; its floor climbed for 14 hours, on 1 of 3 pods; its pods' vCPU did not follow it",
		"its other metric: vCPU rose by 2% over the same span: the two did not move together",
		"replicas showing it: 1 of 3",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the packet does not say %q:\n%s", want, got)
		}
	}
	if !strings.Contains(calls[0].Task, "judged by what it harmed: with no sign of harm it is watch or dismiss, not case") {
		t.Errorf("the task does not say to judge by harm:\n%s", calls[0].Task)
	}
	if a.Risk.Level != RiskMedium {
		t.Fatalf("the anomaly: %+v", a.Risk)
	}
}
