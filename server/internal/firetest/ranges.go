package firetest

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// MaxPoints is the most points a series may have in one answer: Prometheus
// refuses more than 11,000, and so does the client (decision 12).
const MaxPoints = 11_000

// alignUp is the first multiple of step, in Unix time, at or after t.
func alignUp(t time.Time, step time.Duration) time.Time {
	ms, s := t.UnixMilli(), step.Milliseconds()
	if s <= 0 {
		return t
	}
	if r := ms % s; r != 0 {
		ms += s - r
	}
	return time.UnixMilli(ms).UTC()
}

// rangeSeries asks query over [from, to] at step, in chunks of at most
// MaxPoints points a series, and joins each series' points across them.
func rangeSeries(ctx context.Context, q Querier, query string, from, to time.Time, step time.Duration) ([]*metrics.Series, error) {
	by := map[string]*metrics.Series{}
	err := inChunks(ctx, q, query, from, to, step, func(res metrics.Result) {
		for _, s := range res.Series {
			k := seriesKey(s.Labels)
			cur, ok := by[k]
			if !ok {
				cur = &metrics.Series{Labels: s.Labels}
				by[k] = cur
			}
			cur.Points = append(cur.Points, s.Points...)
		}
	})
	if err != nil {
		return nil, err
	}
	ks := make([]string, 0, len(by))
	for k := range by {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	out := make([]*metrics.Series, 0, len(ks))
	for _, k := range ks {
		s := by[k]
		sort.Slice(s.Points, func(i, j int) bool { return s.Points[i].T.Before(s.Points[j].T) })
		out = append(out, s)
	}
	return out, nil
}

// RangeWhole asks query over [from, to] at step as a backtest reads it:
// each series' points whole, however many answers they take; an error
// where even the shortest span's answer is cut.
func RangeWhole(ctx context.Context, q Querier, query string, from, to time.Time, step time.Duration) ([]metrics.Series, error) {
	list, err := rangeSeries(ctx, q, query, from, to, step)
	if err != nil {
		return nil, err
	}
	out := make([]metrics.Series, len(list))
	for i, s := range list {
		out[i] = *s
	}
	return out, nil
}

// inChunks asks query over [from, to] at step, a chunk of at most
// MaxPoints points at a time; a chunk whose answer the client cut is asked
// again in halves.
func inChunks(ctx context.Context, q Querier, query string, from, to time.Time, step time.Duration, each func(metrics.Result)) error {
	if step <= 0 {
		step = DefaultScrape
	}
	span := time.Duration(MaxPoints-1) * step
	for start := from; !start.After(to); {
		end := start.Add(span)
		if end.After(to) {
			end = to
		}
		if err := askRange(ctx, q, query, start, end, step, each, 0); err != nil {
			return err
		}
		start = end.Add(step)
	}
	return nil
}

func askRange(ctx context.Context, q Querier, query string, start, end time.Time, step time.Duration, each func(metrics.Result), depth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !end.After(start) {
		res, err := q.Query(ctx, query, start)
		if err != nil {
			return err
		}
		for i := range res.Series {
			for k := range res.Series[i].Points {
				res.Series[i].Points[k].T = start
			}
		}
		each(res)
		return nil
	}
	res, err := q.QueryRange(ctx, query, metrics.Range{Start: start, End: end, Step: step})
	if err != nil {
		return err
	}
	if len(res.Cut) > 0 {
		n := int(end.Sub(start) / step)
		if depth >= 8 || n < 2 {
			return fmt.Errorf("the store's answer to a backtest was too large to read whole (%s): the signature fires on too many series to replay", res.Cut[0])
		}
		mid := start.Add(time.Duration(n/2) * step)
		if err := askRange(ctx, q, query, start, mid, step, each, depth+1); err != nil {
			return err
		}
		return askRange(ctx, q, query, mid.Add(step), end, step, each, depth+1)
	}
	each(res)
	return nil
}
