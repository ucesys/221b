package stats

import (
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

func labelled(name, pod string, pts []metrics.Point) metrics.Series {
	return metrics.Series{Labels: map[string]string{"__name__": name, "namespace": "analytics", "pod": pod}, Points: pts}
}

// RankChanges ranks what moved by robust z, the larger of two baselines
// counting, with Pettitt's onset (decision 11).
func TestRankChanges(t *testing.T) {
	r := noise(71)
	step := time.Minute
	start := t0
	split := start.Add(2 * time.Hour)
	level := func(before, after, sd float64) func(i int) float64 {
		return func(i int) float64 {
			if i >= 120+30 {
				return after + r.NormFloat64()*sd
			}
			return before + r.NormFloat64()*sd
		}
	}
	// The latency doubles half an hour into the window; the errors fall;
	// the queue does not move.
	lat := made(start, step, 240, level(0.05, 0.1, 0.002))
	errs := made(start, step, 240, level(20, 2, 1))
	queue := made(start, step, 240, level(10, 10, 1))
	cut := func(pts []metrics.Point, before bool) []metrics.Point {
		if before {
			return until(pts, split.Add(-time.Nanosecond))
		}
		return since(pts, split.Add(-time.Nanosecond))
	}
	window := []metrics.Series{labelled("latency_seconds", "a", cut(lat, false)), labelled("errors", "a", cut(errs, false)), labelled("queue", "a", cut(queue, false)),
		labelled("new_series", "a", cut(queue, false))}
	baseline := []metrics.Series{labelled("latency_seconds", "a", cut(lat, true)), labelled("errors", "a", cut(errs, true)), labelled("queue", "a", cut(queue, true))}
	got := RankChanges(window, baseline, step)
	if len(got) != 2 || got[0].Metric != "latency_seconds" || got[1].Metric != "errors" {
		t.Fatalf("ranked %+v", got)
	}
	c := got[0]
	if c.Direction != Up || !near(c.Before, 0.05, 0.002) || !near(c.After, 0.1, 0.002) || c.Size < 10 || c.Labels["pod"] != "a" || c.Labels["__name__"] != "" {
		t.Errorf("the latency: %+v", c)
	}
	if want := start.Add(150 * time.Minute); c.Onset.Sub(want) > step || want.Sub(c.Onset) > step {
		t.Errorf("its onset %v, want %v", c.Onset, want)
	}
	if got[1].Direction != Down {
		t.Errorf("the errors: %+v", got[1])
	}
	// A second baseline, a week earlier, where the latency was as high: the
	// larger z still counts.
	weekAgo := labelled("latency_seconds", "a", made(start.Add(-7*24*time.Hour), step, 120, func(int) float64 { return 0.1 + r.NormFloat64()*0.002 }))
	again := RankChanges(window[:1], append(baseline[:1:1], weekAgo), step)
	if len(again) != 1 || !near(again[0].Size, c.Size, 1e-9) {
		t.Errorf("with a week's baseline: %+v", again)
	}
}

// ComparePeers finds the odd one out among at least 3 (decision 11).
func TestComparePeers(t *testing.T) {
	var series []metrics.Series
	for i, v := range []float64{1.0, 1.1, 0.9, 1.05, 3.2, 0.95} {
		series = append(series, labelled("container_memory_working_set_bytes", "engine-executor-"+string(rune('0'+i)), made(t0, time.Minute, 30, func(int) float64 { return v * gib })))
	}
	odd := ComparePeers(series, "pod")
	if len(odd) != 1 || odd[0].Name != "engine-executor-4" || odd[0].Direction != Up || odd[0].Z <= OddAbove || !near(odd[0].PeersMedian, 1.025*gib, 0.001*gib) {
		t.Fatalf("odd: %+v", odd)
	}
	if got := ComparePeers(series[:2], "pod"); got != nil {
		t.Errorf("among two: %+v", got)
	}
	// Peers that agree have no odd one; one that is the same to within 1%
	// is not odd even where the others never differ.
	same := []metrics.Series{series[0], series[0], series[0], labelled("m", "x", made(t0, time.Minute, 30, func(int) float64 { return 1.02 * gib }))}
	if got := ComparePeers(same, "pod"); len(got) != 0 {
		t.Errorf("all alike: %+v", got)
	}
}

// Correlate finds what moved with a target, and which moved first
// (decision 11).
func TestCorrelate(t *testing.T) {
	r := noise(81)
	step := 30 * time.Second
	walk := 0.0
	target := made(t0, step, 200, func(int) float64 { walk += r.NormFloat64(); return walk })
	// The other moved three steps before the target, by twice as much.
	leader := make([]metrics.Point, len(target))
	for i := range target {
		j := min(i+3, len(target)-1)
		leader[i] = metrics.Point{T: target[i].T, V: 2 * target[j].V}
	}
	unrelated := made(t0, step, 200, func(int) float64 { walk += r.NormFloat64(); return walk })
	inverse := make([]metrics.Point, len(target))
	for i := range target {
		inverse[i] = metrics.Point{T: target[i].T, V: -target[i].V}
	}
	got := Correlate(labelled("latency_seconds", "a", target),
		[]metrics.Series{labelled("leader", "a", leader), labelled("unrelated", "a", unrelated), labelled("inverse", "a", inverse)}, step, 10)
	if len(got) != 2 {
		t.Fatalf("correlated %+v", got)
	}
	byName := map[string]Correlation{}
	for _, c := range got {
		byName[c.Metric] = c
	}
	if c := byName["leader"]; c.Rho < 0.95 || c.Lag != 3*step {
		t.Errorf("the leader: %+v", c)
	}
	if c := byName["inverse"]; c.Rho > -0.95 || c.Lag != 0 {
		t.Errorf("the inverse: %+v", c)
	}
	if got := Correlate(labelled("t", "a", target[:5]), []metrics.Series{labelled("leader", "a", leader)}, step, 10); len(got) != 0 {
		t.Errorf("on too few pairs: %+v", got)
	}
}
