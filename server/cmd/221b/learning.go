package main

import (
	"context"

	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/learning"
)

// What a completed case teaches (Phase 14 M4, MX-29 to MX-31): its
// fingerprint, the past cases a new anomaly resembles, the signature the
// Troubleshooter suggests from it, and the Auditor's Capacity review.

// wireLearning makes the service after the cases, the jobs and the
// signatures, and before Lestrade, who hands it each confirmed anomaly.
func (w *wiring) wireLearning(ctx context.Context) {
	if w.caseSvc == nil {
		return
	}
	o := learning.Options{Store: learning.NewPG(w.database), Cases: w.caseSvc, Querier: w.lestradeQuerier, Cache: w.lestradeCache,
		Fire: w.jobsW.svc.Fire, HideAppMetrics: w.hideAppMetrics(), Logger: w.log.With("component", "learning")}
	if w.signatures != nil {
		o.Signatures = w.signatures
	}
	w.learning = learning.New(o)
	jobs.Register(w.learning.Kind())
	jobs.Register(w.learning.CapacityKind())
	w.caseSvc.SetCompletedHook(w.learning.Completed)
	go w.learning.Run(ctx)
}
