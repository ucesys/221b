package main

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/sessions"
	"github.com/ucesys/221b/server/internal/toolbox"
)

// The toolbox's sessions (Phase 9).

// wireSessions starts the toolbox's sessions.
func (w *wiring) wireSessions(ctx context.Context) {
	log := w.log
	// The ended sessions' records are rows of the database (Phase 13).
	pg := &sessions.PGHistory{DB: w.database, Keep: w.toolboxCfg.History.Keep, Logger: log.With("component", "sessions")}
	var history sessions.Archive = pg
	w.sessionRecords = history
	sessionsMgr := sessions.New(sessions.Options{
		Config:  w.toolboxCfg,
		SSH:     w.sshSvc,
		Audit:   w.auditLog,
		Logger:  log.With("component", "sessions"),
		History: history,

		RefuseUnrecorded: w.refuseUnrecorded(ctx),
	})
	go sessionsMgr.Run(ctx)
	if w.toolboxCfg.Transcripts == toolbox.TranscriptsPVC {
		go func() {
			t := time.NewTicker(time.Hour)
			defer t.Stop()
			for {
				sessions.PruneTranscripts(w.toolboxCfg.TranscriptDir, w.toolboxCfg.Retention.D(), time.Now())
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
	w.sessionsMgr = sessionsMgr
}
