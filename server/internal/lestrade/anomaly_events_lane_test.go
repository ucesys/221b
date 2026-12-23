package lestrade

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- One event, one anomaly (MX-64; the owner, December 21, 2026) ---

// vcpuPod is one pod of a Deployment of reports whose vCPU, a counter, is
// at level(t) cores, with a little noise, from start on.
type vcpuPod struct {
	workload, name string
	level          func(t time.Time) float64
}

// vcpuOnTheLane is a watch over the simulated store, with the
// statistics' own tests, whose pods are pods, from 3 days before at.
func vcpuOnTheLane(t *testing.T, at time.Time, pods []vcpuPod, mod func(*Options)) *m3 {
	t.Helper()
	return newM3(t, at, nil, func(o *Options) {
		o.ObservationCases, o.Evidence, o.Verdicts, o.Notifier = nil, nil, nil, nil
		o.Tests, o.Classify, o.Cycle = stats.Tests, stats.Classify, stats.Cycle
		p, q := simStore(t, o.Now, nil)
		from := at.Add(-3 * 24 * time.Hour)
		const step = 30 * time.Second
		var gens []promsim.Generated
		for i, pod := range pods {
			// The counter is the sum of each step's rate, the rate the
			// level with a noise of ±4% that repeats every 7 steps.
			sums := make([]float64, int(6*24*time.Hour/step))
			for k := 1; k < len(sums); k++ {
				at := from.Add(time.Duration(k-1) * step)
				sums[k] = sums[k-1] + pod.level(at)*(1+0.04*math.Sin(float64(k%7)+float64(i)))*step.Seconds()
			}
			gens = append(gens,
				promsim.Generated{Labels: map[string]string{"__name__": "container_cpu_usage_seconds_total", "namespace": "reports", "pod": pod.name,
					"container": "api", "job": "kubelet"}, From: from, Step: step,
					Value: func(t time.Time) (float64, bool) {
						k := int(t.Sub(from) / step)
						if k < 0 || k >= len(sums) {
							return 0, false
						}
						return sums[k], true
					}},
				promsim.Generated{Labels: map[string]string{"__name__": "kube_pod_info", "namespace": "reports", "pod": pod.name, "created_by_kind": "ReplicaSet",
					"created_by_name": pod.workload + "-5f7c9", "node": "worker-001", "job": "kube-state-metrics"}, From: from, Step: step,
					Value: func(time.Time) (float64, bool) { return 1, true }})
		}
		p.AddGenerated("vcpu", gens, nil)
		o.Querier = func(context.Context, string) (firetest.Querier, time.Duration, error) {
			return q, 30 * time.Second, nil
		}
		if mod != nil {
			mod(o)
		}
	})
}

// reportsAnomalies are the anomalies raised on a workload of reports, of
// a check.
func (m *m3) reportsAnomalies(workload, check string) []Anomaly {
	var out []Anomaly
	for _, a := range m.anomalies(AlertKindAnomaly) {
		if a.Object.Namespace == "reports" && a.Object.Name == workload && a.Check == check {
			out = append(out, a)
		}
	}
	return out
}

// A held vCPU level shift is one anomaly (MX-64). Once its start had left
// the steady lane's six hours, it was ended as returned after a few looks
// and raised again at the next with the same onset, for as long as it
// held: many rows for one event.
func TestAHeldVCPULevelShiftIsOneAnomalyMX64(t *testing.T) {
	jump := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	m := vcpuOnTheLane(t, jump.Add(-time.Hour), []vcpuPod{{workload: "batch-api", name: "batch-api-5f7c9-a1b2c", level: func(t time.Time) float64 {
		if t.Before(jump) {
			return 0.003
		}
		return 0.45
	}}}, nil)
	m.w.RunPass(context.Background(), Cluster{ID: "c1"})
	for at := jump; at.Before(jump.Add(24 * time.Hour)); at = at.Add(5 * time.Minute) {
		m.steadyAt(at.Add(20 * time.Second))
	}
	list := m.reportsAnomalies("batch-api", "workload.cpu")
	for _, a := range list {
		t.Logf("%s onset %v began %v ended %v (%s) looks %d: %s", a.Finding.Kind, a.Finding.Onset, a.Began, a.Ended, a.EndedReason, a.Looks, a.Finding.Detail)
	}
	if len(list) != 1 {
		t.Fatalf("one held shift raised %d anomalies", len(list))
	}
}

// ingestScript is the memory of one-pod Deployments of ingest, 2 GiB each,
// one sample a minute from three hours before the zero, for minutes.
func ingestScript(minutes int, workloads ...string) string {
	s := "# One-pod Deployments of ingest whose memory goes on.\nhistory 3h\nmeta container_memory_working_set_bytes gauge Current working set of the container in bytes.\nload 1m\n"
	for _, w := range workloads {
		pod := w + "-5f7d8-qw3rt"
		s += fmt.Sprintf("  container_memory_working_set_bytes{namespace=\"ingest\", pod=%q, container=\"main\", job=\"kubelet\", node=\"w-02\"} 2147483648x%d\n", pod, minutes)
		s += fmt.Sprintf("  kube_pod_info{namespace=\"ingest\", pod=%q, node=\"w-02\", created_by_kind=\"ReplicaSet\", created_by_name=%q, job=\"kube-state-metrics\"} 1x%d\n", pod, w+"-5f7d8", minutes)
	}
	return s
}

// shiftOn fires shift on the workloads named, each with its onset, and
// with fd's figures where it is given.
func shiftOn(onsets map[string]time.Time, fd *stats.Finding) func(stats.Input) *stats.Finding {
	return func(in stats.Input) *stats.Finding {
		at, ok := onsets[in.Object.Name]
		if !ok || in.Check != "workload.memory-floor" {
			return nil
		}
		f := shift
		if fd != nil {
			f = *fd
		}
		f.Onset = at
		return &f
	}
}

// ingestAnomalies are the anomalies on a workload of ingest.
func (m *m3) ingestAnomalies(workload string) []Anomaly {
	var out []Anomaly
	for _, a := range m.anomalies(AlertKindAnomaly) {
		if a.Object.Namespace == "ingest" && a.Object.Name == workload {
			out = append(out, a)
		}
	}
	return out
}

// After an anomaly ends, its object and check raise no new one for the
// hold-off, unless at a higher risk; past it, they do (MX-64).
func TestAnEndedAnomalyHoldsOffANewOneMX64(t *testing.T) {
	near := shift
	near.Limit = &stats.Limit{Value: 4.6e9, Text: "the memory limit"}
	start := func(t *testing.T) *m3 {
		m := newM3(t, t0.Add(10*time.Minute), nil, withScript(t, ingestScript(12*60, "gateway")))
		onset := map[string]time.Time{"gateway": t0}
		m.tests.set(stats.FindingLevelShift, shiftOn(onset, nil))
		m.steadyAt(t0.Add(10 * time.Minute))
		m.tests.set(stats.FindingLevelShift, nil)
		m.steadyAt(t0.Add(15 * time.Minute))
		m.steadyAt(t0.Add(20 * time.Minute))
		if list := m.ingestAnomalies("gateway"); len(list) != 1 || list[0].Ended == nil {
			t.Fatalf("the first anomaly, ended: %+v", list)
		}
		m.tests.set(stats.FindingLevelShift, shiftOn(onset, nil))
		return m
	}
	t.Run("within it", func(t *testing.T) {
		m := start(t)
		for _, at := range []time.Duration{25 * time.Minute, 30 * time.Minute, 6*time.Hour + 15*time.Minute} {
			m.steadyAt(t0.Add(at))
			if list := m.ingestAnomalies("gateway"); len(list) != 1 {
				t.Fatalf("raised again %v after the zero, within the hold-off of %v: %d anomalies", at, stats.DefaultThresholds().HoldOff, len(list))
			}
		}
	})
	t.Run("at a higher risk", func(t *testing.T) {
		m := start(t)
		m.tests.set(stats.FindingLevelShift, shiftOn(map[string]time.Time{"gateway": t0}, &near))
		m.steadyAt(t0.Add(25 * time.Minute))
		list := m.ingestAnomalies("gateway")
		if len(list) != 2 || list[1].Ended != nil || riskRank(list[1].Risk.Level) <= riskRank(list[0].Risk.Level) {
			t.Fatalf("one at a higher risk was held off: %+v", list)
		}
	})
	t.Run("past it", func(t *testing.T) {
		m := start(t)
		m.steadyAt(t0.Add(6*time.Hour + 25*time.Minute))
		if list := m.ingestAnomalies("gateway"); len(list) != 2 || list[1].Ended != nil {
			t.Fatalf("not raised again past the hold-off: %+v", list)
		}
	})
	t.Run("as the option sets it", func(t *testing.T) {
		m := newM3(t, t0.Add(10*time.Minute), nil, func(o *Options) {
			withScript(t, ingestScript(12*60, "gateway"))(o)
			o.Thresholds = func(context.Context) (stats.Thresholds, error) {
				th := stats.DefaultThresholds()
				th.HoldOff = time.Hour
				return th, nil
			}
		})
		onset := map[string]time.Time{"gateway": t0}
		m.tests.set(stats.FindingLevelShift, shiftOn(onset, nil))
		m.steadyAt(t0.Add(10 * time.Minute))
		m.tests.set(stats.FindingLevelShift, nil)
		m.steadyAt(t0.Add(15 * time.Minute))
		m.steadyAt(t0.Add(20 * time.Minute))
		m.tests.set(stats.FindingLevelShift, shiftOn(onset, nil))
		m.steadyAt(t0.Add(70 * time.Minute))
		if list := m.ingestAnomalies("gateway"); len(list) != 1 {
			t.Fatalf("raised again within an hour's hold-off: %+v", list)
		}
		m.steadyAt(t0.Add(85 * time.Minute))
		if list := m.ingestAnomalies("gateway"); len(list) != 2 {
			t.Fatalf("not raised again past an hour's hold-off: %+v", list)
		}
	})
}

// Workloads of one cluster whose same check fired with onsets within 5
// minutes of each other are one cluster event, each keeping the first
// one's ID; one 20 minutes away, or whose onset is only the start of its
// window, is in none; one raised later joins the event, though its others
// ended (MX-64).
func TestAnomaliesWithNearOnsetsAreOneClusterEventMX64(t *testing.T) {
	at := t0.Add(time.Hour)
	m := newM3(t, at, nil, withScript(t, ingestScript(5*60, "gateway", "router", "parser", "indexer", "archiver", "loader", "joiner")))
	together := map[string]time.Time{"gateway": at.Add(-30 * time.Minute), "router": at.Add(-28 * time.Minute), "parser": at.Add(-27 * time.Minute), "indexer": at.Add(-26 * time.Minute)}
	first := map[string]time.Time{"archiver": at.Add(-50 * time.Minute), "loader": at.Add(-steadyWindow)}
	for k, v := range together {
		first[k] = v
	}
	m.tests.set(stats.FindingLevelShift, shiftOn(first, nil))
	m.steadyAt(at)
	events := func() (map[string]string, map[string]string) {
		event, byID := map[string]string{}, map[string]string{}
		for _, a := range m.anomalies(AlertKindAnomaly) {
			event[a.Object.Name], byID[a.ID] = a.Event, a.Object.Name
		}
		return event, byID
	}
	event, byID := events()
	if len(event) != 6 {
		t.Fatalf("anomalies: %+v", event)
	}
	lead := event["gateway"]
	if _, ok := together[byID[lead]]; !ok || event[byID[lead]] != lead {
		t.Fatalf("the event is not the ID of its first, which names itself: %+v", event)
	}
	for name := range together {
		if event[name] != lead {
			t.Errorf("%s is not of the event %q: %q", name, lead, event[name])
		}
	}
	for _, name := range []string{"archiver", "loader"} {
		if event[name] != "" {
			t.Errorf("%s is of an event: %q", name, event[name])
		}
	}
	// The four end; joiner fires with an onset within 5 minutes of theirs.
	m.tests.set(stats.FindingLevelShift, shiftOn(map[string]time.Time{"archiver": at.Add(-50 * time.Minute), "loader": at.Add(-steadyWindow)}, nil))
	m.steadyAt(at.Add(5 * time.Minute))
	m.steadyAt(at.Add(10 * time.Minute))
	m.tests.set(stats.FindingLevelShift, shiftOn(map[string]time.Time{"joiner": at.Add(-25 * time.Minute)}, nil))
	m.steadyAt(at.Add(15 * time.Minute))
	if list := m.ingestAnomalies("joiner"); len(list) != 1 || list[0].Event != lead {
		t.Fatalf("one raised later is not of the event %q: %+v", lead, list)
	}
	if list := m.ingestAnomalies("gateway"); len(list) != 1 || list[0].Ended == nil {
		t.Fatalf("gateway's did not end: %+v", list)
	}
}
