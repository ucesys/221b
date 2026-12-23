package main

import (
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/metrics"
)

// --- Observability (Phase 14) ---

// wireMetrics opens the clusters' metrics sources (MX-01, MX-03): kept in
// the database, the chart's metrics.source for the console's own cluster,
// and metrics.enabled, which off stops every request to a store (MX-04).
func (w *wiring) wireMetrics() {
	cfg := w.cfg
	var chart metrics.Source
	if cfg.MetricsSourceService != "" {
		chart = metrics.Source{Cluster: clusters.LocalID, Kind: metrics.KindProxy, Namespace: cfg.MetricsSourceNamespace, Service: cfg.MetricsSourceService, Port: cfg.MetricsSourcePort}
	}
	o := metrics.Options{Enabled: cfg.MetricsEnabled, Chart: chart, Repo: metrics.NewPGRepo(w.database)}
	if w.creds != nil {
		o.Credentials = w.creds
	}
	w.metricsSvc = metrics.New(o)
	if !cfg.MetricsEnabled {
		w.log.Info("metrics are off (metrics.enabled): the console asks no cluster for metrics")
	}
}
