package lestrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/lessons"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
)

// KindID is Lestrade's job kind: listed in AIOps › Jobs, turned on and off
// and given its clusters there, recording one run a day (MX-21).
const KindID = "lestrade"

// The audit log's actions of the early warnings.
const (
	// ActionRaise is an early warning raised, by Lestrade (no AI).
	ActionRaise = "early-warning.raise"
	// ActionAck is an early warning acknowledged, by a person.
	ActionAck = "early-warning.ack"
)

// Who is Lestrade as the audit log names it: no agent, no AI.
var Who = audit.Who{Subject: "221b", Name: "Lestrade (no AI)"}

// RaisedBy says who raised a warning, wherever it is shown.
const RaisedBy = "Lestrade, the watch · no AI"

// ErrNoSource is a cluster with no metrics source: its signatures are
// not evaluated there (signatures.ClusterNoSource).
var ErrNoSource = errors.New("the cluster has no metrics source")

// Cluster is a cluster the watch may look at.
type Cluster struct{ ID, Name string }

// Options configure the watch. Each part of M2 that it needs is a field of
// the contract's types, so that a test gives a fake and the wiring the
// real one (cmd/221b/lestrade.go).
type Options struct {
	Store Store
	// Watchlist are the signatures in pilot or live (part A); Repo gives
	// a firing its result and keeps each signature's state on each
	// cluster (part A).
	Watchlist signatures.Watchlist
	Repo      signatures.Repo
	// Evaluate and TargetsGone are the firing tests, Outcomes what looks
	// for an outcome (part B); a nil test evaluates nothing, nil Outcomes
	// sees none.
	Evaluate    firetest.EvaluateFunc
	TargetsGone firetest.TargetsGoneFunc
	Outcomes    firetest.Outcomes
	// Planned says whether a change is under way, and what was done
	// (part D); nil knows of none.
	Planned planned.Detector
	// Notifier tells the channels (part E); nil tells nobody. Cases opens
	// or joins a warning's case; nil opens none.
	Notifier Notifier
	Cases    CaseOpener
	// Exceptions are the accepted exceptions (MX-25); nil is none.
	Exceptions func(ctx context.Context) ([]lessons.Exception, error)
	// Diagnose starts the Alert diagnosis job on a warning
	// (jobs.Service.Fire); nil starts nothing.
	Diagnose func(ev jobs.Event) int
	// KindOn says whether Lestrade's job is on for a cluster
	// (jobs.Service.KindOn); nil is always.
	KindOn func(ctx context.Context, kind, cluster string) bool
	// Clusters are the clusters there are; Querier asks one's store as
	// the console itself, with how often it scrapes (ErrNoSource for
	// none); Cache is its cluster's cache, which completes what a hit is
	// about (nil for none).
	Clusters func() []Cluster
	Querier  func(ctx context.Context, cluster string) (firetest.Querier, time.Duration, error)
	Cache    func(cluster string) platform.Source
	// Leads says whether this replica reads the clusters: only it looks.
	// Nil is always.
	Leads func() bool
	// Every is how often it looks: 30 s, the fast lane (decision 10).
	Every time.Duration
	// Location is the console's time zone, for the time a message and a
	// case say; UTC when nil.
	Location *time.Location
	Now      func() time.Time
	Audit    interface{ Record(audit.Event) }
	Logger   *slog.Logger

	// --- Phase 14 M3: the steady, slow and nightly lanes (decisions 12
	// to 21 and 33 of the M3 contract) ---

	// LanesOn are the lanes Lestrade's job runs on a cluster
	// (jobs.Service.LanesOn): none while no job of it is on there. Nil
	// runs every lane wherever KindOn says the job is on.
	LanesOn func(ctx context.Context, kind, cluster string) []string
	// Steady and Slow are how often those lanes look (5 and 30 minutes,
	// fixed in code; a test sets them); Nightly is the time of day the
	// profiles' pass runs in Location ("03:30" when "").
	Steady  time.Duration
	Slow    time.Duration
	Nightly string
	// Profiles are the profiles' repository; nil runs no profile test and
	// no pass. Catalogue is the curated catalogue (nil:
	// profiles.Catalogue).
	Profiles  profiles.Store
	Catalogue profiles.CatalogueFunc
	// ProfileLimits reads the pass's limits, how many profiles a cluster
	// keeps and how long a pass may ask its store (profiles.OptionGroup;
	// MX-43), as each begins; nil is profiles.DefaultLimits.
	ProfileLimits func(ctx context.Context) (profiles.Limits, error)
	// Thresholds reads the detection's figures (DetectionOptionGroup;
	// MX-60 to MX-65) at each look; nil is stats.DefaultThresholds.
	Thresholds func(ctx context.Context) (stats.Thresholds, error)
	// Anomalies keeps the anomalies and trends; nil raises none.
	Anomalies AnomalyKeeper
	// Compare hears each anomaly and trend as it is confirmed, to name the
	// past cases it resembles (MX-30); it returns at once. Nil compares
	// none.
	Compare func(a Anomaly)
	// ObservationCases opens or joins an anomaly's or a trend's case and
	// says which cases are open on objects; Evidence takes a case's
	// snapshot; Verdicts is the judge's (part E). Nil opens, keeps and
	// asks nothing.
	ObservationCases ObservationCases
	Evidence         Evidence
	Verdicts         Verdicts
	// Tests are the statistics' tests by finding kind (part A's
	// stats.Tests), Classify and Cycle what the pass works profiles out
	// with; a kind with no test is not run.
	Tests    map[string]stats.TestFunc
	Classify stats.ClassifyFunc
	Cycle    stats.CycleFunc
	// History is the history of alerts: the open pod, node and claim
	// alerts are a second sign, and every alert a span the profiles leave
	// out. Nil is none.
	History AlertHistory
	// Changes are the planned changes of a cluster over a span, from
	// kube-state-metrics' history (part D's past changes); nil is none.
	Changes func(ctx context.Context, q firetest.Querier, cluster string, from, to time.Time) ([]profiles.ObjectSpan, error)
	// Reach is the oldest moment a cluster's store holds (part R); false
	// when not known.
	Reach func(ctx context.Context, cluster string) (time.Time, bool)
	// WatchedNamespaces are the namespaces of a cluster whose constant
	// series are watched, in their order; nil is none.
	WatchedNamespaces func(ctx context.Context, cluster string) ([]string, error)
	// Metadata is a metric's type and help text, as the store says them,
	// for the judge's question; nil says none.
	Metadata func(ctx context.Context, cluster, metric string) (typ, help string, err error)

	// --- Anomaly triage (after M3, the owner, December 16, 2026) ---

	// Triage starts the Anomaly triage job on an anomaly
	// (jobs.Service.Fire), and TriageReady says whether it would run one
	// now (jobs.Service.Ready of its kind: ErrOff, ErrBudget); nil Triage
	// triages none. TriageMode is the job's mode (pilot or live).
	Triage      func(ev jobs.Event) int
	TriageReady func(ctx context.Context, ev jobs.Event) error
	TriageMode  func(ctx context.Context) string
	// HideAppMetrics says whether an application's own metrics are kept from
	// AI (the option Hide application metrics from AI): what is sent about
	// an anomaly on one goes without its figures. nil is no.
	HideAppMetrics func(ctx context.Context) bool
	// TriagesPerDay reads Triages a day (OptionTriagesPerDay); nil is
	// DefaultTriagesPerDay.
	TriagesPerDay func(ctx context.Context) (int, error)
	// Triages keeps the triages; nil is Anomalies, when it keeps them.
	Triages TriageStore
	// KnownIssues are the known issues, for the triage's packet; nil is
	// none.
	KnownIssues func(ctx context.Context) ([]issues.KnownIssue, error)
	// DiagnoseAsked starts one Alert diagnosis run a person asked for
	// (jobs.Service.Diagnose); nil diagnoses none.
	DiagnoseAsked func(ctx context.Context, ev jobs.Event) error
}

// Watch is Lestrade, the watch (MX-21): on the replica that reads the
// clusters, every Every, it evaluates the signatures in pilot or live on
// each cluster its job covers, records what fired, raises early warnings,
// tells the channels, opens or joins a case, starts the diagnosis, ends
// each warning at its outcome or its hold, and gives each firing its
// result. It keeps nothing of its own in memory but the day's counts: a
// failover goes on from the firings kept.
type Watch struct {
	o           Options
	quiet       db.Quiet
	resultQuiet db.Quiet

	mu     sync.Mutex
	counts dayCounts

	// laneQuiet says once that a lane cannot read what it needs.
	laneQuiet db.Quiet
	// passer is the nightly pass, built from the options.
	passer *profiles.Passer

	// split are the catalogue items a lane asks a namespace at a time on
	// a cluster ("cluster/item"), since their answer over it was cut.
	splitMu sync.Mutex
	splitOn map[string]bool

	// known are the anomalies this replica knows were triaged (after M3).
	known triagedKnown

	// firstOn is the cluster a lane's next look begins with, when its last
	// one ran out of time before it.
	firstMu sync.Mutex
	firstOn map[string]string

	// constants are the turns of the fast lane's constant series (MX-48).
	constants constantTurns

	// harm is the signs of harm each cluster's look read (MX-60).
	harm harmCache
}

// splits says a lane asks an item a namespace at a time on a cluster.
func (w *Watch) splits(cluster, item string) bool {
	w.splitMu.Lock()
	defer w.splitMu.Unlock()
	return w.splitOn[cluster+"/"+item]
}

// split has the lanes ask an item a namespace at a time on a cluster.
func (w *Watch) split(cluster, item string) {
	w.splitMu.Lock()
	defer w.splitMu.Unlock()
	if w.splitOn == nil {
		w.splitOn = map[string]bool{}
	}
	w.splitOn[cluster+"/"+item] = true
}

// dayCounts are what the day's record says.
type dayCounts struct {
	since               time.Time
	looks               int
	evaluated           map[string]int    // "check on cluster"
	notEvaluated        map[string]string // "check on cluster": why
	failed              map[string]string // what could not be asked, and why
	raised, recorded    int
	pilot, excepted     int
	followed, prevented int
	notFollowed         int
	// The lanes of M3: the anomalies found and confirmed, the trends
	// raised, the profile tests run, and the nightly passes.
	anomalies, confirmed int
	trends, profiled     int
	passes               []string
	// The steady lane's looks, those longer than its interval (MX-43), and
	// the longest of them on one cluster.
	steady, steadyLong int
	longest            clusterLook
	// constants are the clusters with more metrics of constant series than
	// a look of the fast lane asks, and how many (MX-48).
	constants map[string]int
}

// constantsOn counts a cluster's metrics of constant series, where they
// take turns.
func (s *dayCounts) constantsOn(cluster string, metrics int) {
	if metrics <= MaxConstantMetrics {
		return
	}
	if s.constants == nil {
		s.constants = map[string]int{}
	}
	s.constants[cluster] = max(s.constants[cluster], metrics)
}

// clusterLook is one look of a lane at one cluster: when it began, and how
// long it took.
type clusterLook struct {
	cluster string
	at      time.Time
	took    time.Duration
}

// New makes the watch.
func New(o Options) *Watch {
	if o.Every <= 0 {
		o.Every = 30 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Location == nil {
		o.Location = time.UTC
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Clusters == nil {
		o.Clusters = func() []Cluster { return nil }
	}
	if o.Steady <= 0 {
		o.Steady = SteadyEvery
	}
	if o.Slow <= 0 {
		o.Slow = SlowEvery
	}
	if o.Nightly == "" {
		o.Nightly = NightlyAt
	}
	if o.Catalogue == nil {
		o.Catalogue = profiles.Catalogue
	}
	w := &Watch{o: o}
	w.counts = newCounts(o.Now())
	w.passer = w.newPasser()
	return w
}

func newCounts(at time.Time) dayCounts {
	return dayCounts{since: at.UTC(), evaluated: map[string]int{}, notEvaluated: map[string]string{}, failed: map[string]string{}}
}

// Every is how often the watch looks.
func (w *Watch) Every() time.Duration { return w.o.Every }

// Run looks every Every until ctx ends; the first look is one Every after
// the start, once the console is wired.
func (w *Watch) Run(ctx context.Context) {
	w.runLanes(ctx)
	t := time.NewTicker(w.o.Every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		w.Look(ctx)
	}
}

// Look is one look of the fast lane, on the replica that reads the
// clusters; a standby evaluates nothing and asks nothing (MX-21): the
// signatures that fire at once, the watched namespaces' constant series
// (decision 15), the firings' results and the warnings' holds.
func (w *Watch) Look(ctx context.Context) {
	if w.o.Leads != nil && !w.o.Leads() || w.o.Store == nil || w.o.Watchlist == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*max(w.o.Every, 15*time.Second))
	defer cancel()
	now := w.o.Now().UTC()
	watched, err := w.o.Watchlist.Watched(ctx)
	if err != nil {
		w.quiet.Failed(w.o.Logger, "the signatures cannot be read: nothing is evaluated until they are", err)
		return
	}
	w.quiet.Worked(w.o.Logger, "the signatures are read again")
	w.count(func(s *dayCounts) { s.looks++ })
	var states []signatures.ClusterState
	for _, c := range w.o.Clusters() {
		if ctx.Err() != nil {
			return
		}
		if !w.laneOn(ctx, LaneFast, c.ID) {
			continue
		}
		if len(watched) > 0 {
			states = append(states, w.lookAt(ctx, c, watched, now, LaneFast, w.readProfiles(c))...)
		}
		w.constantBreaks(ctx, c, watched, now)
	}
	if len(states) > 0 && w.o.Repo != nil {
		if err := w.o.Repo.SetClusterStates(ctx, states); err != nil {
			w.o.Logger.Warn("the signatures' states on the clusters cannot be kept", "err", err)
		}
	}
	w.results(ctx, now)
	w.holds(ctx, now)
}

// LaneOf is the lane a signature is evaluated on (decisions 15, 32 and
// 33): the fast lane for one that fires at once; the steady lane for one
// that fires after its condition held, and for a profile test; the slow
// lane for trend-to-limit.
func LaneOf(v signatures.Version) string {
	switch {
	case v.Detector == firetest.DetectorTrendToLimit:
		return LaneSlow
	case slices.Contains(firetest.ProfileTestDetectors, v.Detector), v.FiresAfter > 0:
		return LaneSteady
	}
	return LaneFast
}

// lookAt evaluates the signatures of a lane on one cluster, and says
// where each could be evaluated.
func (w *Watch) lookAt(ctx context.Context, c Cluster, watched []signatures.Watched, now time.Time, lane string, profiled profilesOnce) []signatures.ClusterState {
	var states []signatures.ClusterState
	mine := slices.DeleteFunc(slices.Clone(watched), func(wt signatures.Watched) bool { return LaneOf(wt.Version) != lane })
	if len(mine) == 0 {
		return nil
	}
	watched = mine
	q, scrape, err := w.querier(ctx, c.ID)
	if errors.Is(err, ErrNoSource) {
		for _, wt := range watched {
			states = append(states, signatures.ClusterState{SignatureID: wt.Signature.ID, Cluster: c.ID, State: signatures.ClusterNoSource,
				Reason: "not evaluated on this cluster: it has no metrics source", CheckedAt: now})
		}
		return states
	}
	if err != nil {
		w.failed(c.ID, "its store cannot be asked: "+err.Error())
		return nil
	}
	if scrape <= 0 {
		scrape = 30 * time.Second
	}
	window := max(4*scrape, 2*time.Minute)
	if lane != LaneFast {
		// A firing of the steady or slow lane is found again at each of its
		// looks: its hits stay one firing between them.
		window = max(window, w.laneEvery(lane))
	}
	l := &look{w: w, c: c, now: now, window: window, every: w.laneEvery(lane)}
	for _, wt := range watched {
		if ctx.Err() != nil {
			break
		}
		where := wt.Signature.Check + " on " + c.ID
		var v firetest.Verdict
		switch {
		case slices.Contains(firetest.ProfileTestDetectors, wt.Version.Detector):
			v, err = w.profileSignature(ctx, c, q, scrape, wt, now, profiled)
		case wt.Version.Detector == firetest.DetectorTargetNotScraped && w.o.TargetsGone != nil:
			v, err = w.o.TargetsGone(ctx, q, now, scrape)
		case wt.Version.Detector != firetest.DetectorTargetNotScraped && w.o.Evaluate != nil:
			v, err = w.o.Evaluate(ctx, q, SpecOf(wt), now, scrape)
		default:
			continue
		}
		if err != nil {
			w.failed(where, err.Error())
			continue
		}
		st := signatures.ClusterState{SignatureID: wt.Signature.ID, Cluster: c.ID, State: signatures.ClusterEvaluated, CheckedAt: now}
		if v.State == firetest.VerdictNoData {
			st.State, st.Reason = firstNonEmpty(v.NoData, signatures.ClusterNoSeries), v.Reason
		}
		states = append(states, st)
		w.count(func(s *dayCounts) {
			s.evaluated[where]++
			if st.State == signatures.ClusterEvaluated {
				delete(s.notEvaluated, where)
			} else {
				s.notEvaluated[where] = firstNonEmpty(st.Reason, st.State)
			}
		})
		if v.State != firetest.VerdictFired || len(v.Hits) == 0 {
			continue
		}
		if err := l.fire(ctx, wt, v.Hits); err != nil {
			w.failed(where, "its firings cannot be kept: "+err.Error())
		}
	}
	return states
}

func (w *Watch) querier(ctx context.Context, cluster string) (firetest.Querier, time.Duration, error) {
	if w.o.Querier == nil {
		return nil, 0, ErrNoSource
	}
	return w.o.Querier(ctx, cluster)
}

// SpecOf is what the firing test needs of a watched signature.
func SpecOf(wt signatures.Watched) firetest.Spec {
	v := wt.Version
	s := firetest.Spec{Check: wt.Signature.Check, Detector: v.Detector, Metric: v.Metric, Condition: v.Condition,
		AppliesKind: v.AppliesKind, AppliesNamespace: v.AppliesNamespace, AppliesSelector: v.AppliesSelector, HeldFor: v.FiresAfter}
	for _, o := range v.Outcomes {
		s.Outcomes = append(s.Outcomes, firetest.OutcomeSpec{Kind: o.Kind, Query: o.Query})
	}
	return s
}

// holdOf is how long a version's warning stays with no news: its hold,
// which the parser always fills (decision 7); 30 minutes for one that
// has none.
func holdOf(v signatures.Version) time.Duration {
	if v.Hold > 0 {
		return v.Hold
	}
	return 30 * time.Minute
}

// withinOf is how long after a firing its outcome is looked for: its
// within, else its hold.
func withinOf(v signatures.Version) time.Duration {
	if v.Within > 0 {
		return v.Within
	}
	return holdOf(v)
}

// GroupWithin is how soon after a warning's first firing another firing
// of its signature joins it (decision 6).
const GroupWithin = 2 * time.Minute

// look is one look at one cluster: its firings read once, and what it
// adds.
type look struct {
	w      *Watch
	c      Cluster
	now    time.Time
	window time.Duration
	// every is how often its lane looks: a hit found again within one
	// and a half of it is the same firing.
	every  time.Duration
	recent []Firing
	read   bool
	exc    []lessons.Exception
	excOK  bool
}

// class says which warnings a firing may join: a pilot's, a raised one's
// or one recorded during a change.
func class(f Firing) string {
	switch {
	case f.Pilot:
		return "pilot"
	case f.Raised:
		return "raised"
	}
	return "recorded"
}

// fire records what a signature's hits on the cluster add: a hit on an
// object whose warning of the signature is still active, or that a firing
// of the signature was found on at the last look, is that firing still (a
// counter's increase stays in the window for its length); on an active
// warning, one found again after a gap or still rising past the window is
// a new firing on the same object, which extends the hold (decision 7).
// Any other is a new firing,
// which joins a warning of the signature begun within two minutes on an
// object of the same workload or node, or begins one (decision 6).
func (l *look) fire(ctx context.Context, wt signatures.Watched, hits []firetest.Hit) error {
	w, sig, ver := l.w, wt.Signature, wt.Version
	if !l.read {
		since := l.now.Add(-l.window - 2*l.lookEvery() - GroupWithin)
		var err error
		if l.recent, err = w.o.Store.Recent(ctx, l.c.ID, since); err != nil {
			return err
		}
		l.read = true
	}
	if !l.excOK && w.o.Exceptions != nil {
		exc, err := w.o.Exceptions(ctx)
		if err != nil {
			// An exception unread never lets a firing it covers be raised:
			// the hits stay in the window, and the next look tries again.
			return fmt.Errorf("the exceptions cannot be read: %w", err)
		}
		l.exc = exc
	}
	l.excOK = true
	hits = w.complete(l.c.ID, hits)
	slices.SortFunc(hits, func(a, b firetest.Hit) int { return strings.Compare(objectText(a.Object), objectText(b.Object)) })
	pilot := sig.State == signatures.StatePilot
	contiguous := l.lookEvery() + l.lookEvery()/2
	var touches []Touch
	var added []Firing
	changes := map[string]string{}
	done := map[string]bool{}
	for _, h := range hits {
		obj := h.Object
		obj.Cluster = l.c.ID
		if obj.Name == "" || obj.Kind == "" || done[objectText(obj)] {
			continue
		}
		done[objectText(obj)] = true
		if !w.applies(l.c.ID, ver.AppliesSelector, obj) {
			continue
		}
		if ex := excepted(l.exc, l.c.ID, sig.Check, obj, l.now); ex != "" {
			w.count(func(s *dayCounts) { s.excepted++ })
			continue
		}
		if i := l.last(sig.ID, obj); i >= 0 {
			f := &l.recent[i]
			open := f.Raised && f.Ended == nil && f.HoldsUntil.After(l.now)
			if open || l.now.Sub(f.Seen) <= contiguous {
				t := Touch{ID: f.ID, Seen: l.now}
				// Found again after a gap, or still rising past the window:
				// a new firing on the same object, which extends the hold.
				if open && (l.now.Sub(f.Seen) > contiguous || l.now.Sub(f.Began) > l.window+l.lookEvery()/2) {
					t.HoldsUntil = l.now.Add(holdOf(ver))
					f.HoldsUntil = later(f.HoldsUntil, t.HoldsUntil)
				}
				f.Seen = l.now
				touches = append(touches, t)
				continue
			}
		}
		nf := Firing{ID: db.NewID(), Cluster: l.c.ID, SignatureID: sig.ID, VersionID: ver.ID, Check: sig.Check, Severity: ver.Severity, Object: obj,
			Value: h.Value, Pilot: pilot, Began: l.now, Seen: l.now, HoldsUntil: l.now.Add(holdOf(ver)), OutcomeDue: l.now.Add(withinOf(ver))}
		if w.o.Planned != nil {
			if ch, ok := w.o.Planned.UnderWay(ctx, obj, l.now); ok {
				nf.DuringChange, nf.ChangeKind, nf.ChangeRef = true, ch.Kind, ch.Ref
				nf.ChangeWords = firstNonEmpty(ch.Words, ChangeWords(ch.Kind, ch.On))
				changes[nf.ID] = nf.ChangeWords
			}
		}
		nf.Raised = !pilot && (!nf.DuringChange || ver.DuringChange == signatures.DuringWarn || ver.DuringChange == signatures.DuringFire)
		if !nf.Raised {
			e := l.now
			nf.Ended = &e
		}
		nf.Group = l.groupOf(nf, added)
		added = append(added, nf)
	}
	if len(touches) > 0 {
		if err := w.o.Store.Touch(ctx, touches); err != nil {
			return err
		}
	}
	if len(added) == 0 {
		return nil
	}
	// The new warnings' firings say the warning's sentence; a firing that
	// joins one already raised says its own.
	groups := map[string][]Firing{}
	for _, f := range added {
		groups[f.Group] = append(groups[f.Group], f)
	}
	for i := range added {
		f := &added[i]
		members := []Firing{*f}
		if g := groups[f.Group]; g[0].ID == f.Group {
			members = g
		}
		f.Sentence = Sentence(members, ver) + " at " + stamp(f.Began) + "."
	}
	slices.SortStableFunc(added, func(a, b Firing) int {
		ah, bh := a.ID == a.Group, b.ID == b.Group
		switch {
		case ah && !bh:
			return -1
		case !ah && bh:
			return 1
		}
		return 0
	})
	if err := w.o.Store.Add(ctx, added); err != nil {
		return err
	}
	l.recent = append(l.recent, added...)
	for _, f := range added {
		switch {
		case f.Pilot:
			w.count(func(s *dayCounts) { s.pilot++ })
		case !f.Raised:
			w.count(func(s *dayCounts) { s.recorded++ })
		}
		// A firing during a change counts for nothing: its result is given
		// at once (MX-20).
		if f.DuringChange && w.o.Repo != nil {
			if err := w.o.Repo.AddResult(ctx, signatures.FiringResult{AlertHistoryID: f.ID, VersionID: f.VersionID, Result: signatures.ResultDuringChange, At: l.now}); err != nil {
				w.o.Logger.Warn("a firing during a change cannot be given its result: the next look tries again", "firing", f.ID, "err", err)
			}
		}
	}
	for _, f := range added {
		if f.ID == f.Group && f.Raised {
			groups[f.Group][0].Number = f.Number
			w.raise(ctx, l.c, wt, groups[f.Group], changes[f.ID])
		}
	}
	return nil
}

// lookEvery is how often the look's lane looks.
func (l *look) lookEvery() time.Duration {
	if l.every > 0 {
		return l.every
	}
	return l.w.o.Every
}

// last is the newest firing of a signature on an object at this look; -1
// for none.
func (l *look) last(signature string, obj firetest.Object) int {
	at := -1
	for i, f := range l.recent {
		if f.SignatureID == signature && sameObject(f.Object, obj) && (at < 0 || f.Began.After(l.recent[at].Began)) {
			at = i
		}
	}
	return at
}

// groupOf is the warning a new firing joins: one of its signature and its
// class begun within two minutes, still active when raised, with an
// object of the same workload or node; its own when none is.
func (l *look) groupOf(nf Firing, added []Firing) string {
	all := slices.Concat(l.recent, added)
	heads := map[string]Firing{}
	for _, f := range all {
		if f.ID == f.Group {
			heads[f.ID] = f
		}
	}
	best := ""
	var bestAt time.Time
	for _, f := range all {
		h, ok := heads[f.Group]
		if !ok || f.SignatureID != nf.SignatureID || class(f) != class(nf) || l.now.Sub(h.Began) > GroupWithin || h.Raised && h.Ended != nil {
			continue
		}
		if !sameWorkload(f.Object, nf.Object) && !sameNode(f.Object, nf.Object) {
			continue
		}
		if best == "" || h.Began.Before(bestAt) {
			best, bestAt = h.ID, h.Began
		}
	}
	if best == "" {
		return nf.ID
	}
	return best
}

// excepted is the id of an active exception that covers a signature's
// firing on an object, its workload or its node (MX-25); "" for none.
func excepted(list []lessons.Exception, cluster, check string, obj firetest.Object, now time.Time) string {
	names := objectNames(obj)
	for _, e := range list {
		if !e.Active(now) || e.Cluster != cluster || !strings.EqualFold(e.Check, check) || e.Resource == "" {
			continue
		}
		res := e.Resource
		if o, err := jobs.NormalizeObject(res); err == nil {
			res = o.String()
		}
		for _, n := range names {
			if strings.EqualFold(res, n) {
				return e.ID
			}
		}
	}
	return ""
}

// complete fills in what a hit is about from the cluster's cache, where
// the cache has it (through metrics.Resolver): the pod's workload and its
// node. A node's hit is on its own node.
func (w *Watch) complete(cluster string, hits []firetest.Hit) []firetest.Hit {
	out := slices.Clone(hits)
	var src platform.Source
	if w.o.Cache != nil {
		src = w.o.Cache(cluster)
	}
	var r *metrics.Resolver
	for i := range out {
		o := &out[i].Object
		if src != nil && (o.Kind == "" || o.Kind == "Pod" && (o.Node == "" || o.WorkloadName == "")) {
			if r == nil {
				r = metrics.NewResolver(src)
			}
			res := r.Resolve(out[i].Labels, nil)
			if o.Kind == "" && res.Name != "" && res.Kind != metrics.ObjectCluster {
				o.Kind, o.Namespace, o.Name = res.Kind, res.Namespace, res.Name
			}
			if res.Found && res.Kind == "Pod" && o.Kind == "Pod" && res.Namespace == o.Namespace && res.Name == o.Name {
				if o.WorkloadName == "" && res.Workload != nil {
					o.WorkloadKind, o.WorkloadName = res.Workload.Kind, res.Workload.Name
				}
				if o.Node == "" {
					o.Node = nodeOf(src, o.Namespace, o.Name)
				}
			}
		}
		if o.Kind == "Node" && o.Node == "" {
			o.Node = o.Name
		}
	}
	return out
}

// workloadResources are the cache's names of the workloads' resources.
var workloadResources = map[string]string{"Deployment": "deployments", "StatefulSet": "statefulsets", "DaemonSet": "daemonsets",
	"ReplicaSet": "replicasets", "Job": "jobs", "CronJob": "cronjobs"}

// applies says whether a signature's label selector (applies_to) takes a
// hit's object, as the cluster's cache has it: the pod's labels, else its
// workload's; a node's labels. The store has no pod's labels
// (kube_pod_labels is not kept by every stack), so part B's test does not
// check the selector, and this does before a hit becomes a firing. An
// object the cache does not have passes, as the store found it (the
// scenarios' pods are not in the simulator's cache); so does a selector
// that cannot be read, which the signatures' parser refuses.
func (w *Watch) applies(cluster, selector string, obj firetest.Object) bool {
	if strings.TrimSpace(selector) == "" || w.o.Cache == nil {
		return true
	}
	src := w.o.Cache(cluster)
	if src == nil {
		return true
	}
	sel, err := labels.Parse(selector)
	if err != nil {
		w.o.Logger.Warn("a signature's selector cannot be read: it is not applied", "selector", selector, "err", err)
		return true
	}
	find := func(resource, namespace, name string) (metav1.Object, bool) {
		for _, o := range src.Objects(resource, namespace) {
			if m, err := meta.Accessor(o); err == nil && m.GetName() == name && m.GetNamespace() == namespace {
				return m, true
			}
		}
		return nil, false
	}
	switch obj.Kind {
	case "Node":
		n, ok := find("nodes", "", obj.Name)
		return !ok || sel.Matches(labels.Set(n.GetLabels()))
	case "Pod":
		p, ok := find("pods", obj.Namespace, obj.Name)
		if !ok {
			return true
		}
		if sel.Matches(labels.Set(p.GetLabels())) {
			return true
		}
		if r := workloadResources[obj.WorkloadKind]; r != "" && obj.WorkloadName != "" {
			if wl, ok := find(r, obj.Namespace, obj.WorkloadName); ok {
				return sel.Matches(labels.Set(wl.GetLabels()))
			}
		}
		return false
	}
	if r := workloadResources[obj.Kind]; r != "" {
		wl, ok := find(r, obj.Namespace, obj.Name)
		return !ok || sel.Matches(labels.Set(wl.GetLabels()))
	}
	return true
}

// nodeOf is the node a pod of the cache runs on; "" when not known.
func nodeOf(src platform.Source, namespace, name string) string {
	for _, obj := range src.Objects("pods", namespace) {
		if p, ok := obj.(*corev1.Pod); ok && p.Namespace == namespace && p.Name == name {
			return p.Spec.NodeName
		}
	}
	return ""
}

// raise raises a new warning: the channels are told first, then the case
// is opened or joined and the diagnosis started, as the design orders it
// ("The person is told first").
func (w *Watch) raise(ctx context.Context, c Cluster, wt signatures.Watched, members []Firing, change string) {
	head := members[0]
	sig, ver := wt.Signature, wt.Version
	sentence := Sentence(members, ver) + " at " + stamp(head.Began) + "."
	basis := Basis(ver)
	title := firstNonEmpty(ver.Title, sig.Check)
	var objects []cards.EarlyWarningObject
	var objs []firetest.Object
	for _, f := range members {
		objects = append(objects, cards.EarlyWarningObject{Kind: f.Object.Kind, Namespace: f.Object.Namespace, Name: f.Object.Name, Node: f.Object.Node})
		objs = append(objs, f.Object)
	}
	told := "told nobody: no channel is switched on for early warnings"
	if w.o.Notifier != nil {
		msg := cards.EarlyWarningMessage{Cluster: c.ID, ClusterName: c.Name, Number: NumberText(head.Number), Check: sig.Check, Title: title, Severity: ver.Severity, Sentence: sentence,
			Basis: basis, Checks: slices.Clone(ver.Checks), Objects: objects, Change: change, Began: head.Began, Path: Path(head.ID)}
		list := w.o.Notifier.EarlyWarning(ctx, msg, slices.Clone(ver.Channels))
		if len(list) > 0 {
			if err := w.o.Store.AddDeliveries(ctx, head.ID, list); err != nil {
				w.o.Logger.Warn("what an early warning told cannot be kept", "warning", head.ID, "err", err)
			}
			ok := 0
			for _, d := range list {
				if d.Error == "" {
					ok++
				}
			}
			told = fmt.Sprintf("told %d of %d %s", ok, len(list), plural(len(list), "channel", "channels"))
		}
	}
	caseKey := ""
	if w.o.Cases != nil {
		id, _, joined, err := w.o.Cases.OpenForEarlyWarning(ctx, casework.EarlyWarningInput{Cluster: c.ID, Key: EventKey(c.ID, head.ID), Number: NumberText(head.Number), Check: sig.Check,
			Title: title, Severity: ver.Severity, Sentence: sentence, Basis: basis, Checks: slices.Clone(ver.Checks), Objects: objs,
			KnownIssue: ver.KnownIssue, Began: head.Began})
		if err != nil {
			w.o.Logger.Warn("an early warning could not open its case", "cluster", c.ID, "warning", head.ID, "err", err)
		} else {
			caseKey = id
			if err := w.o.Store.SetCase(ctx, head.ID, id); err != nil {
				w.o.Logger.Warn("an early warning's case cannot be kept", "warning", head.ID, "case", id, "err", err)
			}
			if joined {
				told += "; joined " + id
			} else {
				told += "; opened " + id
			}
			// The case keeps a snapshot of what fired (MX-28, decision 25).
			w.snapshot(ctx, c.ID, id, warningCharts(c.ID, ver, members, head.Began, w.o.Now().UTC()))
		}
	}
	if w.o.Diagnose != nil {
		sev := jobs.SeverityWarning
		if ver.Severity == "error" {
			sev = jobs.SeverityError
		}
		key := EventKey(c.ID, head.ID)
		w.o.Diagnose(jobs.Event{Kind: jobs.EventAlert, Cluster: c.ID, Key: key, Ref: key, Severity: sev,
			Label: fmt.Sprintf("Early warning %s on %s at %s", title, objectsWord(members), stamp(head.Began)),
			Data: jobs.Alert{Cluster: c.ID, Key: Key(head.ID), Kind: signatures.AlertKind, ObjectKind: head.Object.Kind, Severity: sev,
				Name: head.Object.Name, Namespace: head.Object.Namespace, Node: head.Object.Node, Status: "Early warning", Reason: sig.Check,
				Message: sentence + " " + basis, Began: head.Began}})
	}
	w.count(func(s *dayCounts) { s.raised++ })
	if w.o.Audit != nil {
		w.o.Audit.Record(audit.Event{Action: ActionRaise, Who: Who, Cluster: c.ID, Target: sig.Check, Outcome: audit.OutcomeOK,
			Detail: fmt.Sprintf("early warning %s raised by Lestrade (no AI): %s %s%s", head.ID, sentence, told, prefixedText("; case ", caseKey))})
	}
}

func prefixedText(p, s string) string {
	if s == "" {
		return ""
	}
	return p + s
}

// objectsWord names a warning's objects: the one, or how many.
func objectsWord(members []Firing) string {
	if len(members) == 1 {
		return objectText(members[0].Object)
	}
	return fmt.Sprintf("%d objects", len(members))
}

// results gives each firing whose outcome was seen, or whose time for it
// has passed, its result (MX-20): followed when the outcome was seen on
// the object in time; else prevented when someone acted on the object or
// its node in that time; else did not follow. A warning whose outcome is
// seen ends at once (MX-22).
func (w *Watch) results(ctx context.Context, now time.Time) {
	if w.o.Repo == nil {
		return
	}
	pending, err := w.o.Store.Pending(ctx)
	if err != nil {
		w.resultQuiet.Failed(w.o.Logger, "the firings that wait for their result cannot be read", err)
		return
	}
	w.resultQuiet.Worked(w.o.Logger, "the firings that wait for their result are read again")
	for _, p := range pending {
		if ctx.Err() != nil {
			return
		}
		r := signatures.FiringResult{AlertHistoryID: p.ID, VersionID: p.VersionID, At: now}
		switch {
		case p.DuringChange:
			r.Result = signatures.ResultDuringChange
		default:
			to := now
			if p.OutcomeDue.Before(to) {
				to = p.OutcomeDue
			}
			if w.o.Outcomes != nil && len(p.Outcomes) > 0 {
				seen, ok, err := w.o.Outcomes.Seen(ctx, p.Cluster, p.Object, p.Outcomes, p.Began, to)
				if err != nil {
					w.o.Logger.Debug("an outcome cannot be looked for: the next look tries again", "firing", p.ID, "err", err)
					continue
				}
				if ok {
					r.Result, r.OutcomeSeenKind, r.OutcomeSeenAt = signatures.ResultFollowed, seen.Kind, seen.At
					if p.Raised && p.Ended == nil {
						at := seen.At
						if at.IsZero() || at.After(now) {
							at = now
						}
						if _, err := w.o.Store.End(ctx, p.Group, later(at, p.Began), EndedOutcome); err != nil {
							w.o.Logger.Warn("a warning whose outcome was seen cannot be ended", "warning", p.Group, "err", err)
						}
					}
					break
				}
			}
			if now.Before(p.OutcomeDue) {
				continue
			}
			if w.o.Planned != nil {
				acted, err := w.o.Planned.ActedOn(ctx, p.Object, p.Began, p.OutcomeDue)
				if err != nil {
					w.o.Logger.Debug("what was done on an object cannot be read: the next look tries again", "firing", p.ID, "err", err)
					continue
				}
				if len(acted) > 0 {
					r.Result, r.ActedRef = signatures.ResultPrevented, firstNonEmpty(acted[0].Ref, acted[0].Kind)
					break
				}
			}
			r.Result = signatures.ResultNotFollowed
		}
		if err := w.o.Repo.AddResult(ctx, r); err != nil {
			w.o.Logger.Warn("a firing cannot be given its result: the next look tries again", "firing", p.ID, "err", err)
			continue
		}
		w.count(func(s *dayCounts) {
			switch r.Result {
			case signatures.ResultFollowed:
				s.followed++
			case signatures.ResultPrevented:
				s.prevented++
			case signatures.ResultNotFollowed:
				s.notFollowed++
			}
		})
	}
}

// holds ends each warning whose hold has passed with no news, at the end
// of its hold (MX-22).
func (w *Watch) holds(ctx context.Context, now time.Time) {
	open, err := w.o.Store.Open(ctx)
	if err != nil {
		w.resultQuiet.Failed(w.o.Logger, "the warnings still active cannot be read", err)
		return
	}
	hold := map[string]time.Time{}
	for _, f := range open {
		hold[f.Group] = later(hold[f.Group], f.HoldsUntil)
	}
	for group, until := range hold {
		if until.After(now) {
			continue
		}
		if _, err := w.o.Store.End(ctx, group, until, EndedHold); err != nil {
			w.o.Logger.Warn("a warning whose hold passed cannot be ended", "warning", group, "err", err)
		}
	}
}

func (w *Watch) count(f func(s *dayCounts)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f(&w.counts)
}

func (w *Watch) failed(where, why string) {
	w.o.Logger.Warn("Lestrade could not evaluate", "where", where, "why", why)
	w.count(func(s *dayCounts) { s.failed[where] = why })
}

// thresholds are the detection's figures as they are now; the built-in
// ones when they cannot be read.
func (w *Watch) thresholds(ctx context.Context) stats.Thresholds {
	if w.o.Thresholds == nil {
		return stats.DefaultThresholds()
	}
	t, err := w.o.Thresholds(ctx)
	if err != nil {
		w.o.Logger.Warn("the detection's thresholds cannot be read: the built-in ones are used", "err", err)
		return stats.DefaultThresholds()
	}
	return t
}
