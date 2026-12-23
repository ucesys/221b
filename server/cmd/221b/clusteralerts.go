package main

import (
	"context"
	"errors"

	"github.com/ucesys/221b/server/internal/clusteralerts"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
)

// The cluster's own alerts (Phase 14 M3, MX-27; decision 26): on the
// replica that reads the clusters, every 30 s, the watcher reads each
// cluster's firing rules from its store as the console and starts the
// Alert diagnosis job on each it sees for the first time, under the
// job's severity setting. Observability › Alerts reads them itself, as
// the person (api/alerthistory.go).

// wireClusterAlerts makes the watcher and starts it.
func (w *wiring) wireClusterAlerts(ctx context.Context) {
	o := clusteralerts.Options{
		Clusters: func() []clusteralerts.Cluster {
			var out []clusteralerts.Cluster
			for _, c := range w.manager.List() {
				out = append(out, clusteralerts.Cluster{ID: c.ID, Name: c.Name})
			}
			return out
		},
		Source: w.clusterAlertsSource,
		Leads:  w.elector.IsLeader,
		Every:  w.timelineW.watchEvery,
		Logger: w.log.With("component", "cluster-alerts"),
	}
	if w.jobsW != nil && w.jobsW.svc != nil {
		o.Diagnose = w.jobsW.svc.Fire
	}
	w.timelineW.watcher = clusteralerts.NewWatcher(o)
	go w.timelineW.watcher.Run(ctx)
}

// clusterAlertsSource asks a cluster's store as the console itself: its
// own Querier (every namespace, the cluster's label on a shared store),
// the store's alerts, and the cluster's cache for what each is about.
func (w *wiring) clusterAlertsSource(ctx context.Context, cluster string) (clusteralerts.Source, error) {
	if w.metricsSvc == nil || !w.metricsSvc.Enabled() || w.handler == nil {
		return clusteralerts.Source{}, lestrade.ErrNoSource
	}
	src, _, err := w.metricsSvc.Effective(ctx, cluster)
	if err != nil {
		return clusteralerts.Source{}, err
	}
	if src.Kind == metrics.KindNone || src.Kind == "" {
		return clusteralerts.Source{}, lestrade.ErrNoSource
	}
	conn, ok := w.manager.Conn(cluster)
	if !ok || conn.Cluster == nil {
		return clusteralerts.Source{}, errors.New("the connection to the cluster is not running")
	}
	client, err := w.metricsSvc.ClientFor(ctx, src, conn.Cluster.RestConfig())
	if err != nil {
		return clusteralerts.Source{}, err
	}
	sc, err := w.handler.MetricsScoperFor(ctx, cluster, kube.Person{}, src)
	if err != nil {
		return clusteralerts.Source{}, err
	}
	out := clusteralerts.Source{Querier: firetest.Bind(client, sc), Alerts: client.Alerts,
		Store: clusteralerts.Store{ClusterLabel: src.ClusterLabel, ClusterValue: src.ClusterValue}}
	if c := w.lestradeCache(cluster); c != nil {
		res := metrics.NewResolver(c)
		out.Resolve = func(l map[string]string) metrics.Object { return res.Resolve(l, nil) }
	}
	return out, nil
}
