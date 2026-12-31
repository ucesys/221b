package firetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"
)

// --- The backtest of a signature whose detector is a profile test
// (decision 33 of the M3 contract) ---

var _ BacktestFunc = BacktestOptions{}.Backtest

// replayGap is how far apart two evaluations that found an object may be
// and still be one firing: one and a half steps.
func replayGap(step time.Duration) time.Duration { return step + step/2 }

// Backtest is the backtest of every signature (BacktestFunc's shape). One
// whose detector is a profile test is replayed through o.ProfileTest at
// every o.Step over the window, as the steady lane would have run it:
//
//   - an object's hits at evaluations no more than one and a half steps
//     apart are one firing, which begins at the first; one already firing
//     when the replay begins, and one whose within runs past the end, are
//     left out, as Backtest leaves them out;
//   - firings within GroupWithin of a warning's first, on objects sharing a
//     workload or a node, are one warning (decision 6);
//   - one that began during a planned change, as kube-state-metrics'
//     history shows it, counts as during a change and is left out of the
//     rest; each of the rest is followed when outcomes sees one of spec's
//     outcomes within within of it.
//
// Where the store holds less than MinHistory of the signature's metric in
// the window, the result is TooLittle. Every other signature is Backtest's.
func (o BacktestOptions) Backtest(ctx context.Context, q Querier, spec Spec, outcomes Outcomes, within time.Duration, from, to time.Time, scrape time.Duration) (Result, error) {
	if !slices.Contains(ProfileTestDetectors, spec.Detector) {
		return Backtest(ctx, q, spec, outcomes, within, from, to, scrape)
	}
	if o.ProfileTest == nil {
		return Result{}, fmt.Errorf("the profile tests are not wired: a signature whose detector is %s cannot be backtested", spec.Detector)
	}
	if !to.After(from) {
		return Result{}, errors.New("a backtest needs a window whose end is after its start")
	}
	if within <= 0 {
		return Result{}, errors.New("a backtest needs the time within which the signature's outcome follows")
	}
	step := o.Step
	if step <= 0 {
		step = 5 * time.Minute
	}
	sel, name, err := selector(spec.Metric, spec.AppliesNamespace)
	if err != nil {
		return Result{}, err
	}
	start := alignUp(from, step)
	held, _, err := coverage(ctx, q, "count("+sel+")", start, to, step)
	if err != nil {
		return Result{}, err
	}
	if held < MinHistory {
		reason := fmt.Sprintf("the store holds %s of %s in this window, and a backtest needs %s at least", words(held), name, words(MinHistory))
		if held == 0 {
			reason = fmt.Sprintf("the store holds no %s in this window", name)
		}
		return Result{TooLittle: true, Reason: reason}, nil
	}
	hits, err := o.ProfileTest(ctx, q, spec, start, to, step, scrape)
	if err != nil {
		return Result{}, err
	}
	began := firstOfRuns(hits, step, start, to, within)
	began = judged(spec, began)
	groups := group(began)
	changes, err := pastChanges(ctx, q, start.Add(-settle), to, scrapeOr(scrape))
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

// judged keeps the hits on what the signature applies to. The profile tests
// judge a workload, its pods' series pooled, and their replay has asked
// already whether the signature takes it: such a hit is kept, where
// applying would look for a pod.
func judged(spec Spec, hits []Hit) []Hit {
	var out []Hit
	for _, h := range hits {
		if slices.Contains(workloadKinds, h.Object.Kind) || len(applying(spec, []Hit{h})) > 0 {
			out = append(out, h)
		}
	}
	return out
}

// firstOfRuns are the hits that begin a firing: an object's first hit
// after a gap of more than one and a half steps. A firing already under
// way at the replay's start, or whose within runs past its end, is left
// out.
func firstOfRuns(hits []Hit, step time.Duration, start, to time.Time, within time.Duration) []Hit {
	byObject := map[string][]Hit{}
	var keys []string
	for _, h := range hits {
		k := h.Object.Kind + "/" + h.Object.Namespace + "/" + h.Object.Name
		if _, ok := byObject[k]; !ok {
			keys = append(keys, k)
		}
		byObject[k] = append(byObject[k], h)
	}
	sort.Strings(keys)
	var out []Hit
	for _, k := range keys {
		list := byObject[k]
		sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
		var prev time.Time
		for _, h := range list {
			first := prev.IsZero() || h.At.Sub(prev) > replayGap(step)
			prev = h.At
			if !first || !h.At.After(start) || h.At.Add(within).After(to) {
				continue
			}
			out = append(out, h)
		}
	}
	return out
}
