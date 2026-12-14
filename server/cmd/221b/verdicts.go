package main

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/verdicts"
)

// --- Observability M3, part E: the case snapshot, the cases of anomalies
// and trends, the AI judge and the built-in signatures (MX-24, MX-26,
// MX-28) ---
//
// The cases keep a snapshot of their evidence in the database, taken as
// the console (Lestrade's querier) and extended to a case's close; the
// verdicts on metric names are asked as Alert diagnosis runs, within the
// option's day cap, and their answers come back from the jobs; the
// built-in signatures made at start are backtested on every connected
// cluster. Lestrade takes the three through its Options (part B's
// wiring, lestrade.go).

// The interfaces of the M3 contract the cases and the verdicts are.
var (
	_ lestrade.ObservationCases = (*casework.Service)(nil)
	_ lestrade.Evidence         = (*casework.Service)(nil)
	_ lestrade.Verdicts         = (*verdicts.Service)(nil)
)

// explainWiring is what part E wires: the verdicts.
type explainWiring struct {
	verdicts *verdicts.Service
}

// verdictsEvery is how often the leader asks the verdicts due.
const verdictsEvery = 10 * time.Minute

// wireVerdicts wires the snapshot, the verdicts and the built-ins'
// backtests, after the cases, the jobs and the signatures, before
// Lestrade.
func (w *wiring) wireVerdicts(ctx context.Context) {
	if w.caseSvc != nil {
		w.caseSvc.SetEvidence(casework.EvidenceOptions{Store: issues.NewEvidencePG(w.database), Console: w.lestradeQuerier})
	}
	if w.signatures != nil {
		w.signatures.SetClusters(func() []string {
			var out []string
			for _, c := range w.manager.List() {
				out = append(out, c.ID)
			}
			return out
		})
	}
	reg := w.options()
	reg.Add(verdicts.OptionGroup, nil)
	vs := verdicts.New(verdicts.Options{
		Store: verdicts.NewPG(w.database),
		PerDay: func(ctx context.Context) (int, error) {
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			return reg.Int(rctx, verdicts.OptionPerDay)
		},
		NoAI: w.noAIProvider,
		Ask:  w.jobsW.svc.AskVerdict,
		// join: part B provides this: a credible verdict confirms the
		// anomalies that wait for it (confirmed_by verdict), in Lestrade's
		// store of anomalies.
		Confirm: nil,
		Leads:   w.elector.IsLeader,
		Audit:   w.auditLog,
		Logger:  w.log.With("component", "verdicts"),
	})
	w.jobsW.svc.SetVerdicts(vs)
	w.explain = &explainWiring{verdicts: vs}
	go vs.Run(ctx, verdictsEvery)
}

// noAIProvider says the console has no AI provider: the judge's verdicts
// are no-ai (decision 23).
func (w *wiring) noAIProvider(ctx context.Context) bool {
	if w.aiSvc.Service == nil {
		return true
	}
	return len(w.aiSvc.View(ctx).Providers) == 0
}
