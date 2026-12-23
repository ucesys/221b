package promsim

import (
	"context"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/value"
	"github.com/prometheus/prometheus/storage"
)

// The cluster's own alerts in the store (Phase 14 M3, MX-27): as a real
// Prometheus does, the store keeps a series ALERTS for each alert of a
// script's rules, value 1 at every evaluation while it is active, labelled
// with the alert's labels, alertname and alertstate (pending, then firing
// once it has held for the rule's for=), and a staleness marker at the
// evaluation after it ends or changes state. They are written when the
// script is loaded, for its whole span, so that a query and a range of
// ALERTS answer for any moment of the scenario, as Observability › Alerts
// asks As of a past moment; like every sample, each is visible only once
// the clock reaches it. Beside it, as Prometheus keeps it, a series
// ALERTS_FOR_STATE for each alert, without alertstate, whose value is when
// the alert became active (Unix seconds), at every evaluation while it is.
//
// A script's rules read its own series only, here and in /api/v1/alerts
// and /api/v1/rules alike, so that two scenarios whose selectors overlap
// (fabric-drop's restarts and leak-day's are both in analytics) do not
// fire each other's rules, and what the API says is firing is what ALERTS
// holds.

// The metrics of the alerts' series.
const (
	alertsName      = "ALERTS"
	alertsSinceName = "ALERTS_FOR_STATE"
)

// ownStore reads the series of one owner, unclamped by the clock: what a
// script's rules are evaluated over when it is loaded.
type ownStore struct{ series []*series }

func (o ownStore) Querier(mint, maxt int64) (storage.Querier, error) {
	return &querier{series: o.series, mint: mint, maxt: maxt}, nil
}

// own is the store as one owner's rules read it now: its series alone,
// within the clock and the retention, as Querier narrows them.
func (p *Prometheus) own(owner string) storage.Queryable {
	return storage.QueryableFunc(func(mint, maxt int64) (storage.Querier, error) {
		q, err := p.Querier(mint, maxt)
		if err != nil {
			return nil, err
		}
		in := q.(*querier)
		in.series = slices.DeleteFunc(slices.Clone(in.series), func(s *series) bool { return s.owner != owner })
		return in, nil
	})
}

// alertSeries are the ALERTS series of a script's rules over its span,
// evaluated over its own series at the scrape interval, on the same
// evaluations the API's alerts are worked out on.
func (p *Prometheus) alertSeries(sc *script, own []*series) ([]*series, error) {
	if len(sc.rules) == 0 {
		return nil, nil
	}
	first, last := int64(math.MaxInt64), int64(math.MinInt64)
	for _, s := range own {
		if len(s.ts) > 0 {
			first, last = min(first, s.ts[0]), max(last, s.ts[len(s.ts)-1])
		}
	}
	if first > last {
		return nil, nil
	}
	step := p.opts.ScrapeInterval
	start := time.UnixMilli(first).UTC().Truncate(step)
	if start.UnixMilli() < first {
		start = start.Add(step)
	}
	// The evaluation after the last sample ends what is still active.
	end := time.UnixMilli(last).UTC().Truncate(step).Add(step)
	if end.Before(start) {
		return nil, nil
	}
	var evals []int64
	for t := start; !t.After(end); t = t.Add(step) {
		evals = append(evals, t.UnixMilli())
	}
	at := map[int64]int{}
	for i, t := range evals {
		at[t] = i
	}
	byLabels := map[string]*series{}
	put := func(ls labels.Labels, t int64, v float64) {
		k := ls.String()
		s := byLabels[k]
		if s == nil {
			s = &series{lset: ls, owner: sc.name}
			byLabels[k] = s
		}
		s.ts = append(s.ts, t)
		s.vs = append(s.vs, v)
	}
	ctx := context.Background()
	for _, r := range sc.rules {
		q, err := p.engine.NewRangeQuery(ctx, ownStore{series: own}, nil, r.expr, start, end, step)
		if err != nil {
			return nil, err
		}
		res := q.Exec(ctx)
		if res.Err != nil {
			q.Close()
			return nil, res.Err
		}
		m, err := res.Matrix()
		if err != nil {
			q.Close()
			return nil, err
		}
		for _, s := range m {
			b := labels.NewBuilder(s.Metric)
			b.Del(labels.MetricName)
			for k, v := range r.labels {
				b.Set(k, v)
			}
			b.Set("alertname", r.name)
			b.Set(labels.MetricName, alertsSinceName)
			since := b.Labels()
			b.Set(labels.MetricName, alertsName)
			present := make([]bool, len(evals))
			for _, f := range s.Floats {
				if i, ok := at[f.T]; ok {
					present[i] = true
				}
			}
			// Each unbroken run of evaluations is one alert: pending from
			// its first, firing once it has held for the rule's hold.
			prev := ""
			var prevSet labels.Labels
			activeAt := int64(0)
			for i, t := range evals {
				state := ""
				if present[i] {
					if i == 0 || !present[i-1] {
						activeAt = t
					}
					state = "pending"
					if time.Duration(t-activeAt)*time.Millisecond >= r.hold {
						state = "firing"
					}
				}
				if prev != "" && prev != state {
					put(prevSet, t, math.Float64frombits(value.StaleNaN))
				}
				if prev != "" && state == "" {
					put(since, t, math.Float64frombits(value.StaleNaN))
				}
				if state != "" {
					b.Set("alertstate", state)
					prevSet = b.Labels()
					put(prevSet, t, 1)
					put(since, t, float64(activeAt/1000))
				}
				prev = state
			}
		}
		q.Close()
	}
	out := make([]*series, 0, len(byLabels))
	for _, s := range byLabels {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return labels.Compare(out[i].lset, out[j].lset) < 0 })
	return out, nil
}
