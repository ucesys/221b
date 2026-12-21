package lestrade

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- An anomaly's own series, kept for its row (MX-52; the owner,
// December 18, 2026) ---
//
// Observability › Anomalies draws each anomaly's and trend's own series in
// its Shape column, not a sketch of its kind, which looked the same on most
// rows. The points are kept with the anomaly (metric_anomaly_points), so
// that a row shows them after the store dropped the samples, and a page
// view asks the store nothing. They are taken from what the lane read for
// its tests, never by a query of their own: at the look that finds it, and
// at each look that finds it again while it is open, at most once a look.
//
// They are the series the drawer's chart draws, at the lane's step: the
// median across a workload's pods at each moment (as its profile is of the
// workload; profiles.Pool), a counter's increase over the hour before each
// point, over the chart's window, from two hours before its onset. A look
// reads its lane's window only (6 hours or more on the steady lane, a day
// on the slow one), so what it does not reach any more is kept from the
// looks before. A constant's break, found on the fast lane from a value a
// pod and not from a series, keeps none, and its row keeps its kind's
// sketch, as every anomaly of before this did.

// The bounds of an anomaly's points.
const (
	// SketchPoints is how many points a look keeps of an anomaly: enough
	// for a line 72 pixels wide, few enough for a list of 500 rows.
	SketchPoints = 40
	// MaxSketchPoints is the most the table holds of one anomaly
	// (metric_anomaly_points' check on position).
	MaxSketchPoints = 60
)

// Usual is the usual range an anomaly's points are drawn against: its
// profile's 1st to 99th percentile, or for a counter's hourly increase 0
// to the most it rose by in an hour of its history (as the drawer's chart
// has it, MX-45).
type Usual struct {
	Low, High float64
}

// usualOf is the usual range a profile gives, as the tests judge it (a
// noisy profile's widened, MX-65); nil for none (no profile, too little
// history, or a constant).
func usualOf(p *stats.Profile) *Usual {
	switch {
	case p == nil, p.Kind == stats.ProfileTooLittleHistory, p.Kind == "", p.Constant != nil:
		return nil
	case p.Counter:
		return &Usual{Low: 0, High: finite(p.MaxHourlyIncrease)}
	}
	lo, hi, _ := stats.UsualRange(*p)
	return &Usual{Low: finite(lo), High: finite(hi)}
}

// drawnSeries is what an object's row draws, from the series a lane read:
// its pods' median at each moment, a counter's increase over the hour
// before each point (the points of the first hour, which have no whole
// hour before them, left out). Nil for a constant profile, whose drawer
// draws the pod furthest from the constant.
func drawnSeries(series []metrics.Series, counter bool, p *stats.Profile) []metrics.Point {
	if p != nil && p.Constant != nil {
		return nil
	}
	points := profiles.Pool(series)
	if !counter || len(points) == 0 {
		return points
	}
	whole := points[0].T.Add(time.Hour)
	inc := stats.HourlyIncrease(points, laneStep)
	return slices.DeleteFunc(inc, func(pt metrics.Point) bool { return pt.T.Before(whole) })
}

// sketchOf is an anomaly's points after a look: those kept before that the
// look no longer reaches, then the look's own, over its chart's window
// (from two hours before its onset, a week at most, to now), thinned to
// SketchPoints.
func sketchOf(kept, fresh []metrics.Point, onset, now time.Time) []metrics.Point {
	from, to := casework.EvidenceWindow(casework.EvidenceAnomaly, onset, now)
	var out []metrics.Point
	first := to.Add(time.Nanosecond)
	for _, p := range fresh {
		if !p.T.Before(from) && !p.T.After(to) && !math.IsNaN(p.V) && !math.IsInf(p.V, 0) {
			if p.T.Before(first) {
				first = p.T
			}
			out = append(out, metrics.Point{T: p.T.UTC(), V: p.V})
		}
	}
	var older []metrics.Point
	for _, p := range kept {
		if !p.T.Before(from) && p.T.Before(first) {
			older = append(older, p)
		}
	}
	out = append(older, out...)
	slices.SortStableFunc(out, func(a, b metrics.Point) int { return a.T.Compare(b.T) })
	out = slices.CompactFunc(out, func(a, b metrics.Point) bool { return a.T.Equal(b.T) })
	return keepShape(out, SketchPoints)
}

// keepShape keeps n of a line's points that draw it as the whole does: the
// first and the last, and in each of n-2 equal runs between them the point
// that makes the largest triangle with the one kept before it and the
// average of the next run (largest-triangle-three-buckets). A peak or a
// step stays where averaging would flatten it.
func keepShape(ps []metrics.Point, n int) []metrics.Point {
	if len(ps) <= n || n < 3 {
		return ps
	}
	out := make([]metrics.Point, 0, n)
	out = append(out, ps[0])
	size := float64(len(ps)-2) / float64(n-2)
	x := func(p metrics.Point) float64 { return float64(p.T.UnixMilli()) }
	prev := 0
	for i := range n - 2 {
		start, end := int(float64(i)*size)+1, int(float64(i+1)*size)+1
		// The average of the next run; after the last run, the last point.
		ns, ne := end, min(int(float64(i+2)*size)+1, len(ps))
		var ax, ay float64
		for _, p := range ps[ns:ne] {
			ax, ay = ax+x(p), ay+p.V
		}
		ax, ay = ax/float64(ne-ns), ay/float64(ne-ns)
		best, area := start, -1.0
		for j := start; j < end; j++ {
			a := math.Abs((x(ps[prev])-ax)*(ps[j].V-ps[prev].V) - (x(ps[prev])-x(ps[j]))*(ay-ps[prev].V))
			if a > area {
				best, area = j, a
			}
		}
		out = append(out, ps[best])
		prev = best
	}
	return append(out, ps[len(ps)-1])
}

// keepSketch keeps an anomaly's points and usual range after a look that
// found it, once a look; nothing when the look read no series of it (a
// constant's break) or nothing changed.
func (w *Watch) keepSketch(ctx context.Context, a *Anomaly, x *found, now time.Time) {
	if len(x.series) == 0 {
		return
	}
	onset := a.Finding.Onset
	if onset.IsZero() {
		onset = a.Began
	}
	points := sketchOf(a.Points, x.series, onset, now)
	usual := usualOf(x.profile)
	if len(points) == 0 || slices.Equal(points, a.Points) && sameUsual(usual, a.Usual) {
		return
	}
	if err := w.o.Anomalies.KeepAnomalyPoints(ctx, a.ID, points, usual); err != nil {
		w.o.Logger.Warn("an anomaly's points cannot be kept: the next look tries again", "anomaly", a.ID, "err", err)
		return
	}
	a.Points, a.Usual = points, usual
}

func sameUsual(a, b *Usual) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
