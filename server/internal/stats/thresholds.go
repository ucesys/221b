package stats

import "time"

// --- How sure a finding must be, and how much it must matter (MX-60 to
// MX-65; after M3, the owner, December 21, 2026) ---
//
// The owner found every anomaly of the first week of Pilot rated medium and
// none of them a real problem: a workload's load moving its vCPU and memory
// together, a volume full to a quarter, one shift raised again every 45
// minutes. Their rules: memory and vCPU that rise or fall together are
// most likely the workload's own variation; a leak, of memory or threads,
// is on a subset of a workload's pods, rises without stopping, reaches a
// ceiling and stays there, and does not follow vCPU. The figures below
// are those rules' thresholds, each an option of Administration ›
// Observability (lestrade.DetectionOptionGroup), read at each look.

// Thresholds are the detection's figures.
type Thresholds struct {
	// ClimbFor is how long a floor must have risen, with no dip deeper
	// than DipShare of it, to be a leak climbing (MX-63).
	ClimbFor time.Duration
	DipShare float64
	// LeakMediumAfter is how long a leak climbs, with no limit in sight,
	// before it is rated medium (MX-63).
	LeakMediumAfter time.Duration
	// TogetherShare is how much a workload's other metric must have moved
	// the same way, as a share of its level, for the two to be taken to
	// move together (MX-61).
	TogetherShare float64
	// The least move that counts, whatever it is in percent (MX-62): of
	// vCPU, of memory in bytes, of threads, of sockets and of open files
	// (MX-80), and of a volume as a share of its capacity. A pod's sockets
	// move by tens with its connections and pools, and 50 more that are
	// never closed is what a person would look into; every socket is an
	// open file too, so open files need twice that, 100, a tenth of 1,024,
	// the smallest soft limit of open files in common use.
	MinVCPU, MinBytes, MinThreads, MinSockets, MinFiles, MinVolumeShare float64
	// HoldOff is how long after an anomaly ends the same series and check
	// raise no new one, unless at a higher risk (MX-64).
	HoldOff time.Duration
	// ProfileDays is how much history a profile needs before what leaves
	// it may be rated above low (MX-65).
	ProfileDays int
}

// DefaultThresholds are the thresholds as built in, the owner's of
// December 21, 2026.
func DefaultThresholds() Thresholds {
	return Thresholds{
		ClimbFor:        6 * time.Hour,
		DipShare:        0.05,
		LeakMediumAfter: 12 * time.Hour,
		TogetherShare:   0.10,
		MinVCPU:         0.1,
		MinBytes:        64 << 20,
		MinThreads:      20,
		MinSockets:      50,
		MinFiles:        100,
		MinVolumeShare:  0.05,
		HoldOff:         6 * time.Hour,
		ProfileDays:     7,
	}
}

// The stages of a leak (MX-63), metric_anomalies.leak_stage.
const (
	// LeakClimbing: its floor has risen for ClimbFor or longer.
	LeakClimbing = "climbing"
	// LeakArriving: climbing, and on course to its ceiling within a day.
	LeakArriving = "arriving"
	// LeakAtCeiling: it reached a ceiling, its limit or a level it rose
	// to and stays at.
	LeakAtCeiling = "at-ceiling"
	// LeakSawtooth: it climbed, its pod restarted or was killed, and it
	// climbs again.
	LeakSawtooth = "sawtooth"
)

// Leak is what the leak test found (MX-63).
type Leak struct {
	// Stage is one of the Leak constants.
	Stage string
	// ClimbFor is how long its floor has risen.
	ClimbFor time.Duration
	// Restarts is how many times its pods restarted or were killed while
	// it climbed (a sawtooth has one or more).
	Restarts int
	// Ceiling is the level it stays at, for LeakAtCeiling; 0 otherwise.
	Ceiling float64
	// Pods and PodsOf: how many of the workload's pods climb, of how many.
	Pods, PodsOf int
	// FollowsVCPU says the pods' vCPU moved with it; a leak does not.
	FollowsVCPU bool
}

// Together is what the workload's other metric did over a finding (MX-61):
// vCPU for memory and threads, memory for vCPU.
type Together struct {
	// Other names the other metric ("memory"); Change is its move over the
	// same span, as a share of its level before, signed.
	Other  string
	Change float64
	// Same says the two moved the same way by TogetherShare or more.
	Same bool
}
