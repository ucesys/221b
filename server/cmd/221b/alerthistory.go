package main

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/kube"
)

// The history of alerts (MX-35): the recorder looks at every cluster's
// alerts on the replica that reads the clusters, whether or not an alert
// job is on, and keeps them in alert_history; every replica sweeps it
// once a day, one at a time, by the option of its days.

// wireAlertHistory opens the history and its option. The recorder starts
// with startAlertHistory, once the console is wired.
func (w *wiring) wireAlertHistory() {
	reg := w.options()
	reg.Add(alerthistory.OptionGroup, nil)
	w.alertHistory = alerthistory.NewPG(w.database)
	w.inDatabase = append(w.inDatabase, "observability")
	w.alertHistoryDays = func(ctx context.Context) (int, error) {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return reg.Int(rctx, alerthistory.DaysOption)
	}
}

// startAlertHistory runs the recorder and the sweep until ctx ends.
func (w *wiring) startAlertHistory(ctx context.Context) {
	if w.alertHistory == nil {
		return
	}
	rec := alerthistory.NewRecorder(alerthistory.Options{
		Repo:   w.alertHistory,
		Read:   alertsSeen(w.manager),
		Leads:  w.elector.IsLeader,
		Days:   w.alertHistoryDays,
		Every:  w.alertHistoryEvery,
		Logger: w.log.With("component", "alert-history"),
	})
	go rec.Run(ctx)
}

// alertHistoryAPI is what the alerts' API reads of the history: none when
// it is not kept.
func (w *wiring) alertHistoryAPI() api.AlertHistory {
	if w.alertHistory == nil {
		return nil
	}
	return w.alertHistory
}

// alertsSeen reads every cluster's alerts as the Alerts tab has them,
// acknowledged or not: the history keeps every alert raised. It computes
// each as the alert jobs do (views.AlertSummary), and says whether the
// cluster had listed every kind they are made of (kube#13, kube#14), and
// is connected: of a lost connection the console only has the rows it last
// read, which say nothing of now (HM-19).
func alertsSeen(manager *clusters.Manager) func(ctx context.Context) []alerthistory.Seen {
	return func(ctx context.Context) []alerthistory.Seen {
		var out []alerthistory.Seen
		for _, c := range manager.List() {
			if ctx.Err() != nil {
				break
			}
			rows, ok, complete := alertRows(manager, c.ID)
			if !ok {
				continue
			}
			s := alerthistory.Seen{Cluster: c.ID, Complete: complete && c.State == kube.StateConnected}
			for _, r := range rows {
				if a, ok := alerthistory.FromRow(c.ID, r); ok {
					s.Alerts = append(s.Alerts, a)
				}
			}
			out = append(out, s)
		}
		return out
	}
}

// alertBeganOf says when an alert that holds now began, from the history
// of alerts, by its cluster, kind and object (PT-26).
func alertBeganOf(history alerthistory.Repo, now func() time.Time) func(ctx context.Context, a jobs.Alert) (time.Time, bool) {
	return func(ctx context.Context, a jobs.Alert) (time.Time, bool) {
		list, err := history.Active(ctx, []string{a.Cluster}, now())
		if err != nil {
			return time.Time{}, false
		}
		for _, h := range list {
			if h.Kind == a.Kind && h.Namespace == a.Namespace && h.Name == a.Name {
				return h.Began, true
			}
		}
		return time.Time{}, false
	}
}
