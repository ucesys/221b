package main

import (
	"context"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/fixes"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/platform"
)

// Planned changes (Phase 14 M2, MX-14): what is under way on an object or
// its node, and what was done to it through the console, for Lestrade. The
// Tracker looks at every cluster's cache on the replica that reads them,
// so that a change that ended before anyone asked is known for the settle
// time after it, and it reads the console's records when it is asked.

// plannedChanges is the wiring's Tracker (main.go names it by this type).
type plannedChanges = *planned.Tracker

// wirePlanned makes the Tracker, before Lestrade, which asks it
// (planned.Detector) on the same clock: a Tracker given Lestrade's clock in
// a test is made with planned.New directly.
func (w *wiring) wirePlanned() {
	o := planned.Options{
		Clusters: func() []string {
			var ids []string
			for _, c := range w.manager.List() {
				ids = append(ids, c.ID)
			}
			return ids
		},
		Objects: func(id string) (platform.Source, bool) {
			conn, ok := w.manager.Conn(id)
			if !ok || conn.Cluster == nil {
				return nil, false
			}
			src, ok := conn.Cluster.(platform.Source)
			return src, ok
		},
		Leads:  w.elector.IsLeader,
		Logger: w.log.With("component", "planned"),
	}
	if w.auditLog != nil {
		o.Audit = w.auditLog.Events
	}
	if w.cardStore != nil {
		o.Cards = func(ctx context.Context, cluster string) ([]cards.Card, error) {
			return w.cardStore.List(ctx, cards.Filter{Cluster: cluster})
		}
	}
	if w.autoEngine != nil {
		o.Runs = func(ctx context.Context) ([]automation.Run, error) { return w.autoEngine.Runs(ctx) }
	}
	if w.fixesSvc != nil {
		o.Fixes = func(ctx context.Context) ([]fixes.Fix, error) { return w.fixesSvc.List(ctx) }
	}
	w.planned = planned.New(o)
}

// startPlanned has the Tracker look at the clusters until ctx ends.
func (w *wiring) startPlanned(ctx context.Context) {
	if w.planned != nil {
		go w.planned.Run(ctx)
	}
}
