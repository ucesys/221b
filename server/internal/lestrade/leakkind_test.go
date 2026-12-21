package lestrade

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/stats"
)

// An open anomaly a later look finds to be a leak becomes the leak, begun
// as first found: its risk, stage and words then speak of one finding. A
// leak a later look finds as another finding stays the leak (MX-63).
func TestAnOpenAnomalyALaterLookFindsALeakBecomesTheLeakMX63(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			ctx := context.Background()
			f := floorFinding(t0)
			f.Kind = stats.FindingLevelShift
			a, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning",
				Sentence: "engine-executor: memory moved.", Object: engine(), Finding: f, Began: t0, Seen: t0, Looks: 1})
			if err != nil {
				t.Fatal(err)
			}
			later := f
			later.Kind = stats.FindingLeak
			later.Onset = t0.Add(-3 * time.Hour)
			later.Leak = &stats.Leak{Stage: stats.LeakAtCeiling, ClimbFor: 9 * time.Hour, Ceiling: 8e9, Pods: 1, PodsOf: 3}
			if err := s.SawAnomaly(ctx, a.ID, t0.Add(5*time.Minute), 2, later, ""); err != nil {
				t.Fatal(err)
			}
			got, _, _ := s.Anomaly(ctx, a.ID)
			if got.Finding.Kind != stats.FindingLeak || got.Finding.Leak == nil || !got.Finding.Onset.Equal(f.Onset) || !got.Began.Equal(t0) {
				t.Fatalf("a level shift found later as a leak: %s, %+v, onset %s, began %s", got.Finding.Kind, got.Finding.Leak, got.Finding.Onset, got.Began)
			}
			shifted := later
			shifted.Kind, shifted.Leak = stats.FindingLevelShift, nil
			if err := s.SawAnomaly(ctx, a.ID, t0.Add(10*time.Minute), 3, shifted, ""); err != nil {
				t.Fatal(err)
			}
			if got, _, _ = s.Anomaly(ctx, a.ID); got.Finding.Kind != stats.FindingLeak {
				t.Fatalf("a leak found later as a level shift: %s", got.Finding.Kind)
			}
		})
	}
}
