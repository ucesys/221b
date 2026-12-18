package timeline

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/clusteralerts"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/watson"
)

// The limits of a timeline (decision 28).
const (
	// MaxWindow is the longest window.
	MaxWindow = 7 * 24 * time.Hour
	// MaxLines is the most lines; what is beyond is counted in Cut.
	MaxLines = 200
	// MaxMoments is the most metric moments RankChanges gives.
	MaxMoments = 5
	// Doubles is the ratio from which a moment reads "doubles" (and
	// 1/Doubles "halves").
	Doubles = 1.8
	// floorWindow is a floor's window with no cycle known (decision 5).
	floorWindow = 30 * time.Minute
	// maxActs is how many of the changes made through the console a whole
	// cluster's timeline takes, the earliest first, as its lines are kept.
	maxActs = MaxLines
	// maxNamed is how many of a change's objects its line names.
	maxNamed = 2
	// maxAppHistograms is how many of an object's application histograms
	// are looked at for metric moments.
	maxAppHistograms = 5
)

// CutNoStore is what Cut says of a Viewer with no Querier.
const CutNoStore = "the cluster's store: it cannot be asked"

// The errors of Build.
var (
	// ErrWindow is a window that is not one: its end before its start, or
	// longer than MaxWindow.
	ErrWindow = errors.New("a timeline's window ends after it starts and is at most 7 days long")
	// ErrShow is a Show that is none of Shows.
	ErrShow = errors.New("show is everything, changes, kubernetes, alerts or anomalies")
	// ErrNotYours is an object the viewer may not see.
	ErrNotYours = errors.New("you may not see this object")
)

// Options are where a timeline's lines come from. Each may be nil: its
// lines are then not there, and the answer's Cut says so for the store's
// and the statistics'.
type Options struct {
	// Cache is a cluster's cache: its release Secrets (Helm's revisions),
	// pods and their owners, and nodes' addresses.
	Cache func(cluster string) (platform.Source, bool)
	// Planned is what the console did to an object (Watson's commands,
	// approved changes, script runs, fixes: planned.Detector.ActedOn).
	Planned planned.Detector
	// Acted is what the console did to a whole cluster, for a timeline of
	// no object (planned.Tracker.Acted).
	Acted func(ctx context.Context, cluster string, from, to time.Time) ([]planned.Act, error)
	// Active are the history's alerts that were active at a moment
	// (alerthistory.Repo.Active), and HistorySince from when on the history
	// says all of them (its Since), for what was already wrong when a
	// window starts.
	Active       func(ctx context.Context, clusters []string, at time.Time) ([]alerthistory.Alert, error)
	HistorySince func(ctx context.Context) (*time.Time, error)
	// History is the history of alerts: those that began in a window
	// (alerthistory.Repo.Between).
	History func(ctx context.Context, cluster string, from, to time.Time) ([]alerthistory.Alert, error)
	// Warnings are Lestrade's early warnings (lestrade.Store.Warnings).
	Warnings func(ctx context.Context, q lestrade.Query) ([]lestrade.Warning, error)
	// Anomalies are Lestrade's anomalies and trends (part B's store).
	Anomalies lestrade.AnomalyStore
	// Cases are the cases open on objects in a window, as spans from when
	// each was opened, its key the span's Ref (part E's
	// ObservationCases.Spans).
	Cases func(ctx context.Context, cluster string, objs []firetest.Object, from, to time.Time) ([]stats.Span, error)
	// Profiles give a finding's cycle, for its floors (part B's Reader).
	Profiles profiles.Reader
	// RankChanges ranks what moved in a window against the hours before
	// (part A's stats.RankChanges).
	RankChanges stats.RankChangesFunc
	// Store says how a cluster's store is read: how often it scrapes, and
	// its cluster label on a shared store; nil is 30 s and its own.
	Store func(ctx context.Context, cluster string) (scrape time.Duration, st clusteralerts.Store)
	// Reach is how far back a cluster's store reaches (part R's
	// metrics.Client.Reach, one cached snapshot); nil says nothing of it.
	Reach func(ctx context.Context, cluster string) *metrics.Reach
	// Now is the clock.
	Now    func() time.Time
	Logger *slog.Logger
}

// Service builds timelines; it implements Builder.
type Service struct{ o Options }

var _ Builder = (*Service)(nil)

// New makes a Service.
func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Service{o: o}
}

// building is one Build: what it asks, as whom, and what it found.
type building struct {
	s      *Service
	v      Viewer
	req    Request
	scrape time.Duration
	st     clusteralerts.Store
	cache  platform.Source
	res    *metrics.Resolver
	mu     sync.Mutex
	events []Event
	cut    []string
	// findings are the window's anomalies and trends with an onset, by
	// their IDs: the chart is the one of the first metric line (decision
	// 29), which the table's order picks, not the store's; found the
	// metric moments RankChanges gave.
	findings map[string]*lestrade.Anomaly
	found    []moment
	// already is what was already wrong when the window starts; the alerts
	// then that are and are not on this timeline are kept for its link.
	already       Already
	related, rest []string
	reach         *metrics.Reach
}

func (b *building) add(es ...Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, es...)
}

func (b *building) cutf(format string, args ...any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cut = append(b.cut, fmt.Sprintf(format, args...))
}

// Build is the timeline req asks for, as v may see it: each source read in
// turn, the console's records filtered by v.May, the store's through v's
// Querier, the lines in order (decision 28) and the chart of the earliest
// metric moment (decision 29).
func (s *Service) Build(ctx context.Context, v Viewer, req Request) (Answer, error) {
	if req.Show == "" {
		req.Show = ShowEverything
	}
	if !slices.Contains(Shows, req.Show) {
		return Answer{}, ErrShow
	}
	if !req.To.After(req.From) || req.To.Sub(req.From) > MaxWindow {
		return Answer{}, ErrWindow
	}
	req.From, req.To = req.From.UTC(), req.To.UTC()
	req.Object.Cluster = req.Cluster
	if req.Object.Kind != "" && (v.May == nil || !v.May(req.Object)) {
		return Answer{}, ErrNotYours
	}
	b := s.start(ctx, v, req)
	b.complete()
	if s.o.Reach != nil {
		b.reach = s.o.Reach(ctx, req.Cluster)
	}
	// The console's records, then the store's.
	b.helm()
	b.acted(ctx)
	b.history(ctx)
	b.activeAtStart(ctx)
	b.warnings(ctx)
	b.anomalies(ctx)
	b.cases(ctx)
	if v.Querier == nil {
		b.cutf("%s", CutNoStore)
		b.unread(SourcePrometheusAlert, CutNoStore)
	} else {
		var wg sync.WaitGroup
		for _, f := range []func(context.Context){b.restarts, b.nodeConditions, b.pastChanges, b.clusterAlerts, b.moments} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				f(ctx)
			}()
		}
		wg.Wait()
	}
	out := Answer{Request: req}
	events := b.ordered()
	for _, e := range events {
		if shows(req.Show, e.Kind) {
			out.Events = append(out.Events, e)
		}
	}
	if n := len(out.Events); n > MaxLines {
		out.Events = out.Events[:MaxLines]
		b.cutf("%d more lines in the window are not shown: a timeline shows at most %d; narrow the window", n-MaxLines, MaxLines)
	}
	for _, e := range out.Events {
		if marked(e.Kind) {
			out.Marks = append(out.Marks, e)
		}
	}
	out.Reach = b.reach
	out.Already = b.alreadyActive()
	b.charts(ctx, events, &out)
	out.Cut = b.cut
	if out.Events == nil {
		out.Events = []Event{}
	}
	if out.Marks == nil {
		out.Marks = []Event{}
	}
	return out, nil
}

// start is a building of req as v: the cluster's scrape interval and its
// store's labels, and its cache.
func (s *Service) start(ctx context.Context, v Viewer, req Request) *building {
	b := &building{s: s, v: v, req: req, scrape: 30 * time.Second}
	if s.o.Store != nil {
		if sc, st := s.o.Store(ctx, req.Cluster); sc > 0 {
			b.scrape, b.st = sc, st
		} else {
			b.st = st
		}
	}
	if s.o.Cache != nil {
		if c, ok := s.o.Cache(req.Cluster); ok && c != nil {
			b.cache = c
			b.res = metrics.NewResolver(c)
		}
	}
	return b
}

// Changes are the lines Show changes has on a whole cluster's timeline over
// a window, as v may see them, newest first: the Helm revisions, what was
// done through the console and, with a Querier, what kube-state-metrics saw
// change. It reads nothing else and draws no chart, so that the home page
// can ask it of every cluster each time it is read (MX-59). Cut says what
// could not be read, as a timeline's does.
func (s *Service) Changes(ctx context.Context, v Viewer, cluster string, from, to time.Time) ([]Event, []string, error) {
	if !to.After(from) || to.Sub(from) > MaxWindow {
		return nil, nil, ErrWindow
	}
	req := Request{Cluster: cluster, From: from.UTC(), To: to.UTC(), Show: ShowChanges}
	req.Object.Cluster = cluster
	b := s.start(ctx, v, req)
	b.helm()
	b.acted(ctx)
	if v.Querier == nil {
		b.cutf("%s", CutNoStore)
	} else {
		b.pastChanges(ctx)
	}
	var out []Event
	for _, e := range b.ordered() {
		if e.Kind == KindChange {
			out = append(out, e)
		}
	}
	slices.Reverse(out)
	return out, b.cut, nil
}

// complete fills in the requested object from the cache: a pod's node and
// workload.
func (b *building) complete() {
	o := &b.req.Object
	if o.Kind == "Pod" && b.res != nil {
		r := b.res.Resolve(map[string]string{"namespace": o.Namespace, "pod": o.Name}, nil)
		if r.Workload != nil && o.WorkloadKind == "" {
			o.WorkloadKind, o.WorkloadName = r.Workload.Kind, r.Workload.Name
		}
		if o.Node == "" {
			for _, p := range b.cache.Objects("pods", o.Namespace) {
				if pod, ok := p.(*corev1.Pod); ok && pod.Name == o.Name {
					o.Node = pod.Spec.NodeName
				}
			}
		}
	}
	if o.Kind == "Node" {
		o.Node, o.Namespace = o.Name, ""
	}
}

// may says the viewer may see a record about o.
func (b *building) may(o firetest.Object) bool {
	if b.v.May == nil {
		return false
	}
	o.Cluster = b.req.Cluster
	return b.v.May(o)
}

// --- What the console's records say ---

// helm adds the Helm revisions deployed in the window, from the cache's
// release Secrets (kube.HelmSecretType): each record says when it was
// deployed (info.last_deployed, which kube.DecodeHelmRelease reads into
// Deployed; Helm's labels say when it was made and modified, not
// deployed). A revision is on an object's timeline when the release's
// manifest names it or its workload.
func (b *building) helm() {
	if b.cache == nil {
		return
	}
	ns := ""
	if b.req.Object.Kind != "" && b.req.Object.Kind != "Node" {
		ns = b.req.Object.Namespace
	}
	for _, o := range b.cache.Objects("secrets", ns) {
		sec, ok := o.(*kube.SecretSummary)
		if !ok || sec.Type != kube.HelmSecretType || sec.Release == nil {
			continue
		}
		r := sec.Release
		at := sec.CreationTimestamp.Time
		if r.Deployed != nil {
			at = *r.Deployed
		}
		if at.Before(b.req.From) || at.After(b.req.To) || !b.releaseRelates(r) {
			continue
		}
		rel := firetest.Object{Cluster: b.req.Cluster, Kind: "HelmRelease", Namespace: r.Namespace, Name: r.Name}
		if !b.may(rel) {
			continue
		}
		verb := "deployed"
		if strings.EqualFold(r.Status, "failed") {
			verb = "failed"
		}
		text := fmt.Sprintf("Helm release %s revision %d %s", r.Name, r.Revision, verb)
		if r.Chart != "" && r.Version != "" {
			text += fmt.Sprintf(" (chart %s %s)", r.Chart, r.Version)
		}
		b.add(Event{At: at.UTC(), Kind: KindChange, Text: text, Source: SourceRecord, Link: clusterLink(b.req.Cluster, "helm/"+url.PathEscape(r.Namespace)+"/"+url.PathEscape(r.Name)), Ref: fmt.Sprintf("%s/%s#%d", r.Namespace, r.Name, r.Revision), Object: rel})
	}
}

// releaseRelates says a release is about the requested object: the
// whole cluster, or a release whose manifest names the object or its
// workload.
func (b *building) releaseRelates(r *kube.HelmRelease) bool {
	o := b.req.Object
	if o.Kind == "" {
		return true
	}
	for _, res := range r.Resources {
		ns := cmp.Or(res.Namespace, r.Namespace)
		if ns != o.Namespace {
			continue
		}
		if res.Kind == o.Kind && res.Name == o.Name {
			return true
		}
		if o.WorkloadKind != "" && res.Kind == o.WorkloadKind && res.Name == o.WorkloadName {
			return true
		}
	}
	return false
}

// mayRecord says the viewer may see the console's own record of a change
// of a kind.
func (b *building) mayRecord(kind string) bool { return b.v.MayRecord != nil && b.v.MayRecord(kind) }

// recordLink is where a change's record opens: the proposed change, the
// runs, the fix, the audit log on the command; "" where the viewer may not
// see it there.
func (b *building) recordLink(c planned.Change) string {
	if !b.mayRecord(c.Kind) {
		return ""
	}
	switch c.Kind {
	case planned.KindApprovedChange:
		return "#/aiops/inbox/proposal/" + url.PathEscape(c.Ref)
	case planned.KindAutomationRun:
		return clusterLink(b.req.Cluster, "run-history")
	case planned.KindCaseFix:
		return "#/aiops/library/fixes/" + url.PathEscape(c.Ref)
	case planned.KindWatsonCommand, planned.KindConsoleDelete:
		line := cmp.Or(c.Search, strings.TrimPrefix(c.Words, "Watson: "))
		// The log keeps the command quoted: its search finds one up to its
		// first quote or backslash, which are escaped there.
		if i := strings.IndexAny(line, `"\\`); i > 0 {
			line = strings.TrimSpace(line[:i])
		}
		q := url.Values{"action": {watson.ActionApprove}, "cluster": {b.req.Cluster}, "q": {line}}
		return "#/observability/activity/audit?" + q.Encode()
	}
	return ""
}

// acted adds what someone did to the object through the console: Watson's
// commands, approved changes, script runs, fixes.
func (b *building) acted(ctx context.Context) {
	if b.req.Object.Kind == "" {
		b.actedAcross(ctx)
		return
	}
	if !planned.Detects(b.req.Object.Kind) && b.req.Object.Kind != metrics.ObjectCluster {
		b.actedNamed(ctx)
		return
	}
	if b.s.o.Planned == nil {
		return
	}
	list, err := b.s.o.Planned.ActedOn(ctx, b.req.Object, b.req.From, b.req.To)
	if err != nil {
		b.cutf("what was done through the console: %v", err)
	}
	for _, c := range list {
		on := c.On
		if on.Kind == "" {
			on = b.req.Object
		}
		// One whose command also names what is no object of a namespace is
		// shown to whoever may see its record alone, as actedAcross does.
		if !b.may(on) || c.Others && !b.mayRecord(c.Kind) {
			continue
		}
		b.add(Event{At: c.Began.UTC(), Kind: KindChange, Text: sentence(c.Words), Source: SourceRecord, Link: b.recordLink(c), Ref: c.Ref, Object: on})
	}
}

// actedNamed adds what someone did through the console to an object the
// Detector does not follow (a ConfigMap, a Secret, a Helm release; MX-49): the records that name it, as the whole cluster's
// timeline has them. One that also names what is no object of a namespace
// is shown to whoever may see its record alone.
func (b *building) actedNamed(ctx context.Context) {
	if b.s.o.Acted == nil {
		return
	}
	o := b.req.Object
	if !b.may(o) {
		return
	}
	list, err := b.s.o.Acted(ctx, b.req.Cluster, b.req.From, b.req.To)
	if err != nil {
		b.cutf("what was done through the console: %v", err)
	}
	for _, c := range list {
		if !slices.ContainsFunc(c.Objects, func(n firetest.Object) bool {
			return n.Kind == o.Kind && n.Namespace == o.Namespace && n.Name == o.Name
		}) || c.Others && !b.mayRecord(c.Kind) {
			continue
		}
		b.add(Event{At: c.Began.UTC(), Kind: KindChange, Text: sentence(c.Words), Source: SourceRecord, Link: b.recordLink(c.Change), Ref: c.Ref, Object: o})
	}
}

// actedAcross adds what someone did through the console to anything in the
// cluster (MX-47): each change once, on those of its objects the viewer may
// see, which its line names. One on no object the console knows is shown
// to whoever may see its record where the console keeps it, and to nobody
// else; so is one that also names what is no object of a namespace (a
// namespace, a storage class, a custom kind's; MX-49).
func (b *building) actedAcross(ctx context.Context) {
	if b.s.o.Acted == nil {
		return
	}
	list, err := b.s.o.Acted(ctx, b.req.Cluster, b.req.From, b.req.To)
	if err != nil {
		b.cutf("what was done through the console: %v", err)
	}
	n, more := 0, 0
	for _, c := range list {
		var on firetest.Object
		var names []string
		for _, o := range c.Objects {
			if !b.may(o) {
				continue
			}
			if len(names) == 0 {
				on = o
			}
			names = append(names, namedObject(o))
		}
		switch {
		case len(names) > 0 && !c.Others:
		case len(c.Objects) > 0 && !c.Others, !b.mayRecord(c.Kind):
			continue
		case len(names) == 0 && c.Named != "":
			names = []string{c.Named}
		}
		if n++; n > maxActs {
			more++
			continue
		}
		text := sentence(c.Words)
		// Watson's command and a run's line name their object themselves.
		if len(names) > 0 && (c.Kind == planned.KindApprovedChange || c.Kind == planned.KindCaseFix) {
			text += ", on " + andMore(names)
		}
		b.add(Event{At: c.Began.UTC(), Kind: KindChange, Text: text, Source: SourceRecord, Link: b.recordLink(c.Change), Ref: c.Ref, Object: on})
	}
	if more > 0 {
		b.cutf("%d more changes made through the console in the window are not shown: a timeline takes the first %d; narrow the window", more, maxActs)
	}
}

// unread keeps that a source of alerts could not say what was active when
// the window starts.
func (b *building) unread(source, why string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.already.Unread = append(b.already.Unread, Unread{Source: source, Why: why})
}

// activeThen keeps an alert that was active when the window starts, by the
// words the search of Observability › Alerts looks in: one on this
// timeline is counted.
func (b *building) activeThen(related bool, words ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := strings.ToLower(strings.Join(words, " "))
	if !related {
		b.rest = append(b.rest, text)
		return
	}
	b.already.Count++
	b.related = append(b.related, text)
}

// activeAtStart counts the history's alerts that were active when the
// window starts: history's own lines are of those that began after.
func (b *building) activeAtStart(ctx context.Context) {
	if b.s.o.Active == nil {
		b.unread(SourceObservabilityAlert, "this console keeps no history of alerts")
		return
	}
	if b.s.o.HistorySince != nil {
		since, err := b.s.o.HistorySince(ctx)
		if err != nil {
			b.unread(SourceObservabilityAlert, err.Error())
			return
		}
		if since != nil && b.req.From.Before(*since) {
			b.unread(SourceObservabilityAlert, "the history of alerts goes back to "+since.UTC().Format(time.RFC3339))
			return
		}
	}
	list, err := b.s.o.Active(ctx, []string{b.req.Cluster}, b.req.From)
	if err != nil {
		b.unread(SourceObservabilityAlert, err.Error())
		return
	}
	for _, a := range list {
		o := b.withWorkload(firetest.Object{Cluster: a.Cluster, Kind: a.ObjectKind, Namespace: a.Namespace, Name: a.Name})
		if b.may(o) {
			b.activeThen(b.relates(o), SourceObservabilityAlert, a.Cluster, a.Namespace, a.Name, a.Reason, a.Message)
		}
	}
}

// alreadyActive is what was already wrong when the window starts, with the
// page of Alerts that lists it; nil for nothing.
func (b *building) alreadyActive() *Already {
	a := b.already
	if a.Count == 0 && len(a.Unread) == 0 {
		return nil
	}
	slices.SortFunc(a.Unread, func(x, y Unread) int { return cmp.Compare(x.Source, y.Source) })
	if a.Count > 0 {
		q := url.Values{"cluster": {b.req.Cluster}, "asOf": {b.req.From.Format(time.RFC3339)}}
		// The page has no filter by object: its search is one where it
		// shows these alerts and no other of the moment.
		name := strings.ToLower(b.req.Object.Name)
		if name != "" && !slices.ContainsFunc(b.related, func(s string) bool { return !strings.Contains(s, name) }) &&
			!slices.ContainsFunc(b.rest, func(s string) bool { return strings.Contains(s, name) }) {
			q.Set("q", b.req.Object.Name)
		}
		a.Link = "#/observability/alerts?" + q.Encode()
	}
	return &a
}

// history adds the alerts of the history that began in the window.
func (b *building) history(ctx context.Context) {
	if b.s.o.History == nil {
		return
	}
	list, err := b.s.o.History(ctx, b.req.Cluster, b.req.From, b.req.To)
	if err != nil {
		b.cutf("the history of alerts: %v", err)
		return
	}
	for _, a := range list {
		o := b.withWorkload(firetest.Object{Cluster: a.Cluster, Kind: a.ObjectKind, Namespace: a.Namespace, Name: a.Name})
		if !b.relates(o) || !b.may(o) {
			continue
		}
		text := "Alert: " + a.Name
		if why := cmp.Or(a.Reason, a.Severity); why != "" {
			text += ", " + why
		}
		q := url.Values{"cluster": {a.Cluster}, "asOf": {a.Began.UTC().Format(time.RFC3339)}, "open": {a.Cluster + "/" + a.Key()}}
		b.add(Event{At: a.Began.UTC(), Kind: KindAlert, Text: text, Source: SourceObservabilityAlert, Link: "#/observability/alerts?" + q.Encode(), Ref: a.ID, Object: o})
	}
}

// warnings adds the early warnings raised in the window, a day at a time,
// as Lestrade's store answers a moment and the day before it.
func (b *building) warnings(ctx context.Context) {
	if b.s.o.Warnings == nil {
		return
	}
	seen := map[string]bool{}
	for at := b.req.To; ; at = at.Add(-lestrade.Within) {
		list, err := b.s.o.Warnings(ctx, lestrade.Query{Clusters: []string{b.req.Cluster}, At: at, Ended: true})
		if err != nil {
			b.cutf("the early warnings: %v", err)
			return
		}
		for _, w := range list {
			h := w.Head()
			if seen[h.ID] || h.Began.Before(b.req.From) || h.Began.After(b.req.To) {
				continue
			}
			seen[h.ID] = true
			var on *firetest.Object
			for _, f := range w.Firings {
				o := b.withWorkload(f.Object)
				if b.relates(o) && b.may(o) {
					on = &o
					break
				}
			}
			if on == nil {
				continue
			}
			text := named("Early warning", h.Number) + ": " + cmp.Or(h.Sentence, w.Version.Title, h.Check)
			b.add(Event{At: h.Began.UTC(), Kind: KindEarlyWarning, Text: strings.TrimSuffix(text, "."), Source: SourceObservability, Link: lestrade.Path(h.ID), Ref: h.ID, Object: *on})
		}
		if !at.After(b.req.From) {
			return
		}
	}
}

// anomalies adds the anomalies and the trends raised in the window; a
// trend gives two lines, its onset and its raising (decision 27).
func (b *building) anomalies(ctx context.Context) {
	if b.s.o.Anomalies == nil {
		return
	}
	var objs []firetest.Object
	if b.req.Object.Kind != "" {
		objs = []firetest.Object{b.req.Object}
	}
	list, err := b.s.o.Anomalies.Between(ctx, b.req.Cluster, objs, b.req.From, b.req.To)
	if err != nil {
		b.cutf("the anomalies and trends: %v", err)
		return
	}
	for i := range list {
		a := list[i]
		o := b.withWorkload(a.Object)
		o.Cluster = b.req.Cluster
		if !b.relates(o) || !b.may(o) {
			continue
		}
		link := "#/observability/timeline/" + url.PathEscape(a.ID)
		f := a.Finding
		if !f.Onset.IsZero() && !f.Onset.Before(b.req.From) && !f.Onset.After(b.req.To) && (a.Kind == lestrade.AlertKindTrend || f.Kind != "") {
			b.add(Event{At: f.Onset.UTC(), Kind: KindMetric, Text: onsetText(f, o), Source: SourcePrometheus, Link: link, Ref: a.ID, Object: o})
		}
		if !a.Began.Before(b.req.From) && !a.Began.After(b.req.To) {
			kind, text := KindAnomaly, named("Anomaly", a.Number)+": "+strings.TrimSuffix(cmp.Or(a.Sentence, f.Detail, a.Check), ".")
			if a.Kind == lestrade.AlertKindTrend {
				kind, text = KindTrend, trendText(a)
			}
			b.add(Event{At: a.Began.UTC(), Kind: kind, Text: text, Source: SourceObservability, Link: link, Ref: a.ID, Object: o})
		}
		if !f.Onset.IsZero() {
			if b.findings == nil {
				b.findings = map[string]*lestrade.Anomaly{}
			}
			b.findings[a.ID] = &list[i]
		}
	}
}

// cases adds the cases opened on the object in the window.
func (b *building) cases(ctx context.Context) {
	if b.s.o.Cases == nil || b.req.Object.Kind == "" {
		return
	}
	spans, err := b.s.o.Cases(ctx, b.req.Cluster, []firetest.Object{b.req.Object}, b.req.From, b.req.To)
	if err != nil {
		b.cutf("the cases: %v", err)
		return
	}
	for _, sp := range spans {
		if sp.From.Before(b.req.From) || sp.From.After(b.req.To) || sp.Ref == "" {
			continue
		}
		key := sp.Ref
		if !strings.HasPrefix(strings.ToUpper(key), "C-") {
			key = "C-" + key
		}
		b.add(Event{At: sp.From.UTC(), Kind: KindCase, Text: "Case " + key + " opened", Source: SourceRecord, Link: "#/aiops/inbox/case/" + url.PathEscape(strings.TrimPrefix(strings.TrimPrefix(key, "C-"), "c-")), Ref: key, Object: b.req.Object})
	}
}

// --- What the store says ---

// step is the step of a range over the window: the scrape interval, or
// coarser so that a series has at most 11,000 points.
func (b *building) step() time.Duration {
	step := b.scrape
	if n := b.req.To.Sub(b.req.From) / step; n >= firetest.MaxPoints {
		step = (b.req.To.Sub(b.req.From)/time.Duration(firetest.MaxPoints-1) + time.Second - 1).Truncate(time.Second)
	}
	return step
}

// podSelector is the selector of the requested object's pods in
// kube-state-metrics' series: "" for the whole cluster; ok false when the
// object has no pods.
func (b *building) podSelector() (string, bool) {
	o := b.req.Object
	switch o.Kind {
	case "":
		return "", true
	case "Pod":
		return fmt.Sprintf(`namespace=%q, pod=%q`, o.Namespace, o.Name), true
	case "StatefulSet", "Deployment", "DaemonSet", "ReplicaSet", "Job", "CronJob":
		re, ok := podPattern(o.Kind, o.Name)
		if !ok {
			return "", false
		}
		for _, p := range b.cachePods() {
			if !regexp.MustCompile("^(?:" + re + ")$").MatchString(p) {
				re += "|" + regexp.QuoteMeta(p)
			}
		}
		return fmt.Sprintf(`namespace=%q, pod=~%q`, o.Namespace, re), true
	}
	return "", false
}

// cachePods are the requested workload's pods the cache has, by name.
func (b *building) cachePods() []string {
	o := b.req.Object
	if b.res == nil || b.cache == nil {
		return nil
	}
	var out []string
	for _, p := range b.cache.Objects("pods", o.Namespace) {
		pod, ok := p.(*corev1.Pod)
		if !ok {
			continue
		}
		r := b.res.Resolve(map[string]string{"namespace": o.Namespace, "pod": pod.Name}, nil)
		if r.Workload != nil && r.Workload.Kind == o.Kind && r.Workload.Name == o.Name {
			out = append(out, pod.Name)
		}
	}
	sort.Strings(out)
	return out
}

// restarts adds the restarts of the object's containers in the window,
// each with the reason its container last stopped (kube-state-metrics'
// kube_pod_container_status_restarts_total and …_last_terminated_reason),
// known to within a step.
func (b *building) restarts(ctx context.Context) {
	sel, ok := b.podSelector()
	if b.req.Object.Kind == "Node" {
		sel, ok = "", true
	}
	if !ok {
		return
	}
	step := b.step()
	r := metrics.Range{Start: b.req.From, End: b.req.To, Step: step}
	restartsQ := fmt.Sprintf(`max by (namespace, pod, container) (kube_pod_container_status_restarts_total{%s})`, sel)
	reasonQ := fmt.Sprintf(`max by (namespace, pod, container, reason) (kube_pod_container_status_last_terminated_reason{%s})`, sel)
	if b.req.Object.Kind == "Node" {
		on := fmt.Sprintf(` * on (namespace, pod) group_left () max by (namespace, pod) (kube_pod_info{node=%q})`, b.req.Object.Name)
		restartsQ, reasonQ = restartsQ+on, reasonQ+on
	}
	res, err := b.v.Querier.QueryRange(ctx, restartsQ, r)
	if err != nil {
		b.cutf("the restarts in kube-state-metrics: %v", err)
		return
	}
	reasons, err := b.v.Querier.QueryRange(ctx, reasonQ, r)
	if err != nil {
		b.cutf("why containers stopped, in kube-state-metrics: %v", err)
	}
	for _, s := range res.Series {
		ns, pod, ctr := s.Labels["namespace"], s.Labels["pod"], s.Labels["container"]
		for i := 1; i < len(s.Points); i++ {
			n := s.Points[i].V - s.Points[i-1].V
			if n <= 0 || s.Points[i].T.Sub(s.Points[i-1].T) > 3*step {
				continue
			}
			at := s.Points[i].T
			text := pod + " restarted"
			if n > 1 {
				text = fmt.Sprintf("%s restarted %d times", pod, int(n))
			}
			if why := reasonAt(reasons.Series, ns, pod, ctr, at, step); why != "" {
				text += ", reason " + why
			}
			o := b.withWorkload(firetest.Object{Cluster: b.req.Cluster, Kind: "Pod", Namespace: ns, Name: pod})
			q := url.Values{"peek": {"pod:" + ns + "/" + pod}}
			b.add(Event{At: at, About: true, Kind: KindKubernetes, Text: text, Source: SourceKubeStateMetrics, Link: clusterLink(b.req.Cluster, "pods?"+q.Encode()), Object: o})
		}
	}
}

// reasonAt is the reason a container last stopped, as kube-state-metrics
// gives it at a restart or within two steps after.
func reasonAt(series []metrics.Series, ns, pod, ctr string, at time.Time, step time.Duration) string {
	best, bestAt := "", time.Time{}
	for _, s := range series {
		l := s.Labels
		if l["namespace"] != ns || l["pod"] != pod || l["container"] != ctr || l["reason"] == "" {
			continue
		}
		for _, p := range s.Points {
			if p.V > 0 && !p.T.Before(at.Add(-step)) && !p.T.After(at.Add(2*step)) {
				if best == "" || p.T.Before(bestAt) {
					best, bestAt = l["reason"], p.T
				}
				break
			}
		}
	}
	return best
}

// nodeConditions adds when a node of the object went not ready or under
// pressure: the requested node, a pod's, or those the workload's pods ran
// on in the window.
func (b *building) nodeConditions(ctx context.Context) {
	var nodes []string
	switch o := b.req.Object; {
	case o.Kind == "Node":
		nodes = []string{o.Name}
	case o.Kind == "Pod" && o.Node != "":
		nodes = []string{o.Node}
	case o.Kind == "":
	default:
		sel, ok := b.podSelector()
		if !ok {
			return
		}
		res, err := b.v.Querier.Query(ctx, fmt.Sprintf(`max by (node) (max_over_time(kube_pod_info{%s}[%s]))`, sel, promDuration(b.req.To.Sub(b.req.From))), b.req.To)
		if err != nil {
			b.cutf("the nodes the pods ran on: %v", err)
			return
		}
		for _, s := range res.Series {
			if n := s.Labels["node"]; n != "" {
				nodes = append(nodes, n)
			}
		}
		if len(nodes) == 0 {
			return
		}
	}
	sel := ""
	if len(nodes) > 0 {
		quoted := make([]string, len(nodes))
		for i, n := range nodes {
			quoted[i] = regexp.QuoteMeta(n)
		}
		sel = fmt.Sprintf(`node=~%q, `, strings.Join(quoted, "|"))
	}
	q := fmt.Sprintf(`max by (node, condition) (kube_node_status_condition{%scondition="Ready", status=~"false|unknown"} == 1) or max by (node, condition) (kube_node_status_condition{%scondition=~"MemoryPressure|DiskPressure|PIDPressure|NetworkUnavailable", status="true"} == 1)`, sel, sel)
	step := b.step()
	res, err := b.v.Querier.QueryRange(ctx, q, metrics.Range{Start: b.req.From, End: b.req.To, Step: step})
	if err != nil {
		b.cutf("the nodes' conditions in kube-state-metrics: %v", err)
		return
	}
	for _, s := range res.Series {
		node, cond := s.Labels["node"], s.Labels["condition"]
		what := "not ready"
		if cond != "Ready" {
			what = cond
		}
		o := firetest.Object{Cluster: b.req.Cluster, Kind: "Node", Name: node, Node: node}
		for i, p := range s.Points {
			if i > 0 && p.T.Sub(s.Points[i-1].T) <= step {
				continue
			}
			if i == 0 && p.T.Sub(b.req.From) < step {
				continue // under way when the window began
			}
			q := url.Values{"peek": {"node:" + node}}
			b.add(Event{At: p.T, About: true, Kind: KindKubernetes, Text: "Node " + node + " " + what, Source: SourceKubeStateMetrics, Link: clusterLink(b.req.Cluster, "nodes?"+q.Encode()), Object: o})
		}
	}
}

// pastChanges adds the rollouts and replica changes, the pods deleted and
// the nodes cordoned that kube-state-metrics shows (firetest.PastChanges).
func (b *building) pastChanges(ctx context.Context) {
	list, err := firetest.PastChanges(ctx, b.v.Querier, b.req.From, b.req.To, b.step())
	if err != nil {
		b.cutf("the changes in kube-state-metrics: %v", err)
		return
	}
	for _, c := range list {
		if c.From.Sub(b.req.From) < b.step() {
			continue // under way when the window began
		}
		o := firetest.Object{Cluster: b.req.Cluster, Kind: c.Kind, Namespace: c.Namespace, Name: c.Name}
		if c.Kind == "Node" {
			o.Node = c.Name
		}
		o = b.withWorkload(o)
		if !b.relates(o) {
			continue
		}
		var text string
		switch c.Kind {
		case "Pod":
			text = c.Name + " deleted"
		case "Node":
			text = "Node " + c.Name + " cordoned"
		default:
			text = c.Kind + " " + c.Name + " rolling out or changing its replicas"
		}
		b.add(Event{At: c.From, About: true, Kind: KindChange, Text: text, Source: SourceKubeStateMetrics, Object: o})
	}
}

// clusterAlerts adds when each of the alerts of the cluster's Prometheus
// began firing, from ALERTS (clusteralerts.Firings), and counts those that
// fired already when the window starts.
func (b *building) clusterAlerts(ctx context.Context) {
	var resolve clusteralerts.Resolve
	if b.res != nil {
		resolve = func(l map[string]string) metrics.Object { return b.res.Resolve(l, nil) }
	}
	list, _, err := clusteralerts.Firings(ctx, b.v.Querier, b.req.Cluster, b.req.From, b.req.To, b.step(), b.st, resolve)
	if err != nil {
		b.cutf("Prometheus' alerts: %v", err)
		b.unread(SourcePrometheusAlert, err.Error())
		return
	}
	early := b.reach != nil && !b.reach.From.IsZero() && b.req.From.Before(b.reach.From)
	if early {
		b.unread(SourcePrometheusAlert, "the cluster's store holds data from "+b.reach.From.UTC().Format(time.RFC3339)+" on")
	}
	for _, f := range list {
		o := b.withWorkload(f.Object)
		related := b.relates(o)
		if !f.Began {
			// It fired at the window's first moment.
			if !early {
				words := []string{SourcePrometheusAlert, b.req.Cluster, o.Namespace, o.Name, f.Name}
				for _, v := range f.Labels {
					words = append(words, v)
				}
				b.activeThen(related, words...)
			}
			continue
		}
		if !related {
			continue
		}
		q := url.Values{"cluster": {b.req.Cluster}, "asOf": {f.From.UTC().Format(time.RFC3339)}, "open": {b.req.Cluster + "/" + f.Key}}
		b.add(Event{At: f.From, About: true, Kind: KindClusterAlert, Text: fmt.Sprintf("Prometheus alert %s firing on %s", f.Name, objectWords(o)), Source: SourcePrometheusAlert, Link: "#/observability/alerts?" + q.Encode(), Ref: f.Key, Object: o})
	}
}

// withWorkload completes a pod's workload from the cache, or from the
// requested workload's pattern of names.
func (b *building) withWorkload(o firetest.Object) firetest.Object {
	if o.Kind != "Pod" || o.WorkloadKind != "" {
		return o
	}
	if b.res != nil {
		r := b.res.Resolve(map[string]string{"namespace": o.Namespace, "pod": o.Name}, nil)
		if r.Workload != nil {
			o.WorkloadKind, o.WorkloadName = r.Workload.Kind, r.Workload.Name
			return o
		}
	}
	if w := b.req.Object; w.Namespace == o.Namespace && w.Kind != "Pod" && w.Kind != "" {
		if re, ok := podPattern(w.Kind, w.Name); ok && regexp.MustCompile("^(?:"+re+")$").MatchString(o.Name) {
			o.WorkloadKind, o.WorkloadName = w.Kind, w.Name
		}
	}
	return o
}

// relates says a line about o belongs on the requested object's timeline:
// the whole cluster's takes everything; an object's takes itself, its
// pods, its workload and its node.
func (b *building) relates(o firetest.Object) bool {
	r := b.req.Object
	switch {
	case r.Kind == "":
		return true
	case r.Kind == "Node":
		return (o.Kind == "Node" && o.Name == r.Name) || (o.Node != "" && o.Node == r.Name)
	case r.Kind == "Pod":
		if o.Kind == "Pod" {
			return o.Namespace == r.Namespace && o.Name == r.Name
		}
		if o.Kind == "Node" {
			return r.Node != "" && o.Name == r.Node
		}
		return r.WorkloadKind != "" && o.Kind == r.WorkloadKind && o.Namespace == r.Namespace && o.Name == r.WorkloadName
	}
	if o.Namespace != r.Namespace && o.Kind != "Node" {
		return false
	}
	switch {
	case o.Kind == r.Kind && o.Name == r.Name:
		return true
	case o.Kind == "Pod":
		return o.WorkloadKind == r.Kind && o.WorkloadName == r.Name
	}
	return false
}

// podPattern is the regular expression a workload's pods' names match, as
// its kind names them.
func podPattern(kind, name string) (string, bool) {
	n := regexp.QuoteMeta(name)
	const gen = `[bcdfghjklmnpqrstvwxz2456789]`
	switch kind {
	case "StatefulSet":
		return n + `-[0-9]+`, true
	case "Deployment":
		return n + `-` + gen + `{1,10}-` + gen + `{5}`, true
	case "ReplicaSet", "DaemonSet":
		return n + `-` + gen + `{5}`, true
	case "Job":
		return n + `(-[0-9]+)?-` + gen + `{5}`, true
	case "CronJob":
		return n + `-[0-9]+(-[0-9]+)?-` + gen + `{5}`, true
	}
	return "", false
}

// --- Order and choice ---

// kindRank orders the lines of one minute, cause before effect (decision
// 28).
var kindRank = map[string]int{KindChange: 0, KindKubernetes: 1, KindMetric: 2, KindTrend: 3, KindAnomaly: 3, KindEarlyWarning: 3, KindAlert: 4, KindClusterAlert: 4, KindCase: 5}

// kindOrder breaks ties within a rank.
var kindOrder = map[string]int{KindTrend: 0, KindAnomaly: 1, KindEarlyWarning: 2, KindAlert: 0, KindClusterAlert: 1}

// ordered is the lines by time, at the same minute by kind, then by
// object, each once.
func (b *building) ordered() []Event {
	b.mu.Lock()
	es := slices.Clone(b.events)
	b.mu.Unlock()
	sort.SliceStable(es, func(i, j int) bool { return less(es[i], es[j]) })
	return slices.CompactFunc(es, func(a, b Event) bool {
		return a.At.Equal(b.At) && a.Kind == b.Kind && a.Text == b.Text && a.Ref == b.Ref
	})
}

func less(a, b Event) bool {
	ma, mb := a.At.Truncate(time.Minute), b.At.Truncate(time.Minute)
	if !ma.Equal(mb) {
		return ma.Before(mb)
	}
	if kindRank[a.Kind] != kindRank[b.Kind] {
		return kindRank[a.Kind] < kindRank[b.Kind]
	}
	if a.Object.Name != b.Object.Name {
		return a.Object.Name < b.Object.Name
	}
	if kindOrder[a.Kind] != kindOrder[b.Kind] {
		return kindOrder[a.Kind] < kindOrder[b.Kind]
	}
	if !a.At.Equal(b.At) {
		return a.At.Before(b.At)
	}
	return a.Text < b.Text
}

// shows says a kind of line is among those asked for.
func shows(show, kind string) bool {
	switch show {
	case ShowChanges:
		return kind == KindChange
	case ShowKubernetes:
		return kind == KindKubernetes
	case ShowAlerts:
		return kind == KindAlert || kind == KindClusterAlert
	case ShowAnomalies:
		return kind == KindMetric || kind == KindTrend || kind == KindAnomaly || kind == KindEarlyWarning
	}
	return true
}

// marked says a kind of line is a dashed mark on the chart, as drawn: the
// changes, what Kubernetes saw, and what the watch raised.
func marked(kind string) bool {
	switch kind {
	case KindChange, KindKubernetes, KindTrend, KindAnomaly, KindEarlyWarning:
		return true
	}
	return false
}

// clusterLink is a console address in a cluster's own prefix.
func clusterLink(cluster, path string) string {
	if cluster == "" || cluster == "local" {
		return "#/" + path
	}
	return "#/c/" + url.PathEscape(cluster) + "/" + path
}

// promDuration writes a duration as PromQL takes it.
func promDuration(d time.Duration) string {
	s := int64(d / time.Second)
	switch {
	case s > 0 && s%3600 == 0:
		return fmt.Sprintf("%dh", s/3600)
	case s > 0 && s%60 == 0:
		return fmt.Sprintf("%dm", s/60)
	}
	return fmt.Sprintf("%ds", max(s, 1))
}
