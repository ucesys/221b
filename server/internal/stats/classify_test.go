package stats

import (
	"math"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// The profile's history is read at a 5-minute step (decision 6).
const pstep = 5 * time.Minute

func days(d float64) int { return int(d * 24 * 12) }

// madeSeries is a made series, and whether it is a counter.
type madeSeries struct {
	points  []metrics.Point
	counter bool
}

// kinds are made series, one of each kind of profile (MX-11).
func kinds() map[string]madeSeries {
	r := noise(31)
	out := map[string]madeSeries{}
	add := func(kind string, m madeSeries) { out[kind] = m }
	add(ProfileTooLittleHistory, madeSeries{points: made(t0, pstep, days(0.5), func(i int) float64 { return r.NormFloat64() })})
	add(ProfileConstant, madeSeries{points: made(t0, pstep, days(14), func(int) float64 { return 0 })})
	// A counter that counts in 3 hours of 72.
	count := 0.0
	add(ProfileQuietCounter, madeSeries{counter: true, points: made(t0, pstep, days(3), func(i int) float64 {
		if i == 100 || i == 400 || i == 401 || i == 700 {
			count++
		}
		return count
	})})
	add(ProfileTrending, madeSeries{points: made(t0, pstep, days(3), func(i int) float64 { return 100 + 0.05*float64(i) + r.NormFloat64()*3 })})
	add(ProfileSeasonal, madeSeries{points: made(t0, pstep, days(4), func(i int) float64 {
		return 200 + 120*math.Sin(2*math.Pi*float64(i)/288) + r.NormFloat64()*6
	})})
	add(ProfileOscillating, madeSeries{points: made(t0, pstep, days(2), func(i int) float64 {
		return sawtooth(2*gib, 3*gib, 20*time.Minute, pstep)(i) + r.NormFloat64()*0.02*gib
	})})
	// Levels held for hours, in no order and with no rhythm: it wanders,
	// with no trend, no season and no cycle.
	levels := []float64{5, 9, 3, 8, 4, 10, 2, 7, 6, 9, 3, 5, 8, 2, 10, 4, 7, 6, 3, 9}
	add(ProfileNoisy, madeSeries{points: made(t0, pstep, days(3), func(i int) float64 {
		return levels[(i/45)%len(levels)] + r.NormFloat64()*0.3
	})})
	return out
}

// Made series get the expected profile, one of each of the seven kinds.
func TestClassifyGivesEachKind(t *testing.T) {
	for want, s := range kinds() {
		pts := s.points
		now := pts[len(pts)-1].T
		pr := Classify(pts, pstep, s.counter, nil, now)
		if pr.Kind != want {
			t.Errorf("%s: classified %s (cycle %v, gap %v, slope %v, season %v)", want, pr.Kind, pr.Cycle, pr.LongestMedianGap, pr.SlopePerHour, pr.Season)
			continue
		}
		if pr.Samples != len(pts) || !pr.HistoryStart.Equal(pts[0].T) || !pr.HistoryEnd.Equal(now) || !pr.ProfiledAt.Equal(now) {
			t.Errorf("%s: its basis %+v", want, pr)
		}
		switch want {
		case ProfileConstant:
			if pr.Constant == nil || *pr.Constant != 0 {
				t.Errorf("constant: its value %v", pr.Constant)
			}
		case ProfileQuietCounter:
			if pr.MaxHourlyIncrease != 2 || !pr.Counter {
				t.Errorf("quiet counter: its greatest hourly increase %v", pr.MaxHourlyIncrease)
			}
		case ProfileSeasonal:
			if pr.Season != 24*time.Hour {
				t.Errorf("seasonal: its season %v", pr.Season)
			}
		case ProfileOscillating:
			if pr.Cycle != 20*time.Minute || pr.LongestMedianGap > time.Hour {
				t.Errorf("oscillating: cycle %v, gap %v", pr.Cycle, pr.LongestMedianGap)
			}
			if !near(pr.Median, 2.5*gib, 0.1*gib) || pr.MAD <= 0 || pr.High < 2.9*gib || pr.Low > 2.1*gib {
				t.Errorf("oscillating: median %v MAD %v low %v high %v", pr.Median/gib, pr.MAD/gib, pr.Low/gib, pr.High/gib)
			}
		case ProfileTrending:
			if !near(pr.SlopePerHour, 0.6, 0.05) {
				t.Errorf("trending: slope %v an hour", pr.SlopePerHour)
			}
		case ProfileNoisy:
			if pr.Cycle != 0 || pr.LongestMedianGap <= 2*time.Hour {
				t.Errorf("noisy: cycle %v, gap %v", pr.Cycle, pr.LongestMedianGap)
			}
		}
		if want != ProfileConstant && pr.Constant != nil {
			t.Errorf("%s has a constant value", want)
		}
	}
}

// A span marked abnormal is left out: the same series with an incident
// inside it classifies as it does without the incident; unmasked, the
// incident teaches the profile that it is normal.
func TestAnAbnormalSpanIsLeftOut(t *testing.T) {
	r := noise(41)
	base := made(t0, pstep, days(3), func(i int) float64 {
		return sawtooth(2*gib, 3*gib, 20*time.Minute, pstep)(i) + r.NormFloat64()*0.02*gib
	})
	now := base[len(base)-1].T
	incident := Span{From: t0.Add(30 * time.Hour), To: t0.Add(33 * time.Hour), Reason: SpanAlert, Ref: "6c1f0e2a-0000-4000-8000-000000000001"}
	with := append([]metrics.Point(nil), base...)
	for i := range with {
		if inSpans(with[i].T, []Span{incident}) {
			with[i].V = 7.9 * gib // pinned near its limit for three hours
		}
	}
	without := Classify(Mask(base, []Span{incident}), pstep, false, nil, now)
	masked := Classify(with, pstep, false, []Span{incident}, now)
	unmasked := Classify(with, pstep, false, nil, now)
	if masked.Kind != ProfileOscillating || masked.Kind != without.Kind {
		t.Fatalf("masked %s, without the incident %s", masked.Kind, without.Kind)
	}
	same := func(a, b float64) bool { return a == b || near(a, b, 1e-9*math.Abs(b)) }
	if !same(masked.Median, without.Median) || !same(masked.MAD, without.MAD) || !same(masked.High, without.High) ||
		!same(masked.Max, without.Max) || masked.Cycle != without.Cycle || masked.LongestMedianGap != without.LongestMedianGap {
		t.Errorf("masked %+v\nwithout %+v", masked, without)
	}
	if unmasked.Kind == ProfileOscillating && unmasked.Max < 7*gib {
		t.Errorf("unmasked, the incident changed nothing: %+v", unmasked)
	}
	if unmasked.Max < 7*gib || unmasked.LongestMedianGap < 3*time.Hour {
		t.Errorf("unmasked: max %v, gap %v", unmasked.Max/gib, unmasked.LongestMedianGap)
	}
	t.Logf("unmasked, the incident makes it %s, its highest %.1f GiB", unmasked.Kind, unmasked.Max/gib)
	if len(masked.Exclusions) != 1 || masked.Exclusions[0] != incident || masked.Excluded != 3*time.Hour {
		t.Errorf("the exclusions kept: %+v, %v", masked.Exclusions, masked.Excluded)
	}
	if masked.Samples != len(base)-36-1 {
		t.Errorf("samples %d of %d", masked.Samples, len(base))
	}
	// A span outside the history is not listed.
	far := Span{From: t0.Add(-48 * time.Hour), To: t0.Add(-47 * time.Hour), Reason: SpanCase}
	if pr := Classify(base, pstep, false, []Span{far}, now); len(pr.Exclusions) != 0 || pr.Excluded != 0 {
		t.Errorf("a span before the history: %+v", pr.Exclusions)
	}
	// Left out, a long span can leave too little history.
	long := Span{From: t0, To: t0.Add(60 * time.Hour), Reason: SpanCase}
	if pr := Classify(base, pstep, false, []Span{long}, now); pr.Kind != ProfileTooLittleHistory {
		t.Errorf("with 60 of 72 hours left out: %s", pr.Kind)
	}
}

// Points after now are not read; none at all is too little history.
func TestClassifyReadsUpToNow(t *testing.T) {
	pts := made(t0, pstep, days(2), func(int) float64 { return 1 })
	pr := Classify(pts, pstep, false, nil, t0.Add(12*time.Hour))
	if pr.Kind != ProfileTooLittleHistory || !pr.HistoryEnd.Equal(t0.Add(12*time.Hour)) {
		t.Errorf("as of 12 hours in: %s to %v", pr.Kind, pr.HistoryEnd)
	}
	if pr := Classify(nil, pstep, false, nil, t0); pr.Kind != ProfileTooLittleHistory || pr.Samples != 0 {
		t.Errorf("no points: %+v", pr)
	}
}

// The increase over each sliding hour is what MaxHourlyIncrease is the
// greatest of: a reset and a gap as it counts them (MX-45).
func TestHourlyIncreaseIsWhatTheProfileIsTheGreatestOf(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var points []metrics.Point
	v := 100.0
	for i := range 60 {
		switch {
		case i == 20:
			v += 3
		case i == 25:
			v = 2 // a reset: 2 since it
		case i == 40:
			at = at.Add(time.Hour) // a gap
			v += 50
		}
		points = append(points, metrics.Point{T: at.Add(time.Duration(i) * 5 * time.Minute), V: v})
	}
	got := HourlyIncrease(points, 5*time.Minute)
	if len(got) != len(points) {
		t.Fatalf("%d points of %d", len(got), len(points))
	}
	for i, want := range map[int]float64{0: 0, 19: 0, 20: 3, 25: 5, 31: 5, 32: 2, 38: 0, 40: 0, 59: 0} {
		if got[i].V != want || !got[i].T.Equal(points[i].T) {
			t.Errorf("at point %d: %v, want %v", i, got[i].V, want)
		}
	}
	if most := Classify(points, 5*time.Minute, true, nil, time.Time{}).MaxHourlyIncrease; most != 5 {
		t.Errorf("the profile's: %v", most)
	}
}
