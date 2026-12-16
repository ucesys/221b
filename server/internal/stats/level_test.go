package stats

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// What the owner's cluster raised as level shifts after M3's deploy: the
// store kept about a day, so each series was judged against the window
// before its change point, and a workload's pods are pooled, so a pod
// replaced by one that settles a little higher or lower stepped the pooled
// series. A level shift is now raised only outside its profile's usual
// range, never without a profile, and a pod's first 15 minutes are left
// out of the level (the owner, December 16, 2026).

// podOf is one pod's series of n points from start at the steady lane's
// step.
func podOf(name string, start time.Time, n int, f func(i int) float64) metrics.Series {
	return metrics.Series{Labels: map[string]string{"namespace": "analytics", "pod": name}, Points: made(start, pstep, n, f)}
}

// pool is the pods' median at each moment, as the lanes pool a workload's
// pods (profiles.Pool).
func pool(pods ...metrics.Series) []metrics.Point {
	at := map[time.Time][]float64{}
	for _, s := range pods {
		for _, p := range s.Points {
			at[p.T] = append(at[p.T], p.V)
		}
	}
	var out []metrics.Point
	for t, vs := range at {
		out = append(out, metrics.Point{T: t, V: Median(vs)})
	}
	slices.SortFunc(out, func(a, b metrics.Point) int { return a.T.Compare(b.T) })
	return out
}

// memoryProfile is a day's oscillating profile of a working set at 2 GiB,
// whose peaks make its usual range 1.7 to 2.5 GiB: a shift needs 0.2 GiB
// (10% of the level).
func memoryProfile() *Profile {
	return &Profile{Kind: ProfileOscillating, Median: 2 * gib, MAD: 0.04 * gib, Low: 1.7 * gib, High: 2.5 * gib,
		Samples: 576, HistoryStart: t0.Add(-48 * time.Hour), HistoryEnd: t0, LongestMedianGap: 10 * time.Minute}
}

// replaced is a one-replica workload whose pod was replaced at swap: the
// old pod about 2 GiB from six hours before now until a step before
// swap, crossing the median at each step and last above it; the new one
// from swap until now, its i-th point newPod(i).
func replaced(now, swap time.Time, newPod func(i int) float64) Input {
	start := now.Add(-6 * time.Hour)
	n := int(swap.Sub(start) / pstep)
	old := podOf("api-6d4f9-k2x7p", start, n, func(i int) float64 {
		if (n-1-i)%2 == 0 {
			return 2.02 * gib
		}
		return 1.98 * gib
	})
	young := podOf("api-6d4f9-m9q4z", swap, int(now.Sub(swap)/pstep)+1, newPod)
	in := input("workload.memory-floor", "container_memory_working_set_bytes", now, pool(old, young), memoryProfile())
	in.Unit, in.Peers = metrics.UnitBytes, []metrics.Series{old, young}
	return in
}

func TestAReplacedPodSettlingInsideItsUsualRangeIsNoLevelShift(t *testing.T) {
	// The new pod settles at 2.3 GiB: 0.3 GiB above the median, more than
	// the 0.2 GiB a shift needs, and inside the usual range.
	now := t0.Add(24 * time.Hour)
	in := replaced(now, now.Add(-2*time.Hour), func(int) float64 { return 2.3 * gib })
	r := mustNotFire(t, "settled at 2.3 GiB", LevelShift, in, Fine)
	if !strings.Contains(r.Reason, "within its usual range of 1.7 GiB to 2.5 GiB") {
		t.Errorf("its reason: %s", r.Reason)
	}
	// Below the median too.
	in = replaced(now, now.Add(-2*time.Hour), func(int) float64 { return 1.76 * gib })
	mustNotFire(t, "settled at 1.76 GiB", LevelShift, in, Fine)
}

func TestAReplacedPodSettlingOutsideItsUsualRangeIsALevelShift(t *testing.T) {
	// The new pod climbs through its first ten minutes and settles at 2.8
	// GiB, above the range: a shift, from where it settled after its
	// warm-up, not from its climb.
	now := t0.Add(24 * time.Hour)
	swap := now.Add(-2 * time.Hour)
	in := replaced(now, swap, func(i int) float64 {
		switch i {
		case 0:
			return 1.2 * gib
		case 1:
			return 1.8 * gib
		}
		return 2.8 * gib
	})
	f := mustFire(t, "settled at 2.8 GiB", LevelShift, in, swap.Add(LevelWarmUp+pstep), 0)
	if !near(f.Value, 2.8*gib, 1) || !near(f.Baseline, 2*gib, 1) {
		t.Errorf("from %v to %v", f.Baseline/gib, f.Value/gib)
	}
	if !strings.Contains(f.Basis, "above its usual range of 1.7 GiB to 2.5 GiB") || !strings.Contains(f.Basis, "the first 15 minutes of a pod that started left out") {
		t.Errorf("its basis: %s", f.Basis)
	}
}

func TestASeriesWithTooLittleHistoryRaisesNoLevelShift(t *testing.T) {
	// The owner's case: 7.71 MiB for ten hours, then 9.94 MiB, a shift of
	// 29% with no limit known, judged with under a day of history.
	now := t0.Add(24 * time.Hour)
	pts := made(t0, pstep, 289, func(i int) float64 {
		if i >= 120 {
			return 9.94 * mib
		}
		return 7.71 * mib
	})
	short := &Profile{Kind: ProfileTooLittleHistory, Median: 7.71 * mib, Samples: 200, HistoryStart: t0, HistoryEnd: t0.Add(17 * time.Hour)}
	in := input("workload.memory-floor", "container_memory_working_set_bytes", now, pts, short)
	in.Unit = metrics.UnitBytes
	r := mustNotFire(t, "too little history", LevelShift, in, NoData)
	if !strings.Contains(r.Reason, "too little history: 17 hours") {
		t.Errorf("its reason: %s", r.Reason)
	}
	in.Profile = nil
	mustNotFire(t, "no profile", LevelShift, in, NoData)
	// A replaced pod with too little history: nothing either.
	in = replaced(now, now.Add(-2*time.Hour), func(int) float64 { return 2.8 * gib })
	in.Profile = &Profile{Kind: ProfileTooLittleHistory, Samples: 200, HistoryStart: t0, HistoryEnd: t0.Add(17 * time.Hour)}
	mustNotFire(t, "a replaced pod, too little history", LevelShift, in, NoData)
}

func TestAColdStartIsNoLevelShift(t *testing.T) {
	// The pod was replaced 15 minutes ago and the new one reads 0.8 GiB in
	// its first minutes: no new level.
	now := t0.Add(24 * time.Hour)
	in := replaced(now, now.Add(-LevelWarmUp), func(int) float64 { return 0.8 * gib })
	mustNotFire(t, "one replica's cold start", LevelShift, in, Fine)
	// Of two replicas, one replaced: the other is the level meanwhile.
	steady := podOf("api-6d4f9-p5r8t", now.Add(-6*time.Hour), 73, func(int) float64 { return 2 * gib })
	in.Peers = append(in.Peers, steady)
	in.Points = pool(in.Peers...)
	mustNotFire(t, "one of two replicas' cold start", LevelShift, in, Fine)
}

func TestAColdStartDoesNotMoveALevelShiftsOnset(t *testing.T) {
	// The pod was replaced two hours ago; the new one read 0.4 GiB through
	// its first 15 minutes and then 1.2 GiB, below the range: the shift
	// began where it settled, not at its cold start.
	now := t0.Add(24 * time.Hour)
	swap := now.Add(-2 * time.Hour)
	in := replaced(now, swap, func(i int) float64 {
		if i <= int(LevelWarmUp/pstep) {
			return 0.4 * gib
		}
		return 1.2 * gib
	})
	f := mustFire(t, "settled at 1.2 GiB", LevelShift, in, swap.Add(LevelWarmUp+pstep), 0)
	if !near(f.Value, 1.2*gib, 1) || !strings.Contains(f.Basis, "below its usual range") {
		t.Errorf("the shift: %v | %s", f.Value/gib, f.Basis)
	}
}

func TestAColdStartIsNoSeasonalDeparture(t *testing.T) {
	// Four days of a daily rhythm; the one pod was replaced 15 minutes ago
	// and the new one reads 20 in its first minutes, far below the same
	// hour on the days before.
	s := kinds()[ProfileSeasonal]
	pr := profileOf(s.points, false)
	r := noise(52)
	n := days(4) + 24
	start := t0
	now := start.Add(time.Duration(n-1) * pstep)
	swap := now.Add(-LevelWarmUp)
	k := int(swap.Sub(start) / pstep)
	old := podOf("sessions-0", start, k, func(i int) float64 { return 200 + 120*sinDay(i) + r.NormFloat64()*6 })
	young := podOf("sessions-1", swap, n-k, func(int) float64 { return 20 })
	in := input("app.sessions", "http_sessions_active", now, pool(old, young), pr)
	in.Peers = []metrics.Series{old, young}
	mustNotFire(t, "a cold start", SeasonalDeparture, in, Fine)
	// Read 20 past its warm-up, it is a departure.
	young = podOf("sessions-1", now.Add(-2*time.Hour), 25, func(int) float64 { return 20 })
	old.Points = until(old.Points, now.Add(-2*time.Hour-pstep))
	in.Points, in.Peers = pool(old, young), []metrics.Series{old, young}
	mustFire(t, "past its warm-up", SeasonalDeparture, in, now.Add(-2*time.Hour+LevelWarmUp+pstep), 0)
}

func TestAColdStartDoesNotCountAsAwayFromItsMedian(t *testing.T) {
	// The new pod read 0.8 GiB through its first 15 minutes and then 1.5
	// GiB, below its usual range: away from its median an hour and five
	// minutes after the swap counting the cold start, 45 minutes without
	// it.
	now := t0.Add(24 * time.Hour)
	swap := now.Add(-65 * time.Minute)
	cold := func(i int) float64 {
		if i <= int(LevelWarmUp/pstep) {
			return 0.8 * gib
		}
		return 1.5 * gib
	}
	in := replaced(now, swap, cold)
	mustNotFire(t, "45 minutes past its warm-up", NotComingBack, in, Fine)
	// Twenty minutes later it has been away more than the hour it needs,
	// since it settled.
	later := now.Add(20 * time.Minute)
	in = replaced(later, swap, cold)
	f := mustFire(t, "65 minutes past its warm-up", NotComingBack, in, swap.Add(LevelWarmUp+pstep), 0)
	if !strings.Contains(f.Basis, "the first 15 minutes of a pod that started left out") {
		t.Errorf("its basis: %s", f.Basis)
	}
}

func TestAPodsFirstMinutesStillCountForAConstantBreak(t *testing.T) {
	// The design's first example: the first drop of a new executor's life
	// is a series that first appears. A pod's warm-up is left out of a
	// level, never out of a break.
	history := made(t0, pstep, days(14), func(int) float64 { return 0 })
	pr := profileOf(history, true)
	now := history[len(history)-1].T.Add(time.Hour)
	old := podOf("executor-3", now.Add(-time.Hour), 12, func(int) float64 { return 0 })
	young := podOf("executor-4", now.Add(-5*time.Minute), 2, func(int) float64 { return 1 })
	in := input("metric.constant-break", "fabric_connection_drops_total", now, pool(old, young), pr)
	in.Peers = []metrics.Series{old, young}
	mustFire(t, "a new pod's first drop", ConstantBreak, in, now.Add(-5*time.Minute), 0)
}

func TestAReplacedPodSettlingInsideItsUsualRangeIsComingBack(t *testing.T) {
	// The new pod settled at 2.3 GiB two hours ago: above its median ever
	// since, more than the hour it needs, and inside its usual range of
	// 1.7 to 2.5 GiB. It is where it usually is.
	now := t0.Add(24 * time.Hour)
	in := replaced(now, now.Add(-2*time.Hour), func(int) float64 { return 2.3 * gib })
	r := mustNotFire(t, "settled at 2.3 GiB", NotComingBack, in, Fine)
	if !strings.Contains(r.Reason, "within its usual range of 1.7 GiB to 2.5 GiB") {
		t.Errorf("its reason: %s", r.Reason)
	}
	// At 2.8 GiB, above the range, it is not coming back: above its
	// median since the old pod's last point.
	in = replaced(now, now.Add(-2*time.Hour), func(int) float64 { return 2.8 * gib })
	f := mustFire(t, "settled at 2.8 GiB", NotComingBack, in, now.Add(-2*time.Hour-pstep), 0)
	if !strings.Contains(f.Basis, "at 2.8 GiB, above its usual range of 1.7 GiB to 2.5 GiB") {
		t.Errorf("its basis: %s", f.Basis)
	}
	// With too little history, nothing.
	in.Profile = &Profile{Kind: ProfileTooLittleHistory, Samples: 200, HistoryStart: t0, HistoryEnd: t0.Add(17 * time.Hour)}
	mustNotFire(t, "too little history", NotComingBack, in, NoData)
}
