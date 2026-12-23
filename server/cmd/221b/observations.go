package main

import (
	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
)

// What Phase 14 M3 explains with (MX-15, MX-24): the anomalies and trends
// Observability › Anomalies lists, and what the agents' explaining tools
// read (describe_metric, find_changes, compare_peers, correlate_metrics,
// backtest_signature, incident_timeline). Each part is another's of M3;
// until they are joined, a part left out makes the tab list no anomaly or
// trend and the tool that needs it say it is not wired.

// observationsAPI is what the API explains with.
func (w *wiring) observationsAPI() api.Observations {
	o := api.Observations{
		// Part B's catalogue; its store and profiles below, when wired.
		Catalogue: profiles.Catalogue,
		// The statistics (part A).
		Classify:     stats.Classify,
		Tests:        stats.Tests,
		RankChanges:  stats.RankChanges,
		ComparePeers: stats.ComparePeers,
		Correlate:    stats.Correlate,
		TrendOf:      stats.TrendOf,
		Arrival:      stats.Arrival,
		// Part B's backtest, which knows the profile tests (decision 33).
		Backtest: w.signatureBacktest(),
	}
	// Each only when wired, so that none is an interface holding nil.
	if lw := w.lestrade; lw != nil {
		if lw.store != nil {
			o.Anomalies = lw.store
		}
		if lw.profiles != nil {
			o.Profiles = lw.profiles
		}
		// A person's actions on an anomaly, and its triages (after M3).
		if lw.watch != nil {
			o.Actions = lw.watch
		}
	}
	if w.timelineW != nil && w.timelineW.timeline != nil {
		o.Timeline = w.timelineW.timeline // part D's
	}
	return o
}
