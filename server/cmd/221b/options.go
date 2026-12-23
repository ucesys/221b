package main

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/knowledge"
	"github.com/ucesys/221b/server/internal/mail"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/sessions"
	"github.com/ucesys/221b/server/internal/sherlocktools"
	"github.com/ucesys/221b/server/internal/toolbox"
	"github.com/ucesys/221b/server/internal/watson"
)

// The console's options (owner-39): every group of them, each with the
// save path of its service, for All options, the backups and the
// restores. A service's group is added where the service is opened.

// options is the registry, made once the database is open.
func (w *wiring) options() *options.Registry {
	if w.optionsRegistry == nil {
		w.optionsRegistry = options.NewRegistry(w.database, w.auditLog)
	}
	return w.optionsRegistry
}

// syncTimeout adds the sign-in's options, and gives the time limit of a
// directory sync as it stands: read from the database at each sync, so
// every replica takes a change without a restart. One that cannot be read
// is the last one read here, or the default.
func (w *wiring) syncTimeout() func(ctx context.Context) time.Duration {
	reg := w.options()
	reg.Add(auth.OptionGroup, nil)
	var last atomic.Int64
	last.Store(auth.DefaultSyncMinutes)
	return func(ctx context.Context) time.Duration {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		n, err := reg.Int(rctx, auth.SyncTimeoutOption)
		if err != nil {
			w.dbLog().Warn("the time limit of the directory sync cannot be read; the last one read is used", "minutes", last.Load(), "err", err)
			return time.Duration(last.Load()) * time.Minute
		}
		last.Store(int64(n))
		return time.Duration(n) * time.Minute
	}
}

// cardMinutes adds the options of Watson's cards, and gives how long one
// that holds values is good for, read from the database as each is made.
// One that cannot be read is the last one read here, or the default.
func (w *wiring) cardMinutes(ctx context.Context) func() int {
	reg := w.options()
	reg.Add(watson.OptionGroup, nil)
	var last atomic.Int64
	last.Store(watson.DefaultCardMinutes)
	return func() int {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		n, err := reg.Int(rctx, watson.CardMinutesOption)
		if err != nil {
			w.dbLog().Warn("how long a card that holds values is good for cannot be read; the last one read is used", "minutes", last.Load(), "err", err)
			return int(last.Load())
		}
		last.Store(int64(n))
		return n
	}
}

// factsParallel adds Automation's options, and gives how many nodes' facts
// are read at once, read from the database as each reading starts. One
// that cannot be read is the last one read here, or the default.
func (w *wiring) factsParallel(ctx context.Context) func() int {
	reg := w.options()
	reg.Add(automation.OptionGroup, nil)
	var last atomic.Int64
	last.Store(automation.DefaultFactsParallel)
	return func() int {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		n, err := reg.Int(rctx, automation.FactsParallelOption)
		if err != nil {
			w.dbLog().Warn("how many nodes' facts are read at once cannot be read; the last one read is used", "nodes", last.Load(), "err", err)
			return int(last.Load())
		}
		last.Store(int64(n))
		return n
	}
}

// hideHelmSettings adds the option of what Sherlock and the agents read of
// Helm values, and says whether the settings people see are hidden from
// them, read from the database for each request. They are when it cannot
// be read (owner-52).
func (w *wiring) hideHelmSettings() func(ctx context.Context) bool {
	reg := w.sherlockReads()
	// Said once, and once when it is read again: an agent may read often.
	var unread atomic.Bool
	return func(ctx context.Context) bool {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		hide, err := reg.Bool(rctx, sherlocktools.HideHelmOption)
		if err != nil {
			if ctx.Err() == nil && !unread.Swap(true) {
				w.dbLog().Warn("whether Helm settings are hidden from Sherlock and the agents cannot be read; they are hidden", "err", err)
			}
			return true
		}
		if unread.Swap(false) {
			w.dbLog().Info("whether Helm settings are hidden from Sherlock and the agents is read again")
		}
		return hide
	}
}

// sherlockReads adds the options of what Sherlock and the agents read,
// once, for the two that read them.
func (w *wiring) sherlockReads() *options.Registry {
	reg := w.options()
	if !slices.Contains(reg.Groups(), sherlocktools.OptionGroup) {
		reg.Add(sherlocktools.OptionGroup, nil)
	}
	return reg
}

// hideAppMetrics adds the option of what the metric tools read, and says
// whether they read only the catalogue's metrics, read from the database
// for each call (MX-08). They do while it cannot be read: what is not
// sent cannot leak.
func (w *wiring) hideAppMetrics() func(ctx context.Context) bool {
	reg := w.sherlockReads()
	var unread atomic.Bool
	return func(ctx context.Context) bool {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		hide, err := reg.Bool(rctx, sherlocktools.HideAppMetricsOption)
		if err != nil {
			if ctx.Err() == nil && !unread.Swap(true) {
				w.dbLog().Warn("whether application metrics are hidden from Sherlock and the agents cannot be read; they are hidden", "err", err)
			}
			return true
		}
		if unread.Swap(false) {
			w.dbLog().Info("whether application metrics are hidden from Sherlock and the agents is read again")
		}
		return hide
	}
}

// refuseUnrecorded adds the sessions' options, and says whether a terminal
// whose recording failed is refused (check-26), read from the database as
// one fails. When it cannot be read it is as it was last read, at most
// half a minute before the database stopped answering where transcripts
// are kept; when it never was, the terminal is refused.
func (w *wiring) refuseUnrecorded(ctx context.Context) func(ctx context.Context) bool {
	reg := w.options()
	reg.Add(sessions.OptionGroup, nil)
	read := lastBool(true, func(ctx context.Context) (bool, error) {
		return reg.Bool(ctx, sessions.RefuseOption)
	}, func(used bool, err error) {
		if err != nil {
			w.dbLog().Warn("whether a terminal that cannot be recorded is refused cannot be read", "refused", used, "err", err)
		} else {
			w.dbLog().Info("whether a terminal that cannot be recorded is refused is read again", "refused", used)
		}
	})
	if w.toolboxCfg.Transcripts == toolbox.TranscriptsPVC {
		go func() {
			for {
				read(ctx)
				select {
				case <-ctx.Done():
					return
				case <-time.After(30 * time.Second):
				}
			}
		}()
	}
	return read
}

// lastBool reads a value, or gives the last one read when it cannot be
// read, or unread when none was. said is told once that it cannot be read,
// and once that it is read again.
func lastBool(unread bool, read func(ctx context.Context) (bool, error), said func(used bool, err error)) func(ctx context.Context) bool {
	var mu sync.Mutex
	last, failing := unread, false
	return func(ctx context.Context) bool {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		v, err := read(rctx)
		mu.Lock()
		defer mu.Unlock()
		if err != nil && ctx.Err() != nil {
			return last
		}
		if err == nil {
			last = v
		}
		if failing != (err != nil) {
			failing = err != nil
			said(last, err)
		}
		return last
	}
}

// addOptions adds the options of each service this console has, with its
// save path. The shared settings' are added by the API, which audits them.
func (w *wiring) addOptions(backups *backup.Scheduler) {
	reg := w.options()
	reg.SetItems("clusters", func(context.Context) []options.ChoiceOf {
		var out []options.ChoiceOf
		for _, c := range w.manager.List() {
			out = append(out, options.ChoiceOf{Value: c.ID, Label: c.Name})
		}
		return out
	})
	if w.mailSvc != nil {
		reg.Add(mail.OptionGroup, w.mailSvc.SaveOptions, mail.ErrInvalid)
	}
	reg.Add(backup.OptionGroup, backups.SaveOptions)
	if w.cardStore != nil {
		reg.Add(cards.OptionGroup, w.cardStore.SaveOptions, cards.ErrInvalid)
	}
	if w.knowledgeSvc != nil {
		reg.SetItems("embeddingProviders", func(ctx context.Context) []options.ChoiceOf {
			out := []options.ChoiceOf{{Value: "", Label: "None"}}
			for _, p := range w.knowledgeSvc.EmbeddingProviders(ctx) {
				out = append(out, options.ChoiceOf{Value: p.ID, Label: p.Name})
			}
			return out
		})
		reg.Add(knowledge.OptionGroup, w.knowledgeSvc.SaveOptions, knowledge.ErrInvalid)
	}
	if w.issueSvc != nil {
		reg.Add(issues.OptionGroup, w.issueSvc.SaveOptions, issues.ErrInvalid)
	}
	if w.caseSvc != nil {
		reg.Add(casework.OptionGroup, w.caseSvc.SaveOptions, casework.ErrInvalid)
	}
	if w.jobsW.svc != nil {
		reg.Add(jobs.OptionGroup, w.jobsW.svc.SaveOptions, jobs.ErrInvalid)
	}
}

// tidyOptions takes the user and the password out of the options saved
// with them (check-18), once the database answers. No replica reads them
// until then either.
func (w *wiring) tidyOptions(ctx context.Context) {
	for {
		err := w.options().Tidy(ctx)
		if err == nil || ctx.Err() != nil {
			return
		}
		w.dbLog().Warn("a user or a password saved in an option could not be taken out; it is not used, and this is tried again", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// registerOptionsBackup adds the options to every backup (order 300, after
// the records an option may name): each that has a value of its own, by
// its id. A restore changes them as All options does: through the save
// path of each, as the person who restores.
func registerOptionsBackup(r *backup.Registry, reg *options.Registry) {
	r.Register(backup.Part{Name: "options", Label: "Options", Order: 300,
		How: "replace the current ones, with the checks of the pages: options saved together are restored together, or left as they are and named when refused; an option the backup has no value of stays as it is",
		Export: func(ctx context.Context, env *backup.Env) (any, error) {
			out, err := reg.Export(ctx)
			if err != nil || out == nil {
				return nil, err
			}
			return out, nil
		},
		Restore: func(ctx context.Context, raw json.RawMessage, env *backup.Env) (int, error) {
			var in map[string]json.RawMessage
			if err := json.Unmarshal(raw, &in); err != nil {
				env.Note("options: %v", err)
				return 0, backup.ErrNotApplied
			}
			by, _ := options.AuthorOf(ctx)
			return reg.Import(ctx, by, in, env.Note), nil
		},
	})
}
