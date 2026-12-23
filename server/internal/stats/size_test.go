package stats

import (
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// What a live cluster's first day raised that a person would not act on:
// a trend whose arrival overflowed a time.Duration, a floor that crept up
// by kilobytes, and level shifts of a few MiB under a 512 MiB limit and of
// a fifth of a millicore.

const mib = float64(1 << 20)

func TestAnArrivalBeyondADurationIsFarNotPast(t *testing.T) {
	if got := hours(4.4e6); got != farArrival {
		t.Fatalf("4.4 million hours: %v, want %v", got, farArrival)
	}
	if got := hours(2); got != 2*time.Hour {
		t.Fatalf("2 hours: %v", got)
	}
}

func TestATrendCenturiesFromItsLimitIsNotRaised(t *testing.T) {
	// Floors each 30 minutes for a day, rising about 2.3 KiB an hour from
	// 0.5 GiB toward a 10 GiB limit: some 500 years away.
	now := t0.Add(24 * time.Hour)
	floors := made(now.Add(-47*30*time.Minute), 30*time.Minute, 48, func(i int) float64 { return 0.5*gib + 1170*float64(i) })
	in := Input{Object: executor, Metric: "container_memory_working_set_bytes", Unit: metrics.UnitBytes, Check: "workload.memory-floor", Now: now,
		Scrape: 30 * time.Second, Limit: &Limit{Value: 10 * gib, Text: "the memory limit"}, Floors: floors,
		Profile: &Profile{Kind: ProfileTooLittleHistory}}
	r := TrendToLimit(in)
	if r.State == Fired {
		t.Fatalf("raised (%s): %s", r.Finding.Severity, r.Finding.Detail)
	}
	if !strings.Contains(r.Reason, "raised only within") {
		t.Errorf("its reason: %s", r.Reason)
	}
}

func TestAFloorCreepingByKilobytesIsNotRaised(t *testing.T) {
	// 56 MiB, stepping up half a KiB three times in a day: significant to
	// Mann–Kendall, nothing to a person.
	now := t0.Add(24 * time.Hour)
	floors := made(now.Add(-47*30*time.Minute), 30*time.Minute, 48, func(i int) float64 {
		return 56*mib + 512*float64(min(i/12, 3))
	})
	in := Input{Object: executor, Metric: "container_memory_working_set_bytes", Unit: metrics.UnitBytes, Check: "workload.memory-floor", Now: now,
		Scrape: 30 * time.Second, Limit: &Limit{Value: 512 * mib, Text: "the memory limit"}, Floors: floors,
		Profile: &Profile{Kind: ProfileTooLittleHistory}}
	tr := TrendOf(floors)
	if !tr.Significant() || tr.Slope.Low <= 0 {
		t.Fatalf("the made floors must pass the trend test: %+v", tr)
	}
	r := RisingFloor(in)
	if r.State == Fired {
		t.Fatalf("raised: %s", r.Finding.Detail)
	}
	if !strings.Contains(r.Reason, "under the") || !strings.Contains(r.Reason, "5% of its level") {
		t.Errorf("its reason: %s", r.Reason)
	}
	// Rising under 5% of its level but near its limit: raised.
	in.Floors = made(now.Add(-47*30*time.Minute), 30*time.Minute, 48, func(i int) float64 { return 9.5*gib + 0.1*gib*float64(i)/47 })
	in.Limit = &Limit{Value: 10 * gib, Text: "the memory limit"}
	if r := RisingFloor(in); r.State != Fired {
		t.Errorf("five days from its limit: %s", r.Reason)
	}
	// Ten days from it: not raised.
	in.Floors = made(now.Add(-47*30*time.Minute), 30*time.Minute, 48, func(i int) float64 { return 9.5*gib + 0.05*gib*float64(i)/47 })
	if r := RisingFloor(in); r.State == Fired {
		t.Errorf("ten days from its limit: %s", r.Finding.Detail)
	}
}

// steadyProfile is a day's oscillating profile about a median, its range 3
// spreads either side of it.
func steadyProfile(median, mad float64) *Profile {
	return &Profile{Kind: ProfileOscillating, Median: median, MAD: mad, Low: median - 3*mad, High: median + 3*mad,
		Samples: 576, HistoryStart: t0.Add(-48 * time.Hour), HistoryEnd: t0}
}

func TestALevelShiftAPersonWouldNotActOnIsNotRaised(t *testing.T) {
	// 7.71 MiB for ten hours, then 9.94 MiB for fourteen, against a
	// profile at 7.71 MiB (with none, no level shift is raised at all).
	now := t0.Add(24 * time.Hour)
	pts := made(t0, pstep, 289, func(i int) float64 {
		if i >= 120 {
			return 9.94 * mib
		}
		return 7.71 * mib
	})
	in := input("workload.memory-floor", "container_memory_working_set_bytes", now, pts, steadyProfile(7.71*mib, 0.02*mib))
	in.Unit = metrics.UnitBytes
	// Under the 64 MiB a move of memory must be (MX-62), however large in
	// percent.
	if r := LevelShift(in); r.State == Fired || !strings.Contains(r.Reason, "under the 64 MiB a move must be") {
		t.Fatalf("2.23 MiB with the built-in thresholds: %+v", r)
	}
	// With a least move of 1 MiB, and no limit, it is a shift of 29%.
	in.Thresholds = DefaultThresholds()
	in.Thresholds.MinBytes = mib
	if r := LevelShift(in); r.State != Fired {
		t.Fatalf("with no limit it is a shift of 29%%: %s", r.Reason)
	}
	in.Limit = &Limit{Value: 512 * mib, Text: "the 512 MiB memory limit"}
	r := LevelShift(in)
	if r.State == Fired {
		t.Fatalf("2 MiB under a 512 MiB limit raised: %s", r.Finding.Detail)
	}
	if !strings.Contains(r.Reason, "under the 25.6 MiB it needs") {
		t.Errorf("its reason: %s", r.Reason)
	}
}

func TestAFifthOfAMillicoreIsNoLevelShift(t *testing.T) {
	now := t0.Add(24 * time.Hour)
	cpu := made(t0, pstep, 289, func(i int) float64 {
		if i >= 120 {
			return 0.00187
		}
		return 0.00168
	})
	in := input("workload.cpu", "container_cpu_usage_seconds_total", now, cpu, steadyProfile(0.00168, 0.00001))
	in.Unit = metrics.UnitVCPU
	if r := LevelShift(in); r.State == Fired {
		t.Fatalf("0.0002 vCPU raised: %s", r.Finding.Detail)
	}
	// A tenth of a vCPU more is raised.
	cpu = made(t0, pstep, 289, func(i int) float64 {
		if i >= 120 {
			return 0.15
		}
		return 0.05
	})
	in.Points, in.Profile = cpu, steadyProfile(0.05, 0.001)
	if r := LevelShift(in); r.State != Fired {
		t.Errorf("0.1 vCPU more: %s", r.Reason)
	}
}
