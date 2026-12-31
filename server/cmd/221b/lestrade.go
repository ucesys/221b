package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/earlywarnings"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/verdicts"
)

// Lestrade, the watch (Phase 14 M2, MX-20 to MX-23, MX-25): on the replica
// that reads the clusters, every 30 s, it evaluates the signatures in
// pilot and live, records their firings in alert_history and
// signature_firings, raises early warnings, tells the channels, opens or
// joins their cases and starts the Alert diagnosis job; it is a job of
// its own in AIOps › Jobs, with no agent and no AI. Observability ›
// Anomalies reads what it keeps.
//
// The other parts of M2 are taken through the contract's types: the
// signatures, the firing test, the planned changes and the channels.

// lestradeWiring is the watch and its stores. every, steadyEvery and
// slowEvery are how often its fast, steady and slow lanes look; 0 is
// their 30 s, 5 and 30 minutes (a test sets them before the wiring).
type lestradeWiring struct {
	every       time.Duration
	steadyEvery time.Duration
	slowEvery   time.Duration
	store       *lestrade.PG
	profiles    *profiles.PG
	watch       *lestrade.Watch
}

// confirmVerdict is the judge's hook (verdicts.Options.Confirm): a
// credible verdict confirms the constant breaks of its metric that wait
// for it, in Lestrade's store; nothing before the watch is made.
func (w *wiring) confirmVerdict(ctx context.Context, v verdicts.Verdict) {
	if watch := w.lestradeReady.Load(); watch != nil {
		watch.ConfirmVerdict(ctx, v)
	}
}

// wireLestrade makes the watch, registers its job and starts it; its first
// look is one interval after the start, once the console is wired.
func (w *wiring) wireLestrade(ctx context.Context) {
	if w.lestrade == nil {
		w.lestrade = &lestradeWiring{}
	}
	lw := w.lestrade
	if lw.slowEvery == 0 {
		lw.slowEvery = w.cfg.LestradeSlowEvery
	}
	lw.store = lestrade.NewPG(w.database)
	lw.profiles = profiles.NewPG(w.database)
	loc, err := time.LoadLocation(w.cfg.JobsTimeZone)
	if err != nil {
		loc = time.UTC
	}
	o := lestrade.Options{
		Store:       lw.store,
		Evaluate:    firetest.Evaluate,
		TargetsGone: firetest.TargetsGone,
		Outcomes:    w.lestradeOutcomes(),
		Cases:       w.caseSvc,
		Diagnose:    w.jobsW.svc.Fire,
		KindOn:      w.jobsW.svc.KindOn,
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
		// Phase 14 M3: the steady, slow and nightly lanes, chosen per job.
		LanesOn:   w.jobsW.svc.LanesOn,
		Steady:    lw.steadyEvery,
		Slow:      lw.slowEvery,
		Profiles:  lw.profiles,
		Anomalies: lw.store,
		// After M3: how much the nightly pass keeps and how long it asks.
		ProfileLimits: w.profileLimits(),
		// The detection's thresholds (MX-60 to MX-65), read at each look.
		Thresholds: w.detectionThresholds(),
		Metadata:   w.lestradeMetadata,
		Tests:      lestradeTests(), // part A's statistics
		Classify:   lestradeClassify(),
		Cycle:      lestradeCycle(),
		Changes:    w.lestradeChanges, // part D's past changes and the Helm revisions, as spans
		Reach:      w.lestradeReach,   // part R's reach of the store
	}
	// Part E's: the cases of anomalies and trends and the case's snapshot
	// (*casework.Service), and the judge (*verdicts.Service); each only
	// when wired, so that none is an interface holding nil.
	if w.caseSvc != nil {
		o.ObservationCases, o.Evidence = w.caseSvc, w.caseSvc
	}
	if w.explain != nil && w.explain.verdicts != nil {
		o.Verdicts = w.explain.verdicts
	}
	if w.alertHistory != nil {
		o.History = w.alertHistory
	}
	if w.earlyWarnings != nil {
		o.WatchedNamespaces = func(ctx context.Context, cluster string) ([]string, error) {
			list, err := w.earlyWarnings.Watched(ctx)
			if err != nil {
				return nil, err
			}
			return earlywarnings.ByCluster(list)[cluster], nil
		}
	}
	if w.exceptionsSvc != nil {
		o.Exceptions = w.exceptionsSvc.Exceptions
	}
	// Each only when wired, so that none is an interface holding nil.
	if w.signatures != nil {
		o.Watchlist = w.signatures.Store()
		o.Repo = w.signatures.Store()
	} else {
		o.Watchlist = noSignatures{}
		o.Repo = lw.store
	}
	if w.planned != nil {
		o.Planned = w.planned
	}
	if w.cardStore != nil {
		o.Notifier = w.cardStore
	}
	if w.learning != nil {
		o.Compare = w.learning.Anomaly // names the past cases it resembles (MX-30)
	}
	w.triageOptions(&o)
	lw.watch = lestrade.New(o)
	w.lestradeReady.Store(lw.watch)
	jobs.Register(lw.watch.Kind())
	// The Anomaly triage job's runs are the watch's (after M3), and a
	// case a person closes as not a problem is an outcome Wiggins learns
	// from.
	w.jobsW.svc.SetTriager(lw.watch)
	if w.caseSvc != nil {
		w.caseSvc.SetClosedHook(lw.watch.CaseClosed)
	}
	go lw.watch.Run(ctx)
}

// triageOptions are the watch's options of the Anomaly triage job (after
// M3, the owner, December 16, 2026): the job that triages a confirmed
// anomaly, its caps, the known issues Wiggins is given, and the diagnosis
// a person asks for.
func (w *wiring) triageOptions(o *lestrade.Options) {
	svc := w.jobsW.svc
	o.Triage = svc.Fire
	o.TriageReady = func(ctx context.Context, ev jobs.Event) error { return svc.Ready(ctx, jobs.KindAnomalyTriage, ev) }
	o.TriageMode = func(ctx context.Context) string { return svc.ModeOf(ctx, jobs.KindAnomalyTriage) }
	o.DiagnoseAsked = svc.Diagnose
	o.HideAppMetrics = w.hideAppMetrics()
	reg := w.options()
	if !slices.Contains(reg.Groups(), lestrade.TriageOptionGroup) {
		reg.Add(lestrade.TriageOptionGroup, nil)
	}
	o.TriagesPerDay = func(ctx context.Context) (int, error) {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return reg.Int(rctx, lestrade.OptionTriagesPerDay)
	}
	o.KnownIssues = func(ctx context.Context) ([]issues.KnownIssue, error) {
		if w.issueSvc == nil {
			return nil, nil
		}
		return w.issueSvc.Known(ctx, issues.Caller{Person: issues.Person{ID: "system:wiggins", System: true}, Operator: true}, false)
	}
}

// profileLimits reads the options of the profiles' nightly pass (MX-43).
func (w *wiring) profileLimits() func(ctx context.Context) (profiles.Limits, error) {
	reg := w.options()
	if !slices.Contains(reg.Groups(), profiles.OptionGroup) {
		reg.Add(profiles.OptionGroup, nil)
	}
	return func(ctx context.Context) (profiles.Limits, error) {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return profiles.OptionReader(reg.Int).Limits(rctx)
	}
}

// thresholdsFor is how long the detection's thresholds, once read, are
// taken as they are: a look asks them of each object it judges, and a
// save is in effect within it.
const thresholdsFor = 30 * time.Second

// addDetectionOptions puts the detection's thresholds in All options
// (MX-60 to MX-65), once.
func (w *wiring) addDetectionOptions() {
	if reg := w.options(); !slices.Contains(reg.Groups(), lestrade.DetectionOptionGroup) {
		reg.Add(lestrade.DetectionOptionGroup, nil)
	}
}

// detectionThresholds reads the detection's thresholds as the options
// have them, at most once in thresholdsFor.
func (w *wiring) detectionThresholds() func(ctx context.Context) (stats.Thresholds, error) {
	w.addDetectionOptions()
	reg := w.options()
	var mu sync.Mutex
	var last stats.Thresholds
	var readAt time.Time
	return func(ctx context.Context) (stats.Thresholds, error) {
		mu.Lock()
		defer mu.Unlock()
		if !readAt.IsZero() && time.Since(readAt) < thresholdsFor {
			return last, nil
		}
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		t, err := lestrade.DetectionOptionReader(reg.Value).Thresholds(rctx)
		if err != nil {
			return t, err
		}
		last, readAt = t, time.Now()
		return t, nil
	}
}

// profilesAPI is what Administration › Observability › Early warnings
// reads of the profiles (Phase 14 M3).
func (w *wiring) profilesAPI() profiles.Reader {
	if w.lestrade == nil || w.lestrade.profiles == nil {
		return nil
	}
	return w.lestrade.profiles
}

// lestradeChanges are the changes on a cluster's objects between from and
// to, as the spans the profiles and the tests leave out (decision 21): the
// rollouts kube-state-metrics' history shows (part D's
// firetest.PastChanges), and the Helm revisions deployed then, on each
// workload the release's manifest names, as the Timeline ties them. One
// still under way at to has no end (To zero), one that ended runs on for
// planned.Settle after it.
func (w *wiring) lestradeChanges(ctx context.Context, q firetest.Querier, cluster string, from, to time.Time) ([]profiles.ObjectSpan, error) {
	step := firetest.DefaultScrape
	pcs, err := firetest.PastChanges(ctx, q, from, to, step)
	if err != nil {
		return nil, err
	}
	out := make([]profiles.ObjectSpan, 0, len(pcs))
	for _, c := range pcs {
		sp := stats.Span{From: c.From, Reason: stats.SpanChange}
		if to.Sub(c.To) > step {
			sp.To = c.To.Add(planned.Settle)
		}
		out = append(out, profiles.ObjectSpan{Object: firetest.Object{Kind: c.Kind, Namespace: c.Namespace, Name: c.Name}, Span: sp})
	}
	return append(out, helmChanges(w.lestradeCache(cluster), from, to, step)...), nil
}

// helmChanges are the Helm revisions deployed between from and to, from a
// cluster's release Secrets (when each was deployed is the record's own,
// info.last_deployed), as a change on each workload the release's
// manifest names. A Helm upgrade that changes no pod template (a
// ConfigMap, a value read at run time) shows in no generation that
// kube-state-metrics keeps: this is how the lanes still read the data
// after it, as on the design's day of a leak.
func helmChanges(src platform.Source, from, to time.Time, step time.Duration) []profiles.ObjectSpan {
	if src == nil {
		return nil
	}
	var out []profiles.ObjectSpan
	for _, o := range src.Objects("secrets", "") {
		sec, ok := o.(*kube.SecretSummary)
		if !ok || sec.Type != kube.HelmSecretType || sec.Release == nil {
			continue
		}
		r := sec.Release
		at := sec.CreationTimestamp.Time
		if r.Deployed != nil {
			at = *r.Deployed
		}
		if at.Before(from) || at.After(to) {
			continue
		}
		sp := stats.Span{From: at, Reason: stats.SpanChange, Ref: fmt.Sprintf("Helm release %s revision %d", r.Name, r.Revision)}
		if to.Sub(at) > step {
			sp.To = at.Add(planned.Settle)
		}
		for _, res := range r.Resources {
			switch res.Kind {
			case "Deployment", "StatefulSet", "DaemonSet":
				ns := res.Namespace
				if ns == "" {
					ns = r.Namespace
				}
				out = append(out, profiles.ObjectSpan{Object: firetest.Object{Kind: res.Kind, Namespace: ns, Name: res.Name}, Span: sp})
			}
		}
	}
	return out
}

// The statistics (part A): its tests by finding kind, the classification
// of a profile and the cycle of a series.
func lestradeTests() map[string]stats.TestFunc { return stats.Tests }
func lestradeClassify() stats.ClassifyFunc     { return stats.Classify }
func lestradeCycle() stats.CycleFunc           { return stats.Cycle }

// signatureBacktest is the backtest of every signature: a profile-test
// signature's replays its test at the steady lane's step (decision 33),
// every other is firetest.Backtest.
func (w *wiring) signatureBacktest() firetest.BacktestFunc {
	return firetest.BacktestOptions{ProfileTest: lestrade.ReplayProfileTests(lestradeTests(), lestradeClassify()), Step: lestrade.SteadyEvery}.Backtest
}

// lestradeMetadata is a metric's type and help text as a cluster's store
// says them, asked as the console itself, for the judge's question.
func (w *wiring) lestradeMetadata(ctx context.Context, cluster, metric string) (string, string, error) {
	if w.metricsSvc == nil || !w.metricsSvc.Enabled() || w.handler == nil {
		return "", "", lestrade.ErrNoSource
	}
	src, _, err := w.metricsSvc.Effective(ctx, cluster)
	if err != nil {
		return "", "", err
	}
	if src.Kind == metrics.KindNone || src.Kind == "" {
		return "", "", lestrade.ErrNoSource
	}
	conn, ok := w.manager.Conn(cluster)
	if !ok || conn.Cluster == nil {
		return "", "", errors.New("the connection to the cluster is not running")
	}
	client, err := w.metricsSvc.ClientFor(ctx, src, conn.Cluster.RestConfig())
	if err != nil {
		return "", "", err
	}
	sc, err := w.handler.MetricsScoperFor(ctx, cluster, kube.Person{}, src)
	if err != nil {
		return "", "", err
	}
	list, err := client.Metadata(ctx, sc, metric)
	if err != nil || len(list) == 0 {
		return "", "", err
	}
	return list[0].Type, list[0].Help, nil
}

// lestradeReach is the oldest moment a cluster's store holds, as part R
// reads it (metrics.Client.Reach: the later of the oldest data and now
// less the retention); false where the store says nothing of it, and the
// profiles then read 14 days.
func (w *wiring) lestradeReach(ctx context.Context, cluster string) (time.Time, bool) {
	if w.metricsSvc == nil || !w.metricsSvc.Enabled() {
		return time.Time{}, false
	}
	src, _, err := w.metricsSvc.Effective(ctx, cluster)
	if err != nil || src.Kind == metrics.KindNone || src.Kind == "" {
		return time.Time{}, false
	}
	conn, ok := w.manager.Conn(cluster)
	if !ok || conn.Cluster == nil {
		return time.Time{}, false
	}
	client, err := w.metricsSvc.ClientFor(ctx, src, conn.Cluster.RestConfig())
	if err != nil {
		return time.Time{}, false
	}
	r := client.Reach(ctx, src.Test)
	if r == nil || r.From.IsZero() {
		return time.Time{}, false
	}
	return r.From, true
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
	return firetest.Bind(client, sc), scrape, nil
}

// lestradeOutcomes looks for a firing's outcome in the cluster's store, its
// cache and the history of alerts.
func (w *wiring) lestradeOutcomes() *firetest.Finder {
	f := &firetest.Finder{
		Store: w.lestradeQuerier,
		Cache: func(cluster string) firetest.Cache {
			conn, ok := w.manager.Conn(cluster)
			if !ok || conn.Cluster == nil {
				return nil
			}
			c, _ := conn.Cluster.(firetest.Cache)
			return c
		},
	}
	if w.alertHistory != nil {
		f.History = w.alertHistory
	}
	return f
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
