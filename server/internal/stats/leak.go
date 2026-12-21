package stats

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// --- The leak test (MX-63; the owner, December 21, 2026) ---
//
// "Leaks - memory, threads, etc - usually happen on a subset of pods that
// belong to the same statefulset, deployment, etc. Leaks usually lead to
// continuous increase and then hitting a ceiling and staying there. CPU
// charts would not correlate to memory or thread leaks." The leak test
// replaces rising-floor and flat-top for a workload's memory and threads,
// and judges its sockets and open files the same way (MX-80): it reads
// each pod's own floors, since a leak on one pod of three does
// not move their median, and raises only a climb that is long, unbroken,
// not followed by the pods' vCPU, and on a subset of the pods.

// The leak test's own settings; the others are the thresholds'.
const (
	// LeakPlateauFor is how long a floor that climbed must stay at a level
	// to be at its ceiling, and leakFlatShare how close to that level, as a
	// share of it, its floors must stay.
	LeakPlateauFor = time.Hour
	leakFlatShare  = 0.02
	// leakPlateauSlope is the most a plateau may still rise, as a share of
	// its climb's slope: a slow climb that only looks flat over an hour is
	// still climbing.
	leakPlateauSlope = 0.25
	// leakSegmentPoints is the fewest floors a climb on either side of a
	// restart needs, and leakSegmentRising the share of them that must rise.
	leakSegmentPoints = 3
	leakSegmentRising = 2.0 / 3
	// leakArriving is how soon a climb must reach its limit, at its central
	// slope, to be arriving.
	leakArriving = 24 * time.Hour
)

// podFloors are one pod's floors, as the leak test reads them.
type podFloors struct {
	name   string
	floors []metrics.Point
}

// podClimb is what one pod's floors show.
type podClimb struct {
	pod      string
	ok       bool
	stage    string
	onset    time.Time
	end      time.Time // where the climb ends: now, or where its plateau began
	climb    time.Duration
	restarts int
	ceiling  float64
	plateau  time.Duration
	from, to float64
	tr       Trend
	rising   int // floors higher than the one before, over the climb
	points   int // floors over the climb
	arrives  *Span
	why      string
}

// stageRank orders the stages, the most telling first.
var stageRank = map[string]int{LeakSawtooth: 0, LeakAtCeiling: 1, LeakArriving: 2, LeakClimbing: 3}

// LeakTest: a workload's memory, threads, sockets or open files leak
// (MX-63, MX-80; stats.Leak is what it found). It fires only when all
// of these hold: the floor of a pod has risen for at least ClimbFor with
// no dip deeper than DipShare of it, by at least the least move of its
// unit (MX-62); the pods' vCPU (Input.Companion) did not rise with it by
// TogetherShare or more; and with two or more pods it is on a subset of
// them (all of them climbing is their load, or a change). Its stage is
// sawtooth when a restart or kill (Input.Restarts) came between two climbs,
// at-ceiling when it climbed for ClimbFor and has stayed at a level for
// LeakPlateauFor, arriving when it reaches a known limit within a day,
// and climbing otherwise. A plateau with no climb before it is not raised.
func LeakTest(in Input) Result {
	p, r := prepare(in)
	if r != nil {
		return *r
	}
	th := p.th
	period := NoCycleFloor
	if pr := in.Profile; pr != nil && pr.Cycle > 0 {
		period = pr.Cycle
	}
	pods := p.podsFloors(period)
	if len(pods) == 0 {
		return fine("no floors since %s", changeName(in, p.change))
	}
	var climbs []podClimb
	var first *podClimb
	for _, pf := range pods {
		c := p.climbOf(pf, period)
		if first == nil {
			first = &c
		}
		if c.ok {
			climbs = append(climbs, c)
		}
	}
	of := len(pods)
	if len(climbs) == 0 {
		if of == 1 {
			return fine("%s", first.why)
		}
		return fine("none of its %d pods' floors climbs for %s: %s", of, duration(th.ClimbFor), first.why)
	}
	if of >= 2 && len(climbs) == of {
		return fine("all %d replicas climb: its load or a change", of)
	}
	slices.SortStableFunc(climbs, func(a, b podClimb) int {
		if d := stageRank[a.stage] - stageRank[b.stage]; d != 0 {
			return d
		}
		return int((b.climb - a.climb) / time.Second)
	})
	c := climbs[0]
	// The pods' vCPU must not have risen with it: a floor and vCPU that
	// rise together are its load (the owner's rule).
	follows, vcpu := p.follows(c.onset, c.end)
	if follows {
		return fine("its %s rose %s as it climbed: it follows its load, not a leak", firstNonEmptyName(in.CompanionName), vcpu)
	}
	f := p.finding(FindingLeak, pods[0].floors[0].T)
	for _, pf := range pods[1:] {
		if len(pf.floors) > 0 && pf.floors[0].T.Before(f.Window.From) {
			f.Window.From = pf.floors[0].T
		}
	}
	f.Onset, f.Value, f.Baseline = c.onset, c.to, c.from
	f.Slope = &c.tr.Slope
	if lim := in.Limit; lim != nil && !lim.Below && lim.Value > 0 {
		f.Limit = lim
	}
	f.Arrives = c.arrives
	names := make([]string, 0, len(climbs))
	for _, x := range climbs {
		if x.pod != "" {
			names = append(names, x.pod)
		}
	}
	words := podsWords(len(climbs), of, "climbs", "climb")
	if of > 1 && len(names) > 0 && len(names) <= 3 {
		words += ": " + strings.Join(names, ", ")
	}
	f.Peers = &Peers{Of: of, Showing: len(climbs), Words: words}
	f.Leak = &Leak{Stage: c.stage, ClimbFor: c.climb, Restarts: c.restarts, Ceiling: c.ceiling, Pods: len(climbs), PodsOf: of}
	f.Detail = p.leakDetail(c, of, len(climbs))
	every := strings.TrimPrefix(duration(period), "1 ")
	basis := fmt.Sprintf("floors over %s: %d of %d rising over the climb; trend test passed, %s; climbed %s (needs %s) with no dip deeper than %s",
		every, c.rising, max(c.points-1, 0), pWords(c.tr.P), duration(c.climb), duration(th.ClimbFor), number(th.DipShare*100)+"%")
	if c.stage == LeakSawtooth {
		basis = fmt.Sprintf("floors over %s: %d of %d rising since its last restart; climbed %s (needs %s) over %d climbs, each with no dip deeper than %s, a restart or kill between them",
			every, c.rising, max(c.points-1, 0), duration(c.climb), duration(th.ClimbFor), c.restarts+1, number(th.DipShare*100)+"%")
	}
	if c.stage == LeakAtCeiling {
		basis += fmt.Sprintf("; then within %s of %s for %s (needs %s)", number(leakFlatShare*100)+"%", value(c.ceiling, p.u), duration(c.plateau), duration(LeakPlateauFor))
	}
	if c.restarts > 0 && c.stage != LeakSawtooth {
		basis += fmt.Sprintf("; %s while it climbed", plural(c.restarts, "restart"))
	}
	switch {
	case vcpu != "":
		basis += fmt.Sprintf("; %s moved %s over the climb (it follows at a rise of %s)", firstNonEmptyName(in.CompanionName), vcpu, number(th.TogetherShare*100)+"%")
	default:
		basis += "; its pods' vCPU was not read"
	}
	if of > 1 {
		basis += "; " + words
	}
	f.Basis = basis
	fl := floors{period: period}
	p.coincide(f, fl.coincideWithin())
	return fired(f)
}

func firstNonEmptyName(name string) string {
	if name == "" {
		return "vCPU"
	}
	return name
}

// podsFloors are the floors of each current pod of the input: its own
// floors when they were read (PeerFloors), else the lowest of its points
// in each period; with no pods, the input's own floors or points. The
// floors within the warm-up after a pod's start are left out. Its own
// floors are read over longer than its points, so a pod is taken to have
// started where its floors begin after the others'.
func (p prep) podsFloors(period time.Duration) []podFloors {
	warm := max(2*period, warmUp)
	current := map[string]bool{}
	for _, s := range p.peers {
		if p.current(s.Points) {
			current[podName(s.Labels)] = true
		}
	}
	var out []podFloors
	if len(p.peerFloors) > 0 {
		var earliest time.Time
		for _, s := range p.peerFloors {
			if len(s.Points) > 0 && (earliest.IsZero() || s.Points[0].T.Before(earliest)) {
				earliest = s.Points[0].T
			}
		}
		for _, s := range p.peerFloors {
			name := podName(s.Labels)
			pts := s.Points
			switch {
			case len(pts) == 0:
				continue
			case len(p.peers) > 0 && !current[name]:
				continue
			case len(p.peers) == 0 && pts[len(pts)-1].T.Before(p.now.Add(-2*period-p.in.Scrape)):
				continue
			}
			if first := pts[0].T; first.After(earliest.Add(2 * period)) {
				pts = since(pts, first.Add(warm))
			}
			if len(pts) > 0 {
				out = append(out, podFloors{name: name, floors: pts})
			}
		}
		return out
	}
	if len(p.peers) == 0 {
		fl := p.floors
		if len(fl) == 0 {
			fl = FloorsOf(p.points, period, false)
		}
		if len(fl) > 0 {
			out = append(out, podFloors{floors: fl})
		}
		return out
	}
	for i, s := range p.peers {
		if !p.current(s.Points) {
			continue
		}
		fl := s.Points
		if st := stepOf(fl); st > 0 && float64(st) < 0.9*float64(period) {
			fl = FloorsOf(fl, period, false)
		}
		var kept []metrics.Point
		for _, pt := range fl {
			if st := p.started[i]; !st.IsZero() && !pt.T.Before(st) && !pt.T.After(st.Add(warm)) {
				continue
			}
			kept = append(kept, pt)
		}
		if len(kept) > 0 {
			out = append(out, podFloors{name: podName(s.Labels), floors: kept})
		}
	}
	return out
}

// current says a pod's series has a point within three of its steps of
// the look: a pod that is gone is not one of the workload's pods now.
func (p prep) current(points []metrics.Point) bool {
	if len(points) == 0 {
		return false
	}
	slack := 3 * max(stepOf(points), p.in.Scrape, time.Minute)
	return !points[len(points)-1].T.Before(p.now.Add(-slack))
}

func podName(ls map[string]string) string {
	for _, k := range []string{"pod", "instance", "persistentvolumeclaim"} {
		if v := ls[k]; v != "" {
			return v
		}
	}
	return ""
}

// leakSegments cuts floors where one falls more than share below the
// highest before it in its segment: a dip deeper than DipShare ends a
// climb.
func leakSegments(points []metrics.Point, share float64) [][]metrics.Point {
	var out [][]metrics.Point
	start := 0
	peak := math.Inf(-1)
	for i, pt := range points {
		if i > start && pt.V < peak-share*math.Abs(peak) {
			out = append(out, points[start:i])
			start, peak = i, pt.V
			continue
		}
		peak = math.Max(peak, pt.V)
	}
	return append(out, points[start:])
}

// plateauOf is where a segment's floors have stayed within leakFlatShare of
// one level at its end: the index the plateau begins at, len(seg) for none.
func plateauOf(seg []metrics.Point) int {
	j := len(seg)
	lo, hi := math.Inf(1), math.Inf(-1)
	for i := len(seg) - 1; i >= 0; i-- {
		l, h := math.Min(lo, seg[i].V), math.Max(hi, seg[i].V)
		if h-l > leakFlatShare*math.Abs(h) {
			break
		}
		lo, hi, j = l, h, i
	}
	return j
}

// climbsAt says a segment of floors climbs, however short: enough floors
// from its hinge (where a flat stretch before it ends), most of them
// higher than the one before, by at least least.
func climbsAt(seg []metrics.Point, least float64) bool {
	if len(seg) >= TrendMinPoints {
		seg = since(seg, onsetOf(seg).Add(-time.Nanosecond))
	}
	n := len(seg)
	if n < leakSegmentPoints {
		return false
	}
	rise := seg[n-1].V - seg[0].V
	return rise > 0 && rise >= least && float64(risingCount(seg, false)) >= leakSegmentRising*float64(n-1)
}

// climbOf is what one pod's floors show: the climb that ends at its last
// floor, or the plateau after it, or climbs on either side of restarts.
func (p prep) climbOf(pf podFloors, period time.Duration) podClimb {
	th := p.th
	c := podClimb{pod: pf.name}
	who := "the floor"
	if pf.name != "" {
		who = "pod " + pf.name + "'s floor"
	}
	least, leastWords := p.least()
	segs := leakSegments(pf.floors, th.DipShare)
	last := segs[len(segs)-1]
	// Climbs on either side of a restart or kill: a sawtooth.
	if len(segs) > 1 && climbsAt(last, least) {
		k, restarts := len(segs)-1, 0
		for k > 0 && p.restartBetween(segs[k-1], segs[k], period) && climbsAt(segs[k-1], least) {
			restarts++
			k--
		}
		if restarts > 0 {
			start := segs[k][0].T
			if pts := segs[k]; len(pts) >= TrendMinPoints {
				start = onsetOf(pts)
			}
			c.onset, c.end = start, last[len(last)-1].T
			c.climb = c.end.Sub(c.onset)
			if c.climb >= th.ClimbFor {
				c.ok, c.stage, c.restarts = true, LeakSawtooth, restarts
				c.from, c.to = segs[k][0].V, last[len(last)-1].V
				c.tr = TrendOf(last)
				c.points, c.rising = len(last), risingCount(last, false)
				return c
			}
		}
	}
	// A plateau at its end, of LeakPlateauFor or more, after a climb.
	climb := last
	j := plateauOf(last)
	plateau := last[j:]
	hasPlateau := j < len(last) && len(plateau) >= 3 && plateau[len(plateau)-1].T.Sub(plateau[0].T) >= LeakPlateauFor
	if hasPlateau {
		climb = last[:j+1]
	}
	if len(climb) < TrendMinPoints {
		if hasPlateau || j == 0 {
			c.why = fmt.Sprintf("%s is flat at %s, with no climb of %s before it", who, value(plateauLevel(last[j:]), p.u), duration(th.ClimbFor))
			return c
		}
		c.why = fmt.Sprintf("%s has %d floors since its last dip deeper than %s; a climb needs %d", who, len(climb), number(th.DipShare*100)+"%", TrendMinPoints)
		return c
	}
	onset := onsetOf(climb)
	pts := since(climb, onset.Add(-time.Nanosecond))
	if len(pts) < TrendMinPoints {
		pts = climb[max(0, len(climb)-TrendMinPoints):]
		onset = pts[0].T
	}
	tr := TrendOf(pts)
	switch {
	case !tr.Rising() || !tr.Significant() || tr.Slope.Low <= 0:
		if hasPlateau {
			c.why = fmt.Sprintf("%s is flat at %s, with no climb of %s before it", who, value(plateauLevel(plateau), p.u), duration(th.ClimbFor))
			return c
		}
		if !tr.Rising() {
			c.why = who + " is not climbing"
		} else {
			c.why = fmt.Sprintf("%s's rise could be chance (%s)", who, pWords(tr.P))
		}
		return c
	}
	if hasPlateau {
		// The plateau must be flat against the climb, not a slow climb.
		if pt := TrendOf(plateau); len(plateau) >= 3 && pt.Slope.PerHour > leakPlateauSlope*tr.Slope.PerHour {
			hasPlateau = false
			pts = since(last, onset.Add(-time.Nanosecond))
			tr = TrendOf(pts)
		}
	}
	c.onset, c.tr = onset, tr
	c.end = pts[len(pts)-1].T
	c.climb = c.end.Sub(onset)
	c.from, c.to = pts[0].V, pts[len(pts)-1].V
	c.points, c.rising = len(pts), risingCount(pts, false)
	if c.climb < th.ClimbFor {
		c.why = fmt.Sprintf("%s has climbed for %s; a leak climbs for %s", who, duration(c.climb), duration(th.ClimbFor))
		return c
	}
	rise := tr.Level - tr.At(tr.Start)
	if least > 0 && rise < least {
		c.why = fmt.Sprintf("%s rose %s over %s, under the %s a move must be to be raised", who, value(rise, p.u), duration(c.climb), leastWords)
		return c
	}
	if r := floorTooSmall(tr, p.in.Limit, p.now, p.u); r != nil {
		c.why = who + ": " + r.Reason
		return c
	}
	for _, t := range p.in.Restarts {
		if !t.Before(c.onset) && !t.After(p.now) {
			c.restarts++
		}
	}
	c.ok = true
	lim := p.in.Limit
	if hasPlateau {
		c.stage, c.ceiling = LeakAtCeiling, plateauLevel(plateau)
		c.plateau = plateau[len(plateau)-1].T.Sub(plateau[0].T)
		c.to = c.ceiling
		return c
	}
	c.stage = LeakClimbing
	if lim != nil && !lim.Below && lim.Value > 0 {
		if a, ok := Arrival(tr, *lim, p.now); ok {
			c.arrives = &a
			if in, ok := central(tr, *lim, p.now); ok && in <= leakArriving {
				c.stage = LeakArriving
			}
		}
	}
	return c
}

func plateauLevel(pts []metrics.Point) float64 {
	if len(pts) == 0 {
		return 0
	}
	return Median(valuesOf(pts))
}

// restartBetween says a restart or kill of the object's pods came between
// two segments of floors: after the earlier's last floor's period began,
// and by a period after the later's first.
func (p prep) restartBetween(a, b []metrics.Point, period time.Duration) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	from, to := a[len(a)-1].T.Add(-period), b[0].T.Add(period)
	for _, t := range p.in.Restarts {
		if !t.Before(from) && !t.After(to) {
			return true
		}
	}
	return false
}

// follows says the pods' vCPU (the companion) rose with a climb from from
// to to: a significant rising trend over it, by TogetherShare of its level
// or more. words says its move ("4%"), "" when it was not read.
func (p prep) follows(from, to time.Time) (bool, string) {
	comp := clean(p.in.Companion)
	if len(comp) == 0 {
		return false, ""
	}
	var pts []metrics.Point
	for _, pt := range comp {
		if !pt.T.Before(from) && !pt.T.After(to) {
			pts = append(pts, pt)
		}
	}
	if len(pts) < TrendMinPoints {
		return false, ""
	}
	tr := TrendOf(pts)
	start := tr.At(tr.Start)
	change := (tr.Level - start) / math.Max(math.Abs(start), 1e-9)
	words := number(change*100) + "%"
	return tr.Rising() && tr.Significant() && change >= p.th.TogetherShare, words
}

// leakDetail says what the leak test found, in the words of the stage.
func (p prep) leakDetail(c podClimb, of, showing int) string {
	who := "Its floor"
	if of > 1 {
		who = fmt.Sprintf("The floor of pod %s (%s)", c.pod, podsWords(showing, of, "climbs", "climb"))
	}
	switch c.stage {
	case LeakSawtooth:
		return fmt.Sprintf("%s climbed, fell back when its pod restarted (%s), and climbs again: %s of climbing, now %s.",
			who, plural(c.restarts, "restart"), duration(c.climb), value(c.to, p.u))
	case LeakAtCeiling:
		where := "a ceiling"
		if lim := p.in.Limit; lim != nil && !lim.Below && lim.Value > 0 && c.ceiling >= FlatLimitShare*lim.Value {
			where = limitWords(*lim, p.u)
		}
		return fmt.Sprintf("%s climbed for %s, from %s to %s, and has stayed there for %s: at %s.",
			who, duration(c.climb), value(c.from, p.u), value(c.ceiling, p.u), duration(c.plateau), where)
	}
	s := fmt.Sprintf("%s has climbed for %s, from %s to %s, about %s, with no dip deeper than %s.",
		who, duration(c.climb), value(c.from, p.u), value(c.to, p.u), perHour(c.tr.Slope.PerHour, p.u), number(p.th.DipShare*100)+"%")
	if a := c.arrives; a != nil && p.in.Limit != nil {
		when := "in " + between(a.From.Sub(p.now), a.To.Sub(p.now))
		if !a.To.After(p.now) {
			when = "now"
		}
		s = strings.TrimSuffix(s, ".") + fmt.Sprintf("; at that rate it reaches %s %s.", limitWords(*p.in.Limit, p.u), when)
	}
	return s
}
