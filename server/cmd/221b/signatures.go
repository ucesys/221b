package main

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/signatures"
)

// --- Observability › Signatures (Phase 14 M2, MX-17 to MX-20) ---

// wireSignatures opens the signatures, kept in the database, and makes
// the built-in ones that are not there yet (target.not-scraped, MX-13),
// so that the watch's verdicts and firings have their rows: at once, and
// again until it works when the database is away at the start. The API
// sets how a backtest reaches a cluster's store.
func (w *wiring) wireSignatures(ctx context.Context) {
	w.signatures = signatures.New(signatures.Options{
		Store: signatures.NewPG(w.database),
		// join: B provides this. At the join these are
		//   Backtest: firetest.Backtest,
		//   Bind:     firetest.Bind,
		//   Outcomes: func(q firetest.Querier, scrape time.Duration) firetest.Outcomes { return firetest.StoreOutcomes(q, scrape) },
		// Until then a backtest answers that it cannot be run on this
		// console yet.
		Backtest: nil,
		Bind:     nil,
		Outcomes: nil,
		Logger:   w.log.With("component", "signatures"),
	})
	go func() {
		for wait := 5 * time.Second; ; wait = min(2*wait, 5*time.Minute) {
			err := w.signatures.EnsureBuiltin(ctx)
			if err == nil {
				return
			}
			w.log.Warn("making the built-in signatures failed; trying again", "err", err, "in", wait)
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
}
