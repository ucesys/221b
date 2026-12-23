package lestrade

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The nightly lane: the profiles' pass (decisions 12 to 14) ---

// newPasser is the pass as the watch's options wire it: the store's
// history through the watch's querier, the cluster's cache for owners,
// the signatures' metrics, the watched namespaces, and every span the
// console knows to be abnormal.
func (w *Watch) newPasser() *profiles.Passer {
	if w.o.Profiles == nil {
		return nil
	}
	o := profiles.PassOptions{Store: w.o.Profiles, Catalogue: w.o.Catalogue, Classify: w.o.Classify, Cycle: w.o.Cycle,
		Querier: w.querier, Cache: w.o.Cache, Watched: w.o.WatchedNamespaces, Changes: w.o.Changes, Reach: w.o.Reach,
		Limits: w.o.ProfileLimits, Now: w.o.Now, Logger: w.o.Logger, Abnormal: w.abnormal}
	if w.o.Cache != nil {
		o.Namespaces = func(_ context.Context, cluster string) ([]string, error) {
			src := w.o.Cache(cluster)
			if src == nil {
				return nil, fmt.Errorf("the cluster's cache is not running")
			}
			var out []string
			for _, obj := range src.Objects("namespaces", "") {
				if ns, ok := obj.(*corev1.Namespace); ok {
					out = append(out, ns.Name)
				}
			}
			return out, nil
		}
	}
	if w.o.Watchlist != nil {
		o.Signatures = func(ctx context.Context) ([]profiles.SignatureMetric, error) {
			list, err := w.o.Watchlist.Watched(ctx)
			if err != nil {
				return nil, err
			}
			return signatureMetrics(list), nil
		}
	}
	if w.o.ObservationCases != nil {
		o.Cases = w.o.ObservationCases.SpansOn
	}
	return profiles.NewPasser(o)
}

// signatureMetrics are the metrics the signatures in pilot or live name:
// an invariant break's and a profile test's.
func signatureMetrics(list []signatures.Watched) []profiles.SignatureMetric {
	var out []profiles.SignatureMetric
	for _, wt := range list {
		v := wt.Version
		if v.Metric == "" || v.Detector == firetest.DetectorQuery || v.Detector == firetest.DetectorTargetNotScraped {
			continue
		}
		m := profiles.SignatureMetric{Metric: v.Metric, Namespace: v.AppliesNamespace}
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// RunPass runs the profiles' pass on a cluster now, and counts it in the
// day's record.
func (w *Watch) RunPass(ctx context.Context, c Cluster) {
	if w.passer == nil {
		return
	}
	p, err := w.passer.Run(ctx, c.ID)
	if err != nil {
		if errors.Is(err, ErrNoSource) {
			return
		}
		w.failed("the profiles of "+c.ID, err.Error())
		return
	}
	w.count(func(s *dayCounts) {
		s.passes = append(s.passes, fmt.Sprintf("%s: %s, %d profiled, %d removed, %d left out for the cap, %d queries%s",
			c.ID, p.State, p.Profiled, p.Removed, p.Capped, p.Queries, prefixedText(": ", p.Error)))
	})
}

// abnormal are the spans of a cluster the console knows to be abnormal
// (decision 14): its signatures' firings, its confirmed anomalies, and
// its pod, node and claim alerts.
func (w *Watch) abnormal(ctx context.Context, cluster string, from, to time.Time) ([]profiles.ObjectSpan, error) {
	var out []profiles.ObjectSpan
	if w.o.Anomalies != nil {
		list, err := w.o.Anomalies.Abnormal(ctx, cluster, from, to)
		if err != nil {
			return nil, err
		}
		out = append(out, list...)
	}
	if w.o.History != nil {
		active, err := w.o.History.Active(ctx, []string{cluster}, from)
		if err != nil {
			return nil, err
		}
		began, err := w.o.History.Between(ctx, cluster, from, to)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, a := range slices.Concat(active, began) {
			if seen[a.ID] {
				continue
			}
			seen[a.ID] = true
			end := a.Seen
			if a.Ended != nil {
				end = *a.Ended
			}
			obj := firetest.Object{Cluster: cluster, Kind: a.ObjectKind, Namespace: a.Namespace, Name: a.Name}
			if obj.Kind == "Node" {
				obj.Node = obj.Name
			}
			out = append(out, profiles.ObjectSpan{Object: obj, Span: stats.Span{From: a.Began, To: later(end, a.Began), Reason: stats.SpanAlert, Ref: a.ID}})
		}
	}
	return out, nil
}
