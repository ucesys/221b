package profiles

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// fakeStore answers the pass's queries from series given as functions of
// time, whose value holds over each step of the pass, with the caps of the
// metrics client on an answer: its series, its points, its size and the
// request's length. The engine of the simulated Prometheus gives the same at
// many times the cost, as the case on the engine of
// TestALargeNamespaceReadInPiecesHasTheProfilesOfTheWhole sees.
type fakeStore struct {
	series []fakeSeries
	// free has no caps.
	free bool
}

// The client's caps. A point is some 28 bytes of an answer.
const (
	fakeMaxSeries = 1000
	fakeMaxPoints = 250_000
	fakeMaxBody   = 32 << 20 / 28
	fakeMaxURL    = 8 << 10
)

// fakeSeries is a series, or what an expression makes of some.
type fakeSeries struct {
	labels map[string]string
	key    string
	at     func(t time.Time) (float64, bool)
}

func newFakeStore(gens []promsim.Generated, free bool) *fakeStore {
	f := &fakeStore{free: free}
	for _, g := range gens {
		f.series = append(f.series, fakeSeries{labels: g.Labels, key: seriesKey(g.Labels), at: g.Value})
	}
	slices.SortFunc(f.series, func(a, b fakeSeries) int { return strings.Compare(a.key, b.key) })
	return f
}

func (f *fakeStore) parse(query string) (parser.Expr, error) {
	if !f.free && len(url.QueryEscape(query)) > fakeMaxURL-200 {
		return nil, &metrics.StoreError{Status: 400, Message: "the request is longer than 8 KiB"}
	}
	return promParser.ParseExpr(query)
}

func (f *fakeStore) Query(ctx context.Context, query string, at time.Time) (metrics.Result, error) {
	e, err := f.parse(query)
	if err != nil {
		return metrics.Result{}, err
	}
	return f.answer(f.eval(e, at), at, at, Step)
}

func (f *fakeStore) QueryRange(ctx context.Context, query string, r metrics.Range) (metrics.Result, error) {
	e, err := f.parse(query)
	if err != nil {
		return metrics.Result{}, err
	}
	if !r.End.After(r.Start) {
		return metrics.Result{}, &metrics.StoreError{Status: 400, Message: "a range needs an end after its start"}
	}
	return f.answer(f.eval(e, r.End), r.Start, r.End, r.Step)
}

// answer is the series' points as the client gives them.
func (f *fakeStore) answer(list []fakeSeries, from, to time.Time, step time.Duration) (metrics.Result, error) {
	var res metrics.Result
	points, sent := 0, 0
	for _, s := range list {
		var ps []metrics.Point
		for t := from; !t.After(to); t = t.Add(step) {
			if v, ok := s.at(t); ok {
				ps = append(ps, metrics.Point{T: t, V: v})
			}
		}
		if len(ps) == 0 {
			continue
		}
		if f.free {
			res.Series = append(res.Series, metrics.Series{Labels: s.labels, Points: ps})
			continue
		}
		if sent += len(ps); sent > fakeMaxBody {
			return metrics.Result{}, &metrics.StoreError{Status: 200, TooLarge: true, Message: "the answer is larger than 32 MiB, and is not read"}
		}
		if len(res.Cut) > 0 {
			continue
		}
		if len(res.Series) == fakeMaxSeries {
			// The store itself sends no more than one past the cap.
			res.Cut = []string{"only the first 1000 series are kept: the answer was cut to the cap"}
			break
		}
		if left := fakeMaxPoints - points; len(ps) > left {
			res.Cut = []string{"the answer was cut to 250000 points"}
			ps = ps[:left]
		}
		points += len(ps)
		res.Series = append(res.Series, metrics.Series{Labels: s.labels, Points: ps})
	}
	return res, nil
}

// eval is what an expression the pass asks makes of the series; end is the
// moment of an instant query.
func (f *fakeStore) eval(e parser.Expr, end time.Time) []fakeSeries {
	switch e := e.(type) {
	case *parser.ParenExpr:
		return f.eval(e.Expr, end)
	case *parser.VectorSelector:
		var out []fakeSeries
		for _, s := range f.series {
			if !slices.ContainsFunc(e.LabelMatchers, func(m *labels.Matcher) bool { return !m.Matches(s.labels[m.Name]) }) {
				out = append(out, s)
			}
		}
		return out
	case *parser.Call:
		// Since when each series is there: min_over_time(timestamp(x)[14d:1h]).
		if sq, ok := e.Args[0].(*parser.SubqueryExpr); ok && e.Func.Name == "min_over_time" {
			ts, ok := sq.Expr.(*parser.Call)
			if !ok || ts.Func.Name != "timestamp" {
				break
			}
			var out []fakeSeries
			for _, s := range unnamed(f.eval(ts.Args[0], end)) {
				for t := end.Add(-sq.Range).Truncate(sq.Step).Add(sq.Step); !t.After(end); t = t.Add(sq.Step) {
					if _, ok := s.at(t); ok {
						v := float64(t.Unix())
						out = append(out, fakeSeries{labels: s.labels, key: s.key, at: func(time.Time) (float64, bool) { return v, true }})
						break
					}
				}
			}
			return out
		}
		m, ok := e.Args[0].(*parser.MatrixSelector)
		if !ok {
			break
		}
		in := f.eval(m.VectorSelector, end)
		switch {
		case m.Range <= Step && strings.HasSuffix(e.Func.Name, "_over_time"):
			return unnamed(in)
		case e.Func.Name == "last_over_time":
			return lastIn(in, end, m.Range)
		case e.Func.Name == "changes":
			return unnamed(overWindow(in, end, m.Range, func(vs []float64) float64 {
				n := 0
				for i := range vs[1:] {
					if vs[i] != vs[i+1] {
						n++
					}
				}
				return float64(n)
			}))
		}
	case *parser.BinaryExpr:
		left, right := f.eval(e.LHS, end), []fakeSeries(nil)
		if n, ok := e.RHS.(*parser.NumberLiteral); ok && e.Op == parser.GTR {
			for _, s := range left {
				if v, ok := s.at(end); ok && v > n.Val {
					right = append(right, s)
				}
			}
			return right
		}
		if e.Op == parser.LUNLESS {
			key := func(s fakeSeries) string {
				if !e.VectorMatching.On {
					return unnamed([]fakeSeries{s})[0].key
				}
				ls := map[string]string{}
				for _, l := range e.VectorMatching.MatchingLabels {
					ls[l] = s.labels[l]
				}
				return seriesKey(ls)
			}
			gone := map[string]bool{}
			for _, s := range f.eval(e.RHS, end) {
				if _, ok := s.at(end); ok {
					gone[key(s)] = true
				}
			}
			return slices.DeleteFunc(slices.Clone(left), func(s fakeSeries) bool { return gone[key(s)] })
		}
	case *parser.AggregateExpr:
		return aggregated(e, f.eval(e.Expr, end))
	}
	panic(fmt.Sprintf("the fake store knows no %s", e))
}

func unnamed(list []fakeSeries) []fakeSeries {
	out := make([]fakeSeries, len(list))
	for i, s := range list {
		ls := make(map[string]string, len(s.labels))
		for k, v := range s.labels {
			if k != labels.MetricName {
				ls[k] = v
			}
		}
		out[i] = fakeSeries{labels: ls, key: seriesKey(ls), at: s.at}
	}
	return out
}

// lastIn is each series' last sample in a window ending at end.
func lastIn(list []fakeSeries, end time.Time, window time.Duration) []fakeSeries {
	var out []fakeSeries
	for _, s := range list {
		for t := end.Truncate(Step); t.After(end.Add(-window)); t = t.Add(-Step) {
			if v, ok := s.at(t); ok {
				out = append(out, fakeSeries{labels: s.labels, key: s.key, at: func(time.Time) (float64, bool) { return v, true }})
				break
			}
		}
	}
	return out
}

// overWindow is a function of each series' samples over a window ending at
// end: an instant query's.
func overWindow(list []fakeSeries, end time.Time, window time.Duration, f func([]float64) float64) []fakeSeries {
	var out []fakeSeries
	for _, s := range list {
		var vs []float64
		for t := end.Add(-window + Step).Truncate(Step); !t.After(end); t = t.Add(Step) {
			if v, ok := s.at(t); ok {
				vs = append(vs, v)
			}
		}
		if len(vs) > 0 {
			v := f(vs)
			out = append(out, fakeSeries{labels: s.labels, key: s.key, at: func(time.Time) (float64, bool) { return v, true }})
		}
	}
	return out
}

func aggregated(e *parser.AggregateExpr, list []fakeSeries) []fakeSeries {
	groups := map[string][]fakeSeries{}
	by := map[string]map[string]string{}
	for _, s := range list {
		ls := map[string]string{}
		for _, l := range e.Grouping {
			if v := s.labels[l]; v != "" {
				ls[l] = v
			}
		}
		k := seriesKey(ls)
		groups[k], by[k] = append(groups[k], s), ls
	}
	var out []fakeSeries
	for k, members := range groups {
		out = append(out, fakeSeries{labels: by[k], key: k, at: func(t time.Time) (float64, bool) {
			n, sum, lo, hi := 0.0, 0.0, math.NaN(), math.NaN()
			for _, m := range members {
				v, ok := m.at(t)
				if !ok {
					continue
				}
				n, sum = n+1, sum+v
				if math.IsNaN(lo) || v < lo {
					lo = v
				}
				if math.IsNaN(hi) || v > hi {
					hi = v
				}
			}
			switch e.Op {
			case parser.SUM:
				return sum, n > 0
			case parser.MIN:
				return lo, n > 0
			case parser.MAX:
				return hi, n > 0
			}
			return n, n > 0
		}})
	}
	slices.SortFunc(out, func(a, b fakeSeries) int { return strings.Compare(a.key, b.key) })
	return out
}
