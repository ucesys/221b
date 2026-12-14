package stats

import (
	"math"
	"sort"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// MADScale makes the median absolute deviation an estimate of the
// standard deviation of normal data (decision 4: MAD × 1.4826).
const MADScale = 1.4826

// Median is the middle of xs (the mean of the two middle values for an
// even count); NaN for none. xs is not changed.
func Median(xs []float64) float64 {
	return Quantile(xs, 0.5)
}

// MAD is the median absolute deviation of xs from their median, times
// MADScale: a spread that ignores outliers. NaN for none.
func MAD(xs []float64) float64 {
	if len(xs) == 0 {
		return math.NaN()
	}
	m := Median(xs)
	d := make([]float64, len(xs))
	for i, x := range xs {
		d[i] = math.Abs(x - m)
	}
	return MADScale * Median(d)
}

// Quantile is the q-quantile of xs (0 ≤ q ≤ 1), interpolated between the
// closest ranks as Prometheus's quantile_over_time does; NaN for none.
// xs is not changed.
func Quantile(xs []float64, q float64) float64 {
	if len(xs) == 0 || math.IsNaN(q) {
		return math.NaN()
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	return sortedQuantile(s, q)
}

func sortedQuantile(s []float64, q float64) float64 {
	if len(s) == 0 {
		return math.NaN()
	}
	q = math.Max(0, math.Min(1, q))
	r := q * float64(len(s)-1)
	lo := int(math.Floor(r))
	hi := int(math.Ceil(r))
	if lo == hi {
		return s[lo]
	}
	w := r - float64(lo)
	return s[lo]*(1-w) + s[hi]*w
}

// valuesOf are the values of points.
func valuesOf(points []metrics.Point) []float64 {
	out := make([]float64, len(points))
	for i, p := range points {
		out[i] = p.V
	}
	return out
}

// clean is points in time order with what is not a number left out (a
// store answers NaN for a division by zero, and a stale point is none).
// It copies when it must change anything.
func clean(points []metrics.Point) []metrics.Point {
	ordered := true
	finite := true
	for i, p := range points {
		if math.IsNaN(p.V) || math.IsInf(p.V, 0) {
			finite = false
		}
		if i > 0 && !points[i-1].T.Before(p.T) {
			ordered = false
		}
	}
	if ordered && finite {
		return points
	}
	out := make([]metrics.Point, 0, len(points))
	for _, p := range points {
		if !math.IsNaN(p.V) && !math.IsInf(p.V, 0) {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].T.Before(out[j].T) })
	// One point a moment: the last given wins.
	dedup := out[:0]
	for _, p := range out {
		if n := len(dedup); n > 0 && dedup[n-1].T.Equal(p.T) {
			dedup[n-1] = p
			continue
		}
		dedup = append(dedup, p)
	}
	return dedup
}

// Mask leaves out the points within any of the spans (their ends
// included): the times known to be abnormal, so that one incident does
// not teach a profile that incidents are normal (decision 14).
func Mask(points []metrics.Point, spans []Span) []metrics.Point {
	if len(spans) == 0 {
		return points
	}
	out := make([]metrics.Point, 0, len(points))
	for _, p := range points {
		if !inSpans(p.T, spans) {
			out = append(out, p)
		}
	}
	return out
}

func inSpans(t time.Time, spans []Span) bool {
	for _, s := range spans {
		if !t.Before(s.From) && !t.After(spanEnd(s, t)) {
			return true
		}
	}
	return false
}

// spanEnd is a span's end; an open span (no To) runs to at least t.
func spanEnd(s Span, t time.Time) time.Time {
	if s.To.IsZero() {
		if t.After(s.From) {
			return t
		}
		return s.From
	}
	return s.To
}

// covered is how much of [from, to] the spans cover, overlaps counted
// once.
func covered(spans []Span, from, to time.Time) time.Duration {
	type iv struct{ a, b time.Time }
	var ivs []iv
	for _, s := range spans {
		a, b := s.From, spanEnd(s, to)
		if a.Before(from) {
			a = from
		}
		if b.After(to) {
			b = to
		}
		if b.After(a) {
			ivs = append(ivs, iv{a, b})
		}
	}
	sort.Slice(ivs, func(i, j int) bool { return ivs[i].a.Before(ivs[j].a) })
	var total time.Duration
	var cur *iv
	for i := range ivs {
		v := ivs[i]
		if cur == nil || v.a.After(cur.b) {
			if cur != nil {
				total += cur.b.Sub(cur.a)
			}
			cur = &iv{v.a, v.b}
			continue
		}
		if v.b.After(cur.b) {
			cur.b = v.b
		}
	}
	if cur != nil {
		total += cur.b.Sub(cur.a)
	}
	return total
}

// stepOf is the usual spacing of points: the median gap; 0 for fewer
// than two.
func stepOf(points []metrics.Point) time.Duration {
	if len(points) < 2 {
		return 0
	}
	gaps := make([]float64, 0, len(points)-1)
	for i := 1; i < len(points); i++ {
		gaps = append(gaps, float64(points[i].T.Sub(points[i-1].T)))
	}
	return time.Duration(Median(gaps))
}

// since is the points after t.
func since(points []metrics.Point, t time.Time) []metrics.Point {
	i := sort.Search(len(points), func(i int) bool { return points[i].T.After(t) })
	return points[i:]
}

// until is the points at or before t.
func until(points []metrics.Point, t time.Time) []metrics.Point {
	i := sort.Search(len(points), func(i int) bool { return points[i].T.After(t) })
	return points[:i]
}

// ranks are the ranks of xs from 1, ties given their mean rank.
func ranks(xs []float64) []float64 {
	n := len(xs)
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return xs[idx[a]] < xs[idx[b]] })
	r := make([]float64, n)
	for i := 0; i < n; {
		j := i
		for j+1 < n && xs[idx[j+1]] == xs[idx[i]] {
			j++
		}
		mean := float64(i+j)/2 + 1
		for k := i; k <= j; k++ {
			r[idx[k]] = mean
		}
		i = j + 1
	}
	return r
}

// tieGroups are the sizes of the groups of equal values in xs, of two or
// more.
func tieGroups(xs []float64) []int {
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	var out []int
	for i := 0; i < len(s); {
		j := i
		for j+1 < len(s) && s[j+1] == s[i] {
			j++
		}
		if j > i {
			out = append(out, j-i+1)
		}
		i = j + 1
	}
	return out
}

// hoursFrom are the moments of points in hours after t0.
func hoursFrom(points []metrics.Point, t0 time.Time) []float64 {
	out := make([]float64, len(points))
	for i, p := range points {
		out[i] = p.T.Sub(t0).Hours()
	}
	return out
}
