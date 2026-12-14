package stats

import (
	"math"
	"sort"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// The trend test's settings (decision 1).
const (
	// TrendAlpha is the two-sided level a trend must pass.
	TrendAlpha = 0.01
	// TrendMinPoints is the fewest points a trend is judged on.
	TrendMinPoints = 6
	// exactUpTo is the largest n whose p comes from the exact null
	// distribution (when it has no ties).
	exactUpTo = 10
	// rangeZ is the normal quantile of Sen's 90% range of the slope
	// (decision 2).
	rangeZ = 1.645
	// lagZ is the bound a rank autocorrelation must pass to count in
	// Hamed and Rao's correction: |r_k| > 1.96/√n.
	lagZ = 1.96
)

// MK is a Mann–Kendall test's answer.
type MK struct {
	// N is how many values it was given; S the statistic: the count of
	// pairs that rise less the count that fall.
	N int
	S float64
	// Var is the variance of S under no trend, with the ties correction
	// and, when Corrected, Hamed and Rao's correction for autocorrelation
	// (Factor is n/n*, at least 1).
	Var       float64
	Factor    float64
	Corrected bool
	// Exact says P comes from the exact null distribution (n ≤ 10 with no
	// ties); otherwise from the normal approximation, with the continuity
	// correction (Z).
	Exact bool
	Z     float64
	// P is two-sided.
	P float64
}

// Significant says the test found a trend: at least TrendMinPoints
// values and p below TrendAlpha.
func (m MK) Significant() bool { return m.N >= TrendMinPoints && m.P < TrendAlpha }

// Rising says S is positive.
func (m MK) Rising() bool { return m.S > 0 }

// MannKendall tests xs, equally spaced in time, for a monotonic trend
// (decision 1): exact for n ≤ 10 with no ties; otherwise the normal
// approximation with the ties correction and Hamed and Rao's variance
// correction, from the ranks of xs less its Theil–Sen line at the lags
// whose autocorrelation is significant.
func MannKendall(xs []float64) MK { return mannKendall(xs, true) }

func mannKendall(xs []float64, correct bool) MK {
	n := len(xs)
	m := MK{N: n, Factor: 1, P: 1}
	if n < 2 {
		return m
	}
	var s float64
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			s += sgn(xs[j] - xs[i])
		}
	}
	m.S = s
	nf := float64(n)
	v := nf * (nf - 1) * (2*nf + 5)
	ties := tieGroups(xs)
	for _, t := range ties {
		tf := float64(t)
		v -= tf * (tf - 1) * (2*tf + 5)
	}
	m.Var = v / 18
	if n <= exactUpTo && len(ties) == 0 {
		m.Exact = true
		m.P = exactP(n, s)
		return m
	}
	if correct && n >= 3 {
		m.Factor = hamedRao(xs)
		m.Corrected = true
		m.Var *= m.Factor
	}
	if m.Var <= 0 {
		return m
	}
	switch {
	case s > 0:
		m.Z = (s - 1) / math.Sqrt(m.Var)
	case s < 0:
		m.Z = (s + 1) / math.Sqrt(m.Var)
	}
	m.P = math.Min(1, math.Erfc(math.Abs(m.Z)/math.Sqrt2))
	return m
}

func sgn(x float64) float64 {
	switch {
	case x > 0:
		return 1
	case x < 0:
		return -1
	}
	return 0
}

// exactP is the two-sided p of S for n values with no ties, from the
// Mahonian distribution of the count of inversions (the falling pairs),
// worked out by dynamic programming: P(|S'| ≥ |S|).
func exactP(n int, s float64) float64 {
	pairs := n * (n - 1) / 2
	// counts[k] is how many orders of n values have k inversions.
	counts := []float64{1}
	for m := 2; m <= n; m++ {
		next := make([]float64, len(counts)+m-1)
		for k, c := range counts {
			for j := 0; j < m; j++ {
				next[k+j] += c
			}
		}
		counts = next
	}
	var total float64
	for _, c := range counts {
		total += c
	}
	// S = pairs − 2·inversions; |S| ≥ |s| means inversions ≤ d or ≥ pairs − d.
	d := int(math.Floor((float64(pairs) - math.Abs(s)) / 2))
	var tail float64
	for k := 0; k <= d && k < len(counts); k++ {
		tail += counts[k]
	}
	return math.Min(1, 2*tail/total)
}

// hamedRao is Hamed and Rao's n/n*: 1 + 2/(n(n−1)(n−2)) Σ (n−k)(n−k−1)(n−k−2) r_k
// over the lags k whose rank autocorrelation r_k of the series less its
// Theil–Sen line passes ±1.96/√n. It is never less than 1: a negative
// autocorrelation is not let make a trend more significant than the
// plain test finds it.
func hamedRao(xs []float64) float64 {
	n := len(xs)
	ts := make([]float64, n)
	for i := range ts {
		ts[i] = float64(i)
	}
	slope, _ := theilSen(ts, xs)
	d := make([]float64, n)
	for i, x := range xs {
		d[i] = x - slope*float64(i)
	}
	r := acf(ranks(d), n-1)
	bound := lagZ / math.Sqrt(float64(n))
	nf := float64(n)
	var sum float64
	for k := 1; k < n && k < len(r); k++ {
		if math.Abs(r[k]) > bound {
			kf := float64(k)
			sum += (nf - kf) * (nf - kf - 1) * (nf - kf - 2) * r[k]
		}
	}
	f := 1 + 2/(nf*(nf-1)*(nf-2))*sum
	if math.IsNaN(f) || f < 1 {
		return 1
	}
	return f
}

// acf is the sample autocorrelation of xs at lags 0 to maxLag, the
// biased estimator (each sum over n): r_0 is 1; all 0 for a constant
// series.
func acf(xs []float64, maxLag int) []float64 {
	n := len(xs)
	if maxLag >= n {
		maxLag = n - 1
	}
	if maxLag < 0 {
		return nil
	}
	var mean float64
	for _, x := range xs {
		mean += x
	}
	mean /= float64(n)
	var c0 float64
	for _, x := range xs {
		c0 += (x - mean) * (x - mean)
	}
	out := make([]float64, maxLag+1)
	if c0 == 0 {
		return out
	}
	for k := 0; k <= maxLag; k++ {
		var c float64
		for i := 0; i+k < n; i++ {
			c += (xs[i] - mean) * (xs[i+k] - mean)
		}
		out[k] = c / c0
	}
	return out
}

// theilSen is the median of the slopes between every two points of
// different t, and the median of y less that slope's line. NaN when no
// two points differ in t.
func theilSen(ts, ys []float64) (slope, intercept float64) {
	slopes := pairSlopes(ts, ys)
	if len(slopes) == 0 {
		return math.NaN(), math.NaN()
	}
	sort.Float64s(slopes)
	slope = sortedQuantile(slopes, 0.5)
	res := make([]float64, len(ys))
	for i := range ys {
		res[i] = ys[i] - slope*ts[i]
	}
	return slope, Median(res)
}

func pairSlopes(ts, ys []float64) []float64 {
	n := len(ts)
	out := make([]float64, 0, n*(n-1)/2)
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if dt := ts[j] - ts[i]; dt != 0 {
				out = append(out, (ys[j]-ys[i])/dt)
			}
		}
	}
	return out
}

// senRange is Sen's range of the slope at the normal quantile z, from
// the variance of S: with N slopes and C = z√Var, the slopes of rank
// (N − C)/2 and (N + C)/2 + 1, read between ranks.
func senRange(ts, ys []float64, varS, z float64) (low, high float64) {
	slopes := pairSlopes(ts, ys)
	if len(slopes) == 0 {
		return math.NaN(), math.NaN()
	}
	sort.Float64s(slopes)
	nf := float64(len(slopes))
	c := z * math.Sqrt(math.Max(varS, 0))
	m1 := (nf - c) / 2
	m2 := (nf+c)/2 + 1
	return rankOf(slopes, m1), rankOf(slopes, m2)
}

// rankOf is the value at a 1-based rank of sorted s, read between ranks
// and held within the ends.
func rankOf(s []float64, r float64) float64 {
	r = math.Max(1, math.Min(float64(len(s)), r))
	lo := int(math.Floor(r))
	hi := int(math.Ceil(r))
	w := r - float64(lo)
	return s[lo-1]*(1-w) + s[hi-1]*w
}

// Trend is what TrendOf found in a series: its test, and its slope per
// hour with the 90% range (decision 2).
type Trend struct {
	MK
	Slope Slope
	// Start is the first point's moment, and Level the line's value at the
	// last point.
	Start, End time.Time
	Level      float64
	intercept  float64
}

// At is the trend line's value at t.
func (tr Trend) At(t time.Time) float64 {
	return tr.intercept + tr.Slope.PerHour*t.Sub(tr.Start).Hours()
}

// TrendOf tests points (one a cycle: the floors) for a trend and gives
// its Theil–Sen slope per hour with Sen's 90% range, from the same
// variance the test used.
func TrendOf(points []metrics.Point) Trend {
	points = clean(points)
	tr := Trend{MK: MannKendall(valuesOf(points))}
	if len(points) < 2 {
		return tr
	}
	tr.Start, tr.End = points[0].T, points[len(points)-1].T
	ts := hoursFrom(points, tr.Start)
	ys := valuesOf(points)
	slope, icept := theilSen(ts, ys)
	if math.IsNaN(slope) {
		return tr
	}
	low, high := senRange(ts, ys, tr.Var, rangeZ)
	tr.Slope = Slope{PerHour: slope, Low: low, High: high}
	tr.intercept = icept
	tr.Level = tr.At(tr.End)
	return tr
}

// Pettitt tests xs for one change of level by Pettitt's rank test
// (decision 3): K is the largest |U_t|, where U_t = Σ_{i≤t<j} sgn(x_i − x_j),
// and p its approximate two-sided p, 2·exp(−6K²/(n³+n²)). first is the
// index of the first value after the change: where |U_t| is largest
// against its own spread under no change, √(t(n−t)(n+1)/3). Plain
// Pettitt takes the largest |U_t| itself, which draws a change near
// either end toward the middle (a step at 72 of 84 points was put at 64);
// the test's p is the same either way. For fewer than 3 values there is
// none: first 0, p 1.
func Pettitt(xs []float64) (first int, k, p float64) {
	n := len(xs)
	if n < 3 {
		return 0, 0, 1
	}
	r := ranks(xs)
	nf := float64(n)
	var sum float64
	best, bestZ := -1.0, -1.0
	for t := 1; t < n; t++ {
		sum += r[t-1]
		u := math.Abs(2*sum - float64(t)*(nf+1))
		best = math.Max(best, u)
		tf := float64(t)
		if z := u / math.Sqrt(tf*(nf-tf)*(nf+1)/3); z > bestZ {
			bestZ, first = z, t
		}
	}
	p = math.Min(1, 2*math.Exp(-6*best*best/(nf*nf*nf+nf*nf)))
	return first, best, p
}

// pettittPlain is the change point plain Pettitt gives: the t of the
// largest |U_t|.
func pettittPlain(xs []float64) int {
	r := ranks(xs)
	nf := float64(len(xs))
	var sum float64
	best, at := -1.0, 0
	for t := 1; t < len(xs); t++ {
		sum += r[t-1]
		if u := math.Abs(2*sum - float64(t)*(nf+1)); u > best {
			best, at = u, t
		}
	}
	return at
}

// Hinge is where a series that is flat and then sloped starts its slope
// (decision 3: a trend's onset): the index of the point after which the
// least-squares fit of a flat part and a sloped part joined there is
// best; 0 when it is sloped from the first point.
func Hinge(ts, ys []float64) int {
	n := len(ts)
	if n < 3 {
		return 0
	}
	best, at := math.Inf(1), 0
	for k := 0; k < n-1; k++ {
		// y = a + b·max(0, t − t_k), by least squares.
		var sx, sy, sxx, sxy float64
		for i := 0; i < n; i++ {
			x := math.Max(0, ts[i]-ts[k])
			sx += x
			sy += ys[i]
			sxx += x * x
			sxy += x * ys[i]
		}
		nf := float64(n)
		den := nf*sxx - sx*sx
		if den == 0 {
			continue
		}
		b := (nf*sxy - sx*sy) / den
		a := (sy - b*sx) / nf
		var sse float64
		for i := 0; i < n; i++ {
			e := ys[i] - a - b*math.Max(0, ts[i]-ts[k])
			sse += e * e
		}
		// A later hinge must be clearly better: ties go to the earlier.
		if sse < best*(1-1e-9) {
			best, at = sse, k
		}
	}
	return at
}
