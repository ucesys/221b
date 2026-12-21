package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/clusteralerts"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/timeline"
)

// Observability › Timeline (Phase 14 M3, MX-16) and the cluster's own
// alerts (MX-27, clusteralerts.go): the Timeline's Builder over the
// clusters' caches, the history of alerts, Lestrade's records and every
// cluster's store; its API (Options.Timeline). The parts of M3 that are
// not in this tree are taken as the Builder's options, each nil until the
// join wires it (// join: lines).

// timelineWiring is the Timeline and the watcher of the cluster's own
// alerts.
type timelineWiring struct {
	timeline *timeline.Service
	watcher  *clusteralerts.Watcher
	// watchEvery is how often the watcher looks; 0 is its 30 s (a test
	// sets it before the wiring).
	watchEvery time.Duration
}

// wireTimeline makes the Timeline and starts the watcher of the cluster's
// own alerts; it needs Lestrade's store and the planned changes wired.
func (w *wiring) wireTimeline(ctx context.Context) {
	if w.timelineW == nil {
		w.timelineW = &timelineWiring{}
	}
	o := timeline.Options{
		Cache: func(cluster string) (platform.Source, bool) {
			src := w.lestradeCache(cluster)
			return src, src != nil
		},
		RankChanges: stats.RankChanges,
		Store:       w.timelineStore,
		Reach:       w.timelineReach,
		Now:         time.Now,
		Logger:      w.log.With("component", "timeline"),
	}
	// Part B's store of anomalies and trends, and its profiles.
	if lw := w.lestrade; lw != nil {
		if lw.store != nil {
			o.Anomalies = lw.store
		}
		if lw.profiles != nil {
			o.Profiles = lw.profiles
		}
	}
	// Part E's: the cases open on the objects.
	if w.caseSvc != nil {
		o.Cases = w.caseSvc.Spans
		// A case's priority, for its line's severity (MX-75): the index the
		// spans read.
		o.Priorities = func(ctx context.Context, cluster string) (map[string]int, error) {
			lines, err := w.caseSvc.Issues().Index(ctx)
			if err != nil {
				return nil, err
			}
			out := map[string]int{}
			for _, l := range lines {
				if l.Cluster == cluster {
					out[fmt.Sprintf("C-%d", l.Number)] = l.Priority
				}
			}
			return out, nil
		}
	}
	if w.planned != nil {
		o.Planned = w.planned
		o.Acted = w.planned.Acted
	}
	if w.alertHistory != nil {
		o.History = w.alertHistory.Between
	}
	if w.lestrade != nil && w.lestrade.store != nil {
		o.Warnings = w.lestrade.store.Warnings
	}
	w.timelineW.timeline = timeline.New(o)
	w.wireClusterAlerts(ctx)
}

// timelineAPI is what the Timeline's API reads.
func (w *wiring) timelineAPI() *api.TimelineOptions {
	if w.timelineW == nil || w.timelineW.timeline == nil {
		return nil
	}
	out := &api.TimelineOptions{
		Builder: w.timelineW.timeline,
	}
	// Part B's store, for ?anomaly=.
	if w.lestrade != nil && w.lestrade.store != nil {
		out.Anomalies = w.lestrade.store
	}
	// Part E's: a case keeps the chart Add to case sends it.
	if w.caseSvc != nil {
		out.Evidence = w.caseSvc
	}
	return out
}

// timelineStore is how a cluster's store is read: its scrape interval as
// its source's last test found it, and its cluster label on a shared
// store.
func (w *wiring) timelineStore(ctx context.Context, cluster string) (time.Duration, clusteralerts.Store) {
	if w.metricsSvc == nil {
		return 0, clusteralerts.Store{}
	}
	src, _, err := w.metricsSvc.Effective(ctx, cluster)
	if err != nil {
		return 0, clusteralerts.Store{}
	}
	st := clusteralerts.Store{ClusterLabel: src.ClusterLabel, ClusterValue: src.ClusterValue}
	if t := src.Test; t != nil && t.ScrapeIntervalSeconds > 0 {
		return time.Duration(t.ScrapeIntervalSeconds) * time.Second, st
	}
	return 0, st
}

// timelineReach is how far back a cluster's store reaches (part R's
// Client.Reach, one cached snapshot); nil with metrics off or no source.
func (w *wiring) timelineReach(ctx context.Context, cluster string) *metrics.Reach {
	if w.metricsSvc == nil || !w.metricsSvc.Enabled() {
		return nil
	}
	src, _, err := w.metricsSvc.Effective(ctx, cluster)
	if err != nil || src.Kind == metrics.KindNone || src.Kind == "" {
		return nil
	}
	conn, ok := w.manager.Conn(cluster)
	if !ok || conn.Cluster == nil {
		return nil
	}
	client, err := w.metricsSvc.ClientFor(ctx, src, conn.Cluster.RestConfig())
	if err != nil {
		return nil
	}
	return client.Reach(ctx, src.Test)
}
