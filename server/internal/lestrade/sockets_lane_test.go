package lestrade

import (
	"context"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- A workload's sockets and open files on the steady lane (MX-80; the
// owner, December 21, 2026) ---
//
// The workloads of orders on the simulated Prometheus, as in the lane's
// tests of memory, with their pods' sockets and open files.

// counted is a count of base, rising perHour from start up to top (0 for
// none), a few more for a minute in every ten.
func counted(base, perHour float64, start time.Time, top float64) func(time.Time) float64 {
	return func(t time.Time) float64 {
		v := base
		if t.After(start) {
			v += perHour * t.Sub(start).Hours()
		}
		if top > 0 && v > top {
			v = top
		}
		if t.Minute()%10 == 5 {
			v += 5
		}
		return math.Round(v)
	}
}

// own is a series of a pod of orders: cAdvisor's, labelled by its
// container, or (container "") its application's own.
func (o *orders) own(metric, pod, container string, f func(time.Time) float64, extra ...string) {
	ls := map[string]string{"__name__": metric, "namespace": "orders", "pod": pod, "job": "kubelet"}
	if container != "" {
		ls["container"] = container
	} else {
		ls["job"] = "app"
	}
	for i := 0; i+1 < len(extra); i += 2 {
		ls[extra[i]] = extra[i+1]
	}
	o.gauge(ls, f)
}

// sockets gives a pod of orders, steady in memory and vCPU, its sockets.
func (o *orders) sockets(workload, pod string, f func(time.Time) float64) {
	o.pod(workload, pod, steadyMemory(laneGiB), busy(0.2), 0)
	o.own("container_sockets", pod, "app", f)
}

func TestASocketLeakOnOneOfThreeReplicasIsRaisedOnTheLaneMX80(t *testing.T) {
	climb := counted(400, 10, precisionAt.Add(-10*time.Hour), 0)
	o := newOrders()
	o.sockets("engine", "engine-5f7c9-a1b2c", counted(400, 0, precisionAt, 0))
	o.sockets("engine", "engine-5f7c9-d3e4f", counted(400, 0, precisionAt, 0))
	o.sockets("engine", "engine-5f7c9-g5h6i", climb)
	// All three of search's climb: its load.
	for _, pod := range []string{"search-5f7c9-a1b2c", "search-5f7c9-d3e4f", "search-5f7c9-g5h6i"} {
		o.sockets("search", pod, climb)
	}
	// 800 sockets, flat all along: no leak.
	o.sockets("idle", "idle-5f7c9-a1b2c", counted(800, 0, precisionAt, 0))
	found := o.look(t, time.Time{})
	a, ok := found["engine workload.sockets"]
	if !ok {
		t.Fatalf("no leak of sockets on engine: %+v", found)
	}
	f := a.Finding
	if f.Kind != stats.FindingLeak || f.Leak == nil || f.Leak.Stage != stats.LeakClimbing || f.Leak.Pods != 1 || f.Leak.PodsOf != 3 || f.Leak.FollowsVCPU {
		t.Fatalf("engine: %s %+v | %s", f.Kind, f.Leak, f.Basis)
	}
	if f.Metric != "container_sockets" || !strings.Contains(f.Detail, "sockets an hour") || !strings.Contains(f.Basis, "vCPU moved") {
		t.Errorf("its words: %s | %s | %s", f.Metric, f.Detail, f.Basis)
	}
	if a.Risk.Level != RiskLow {
		t.Errorf("a leak climbing 10 hours rated %s: %s", a.Risk.Level, a.Risk.Reason)
	}
	t.Logf("%s | %s | %s", a.Sentence, f.Detail, a.Risk.Reason)
	for k, a := range found {
		if k != "engine workload.sockets" {
			t.Errorf("%s: %s | %s", k, a.Finding.Kind, a.Finding.Basis)
		}
	}
}

// The restarts are read once a look for the leak tests of memory, threads,
// sockets and open files, not once for each.
func TestTheRestartsAreReadOnceALook(t *testing.T) {
	o := newOrders()
	o.sockets("engine", "engine-5f7c9-a1b2c", counted(400, 0, precisionAt, 0))
	o.own("container_threads", "engine-5f7c9-a1b2c", "app", counted(40, 0, precisionAt, 0))
	o.own("container_file_descriptors", "engine-5f7c9-a1b2c", "app", counted(300, 0, precisionAt, 0))
	var mu sync.Mutex
	asked := map[string]int{}
	o.note = func(q string, r metrics.Range) {
		if strings.Contains(q, "kube_pod_container_status_restarts_total") {
			mu.Lock()
			defer mu.Unlock()
			asked[q+" over "+r.End.Sub(r.Start).String()+" to "+r.End.String()]++
		}
	}
	o.look(t, time.Time{})
	if len(asked) == 0 {
		t.Fatal("the restarts were not read")
	}
	for q, n := range asked {
		if n > 1 {
			t.Errorf("asked %d times: %s", n, q)
		}
	}
}

func TestSocketsThatClimbWithTheirVCPUAreNoLeakOnTheLaneMX80(t *testing.T) {
	start := precisionAt.Add(-10 * time.Hour)
	rising := func(t time.Time) float64 {
		v := 0.2
		if t.After(start) {
			v += 0.04 * t.Sub(start).Hours()
		}
		return busy(v)(t)
	}
	o := newOrders()
	o.pod("checkout", "checkout-5f7c9-a1b2c", steadyMemory(laneGiB), rising, 0)
	o.own("container_sockets", "checkout-5f7c9-a1b2c", "app", counted(400, 10, start, 0))
	o.sockets("billing", "billing-5f7c9-a1b2c", counted(400, 10, start, 0))
	found := o.look(t, time.Time{})
	if a, ok := found["checkout workload.sockets"]; ok {
		t.Errorf("checkout, its vCPU climbing with its sockets: %s | %s", a.Finding.Kind, a.Finding.Basis)
	}
	if a, ok := found["billing workload.sockets"]; !ok || a.Finding.Kind != stats.FindingLeak || a.Finding.Leak.FollowsVCPU {
		t.Fatalf("billing, its vCPU steady: %+v", found)
	}
}

// Open files read from the application's process_open_fds where cAdvisor
// publishes none: from 200, 80 more an hour from 12 hours ago, to 1,000
// under process_max_fds' 1,024, where they stay: at their ceiling, high.
// A pod whose cAdvisor's open files are steady is read from those, and
// its application's climbing count is not raised.
func TestOpenFilesAtTheirLimitAreAtCeilingOnTheLaneMX80(t *testing.T) {
	o := newOrders()
	o.pod("cache", "cache-5f7c9-a1b2c", steadyMemory(laneGiB), busy(0.2), 0)
	o.own("process_open_fds", "cache-5f7c9-a1b2c", "", counted(200, 80, precisionAt.Add(-12*time.Hour), 1000))
	o.own("process_max_fds", "cache-5f7c9-a1b2c", "", func(time.Time) float64 { return 1024 })
	o.pod("proxy", "proxy-5f7c9-a1b2c", steadyMemory(laneGiB), busy(0.2), 0)
	o.own("container_file_descriptors", "proxy-5f7c9-a1b2c", "app", counted(300, 0, precisionAt, 0))
	o.own("container_ulimits_soft", "proxy-5f7c9-a1b2c", "app", func(time.Time) float64 { return 1024 }, "ulimit", "max_open_files")
	o.own("process_open_fds", "proxy-5f7c9-a1b2c", "", counted(200, 80, precisionAt.Add(-12*time.Hour), 1000))
	found := o.look(t, time.Time{})
	a, ok := found["cache workload.open-files"]
	if !ok || a.Finding.Kind != stats.FindingLeak || a.Finding.Leak.Stage != stats.LeakAtCeiling || math.Abs(a.Finding.Leak.Ceiling-1000) > 10 {
		t.Fatalf("cache: %+v", found)
	}
	if lim := a.Finding.Limit; lim == nil || lim.Value != 1024 || !strings.Contains(a.Finding.Detail, "at the limit of open files (ulimit -n)") {
		t.Errorf("its limit: %+v | %s", lim, a.Finding.Detail)
	}
	if a.Risk.Level != RiskHigh || !strings.Contains(a.Risk.Reason, "It leaks: it climbed to a ceiling and stays there.") {
		t.Errorf("rated %s: %s", a.Risk.Level, a.Risk.Reason)
	}
	t.Logf("%s | %s | %s", a.Sentence, a.Finding.Detail, a.Risk.Reason)
	if p, ok := found["proxy workload.open-files"]; ok {
		t.Errorf("proxy, read from its application's open files: %s | %s", p.Finding.Kind, p.Finding.Basis)
	}
}

// With application metrics hidden from AI, what is sent about an anomaly on
// open files, which may be the application's process_open_fds, has none of
// its figures; one on sockets, cAdvisor's, has them.
func TestOpenFilesGoToWigginsWithoutTheirFiguresWhereHidden(t *testing.T) {
	ctx := context.Background()
	for _, hide := range []bool{false, true} {
		m := newM3(t, t0, nil, func(o *Options) { o.HideAppMetrics = func(context.Context) bool { return hide } })
		of := func(check, metric string) *Anomaly {
			return &Anomaly{ID: "x", Cluster: "c1", Check: check, Object: leakEngine, Sentence: "It holds 971.", Risk: Risk{RiskHigh, "Up to 971."},
				Finding: stats.Finding{Kind: stats.FindingLeak, Check: check, Metric: metric, Query: metric, Value: 971, Baseline: 400, Detail: "to 971", Basis: "from 400 to 971",
					Leak: &stats.Leak{Stage: stats.LeakClimbing, ClimbFor: 10 * time.Hour, Pods: 1, PodsOf: 3}}}
		}
		files, sockets := of("workload.open-files", "container_file_descriptors"), of("workload.sockets", "container_sockets")
		for _, a := range []*Anomaly{files, sockets} {
			want := !hide || a == sockets
			for what, text := range map[string]string{"packet": m.w.packet(ctx, a).text, "message": m.w.messageOf(ctx, a)} {
				if strings.Contains(text, "971") != want || !strings.Contains(text, "engine") && what == "packet" {
					t.Errorf("hidden %v, %s's %s:\n%s", hide, a.Check, what, text)
				}
			}
			if c := m.w.chartPart(ctx, a, t0.Add(-time.Hour), t0); strings.HasPrefix(c.unread, "Not given") == want {
				t.Errorf("hidden %v, %s's chart: %+v", hide, a.Check, c)
			}
		}
	}
}

// Wiggins is told what a finding on sockets or open files counts, and a
// load that moved them with vCPU names them (MX-80).
func TestSocketsAndOpenFilesAreNamedInThePacketAndTheRiskMX80(t *testing.T) {
	m := newM3(t, t0, nil, nil)
	for _, c := range []struct{ check, metric, unit, own string }{
		{"workload.sockets", "container_sockets", "sockets", "Its sockets"},
		{"workload.open-files", "container_file_descriptors", "open files", "Its open files"},
	} {
		f := stats.Finding{Kind: stats.FindingLeak, Check: c.check, Metric: c.metric, Value: 500, Baseline: 400,
			Leak: &stats.Leak{Stage: stats.LeakClimbing, ClimbFor: 10 * time.Hour, Pods: 1, PodsOf: 3}}
		a := Anomaly{Cluster: "c1", Check: c.check, Object: leakEngine, Finding: f}
		got := m.w.anomalyPart(context.Background(), &a, Harm{Read: true})
		if !strings.Contains(got, "value now: 500 "+c.unit+"; usual level: 400 "+c.unit+"\n") || !strings.Contains(got, "leak: stage climbing") {
			t.Errorf("%s's packet:\n%s", c.check, got)
		}
		load := farAbove
		load.Check, load.Metric = c.check, c.metric
		load.Together = &stats.Together{Other: "vCPU", Change: 0.3, Same: true}
		checkRisks(t, []riskCase{{c.check + " with its vCPU", load, matureProfile, Harm{Read: true}, stats.Thresholds{}, RiskLow, c.own + " and vCPU rose together: most likely its load."}})
	}
}
