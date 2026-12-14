package stats

import (
	"math"
	"sort"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// The cycle's settings (decision 5).
const (
	// cycleWindow is how much of a series its cycle is taken from: the
	// last 24 hours, at most cycleMaxPoints points.
	cycleWindow    = 24 * time.Hour
	cycleMaxPoints = 2880
	// cycleMinLag is the shortest cycle in steps (scrape intervals), and
	// cycleMaxLen the longest.
	cycleMinLag = 4
	cycleMaxLen = 6 * time.Hour
	// cycleACF is the autocorrelation a cycle's peak must reach, and
	// cyclePeakRise how far above the lowest autocorrelation before it, so
	// that a slowly falling autocorrelation's ripple is not taken for a
	// cycle.
	cycleACF      = 0.3
	cyclePeakRise = 0.2
	// NoCycleFloor is the period floors are taken over when a series has
	// no cycle; a basis says so.
	NoCycleFloor = 30 * time.Minute
	// detrendPoints is the most points a Theil–Sen line is fitted to
	// directly; above it, to the medians of equal blocks.
	detrendPoints = 600
)

// CycleBuckets are the lengths a cycle is rounded up to, so that the
// steady lane asks one floor query for each (decision 5).
var CycleBuckets = []time.Duration{
	5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 20 * time.Minute, 30 * time.Minute,
	time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour,
}

var _ CycleFunc = Cycle

// Cycle is a series' own cycle (decision 5), from its points at step,
// normally the scrape interval: the autocorrelation of the last 24 hours
// less its Theil–Sen line, whose first local peak of at least 0.3 at a lag
// of 4 steps to 6 hours, rounded up to a bucket. False when it has none.
func Cycle(points []metrics.Point, step time.Duration) (time.Duration, bool) {
	points = clean(points)
	if len(points) < 2*cycleMinLag || step <= 0 {
		return 0, false
	}
	last := points[len(points)-1].T
	points = since(points, last.Add(-cycleWindow))
	grid, step := onGrid(points, step, cycleMaxPoints)
	maxLag := int(cycleMaxLen / step)
	if maxLag > len(grid)/2 {
		maxLag = len(grid) / 2
	}
	if maxLag <= cycleMinLag {
		return 0, false
	}
	r := gridACF(detrend(grid), maxLag+maxLag/10+1)
	// A peak is the highest within a tenth of its lag either way (a lag at
	// least), so that noise on the way up to it is not taken for it.
	lowest := math.Inf(1)
	for k := 1; k < len(r)-1; k++ {
		if r[k-1] < lowest {
			lowest = r[k-1]
		}
		if k < cycleMinLag || k > maxLag || r[k] < cycleACF || r[k]-lowest < cyclePeakRise {
			continue
		}
		w := max(1, k/10)
		peak := true
		for j := max(1, k-w); j <= min(len(r)-1, k+w); j++ {
			if r[j] > r[k] {
				peak = false
				break
			}
		}
		if peak {
			return bucketUp(time.Duration(k) * step)
		}
	}
	return 0, false
}

// bucketUp is the shortest bucket at least d long; false beyond the
// longest.
func bucketUp(d time.Duration) (time.Duration, bool) {
	for _, b := range CycleBuckets {
		if d <= b {
			return b, true
		}
	}
	return 0, false
}

// onGrid puts points on a grid of step from the first, a missing moment
// NaN; with more than most moments, each cell is the mean of as many
// steps as it takes, and the step grows to match.
func onGrid(points []metrics.Point, step time.Duration, most int) ([]float64, time.Duration) {
	if len(points) == 0 {
		return nil, step
	}
	t0 := points[0].T
	span := points[len(points)-1].T.Sub(t0)
	n := int(span/step) + 1
	factor := 1
	if most > 0 && n > most {
		factor = (n + most - 1) / most
		step *= time.Duration(factor)
		n = int(span/step) + 1
	}
	sums := make([]float64, n)
	counts := make([]int, n)
	for _, p := range points {
		i := int(math.Round(float64(p.T.Sub(t0)) / float64(step)))
		if i >= 0 && i < n {
			sums[i] += p.V
			counts[i]++
		}
	}
	out := make([]float64, n)
	for i := range out {
		if counts[i] == 0 {
			out[i] = math.NaN()
			continue
		}
		out[i] = sums[i] / float64(counts[i])
	}
	return out, step
}

// detrend is xs less its Theil–Sen line, missing moments kept missing.
// A long series is fitted through the medians of equal blocks.
func detrend(xs []float64) []float64 {
	var ts, ys []float64
	for i, x := range xs {
		if !math.IsNaN(x) {
			ts = append(ts, float64(i))
			ys = append(ys, x)
		}
	}
	if len(ts) < 3 {
		return xs
	}
	ts, ys = blockMedians(ts, ys, detrendPoints)
	slope, _ := theilSen(ts, ys)
	if math.IsNaN(slope) {
		return xs
	}
	out := make([]float64, len(xs))
	for i, x := range xs {
		out[i] = x - slope*float64(i)
	}
	return out
}

// blockMedians cuts the points into at most most blocks of equal count
// and gives the median moment and value of each.
func blockMedians(ts, ys []float64, most int) ([]float64, []float64) {
	n := len(ts)
	if n <= most {
		return ts, ys
	}
	size := (n + most - 1) / most
	var bt, by []float64
	for i := 0; i < n; i += size {
		j := min(i+size, n)
		bt = append(bt, Median(ts[i:j]))
		by = append(by, Median(ys[i:j]))
	}
	return bt, by
}

// gridACF is the autocorrelation of a grid with missing moments (NaN) at
// lags 0 to maxLag, the biased estimator over the moments present: each
// lag's sum of products over the pairs present, divided by the count
// present.
func gridACF(xs []float64, maxLag int) []float64 {
	var mean float64
	var n int
	for _, x := range xs {
		if !math.IsNaN(x) {
			mean += x
			n++
		}
	}
	out := make([]float64, maxLag+1)
	if n == 0 {
		return out
	}
	mean /= float64(n)
	var c0 float64
	for _, x := range xs {
		if !math.IsNaN(x) {
			c0 += (x - mean) * (x - mean)
		}
	}
	if c0 == 0 {
		return out
	}
	for k := 0; k <= maxLag && k < len(xs); k++ {
		var c float64
		for i := 0; i+k < len(xs); i++ {
			a, b := xs[i], xs[i+k]
			if math.IsNaN(a) || math.IsNaN(b) {
				continue
			}
			c += (a - mean) * (b - mean)
		}
		out[k] = c / c0
	}
	return out
}

// FloorsOf are the lowest values of points in each period, aligned to
// whole periods since the Unix epoch as a step-aligned min_over_time is
// (the highest, for a series that falls toward its limit): one point a
// period, at the period's end. A period holding fewer than half the
// points it should is left out, as the one still filling is.
func FloorsOf(points []metrics.Point, period time.Duration, highest bool) []metrics.Point {
	points = clean(points)
	if len(points) == 0 || period <= 0 {
		return nil
	}
	step := stepOf(points)
	need := 1
	if step > 0 {
		need = max(1, int(period/step)/2)
	}
	type cell struct {
		v float64
		n int
	}
	cells := map[int64]*cell{}
	var keys []int64
	p := int64(period)
	for _, pt := range points {
		k := (pt.T.UnixNano() + p - 1) / p // the period ending at or after pt
		c := cells[k]
		if c == nil {
			c = &cell{v: pt.V}
			cells[k] = c
			keys = append(keys, k)
		}
		if (highest && pt.V > c.v) || (!highest && pt.V < c.v) {
			c.v = pt.V
		}
		c.n++
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var out []metrics.Point
	for _, k := range keys {
		if c := cells[k]; c.n >= need {
			out = append(out, metrics.Point{T: time.Unix(0, k*p).UTC(), V: c.v})
		}
	}
	return out
}
