package casework

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// jobs#11: "Analyze again" with the case analysis job's agent turned off
// is refused with why, instead of saying the analysis started and then
// failing the run.
func TestAnalyzeAgainWithItsAgentOffIsRefused(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	c, err := w.svc.Create(ctx, NewCase{Title: "Pods crash", Cluster: "prod"}, sam)
	if err != nil {
		t.Fatal(err)
	}
	w.jobOn(t, true)
	w.agents.mu.Lock()
	w.agents.off = true
	w.agents.mu.Unlock()
	_, err = w.svc.Analyze(ctx, c.ID, sam)
	if !errors.Is(err, ErrOff) || !strings.Contains(err.Error(), "which is off") {
		t.Fatalf("analyze again with the agent off: %v", err)
	}
	v := w.get(t, c.ID)
	if v.Analyzing {
		t.Error("the case says it is being analyzed")
	}
	for _, h := range v.History {
		if strings.Contains(h.What, "analyze it again") {
			t.Errorf("the history says the analysis started: %q", h.What)
		}
	}
}
