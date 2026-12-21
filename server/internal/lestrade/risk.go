package lestrade

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- An anomaly's number and its risk level (MX-46) ---
//
// Each anomaly, trend and early warning has a number people call it by,
// A-123, from one series. And each anomaly and trend has a risk level, low,
// medium or high, worked out with no AI from its finding, its profile, its
// limit and the signs of harm on its object (MX-60) at each look that finds
// it, so that the table can hide the low ones and Wiggins is asked about
// the others only.

// The risk levels (metric_anomalies.risk_level).
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// The figures of the risk.
const (
	// riskNear is how near its limit a value is near it: within 10%.
	riskNear = 0.9
	// riskDay and riskWeek: on course to its limit within a day it is
	// high, within a week medium.
	riskDay  = 24 * time.Hour
	riskWeek = 7 * 24 * time.Hour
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

// RateRisk rates a finding by what it harmed (MX-60), not by how far it
// moved: against its profile (nil for none), its limit as it is now, the
// signs of harm on its object, and the detection's thresholds (the zero
// value is stats.DefaultThresholds):
//
//   - high: on course to its limit within a day, or within 10% of it and
//     not inside its usual range; a leak at its ceiling, on course to it
//     within a day, or climbing again after a restart (MX-63); an
//     out-of-memory kill in the last hour;
//   - medium: on course to its limit within a week; within 10% of its
//     limit where that is usual for it; its vCPU throttled, a restart in
//     the last hour, its node under pressure or an alert open on it; a
//     leak climbing for LeakMediumAfter or longer;
//   - low: everything else, however far it moved, with a reason that says
//     what was looked at and that nothing was harmed. A change from a
//     constant, a rate above its history and a departure from the same hour
//     on earlier days are low too with nothing harmed (MX-60, the lead's
//     decision); so are vCPU and memory that moved together (MX-61), every
//     replica of a workload showing the same (MX-63), and a finding on too
//     little history, or on a profile of fewer than ProfileDays (MX-65).
//
// A counter's percentiles are of its running total, so they are no usual
// range.
func RateRisk(f stats.Finding, p *stats.Profile, h Harm, th stats.Thresholds, now time.Time) Risk {
	if th == (stats.Thresholds{}) {
		th = stats.DefaultThresholds()
	}
	ranged := p != nil && !p.Counter && p.Kind != stats.ProfileTooLittleHistory && p.Kind != ""
	// The range the tests judge on: a noisy profile's widened (MX-65).
	var lo, hi float64
	if ranged {
		lo, hi, _ = stats.UsualRange(*p)
	}
	inside := ranged && f.Value >= lo && f.Value <= hi
	limit := f.Limit
	if limit == nil && p != nil {
		limit = p.Limit
	}
	name := "its limit"
	if limit != nil && limit.Text != "" {
		name = limit.Text
	}
	var high, medium []string
	if in, ok := arrivesIn(f, now); ok {
		switch {
		case in <= riskDay:
			high = append(high, "On course to reach "+name+" within 24 hours.")
		case in <= riskWeek:
			medium = append(medium, "On course to reach "+name+" within 7 days.")
		}
	}
	if nearLimit(f.Value, limit) {
		switch {
		case inside:
			medium = append(medium, "Within 10% of "+name+", which is usual for it.")
		case ranged:
			high = append(high, "Within 10% of "+name+", and outside its usual range.")
		default:
			high = append(high, "Within 10% of "+name+".")
		}
	}
	if l := f.Leak; l != nil {
		switch l.Stage {
		case stats.LeakSawtooth:
			high = append(high, fmt.Sprintf("It leaks: it climbed, its pods restarted or were killed (%s), and it climbs again.", plural(l.Restarts, "once", fmt.Sprintf("%d times", l.Restarts))))
		case stats.LeakAtCeiling:
			high = append(high, "It leaks: it climbed to a ceiling and stays there.")
		case stats.LeakArriving:
			high = append(high, "It leaks: it climbs, on course to its ceiling within 24 hours.")
		case stats.LeakClimbing:
			if l.ClimbFor >= th.LeakMediumAfter {
				medium = append(medium, fmt.Sprintf("It leaks: its floor has climbed for %s, %s or longer.", hoursWords(l.ClimbFor), hoursWords(th.LeakMediumAfter)))
			}
		}
	}
	hh, hm := h.signs()
	high, medium = append(high, hh...), append(medium, hm...)
	switch {
	case len(high) > 0:
		return Risk{RiskHigh, strings.Join(append(high, medium...), " ")}
	case len(medium) > 0:
		return Risk{RiskMedium, strings.Join(medium, " ")}
	}
	return Risk{RiskLow, lowWhy(f, p, ranged, inside, th) + " " + unharmedWords(h, limit != nil)}
}

// --- Expected for this workload (MX-68, MX-69; the owner, December 20 and
// 21, 2026) ---
//
// A person who marks an anomaly Expected for this workload concludes that
// it matters little: its risk is set to low, with who marked it and when.
// The app concludes the same by itself, with no AI, in three cases: a
// release of the workload at its onset whose new level holds, a person's
// Expected on the same object and check in the last 30 days for a move no
// larger, and a leak whose vCPU moved with it. A sign of harm always wins:
// none of them lowers an anomaly that harmed something, and harm seen
// later lifts a person's mark.

// ExpectedWords begin the reason of a risk concluded Expected for this
// workload, by a person or by the app. A person's dismissal of kind
// DismissNormal is said in the same words.
const ExpectedWords = "Expected for this workload"

// The figures of the app's conclusions (MX-69).
const (
	// releaseBefore and releaseAfter: a release that began from 30
	// minutes before a finding's onset to 5 minutes after it is the
	// onset's.
	releaseBefore = 30 * time.Minute
	releaseAfter  = 5 * time.Minute
	// markedWithin is how far back a person's Expected on the same object
	// and check counts, and markedMore how much further this move may go
	// than the value it was marked at.
	markedWithin = 30 * 24 * time.Hour
	markedMore   = 0.25
	// holdOver is the span over which a new level must hold: the last two
	// hours, or since its onset when that is shorter, at least holdLeast.
	// Its first and its last holdPart are compared, each by its median.
	holdOver  = 2 * time.Hour
	holdLeast = time.Hour
	holdPart  = 30 * time.Minute
	// holdShare is how far the last part may have moved on, the way the
	// finding moved, as a share of the first: 5%, the noise of a level.
	// A climbing kind (a leak, a rising floor) must not climb: 1%.
	holdShare      = 0.05
	holdShareClimb = 0.01
)

// ExpectedWhy is why a risk was concluded Expected for this workload,
// without ExpectedWords: "marked by Ada at 14:02."; false for a risk that
// was not.
func (r Risk) ExpectedWhy() (string, bool) {
	rest, ok := strings.CutPrefix(r.Reason, ExpectedWords+": ")
	return rest, ok && r.Level == RiskLow
}

// MarkedRisk is the risk of an anomaly a person marked Expected for this
// workload: low, with who marked it and when, in the console's time zone.
func MarkedRisk(d Dismissal, loc *time.Location) Risk {
	if loc == nil {
		loc = time.UTC
	}
	return Risk{RiskLow, fmt.Sprintf("%s: marked by %s at %s.", ExpectedWords, firstNonEmpty(d.By, "a person"), d.At.In(loc).Format("15:04"))}
}

// Expected is what the app concludes Expected for this workload by, read
// at a look; nil each when there is none.
type Expected struct {
	// Release is a release of the workload at the finding's onset, whose
	// new level holds.
	Release *Release
	// Marked is the latest person's Expected on the same object and check
	// in the last 30 days.
	Marked *Marked
}

// Release is a change of a workload: a rollout, a Helm revision or a
// planned change acted on it. Words name it ("Helm release query-engine revision
// 15", "the rollout of Deployment query-engine"), At is when it began.
type Release struct {
	Words string
	At    time.Time
}

// Marked is a person's earlier Expected: who, when, and the value and
// usual level its anomaly had.
type Marked struct {
	By              string
	At              time.Time
	Value, Baseline float64
}

// ConcludeRisk is RateRisk with the app's conclusions (MX-69): a finding
// rated above low with no sign of harm, every sign read, is low when
//
//   - it is a leak whose vCPU moved with it (Leak.FollowsVCPU, or its
//     other metric moved the same way): most likely its load, as the owner
//     put it, "cpu charts would not correlat to memory or thread leaks";
//   - a release of its workload began at its onset and its new level
//     holds (e.Release; levelHolds says what holds is);
//   - a person marked the same object and check Expected in the last 30
//     days, and this move goes no more than 25% further than that one's
//     value (e.Marked).
//
// The first that applies says why, in that order. Its limit is its
// finding's: on course to it is the trend lane's to raise, as a trend.
func ConcludeRisk(f stats.Finding, p *stats.Profile, h Harm, th stats.Thresholds, now time.Time, e Expected, loc *time.Location) Risk {
	r := RateRisk(f, p, h, th, now)
	if !mayConclude(r, h) {
		return r
	}
	if loc == nil {
		loc = time.UTC
	}
	switch {
	case leakFollows(f):
		return Risk{RiskLow, fmt.Sprintf("%s: %s moved with it: most likely its load, not a leak.", ExpectedWords, followerWords(f))}
	case e.Release != nil:
		return Risk{RiskLow, fmt.Sprintf("%s: it changed with %s at %s, and nothing was harmed.", ExpectedWords, e.Release.Words, e.Release.At.In(loc).Format("15:04"))}
	case e.Marked != nil && withinMarked(f, *e.Marked):
		return Risk{RiskLow, fmt.Sprintf("%s: %s marked the same on %s.", ExpectedWords, firstNonEmpty(e.Marked.By, "a person"), e.Marked.At.In(loc).Format("January 2"))}
	}
	return r
}

// mayConclude says whether a rating may be lowered by a conclusion: above
// low, with every sign of harm read and none found.
func mayConclude(r Risk, h Harm) bool {
	return r.Level != RiskLow && h.Read && h.Unread == "" && !h.Harmed()
}

// leakFollows says a leak's vCPU, or its other metric, moved with it.
func leakFollows(f stats.Finding) bool {
	if f.Kind != stats.FindingLeak {
		return false
	}
	return f.Leak != nil && f.Leak.FollowsVCPU || f.Together != nil && f.Together.Same
}

// followerWords name what moved with a leak: "its vCPU".
func followerWords(f stats.Finding) string {
	if f.Leak != nil && f.Leak.FollowsVCPU || f.Together == nil || f.Together.Other == "" {
		return "its vCPU"
	}
	return "its " + f.Together.Other
}

// withinMarked says a move goes no more than markedMore further than the
// one a person marked, the same way.
func withinMarked(f stats.Finding, m Marked) bool {
	up := f.Value >= f.Baseline
	if up != (m.Value >= m.Baseline) {
		return false
	}
	if up {
		return f.Value <= m.Value*(1+markedMore)
	}
	return f.Value >= m.Value*(1-markedMore)
}

// levelHolds says a finding's new level holds (MX-69): it does not keep
// moving. Over the last two hours, or since its onset when that is
// shorter and at least an hour, the median of its last half hour has moved
// on from that of its first, the way the finding moved, by no more than 5%
// of it; for a leak or a rising floor, by no more than 1%: it does not
// climb. A leak climbing to its ceiling within a day or climbing again
// after a restart, and a finding on course to its limit, do not hold.
func levelHolds(f stats.Finding, series []metrics.Point, now time.Time) bool {
	if l := f.Leak; l != nil && (l.Stage == stats.LeakArriving || l.Stage == stats.LeakSawtooth) {
		return false
	}
	if f.Kind == stats.FindingTrendToLimit || f.Arrives != nil {
		return false
	}
	from := now.Add(-holdOver)
	if f.Onset.After(from) {
		from = f.Onset
	}
	if now.Sub(from) < holdLeast {
		return false
	}
	var first, last []float64
	for _, pt := range series {
		if pt.T.Before(from) || pt.T.After(now) || math.IsNaN(pt.V) || math.IsInf(pt.V, 0) {
			continue
		}
		if pt.T.Before(from.Add(holdPart)) {
			first = append(first, pt.V)
		}
		if pt.T.After(now.Add(-holdPart)) {
			last = append(last, pt.V)
		}
	}
	if len(first) < 3 || len(last) < 3 {
		return false
	}
	a, b := stats.Median(first), stats.Median(last)
	on := b - a
	if f.Value < f.Baseline {
		on = -on
	}
	share := holdShare
	if f.Kind == stats.FindingLeak || f.Kind == stats.FindingRisingFloor {
		share = holdShareClimb
	}
	return on <= share*math.Abs(a)
}

// stalledShare is how far vCPU and memory must both have fallen, as a
// share of their level, to be near zero: a workload that may have stalled
// (MX-61).
const stalledShare = 0.9

// lowWhy says what a finding with nothing harmed is: the likeliest reason
// first (its load, its replicas, its leak not yet long, its history), else
// what it left.
func lowWhy(f stats.Finding, p *stats.Profile, ranged, inside bool, th stats.Thresholds) string {
	if t := f.Together; t != nil && t.Same {
		own, other := metricWords(f), firstNonEmpty(t.Other, "its other metric")
		switch {
		case t.Change <= -stalledShare && f.Baseline > 0 && f.Value <= (1-stalledShare)*f.Baseline:
			return fmt.Sprintf("%s and %s fell together to near zero while its pods run: it may have stalled.", upperFirst(own), other)
		case t.Change < 0:
			return fmt.Sprintf("%s and %s fell together: most likely its load.", upperFirst(own), other)
		default:
			return fmt.Sprintf("%s and %s rose together: most likely its load.", upperFirst(own), other)
		}
	}
	if pe := f.Peers; pe != nil && pe.Of >= 2 && pe.Showing == pe.Of {
		return fmt.Sprintf("All %d replicas show it: its load or a change.", pe.Of)
	}
	if l := f.Leak; l != nil && l.Stage == stats.LeakClimbing {
		return fmt.Sprintf("Its floor has climbed for %s, under the %s that rate a leak medium.", hoursWords(l.ClimbFor), hoursWords(th.LeakMediumAfter))
	}
	if p == nil && f.Profile == "" {
		return "No usual range to compare with yet."
	}
	if p == nil && f.Profile == stats.ProfileTooLittleHistory || p != nil && p.Kind == stats.ProfileTooLittleHistory {
		return "Too little history to judge it by: only a sign of harm rates it above low."
	}
	if days := profileDays(p); th.ProfileDays > 0 && days >= 0 && days < th.ProfileDays {
		return fmt.Sprintf("Its profile has %s of history, under the %d needed: only a sign of harm rates it above low.", plural(days, "1 day", fmt.Sprintf("%d days", days)), th.ProfileDays)
	}
	switch f.Kind {
	case stats.FindingConstantBreak:
		return "It changed from a value that had been constant."
	case stats.FindingRateAboveHistory:
		return "Its hourly rate is above any in its history."
	case stats.FindingSeasonalDeparture:
		return "Away from the same hour on earlier days."
	}
	switch {
	case inside:
		return "Inside its usual range."
	case ranged && f.Value > p.Median:
		return "Above its usual range."
	case ranged:
		return "Below its usual range."
	}
	return "No usual range to compare with yet."
}

// unharmedWords say what was looked at, and that nothing was harmed.
func unharmedWords(h Harm, limited bool) string {
	s := "Nothing was harmed: "
	if limited {
		s += "its limit is not near, and "
	}
	s += "no vCPU throttling, restart, out-of-memory kill, node pressure or open alert was found on it."
	if !h.Read || h.Unread != "" {
		s += " (" + upperFirst(firstNonEmpty(h.Unread, "the signs of harm were not read")) + ".)"
	}
	return s
}

// metricWords name a finding's metric as a person says it: vCPU, memory,
// the threads of the process, its sockets, its open files; "it" for
// another.
func metricWords(f stats.Finding) string {
	s := strings.ToLower(f.Check + " " + f.Metric)
	switch {
	case strings.Contains(s, "cpu"):
		return "vCPU"
	case strings.Contains(s, "memory"):
		return "memory"
	case strings.Contains(s, "workload.threads"), strings.Contains(s, "container_threads"):
		return "the threads of the process"
	case strings.Contains(s, "workload.sockets"), strings.Contains(s, "container_sockets"):
		return "its sockets"
	case strings.Contains(s, "workload.open-files"), strings.Contains(s, "container_file_descriptors"):
		return "its open files"
	}
	return "it"
}

// profileDays is how many whole days of history a profile has; -1 when
// it has none or does not say.
func profileDays(p *stats.Profile) int {
	if p == nil || p.HistoryStart.IsZero() || p.HistoryEnd.Before(p.HistoryStart) {
		return -1
	}
	return int(p.HistoryEnd.Sub(p.HistoryStart) / (24 * time.Hour))
}

// hoursWords say a span in hours: "7 hours", "1 hour".
func hoursWords(d time.Duration) string {
	n := int(d / time.Hour)
	return plural(n, "1 hour", fmt.Sprintf("%d hours", n))
}

func upperFirst(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' || strings.HasPrefix(s, "vCPU") {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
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
