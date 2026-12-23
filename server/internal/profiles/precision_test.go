package profiles

import (
	"slices"
	"testing"

	"github.com/ucesys/221b/server/internal/stats"
)

// A workload's memory and threads are judged by the leak test in place of
// rising-floor and flat-top (MX-63), its sockets and open files by it too
// (MX-80), and a claim's space by its fill rate toward its capacity alone
// (MX-65).
func TestTheCatalogueJudgesLeaksAndVolumesByTheirRulesMX63MX65(t *testing.T) {
	for _, key := range []string{"workload.memory-floor", "workload.threads", "workload.sockets", "workload.open-files"} {
		it, _ := ItemOf(key)
		if !it.Runs(stats.FindingLeak) || it.Runs(stats.FindingRisingFloor) || it.Runs(stats.FindingFlatTop) {
			t.Errorf("%s runs %v", key, it.Tests)
		}
		if it.Tests[0] != stats.FindingLeak {
			t.Errorf("%s: the leak test is not its first: %v", key, it.Tests)
		}
	}
	it, _ := ItemOf("workload.memory-floor")
	for _, kept := range []string{stats.FindingNotComingBack, stats.FindingLevelShift, stats.FindingTrendToLimit} {
		if !it.Runs(kept) {
			t.Errorf("workload.memory-floor no longer runs %s: %v", kept, it.Tests)
		}
	}
	if it, _ := ItemOf("volume.space"); !slices.Equal(it.Tests, []string{stats.FindingTrendToLimit}) {
		t.Errorf("volume.space runs %v", it.Tests)
	}
}
