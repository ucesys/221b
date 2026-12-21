package lestrade

import (
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/stats"
)

// The steady lane's sight of an open anomaly keeps what the look found as
// its sentence: the bug the owner found, a leak raised "at its ceiling"
// that still said so when a later look found it climbing (MX-71).
func TestTheSteadyLaneSaysWhatTheLastLookFoundMX71(t *testing.T) {
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
	ceiling := shift
	ceiling.Detail = "memory at its ceiling of 3.4 GiB after climbing 9 hours"
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", ceiling))
	m.steadyAt(t0.Add(time.Hour))
	list := m.anomalies(AlertKindAnomaly)
	if len(list) != 1 || list[0].Sentence != "query-engine: memory at its ceiling of 3.4 GiB after climbing 9 hours." {
		t.Fatalf("raised: %+v", list)
	}
	climbing := shift
	climbing.Detail = "memory climbing again after a restart"
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", climbing))
	m.steadyAt(t0.Add(time.Hour + 30*time.Second))
	list = m.anomalies(AlertKindAnomaly)
	if len(list) != 1 || list[0].Looks != 2 || list[0].Sentence != "query-engine: memory climbing again after a restart." {
		t.Fatalf("the later look: %d anomalies, %q at %d looks", len(list), list[0].Sentence, list[0].Looks)
	}
}
