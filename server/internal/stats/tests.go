package stats

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// The tests' settings (decisions 4 and 7 to 10).
const (
	// ShiftSpread and NoisyShiftSpread are how many of the profile's
	// spreads a level must move by (decision 4), and ShiftShare the least
	// share of the level.
	ShiftSpread      = 4.0
	NoisyShiftSpread = 6.0
	ShiftShare       = 0.10
	// Held is how long a shift, a departure or a flat top must last: 15
	// minutes, 3 steady looks.
	Held = 15 * time.Minute
	// LevelWarmUp is how long after a pod's start its points are left out
	// of a level (after M3): as long as a shift must be held, so that a
	// cold start alone can never be held long enough to be one, and three
	// steady looks, longer than most programs take to fill their caches.
	LevelWarmUp = 15 * time.Minute
	// DepartureSpread is how many spreads of the same-hour residuals a
	// seasonal departure needs, against at least DepartureDays earlier
	// days.
	DepartureSpread = 4.0
	DepartureDays   = 3
	// FlatShare is the standard deviation, as a share of the mean, under
	// which a series is flat; FlatLimitShare the share of a known limit a
	// flat top must reach.
	FlatShare      = 0.01
	FlatLimitShare = 0.95
	// warmUp is the least time after a pod's start whose floors are
	// dropped; it is at least two cycles.
	warmUp = 10 * time.Minute
	// sameSlope is how far a sibling's slope may be from the object's and
	// still be the same (±50%).
	sameSlope = 0.5
	// restartRise is the least rise, as a share of where it began, of a
	// segment of floors that a fall back can end: a restart.
	restartRise = 0.10
	// GapTimes is how many times its longest gap a series must stay away
	// from its median, and at least AwayAtLeast, not to be coming back
	// (decision 9).
	GapTimes    = 3
	AwayAtLeast = time.Hour
	// RaiseWithin is the latest central arrival of a trend that fires, and
	// ErrorWithin the arrival that makes it an error (decision 20).
	RaiseWithin = 24 * time.Hour
	ErrorWithin = time.Hour
	// FloorShare is the least a rising floor must rise over its floors'
	// span, as a share of where its line began, unless it reaches a known
	// limit within FloorWithin at its central slope: a floor that creeps
	// up by kilobytes is not a leak worth raising.
	FloorShare  = 0.05
	FloorWithin = 7 * 24 * time.Hour
	// LimitShare is the least share of a known limit a level shift must
	// move by: a step a person would not act on is not raised. The least
	// move in the series' own unit is the thresholds' (MX-62).
	LimitShare = 0.05
	// farArrival is the latest arrival told: a time.Duration holds about
	// 292 years, and an arrival beyond it would wrap round to the past.
	farArrival = 100 * 365 * 24 * time.Hour
)

// Severities of a trend's finding (decision 20).
const (
	SeverityWarning = "warning"
	SeverityError   = "error"
)

// Tests are the tests by their kind, the names a signature's detector and
// metric_anomalies.finding_kind use: the eight of M3, and the leak test
// (MX-63), which only the catalogue runs.
var Tests = map[string]TestFunc{
	FindingConstantBreak:     ConstantBreak,
	FindingRateAboveHistory:  RateAboveHistory,
	FindingSeasonalDeparture: SeasonalDeparture,
	FindingLevelShift:        LevelShift,
	FindingRisingFloor:       RisingFloor,
	FindingNotComingBack:     NotComingBack,
	FindingFlatTop:           FlatTop,
	FindingTrendToLimit:      TrendToLimit,
	FindingLeak:              LeakTest,
}

// prep is what a test reads of its input: the points since the last
// change, the moments pods began, and the change.
type prep struct {
	in     Input
	now    time.Time
	points []metrics.Point
	floors []metrics.Point
	peers  []metrics.Series
	// starts are the moments a sibling's series began after the others,
	// read before the cut: a pod that started. started is each peer's, by
	// its index in peers, zero for one that was there from the first.
	starts  []time.Time
	started []time.Time
	change  *Span
	u       unit
	// th are the detection's thresholds (MX-60 to MX-65).
	th Thresholds
	// peerFloors are Input.PeerFloors past the last change.
	peerFloors []metrics.Series
}

// prepare reads an input as every test does (decision 21): while a change
// is under way nothing is judged; afterwards only the points since it are
// read, and the change is named.
func prepare(in Input) (prep, *Result) {
	p := prep{in: in, now: in.Now, th: in.Thresholds.orDefault()}
	name := in.Metric
	if name == "" {
		name = in.Query
	}
	p.u = unitFor(in.Unit, name)
	points, floors := clean(in.Points), clean(in.Floors)
	if p.now.IsZero() {
		for _, s := range [][]metrics.Point{points, floors} {
			if len(s) > 0 && s[len(s)-1].T.After(p.now) {
				p.now = s[len(s)-1].T
			}
		}
	}
	points, floors = until(points, p.now), until(floors, p.now)
	if len(points) == 0 && len(floors) == 0 {
		return p, &Result{State: NoData, Reason: "no data: the series has no points"}
	}
	for i, c := range in.Changes {
		if !c.From.After(p.now) && (c.To.IsZero() || !c.To.Before(p.now)) {
			return p, &Result{State: Fine, Reason: "held while " + changeName(in, &in.Changes[i]) + " is under way"}
		}
	}
	var cut time.Time
	for i, c := range in.Changes {
		if c.To.After(cut) && !c.To.After(p.now) {
			cut, p.change = c.To, &in.Changes[i]
		}
	}
	earliest := time.Time{}
	note := func(s []metrics.Point) {
		if len(s) > 0 && (earliest.IsZero() || s[0].T.Before(earliest)) {
			earliest = s[0].T
		}
	}
	note(points)
	note(floors)
	peers := make([]metrics.Series, 0, len(in.Peers))
	for _, s := range in.Peers {
		ps := until(clean(s.Points), p.now)
		note(ps)
		peers = append(peers, metrics.Series{Labels: s.Labels, Points: ps})
	}
	p.started = make([]time.Time, len(peers))
	for i, s := range peers {
		if len(s.Points) == 0 {
			continue
		}
		slack := 2 * max(stepOf(s.Points), in.Scrape)
		if s.Points[0].T.After(earliest.Add(slack)) {
			p.starts = append(p.starts, s.Points[0].T)
			p.started[i] = s.Points[0].T
		}
	}
	pf := make([]metrics.Series, 0, len(in.PeerFloors))
	for _, s := range in.PeerFloors {
		pf = append(pf, metrics.Series{Labels: s.Labels, Points: until(clean(s.Points), p.now)})
	}
	if !cut.IsZero() {
		points, floors = since(points, cut), since(floors, cut)
		for i := range peers {
			peers[i].Points = since(peers[i].Points, cut)
		}
		for i := range pf {
			pf[i].Points = since(pf[i].Points, cut)
		}
	}
	p.points, p.floors, p.peers, p.peerFloors = points, floors, peers, pf
	return p, nil
}

// settled are the points a level is judged on: at a moment within
// LevelWarmUp of a pod's start (its series' first point, as for the
// floors), the median of the other pods then, and no point when every pod
// is starting. A cold start below the usual level is then neither a new
// level nor where one began. left is how many pods' warm-ups were left
// out.
func (p prep) settled() (out []metrics.Point, left int) {
	if len(p.starts) == 0 || len(p.points) == 0 {
		return p.points, 0
	}
	tol := max(stepOf(p.points), p.in.Scrape) / 2
	seen := make([]bool, len(p.peers))
	out = make([]metrics.Point, 0, len(p.points))
	for _, pt := range p.points {
		if !p.warming(pt.T, LevelWarmUp) {
			out = append(out, pt)
			continue
		}
		var others []float64
		for i, s := range p.peers {
			v, ok := valueNear(s.Points, pt.T, tol)
			if !ok {
				continue
			}
			if st := p.started[i]; !st.IsZero() && !pt.T.Before(st) && !pt.T.After(st.Add(LevelWarmUp)) {
				if !seen[i] {
					seen[i] = true
					left++
				}
				continue
			}
			others = append(others, v)
		}
		if len(others) > 0 {
			out = append(out, metrics.Point{T: pt.T, V: Median(others)})
		}
	}
	return out, left
}

// warmWords says in a basis that pods' warm-ups were left out.
func warmWords(left int) string {
	switch left {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("; the first %s of a pod that started left out", duration(LevelWarmUp))
	}
	return fmt.Sprintf("; the first %s of %d pods that started left out", duration(LevelWarmUp), left)
}

func changeName(in Input, c *Span) string {
	if in.ChangeWords != "" {
		return in.ChangeWords
	}
	if c != nil {
		return "the change at " + clock(c.From)
	}
	return "a change"
}

// finding is a finding of kind on what the input is about, its window
// from from to the look.
func (p prep) finding(kind string, from time.Time) *Finding {
	f := &Finding{Kind: kind, Check: p.in.Check, Object: p.in.Object, Metric: p.in.Metric, Query: p.in.Query,
		Window: Span{From: from, To: p.now}}
	if p.in.Profile != nil {
		f.Profile = p.in.Profile.Kind
	}
	return f
}

// coincide names the change a finding coincides with: one that ended
// within slack before its onset.
func (p prep) coincide(f *Finding, slack time.Duration) {
	if p.change != nil && !f.Onset.After(p.change.To.Add(slack)) {
		f.CoincidesWith = changeName(p.in, p.change)
	}
}

func fired(f *Finding) Result { return Result{State: Fired, Reason: f.Detail, Finding: f} }

func fine(format string, a ...any) Result {
	return Result{State: Fine, Reason: fmt.Sprintf(format, a...)}
}

// usable says a profile has the history its numbers stand for.
func usable(pr *Profile) bool {
	return pr != nil && pr.Kind != "" && pr.Kind != ProfileTooLittleHistory && pr.Samples > 0
}

// tooLittle is the answer of a test that needs a profile it does not
// have.
func tooLittle(pr *Profile) Result {
	if pr == nil {
		return Result{State: NoData, Reason: "no profile yet"}
	}
	return Result{State: NoData, Reason: "too little history: " + duration(pr.HistoryEnd.Sub(pr.HistoryStart)-pr.Excluded)}
}

func historyWords(pr *Profile) string {
	return duration(pr.HistoryEnd.Sub(pr.HistoryStart)-pr.Excluded) + " of history"
}

// ConstantBreak: a series whose profile is constant reads another value
// (the profile's own test; M2's fast lane asks it in PromQL).
func ConstantBreak(in Input) Result {
	p, r := prepare(in)
	if r != nil {
		return *r
	}
	pr := in.Profile
	if !usable(pr) {
		return tooLittle(pr)
	}
	if pr.Kind != ProfileConstant || pr.Constant == nil {
		return fine("its profile is %s, not constant", pr.Kind)
	}
	if len(p.points) == 0 {
		return fine("no points since %s", changeName(in, p.change))
	}
	c := *pr.Constant
	tol := 1e-9 * math.Max(1, math.Abs(c))
	at := -1
	for i, pt := range p.points {
		if math.Abs(pt.V-c) > tol {
			at = i
			break
		}
	}
	last := p.points[len(p.points)-1]
	if at < 0 {
		return fine("still %s", value(c, p.u))
	}
	f := p.finding(FindingConstantBreak, p.points[0].T)
	f.Onset, f.Value, f.Baseline = p.points[at].T, last.V, c
	f.Detail = fmt.Sprintf("%s was %s over its whole history and read %s at %s; it reads %s now.",
		in.Metric, value(c, p.u), value(p.points[at].V, p.u), clock(f.Onset), value(last.V, p.u))
	f.Basis = fmt.Sprintf("constant at %s over %s; the first other value at %s", value(c, p.u), historyWords(pr), clock(f.Onset))
	p.coincide(f, Held)
	return fired(f)
}

// RateAboveHistory: a quiet counter's increase over the last hour is above
// the greatest of any hour of its history, and above 0 (decision 10).
func RateAboveHistory(in Input) Result {
	p, r := prepare(in)
	if r != nil {
		return *r
	}
	pr := in.Profile
	if !usable(pr) {
		return tooLittle(pr)
	}
	if !pr.Counter {
		return fine("not a counter")
	}
	from := p.now.Add(-time.Hour)
	hour := since(p.points, from)
	// The increase runs from the last point before the hour, unless points
	// are missing there: what the counter rose by while the store did not
	// scrape is not the hour's, and the profile counts no such step either
	// (HourlyIncrease).
	if before := until(p.points, from); len(before) > 0 && from.Sub(before[len(before)-1].T) <= 2*stepOf(p.points) {
		hour = append([]metrics.Point{before[len(before)-1]}, hour...)
	}
	if len(hour) < 2 {
		return fine("too few points in the last hour")
	}
	inc := increase(hour)
	if inc <= 0 || inc <= pr.MaxHourlyIncrease {
		return fine("rose by %s in the last hour; at most %s in an hour of its history", number(inc), number(pr.MaxHourlyIncrease))
	}
	if r := p.tooSmallHere("above its highest hourly increase by", inc-pr.MaxHourlyIncrease); r != nil {
		return *r
	}
	onset := hour[len(hour)-1].T
	for i := 1; i < len(hour); i++ {
		if hour[i].V != hour[i-1].V {
			onset = hour[i].T
			break
		}
	}
	f := p.finding(FindingRateAboveHistory, hour[0].T)
	f.Onset, f.Value, f.Baseline = onset, inc, pr.MaxHourlyIncrease
	f.Detail = fmt.Sprintf("%s rose by %s in the last hour, more than in any hour of its %s (at most %s).",
		in.Metric, value(inc, p.u), historyWords(pr), value(pr.MaxHourlyIncrease, p.u))
	f.Basis = fmt.Sprintf("increase of %s in the hour to %s, above its highest hourly increase of %s and above 0; first rise at %s",
		value(inc, p.u), clock(p.now), value(pr.MaxHourlyIncrease, p.u), clock(onset))
	p.coincide(f, Held)
	return fired(f)
}

// SeasonalDeparture: the series is at least 4 spreads of the same-hour
// residuals away from the same moment on at least 3 earlier days, for 15
// minutes (decision 4). The earlier days are in its points, or read apart
// (Input.Earlier, after M3).
func SeasonalDeparture(in Input) Result {
	p, r := prepare(in)
	if r != nil {
		return *r
	}
	pr := in.Profile
	if !usable(pr) {
		return tooLittle(pr)
	}
	if pr.Season <= 0 {
		return fine("its profile is %s: it follows no season", pr.Kind)
	}
	season := pr.Season
	cur, left := p.settled()
	step := stepOf(cur)
	if step <= 0 {
		return fine("too few points")
	}
	// The earlier seasons read apart come before the window's own points.
	pts := cur
	if early := until(clean(in.Earlier), cur[0].T.Add(-1)); len(early) > 0 {
		pts = make([]metrics.Point, 0, len(early)+len(cur))
		pts = append(append(pts, early...), cur...)
	}
	tol := step / 2
	// earlier are the values of the earlier seasons at the moment t.
	earlier := func(t time.Time) []float64 {
		var out []float64
		for k := 1; ; k++ {
			at := t.Add(-time.Duration(k) * season)
			if len(pts) == 0 || at.Before(pts[0].T.Add(-tol)) {
				return out
			}
			if v, ok := valueNear(pts, at, tol); ok {
				out = append(out, v)
			}
		}
	}
	// The spread: each earlier day's value at the moments of the last
	// hour, less the median of the other earlier days then.
	var residuals, levels []float64
	for _, pt := range since(pts, p.now.Add(-time.Hour)) {
		days := earlier(pt.T)
		if len(days) < DepartureDays {
			continue
		}
		levels = append(levels, Median(days))
		for k := range days {
			others := make([]float64, 0, len(days)-1)
			others = append(others, days[:k]...)
			others = append(others, days[k+1:]...)
			residuals = append(residuals, days[k]-Median(others))
		}
	}
	if len(levels) == 0 {
		why := fmt.Sprintf("fewer than %d earlier days to compare with", DepartureDays)
		if need := time.Duration(DepartureDays) * season; !in.Reach.IsZero() && in.Reach.After(p.now.Add(-need)) {
			why += fmt.Sprintf(": the store reaches back %s, and they need %s", duration(p.now.Sub(in.Reach)), duration(need))
		}
		return fine("%s", why)
	}
	level := Median(levels)
	spread := math.Max(MAD(residuals), math.Max(0.01*math.Abs(level), 1e-12))
	// departs gives a point's distance from its earlier days, in spreads
	// signed; false when it has too few earlier days.
	departs := func(pt metrics.Point) (float64, float64, bool) {
		days := earlier(pt.T)
		if len(days) < DepartureDays {
			return 0, 0, false
		}
		m := Median(days)
		return (pt.V - m) / spread, m, true
	}
	// The last 15 minutes, both ends: three looks after the first. A lane
	// looks a little after its last step, so they end at the last point.
	end := p.now
	if last := pts[len(pts)-1].T; last.Before(end) {
		end = last
	}
	recent := pts[searchTime(pts, end.Add(-Held)):]
	if len(recent) < 2 || recent[len(recent)-1].T.Sub(recent[0].T) < Held-step/2 {
		return fine("too few points in the last %s", duration(Held))
	}
	side := 0.0
	var expected float64
	for _, pt := range recent {
		z, m, ok := departs(pt)
		if !ok || math.Abs(z) < DepartureSpread || (side != 0 && sgn(z) != side) {
			return fine("within %s spreads of the same hour on earlier days", number(DepartureSpread))
		}
		side, expected = sgn(z), m
	}
	onset := recent[0].T
	before := until(cur, recent[0].T.Add(-1))
	for i := len(before) - 1; i >= 0; i-- {
		z, _, ok := departs(before[i])
		if !ok || math.Abs(z) < DepartureSpread || sgn(z) != side {
			break
		}
		onset = before[i].T
	}
	last := recent[len(recent)-1]
	if r := p.tooSmall("away from its usual at this hour by", last.V-expected); r != nil {
		return *r
	}
	days := len(earlier(last.T))
	f := p.finding(FindingSeasonalDeparture, cur[0].T)
	f.Onset, f.Value, f.Baseline = onset, last.V, expected
	way := "above"
	if side < 0 {
		way = "below"
	}
	f.Detail = fmt.Sprintf("%s is %s, %s its usual %s at this hour on the %d earlier days, since %s.",
		in.Metric, value(last.V, p.u), way, value(expected, p.u), days, clock(onset))
	f.Basis = fmt.Sprintf("%s at least %s × the spread of the same hour on %d earlier days (spread %s, now %s ×)",
		duration(p.now.Sub(onset)), number(DepartureSpread), days, value(spread, p.u), number(math.Abs(last.V-expected)/spread)) + warmWords(left)
	p.coincide(f, Held)
	return fired(f)
}

// valueNear is the value of the point nearest t, within tol.
func valueNear(points []metrics.Point, t time.Time, tol time.Duration) (float64, bool) {
	i := searchTime(points, t)
	best, ok := 0.0, false
	bestGap := tol + 1
	for _, j := range []int{i - 1, i} {
		if j < 0 || j >= len(points) {
			continue
		}
		gap := points[j].T.Sub(t)
		if gap < 0 {
			gap = -gap
		}
		if gap <= tol && gap < bestGap {
			best, ok, bestGap = points[j].V, true, gap
		}
	}
	return best, ok
}

// searchTime is the index of the first point at or after t.
func searchTime(points []metrics.Point, t time.Time) int {
	lo, hi := 0, len(points)
	for lo < hi {
		m := (lo + hi) / 2
		if points[m].T.Before(t) {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return lo
}

// LevelShift: the series moved to a new level and stayed there 15
// minutes, by at least max(4 spreads, 10% of the level) from its usual
// level, 6 spreads for a noisy profile (decisions 3 and 4), and outside
// its usual range (after M3). The usual level, spread and range are the
// profile's, of a day's history or more: its median, MAD and 1st to 99th
// percentiles. The last 15 minutes must be beyond them, and the onset is
// Pettitt's change point where what follows it is shifted (else where the
// series left its usual level). With no usable profile there is no usual
// range to leave, and nothing is raised. A pod's first 15 minutes are left
// out of the level and of its change point.
func LevelShift(in Input) Result {
	p, r := prepare(in)
	if r != nil {
		return *r
	}
	pr := in.Profile
	if !usable(pr) {
		return tooLittle(pr)
	}
	if pr.Kind == ProfileConstant {
		return fine("its profile is constant: any change is a constant break")
	}
	pts, left := p.settled()
	if len(pts) < TrendMinPoints {
		return fine("too few points: %d", len(pts))
	}
	vs := valuesOf(pts)
	first, _, pv := Pettitt(vs)
	changed := pv < TrendAlpha
	base, spread := pr.Median, pr.MAD
	times := ShiftSpread
	if pr.Kind == ProfileNoisy {
		times = NoisyShiftSpread
	}
	need := shiftNeed(times*spread, base, in.Limit)
	least := "at least " + number(ShiftShare*100) + "% of the level"
	if need <= 0 {
		// A series at 0 nearly always has no level and no spread to
		// measure a move by: it is measured by the furthest it went.
		need = ShiftShare * math.Max(math.Abs(pr.Min), math.Abs(pr.Max))
		least = "at least " + number(ShiftShare*100) + "% of the furthest it went"
	}
	recentPts := since(pts, p.now.Add(-Held))
	if len(recentPts) == 0 {
		return fine("no points in the last %s past a pod's first %s", duration(Held), duration(LevelWarmUp))
	}
	recent := Median(valuesOf(recentPts))
	side := sgn(recent - base)
	if recent == base || math.Abs(recent-base) < need {
		return fine("moved by %s, under the %s it needs", value(math.Abs(recent-base), p.u), value(need, p.u))
	}
	if inRange(*pr, recent) {
		return fine("at %s, within its usual range of %s", value(recent, p.u), rangeWords(*pr, p.u))
	}
	if r := p.tooSmall("moved by", recent-base); r != nil {
		return *r
	}
	// The onset is Pettitt's change point where what follows it is
	// shifted and what precedes it is not; otherwise the start of the
	// points beyond half the need on the same side, up to now. Once a held
	// shift's start has left the window, every point is shifted and
	// Pettitt, which favours the ends, places its change at a little noise
	// near now: taken as the onset, the shift was "held only" minutes, and
	// ended and was raised again every few looks (MX-64).
	var onset time.Time
	if after := vs[first:]; first > 0 && sgn(Median(after)-base) == side && math.Abs(Median(after)-base) >= need &&
		(sgn(Median(vs[:first])-base) != side || math.Abs(Median(vs[:first])-base) < need) {
		onset = pts[first].T
	} else {
		i := len(pts) - 1
		for i > 0 && sgn(pts[i-1].V-base) == side && math.Abs(pts[i-1].V-base) >= need/2 {
			i--
		}
		onset, changed = pts[i].T, false
	}
	// The onset is the first point of the new level: a change point read
	// by ranks can fall a little before it, where the usual level was
	// itself high or low.
	for i := searchTime(pts, onset); i < len(pts); i++ {
		if d := pts[i].V - base; sgn(d) == side && math.Abs(d) >= need/2 {
			onset = pts[i].T
			break
		}
	}
	after := since(pts, onset.Add(-1))
	if p.now.Sub(onset) < Held || len(after) < 3 {
		return fine("a change at %s, held only %s", clock(onset), duration(p.now.Sub(onset)))
	}
	level := Median(valuesOf(after))
	delta := level - base
	if math.Abs(delta) < need {
		return fine("moved by %s, under the %s it needs", value(math.Abs(delta), p.u), value(need, p.u))
	}
	if sgn(delta) != side {
		return fine("moved at %s, and is back within %s of its usual level", clock(onset), value(need, p.u))
	}
	if r := p.tooSmall("moved by", delta); r != nil {
		return *r
	}
	f := p.finding(FindingLevelShift, pts[0].T)
	f.Onset, f.Value, f.Baseline = onset, level, base
	when := "at " + clock(onset)
	if onset.Equal(pts[0].T) {
		when = "by " + clock(onset)
	}
	f.Detail = fmt.Sprintf("The level moved from %s to %s %s and has stayed there for %s.",
		value(base, p.u), value(level, p.u), when, duration(p.now.Sub(onset)))
	spreads := "its usual spread is 0"
	if spread > 0 {
		spreads = fmt.Sprintf("the move is %s × the usual spread (needs %s)", number(math.Abs(delta)/spread), number(times))
	}
	test := "change point test " + pWords(pv)
	if !changed {
		test = "the change point test does not place it yet (" + pWords(pv) + "), so the onset is where it left its usual level"
	}
	if lim := in.Limit; lim != nil && !lim.Below && lim.Value > 0 {
		least += " and " + number(LimitShare*100) + "% of " + limitWords(*lim, p.u)
	}
	if _, words := p.least(); words != "" {
		least += " and " + words
	}
	way := "above"
	if side < 0 {
		way = "below"
	}
	f.Basis = fmt.Sprintf("median %s since %s against a usual %s (its profile's, over %s); %s and %s; the last %s %s its usual range of %s; %s%s",
		value(level, p.u), clock(onset), value(base, p.u), historyWords(pr), spreads, least, duration(Held), way, rangeWords(*pr, p.u), test, warmWords(left))
	p.coincide(f, Held)
	return fired(f)
}

// shiftNeed is the least move of a level shift: its spreads, ShiftShare
// of its level and LimitShare of a known limit above it. The least move in
// its unit (prep.least, MX-62) is asked apart, so that its reason says so.
func shiftNeed(spreads, base float64, lim *Limit) float64 {
	need := math.Max(spreads, ShiftShare*math.Abs(base))
	if lim != nil && !lim.Below && lim.Value > 0 {
		need = math.Max(need, LimitShare*lim.Value)
	}
	return need
}

// NotComingBack: the series has not crossed its profile's median for more
// than 3 times the longest it went without before, and at least an hour
// (decision 9), and the level it stays at is outside its usual range, the
// profile's 1st to 99th percentile (after M3). With no usable profile it
// says no data.
func NotComingBack(in Input) Result {
	p, r := prepare(in)
	if r != nil {
		return *r
	}
	pr := in.Profile
	if !usable(pr) {
		return tooLittle(pr)
	}
	if pr.LongestMedianGap <= 0 {
		return fine("its profile has no gap from its median to compare with")
	}
	pts, left := p.settled()
	switch {
	case len(p.points) == 0:
		return fine("no points since %s", changeName(in, p.change))
	case len(pts) == 0:
		return fine("no points past a pod's first %s", duration(LevelWarmUp))
	}
	m := pr.Median
	last := pts[len(pts)-1]
	side := sgn(last.V - m)
	if side == 0 {
		return fine("at its median now")
	}
	i := len(pts) - 1
	for i > 0 && sgn(pts[i-1].V-m) == side {
		i--
	}
	onset := pts[i].T
	away := p.now.Sub(onset)
	need := max(time.Duration(GapTimes)*pr.LongestMedianGap, AwayAtLeast)
	if away <= need {
		return fine("away from its median for %s; it needs %s", duration(away), duration(need))
	}
	// The level it stays at must be outside its usual range (after M3):
	// one that settled a little above or below its median, within the
	// range, has come back to what it usually is.
	level := Median(valuesOf(pts[i:]))
	if inRange(*pr, level) {
		return fine("away from its median for %s, at %s, within its usual range of %s",
			duration(away), value(level, p.u), rangeWords(*pr, p.u))
	}
	if r := p.tooSmall("away from its median by", level-m); r != nil {
		return *r
	}
	way := "above"
	if side < 0 {
		way = "below"
	}
	f := p.finding(FindingNotComingBack, pts[0].T)
	f.Onset, f.Value, f.Baseline = onset, last.V, m
	known := "since " + clock(onset)
	if i == 0 {
		known = "since at least " + clock(onset)
	}
	f.Detail = fmt.Sprintf("It has stayed %s its usual %s for %s, %s; the longest it stayed away before was %s.",
		way, value(m, p.u), duration(away), known, duration(pr.LongestMedianGap))
	f.Basis = fmt.Sprintf("no crossing of its median (%s) %s: %s, more than %d × its longest gap of %s and at least %s; at %s, %s its usual range of %s",
		value(m, p.u), known, duration(away), GapTimes, duration(pr.LongestMedianGap), duration(AwayAtLeast),
		value(level, p.u), way, rangeWords(*pr, p.u)) + warmWords(left)
	p.coincide(f, Held)
	return fired(f)
}

// FlatTop: over max(15 minutes, one cycle) the series' standard deviation
// is under 1% of its mean, and its level is at least the profile's 99th
// percentile or 95% of a known limit (decision 7).
func FlatTop(in Input) Result {
	p, r := prepare(in)
	if r != nil {
		return *r
	}
	pr := in.Profile
	window := Held
	if pr != nil && pr.Cycle > window {
		window = pr.Cycle
	}
	pts := p.points
	step := stepOf(pts)
	recent := since(pts, p.now.Add(-window))
	if len(recent) < 3 || recent[len(recent)-1].T.Sub(recent[0].T) < window-step {
		return fine("too few points in the last %s", duration(window))
	}
	vs := valuesOf(recent)
	mean, sd := meanSD(vs)
	if mean == 0 || sd >= FlatShare*math.Abs(mean) {
		return fine("not flat: its spread is %s of its level", percent(sd, mean))
	}
	lim := in.Limit
	atLimit := lim != nil && !lim.Below && lim.Value > 0 && mean >= FlatLimitShare*lim.Value
	moves := usable(pr) && pr.Kind != ProfileConstant && pr.Kind != ProfileQuietCounter && pr.MAD >= FlatShare*math.Abs(pr.Median)
	var high float64
	if moves {
		_, high, _ = UsualRange(*pr)
	}
	atHigh := moves && mean >= high
	if !atLimit && !atHigh {
		switch {
		case lim == nil && !moves:
			return fine("flat at %s, with no known limit and no history that moves to compare with", value(mean, p.u))
		default:
			return fine("flat at %s, below its limit and its usual highest", value(mean, p.u))
		}
	}
	// Flat at its usual highest, not at a limit: that is a move from its
	// usual level, which must be of a size to act on (MX-62).
	if !atLimit {
		if r := p.tooSmall("flat at its usual highest, above its usual level by", mean-pr.Median); r != nil {
			return *r
		}
	}
	band := math.Max(3*sd, FlatShare*math.Abs(mean))
	onset := recent[0].T
	before := until(pts, recent[0].T.Add(-1))
	for i := len(before) - 1; i >= 0 && math.Abs(before[i].V-mean) <= band; i-- {
		onset = before[i].T
	}
	f := p.finding(FindingFlatTop, pts[0].T)
	f.Onset, f.Value = onset, mean
	switch {
	case usable(pr):
		f.Baseline = pr.Median
	case len(before) > 0:
		f.Baseline = Median(valuesOf(until(before, onset.Add(-1))))
	}
	var where, basis string
	if atLimit {
		f.Limit = lim
		where = "at its limit of " + value(lim.Value, p.u)
		if lim.Text != "" {
			where = "at " + lim.Text
		}
		basis = fmt.Sprintf("at %s of its limit (needs %s)", percent(mean, lim.Value), number(FlatLimitShare*100)+"%")
	} else {
		where = "at the highest it reached in " + historyWords(pr)
		basis = fmt.Sprintf("at or above its 99th percentile of %s (%s)", historyWords(pr), value(pr.High, p.u))
		if _, _, widened := UsualRange(*pr); widened {
			basis = fmt.Sprintf("at or above the top of its usual range over %s (%s: its 99th percentile, widened as its profile is noisy)",
				historyWords(pr), value(high, p.u))
		}
	}
	f.Detail = fmt.Sprintf("Flat at %s for %s, %s.", value(mean, p.u), duration(p.now.Sub(onset)), where)
	f.Basis = fmt.Sprintf("spread %s of its level over the last %s (under %s); %s", percent(sd, mean), duration(window), number(FlatShare*100)+"%", basis)
	p.coincide(f, Held)
	return fired(f)
}

func meanSD(xs []float64) (float64, float64) {
	var mean float64
	for _, x := range xs {
		mean += x
	}
	mean /= float64(len(xs))
	var v float64
	for _, x := range xs {
		v += (x - mean) * (x - mean)
	}
	return mean, math.Sqrt(v / float64(len(xs)))
}

// percent says a as a share of b: 0.4%, 100%.
func percent(a, b float64) string {
	if b == 0 {
		return "—"
	}
	return number(math.Abs(a/b)*100) + "%"
}

// floors is what the floor tests read: the floors given, else the points'
// own lowest in each period, with those within the warm-up of a pod's
// start dropped (decision 8). period is the cycle, or NoCycleFloor and
// noCycle when the profile has none.
type floors struct {
	points  []metrics.Point
	period  time.Duration
	noCycle bool
	dropped int
}

func (p prep) floorsOf(below bool) floors {
	var fl floors
	if pr := p.in.Profile; pr != nil && pr.Cycle > 0 {
		fl.period = pr.Cycle
	}
	fl.points = p.floors
	if len(fl.points) == 0 {
		if fl.period == 0 {
			fl.period, fl.noCycle = NoCycleFloor, true
		}
		fl.points = FloorsOf(p.points, fl.period, below)
	} else if fl.period == 0 {
		fl.period = stepOf(fl.points)
		fl.noCycle = p.in.Profile == nil || p.in.Profile.Cycle == 0
	}
	warm := max(2*fl.period, warmUp)
	kept := fl.points[:0:0]
	for _, pt := range fl.points {
		if p.warming(pt.T, warm) {
			fl.dropped++
			continue
		}
		kept = append(kept, pt)
	}
	fl.points = kept
	return fl
}

// warming says t is within warm after a pod's start.
func (p prep) warming(t time.Time, warm time.Duration) bool {
	for _, s := range p.starts {
		if !t.Before(s) && !t.After(s.Add(warm)) {
			return true
		}
	}
	return false
}

// coincideWithin is how soon after a change a trend of floors begins and
// still coincides with it: the warm-up and two periods after it, an hour
// at least.
func (fl floors) coincideWithin() time.Duration {
	return max(time.Hour, max(2*fl.period, warmUp)+2*fl.period)
}

// periodWords says what a floor is taken over: the lowest value in each
// 20 minutes (the highest, for a series falling toward its limit).
func (fl floors) periodWords(below bool) string {
	end := "lowest"
	if below {
		end = "highest"
	}
	return "the " + end + " value in each " + strings.TrimPrefix(duration(fl.period), "1 ")
}

// rising counts the floors higher than the one before.
func risingCount(points []metrics.Point, below bool) int {
	n := 0
	for i := 1; i < len(points); i++ {
		if (!below && points[i].V > points[i-1].V) || (below && points[i].V < points[i-1].V) {
			n++
		}
	}
	return n
}

// trendBasis says a trend's test as a person can check it on a chart.
func trendBasis(fl floors, tr Trend, below bool) string {
	way := "rising"
	if below {
		way = "falling"
	}
	s := fmt.Sprintf("%d of %d periods %s; trend test passed, %s", risingCount(fl.points, below), len(fl.points)-1, way, pWords(tr.P))
	if fl.noCycle {
		s += fmt.Sprintf("; no cycle found, so floors over %s", duration(fl.period))
	}
	if fl.dropped > 0 {
		s += fmt.Sprintf("; %d floors in the warm-up after a start left out", fl.dropped)
	}
	return s
}

// siblings is what the object's siblings show of a trend: Mann–Kendall on
// each one's floors (decision 8).
type siblings struct {
	peers   *Peers
	same    bool // every sibling shows the same slope (±50%)
	restart bool // the same slope returned after a restart
}

func (p prep) siblingsOf(tr Trend, fl floors, below bool) siblings {
	var out siblings
	if len(p.peers) == 0 {
		return out
	}
	warm := max(2*fl.period, warmUp)
	of, showing, same := 0, 0, 0
	for _, s := range p.peers {
		pts := s.Points
		if st := stepOf(pts); st > 0 && float64(st) < 0.9*float64(fl.period) {
			pts = FloorsOf(pts, fl.period, below)
		}
		var kept []metrics.Point
		for _, pt := range pts {
			if !p.warming(pt.T, warm) {
				kept = append(kept, pt)
			}
		}
		if len(kept) == 0 {
			continue
		}
		of++
		segs := segments(kept, below)
		judged := kept
		if n := len(segs); n > 1 && len(segs[n-1]) >= TrendMinPoints {
			judged = segs[n-1]
		}
		ptr := TrendOf(judged)
		toward := (!below && ptr.Rising() && ptr.Slope.Low > 0) || (below && !ptr.Rising() && ptr.Slope.High < 0)
		if ptr.Significant() && toward {
			showing++
			if sameAs(ptr.Slope.PerHour, tr.Slope.PerHour) {
				same++
			}
		}
		if len(segs) > 1 {
			a, b := segs[len(segs)-2], segs[len(segs)-1]
			if len(a) >= 3 && len(b) >= 3 {
				sa, sb := TrendOf(a).Slope.PerHour, TrendOf(b).Slope.PerHour
				if sameAs(sb, sa) && sameAs(sb, tr.Slope.PerHour) {
					out.restart = true
				}
			}
		}
	}
	if of == 0 {
		return out
	}
	out.same = showing == of && same == of
	words := fmt.Sprintf("%d of %d replicas show it", showing, of)
	switch {
	case of == 1 && showing == 1:
		words = "its one replica shows it"
	case showing == of:
		words = fmt.Sprintf("all %d replicas show it", of)
	case showing == 0:
		words = fmt.Sprintf("none of its %d replicas shows it alone", of)
	}
	if out.restart {
		words += "; the same slope returned after a restart"
	}
	out.peers = &Peers{Of: of, Showing: showing, Words: words}
	return out
}

func (s siblings) basis() string {
	if s.peers == nil {
		return ""
	}
	var b string
	switch {
	case s.same:
		b = "; the same slope on every replica"
	case s.peers.Showing == s.peers.Of:
		b = "; every replica shows it"
	default:
		b = fmt.Sprintf("; %d of %d replicas show it", s.peers.Showing, s.peers.Of)
	}
	if s.restart {
		b += "; the same slope returned after a restart"
	}
	return b
}

// sameAs says a is within ±50% of b.
func sameAs(a, b float64) bool {
	return b != 0 && math.Abs(a-b) <= sameSlope*math.Abs(b)
}

// segments cuts floors where one falls back by more than half of what
// its segment had risen, a rise of more than a tenth of its start (the
// mirror, for a series falling toward its limit): a restart.
func segments(points []metrics.Point, below bool) [][]metrics.Point {
	var out [][]metrics.Point
	start := 0
	first, peak := 0.0, 0.0
	for i := range points {
		v := points[i].V
		if below {
			v = -v
		}
		if i == start {
			first, peak = v, v
			continue
		}
		rise := peak - first
		if rise > restartRise*math.Abs(first) && v < first+rise/2 {
			out = append(out, points[start:i])
			start, first, peak = i, v, v
			continue
		}
		first = math.Min(first, v)
		peak = math.Max(peak, v)
	}
	return append(out, points[start:])
}

// onsetOf is a trend's onset: the hinge of its floors (decision 3).
func onsetOf(points []metrics.Point) time.Time {
	if len(points) == 0 {
		return time.Time{}
	}
	ts := hoursFrom(points, points[0].T)
	return points[Hinge(ts, valuesOf(points))].T
}

// RisingFloor: the lowest value in each cycle keeps rising: at least 6
// floors, a significant Mann–Kendall trend and a Theil–Sen range above 0,
// the floors of a pod's warm-up left out; its siblings are counted
// (decision 8).
func RisingFloor(in Input) Result {
	p, r := prepare(in)
	if r != nil {
		return *r
	}
	fl := p.floorsOf(false)
	if len(fl.points) < TrendMinPoints {
		return fine("%d floors; the test needs %d", len(fl.points), TrendMinPoints)
	}
	tr := TrendOf(fl.points)
	switch {
	case !tr.Rising():
		return fine("the floor is not rising")
	case !tr.Significant():
		return fine("the floor's rise could be chance (%s)", pWords(tr.P))
	case tr.Slope.Low <= 0:
		return fine("the floor's slope could be 0: its range is %s to %s", perHour(tr.Slope.Low, p.u), perHour(tr.Slope.High, p.u))
	}
	if r := floorTooSmall(tr, in.Limit, p.now, p.u); r != nil {
		return *r
	}
	if r := p.tooSmall("the floor rose", tr.Level-tr.At(tr.Start)); r != nil {
		return *r
	}
	sib := p.siblingsOf(tr, fl, false)
	f := p.finding(FindingRisingFloor, fl.points[0].T)
	f.Onset = onsetOf(fl.points)
	f.Value, f.Baseline = fl.points[len(fl.points)-1].V, fl.points[0].V
	f.Slope = &tr.Slope
	f.Peers = sib.peers
	n := len(fl.points) - 1
	rose := risingCount(fl.points, false)
	how := fmt.Sprintf("rose in each of the last %d periods", n)
	if rose < n {
		how = fmt.Sprintf("rose in %d of the last %d periods", rose, n)
	}
	f.Detail = fmt.Sprintf("%s %s, by about %s.", capital(fl.periodWords(false)), how, perHour(tr.Slope.PerHour, p.u))
	if lim := in.Limit; lim != nil && !lim.Below && lim.Value > 0 {
		f.Limit = lim
		if a, ok := Arrival(tr, *lim, p.now); ok {
			f.Arrives = &a
			f.Detail = strings.TrimSuffix(f.Detail, ".") + fmt.Sprintf("; at that rate it reaches %s in %s.", limitWords(*lim, p.u), between(a.From.Sub(p.now), a.To.Sub(p.now)))
		}
	}
	f.Basis = trendBasis(fl, tr, false) + sib.basis()
	p.coincide(f, fl.coincideWithin())
	return fired(f)
}

// floorTooSmall says why a significant rising floor is too small to
// raise: it rose under FloorShare of where its line began over its span,
// and reaches no known limit within FloorWithin. Nil when it is raised.
func floorTooSmall(tr Trend, lim *Limit, now time.Time, u unit) *Result {
	start := tr.At(tr.Start)
	rise := tr.Level - start
	if start <= 0 || rise >= FloorShare*start {
		return nil
	}
	if lim != nil && !lim.Below && lim.Value > 0 {
		if in, ok := central(tr, *lim, now); ok && in <= FloorWithin {
			return nil
		}
	}
	r := fine("the floor rose %s over %s, under the %s it needs (%s of its level), and reaches no limit within %s",
		value(rise, u), duration(tr.End.Sub(tr.Start)), value(FloorShare*start, u), number(FloorShare*100)+"%", duration(FloorWithin))
	return &r
}

// Arrival is when a trend reaches a limit, earliest to latest: the
// distance from its line's level now to the limit over the high and the
// low end of its slope's range (decision 2). False when the range reaches
// 0 or the trend moves away from the limit; a trend already there arrives
// now. The agents' tools read a trend's time to its limit with it, as
// TrendToLimit does.
func Arrival(tr Trend, lim Limit, now time.Time) (Span, bool) {
	level := tr.At(now)
	rate, low, high := tr.Slope.PerHour, tr.Slope.Low, tr.Slope.High
	dist := lim.Value - level
	if lim.Below {
		rate, low, high = -rate, -high, -low
		dist = level - lim.Value
	}
	if dist <= 0 {
		return Span{From: now, To: now}, true
	}
	if rate <= 0 || low <= 0 {
		return Span{}, false
	}
	at := func(r float64) time.Time { return now.Add(hours(dist / r)) }
	return Span{From: at(high), To: at(low)}, true
}

// Central is when a trend reaches a limit at its central slope, from now:
// what TrendToLimit raises one by. False when it never does.
func Central(tr Trend, lim Limit, now time.Time) (time.Duration, bool) { return central(tr, lim, now) }

// central is when a trend reaches a limit at its central slope.
func central(tr Trend, lim Limit, now time.Time) (time.Duration, bool) {
	level := tr.At(now)
	rate, dist := tr.Slope.PerHour, lim.Value-level
	if lim.Below {
		rate, dist = -rate, level-lim.Value
	}
	if dist <= 0 {
		return 0, true
	}
	if rate <= 0 {
		return 0, false
	}
	return hours(dist / rate), true
}

// hours is a number of hours as a duration, to the second, and at most
// farArrival: beyond it a time.Duration would overflow and wrap round.
func hours(h float64) time.Duration {
	if math.IsNaN(h) || h >= farArrival.Hours() {
		return farArrival
	}
	return time.Duration(math.Round(h*3600)) * time.Second
}

func limitWords(lim Limit, u unit) string {
	if lim.Text != "" {
		return lim.Text
	}
	return "its limit of " + value(lim.Value, u)
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// TrendToLimit: the floors trend toward a known limit, significant with a
// range that excludes 0, and their central arrival is within a day; within
// the hour it is an error (decisions 2 and 20). Its onset is the floors'
// hinge.
func TrendToLimit(in Input) Result {
	p, r := prepare(in)
	if r != nil {
		return *r
	}
	lim := in.Limit
	if lim == nil {
		return fine("no limit known")
	}
	fl := p.floorsOf(lim.Below)
	if len(fl.points) < TrendMinPoints {
		return fine("%d floors; the test needs %d", len(fl.points), TrendMinPoints)
	}
	tr := TrendOf(fl.points)
	toward := (!lim.Below && tr.Rising()) || (lim.Below && tr.S < 0)
	switch {
	case !toward:
		return fine("not moving toward %s", limitWords(*lim, p.u))
	case !tr.Significant():
		return fine("its trend could be chance (%s)", pWords(tr.P))
	}
	in2, ok := central(tr, *lim, p.now)
	if !ok {
		return fine("not moving toward %s", limitWords(*lim, p.u))
	}
	a, ok := Arrival(tr, *lim, p.now)
	if !ok {
		return fine("its slope's range reaches 0 (%s to %s), so no arrival can be given", perHour(tr.Slope.Low, p.u), perHour(tr.Slope.High, p.u))
	}
	if in2 > RaiseWithin {
		return fine("reaches %s in %s; raised only within %s", limitWords(*lim, p.u), between(a.From.Sub(p.now), a.To.Sub(p.now)), duration(RaiseWithin))
	}
	// A rise under the least move is not raised (MX-62), unless what is
	// left to its limit is itself under it: then it is nearly there.
	if least, _ := p.least(); least > 0 {
		left := lim.Value - tr.Level
		if lim.Below {
			left = tr.Level - lim.Value
		}
		if left > least {
			if r := p.tooSmall(map[bool]string{false: "its floors rose", true: "its floors fell"}[lim.Below], tr.Level-tr.At(tr.Start)); r != nil {
				return *r
			}
		}
	}
	sib := p.siblingsOf(tr, fl, lim.Below)
	f := p.finding(FindingTrendToLimit, fl.points[0].T)
	f.Onset = onsetOf(fl.points)
	f.Value, f.Baseline = fl.points[len(fl.points)-1].V, fl.points[0].V
	f.Slope, f.Limit, f.Arrives, f.Peers = &tr.Slope, lim, &a, sib.peers
	f.Severity = SeverityWarning
	if in2 <= ErrorWithin {
		f.Severity = SeverityError
	}
	way := "rises"
	rate := tr.Slope.PerHour
	if lim.Below {
		way, rate = "falls", -rate
	}
	when := "in " + between(a.From.Sub(p.now), a.To.Sub(p.now))
	if !a.To.After(p.now) {
		when = "now"
	}
	f.Detail = fmt.Sprintf("%s %s about %s; it reaches %s %s.", capital(fl.periodWords(lim.Below)), way, perHour(rate, p.u), limitWords(*lim, p.u), when)
	lo, hi := tr.Slope.Low, tr.Slope.High
	if lim.Below {
		lo, hi = -hi, -lo
	}
	slopes := value(lo, p.u) + " to " + perHour(hi, p.u)
	if value(lo, p.u) == value(hi, p.u) {
		slopes = perHour(hi, p.u) + " at both ends"
	}
	f.Basis = trendBasis(fl, tr, lim.Below) + "; the slope's 90% range is " + slopes + ", which gives the range of arrival" + sib.basis()
	p.coincide(f, fl.coincideWithin())
	return fired(f)
}
