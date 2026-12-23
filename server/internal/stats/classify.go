package stats

import (
	"math"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// The profile's settings (decision 6).
const (
	// MinHistory is the least history a profile is more than
	// too-little-history with; SeasonalHistory the least a seasonal one
	// needs.
	MinHistory      = 24 * time.Hour
	SeasonalHistory = 3 * 24 * time.Hour
	// quietShare is the share of hours with no increase that makes a
	// counter quiet.
	quietShare = 0.9
	// seasonalACF is the autocorrelation of hourly means, at a day or a
	// week, that makes a series seasonal; seasonPairs the fewest hours of
	// pairs a lag is judged on.
	seasonalACF = 0.5
	seasonPairs = 48
	// oscillatingGap is the longest a series may go without crossing its
	// median and still be oscillating.
	oscillatingGap = 2 * time.Hour
)

// Seasons are the seasons a series may follow: the day, then the week.
var Seasons = []time.Duration{24 * time.Hour, 7 * 24 * time.Hour}

var _ ClassifyFunc = Classify

// Classify works out the profile of a series from its points at step, a
// counter or not, the abnormal spans left out, as of now (decision 6). It
// fills the profile's own fields: Kind, Counter, Constant, the level and
// spread, the cycle, season and longest gap from the median, the slope,
// and the basis (the history's ends, its samples, what was left out and
// the exclusions that touched it). What the profile is of, its limit and
// how many series were pooled into points (Series) are the caller's; so
// is a cycle taken at the scrape step, which replaces the one Classify
// finds at step.
//
// The kinds are tested in order: too-little-history (under 24 hours
// kept), constant (its least is its greatest), quiet counter (no increase
// in at least 90% of hours), trending (a significant Mann–Kendall trend
// over hourly medians), seasonal (an autocorrelation of hourly means of at
// least 0.5 at a day or a week, with 3 days kept), oscillating (a cycle,
// or a crossing of its median at least every 2 hours) and noisy.
func Classify(points []metrics.Point, step time.Duration, counter bool, abnormal []Span, now time.Time) Profile {
	pr := Profile{Counter: counter, ProfiledAt: now}
	all := clean(points)
	if !now.IsZero() {
		all = until(all, now)
	}
	if len(all) > 0 {
		from, to := all[0].T, all[len(all)-1].T
		pr.HistoryStart, pr.HistoryEnd = from, to
		for _, s := range abnormal {
			if !spanEnd(s, to).Before(from) && !s.From.After(to) {
				pr.Exclusions = append(pr.Exclusions, s)
			}
		}
		pr.Excluded = covered(abnormal, from, to)
	}
	kept := Mask(all, abnormal)
	pr.Samples = len(kept)
	pr.Kind = ProfileTooLittleHistory
	if len(kept) == 0 {
		return pr
	}
	if step <= 0 {
		step = stepOf(kept)
	}
	vs := valuesOf(kept)
	pr.Median, pr.MAD = Median(vs), MAD(vs)
	pr.Low, pr.High = Quantile(vs, 0.01), Quantile(vs, 0.99)
	pr.Min, pr.Max = minOf(vs), maxOf(vs)
	if counter {
		pr.MaxHourlyIncrease = maxHourlyIncrease(kept, step)
	}
	pr.LongestMedianGap = longestGap(kept, pr.Median, step)
	if c, ok := Cycle(kept, step); ok {
		pr.Cycle = c
	}
	hourly := hourlyMedians(kept)
	if len(hourly) >= 2 {
		tr := TrendOf(hourly)
		pr.SlopePerHour = tr.Slope.PerHour
		if math.IsNaN(pr.SlopePerHour) {
			pr.SlopePerHour = 0
		}
	}
	if pr.HistoryEnd.Sub(pr.HistoryStart)-pr.Excluded < MinHistory {
		return pr
	}
	switch {
	case pr.Min == pr.Max:
		v := pr.Min
		pr.Constant = &v
		pr.Kind = ProfileConstant
	case counter && quietCounter(kept):
		pr.Kind = ProfileQuietCounter
	case MannKendall(valuesOf(hourly)).Significant():
		pr.Kind = ProfileTrending
	default:
		if season, ok := seasonOf(kept, pr.HistoryEnd.Sub(pr.HistoryStart)-pr.Excluded); ok {
			pr.Season = season
			pr.Kind = ProfileSeasonal
			break
		}
		if pr.Cycle > 0 || (pr.LongestMedianGap > 0 && pr.LongestMedianGap <= oscillatingGap) {
			pr.Kind = ProfileOscillating
			break
		}
		pr.Kind = ProfileNoisy
	}
	return pr
}

func minOf(xs []float64) float64 {
	m := math.Inf(1)
	for _, x := range xs {
		m = math.Min(m, x)
	}
	return m
}

func maxOf(xs []float64) float64 {
	m := math.Inf(-1)
	for _, x := range xs {
		m = math.Max(m, x)
	}
	return m
}

// increase is a counter's increase over points, a fall taken for a
// reset as Prometheus takes it (the value after it is all increase).
func increase(points []metrics.Point) float64 {
	var inc float64
	for i := 1; i < len(points); i++ {
		d := points[i].V - points[i-1].V
		if d < 0 {
			d = points[i].V
		}
		inc += d
	}
	return inc
}

// maxHourlyIncrease is the greatest increase of a counter over any hour
// of its points (a sliding hour), not counting a step across a gap of
// more than two steps (left out as abnormal, or not scraped).
func maxHourlyIncrease(points []metrics.Point, step time.Duration) float64 {
	var best float64
	for _, p := range HourlyIncrease(points, step) {
		best = math.Max(best, p.V)
	}
	return best
}

// HourlyIncrease is, at each point of a counter, its increase over the
// hour before it, resets allowed for, not counting a step across a gap of
// more than two steps: the quantity a profile's MaxHourlyIncrease is the
// greatest of, so that a chart may draw the two together (MX-45). In the
// first hour of the points it is the increase since the first of them.
func HourlyIncrease(points []metrics.Point, step time.Duration) []metrics.Point {
	gap := 2 * step
	if gap <= 0 {
		gap = time.Hour
	}
	// cum[i] is the increase from points[0] to points[i].
	cum := make([]float64, len(points))
	for i := 1; i < len(points); i++ {
		d := points[i].V - points[i-1].V
		if d < 0 {
			d = points[i].V
		}
		if points[i].T.Sub(points[i-1].T) > gap {
			d = 0
		}
		cum[i] = cum[i-1] + d
	}
	out := make([]metrics.Point, len(points))
	j := 0
	for i := range points {
		for points[i].T.Sub(points[j].T) > time.Hour {
			j++
		}
		out[i] = metrics.Point{T: points[i].T, V: cum[i] - cum[j]}
	}
	return out
}

// quietCounter says a counter did not increase in at least 90% of the
// hours its points cover.
func quietCounter(points []metrics.Point) bool {
	type hour struct {
		first, last float64
		inc         float64
		n           int
	}
	hours := map[int64]*hour{}
	var order []int64
	var prev *metrics.Point
	for i := range points {
		p := points[i]
		k := p.T.Truncate(time.Hour).Unix()
		h := hours[k]
		if h == nil {
			h = &hour{}
			hours[k] = h
			order = append(order, k)
		}
		if prev != nil && p.T.Sub(prev.T) <= time.Hour {
			d := p.V - prev.V
			if d < 0 {
				d = p.V
			}
			h.inc += d
		}
		h.n++
		prev = &points[i]
	}
	if len(order) == 0 {
		return false
	}
	quiet := 0
	for _, k := range order {
		if hours[k].inc == 0 {
			quiet++
		}
	}
	return float64(quiet) >= quietShare*float64(len(order))
}

// longestGap is the longest the series went without crossing its median
// (touching it counts as crossing). A run is cut where the points stop
// for more than two steps, as where a span was left out.
func longestGap(points []metrics.Point, median float64, step time.Duration) time.Duration {
	if len(points) == 0 {
		return 0
	}
	gap := 2 * step
	if gap <= 0 {
		gap = time.Hour
	}
	var longest time.Duration
	start := points[0].T
	side := sgn(points[0].V - median)
	for i := 1; i < len(points); i++ {
		p := points[i]
		s := sgn(p.V - median)
		if p.T.Sub(points[i-1].T) > gap {
			longest = max(longest, points[i-1].T.Sub(start))
			start, side = p.T, s
			continue
		}
		if s == 0 || side == 0 || s != side {
			longest = max(longest, p.T.Sub(start))
			start, side = p.T, s
		}
	}
	return max(longest, points[len(points)-1].T.Sub(start))
}

// hourlyMedians are the median of each clock hour's points, at the
// hour's start.
func hourlyMedians(points []metrics.Point) []metrics.Point {
	return byHour(points, Median)
}

// hourlyMeans are the mean of each clock hour's points.
func hourlyMeans(points []metrics.Point) []metrics.Point {
	return byHour(points, func(xs []float64) float64 {
		var s float64
		for _, x := range xs {
			s += x
		}
		return s / float64(len(xs))
	})
}

func byHour(points []metrics.Point, f func([]float64) float64) []metrics.Point {
	var out []metrics.Point
	for i := 0; i < len(points); {
		h := points[i].T.Truncate(time.Hour)
		j := i
		for j < len(points) && points[j].T.Truncate(time.Hour).Equal(h) {
			j++
		}
		out = append(out, metrics.Point{T: h, V: f(valuesOf(points[i:j]))})
		i = j
	}
	return out
}

// seasonOf is the season a series follows: the autocorrelation of its
// hourly means at a day (then a week) of at least 0.5, each lag judged
// only where at least two days of pairs are kept and 3 days of history
// are. The autocorrelation here is each lag's mean product over its pairs
// (not over every hour), so that a lag that is a large share of the
// history is not marked down for it.
func seasonOf(points []metrics.Point, kept time.Duration) (time.Duration, bool) {
	if kept < SeasonalHistory {
		return 0, false
	}
	means := hourlyMeans(points)
	grid, _ := onGrid(means, time.Hour, 0)
	for _, season := range Seasons {
		lag := int(season / time.Hour)
		if r, ok := lagCorrelation(grid, lag, seasonPairs); ok && r >= seasonalACF {
			return season, true
		}
	}
	return 0, false
}

// lagCorrelation is the autocorrelation of a grid (NaN for missing) at
// one lag: the mean product of the pairs present over the variance; false
// with fewer than minPairs pairs.
func lagCorrelation(xs []float64, lag, minPairs int) (float64, bool) {
	var mean float64
	var n int
	for _, x := range xs {
		if !math.IsNaN(x) {
			mean += x
			n++
		}
	}
	if n == 0 {
		return 0, false
	}
	mean /= float64(n)
	var v float64
	for _, x := range xs {
		if !math.IsNaN(x) {
			v += (x - mean) * (x - mean)
		}
	}
	v /= float64(n)
	var c float64
	var pairs int
	for i := 0; i+lag < len(xs); i++ {
		a, b := xs[i], xs[i+lag]
		if math.IsNaN(a) || math.IsNaN(b) {
			continue
		}
		c += (a - mean) * (b - mean)
		pairs++
	}
	if pairs < minPairs || v == 0 {
		return 0, false
	}
	return math.Min(1, c/float64(pairs)/v), true
}
