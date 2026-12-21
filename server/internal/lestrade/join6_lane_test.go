package lestrade

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The parts joined on the lane (MX-60 to MX-65; the owner, December
// 21, 2026): what the statistics find is rated by what it harmed ---

// A load surge, vCPU and memory rising together on all three pods, is
// found and rated low as its load; a leak climbing for less than
// LeakMediumAfter is low, one at its limit or across a restart high.
func TestTheLaneRatesWhatItFindsByHarmMX60(t *testing.T) {
	a, ok := movesWorld(t)["search workload.cpu"]
	if !ok {
		t.Fatal("no level shift on search")
	}
	if a.Risk.Level != RiskLow || !strings.Contains(a.Risk.Reason, "load") {
		t.Fatalf("search's load surge rated %s: %q", a.Risk.Level, a.Risk.Reason)
	}

	o := newOrders()
	o.pod("engine", "engine-5f7c9-a1b2c", steadyMemory(laneGiB), busy(0.2), 0)
	o.pod("engine", "engine-5f7c9-d3e4f", steadyMemory(laneGiB), busy(0.2), 0)
	o.pod("engine", "engine-5f7c9-g5h6i", working(laneGiB, 0.1*laneGiB, precisionAt.Add(-10*time.Hour), 0), busy(0.2), 0)
	o.pod("cache", "cache-5f7c9-a1b2c", working(laneGiB, 0.1*laneGiB, precisionAt.Add(-12*time.Hour), 1.95*laneGiB), busy(0.2), 2*laneGiB)
	found := o.look(t, time.Time{})
	if e, ok := found["engine workload.memory-floor"]; !ok || e.Finding.Kind != stats.FindingLeak || e.Risk.Level != RiskLow {
		t.Fatalf("engine's leak climbing 10 hours: %+v", e.Risk)
	}
	if c, ok := found["cache workload.memory-floor"]; !ok || c.Finding.Leak == nil || c.Finding.Leak.Stage != stats.LeakAtCeiling || c.Risk.Level != RiskHigh {
		t.Fatalf("cache's leak at its limit: %+v %+v", c.Finding.Leak, c.Risk)
	}
}

// A leak that reached its ceiling stays open while it stays there, after
// its climb has left the lane's window, and ends once its pod falls back.
func TestALeakAtItsCeilingStaysOpenWhileItStaysThereMX63(t *testing.T) {
	at := precisionAt
	start := at.Add(-56 * time.Hour) // a climb of 8 hours, then flat
	drop := at.Add(-20 * time.Hour)  // its pod restarted, back to the others'
	leaky := func(t time.Time) float64 {
		if !t.Before(drop) {
			return steadyMemory(laneGiB)(t)
		}
		return working(laneGiB, 0.1*laneGiB, start, 1.8*laneGiB)(t)
	}
	o := &orders{from: at.Add(-60 * time.Hour), at: at}
	o.pod("engine", "engine-5f7c9-a1b2c", steadyMemory(laneGiB), busy(0.2), 0)
	o.pod("engine", "engine-5f7c9-d3e4f", steadyMemory(laneGiB), busy(0.2), 0)
	o.pod("engine", "engine-5f7c9-g5h6i", leaky, busy(0.2), 0)
	m := newM3(t, start, nil, func(opt *Options) {
		opt.ObservationCases, opt.Evidence, opt.Verdicts, opt.Notifier = nil, nil, nil, nil
		opt.Tests, opt.Classify, opt.Cycle = stats.Tests, stats.Classify, stats.Cycle
		p, q := simStore(t, opt.Now, nil)
		p.AddGenerated("orders", o.gens, nil)
		opt.Querier = func(context.Context, string) (firetest.Querier, time.Duration, error) { return q, precisionStep, nil }
	})
	engine := func() []Anomaly {
		var out []Anomaly
		for _, a := range m.anomalies(AlertKindAnomaly) {
			if a.Object.Name == "engine" && a.Check == "workload.memory-floor" {
				out = append(out, a)
			}
		}
		return out
	}
	m.steadyAt(start.Add(10 * time.Hour)) // flat for 2 hours at 1.8 GiB
	list := engine()
	if len(list) != 1 || list[0].Finding.Leak == nil || list[0].Finding.Leak.Stage != stats.LeakAtCeiling || list[0].Ended != nil {
		t.Fatalf("the leak at its ceiling: %+v", list)
	}
	// 20 hours flat: its climb has left the window; it is still at its ceiling.
	m.steadyAt(start.Add(28 * time.Hour))
	m.steadyAt(start.Add(28*time.Hour + 5*time.Minute))
	if list = engine(); len(list) != 1 || list[0].Ended != nil {
		t.Fatalf("a leak still at its ceiling was ended: %+v", list[0].EndedReason)
	}
	// Its pod restarted and is back with the others: it ends.
	m.steadyAt(drop.Add(30 * time.Minute))
	m.steadyAt(drop.Add(35 * time.Minute))
	if list = engine(); len(list) != 1 || list[0].Ended == nil || list[0].EndedReason != AnomalyReturned {
		t.Fatalf("a leak whose pod fell back is not ended: %+v", list)
	}
}
