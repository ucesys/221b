package main

import (
	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/firetest"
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
	return api.Observations{
		// join: B provides the anomaly store (lestrade.PG as lestrade.AnomalyStore).
		Anomalies: nil,
		// join: B provides the profiles (profiles.PG as profiles.Reader) and the catalogue (profiles.Catalogue).
		Profiles:  nil,
		Catalogue: nil,
		// The statistics (part A).
		Classify:     stats.Classify,
		Tests:        stats.Tests,
		RankChanges:  stats.RankChanges,
		ComparePeers: stats.ComparePeers,
		Correlate:    stats.Correlate,
		TrendOf:      stats.TrendOf,
		Arrival:      stats.Arrival,
		// join: D provides the timeline (timeline.Service as timeline.Builder).
		Timeline: nil,
		// join: B provides the backtest that knows the profile tests (firetest.BacktestOptions{…}.Backtest).
		Backtest: firetest.Backtest,
	}
}
