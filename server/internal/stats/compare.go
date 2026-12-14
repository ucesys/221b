package stats

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// The comparisons' settings (decision 11).
const (
	// ChangeAtLeast is the least robust z a change is ranked with; less is
	// not a change worth naming.
	ChangeAtLeast = 3.0
	// OddAbove is the robust z beyond which a series is the odd one out,
	// among at least OddAmong series.
	OddAbove = 3.5
	OddAmong = 3
	// CorrelatedAt is the least |ρ| reported, on at least correlatePairs
	// pairs of first differences.
	CorrelatedAt   = 0.6
	correlatePairs = 10
	// epsilonShare is the least spread a robust z divides by, as a share
	// of the baseline's level, so that a baseline that never moved does
	// not make every change infinite.
	epsilonShare = 0.01
	epsilonFloor = 1e-9
)

var (
	_ RankChangesFunc  = RankChanges
	_ ComparePeersFunc = ComparePeers
	_ CorrelateFunc    = Correlate
)

// epsilon is the least spread for a level.
func epsilon(level float64) float64 {
	return math.Max(epsilonShare*math.Abs(level), epsilonFloor)
}

// key is a series' identity: its labels, its metric's name among them.
func key(labels map[string]string) string {
	names := make([]string, 0, len(labels))
	for k := range labels {
		names = append(names, k)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, k := range names {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(labels[k])
		b.WriteByte(',')
	}
	return b.String()
}

// split is a series' labels less its metric's name, and the name.
func split(labels map[string]string) (map[string]string, string) {
	out := make(map[string]string, len(labels))
	for k, v := range labels {
		if k != "__name__" {
			out[k] = v
		}
	}
	return out, labels["__name__"]
}

// RankChanges ranks the series of window by how far each moved from the
// same series (the same labels) of baseline, the largest first (decision
// 11): robust z, |median of the window − median of the baseline| /
// max(1.4826 × MAD of the baseline, ε). A series may have two baselines
// (the hours just before, and the same hours a week earlier where the
// store reaches): baseline may hold the same labels twice, and the larger
// z counts. Its onset is Pettitt's change point over the baseline just
// before and the window, where it is significant, else the window's
// start. Series with no baseline, and moves under ChangeAtLeast, are left
// out.
func RankChanges(window, baseline []metrics.Series, step time.Duration) []Change {
	bases := map[string][][]metrics.Point{}
	for _, b := range baseline {
		k := key(b.Labels)
		bases[k] = append(bases[k], clean(b.Points))
	}
	var out []Change
	for _, w := range window {
		wp := clean(w.Points)
		if len(wp) == 0 {
			continue
		}
		after := Median(valuesOf(wp))
		best := Change{Size: -1}
		var adjacent []metrics.Point
		for _, bp := range bases[key(w.Labels)] {
			if len(bp) == 0 {
				continue
			}
			vs := valuesOf(bp)
			before := Median(vs)
			z := math.Abs(after-before) / math.Max(MAD(vs), epsilon(before))
			if z > best.Size {
				best.Size, best.Before, best.After = z, before, after
			}
			// The baseline that ends nearest the window's start is the one
			// just before it.
			if last := bp[len(bp)-1].T; !last.After(wp[0].T) && (adjacent == nil || last.After(adjacent[len(adjacent)-1].T)) {
				adjacent = bp
			}
		}
		if best.Size < ChangeAtLeast || math.IsNaN(best.Size) || math.IsInf(best.Size, 0) {
			continue
		}
		best.Labels, best.Metric = split(w.Labels)
		best.Direction = Up
		if best.After < best.Before {
			best.Direction = Down
		}
		best.Onset = wp[0].T
		joined := append(append([]metrics.Point(nil), adjacent...), wp...)
		if first, _, p := Pettitt(valuesOf(joined)); p < TrendAlpha && first > 0 {
			best.Onset = joined[first].T
		}
		out = append(out, best)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Size != out[j].Size {
			return out[i].Size > out[j].Size
		}
		return key(out[i].Labels)+out[i].Metric < key(out[j].Labels)+out[j].Metric
	})
	return out
}

// ComparePeers finds the series that stand out among series told apart by
// the label by (decision 11): each series' level is the median of its
// points, and one is odd when its robust z against the levels of all of
// them, |level − median| / max(1.4826 × MAD, ε), passes 3.5, among at
// least 3 series. The oddest come first.
func ComparePeers(series []metrics.Series, by string) []Odd {
	type level struct {
		name string
		v    float64
	}
	var levels []level
	for _, s := range series {
		pts := clean(s.Points)
		if len(pts) == 0 {
			continue
		}
		name := s.Labels[by]
		if name == "" {
			l, _ := split(s.Labels)
			name = strings.TrimSuffix(key(l), ",")
		}
		levels = append(levels, level{name, Median(valuesOf(pts))})
	}
	if len(levels) < OddAmong {
		return nil
	}
	vs := make([]float64, len(levels))
	for i, l := range levels {
		vs[i] = l.v
	}
	m := Median(vs)
	spread := math.Max(MAD(vs), epsilon(m))
	var out []Odd
	for _, l := range levels {
		z := (l.v - m) / spread
		if math.Abs(z) <= OddAbove {
			continue
		}
		o := Odd{Name: l.name, Value: l.v, PeersMedian: m, Z: z, Direction: Up}
		if z < 0 {
			o.Direction = Down
		}
		out = append(out, o)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if math.Abs(out[i].Z) != math.Abs(out[j].Z) {
			return math.Abs(out[i].Z) > math.Abs(out[j].Z)
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Correlate finds the series of others that moved with target (decision
// 11): Spearman's ρ on the first differences of the two at step, the
// other shifted by lags of up to maxLag steps either way (a positive lag:
// the other moved first), the lag of the largest |ρ| kept, reported at
// |ρ| ≥ 0.6 on at least 10 pairs. The strongest come first.
func Correlate(target metrics.Series, others []metrics.Series, step time.Duration, maxLag int) []Correlation {
	if step <= 0 {
		return nil
	}
	td := diffs(target.Points, step)
	if len(td) == 0 {
		return nil
	}
	slots := make([]int64, 0, len(td))
	for s := range td {
		slots = append(slots, s)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	var out []Correlation
	for _, o := range others {
		od := diffs(o.Points, step)
		if len(od) == 0 {
			continue
		}
		best, bestLag, found := 0.0, 0, false
		for lag := -maxLag; lag <= maxLag; lag++ {
			var xs, ys []float64
			for _, slot := range slots {
				if v, ok := od[slot-int64(lag)]; ok {
					xs = append(xs, td[slot])
					ys = append(ys, v)
				}
			}
			if len(xs) < correlatePairs {
				continue
			}
			rho := spearman(xs, ys)
			if math.IsNaN(rho) {
				continue
			}
			a, b := math.Abs(rho), math.Abs(best)
			if !found || a > b+1e-12 || (math.Abs(a-b) <= 1e-12 && abs(lag) < abs(bestLag)) {
				best, bestLag, found = rho, lag, true
			}
		}
		if !found || math.Abs(best) < CorrelatedAt {
			continue
		}
		labels, metric := split(o.Labels)
		out = append(out, Correlation{Labels: labels, Metric: metric, Rho: best, Lag: time.Duration(bestLag) * step})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if math.Abs(out[i].Rho) != math.Abs(out[j].Rho) {
			return math.Abs(out[i].Rho) > math.Abs(out[j].Rho)
		}
		return key(out[i].Labels)+out[i].Metric < key(out[j].Labels)+out[j].Metric
	})
	return out
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// diffs are a series' first differences on the grid of step, by the slot
// of the later point (its moment / step): only between neighbouring
// slots.
func diffs(points []metrics.Point, step time.Duration) map[int64]float64 {
	pts := clean(points)
	at := make(map[int64]float64, len(pts))
	for _, p := range pts {
		at[int64(math.Round(float64(p.T.UnixNano())/float64(step)))] = p.V
	}
	out := make(map[int64]float64, len(at))
	for slot, v := range at {
		if prev, ok := at[slot-1]; ok {
			out[slot] = v - prev
		}
	}
	return out
}

// spearman is Spearman's ρ: Pearson's r of the ranks; NaN when either is
// constant.
func spearman(xs, ys []float64) float64 {
	return pearson(ranks(xs), ranks(ys))
}

func pearson(xs, ys []float64) float64 {
	n := float64(len(xs))
	var mx, my float64
	for i := range xs {
		mx += xs[i]
		my += ys[i]
	}
	mx /= n
	my /= n
	var sxy, sxx, syy float64
	for i := range xs {
		dx, dy := xs[i]-mx, ys[i]-my
		sxy += dx * dy
		sxx += dx * dx
		syy += dy * dy
	}
	if sxx == 0 || syy == 0 {
		return math.NaN()
	}
	return sxy / math.Sqrt(sxx*syy)
}
