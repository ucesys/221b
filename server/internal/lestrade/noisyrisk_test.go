package lestrade

import (
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/stats"
)

// The risk judges a noisy profile's range as the tests do, widened (MX-65):
// a value the tests take for inside it is not called outside it.
func TestTheRiskJudgesANoisyProfileByItsWidenedRangeMX65(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	p := &stats.Profile{Kind: stats.ProfileNoisy, Low: 10, High: 20, Median: 15, MAD: 1}
	lo, hi, widened := stats.UsualRange(*p)
	if !widened || hi <= 22 || lo >= 10 {
		t.Fatalf("the widened range: %v to %v (%v)", lo, hi, widened)
	}
	r := RateRisk(stats.Finding{Kind: stats.FindingLevelShift, Value: 22, Baseline: 15}, p, Harm{}, stats.Thresholds{}, now)
	if !strings.Contains(r.Reason, "Inside its usual range") {
		t.Fatalf("22, inside the widened 10 to 20, rated as %s: %q", r.Level, r.Reason)
	}
	r = RateRisk(stats.Finding{Kind: stats.FindingLevelShift, Value: hi + 5, Baseline: 15}, p, Harm{}, stats.Thresholds{}, now)
	if !strings.Contains(r.Reason, "Above its usual range") {
		t.Fatalf("above the widened range, rated as %s: %q", r.Level, r.Reason)
	}
}
