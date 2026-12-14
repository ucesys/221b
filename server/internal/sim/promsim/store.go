package promsim

import (
	"context"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/storage"
	"github.com/prometheus/prometheus/tsdb/chunkenc"
	"github.com/prometheus/prometheus/tsdb/chunks"
	"github.com/prometheus/prometheus/util/annotations"
)

// The store: series held in memory, each either a list of samples a
// script wrote or a function of time (the simulated cluster's own
// series), read through Prometheus's storage interfaces so that its own
// engine evaluates every query. Nothing after the clock's now is visible,
// nothing older than the retention, as on a real Prometheus, and nothing
// from before the store started where a scenario says it started late.

// series is one series of the store.
type series struct {
	lset labels.Labels
	// owner is the scenario that wrote it, or "" for the cluster's own.
	owner string
	// ts and vs are the samples of a script, in time order.
	ts []int64
	vs []float64
	// gen, when set, gives the value at a time instead, every step from
	// from on; false means no sample there.
	gen  func(t int64) (float64, bool)
	from int64
	step int64
}

// samples are the series' samples in [mint, maxt].
func (s *series) samples(mint, maxt int64) []chunks.Sample {
	if mint > maxt {
		return nil
	}
	var out []chunks.Sample
	if s.gen != nil {
		if maxt < s.from || s.step <= 0 {
			return nil
		}
		k := int64(0)
		if mint > s.from {
			k = (mint - s.from + s.step - 1) / s.step
		}
		for t := s.from + k*s.step; t <= maxt; t += s.step {
			if v, ok := s.gen(t); ok {
				out = append(out, sample{t: t, f: v})
			}
		}
		return out
	}
	i := sort.Search(len(s.ts), func(i int) bool { return s.ts[i] >= mint })
	for ; i < len(s.ts) && s.ts[i] <= maxt; i++ {
		out = append(out, sample{t: s.ts[i], f: s.vs[i]})
	}
	return out
}

// has says whether the series has a sample in [mint, maxt].
func (s *series) has(mint, maxt int64) bool {
	if mint > maxt {
		return false
	}
	if s.gen != nil {
		return len(s.samples(max(mint, maxt-10*s.step), maxt)) > 0 || len(s.samples(mint, min(maxt, mint+10*s.step))) > 0 || len(s.samples(mint, maxt)) > 0
	}
	i := sort.Search(len(s.ts), func(i int) bool { return s.ts[i] >= mint })
	return i < len(s.ts) && s.ts[i] <= maxt
}

// last is the newest sample at or before t, within the lookback.
func (s *series) last(t, lookback int64) (int64, float64, bool) {
	smp := s.samples(t-lookback, t)
	if len(smp) == 0 {
		return 0, 0, false
	}
	x := smp[len(smp)-1]
	return x.T(), x.F(), true
}

// sample is one float sample; it is what Prometheus's list series take.
type sample struct {
	t int64
	f float64
}

func (s sample) T() int64                      { return s.t }
func (s sample) ST() int64                     { return 0 }
func (s sample) F() float64                    { return s.f }
func (s sample) H() *histogram.Histogram       { return nil }
func (s sample) FH() *histogram.FloatHistogram { return nil }
func (s sample) Type() chunkenc.ValueType      { return chunkenc.ValFloat }
func (s sample) Copy() chunks.Sample           { return s }

// querier reads the store over [mint, maxt], already narrowed to what
// the clock and the retention allow.
type querier struct {
	series     []*series
	mint, maxt int64
}

// Querier is storage.Queryable.
func (p *Prometheus) Querier(mint, maxt int64) (storage.Querier, error) {
	now := p.now().UnixMilli()
	if maxt > now {
		maxt = now
	}
	if lo := now - p.Retention().Milliseconds(); mint < lo {
		mint = lo
	}
	if _, floor := p.Started(time.UnixMilli(now)); !floor.IsZero() && mint < floor.UnixMilli() {
		mint = floor.UnixMilli()
	}
	p.mu.RLock()
	all := slices.Clone(p.series)
	p.mu.RUnlock()
	return &querier{series: all, mint: mint, maxt: maxt}, nil
}

func matches(ls labels.Labels, ms []*labels.Matcher) bool {
	for _, m := range ms {
		if !m.Matches(ls.Get(m.Name)) {
			return false
		}
	}
	return true
}

// Select is storage.Querier: the series are kept sorted, so the result
// is too.
func (q *querier) Select(_ context.Context, _ bool, hints *storage.SelectHints, ms ...*labels.Matcher) storage.SeriesSet {
	mint, maxt := q.mint, q.maxt
	if hints != nil && hints.Start != 0 && hints.End != 0 {
		mint, maxt = max(mint, hints.Start), min(maxt, hints.End)
	}
	var out []storage.Series
	for _, s := range q.series {
		if !matches(s.lset, ms) {
			continue
		}
		smp := s.samples(mint, maxt)
		if len(smp) == 0 {
			continue
		}
		out = append(out, storage.NewListSeries(s.lset, smp))
		if hints != nil && hints.Limit > 0 && len(out) >= hints.Limit {
			break
		}
	}
	return &seriesSet{list: out, i: -1}
}

// LabelValues is storage.LabelQuerier.
func (q *querier) LabelValues(_ context.Context, name string, hints *storage.LabelHints, ms ...*labels.Matcher) ([]string, annotations.Annotations, error) {
	set := map[string]bool{}
	for _, s := range q.series {
		if v := s.lset.Get(name); v != "" && !set[v] && matches(s.lset, ms) && s.has(q.mint, q.maxt) {
			set[v] = true
		}
	}
	return limited(set, hints), nil, nil
}

// LabelNames is storage.LabelQuerier.
func (q *querier) LabelNames(_ context.Context, hints *storage.LabelHints, ms ...*labels.Matcher) ([]string, annotations.Annotations, error) {
	set := map[string]bool{}
	for _, s := range q.series {
		if !matches(s.lset, ms) || !s.has(q.mint, q.maxt) {
			continue
		}
		s.lset.Range(func(l labels.Label) { set[l.Name] = true })
	}
	return limited(set, hints), nil, nil
}

func limited(set map[string]bool, hints *storage.LabelHints) []string {
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	if hints != nil && hints.Limit > 0 && len(out) > hints.Limit {
		out = out[:hints.Limit]
	}
	return out
}

func (q *querier) Close() error { return nil }

type seriesSet struct {
	list []storage.Series
	i    int
}

func (s *seriesSet) Next() bool                        { s.i++; return s.i < len(s.list) }
func (s *seriesSet) At() storage.Series                { return s.list[s.i] }
func (s *seriesSet) Err() error                        { return nil }
func (s *seriesSet) Warnings() annotations.Annotations { return nil }

// insertLocked adds series, keeping the store sorted by labels; a series
// of the same labels is replaced.
func (p *Prometheus) insertLocked(add ...*series) {
	for _, s := range add {
		i := sort.Search(len(p.series), func(i int) bool { return labels.Compare(p.series[i].lset, s.lset) >= 0 })
		if i < len(p.series) && labels.Equal(p.series[i].lset, s.lset) {
			p.series[i] = s
			continue
		}
		p.series = slices.Insert(p.series, i, s)
	}
}

// removeLocked drops the series of an owner.
func (p *Prometheus) removeLocked(owner string) {
	p.series = slices.DeleteFunc(p.series, func(s *series) bool { return s.owner == owner })
}

// oldest is the time of the oldest sample still kept, or false.
func (p *Prometheus) oldest(now int64) (int64, bool) {
	lo := now - p.Retention().Milliseconds()
	if _, floor := p.Started(time.UnixMilli(now)); !floor.IsZero() {
		lo = max(lo, floor.UnixMilli())
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	best := int64(math.MaxInt64)
	for _, s := range p.series {
		if first, ok := s.first(lo, now); ok && first < best {
			best = first
		}
	}
	return best, best != math.MaxInt64
}

// first is the time of the series' first sample in [mint, maxt], or false.
func (s *series) first(mint, maxt int64) (int64, bool) {
	if mint > maxt {
		return 0, false
	}
	if s.gen != nil {
		if s.step <= 0 || maxt < s.from {
			return 0, false
		}
		t := s.from
		if mint > s.from {
			t = s.from + (mint-s.from+s.step-1)/s.step*s.step
		}
		return t, t <= maxt
	}
	i := sort.Search(len(s.ts), func(i int) bool { return s.ts[i] >= mint })
	if i < len(s.ts) && s.ts[i] <= maxt {
		return s.ts[i], true
	}
	return 0, false
}
