package lestrade

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/jobs"
)

// Wiggins does not dismiss an anomaly rated high (MX-84): in Live its
// dismiss verdict is kept as its suggestion, the anomaly stays in Needs
// attention for a person to decide, and the audit says so. A low or medium
// one it dismisses, as before (TestLiveVerdictsAct).
func TestWigginsDoesNotDismissAHighAnomalyMX84(t *testing.T) {
	w := newTriage(t, nil)
	w.setMode(t, jobs.ModeLive)
	w.runner.answers = []string{`{"verdict": "watch", "reason": "Unusual.", "confidence": "low"}`}
	a := w.confirm(t0.Add(time.Hour))
	ctx := context.Background()
	if err := w.store.SetAnomalyRisk(ctx, a.ID, Risk{Level: RiskHigh, Reason: "It was OOM-killed."}); err != nil {
		t.Fatal(err)
	}
	a, _, _ = w.store.Anomaly(ctx, a.ID)
	if a.PeakRisk != RiskHigh {
		t.Fatalf("its peak: %q", a.PeakRisk)
	}
	said := w.w.act(ctx, &a, &Triage{Mode: jobs.ModeLive, Verdict: VerdictDismiss, Reason: "It moved with the rollout.", Confidence: "high"})
	if !strings.Contains(said, "not dismissed") || !strings.Contains(said, "suggestion") {
		t.Errorf("it says: %q", said)
	}
	got, _, _ := w.store.Anomaly(ctx, a.ID)
	if got.Dismissed != nil {
		t.Fatalf("Wiggins dismissed a high anomaly: %+v", got.Dismissed)
	}
	if !HeldForAPerson(got, w.clock.now()) {
		t.Error("it is not in Needs attention")
	}
	if !strings.Contains(auditOf(w), "waits for a person to decide") {
		t.Errorf("the audit: %s", auditOf(w))
	}
	if SuggestsOnly(Anomaly{Kind: AlertKindAnomaly, PeakRisk: RiskMedium, Risk: Risk{Level: RiskMedium}}) || !SuggestsOnly(Anomaly{Kind: AlertKindAnomaly, PeakRisk: RiskHigh, Risk: Risk{Level: RiskLow}}) {
		t.Error("SuggestsOnly is wrong")
	}
}
