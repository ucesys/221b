package stats

import (
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// --- The leak test (MX-63; the owner, December 21, 2026) ---
//
// Each pod's working set at 5 minutes over the 24 hours to lnow, bumped
// by its collector every 10 minutes, so that only its floors (its lowest
// in each half hour) show what it keeps.

var lnow = t0.Add(24 * time.Hour)

const lstep = 5 * time.Minute

// pod is a pod's series over the day to lnow, of f.
func pod(name string, f func(t time.Time) float64) metrics.Series {
	from := lnow.Add(-24 * time.Hour)
	pts := made(from, lstep, 289, func(i int) float64 { return f(from.Add(time.Duration(i) * lstep)) })
	return metrics.Series{Labels: map[string]string{"namespace": "analytics", "pod": name}, Points: pts}
}

// climbing is base, rising perHour from start, to at most top (0 for
// none), with a bump of bump on every other point.
func climbing(base, perHour float64, start time.Time, top, bump float64) func(time.Time) float64 {
	return func(t time.Time) float64 {
		v := base
		if t.After(start) {
			v += perHour * t.Sub(start).Hours()
		}
		if top > 0 && v > top {
			v = top
		}
		if t.Minute()%10 == 5 {
			v += bump
		}
		return v
	}
}

func steady(base float64) func(time.Time) float64 { return climbing(base, 0, lnow, 0, 0.05*base) }

// leakIn is the leak test's input for a workload of the pods, its points
// their median at each moment.
func leakIn(pods ...metrics.Series) Input {
	pooled := make([]metrics.Point, len(pods[0].Points))
	for i := range pooled {
		var vs []float64
		for _, s := range pods {
			vs = append(vs, s.Points[i].V)
		}
		pooled[i] = metrics.Point{T: pods[0].Points[i].T, V: Median(vs)}
	}
	return Input{Object: executor, Metric: "container_memory_working_set_bytes", Unit: metrics.UnitBytes, Check: "workload.memory-floor",
		Points: pooled, Peers: pods, Now: lnow, Scrape: 30 * time.Second}
}

func TestALeakOnOneOfThreePodsIsRaisedMX63(t *testing.T) {
	in := leakIn(pod("executor-0", steady(gib)), pod("executor-1", steady(gib)),
		pod("executor-2", climbing(gib, 0.1*gib, lnow.Add(-10*time.Hour), 0, 0.05*gib)))
	r := LeakTest(in)
	if r.State != Fired {
		t.Fatalf("not raised: %s", r.Reason)
	}
	f := r.Finding
	if f.Kind != FindingLeak || f.Leak == nil || f.Leak.Stage != LeakClimbing || f.Leak.Pods != 1 || f.Leak.PodsOf != 3 || f.Leak.FollowsVCPU {
		t.Fatalf("the finding: %+v %+v", f, f.Leak)
	}
	if f.Peers == nil || f.Peers.Of != 3 || f.Peers.Showing != 1 || !strings.Contains(f.Peers.Words, "executor-2") {
		t.Fatalf("its peers: %+v", f.Peers)
	}
	if d := f.Onset.Sub(lnow.Add(-10 * time.Hour)); d < -time.Hour || d > time.Hour || f.Leak.ClimbFor < 9*time.Hour {
		t.Fatalf("its onset %v and climb %v", f.Onset, f.Leak.ClimbFor)
	}
	if f.Value < 1.9*gib || f.Baseline > 1.1*gib || f.Slope == nil || !near(f.Slope.PerHour, 0.1*gib, 0.01*gib) {
		t.Fatalf("its value %v, baseline %v, slope %+v", f.Value/gib, f.Baseline/gib, f.Slope)
	}
	if !strings.Contains(f.Detail, "pod executor-2") || !strings.Contains(f.Basis, "no dip deeper than 5%") {
		t.Errorf("its words: %s | %s", f.Detail, f.Basis)
	}
	// The same with each pod's own floors as the lane reads them.
	in.PeerFloors = nil
	for _, s := range in.Peers {
		in.PeerFloors = append(in.PeerFloors, metrics.Series{Labels: s.Labels, Points: FloorsOf(s.Points, NoCycleFloor, false)})
	}
	if r := LeakTest(in); r.State != Fired || r.Finding.Leak.Pods != 1 {
		t.Fatalf("with its pods' own floors: %+v", r)
	}
}

func TestTheSameClimbOnAllThreePodsIsNoLeakMX63(t *testing.T) {
	up := climbing(gib, 0.1*gib, lnow.Add(-10*time.Hour), 0, 0.05*gib)
	r := LeakTest(leakIn(pod("executor-0", up), pod("executor-1", up), pod("executor-2", up)))
	if r.State != Fine || r.Reason != "all 3 replicas climb: its load or a change" {
		t.Fatalf("all three climbing: %+v", r)
	}
}

func TestMemoryThatClimbsWithItsVCPUIsNoLeakMX63(t *testing.T) {
	start := lnow.Add(-10 * time.Hour)
	in := leakIn(pod("api-0", climbing(gib, 0.1*gib, start, 0, 0.05*gib)))
	in.CompanionName = "vCPU"
	in.Companion = pod("api-0", climbing(0.2, 0.04, start, 0, 0.01)).Points
	r := LeakTest(in)
	if r.State != Fine || !strings.Contains(r.Reason, "its vCPU rose") || !strings.Contains(r.Reason, "it follows its load, not a leak") {
		t.Fatalf("climbing with its vCPU: %+v", r)
	}
	// With its vCPU steady, the same climb on its one pod is a leak.
	in.Companion = pod("api-0", steady(0.2)).Points
	r = LeakTest(in)
	if r.State != Fired || r.Finding.Leak.FollowsVCPU || r.Finding.Leak.PodsOf != 1 {
		t.Fatalf("with its vCPU steady: %+v", r)
	}
	if !strings.Contains(r.Finding.Basis, "vCPU moved") {
		t.Errorf("its basis: %s", r.Finding.Basis)
	}
}

func TestAPlateauWithNoClimbBeforeItIsNotRaisedMX63(t *testing.T) {
	in := leakIn(pod("api-0", steady(2*gib)))
	in.Limit = &Limit{Value: 2.05 * gib, Text: "the memory limit"}
	r := LeakTest(in)
	if r.State != Fine || !strings.Contains(r.Reason, "with no climb of 6 hours before it") {
		t.Fatalf("flat near its limit: %+v", r)
	}
	// A climb of two hours, then flat for twelve: not climb enough.
	in = leakIn(pod("api-0", climbing(gib, 0.4*gib, lnow.Add(-14*time.Hour), 1.8*gib, 0.05*gib)))
	if r := LeakTest(in); r.State != Fine {
		t.Fatalf("a short climb, then flat: %s", r.Finding.Detail)
	}
}

func TestASawtoothAcrossARestartIsTheSawtoothStageMX63(t *testing.T) {
	restart := lnow.Add(-5 * time.Hour)
	f := func(t time.Time) float64 {
		if t.Before(restart) {
			return climbing(gib, 0.1*gib, lnow.Add(-14*time.Hour), 0, 0.05*gib)(t)
		}
		return climbing(gib, 0.1*gib, restart, 0, 0.05*gib)(t)
	}
	in := leakIn(pod("api-0", f))
	// With no restart known, the fall ends the climb: five hours since.
	if r := LeakTest(in); r.State != Fine || !strings.Contains(r.Reason, "a leak climbs for 6 hours") {
		t.Fatalf("with no restart: %+v", r)
	}
	in.Restarts = []time.Time{restart.Add(2 * time.Minute)}
	r := LeakTest(in)
	if r.State != Fired || r.Finding.Leak.Stage != LeakSawtooth || r.Finding.Leak.Restarts != 1 || r.Finding.Leak.ClimbFor < 13*time.Hour {
		t.Fatalf("across its restart: %+v", r)
	}
	if !strings.Contains(r.Finding.Detail, "fell back when its pod restarted") {
		t.Errorf("its detail: %s", r.Finding.Detail)
	}
}

func TestAClimbThatReachesItsLimitAndStaysIsAtCeilingMX63(t *testing.T) {
	// From 1 GiB at 0.1 GiB an hour, from 12 hours ago, to 1.95 GiB, under
	// its 2 GiB limit, where it stays from 2.5 hours ago.
	in := leakIn(pod("api-0", climbing(gib, 0.1*gib, lnow.Add(-12*time.Hour), 1.95*gib, 0.02*gib)))
	in.Limit = &Limit{Value: 2 * gib, Text: "the memory limit"}
	r := LeakTest(in)
	if r.State != Fired || r.Finding.Leak.Stage != LeakAtCeiling || !near(r.Finding.Leak.Ceiling, 1.95*gib, 0.01*gib) {
		t.Fatalf("at its limit: %+v %+v", r, r.Finding)
	}
	if !strings.Contains(r.Finding.Detail, "at the memory limit") {
		t.Errorf("its detail: %s", r.Finding.Detail)
	}
	// Under no limit, at a level it rose to.
	in.Limit = nil
	r = LeakTest(in)
	if r.State != Fired || r.Finding.Leak.Stage != LeakAtCeiling || !strings.Contains(r.Finding.Detail, "at a ceiling") {
		t.Fatalf("at a plateau: %+v", r)
	}
}

func TestALeakOnCourseToItsLimitWithinADayIsArrivingMX63(t *testing.T) {
	in := leakIn(pod("api-0", climbing(gib, 0.1*gib, lnow.Add(-10*time.Hour), 0, 0.05*gib)))
	in.Limit = &Limit{Value: 3 * gib, Text: "the memory limit"}
	r := LeakTest(in)
	if r.State != Fired || r.Finding.Leak.Stage != LeakArriving || r.Finding.Arrives == nil {
		t.Fatalf("ten hours from its limit: %+v", r)
	}
	// Four days from it: climbing.
	in.Limit = &Limit{Value: 12 * gib, Text: "the memory limit"}
	if r := LeakTest(in); r.State != Fired || r.Finding.Leak.Stage != LeakClimbing {
		t.Fatalf("four days from its limit: %+v", r)
	}
}

func TestADipDeeperThanDipShareEndsAClimbMX63(t *testing.T) {
	dip := lnow.Add(-4 * time.Hour)
	f := func(t time.Time) float64 {
		v := climbing(gib, 0.1*gib, lnow.Add(-10*time.Hour), 0, 0.05*gib)(t)
		if !t.Before(dip) {
			v -= 0.3 * gib
		}
		return v
	}
	r := LeakTest(leakIn(pod("api-0", f)))
	if r.State != Fine || !strings.Contains(r.Reason, "a leak climbs for 6 hours") {
		t.Fatalf("after a dip of a fifth: %+v", r)
	}
}

func TestALeakUnderTheLeastMoveIsNotRaisedMX62(t *testing.T) {
	// 50 MiB, rising 3 MiB an hour for ten hours: 60%, but 30 MiB.
	in := leakIn(pod("api-0", climbing(50*mib, 3*mib, lnow.Add(-10*time.Hour), 0, 2*mib)))
	r := LeakTest(in)
	if r.State != Fine || !strings.Contains(r.Reason, "under the 64 MiB a move must be") {
		t.Fatalf("30 MiB: %+v", r)
	}
	// Threads: 100, one more an hour for ten hours, under the 20 a move
	// must be.
	in = leakIn(pod("api-0", climbing(100, 1, lnow.Add(-10*time.Hour), 0, 2)))
	in.Metric, in.Unit, in.Check = "container_threads", metrics.UnitCount, "workload.threads"
	r = LeakTest(in)
	if r.State != Fine || !strings.Contains(r.Reason, "under the 20 threads a move must be") {
		t.Fatalf("10 threads: %+v", r)
	}
	in = leakIn(pod("api-0", climbing(100, 4, lnow.Add(-10*time.Hour), 0, 2)))
	in.Metric, in.Unit, in.Check = "container_threads", metrics.UnitCount, "workload.threads"
	if r := LeakTest(in); r.State != Fired {
		t.Fatalf("40 threads: %s", r.Reason)
	}
}

func TestTheLeakTestReadsItsThresholdsMX63(t *testing.T) {
	// Climbing for ten hours; with ClimbFor 12 hours, not yet a leak.
	in := leakIn(pod("api-0", climbing(gib, 0.1*gib, lnow.Add(-10*time.Hour), 0, 0.05*gib)))
	in.Thresholds = DefaultThresholds()
	in.Thresholds.ClimbFor = 12 * time.Hour
	if r := LeakTest(in); r.State != Fine || !strings.Contains(r.Reason, "a leak climbs for 12 hours") {
		t.Fatalf("with ClimbFor 12 hours: %+v", r)
	}
}
