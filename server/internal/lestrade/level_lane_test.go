package lestrade

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// A replaced pod on the steady lane, with the statistics' own tests and a
// profile from a nightly pass before it (the owner, December 16, 2026).
// Three one-replica Deployments of reports work at 2 GiB, 2.6 GiB for 10
// minutes from each half hour, for a day and more; each pod was then
// replaced, and the new one read 0.5 GiB at first:
//   - cold-api's new pod started 15 minutes ago and still reads 0.5 GiB;
//   - inside-api's started 50 minutes ago, and after 5 minutes settled at
//     2.3 GiB, inside its usual range of 2 to 2.6 GiB;
//   - outside-api's started 50 minutes ago, and after 5 minutes settled at
//     3 GiB, above it.
//
// Only outside-api's is a level shift, from where it settled past its
// first 15 minutes. The lane passes each pod's series as the peers, so
// the statistics know when a pod started from its series' first point.
func TestAReplacedPodsLevelOnTheSteadyLane(t *testing.T) {
	at := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)
	found := replacedOnTheLane(t, at, at.Add(-55*time.Minute), func(r replacements) {
		swap := at.Add(-15 * time.Minute)
		r.pod("cold-api", "cold-api-5f7c9-a1b2c", r.from, swap.Add(-time.Minute), r.usual(2*laneGiB))
		r.pod("cold-api", "cold-api-5f7c9-d3e4f", swap, time.Time{}, r.young(swap, time.Hour, 2*laneGiB))
		swap = at.Add(-50 * time.Minute)
		r.pod("inside-api", "inside-api-5f7c9-a1b2c", r.from, swap.Add(-time.Minute), r.usual(2*laneGiB))
		r.pod("inside-api", "inside-api-5f7c9-d3e4f", swap, time.Time{}, r.young(swap, 5*time.Minute, 2.3*laneGiB))
		r.pod("outside-api", "outside-api-5f7c9-a1b2c", r.from, swap.Add(-time.Minute), r.usual(2*laneGiB))
		r.pod("outside-api", "outside-api-5f7c9-d3e4f", swap, time.Time{}, r.young(swap, 5*time.Minute, 3*laneGiB))
	})
	for _, name := range []string{"cold-api", "inside-api"} {
		if a, ok := found[name]; ok {
			t.Errorf("%s: %s (%s) | %s", name, a.Finding.Kind, a.Finding.Profile, a.Finding.Basis)
		}
	}
	a, ok := found["outside-api"]
	if !ok {
		t.Fatalf("no level shift on outside-api: %+v", found)
	}
	if a.Finding.Kind != stats.FindingLevelShift || a.Finding.Profile != stats.ProfileOscillating || !a.Finding.Onset.Equal(at.Add(-30*time.Minute)) {
		t.Fatalf("outside-api: %s (%s) from %v | %s", a.Finding.Kind, a.Finding.Profile, a.Finding.Onset, a.Finding.Basis)
	}
	t.Logf("outside-api: %s | %s", a.Finding.Detail, a.Finding.Basis)
}

// Not coming back on the steady lane: two hours after their pods were
// replaced, inside-api's settled at 2.3 GiB, above its median ever since
// and inside its usual range of 2 to 2.6 GiB, and outside-api's at 3 GiB,
// above it. Only outside-api's has not come back (the owner, December 16,
// 2026: "metrics still need to fit the regular range").
func TestAReplacedPodInsideItsRangeIsComingBackOnTheSteadyLane(t *testing.T) {
	at := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)
	found := replacedOnTheLane(t, at, at.Add(-2*time.Hour-5*time.Minute), func(r replacements) {
		swap := at.Add(-2 * time.Hour)
		r.pod("inside-api", "inside-api-5f7c9-a1b2c", r.from, swap.Add(-time.Minute), r.usual(2*laneGiB))
		r.pod("inside-api", "inside-api-5f7c9-d3e4f", swap, time.Time{}, r.young(swap, 5*time.Minute, 2.3*laneGiB))
		r.pod("outside-api", "outside-api-5f7c9-a1b2c", r.from, swap.Add(-time.Minute), r.usual(2*laneGiB))
		r.pod("outside-api", "outside-api-5f7c9-d3e4f", swap, time.Time{}, r.young(swap, 5*time.Minute, 3*laneGiB))
	})
	if a, ok := found["inside-api"]; ok {
		t.Errorf("inside-api: %s (%s) | %s", a.Finding.Kind, a.Finding.Profile, a.Finding.Basis)
	}
	a, ok := found["outside-api"]
	if !ok || a.Finding.Kind != stats.FindingNotComingBack {
		t.Fatalf("outside-api: %+v", found)
	}
	t.Logf("outside-api: %s | %s", a.Finding.Detail, a.Finding.Basis)
}

const laneGiB = float64(1 << 30)

// replacements build the pods of reports' one-replica Deployments on the
// simulated store, from a day and more before the look.
type replacements struct {
	from time.Time
	pod  func(workload, name string, start, end time.Time, level func(t time.Time) float64)
}

// usual is base, and 0.6 GiB more from each half hour for 10 minutes.
func (replacements) usual(base float64) func(t time.Time) float64 {
	return func(t time.Time) float64 {
		if t.Minute() >= 30 && t.Minute() < 40 {
			return base + 0.6*laneGiB
		}
		return base
	}
}

// young reads 0.5 GiB for its first cold, then settles about base.
func (r replacements) young(start time.Time, cold time.Duration, base float64) func(t time.Time) float64 {
	return func(t time.Time) float64 {
		if t.Before(start.Add(cold)) {
			return 0.5 * laneGiB
		}
		return r.usual(base)(t)
	}
}

// replacedOnTheLane runs the nightly pass at passAt and a steady look at
// at, with the statistics' own tests, over the pods add makes, and returns
// the anomalies raised in reports by object.
func replacedOnTheLane(t *testing.T, at, passAt time.Time, add func(r replacements)) map[string]Anomaly {
	t.Helper()
	m := newM3(t, passAt, nil, func(o *Options) {
		o.ObservationCases, o.Evidence, o.Verdicts, o.Notifier = nil, nil, nil, nil
		o.Tests, o.Classify, o.Cycle = stats.Tests, stats.Classify, stats.Cycle
		p, q := simStore(t, o.Now, nil)
		var gens []promsim.Generated
		r := replacements{from: at.Add(-30 * time.Hour)}
		r.pod = func(workload, name string, start, end time.Time, level func(t time.Time) float64) {
			alive := func(t time.Time) bool { return !t.Before(start) && (end.IsZero() || t.Before(end)) }
			gens = append(gens,
				promsim.Generated{Labels: map[string]string{"__name__": "container_memory_working_set_bytes", "namespace": "reports", "pod": name,
					"container": "api", "job": "kubelet"}, From: start, Step: 30 * time.Second,
					Value: func(t time.Time) (float64, bool) { return level(t), alive(t) }},
				promsim.Generated{Labels: map[string]string{"__name__": "kube_pod_info", "namespace": "reports", "pod": name, "created_by_kind": "ReplicaSet",
					"created_by_name": workload + "-5f7c9", "node": "worker-001", "job": "kube-state-metrics"}, From: start, Step: 30 * time.Second,
					Value: func(t time.Time) (float64, bool) { return 1, alive(t) }})
		}
		add(r)
		p.AddGenerated("replaced", gens, nil)
		o.Querier = func(context.Context, string) (firetest.Querier, time.Duration, error) {
			return q, 30 * time.Second, nil
		}
	})
	// The nightly pass ran before the pods were replaced.
	m.w.RunPass(context.Background(), Cluster{ID: "c1"})
	m.steadyAt(at.Add(20 * time.Second))
	found := map[string]Anomaly{}
	for _, a := range m.anomalies(AlertKindAnomaly) {
		if a.Object.Namespace == "reports" {
			found[a.Object.Name] = a
		}
	}
	return found
}
