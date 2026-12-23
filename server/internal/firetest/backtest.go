package firetest

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

var _ BacktestFunc = Backtest

// MinHistory is the least history of a signature's series a backtest needs
// to say anything: less, and it says how much the store holds instead.
const MinHistory = 12 * time.Hour

// GroupWithin is how close to a warning's first firing another firing of
// the signature must be to join it, on an object that shares a workload or
// a node with one already in it (decision 6).
const GroupWithin = 2 * time.Minute

// settle is how long after a change ends it still counts as under way, as
// planned.Settle (which this package cannot import: planned imports it).
const settle = 5 * time.Minute

// Backtest replays spec's firing test over the store's history from from
// to to, at every scrape interval, as the watch would have run it (MX-18):
//
//   - a firing is a warning as the watch raises it: the series that began
//     to fire within GroupWithin of the first, on objects that share a
//     workload or a node, are one firing (decision 6);
//   - one that began while a change was under way on one of its objects or
//     their nodes, or less than five minutes after one ended, as
//     kube-state-metrics' history shows it (a rollout, replicas changing, a
//     pod being deleted, a node cordoned), is during a change and left out
//     of the rest;
//   - each of the rest is followed when outcomes sees one of spec's
//     outcomes on one of its objects within within of it; the warning it
//     gave is from the firing to that outcome.
//
// A firing whose within has not passed by to is left out, as its result is
// not known yet; so is one already firing when the replay begins. The store
// is asked in chunks of at most MaxPoints points a series (decision 12).
// Where the store holds less than MinHistory of the signature's series in
// the window, the result is TooLittle, and Reason says how much it holds.
//
// The objects of the replayed firings name no cluster, so outcomes are
// asked with an empty one: give it the outcomes of the cluster replayed
// (StoreOutcomes of the same Querier).
func Backtest(ctx context.Context, q Querier, spec Spec, outcomes Outcomes, within time.Duration, from, to time.Time, scrape time.Duration) (Result, error) {
	if !to.After(from) {
		return Result{}, errors.New("a backtest needs a window whose end is after its start")
	}
	if within <= 0 {
		return Result{}, errors.New("a backtest needs the time within which the signature's outcome follows")
	}
	step := scrapeOr(scrape)
	expr, err := Expr(spec, step)
	if err != nil {
		return Result{}, err
	}
	start := alignUp(from, step)

	// How much of the window the store holds of the signature's series.
	cover, what := coverExpr(spec)
	held, oldest, err := coverage(ctx, q, cover, start, to, step)
	if err != nil {
		return Result{}, err
	}
	if held < MinHistory {
		reason := fmt.Sprintf("the store holds %s of %s in this window, and a backtest needs %s at least", words(held), what, words(MinHistory))
		if held == 0 {
			reason = fmt.Sprintf("the store holds no %s in this window", what)
		}
		return Result{TooLittle: true, Reason: reason}, nil
	}

	// Each series' runs of hits, and when each began.
	series, err := rangeSeries(ctx, q, expr, start, to, step)
	if err != nil {
		return Result{}, err
	}
	// Before the store's oldest sample is a window old, a series is new to
	// the test only because nothing older is held.
	earliest := alignUp(oldest.Add(Window(step)), step)
	name := metricName(spec)
	var began []Hit
	for _, s := range series {
		var prev time.Time
		for _, p := range s.Points {
			first := prev.IsZero() || p.T.Sub(prev) > step
			prev = p.T
			if !first || !p.T.After(start) || p.T.Before(earliest) || p.T.Add(within).After(to) {
				continue
			}
			hs := hitsOf(metrics.Result{Series: []metrics.Series{{Labels: s.Labels, Points: []metrics.Point{p}}}}, p.T, name)
			began = append(began, hs...)
		}
	}
	if err := completeAt(ctx, q, began); err != nil {
		return Result{}, err
	}
	began = applying(spec, began)
	groups := group(began)

	changes, err := pastChanges(ctx, q, start.Add(-settle), to, step)
	if err != nil {
		return Result{}, err
	}
	var r Result
	var leads []time.Duration
	for _, g := range groups {
		r.Fired++
		if changes.underWay(g) {
			r.DuringChange++
			continue
		}
		at := g[0].At
		var first Seen
		found := false
		for _, h := range g {
			s, ok, err := outcomes.Seen(ctx, h.Object.Cluster, h.Object, spec.Outcomes, at, at.Add(within))
			if err != nil {
				return Result{}, err
			}
			if ok && (!found || s.At.Before(first.At)) {
				first, found = s, true
			}
		}
		if found {
			r.Followed++
			leads = append(leads, first.At.Sub(at))
		}
	}
	r.MedianLead = median(leads)
	return r, nil
}

// completeAt completes the objects of hits found at different moments,
// each from kube-state-metrics as it was then.
func completeAt(ctx context.Context, q Querier, hits []Hit) error {
	byTime := map[time.Time][]int{}
	var times []time.Time
	for i, h := range hits {
		if _, ok := byTime[h.At]; !ok {
			times = append(times, h.At)
		}
		byTime[h.At] = append(byTime[h.At], i)
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	for _, t := range times {
		idx := byTime[t]
		some := make([]Hit, len(idx))
		for k, i := range idx {
			some[k] = hits[i]
		}
		if err := complete(ctx, q, some, t); err != nil {
			return err
		}
		for k, i := range idx {
			hits[i] = some[k]
		}
	}
	return nil
}

// group makes warnings of hits as the watch does (decision 6): a hit joins
// the first warning that began no more than GroupWithin before it and
// holds an object sharing its workload or its node, or the object itself.
func group(hits []Hit) [][]Hit {
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].At.Before(hits[j].At) })
	var out [][]Hit
	for _, h := range hits {
		joined := false
		for i := len(out) - 1; i >= 0 && !joined; i-- {
			g := out[i]
			if h.At.Sub(g[0].At) > GroupWithin {
				break
			}
			for _, m := range g {
				if shares(m.Object, h.Object) {
					out[i] = append(out[i], h)
					joined = true
					break
				}
			}
		}
		if !joined {
			out = append(out, []Hit{h})
		}
	}
	return out
}

// shares says two objects share a workload or a node, or are one.
func shares(a, b Object) bool {
	switch {
	case a.Kind == b.Kind && a.Namespace == b.Namespace && a.Name == b.Name && a.Name != "":
		return true
	case a.WorkloadName != "" && a.WorkloadKind == b.WorkloadKind && a.WorkloadName == b.WorkloadName && a.Namespace == b.Namespace:
		return true
	case a.Node != "" && a.Node == b.Node:
		return true
	}
	return false
}

func median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	if n := len(s); n%2 == 1 {
		return s[n/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// coverExpr is what says the store holds the signature's series at a
// moment, and what to call them.
func coverExpr(spec Spec) (string, string) {
	switch spec.Detector {
	case DetectorInvariantBreak:
		if sel, name, err := selector(spec.Metric, spec.AppliesNamespace); err == nil {
			return "count(" + sel + ")", name
		}
	case DetectorQuery:
		if _, sels, err := condition(spec.Condition, spec.AppliesNamespace); err == nil && len(sels) > 0 {
			return "count(" + sels[0] + ")", "the series of its condition"
		}
	}
	return "count(up)", "up"
}

// coverage is how much of [from, to] the store holds of what cover counts,
// and the oldest moment it holds it.
func coverage(ctx context.Context, q Querier, cover string, from, to time.Time, step time.Duration) (time.Duration, time.Time, error) {
	ss, err := rangeSeries(ctx, q, cover, from, to, step)
	if err != nil {
		return 0, time.Time{}, err
	}
	var held time.Duration
	var oldest time.Time
	for _, s := range ss {
		for _, p := range s.Points {
			if p.V <= 0 {
				continue
			}
			held += step
			if oldest.IsZero() || p.T.Before(oldest) {
				oldest = p.T
			}
		}
	}
	return held, oldest, nil
}

// words says a duration as people do.
func words(d time.Duration) string {
	plural := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %ss", n, one)
	}
	switch {
	case d >= 48*time.Hour:
		return plural(int(d/(24*time.Hour)), "day")
	case d >= 2*time.Hour:
		return plural(int(d/time.Hour), "hour")
	}
	return plural(int(d/time.Minute), "minute")
}
