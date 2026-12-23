package stats

import (
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
)

// --- What a finding must amount to (MX-61, MX-62, MX-65) ---

// stepUp is a day of points at 5 minutes, at from until 10 hours in, then
// at to.
func stepUp(from, to float64) []metrics.Point {
	return made(t0, pstep, 289, func(i int) float64 {
		if i >= 120 {
			return to
		}
		return from
	})
}

func TestAVCPUMoveUnderATenthIsNotRaisedMX62(t *testing.T) {
	now := t0.Add(24 * time.Hour)
	in := input("workload.cpu", "container_cpu_usage_seconds_total", now, stepUp(0.05, 0.12), steadyProfile(0.05, 0.001))
	in.Unit = metrics.UnitVCPU
	r := LevelShift(in)
	if r.State == Fired || !strings.Contains(r.Reason, "under the 0.1 vCPU a move must be to be raised") {
		t.Fatalf("0.07 vCPU more, 140%%: %+v", r)
	}
	// A seasonal departure, a flat top and a level not coming back are held
	// to the same least move.
	pr := steadyProfile(0.05, 0.001)
	pr.LongestMedianGap = 10 * time.Minute
	in.Profile = pr
	if r := NotComingBack(in); r.State == Fired || !strings.Contains(r.Reason, "under the 0.1 vCPU") {
		t.Fatalf("not coming back by 0.07 vCPU: %+v", r)
	}
	flat := made(now.Add(-time.Hour), pstep, 13, func(int) float64 { return 0.12 })
	in.Points = flat
	if r := FlatTop(in); r.State == Fired || !strings.Contains(r.Reason, "under the 0.1 vCPU") {
		t.Fatalf("flat 0.07 vCPU above its usual level: %+v", r)
	}
	// 0.11 vCPU more is raised.
	in.Points, in.Profile = stepUp(0.05, 0.16), steadyProfile(0.05, 0.001)
	if r := LevelShift(in); r.State != Fired {
		t.Fatalf("0.11 vCPU more: %s", r.Reason)
	}
	// The least move is the thresholds': with MinVCPU 0.05, 0.07 is raised.
	in.Points = stepUp(0.05, 0.12)
	in.Thresholds = DefaultThresholds()
	in.Thresholds.MinVCPU = 0.05
	if r := LevelShift(in); r.State != Fired {
		t.Fatalf("0.07 vCPU more, MinVCPU 0.05: %s", r.Reason)
	}
}

func TestAVolumesFillUnderItsLeastShareIsNotRaisedMX62(t *testing.T) {
	// A 100 GiB claim, its floors up from 91 GiB to 93 GiB in six hours:
	// at that rate the 7 GiB left fill in about 21 hours, within the day,
	// but it rose by 2% of its capacity.
	now := t0.Add(24 * time.Hour)
	claim := firetest.Object{Cluster: "lakehouse", Kind: "PersistentVolumeClaim", Namespace: "analytics", Name: "data-engine-0"}
	floors := made(now.Add(-6*time.Hour), 30*time.Minute, 13, func(i int) float64 { return 91*gib + 2*gib*float64(i)/12 })
	in := Input{Object: claim, Metric: "kubelet_volume_stats_used_bytes", Unit: metrics.UnitBytes, Check: "volume.space", Now: now, Scrape: 30 * time.Second,
		Floors: floors, Limit: &Limit{Value: 100 * gib, Text: "the claim's capacity"}}
	r := TrendToLimit(in)
	if r.State == Fired || !strings.Contains(r.Reason, "under the 5% of the claim's capacity a move must be") {
		t.Fatalf("2 GiB of 100: %+v", r)
	}
	// With what is left under 5% of it, it is nearly there: raised.
	in.Floors = made(now.Add(-6*time.Hour), 30*time.Minute, 13, func(i int) float64 { return 94*gib + 2*gib*float64(i)/12 })
	if r := TrendToLimit(in); r.State != Fired {
		t.Fatalf("4 GiB left of 100: %s", r.Reason)
	}
}

func TestANoisyProfilesRangeIsWidenedMX65(t *testing.T) {
	// A noisy profile whose percentiles were a quiet stretch: 0.9 to 1.2
	// about a median of 1. A level of 1.32 is beyond them, and 6 spreads
	// and 10% from the median, but within the range widened by half its
	// width (0.15) on either side.
	pr := &Profile{Kind: ProfileNoisy, Median: 1, MAD: 0.05, Low: 0.9, High: 1.2, Samples: 576, HistoryStart: t0.Add(-48 * time.Hour), HistoryEnd: t0}
	now := t0.Add(24 * time.Hour)
	in := input("app.queue", "queue_depth", now, stepUp(1, 1.32), pr)
	r := LevelShift(in)
	if r.State == Fired || !strings.Contains(r.Reason, "within its usual range of 0.75 to 1.35") || !strings.Contains(r.Reason, "as its profile is noisy") {
		t.Fatalf("1.32 on a noisy profile: %+v", r)
	}
	// An oscillating one with the same percentiles is not widened.
	pr.Kind = ProfileOscillating
	if r := LevelShift(in); r.State != Fired {
		t.Fatalf("1.32 on an oscillating profile: %s", r.Reason)
	}
	lo, hi, widened := UsualRange(Profile{Kind: ProfileNoisy, Median: 1, MAD: 0.1, Low: 0.95, High: 1.05})
	if !widened || !near(lo, 0.65, 1e-9) || !near(hi, 1.35, 1e-9) {
		t.Fatalf("3 spreads where they are more than half the width: %v to %v", lo, hi)
	}
}

func TestMemoryAndVCPURisingTogetherMX61(t *testing.T) {
	onset := t0.Add(20 * time.Hour)
	now := onset.Add(90 * time.Minute)
	level := func(before, after float64) []metrics.Point {
		return made(t0, pstep, 22*12+1, func(i int) float64 {
			if t0.Add(time.Duration(i) * pstep).Before(onset) {
				return before
			}
			return after
		})
	}
	tg := MovedTogether(level(0.2, 0.6), level(gib, 1.4*gib), "memory", onset, now, 0.10)
	if tg == nil || !tg.Same || tg.Other != "memory" || !near(tg.Change, 0.4, 1e-9) {
		t.Fatalf("both rose: %+v", tg)
	}
	if tg := MovedTogether(level(0.2, 0.6), level(gib, 0.7*gib), "memory", onset, now, 0.10); tg == nil || tg.Same || !near(tg.Change, -0.3, 1e-9) {
		t.Fatalf("one rose, one fell: %+v", tg)
	}
	if tg := MovedTogether(level(0.2, 0.6), level(gib, 1.05*gib), "memory", onset, now, 0.10); tg == nil || tg.Same {
		t.Fatalf("the other moved 5%%: %+v", tg)
	}
	if tg := MovedTogether(level(0.2, 0.6), level(gib, 0.5*gib), "memory", onset, now, 0.10); tg == nil || tg.Same {
		t.Fatalf("one rose, the other halved: %+v", tg)
	}
	if tg := MovedTogether(level(0.2, 0.6), nil, "memory", onset, now, 0.10); tg != nil {
		t.Fatalf("with no other: %+v", tg)
	}
	both := TogetherWords(Together{Other: "memory", Change: 0.4, Same: true})
	if both != "memory rose 40% over the same span, the same way" {
		t.Fatalf("its words: %s", both)
	}
}

func TestPeersShowingCountsThePodsWhoseOwnSeriesShowsItMX64(t *testing.T) {
	onset := t0.Add(10 * time.Hour)
	series := func(name string, to float64) metrics.Series {
		return metrics.Series{Labels: map[string]string{"pod": name}, Points: stepUp(0.2, to)}
	}
	f := Finding{Kind: FindingLevelShift, Onset: onset, Value: 0.8, Baseline: 0.2}
	p := PeersShowing(f, []metrics.Series{series("api-0", 0.8), series("api-1", 0.2), series("api-2", 0.21)})
	if p == nil || p.Of != 3 || p.Showing != 1 || p.Words != "1 of 3 pods shows it" {
		t.Fatalf("one of three: %+v", p)
	}
	p = PeersShowing(f, []metrics.Series{series("api-0", 0.8), series("api-1", 0.7), series("api-2", 0.9)})
	if p == nil || p.Showing != 3 || p.Words != "all 3 pods show it" {
		t.Fatalf("all three: %+v", p)
	}
	if p := PeersShowing(f, []metrics.Series{series("api-0", 0.8)}); p == nil || p.Words != "its one pod shows it" {
		t.Fatalf("one pod: %+v", p)
	}
}
