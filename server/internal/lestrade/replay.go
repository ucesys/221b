package lestrade

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/labels"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The replay of a profile test, the backtest's hook (decision 33) ---

// ReplayProfileTests is the hook a profile-test signature is backtested
// through (firetest.BacktestOptions.ProfileTest): its test replayed at
// every step over the window, as the steady lane would have run it; a
// seasonal departure with its three earlier seasons. The
// store is asked once for the window (in chunks within the client's
// points), with the floors once, and the test slides over the points. The
// hook is told no cluster, so an object's profile is worked out from the
// history replayed (classify; none without it), not read from the
// profiles kept.
func ReplayProfileTests(tests map[string]stats.TestFunc, classify stats.ClassifyFunc) firetest.ProfileReplayFunc {
	return func(ctx context.Context, q firetest.Querier, spec firetest.Spec, from, to time.Time, step, scrape time.Duration) ([]firetest.Hit, error) {
		test := tests[spec.Detector]
		if test == nil {
			return nil, fmt.Errorf("the profile test %s is not wired", spec.Detector)
		}
		if step <= 0 {
			step = SteadyEvery
		}
		sel, name, err := metricSelector(spec.Metric, spec.AppliesNamespace)
		if err != nil {
			return nil, fmt.Errorf("the metric %q: %w", spec.Metric, err)
		}
		query, by := "sum by (namespace, pod) ("+sel+")", profiles.ByPod
		if strings.HasPrefix(name, "node_") {
			query, by = "sum by (instance) ("+sel+")", profiles.ByInstance
		}
		window := steadyWindow
		if spec.Detector == firetest.DetectorTrendToLimit {
			window = slowWindow
		}
		// A departure compares with the same moments three seasons back,
		// a week's at the longest (after M3).
		var back time.Duration
		if spec.Detector == firetest.DetectorSeasonalDeparture {
			back = time.Duration(earlierSeasons) * stats.Seasons[len(stats.Seasons)-1]
		}
		series, err := rangeChunked(ctx, q, query, from.Add(-window-back), to, step)
		if err != nil {
			return nil, err
		}
		var floors []metrics.Series
		if slices.Contains([]string{stats.FindingRisingFloor, stats.FindingTrendToLimit, stats.FindingNotComingBack}, spec.Detector) {
			fq, err := profiles.Over(query, "min_over_time", noCycle)
			if err != nil {
				return nil, err
			}
			if floors, err = rangeChunked(ctx, q, fq, from.Add(-window), to, noCycle); err != nil {
				return nil, err
			}
		}
		l := &laneLook{q: q, now: to, owners: profiles.NewOwners(q, nil, to, to.Sub(from)+window)}
		groups, order, err := l.group(ctx, by, series)
		if err != nil {
			return nil, err
		}
		floorGroups, _, err := l.group(ctx, by, floors)
		if err != nil {
			return nil, err
		}
		var hits []firetest.Hit
		for _, k := range order {
			g := groups[k]
			if spec.AppliesKind != "" && !strings.EqualFold(spec.AppliesKind, g.obj.Kind) {
				continue
			}
			pooled := profiles.Pool(g.series)
			var pooledFloors []metrics.Point
			if f := floorGroups[k]; f != nil {
				pooledFloors = profiles.Pool(f.series)
			}
			var prof *stats.Profile
			if classify != nil && len(pooled) > 0 {
				p := classify(pooled, step, strings.HasSuffix(name, "_total"), nil, to)
				p.Object, p.Metric = g.obj, name
				prof = &p
			}
			for t := from; !t.After(to); t = t.Add(step) {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				in := stats.Input{Object: g.obj, Metric: name, Query: query, Check: spec.Check, Points: between(pooled, t.Add(-window), t),
					Floors: between(pooledFloors, t.Add(-window), t), Peers: peersBetween(g.series, t.Add(-window), t), Profile: prof,
					Now: t, Scrape: scrape}
				if back > 0 && prof != nil && prof.Season > 0 {
					in.Earlier = between(pooled, t.Add(-window-time.Duration(earlierSeasons)*prof.Season), t.Add(-window-time.Nanosecond))
				}
				if len(in.Points) == 0 {
					continue
				}
				res := test(in)
				if res.State != stats.Fired {
					continue
				}
				v := 0.0
				if res.Finding != nil {
					v = res.Finding.Value
				}
				hits = append(hits, firetest.Hit{Object: g.obj, Labels: map[string]string{labels.MetricName: name, "namespace": g.obj.Namespace}, Value: v, At: t})
			}
		}
		return hits, nil
	}
}

// between are the points within [from, to].
func between(ps []metrics.Point, from, to time.Time) []metrics.Point {
	out := after(ps, from)
	for i, p := range out {
		if p.T.After(to) {
			return out[:i]
		}
	}
	return out
}

func peersBetween(ss []metrics.Series, from, to time.Time) []metrics.Series {
	out := make([]metrics.Series, 0, len(ss))
	for _, s := range ss {
		if ps := between(s.Points, from, to); len(ps) > 0 {
			out = append(out, metrics.Series{Labels: s.Labels, Points: ps})
		}
	}
	return out
}

// rangeChunked asks a query over a long window in chunks of at most
// firetest.MaxPoints points a series, and joins each series' points.
func rangeChunked(ctx context.Context, q firetest.Querier, query string, from, to time.Time, step time.Duration) ([]metrics.Series, error) {
	span := step * time.Duration(firetest.MaxPoints-1)
	byKey := map[string]*metrics.Series{}
	var order []string
	for start := from.Truncate(step); start.Before(to); start = start.Add(span + step) {
		end := start.Add(span)
		if end.After(to) {
			end = to
		}
		res, err := q.QueryRange(ctx, query, metrics.Range{Start: start, End: end, Step: step})
		if err != nil {
			return nil, err
		}
		for _, s := range res.Series {
			k := fmt.Sprint(s.Labels)
			x, ok := byKey[k]
			if !ok {
				x = &metrics.Series{Labels: s.Labels}
				byKey[k] = x
				order = append(order, k)
			}
			x.Points = append(x.Points, s.Points...)
		}
	}
	out := make([]metrics.Series, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out, nil
}
