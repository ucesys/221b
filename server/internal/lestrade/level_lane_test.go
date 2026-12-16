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
	gib := float64(1 << 30)
	at := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)
	from := at.Add(-30 * time.Hour)
	m := newM3(t, at.Add(-55*time.Minute), nil, func(o *Options) {
		o.ObservationCases, o.Evidence, o.Verdicts, o.Notifier = nil, nil, nil, nil
		o.Tests, o.Classify, o.Cycle = stats.Tests, stats.Classify, stats.Cycle
		p, q := simStore(t, o.Now, nil)
		var gens []promsim.Generated
		pod := func(workload, name string, start, end time.Time, level func(t time.Time) float64) {
			alive := func(t time.Time) bool { return !t.Before(start) && (end.IsZero() || t.Before(end)) }
			gens = append(gens,
				promsim.Generated{Labels: map[string]string{"__name__": "container_memory_working_set_bytes", "namespace": "reports", "pod": name,
					"container": "api", "job": "kubelet"}, From: start, Step: 30 * time.Second,
					Value: func(t time.Time) (float64, bool) { return level(t), alive(t) }},
				promsim.Generated{Labels: map[string]string{"__name__": "kube_pod_info", "namespace": "reports", "pod": name, "created_by_kind": "ReplicaSet",
					"created_by_name": workload + "-5f7c9", "node": "worker-001", "job": "kube-state-metrics"}, From: start, Step: 30 * time.Second,
					Value: func(t time.Time) (float64, bool) { return 1, alive(t) }})
		}
		// The usual: 2 GiB, 2.6 GiB from the half hour for 10 minutes.
		usual := func(base float64) func(t time.Time) float64 {
			return func(t time.Time) float64 {
				if t.Minute() >= 30 && t.Minute() < 40 {
					return base + 0.6*gib
				}
				return base
			}
		}
		// A new pod reads 0.5 GiB for its first cold, then settles at base.
		young := func(start time.Time, cold time.Duration, base float64) func(t time.Time) float64 {
			return func(t time.Time) float64 {
				if t.Before(start.Add(cold)) {
					return 0.5 * gib
				}
				return usual(base)(t)
			}
		}
		swap := at.Add(-15 * time.Minute)
		pod("cold-api", "cold-api-5f7c9-a1b2c", from, swap.Add(-time.Minute), usual(2*gib))
		pod("cold-api", "cold-api-5f7c9-d3e4f", swap, time.Time{}, young(swap, time.Hour, 2*gib))
		swap = at.Add(-50 * time.Minute)
		pod("inside-api", "inside-api-5f7c9-a1b2c", from, swap.Add(-time.Minute), usual(2*gib))
		pod("inside-api", "inside-api-5f7c9-d3e4f", swap, time.Time{}, young(swap, 5*time.Minute, 2.3*gib))
		pod("outside-api", "outside-api-5f7c9-a1b2c", from, swap.Add(-time.Minute), usual(2*gib))
		pod("outside-api", "outside-api-5f7c9-d3e4f", swap, time.Time{}, young(swap, 5*time.Minute, 3*gib))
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
