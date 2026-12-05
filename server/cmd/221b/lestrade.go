package main

import (
	"context"
	"errors"
	"time"

	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/signatures"
)

// Lestrade, the watch (Phase 14 M2, MX-20 to MX-23, MX-25): on the replica
// that reads the clusters, every 30 s, it evaluates the signatures in
// pilot and live, records their firings in alert_history and
// signature_firings, raises early warnings, tells the channels, opens or
// joins their cases and starts the Alert diagnosis job; it is a job of
// its own in AIOps › Jobs, with no agent and no AI. Observability ›
// Anomalies reads what it keeps.
//
// The other parts of M2 are taken through the contract's types. Where a
// part is not in this tree yet, its place is a stand-in behind a
// "join:" comment, which the lead replaces at the join.

// lestradeWiring is the watch and its store. every is how often it looks;
// 0 is its 30 s (a test sets it before the wiring).
type lestradeWiring struct {
	every time.Duration
	store *lestrade.PG
	watch *lestrade.Watch
}

// wireLestrade makes the watch, registers its job and starts it; its first
// look is one interval after the start, once the console is wired.
func (w *wiring) wireLestrade(ctx context.Context) {
	if w.lestrade == nil {
		w.lestrade = &lestradeWiring{}
	}
	lw := w.lestrade
	lw.store = lestrade.NewPG(w.database)
	loc, err := time.LoadLocation(w.cfg.JobsTimeZone)
	if err != nil {
		loc = time.UTC
	}
	o := lestrade.Options{
		Store: lw.store,
		// join: A provides this: the signatures' repository (Watchlist), in
		// place of a list of none.
		Watchlist: noSignatures{},
		// join: A provides this: the signatures' repository (Repo); PG keeps
		// to the contract until then.
		Repo: lw.store,
		// join: B provides these: firetest.Evaluate and firetest.TargetsGone;
		// until then nothing is evaluated.
		Evaluate:    nil,
		TargetsGone: nil,
		// join: B provides this: &firetest.Finder{Store: querier, Cache:
		// func(cluster string) firetest.Cache { return <the cluster's
		// *kube.Cluster> }, History: w.alertHistory}; none is seen until
		// then.
		Outcomes: nil,
		// join: D provides this: w.planned (*planned.Tracker, started by
		// w.startPlanned(ctx), which must run before this); no change is
		// known until then.
		Planned: nil,
		// join: E provides this: w.cardStore (cards.Store.EarlyWarning);
		// nobody is told until then.
		Notifier: nil,
		Cases:    w.caseSvc,
		Diagnose: w.jobsW.svc.Fire,
		KindOn:   w.jobsW.svc.KindOn,
		Clusters: func() []lestrade.Cluster {
			var out []lestrade.Cluster
			for _, c := range w.manager.List() {
				out = append(out, lestrade.Cluster{ID: c.ID, Name: c.Name})
			}
			return out
		},
		Querier:  w.lestradeQuerier,
		Cache:    w.lestradeCache,
		Leads:    w.elector.IsLeader,
		Every:    lw.every,
		Location: loc,
		Audit:    w.auditLog,
		Logger:   w.log.With("component", "lestrade"),
	}
	if w.exceptionsSvc != nil {
		o.Exceptions = w.exceptionsSvc.Exceptions
	}
	lw.watch = lestrade.New(o)
	jobs.Register(lw.watch.Kind())
	go lw.watch.Run(ctx)
}

// anomaliesAPI is what Observability › Anomalies reads.
func (w *wiring) anomaliesAPI() api.Anomalies {
	if w.lestrade == nil || w.lestrade.store == nil {
		return nil
	}
	return w.lestrade.store
}

// noSignatures is no signature in pilot or live.
type noSignatures struct{}

func (noSignatures) Watched(context.Context) ([]signatures.Watched, error) { return nil, nil }

// lestradeQuerier asks a cluster's store as the console itself: the
// cluster's source in effect, its client within its limits, and the
// console's own Scoper (every namespace, the node and volume families, the
// cluster's label on a shared store). None with metrics off or no source.
func (w *wiring) lestradeQuerier(ctx context.Context, cluster string) (firetest.Querier, time.Duration, error) {
	if w.metricsSvc == nil || !w.metricsSvc.Enabled() || w.handler == nil {
		return nil, 0, lestrade.ErrNoSource
	}
	src, _, err := w.metricsSvc.Effective(ctx, cluster)
	if err != nil {
		return nil, 0, err
	}
	if src.Kind == metrics.KindNone || src.Kind == "" {
		return nil, 0, lestrade.ErrNoSource
	}
	conn, ok := w.manager.Conn(cluster)
	if !ok || conn.Cluster == nil {
		return nil, 0, errors.New("the connection to the cluster is not running")
	}
	client, err := w.metricsSvc.ClientFor(ctx, src, conn.Cluster.RestConfig())
	if err != nil {
		return nil, 0, err
	}
	sc, err := w.handler.MetricsScoperFor(ctx, cluster, kube.Person{}, src)
	if err != nil {
		return nil, 0, err
	}
	scrape := 30 * time.Second
	if t := src.Test; t != nil && t.ScrapeIntervalSeconds > 0 {
		scrape = time.Duration(t.ScrapeIntervalSeconds) * time.Second
	}
	// join: B provides this: firetest.Bind(client, sc).
	return boundStore{c: client, s: sc}, scrape, nil
}

// lestradeCache is a cluster's cache, which completes what a hit is about.
func (w *wiring) lestradeCache(cluster string) platform.Source {
	conn, ok := w.manager.Conn(cluster)
	if !ok || conn.Cluster == nil {
		return nil
	}
	src, _ := conn.Cluster.(platform.Source)
	return src
}

// boundStore is a metrics client bound to a Scoper.
type boundStore struct {
	c *metrics.Client
	s metrics.Scoper
}

func (b boundStore) Query(ctx context.Context, q string, at time.Time) (metrics.Result, error) {
	return b.c.Query(ctx, b.s, q, at)
}

func (b boundStore) QueryRange(ctx context.Context, q string, r metrics.Range) (metrics.Result, error) {
	return b.c.QueryRange(ctx, b.s, q, r)
}
