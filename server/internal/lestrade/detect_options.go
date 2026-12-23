package lestrade

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The detection's thresholds as options (MX-60 to MX-65; the owner,
// December 21, 2026) ---
//
// Each of stats.Thresholds' figures is an option of Administration ›
// Observability › Detection, saved together and read at each look
// (Options.Thresholds), so that a SuperAdmin tunes what is raised without
// a build. A share is entered in percent and a span in hours, as people
// say them.

// The options' ids.
const (
	OptionClimbHours       = "observability.detect_climb_hours"
	OptionDipPercent       = "observability.detect_dip_percent"
	OptionLeakMediumHours  = "observability.detect_leak_medium_hours"
	OptionTogetherPercent  = "observability.detect_together_percent"
	OptionMinVCPU          = "observability.detect_min_vcpu"
	OptionMinMiB           = "observability.detect_min_mib"
	OptionMinThreads       = "observability.detect_min_threads"
	OptionMinSockets       = "observability.detect_min_sockets"
	OptionMinFiles         = "observability.detect_min_files"
	OptionMinVolumePercent = "observability.detect_min_volume_percent"
	OptionHoldOffHours     = "observability.detect_hold_off_hours"
	OptionProfileDays      = "observability.detect_profile_days"
)

// DetectionOptionSet is the set of the thresholds, saved together.
const DetectionOptionSet = "observability.detection"

// The options' own page.
const (
	DetectionOptionPage = "Administration › Observability › Detection"
	DetectionOptionLink = "#/admin/observability/detection"
)

// detectionDefaults are stats.DefaultThresholds as the options say them.
var detectionDefaults = func() map[string]float64 {
	d := stats.DefaultThresholds()
	return map[string]float64{
		OptionClimbHours:       d.ClimbFor.Hours(),
		OptionDipPercent:       d.DipShare * 100,
		OptionLeakMediumHours:  d.LeakMediumAfter.Hours(),
		OptionTogetherPercent:  d.TogetherShare * 100,
		OptionMinVCPU:          d.MinVCPU,
		OptionMinMiB:           d.MinBytes / (1 << 20),
		OptionMinThreads:       d.MinThreads,
		OptionMinSockets:       d.MinSockets,
		OptionMinFiles:         d.MinFiles,
		OptionMinVolumePercent: d.MinVolumeShare * 100,
		OptionHoldOffHours:     d.HoldOff.Hours(),
		OptionProfileDays:      float64(d.ProfileDays),
	}
}()

// detectionOption is one threshold.
func detectionOption(id, name string, kind options.Kind, lo, hi float64, unit, description string) options.Option {
	var def any = detectionDefaults[id]
	if kind == options.Int {
		def = int(detectionDefaults[id])
	}
	return options.Option{ID: id, Name: name, Kind: kind, Default: def, Bounded: true, Min: lo, Max: hi, Unit: unit, Description: description}
}

// DetectionOptionGroup is the detection's thresholds, in All options.
var DetectionOptionGroup = &options.Group{ID: "metric-detection", Name: "Detection", Sets: []options.Set{{
	ID: DetectionOptionSet, Name: "What Lestrade raises", Page: DetectionOptionPage, Link: DetectionOptionLink,
	Options: []options.Option{
		detectionOption(OptionClimbHours, "Leak: climbs for", options.Int, 1, 72, "hours",
			"How long the floor of a workload's memory, threads of the process, sockets or open files must have risen, with no deeper dip than the next option allows, to be a leak climbing."),
		detectionOption(OptionDipPercent, "Leak: deepest dip", options.Number, 0, 50, "percent",
			"The deepest dip, as a share of the floor, that a climbing floor may show and still be a leak."),
		detectionOption(OptionLeakMediumHours, "Leak: medium after", options.Int, 1, 168, "hours",
			"How long a leak climbs, with no limit in sight, before it is rated medium. Before, it is low."),
		detectionOption(OptionTogetherPercent, "vCPU and memory together", options.Number, 1, 100, "percent",
			"When a workload's vCPU and memory moved the same way by this share of their level or more, the move is taken as its load and rated low, unless something was harmed."),
		detectionOption(OptionMinVCPU, "Least move of vCPU", options.Number, 0, 16, "vCPU",
			"A move of vCPU smaller than this is not raised, however large in percent."),
		detectionOption(OptionMinMiB, "Least move of memory", options.Int, 0, 65536, "MiB",
			"A move of memory smaller than this is not raised, however large in percent."),
		detectionOption(OptionMinThreads, "Least move of threads of the process", options.Int, 0, 10000, "threads",
			"A move of the threads of the process smaller than this is not raised, however large in percent."),
		detectionOption(OptionMinSockets, "Least move of sockets", options.Int, 0, 100000, "sockets",
			"A move of a workload's sockets smaller than this is not raised, however large in percent."),
		detectionOption(OptionMinFiles, "Least move of open files", options.Int, 0, 100000, "open files",
			"A move of a workload's open files, sockets among them, smaller than this is not raised, however large in percent."),
		detectionOption(OptionMinVolumePercent, "Least move of a volume", options.Number, 0, 50, "percent of its capacity",
			"A move of a volume's space smaller than this share of its capacity is not raised."),
		detectionOption(OptionHoldOffHours, "Hold-off after an end", options.Int, 0, 72, "hours",
			"After an anomaly ends, its object and check raise no new one for this long, unless at a higher risk. 0 holds nothing off."),
		detectionOption(OptionProfileDays, "History a profile needs", options.Int, 1, 30, "days",
			"How much history a profile needs before what leaves it may be rated above low. With less, an anomaly is low unless something was harmed."),
	},
}}}

// DetectionOptionReader reads an option's value as the options have it
// (options.Registry.Value).
type DetectionOptionReader func(ctx context.Context, id string) (json.RawMessage, error)

// Thresholds are the options as they are now. One that cannot be read is
// an error, with the built-in thresholds.
func (read DetectionOptionReader) Thresholds(ctx context.Context) (stats.Thresholds, error) {
	v := map[string]float64{}
	for _, o := range DetectionOptionGroup.Options() {
		raw, err := read(ctx, o.ID)
		if err != nil {
			return stats.DefaultThresholds(), err
		}
		var n float64
		if err := json.Unmarshal(raw, &n); err != nil {
			return stats.DefaultThresholds(), fmt.Errorf("%s: %w", o.ID, err)
		}
		v[o.ID] = n
	}
	hours := func(id string) time.Duration { return time.Duration(v[id] * float64(time.Hour)) }
	return stats.Thresholds{
		ClimbFor:        hours(OptionClimbHours),
		DipShare:        v[OptionDipPercent] / 100,
		LeakMediumAfter: hours(OptionLeakMediumHours),
		TogetherShare:   v[OptionTogetherPercent] / 100,
		MinVCPU:         v[OptionMinVCPU],
		MinBytes:        v[OptionMinMiB] * (1 << 20),
		MinThreads:      v[OptionMinThreads],
		MinSockets:      v[OptionMinSockets],
		MinFiles:        v[OptionMinFiles],
		MinVolumeShare:  v[OptionMinVolumePercent] / 100,
		HoldOff:         hours(OptionHoldOffHours),
		ProfileDays:     int(v[OptionProfileDays]),
	}, nil
}
