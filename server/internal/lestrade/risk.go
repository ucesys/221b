package lestrade

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/ucesys/221b/server/internal/stats"
)

// --- An anomaly's number and its risk level (MX-46) ---
//
// Each anomaly, trend and early warning has a number people call it by,
// A-123, from one series. And each anomaly and trend has a risk level, low,
// medium or high, worked out with no AI from its finding, its profile and
// its limit at each look that finds it, so that the table can hide the low
// ones and Wiggins is asked about the others only.

// The risk levels (metric_anomalies.risk_level).
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// The figures of the risk.
const (
	// riskClear is how far past the edge of its usual range a value is
	// clearly out of it.
	riskClear = 0.2
	// riskNear is how near its limit a value is near it: within 10%.
	riskNear = 0.9
	// riskDay and riskWeek: on course to its limit within a day it is
	// high, within a week medium.
	riskDay  = 24 * time.Hour
	riskWeek = 7 * 24 * time.Hour
	// riskReplicas is how many replicas show it for its level to go up one.
	riskReplicas = 2
)

// Risk is how much an anomaly matters, and why, in words. Its zero value is
// one that was not rated (of an earlier release).
type Risk struct {
	Level  string
	Reason string
}

// NumberText is an anomaly's, a trend's or an early warning's number as
// people read it, A-123; "" for none.
func NumberText(n int64) string {
	if n <= 0 {
		return ""
	}
	return "A-" + strconv.FormatInt(n, 10)
}

// Named names an anomaly in the records: its number and its id.
func (a Anomaly) Named() string {
	if n := NumberText(a.Number); n != "" {
		return n + " (" + a.ID + ")"
	}
	return a.ID
}

// RateRisk rates a finding against its profile (nil for none) and its
// limit, as they are now:
//
//   - high: on course to its limit within a day, or within 10% of its limit
//     and not inside its usual range;
//   - medium: a change from a constant, a rate above its history or a
//     departure from the same hour on earlier days; more than 20% past the
//     edge of its usual range; with no usual range, moved by at least its
//     usual level; on course to its limit within a week; or within 10% of
//     its limit where that is usual for it;
//   - low: the others.
//
// At least two replicas showing it raise it one level. A counter's
// percentiles are of its running total, so they are no usual range.
func RateRisk(f stats.Finding, p *stats.Profile, now time.Time) Risk {
	ranged := p != nil && !p.Counter && p.Kind != stats.ProfileTooLittleHistory && p.Kind != ""
	inside := ranged && f.Value >= p.Low && f.Value <= p.High
	r := Risk{RiskLow, "No usual range to compare with yet, and no limit near."}
	switch {
	case inside:
		r.Reason = "Inside its usual range."
	case ranged:
		r.Reason = fmt.Sprintf("Less than %.0f%% outside its usual range.", riskClear*100)
	}
	switch {
	case f.Kind == stats.FindingConstantBreak:
		r = Risk{RiskMedium, "It changed from a value that had been constant."}
	case f.Kind == stats.FindingRateAboveHistory:
		r = Risk{RiskMedium, "Its hourly rate is above any in its history."}
	case f.Kind == stats.FindingSeasonalDeparture:
		r = Risk{RiskMedium, "Away from the same hour on earlier days."}
	case ranged && f.Value > p.High+riskClear*math.Abs(p.High):
		r = Risk{RiskMedium, fmt.Sprintf("More than %.0f%% above its usual range.", riskClear*100)}
	case ranged && f.Value < p.Low-riskClear*math.Abs(p.Low):
		r = Risk{RiskMedium, fmt.Sprintf("More than %.0f%% below its usual range.", riskClear*100)}
	case !ranged && f.Baseline != 0 && math.Abs(f.Value-f.Baseline) >= math.Abs(f.Baseline):
		r = Risk{RiskMedium, "It moved by at least its usual level, and has no usual range to compare with yet."}
	}
	limit := f.Limit
	if limit == nil && p != nil {
		limit = p.Limit
	}
	name := "its limit"
	if limit != nil && limit.Text != "" {
		name = limit.Text
	}
	if in, ok := arrivesIn(f, now); ok {
		switch {
		case in <= riskDay:
			r = Risk{RiskHigh, "On course to reach " + name + " within 24 hours."}
		case in <= riskWeek:
			r = Risk{RiskMedium, "On course to reach " + name + " within 7 days."}
		}
	}
	if r.Level != RiskHigh && nearLimit(f.Value, limit) {
		switch {
		case inside:
			r = Risk{RiskMedium, "Within 10% of " + name + ", which is usual for it."}
		case ranged:
			r = Risk{RiskHigh, "Within 10% of " + name + ", and outside its usual range."}
		default:
			r = Risk{RiskHigh, "Within 10% of " + name + "."}
		}
	}
	if f.Peers != nil && f.Peers.Showing >= riskReplicas && r.Level != RiskHigh {
		if r.Level == RiskLow {
			r.Level = RiskMedium
		} else {
			r.Level = RiskHigh
		}
		r.Reason += fmt.Sprintf(" %d of %d replicas show it, which raises it one level.", f.Peers.Showing, max(f.Peers.Of, f.Peers.Showing))
	}
	return r
}

// arrivesIn is when a finding reaches its limit, from now: by its central
// slope, else the middle of the range it was given; false for one on course
// to none.
func arrivesIn(f stats.Finding, now time.Time) (time.Duration, bool) {
	if in, ok, arrived := arrival(f); ok && !arrived {
		return in, true
	}
	if f.Arrives == nil || f.Arrives.To.Before(now) {
		return 0, false
	}
	from := max(f.Arrives.From.Sub(now), 0)
	return from + (f.Arrives.To.Sub(now)-from)/2, true
}

// nearLimit says whether a value is within 10% of its limit, or past it.
func nearLimit(v float64, l *stats.Limit) bool {
	if l == nil || l.Value <= 0 {
		return false
	}
	if l.Below {
		return v <= l.Value/riskNear
	}
	return v >= l.Value*riskNear
}

// WarningRisk is an early warning's risk: high for a signature of severity
// error, medium for one of warning.
func WarningRisk(severity string) Risk {
	if severity == "error" {
		return Risk{RiskHigh, "Its signature is of severity Error."}
	}
	return Risk{RiskMedium, "Its signature is of severity Warning."}
}
