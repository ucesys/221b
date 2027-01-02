package stats

import (
	"fmt"
	"math"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// --- What a finding must amount to (MX-61, MX-62, MX-65; the owner,
// December 21, 2026) ---
//
// The first week of Pilot raised a workload whose vCPU went from a few
// millicores to a few tenths of a core, a volume flat at a quarter of its
// capacity, and level shifts on noisy profiles whose usual range was a
// quiet stretch. A move must now be of a size a person would act on, a
// noisy profile's range is taken wider than its percentiles, and what the
// workload's other metric did is measured for the rating.

// orDefault are the thresholds a test reads: the built-in ones when none
// were given (the zero value).
func (t Thresholds) orDefault() Thresholds {
	if t == (Thresholds{}) {
		return DefaultThresholds()
	}
	return t
}

// isVolume says the input is a claim's space measured against its
// capacity: the least move is then a share of that capacity.
func (in Input) isVolume() bool {
	lim := in.Limit
	return in.Object.Kind == "PersistentVolumeClaim" && lim != nil && !lim.Below && lim.Value > 0
}

// least is the least move a finding on the input may be raised for
// (MX-62), and how it is said: MinVCPU of a series in vCPU, MinBytes of
// one in bytes, MinThreads of threads, MinSockets of sockets, MinFiles of
// open files (MX-80), and MinVolumeShare of a claim's capacity. 0 for a
// series of another unit, which no minimum applies to.
func (p prep) least() (float64, string) {
	th := p.th
	switch {
	case p.in.isVolume() && th.MinVolumeShare > 0:
		return th.MinVolumeShare * p.in.Limit.Value, number(th.MinVolumeShare*100) + "% of " + limitWords(*p.in.Limit, p.u)
	case p.u == unitVCPU:
		return th.MinVCPU, value(th.MinVCPU, p.u)
	case p.u == unitBytes:
		return th.MinBytes, value(th.MinBytes, p.u)
	case p.u == unitThreads:
		return th.MinThreads, value(th.MinThreads, p.u)
	case p.u == unitSockets:
		return th.MinSockets, value(th.MinSockets, p.u)
	case p.u == unitFiles:
		return th.MinFiles, value(th.MinFiles, p.u)
	}
	return 0, ""
}

// tooSmall is the answer for a move under the least one that is raised;
// nil when move is at least that.
func (p prep) tooSmall(what string, move float64) *Result {
	if r := p.tooSmallHere(what, move); r != nil {
		return r
	}
	least, words := p.least()
	// A move of the least itself, give or take the float's last digits,
	// is raised.
	if least <= 0 || math.Abs(move) >= least*(1-1e-9) {
		return nil
	}
	r := fine("%s %s, under the %s a move must be to be raised, however large in percent", what, value(math.Abs(move), p.u), words)
	return &r
}

// tooSmallHere is tooSmall of the least on this object alone
// (Input.LeastHere), for the test of a counter, which no least move applies to.
func (p prep) tooSmallHere(what string, move float64) *Result {
	here := p.in.LeastHere
	if here <= 0 || math.Abs(move) >= here*(1-1e-9) {
		return nil
	}
	r := fine("%s %s, under the %s a move must be to be raised here, as people dismissed most of what this check raised on it", what, value(math.Abs(move), p.u), value(here, p.u))
	return &r
}

// noisyMargin is how many of its spreads a noisy profile's usual range is
// widened by on either side at the least, and noisyWidth by how much of
// the range's own width (MX-65).
const (
	noisyMargin = 3.0
	noisyWidth  = 0.5
)

// UsualRange is the range a series is judged to have left (MX-65): its
// profile's 1st to 99th percentiles, and for a noisy profile those widened
// on either side by half their width or 3 of its spreads (MAD × 1.4826),
// whichever is more. A noisy profile's percentiles are those of whatever
// stretch its history held, a quiet one as well as a busy one: they are
// not trusted as its bounds. widened says it was widened.
func UsualRange(pr Profile) (lo, hi float64, widened bool) {
	lo, hi = pr.Low, pr.High
	if pr.Kind != ProfileNoisy {
		return lo, hi, false
	}
	m := math.Max(noisyMargin*pr.MAD, noisyWidth*(hi-lo))
	if m <= 0 {
		return lo, hi, false
	}
	return lo - m, hi + m, true
}

// rangeWords says a profile's usual range: "2 GiB to 2.6 GiB", and for a
// noisy one, how it was widened.
func rangeWords(pr Profile, u unit) string {
	lo, hi, widened := UsualRange(pr)
	s := value(lo, u) + " to " + value(hi, u)
	if widened {
		s += " (its 1st to 99th percentiles widened by half their width or 3 spreads, as its profile is noisy)"
	}
	return s
}

// inRange says v is within a profile's usual range.
func inRange(pr Profile, v float64) bool {
	lo, hi, _ := UsualRange(pr)
	return v >= lo && v <= hi
}

// The spans MovedTogether compares (MX-61): the hour after the onset with
// the hours from four to one before it, which a rise just before the onset
// does not reach.
const (
	TogetherAfter      = time.Hour
	TogetherBeforeFrom = 4 * time.Hour
	TogetherBeforeTo   = time.Hour
)

// MovedTogether is what a workload's other metric did over a finding
// (MX-61): its mean over the hour after the onset (to now, when the hour
// is not over) against its mean from 4 hours to 1 hour before, as a share
// of the second, signed. Same says both the finding's own series and the
// other moved the same way by share or more. Nil when either has too few
// points in either span to say.
func MovedTogether(own, other []metrics.Point, otherName string, onset, now time.Time, share float64) *Together {
	oc, ok := changeAround(own, onset, now)
	if !ok {
		return nil
	}
	xc, ok := changeAround(other, onset, now)
	if !ok {
		return nil
	}
	same := sgn(oc) == sgn(xc) && sgn(oc) != 0 && math.Abs(oc) >= share && math.Abs(xc) >= share
	return &Together{Other: otherName, Change: xc, Same: same}
}

// changeAround is a series' change over an onset: its mean over the hour
// after it against its mean from 4 to 1 hours before, as a share of the
// latter.
func changeAround(points []metrics.Point, onset, now time.Time) (float64, bool) {
	points = clean(points)
	end := onset.Add(TogetherAfter)
	if !now.IsZero() && now.Before(end) {
		end = now
	}
	a, okA := meanWithin(points, onset, end)
	b, okB := meanWithin(points, onset.Add(-TogetherBeforeFrom), onset.Add(-TogetherBeforeTo))
	if !okA || !okB {
		return 0, false
	}
	return (a - b) / math.Max(math.Abs(b), 1e-9), true
}

// meanWithin is the mean of the points within [from, to]; false with
// fewer than two.
func meanWithin(points []metrics.Point, from, to time.Time) (float64, bool) {
	var sum float64
	n := 0
	for _, p := range points {
		if p.T.Before(from) || p.T.After(to) {
			continue
		}
		sum += p.V
		n++
	}
	if n < 2 {
		return 0, false
	}
	return sum / float64(n), true
}

// TogetherWords says what the other metric did, for a finding's basis:
// "vCPU rose 35% with it", "memory moved 2%".
func TogetherWords(t Together) string {
	way := "rose"
	if t.Change < 0 {
		way = "fell"
	}
	s := fmt.Sprintf("%s %s %s over the same span", t.Other, way, number(math.Abs(t.Change)*100)+"%")
	if t.Same {
		s += ", the same way"
	}
	return s
}

// PeersShowing counts the pods of a workload whose own series shows a
// finding (MX-64): of a level (a shift, a departure, a flat top, one not
// coming back), those whose median since the onset is beyond half the
// finding's move from its baseline, on the same side. peers are the pods'
// series still current. Nil for none.
func PeersShowing(f Finding, peers []metrics.Series) *Peers {
	of, showing := 0, 0
	move := f.Value - f.Baseline
	for _, s := range peers {
		pts := since(clean(s.Points), f.Onset.Add(-time.Nanosecond))
		if len(pts) == 0 {
			continue
		}
		of++
		if move == 0 {
			continue
		}
		d := Median(valuesOf(pts)) - f.Baseline
		if sgn(d) == sgn(move) && math.Abs(d) >= math.Abs(move)/2 {
			showing++
		}
	}
	if of == 0 {
		return nil
	}
	return &Peers{Of: of, Showing: showing, Words: podsWords(showing, of, "shows it", "show it")}
}

// podsWords says how many of a workload's pods show something: "1 of 3
// pods shows it", "all 3 pods show it", "its one pod shows it".
func podsWords(showing, of int, one, many string) string {
	switch {
	case of == 1 && showing == 1:
		return "its one pod " + one
	case of == 1:
		return "its one pod does not " + many
	case showing == of:
		return fmt.Sprintf("all %d pods %s", of, many)
	case showing == 0:
		return fmt.Sprintf("none of its %d pods %s", of, one)
	case showing == 1:
		return fmt.Sprintf("1 of %d pods %s", of, one)
	}
	return fmt.Sprintf("%d of %d pods %s", showing, of, many)
}
