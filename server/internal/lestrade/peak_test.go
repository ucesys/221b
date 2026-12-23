package lestrade

import (
	"context"
	"testing"
)

// Both stores keep an anomaly's highest risk beside its last since step
// 0084: raised medium, rated high, then low by a person's mark, it stays
// high at its peak (MX-70).
func TestAnAnomalysHighestRiskIsKeptMX70(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			ctx := context.Background()
			a, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning",
				Sentence: "engine-executor: memory climbing.", Object: engine(), Finding: floorFinding(t0), Began: t0, Seen: t0, Looks: 1,
				Risk: Risk{RiskMedium, "It leaks."}})
			if err != nil {
				t.Fatal(err)
			}
			if got, _, _ := s.Anomaly(ctx, a.ID); got.PeakRisk != RiskMedium {
				t.Fatalf("raised medium: peak %q", got.PeakRisk)
			}
			for _, step := range []struct {
				r    Risk
				peak string
			}{
				{Risk{RiskHigh, "At its limit."}, RiskHigh},
				{Risk{RiskLow, "Expected for this workload."}, RiskHigh},
				{Risk{RiskMedium, "It leaks."}, RiskHigh},
			} {
				if err := s.SetAnomalyRisk(ctx, a.ID, step.r); err != nil {
					t.Fatal(err)
				}
				got, _, _ := s.Anomaly(ctx, a.ID)
				if got.Risk != step.r || got.PeakRisk != step.peak {
					t.Fatalf("rated %s: risk %+v, peak %q, want peak %q", step.r.Level, got.Risk, got.PeakRisk, step.peak)
				}
			}
		})
	}
}
