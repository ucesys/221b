package profiles

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/prometheus/model/labels"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The nightly pass (decisions 12 to 14 of the M3 contract) ---
//
// For each cluster, once a night: the profile of each catalogue item on
// each node, claim and workload, of each metric a signature names on each
// object it has series on, and of each constant series of the namespaces
// watched, worked out from the history the store keeps (14 days, or its
// reach when shorter) at a 5-minute step, without the spans known to be
// abnormal, which each profile lists. A profile is upserted in place; one
// three passes passed over goes; past the cap the rest are counted. The
// cap and the pass's time are options (options.go), and no namespace is
// the one always left out (share.go; MX-43).

// The pass's fixed figures.
const (
	// History is how far back a profile reads, at most (decision 6).
	History = 14 * 24 * time.Hour
	// Step is the history's step: each point the average over it.
	Step = 5 * time.Minute
	// CycleWindow is the last span read at the scrape step for the
	// series' own cycle (decision 5).
	CycleWindow = 24 * time.Hour
	// InFlight is how many queries a pass asks at once (decision 13).
	InFlight = 4
	// Renewed is how many passes may pass a profile over: one not renewed
	// in that many is removed. A pass that did not reach its part, or
	// could not read it, does not count.
	Renewed = 3
	// StaleAfter is how long a pass may run before another replica takes
	// it for one whose replica stopped.
	StaleAfter = 6 * time.Hour
	// maxExclusions bounds the spans a profile lists.
	maxExclusions = 100
	// minPiece is the shortest span an answer the store's caps cut is
	// asked again in, and maxPoints the most points a part holds at once,
	// the pooled ones with the series being read, however many pieces it
	// comes in (pieces.go): four parts are worked out at a time, so some
	// 128 MB, and the answers being decoded.
	minPiece  = time.Hour
	maxPoints = 1_000_000
)

// ObjectSpan is a span known to be abnormal on an object: a firing, a
// confirmed anomaly, an alert, a change.
type ObjectSpan struct {
	Object firetest.Object
	Span   stats.Span
}

// SignatureMetric is a metric a signature in pilot or live names, and
// what it applies to.
type SignatureMetric struct {
	// Metric is its name or selector (fabric_connection_drops_total).
	Metric string
	// Namespace is the namespace it applies to; "" for every one.
	Namespace string
}

// PassOptions are what the pass needs, each another part's through a
// function or an interface, so that a test gives a fake and the wiring
// the real one.
type PassOptions struct {
	Store Store
	// Catalogue is the curated catalogue; nil is Catalogue.
	Catalogue CatalogueFunc
	// Classify and Cycle are the statistics' (part A). Without Classify a
	// pass fails, saying the statistics are not wired; without Cycle no
	// profile has a cycle.
	Classify stats.ClassifyFunc
	Cycle    stats.CycleFunc
	// Querier asks a cluster's store as the console itself, with how
	// often it scrapes.
	Querier func(ctx context.Context, cluster string) (firetest.Querier, time.Duration, error)
	// Cache is a cluster's cache, which ties pods to workloads; nil for
	// none.
	Cache func(cluster string) platform.Source
	// Namespaces are a cluster's namespaces; nil asks the store which
	// namespaces have pods.
	Namespaces func(ctx context.Context, cluster string) ([]string, error)
	// Watched are the namespaces of a cluster whose constant series are
	// watched, in their order (Administration › Observability › Early
	// warnings); nil is none.
	Watched func(ctx context.Context, cluster string) ([]string, error)
	// Signatures are the metrics the signatures in pilot or live name;
	// nil is none.
	Signatures func(ctx context.Context) ([]SignatureMetric, error)
	// Abnormal are the spans of a cluster known to be abnormal from the
	// console's own records: the signatures' firings, the confirmed
	// anomalies, and the pod, node and claim alerts (decision 14).
	Abnormal func(ctx context.Context, cluster string, from, to time.Time) ([]ObjectSpan, error)
	// Cases reads the cases of a cluster over a span once, and gives what
	// finds those on an object (part E's ObservationCases.SpansOn); nil is
	// none.
	Cases func(ctx context.Context, cluster string, from, to time.Time) (func(...firetest.Object) []stats.Span, error)
	// Changes are the planned changes of a cluster over a span, from
	// kube-state-metrics' history (part D's past changes); nil is none.
	// Each is extended by planned.Settle.
	Changes func(ctx context.Context, q firetest.Querier, cluster string, from, to time.Time) ([]ObjectSpan, error)
	// Reach is the oldest moment a cluster's store holds (part R); false
	// when it is not known, and the history is then History.
	Reach func(ctx context.Context, cluster string) (time.Time, bool)
	// Limits are read when a pass begins (MX-43); nil, or what cannot be
	// read, is DefaultLimits.
	Limits func(ctx context.Context) (Limits, error)
	Now    func() time.Time
	Logger *slog.Logger
}

// Passer runs the nightly pass.
type Passer struct {
	o PassOptions
	// holding, when a test sets it, is told how many points a part holds.
	holding func(points int)
}

// NewPasser makes the pass.
func NewPasser(o PassOptions) *Passer {
	if o.Catalogue == nil {
		o.Catalogue = Catalogue
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Passer{o: o}
}

// ErrNotWired is a pass with no statistics to classify with.
var ErrNotWired = errors.New("the statistics are not wired: no profile can be worked out")

// counting counts the queries a pass asks.
type counting struct {
	q firetest.Querier
	n atomic.Int64
}

func (c *counting) Query(ctx context.Context, query string, at time.Time) (metrics.Result, error) {
	c.n.Add(1)
	return c.q.Query(ctx, query, at)
}

func (c *counting) QueryRange(ctx context.Context, query string, r metrics.Range) (metrics.Result, error) {
	c.n.Add(1)
	return c.q.QueryRange(ctx, query, r)
}

// task is one part of a pass: one catalogue item and one namespace (or
// the cluster, for a node's), one signature's metric, or one watched
// namespace's constant series. Its place is its order under the cap.
type task struct {
	item      *Item
	namespace string
	signature *SignatureMetric
	constant  bool
	out       []stats.Profile
	err       error
	// unreached says the pass's time ended before the part began, or
	// before it was done; wholeBudget that it was among the first asked,
	// and so had all of the pass's time.
	unreached, wholeBudget bool
}

// run is a pass on one cluster, as it goes.
type run struct {
	p        *Passer
	cluster  string
	q        *counting
	scrape   time.Duration
	now      time.Time
	from, to time.Time
	owners   *Owners
	ownersMu sync.Mutex
	// limit is the cap.
	limit int
	// abnormal are the spans known to be abnormal, by the namespace and by
	// the node they are on; cases finds an object's cases; and excluded
	// keeps each object's exclusions once worked out, since an object has
	// a profile for each of its metrics.
	abnormal   spansByPlace
	cases      func(...firetest.Object) []stats.Span
	excludedMu sync.Mutex
	excluded   map[string][]stats.Span
	// shorts are the answers that stayed cut, for the pass to say.
	shortsMu sync.Mutex
	shorts   []Short
}

// short notes an answer that could not be read whole.
func (r *run) short(namespace, metric string, kept, of int) {
	if of <= kept {
		return
	}
	r.shortsMu.Lock()
	defer r.shortsMu.Unlock()
	s := Short{Namespace: namespace, Metric: metric, Kept: kept, Of: of}
	if !slices.Contains(r.shorts, s) {
		r.shorts = append(r.shorts, s)
	}
}

// Run is the nightly pass on a cluster. It returns the pass as kept, and
// an error only where the pass could not begin (no source, the store or
// the database away); an item that could not be read makes the pass
// partial, and says why. The store is asked for the time budget and no
// longer; what was worked out by then is kept, under ctx and not under the
// budget.
func (p *Passer) Run(ctx context.Context, cluster string) (Pass, error) {
	o := p.o
	now := o.Now().UTC()
	if o.Store == nil {
		return Pass{}, errors.New("the profiles have no store")
	}
	if err := o.Store.FailStale(ctx, cluster, now.Add(-StaleAfter), now); err != nil {
		return Pass{}, err
	}
	if o.Querier == nil {
		return Pass{}, errors.New("the pass has no store to ask")
	}
	q, scrape, err := o.Querier(ctx, cluster)
	if err != nil {
		return Pass{}, err
	}
	if scrape <= 0 {
		scrape = firetest.DefaultScrape
	}
	limits := p.limits(ctx)
	pass := Pass{ID: db.NewID(), Cluster: cluster, Started: now, State: PassRunning}
	if err := o.Store.StartPass(ctx, pass); err != nil {
		return Pass{}, err
	}
	end := func(state, why string) (Pass, error) {
		e := o.Now().UTC()
		pass.Ended, pass.State, pass.Error = &e, state, why
		if err := o.Store.EndPass(ctx, pass); err != nil {
			return pass, err
		}
		return pass, nil
	}
	if o.Classify == nil {
		return end(PassFailed, ErrNotWired.Error())
	}
	asking, stop := context.WithTimeout(ctx, limits.Budget)
	defer stop()
	r := &run{p: p, cluster: cluster, q: &counting{q: q}, scrape: scrape, now: now, limit: limits.PerCluster, excluded: map[string][]stats.Span{}}
	r.to = now.Truncate(Step)
	r.from = r.to.Add(-History)
	if o.Reach != nil {
		if oldest, ok := o.Reach(asking, cluster); ok && oldest.After(r.from) {
			r.from = alignUp(oldest, Step)
		}
	}
	if !r.to.After(r.from) {
		r.from = r.to.Add(-Step)
	}
	var cache platform.Source
	if o.Cache != nil {
		cache = o.Cache(cluster)
	}
	r.owners = NewOwners(r.q, cache, r.to, r.to.Sub(r.from))
	tasks, err := r.tasks(asking)
	if err != nil {
		pass.Queries = int(r.q.n.Load())
		return end(PassFailed, err.Error())
	}
	if err := r.spans(asking); err != nil {
		pass.Queries = int(r.q.n.Load())
		return end(PassFailed, "the spans known to be abnormal cannot be read: "+err.Error())
	}
	asked, err := o.Store.Parts(ctx, cluster)
	if err != nil {
		o.Logger.Warn("when each part of the pass was last asked cannot be read: the parts are asked in the cap's order", "cluster", cluster, "err", err)
	}
	r.each(asking, inTurn(tasks, asked))
	pass.Queries = int(r.q.n.Load())
	if err == nil {
		if err := o.Store.SetParts(ctx, cluster, askedAfter(tasks, asked, now)); err != nil {
			o.Logger.Warn("when each part of the pass was asked cannot be kept: the next pass asks them in this one's order", "cluster", cluster, "err", err)
		}
	}
	r.ownersMu.Lock()
	shorts := slices.Concat(r.owners.Shorts(), r.shorts)
	r.ownersMu.Unlock()
	why := whyPartial(tasks, shorts, limits.Budget)
	if len(tasks) > 0 && !slices.ContainsFunc(tasks, func(t *task) bool { return !t.missed() }) {
		return end(PassFailed, why)
	}
	kept, err := o.Store.Kept(ctx, cluster)
	if err != nil {
		return end(PassFailed, "the profiles there are cannot be read: "+err.Error())
	}
	s := share(cluster, tasks, kept, limits.PerCluster)
	for i := range s.write {
		s.write[i].PassID, s.write[i].ProfiledAt = pass.ID, now
	}
	if err := o.Store.Upsert(ctx, s.write); err != nil {
		return end(PassFailed, "the profiles cannot be kept: "+err.Error())
	}
	pass.Profiled, pass.Capped = len(s.write), s.capped
	if pass.Removed, err = o.Store.PassOver(ctx, cluster, s.notRenewed); err != nil {
		o.Logger.Warn("the profiles not renewed cannot be counted: none is removed", "cluster", cluster, "err", err)
	}
	if why != "" {
		return end(PassPartial, why)
	}
	return end(PassDone, "")
}

// limits are the pass's, as the options say now.
func (p *Passer) limits(ctx context.Context) Limits {
	if p.o.Limits == nil {
		return DefaultLimits()
	}
	l, err := p.o.Limits(ctx)
	if err != nil {
		p.o.Logger.Warn("the limits of the profiles' pass cannot be read: the built-in ones hold", "err", err)
		return DefaultLimits()
	}
	return l
}

func alignUp(t time.Time, step time.Duration) time.Time {
	a := t.Truncate(step)
	if a.Before(t) {
		a = a.Add(step)
	}
	return a
}

func (t *task) name() string {
	switch {
	case t.item != nil && t.namespace != "":
		return t.item.Key + " in " + t.namespace
	case t.item != nil:
		return t.item.Key
	case t.signature != nil:
		return "the signatures' metric " + t.signature.Metric
	}
	return "the constant series of " + t.namespace
}

// tasks are the pass's parts, in the cap's order.
func (r *run) tasks(ctx context.Context) ([]*task, error) {
	o := r.p.o
	nss, err := r.namespaces(ctx)
	if err != nil {
		return nil, fmt.Errorf("the cluster's namespaces cannot be read: %w", err)
	}
	var out []*task
	items := o.Catalogue()
	// Nodes, then claims, then workloads by namespace.
	for _, kind := range []string{ObjectNode, ObjectVolume, ObjectWorkload} {
		for i := range items {
			it := &items[i]
			if it.ObjectKind != kind {
				continue
			}
			if !it.Namespaced() {
				out = append(out, &task{item: it})
			}
		}
		if kind == ObjectNode {
			continue
		}
		for _, ns := range nss {
			for i := range items {
				if it := &items[i]; it.ObjectKind == kind && it.Namespaced() {
					out = append(out, &task{item: it, namespace: ns})
				}
			}
		}
	}
	if o.Signatures != nil {
		sigs, err := o.Signatures(ctx)
		if err != nil {
			return nil, fmt.Errorf("the signatures cannot be read: %w", err)
		}
		seen := map[SignatureMetric]bool{}
		for _, s := range sigs {
			if strings.TrimSpace(s.Metric) == "" || seen[s] {
				continue
			}
			seen[s] = true
			s := s
			out = append(out, &task{signature: &s})
		}
	}
	if o.Watched != nil {
		watched, err := o.Watched(ctx, r.cluster)
		if err != nil {
			return nil, fmt.Errorf("the namespaces watched cannot be read: %w", err)
		}
		for _, ns := range watched {
			out = append(out, &task{constant: true, namespace: ns})
		}
	}
	return out, nil
}

// namespaces are the cluster's, sorted: from the cache, else those the
// store has pods in.
func (r *run) namespaces(ctx context.Context) ([]string, error) {
	if f := r.p.o.Namespaces; f != nil {
		list, err := f(ctx, r.cluster)
		if err != nil {
			return nil, err
		}
		list = slices.Clone(list)
		slices.Sort(list)
		return slices.Compact(list), nil
	}
	var out []string
	if _, _, err := askWhole(ctx, r.q, fmt.Sprintf(`count by (namespace) (last_over_time(kube_pod_info[%s]))`, lookback(r.to.Sub(r.from))), "namespace", r.to, func(list []metrics.Series, _ bool) {
		for _, s := range list {
			if ns := s.Labels["namespace"]; ns != "" {
				out = append(out, ns)
			}
		}
	}); err != nil {
		return nil, err
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// spansByPlace are spans by where they are: the namespace of what they are
// on, and the node it is or ran on.
type spansByPlace struct{ namespace, node map[string][]ObjectSpan }

func (b *spansByPlace) add(list ...ObjectSpan) {
	if b.namespace == nil {
		b.namespace, b.node = map[string][]ObjectSpan{}, map[string][]ObjectSpan{}
	}
	for _, s := range list {
		on := s.Object
		if on.Kind == "Node" && on.Node != on.Name {
			b.node[on.Name] = append(b.node[on.Name], s)
		}
		if on.Node != "" {
			b.node[on.Node] = append(b.node[on.Node], s)
		}
		if on.Kind != "Node" {
			b.namespace[on.Namespace] = append(b.namespace[on.Namespace], s)
		}
	}
}

// near are the spans that may concern an object (Concerns): those of its
// namespace, or of its node when it is one.
func (b *spansByPlace) near(obj firetest.Object) []ObjectSpan {
	if obj.Kind == "Node" {
		return b.node[obj.Name]
	}
	return b.namespace[obj.Namespace]
}

// spans reads what is known to be abnormal over the history once: the
// console's records, its cases, and the planned changes, each change
// extended by planned.Settle.
func (r *run) spans(ctx context.Context) error {
	o := r.p.o
	if o.Abnormal != nil {
		list, err := o.Abnormal(ctx, r.cluster, r.from, r.to)
		if err != nil {
			return err
		}
		r.abnormal.add(list...)
	}
	if o.Changes != nil {
		list, err := o.Changes(ctx, r.q, r.cluster, r.from, r.to)
		if err != nil {
			return err
		}
		for _, c := range list {
			c.Span.Reason = stats.SpanChange
			c.Span.To = c.Span.To.Add(planned.Settle)
			r.abnormal.add(c)
		}
	}
	if o.Cases != nil {
		var err error
		if r.cases, err = o.Cases(ctx, r.cluster, r.from, r.to); err != nil {
			return err
		}
	}
	return nil
}

// each runs the tasks in the order given, InFlight at a time; each keeps
// its own result. Once ctx ends no other begins, and one it cut short is
// as if it was never reached.
func (r *run) each(ctx context.Context, tasks []*task) {
	sem := make(chan struct{}, InFlight)
	var wg sync.WaitGroup
	for i, t := range tasks {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			t.unreached = true
			continue
		}
		t.wholeBudget = i < InFlight
		wg.Go(func() {
			defer func() { <-sem }()
			switch {
			case t.item != nil:
				t.out, t.err = r.item(ctx, *t.item, t.namespace)
			case t.signature != nil:
				t.out, t.err = r.signature(ctx, *t.signature)
			default:
				t.out, t.err = r.constants(ctx, t.namespace)
			}
			if t.err != nil && ctx.Err() != nil {
				t.out, t.unreached = nil, true
			}
		})
	}
	wg.Wait()
}

// objectSeries is an object's series.
type objectSeries struct {
	obj    firetest.Object
	series []metrics.Series
}

// group ties each series of an answer to its object, by what the item's
// series are labelled by.
func (r *run) group(ctx context.Context, by string, list []metrics.Series) ([]*objectSeries, error) {
	byKey := map[string]*objectSeries{}
	var out []*objectSeries
	for _, s := range list {
		obj, ok, err := r.objectOf(ctx, by, s.Labels)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		k := keyText(obj)
		g, ok := byKey[k]
		if !ok {
			g = &objectSeries{obj: obj}
			byKey[k] = g
			out = append(out, g)
		}
		g.series = append(g.series, s)
	}
	return out, nil
}

// objectOf is the object a series' labels name; false for none the
// profiles keep.
func (r *run) objectOf(ctx context.Context, by string, ls map[string]string) (firetest.Object, bool, error) {
	switch by {
	case ByPod:
		ns, pod := ls["namespace"], ls["pod"]
		if ns == "" || pod == "" {
			return firetest.Object{}, false, nil
		}
		r.ownersMu.Lock()
		defer r.ownersMu.Unlock()
		if err := r.owners.Learn(ctx, ns); err != nil {
			return firetest.Object{}, false, err
		}
		wl, ok := r.owners.Workload(ns, pod)
		return wl, ok, nil
	case ByClaim:
		if ns, c := ls["namespace"], ls["persistentvolumeclaim"]; ns != "" && c != "" {
			return firetest.Object{Kind: "PersistentVolumeClaim", Namespace: ns, Name: c}, true, nil
		}
	case ByInstance:
		node := ls["node"]
		if node == "" {
			r.ownersMu.Lock()
			defer r.ownersMu.Unlock()
			var err error
			if node, err = r.owners.Node(ctx, ls["instance"]); err != nil {
				return firetest.Object{}, false, err
			}
		}
		if node != "" {
			return firetest.Object{Kind: "Node", Name: node, Node: node}, true, nil
		}
	}
	return firetest.Object{}, false, nil
}

// pods are the pods a namespace had over the history, sorted.
func (r *run) pods(ctx context.Context, namespace string) ([]string, error) {
	r.ownersMu.Lock()
	defer r.ownersMu.Unlock()
	if err := r.owners.Learn(ctx, namespace); err != nil {
		return nil, err
	}
	return r.owners.Pods(namespace), nil
}

// rangeOf asks a query from a moment to the pass's, at a step, and gives
// its series whole. An answer the store's caps cut is asked again in
// halves.
func (r *run) rangeOf(ctx context.Context, query string, from time.Time, step time.Duration) ([]metrics.Series, error) {
	p := pieces{r: r, query: query, step: step, at: map[string]int{}}
	if err := p.ask(ctx, from, r.to); err != nil {
		return nil, err
	}
	return p.series, nil
}

// pieces is a query's answer as its pieces come in, in order.
type pieces struct {
	r      *run
	query  string
	step   time.Duration
	series []metrics.Series
	at     map[string]int
	points int
}

func (p *pieces) ask(ctx context.Context, from, to time.Time) error {
	res, err := p.r.q.QueryRange(ctx, p.query, metrics.Range{Start: from, End: to, Step: p.step})
	if err != nil {
		return err
	}
	if len(res.Cut) > 0 {
		half := (to.Sub(from) / 2).Truncate(p.step)
		if half < max(minPiece, p.step) {
			return fmt.Errorf("the store's answer was cut: %s", strings.Join(res.Cut, "; "))
		}
		if err := p.ask(ctx, from, from.Add(half)); err != nil {
			return err
		}
		return p.ask(ctx, from.Add(half+p.step), to)
	}
	for _, s := range res.Series {
		if p.points += len(s.Points); p.points > maxPoints {
			return fmt.Errorf("its series hold more than %d points over the history: they are too many to work out at once", maxPoints)
		}
		k := seriesKey(s.Labels)
		i, ok := p.at[k]
		if !ok {
			p.at[k] = len(p.series)
			p.series = append(p.series, s)
			continue
		}
		p.series[i].Points = slices.Concat(p.series[i].Points, s.Points)
	}
	return nil
}

// item profiles one catalogue item in one namespace (or the cluster).
func (r *run) item(ctx context.Context, it Item, namespace string) ([]stats.Profile, error) {
	query := Fill(it.Query, namespace)
	fn := "avg_over_time"
	if it.Counter {
		fn = "max_over_time"
	}
	hist, err := Over(query, fn, Step)
	if err != nil {
		return nil, err
	}
	p := &part{r: r, by: it.By, namespace: namespace, everyPod: it.By == ByPod, query: hist}
	var limits map[string]float64
	var out []stats.Profile
	err = p.each(ctx, func(_ *shard, objs []*pooledObject) error {
		// An object's own samples say whether it is constant, not the whole
		// part's: a workload whose restarts stay at 0 is constant beside
		// one whose restarts do not (the owner, December 17, 2026).
		x := &extremes{p: p, query: query, objs: objs}
		if limits == nil {
			var err error
			if limits, err = r.limits(ctx, it, namespace); err != nil {
				return err
			}
		}
		cycles, err := r.cycles(ctx, it, namespace, query, objs)
		if err != nil {
			return err
		}
		for _, o := range objs {
			k := keyText(o.obj)
			pr, err := r.profile(ctx, o, it.Counter, x)
			if err != nil {
				return err
			}
			pr.WatchedFor, pr.CatalogueKey, pr.Metric = stats.WatchedCatalogue, it.Key, it.Metric
			pr.Query = ObjectQuery(it, o.obj, o.address)
			if c, ok := cycles[k]; ok {
				pr.Cycle = c
			}
			switch {
			case it.LimitQuery != "":
				if l, ok := limits[k]; ok {
					pr.Limit = &stats.Limit{Value: l, Text: it.LimitText, Below: it.LimitBelow}
				}
			case it.LimitBelow:
				pr.Limit = &stats.Limit{Value: 0, Text: it.LimitText, Below: true}
			}
			out = append(out, pr)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	inOrder(p, out, profileKeyText)
	return out, nil
}

// profileKeyText names a profile's object as keyText does.
func profileKeyText(p stats.Profile) string { return keyText(p.Object) }

// keyText names an object for the maps of a task.
func keyText(o firetest.Object) string { return o.Kind + "/" + o.Namespace + "/" + o.Name }

// limits are each object's limit now, the greatest of its series': the
// container's memory limit of a workload's pods, a node's conntrack
// limit, a claim's capacity.
func (r *run) limits(ctx context.Context, it Item, namespace string) (map[string]float64, error) {
	out := map[string]float64{}
	if it.LimitQuery == "" {
		return out, nil
	}
	best := map[string]float64{}
	var failed error
	kept, of, err := askWhole(ctx, r.q, Fill(it.LimitQuery, namespace), it.By, r.to, func(list []metrics.Series, _ bool) {
		groups, err := r.group(ctx, it.By, list)
		if err != nil {
			failed = err
			return
		}
		for _, g := range groups {
			k := keyText(g.obj)
			for _, s := range g.series {
				for _, p := range s.Points {
					if b, ok := best[k]; !math.IsNaN(p.V) && (!ok || p.V > b) {
						best[k] = p.V
					}
				}
			}
		}
	})
	if err = cmp.Or(err, failed); err != nil {
		return nil, err
	}
	r.short(namespace, "the limits of "+it.Key, kept, of)
	for k, b := range best {
		if b > 0 && !math.IsInf(b, 0) {
			out[k] = b
		}
	}
	return out, nil
}

// cycles are each object's cycle, the median of its series' cycles over
// the last day at the scrape step (decisions 5 and 12), for an item whose
// tests read the floors; none without the statistics' Cycle. The series
// are asked as many at a time as one answer holds a day of, each in one
// answer whole; those that ended before the last day have no cycle, and
// are not asked.
func (r *run) cycles(ctx context.Context, it Item, namespace, query string, objs []*pooledObject) (map[string]time.Duration, error) {
	out := map[string]time.Duration{}
	cycle := r.p.o.Cycle
	if cycle == nil || !(it.Runs(stats.FindingRisingFloor) || it.Runs(stats.FindingFlatTop) || it.Runs(stats.FindingNotComingBack) || it.Runs(stats.FindingLeak)) {
		return out, nil
	}
	step := max(r.scrape, CycleWindow/(firetest.MaxPoints-1))
	from := r.to.Add(-CycleWindow)
	if from.Before(r.from) {
		from = r.from
	}
	var names []string
	for _, o := range objs {
		names = append(names, o.recent...)
	}
	names = uniqueSorted(names)
	known := names
	if it.By == ByPod {
		var err error
		if known, err = r.pods(ctx, namespace); err != nil {
			return nil, err
		}
	}
	p := &part{r: r, by: it.By, namespace: namespace, query: query, known: map[string][]string{namespace: known}}
	perObject := map[string][]time.Duration{}
	for _, ms := range p.filters(namespace, names, min(pieceSeries, max(1, piecePoints/(int(r.to.Sub(from)/step)+1)))) {
		narrowed, err := narrow(query, ms...)
		if err != nil {
			return nil, err
		}
		series, err := r.rangeOf(ctx, narrowed, from, step)
		if err != nil {
			return nil, err
		}
		groups, err := r.group(ctx, it.By, series)
		if err != nil {
			return nil, err
		}
		for _, g := range groups {
			for _, s := range g.series {
				if c, ok := cycle(s.Points, step); ok && c > 0 {
					perObject[keyText(g.obj)] = append(perObject[keyText(g.obj)], c)
				}
			}
		}
	}
	for k, cs := range perObject {
		f := make([]float64, len(cs))
		for i, c := range cs {
			f[i] = float64(c)
		}
		out[k] = time.Duration(Median(f))
	}
	return out, nil
}

func uniqueSorted(list []string) []string {
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}

// profile works out one object's profile from its pooled series: the
// abnormal spans left out, classified; constant only when its least and
// greatest values over the history, outside those spans, are one.
func (r *run) profile(ctx context.Context, g *pooledObject, counter bool, x *extremes) (stats.Profile, error) {
	ex := r.exclusions(g.obj)
	kept := outside(g.points, ex)
	pr := r.p.o.Classify(kept, Step, counter, ex, r.to)
	pr.Object = firetest.Object{Cluster: r.cluster, Kind: g.obj.Kind, Namespace: g.obj.Namespace, Name: g.obj.Name}
	if g.obj.Kind == "Node" {
		pr.Object.Namespace = ""
	}
	pr.Counter = counter
	pr.HistoryStart, pr.HistoryEnd = r.from, r.to
	if len(g.points) > 0 {
		pr.HistoryStart = g.points[0].T
	}
	pr.Series, pr.Samples = len(g.series), g.samples
	pr.Exclusions = ex
	pr.Excluded = covered(ex, r.from, r.to)
	if len(kept) > 0 && pr.Kind != stats.ProfileTooLittleHistory && flat(kept) {
		// The averages are one value: the least and greatest samples over
		// the history say whether it truly is constant.
		ok, v, err := x.constant(ctx, g.obj, kept)
		if err != nil {
			return stats.Profile{}, err
		}
		if ok {
			pr.Kind, pr.Constant = stats.ProfileConstant, &v
			pr.Median, pr.Min, pr.Max, pr.Low, pr.High, pr.MAD = v, v, v, v, v, 0
		} else {
			// Its pods' own samples are not one value, though their median
			// is: it is not constant. Classify gave it a constant, so this
			// was never said before.
			pr.Constant = nil
		}
	}
	if pr.Kind == stats.ProfileConstant && pr.Constant == nil {
		// Classify saw one value in the averages, and the samples between
		// say otherwise: it is not constant.
		pr.Kind = stats.ProfileNoisy
		if counter {
			pr.Kind = stats.ProfileQuietCounter
		}
	}
	return pr, nil
}

// flat says the points are one value.
func flat(ps []metrics.Point) bool {
	for _, p := range ps[1:] {
		if p.V != ps[0].V {
			return false
		}
	}
	return true
}

// extremes are the least and the greatest sample of each object's series
// of a part's query, at its points outside the abnormal spans. They are
// asked once for a shard, when its first flat object needs them, so that a
// part costs two queries for them and not two for each profile.
type extremes struct {
	p     *part
	query string
	read  bool
	// objs are the shard's objects, and of the bounds of the flat ones.
	objs []*pooledObject
	of   map[string]*bounds
}

type bounds struct {
	lo, hi float64
	any    bool
}

func (b *bounds) add(v float64) {
	switch {
	case math.IsNaN(v):
		// No number is equal to it: never constant.
		b.lo, b.hi = math.Inf(-1), math.Inf(1)
	case !b.any:
		b.lo, b.hi = v, v
	default:
		b.lo, b.hi = min(b.lo, v), max(b.hi, v)
	}
	b.any = true
}

func (x *extremes) ask(ctx context.Context) error {
	if x.read {
		return nil
	}
	var texts []string
	for _, fn := range []string{"min_over_time", "max_over_time"} {
		q, err := Over(x.query, fn, Step)
		if err != nil {
			return err
		}
		texts = append(texts, q)
	}
	if err := x.askEach(ctx, texts); err != nil {
		return err
	}
	x.read = true
	return nil
}

// askEach reads the flat objects' own bounds.
func (x *extremes) askEach(ctx context.Context, texts []string) error {
	type flatObject struct {
		kept []metrics.Point
		b    *bounds
	}
	x.of = map[string]*bounds{}
	flats := map[string]flatObject{}
	var targets []target
	for _, o := range x.objs {
		kept := outside(o.points, x.p.r.exclusions(o.obj))
		if len(kept) == 0 || !flat(kept) {
			continue
		}
		k := keyText(o.obj)
		f := flatObject{kept: kept, b: &bounds{}}
		x.of[k], flats[k] = f.b, f
		targets = append(targets, x.p.targets[k])
	}
	shards := []*shard{everything()}
	if x.p.large {
		shards = x.p.shards(targets)
	}
	for _, sh := range shards {
		for _, q := range texts {
			if err := x.p.read(ctx, q, sh, maxPoints-maxPooled, func(list []metrics.Series) error {
				groups, err := x.p.r.group(ctx, x.p.by, list)
				if err != nil {
					return err
				}
				for _, g := range groups {
					f, ok := flats[keyText(g.obj)]
					if !ok {
						continue
					}
					for _, s := range g.series {
						for _, p := range s.Points {
							if _, in := slices.BinarySearchFunc(f.kept, p.T, func(a metrics.Point, t time.Time) int { return a.T.Compare(t) }); in {
								f.b.add(p.V)
							}
						}
					}
				}
				return nil
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// constant says whether the samples at the points' moments are one value,
// and that value.
func (x *extremes) constant(ctx context.Context, obj firetest.Object, points []metrics.Point) (bool, float64, error) {
	if err := x.ask(ctx); err != nil {
		return false, 0, err
	}
	var all bounds
	if b := x.of[keyText(obj)]; b != nil {
		all = *b
	}
	if !all.any || all.lo != all.hi {
		return false, 0, nil
	}
	return true, all.lo, nil
}

func samples(ss []metrics.Series) int {
	n := 0
	for _, s := range ss {
		n += len(s.Points)
	}
	return n
}

// exclusions are an object's spans known to be abnormal over the history:
// the console's records on it, its pods, or its node as decision 14 says,
// its planned changes, and its cases (part E). They are worked out once
// for an object, and shared by its profiles.
func (r *run) exclusions(obj firetest.Object) []stats.Span {
	r.excludedMu.Lock()
	defer r.excludedMu.Unlock()
	k := keyText(obj)
	if out, ok := r.excluded[k]; ok {
		return out
	}
	var out []stats.Span
	for _, a := range r.abnormal.near(obj) {
		if Concerns(obj, a.Object, a.Span.Reason) {
			out = append(out, clip(a.Span, r.from, r.to))
		}
	}
	if r.cases != nil {
		o := obj
		o.Cluster = r.cluster
		for _, s := range r.cases(o) {
			s.Reason = stats.SpanCase
			out = append(out, clip(s, r.from, r.to))
		}
	}
	out = slices.DeleteFunc(out, func(s stats.Span) bool { return !s.To.After(s.From) && s.From.IsZero() })
	sort.SliceStable(out, func(i, j int) bool { return out[i].From.Before(out[j].From) })
	if len(out) > maxExclusions {
		out = out[len(out)-maxExclusions:]
	}
	r.excluded[k] = out
	return out
}

// Concerns says whether a span on an object (a pod's, a node's, a
// workload's) is about a profile's object: the object itself; for a
// workload, one of its pods; for a node, what ran on it as the console's
// firings and anomalies say (their node), and its own alerts.
func Concerns(profile, on firetest.Object, reason string) bool {
	switch {
	case profile.Kind == on.Kind && profile.Namespace == on.Namespace && profile.Name == on.Name:
		return true
	case workloadKind(profile.Kind) && on.Kind == "Pod" && on.Namespace == profile.Namespace:
		if on.WorkloadName != "" {
			return on.WorkloadKind == profile.Kind && on.WorkloadName == profile.Name
		}
		return podOf(profile, on.Name)
	case profile.Kind == "Node" && on.Node == profile.Name && reason != stats.SpanAlert:
		return true
	}
	return false
}

// podOf says whether a pod's name is one a workload's controller gives.
func podOf(wl firetest.Object, pod string) bool {
	m, err := labels.NewMatcher(labels.MatchRegexp, "pod", PodPattern(wl.Kind, wl.Name))
	return err == nil && m.Matches(pod)
}

// clip keeps a span within the history.
func clip(s stats.Span, from, to time.Time) stats.Span {
	if s.From.Before(from) {
		s.From = from
	}
	if s.To.IsZero() || s.To.After(to) {
		s.To = to
	}
	if s.To.Before(s.From) {
		s.To = s.From
	}
	return s
}

// outside are the points outside every span.
func outside(ps []metrics.Point, spans []stats.Span) []metrics.Point {
	if len(spans) == 0 {
		return ps
	}
	out := make([]metrics.Point, 0, len(ps))
	for _, p := range ps {
		in := false
		for _, s := range spans {
			if !p.T.Before(s.From) && !p.T.After(s.To) {
				in = true
				break
			}
		}
		if !in {
			out = append(out, p)
		}
	}
	return out
}

// covered is how much of [from, to] the spans cover, overlaps once.
func covered(spans []stats.Span, from, to time.Time) time.Duration {
	s := slices.Clone(spans)
	sort.Slice(s, func(i, j int) bool { return s[i].From.Before(s[j].From) })
	var total time.Duration
	var cur stats.Span
	open := false
	for _, x := range s {
		x = clip(x, from, to)
		switch {
		case !open:
			cur, open = x, true
		case !x.From.After(cur.To):
			if x.To.After(cur.To) {
				cur.To = x.To
			}
		default:
			total += cur.To.Sub(cur.From)
			cur = x
		}
	}
	if open {
		total += cur.To.Sub(cur.From)
	}
	return total
}

// signature profiles a metric a signature names, on each object it has
// series on.
func (r *run) signature(ctx context.Context, s SignatureMetric) ([]stats.Profile, error) {
	ms, name, err := selectorOf(s)
	if err != nil {
		return nil, err
	}
	sel := selectorText(ms)
	counter := strings.HasSuffix(name, "_total")
	fn := "avg_over_time"
	if counter {
		fn = "max_over_time"
	}
	byPod := fmt.Sprintf(`sum by (namespace, pod) (%s)`, sel)
	byNode := fmt.Sprintf(`sum by (instance, node) (%s)`, sel)
	var out []stats.Profile
	for _, x := range []struct{ query, by string }{{byPod, ByPod}, {byNode, ByInstance}} {
		if x.by == ByInstance && !strings.HasPrefix(name, "node_") {
			continue
		}
		hist, err := Over(x.query, fn, Step)
		if err != nil {
			return nil, err
		}
		p := &part{r: r, by: x.by, namespace: s.Namespace, query: hist}
		if x.by != ByPod {
			p.namespace = ""
		}
		if err := p.each(ctx, func(_ *shard, objs []*pooledObject) error {
			// Each object's own samples, a node's too.
			least := &extremes{p: p, query: x.query, objs: objs}
			for _, o := range objs {
				query := x.query
				if x.by == ByPod {
					query = strings.Replace(query, sel, withPods(ms, o.obj), 1)
				}
				pr, err := r.profile(ctx, o, counter, least)
				if err != nil {
					return err
				}
				pr.WatchedFor, pr.Metric, pr.Query = stats.WatchedSignature, name, query
				out = append(out, pr)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		inOrder(p, out, profileKeyText)
		if len(out) > 0 {
			break
		}
	}
	return out, nil
}

// selectorOf is a signature's metric as matchers, narrowed to the
// namespace it applies to, and the metric's name.
func selectorOf(s SignatureMetric) ([]*labels.Matcher, string, error) {
	ms, err := promParser.ParseMetricSelector(s.Metric)
	if err != nil {
		return nil, "", fmt.Errorf("the metric %q is not a selector: %w", s.Metric, err)
	}
	name := ""
	for _, m := range ms {
		if m.Name == labels.MetricName && m.Type == labels.MatchEqual {
			name = m.Value
		}
	}
	if name == "" {
		return nil, "", fmt.Errorf("the metric %q names no metric", s.Metric)
	}
	if s.Namespace != "" {
		ms = append(ms, labels.MustNewMatcher(labels.MatchEqual, "namespace", s.Namespace))
	}
	return ms, name, nil
}

// selectorText writes matchers as one selector, its name first.
func selectorText(ms []*labels.Matcher) string {
	name := ""
	var rest []string
	for _, m := range ms {
		if m.Name == labels.MetricName && m.Type == labels.MatchEqual {
			name = m.Value
			continue
		}
		rest = append(rest, m.String())
	}
	if len(rest) == 0 {
		return name
	}
	return name + "{" + strings.Join(rest, ", ") + "}"
}

// withPods narrows a selector to a workload's pods.
func withPods(ms []*labels.Matcher, wl firetest.Object) string {
	out := slices.Clone(ms)
	out = slices.DeleteFunc(out, func(m *labels.Matcher) bool { return m.Name == "namespace" })
	out = append(out, labels.MustNewMatcher(labels.MatchEqual, "namespace", wl.Namespace), labels.MustNewMatcher(labels.MatchRegexp, "pod", PodPattern(wl.Kind, wl.Name)))
	return selectorText(out)
}

// constants profiles the constant series of a watched namespace: each
// application metric there whose every series on an object kept one value
// over the history, outside the spans known to be abnormal on it. A
// series that changed is not watched for a break (it has no constant
// profile); the metrics of the catalogue's families are left to the
// catalogue.
func (r *run) constants(ctx context.Context, namespace string) ([]stats.Profile, error) {
	ns := labels.MustNewMatcher(labels.MatchEqual, "namespace", namespace).String()
	var names []string
	if _, _, err := askWhole(ctx, r.q, fmt.Sprintf(`count by (__name__) ({%s})`, ns), labels.MetricName, r.to, func(list []metrics.Series, _ bool) {
		for _, s := range list {
			if n := s.Labels[labels.MetricName]; n != "" && !metrics.IsCatalogued(n) && !strings.Contains(n, ":") {
				names = append(names, n)
			}
		}
	}); err != nil {
		return nil, err
	}
	slices.Sort(names)
	look := lookback(r.to.Sub(r.from))
	var out []stats.Profile
	for _, name := range names {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		sel := fmt.Sprintf(`%s{%s}`, name, ns)
		// The series that never changed over the history, with their value
		// now, and those that did, with how often.
		objs := map[string]*constantSeries{}
		var order []*constantSeries
		if err := r.eachConstant(ctx, namespace, name, fmt.Sprintf(`%s unless changes(%s[%s]) > 0`, sel, sel, look), func(obj firetest.Object, list []metrics.Series, short bool) {
			k := keyText(obj)
			o := objs[k]
			if o == nil {
				o = &constantSeries{obj: obj, first: seriesKey(list[0].Labels)}
				objs[k], order = o, append(order, o)
			}
			o.short = o.short || short
			for _, s := range list {
				o.series++
				o.first = min(o.first, seriesKey(s.Labels))
				if len(s.Points) > 0 {
					o.values = append(o.values, s.Points[len(s.Points)-1].V)
				}
			}
		}); err != nil {
			return nil, err
		}
		if err := r.eachConstant(ctx, namespace, name, fmt.Sprintf(`changes(%s[%s]) > 0`, sel, look), func(obj firetest.Object, list []metrics.Series, short bool) {
			if o := objs[keyText(obj)]; o != nil {
				o.changed += len(list)
				o.short = o.short || short
			}
		}); err != nil {
			return nil, err
		}
		slices.SortStableFunc(order, func(a, b *constantSeries) int { return strings.Compare(a.first, b.first) })
		if len(order) == 0 {
			continue
		}
		// Since when each object has the metric, on its pods of now or of
		// before: one that has it for less than a profile needs is not
		// known to be constant.
		if err := r.eachConstant(ctx, namespace, name, fmt.Sprintf(`min_over_time(timestamp(%s)[%s:%s])`, sel, look, lookback(constantSince)), func(obj firetest.Object, list []metrics.Series, _ bool) {
			o := objs[keyText(obj)]
			if o == nil {
				return
			}
			for _, s := range list {
				if len(s.Points) == 0 {
					continue
				}
				if at := time.Unix(int64(s.Points[len(s.Points)-1].V), 0).UTC(); o.since.IsZero() || at.Before(o.since) {
					o.since = at
				}
			}
		}); err != nil {
			return nil, err
		}
		for _, g := range order {
			// One whose series could not all be read is not watched: the
			// pass says so.
			if len(g.values) == 0 || g.short {
				continue
			}
			values := g.values
			ex := r.exclusions(g.obj)
			// The first moment asked is up to a step after the history's
			// start: a series there then has all of it.
			start := r.from
			if !g.since.Before(r.from.Add(2 * constantSince)) {
				start = g.since
			}
			excluded := covered(ex, start, r.to)
			if g.since.IsZero() || r.to.Sub(start)-excluded < stats.MinHistory {
				continue
			}
			if g.changed > 0 {
				// A series of the object changed: only within the spans known
				// to be abnormal may it stay constant.
				ok, err := r.constantOutside(ctx, name, g.obj, ex, g.series+g.changed)
				if err != nil {
					return nil, err
				}
				if !ok {
					continue
				}
			}
			v := Median(values)
			pr := stats.Profile{Object: firetest.Object{Cluster: r.cluster, Kind: g.obj.Kind, Namespace: g.obj.Namespace, Name: g.obj.Name},
				WatchedFor: stats.WatchedNamespace, Metric: name, Query: withPods([]*labels.Matcher{labels.MustNewMatcher(labels.MatchEqual, labels.MetricName, name)}, g.obj),
				Kind: stats.ProfileConstant, Counter: strings.HasSuffix(name, "_total"), Constant: &v, Median: v, Min: v, Max: v, Low: v, High: v,
				HistoryStart: start, HistoryEnd: r.to, Series: g.series, Exclusions: ex, Excluded: excluded}
			out = append(out, pr)
		}
		if len(out) >= r.limit {
			break
		}
	}
	return out, nil
}

// constantSeries is a metric's series on an object, for its constant
// profile: the last values of those that never changed, and how many did.
type constantSeries struct {
	obj     firetest.Object
	values  []float64
	series  int
	changed int
	// first is the least of the series' keys; short says not all of them
	// could be read.
	first string
	short bool
	// since is when the object first had the metric in the history, to
	// within constantSince.
	since time.Time
}

// constantSince is the step at which the start of a constant's history is
// looked for.
const constantSince = time.Hour

// eachConstant asks a query of a namespace's metric now, whole, and gives
// its series by object, an object's in one or more pieces.
func (r *run) eachConstant(ctx context.Context, namespace, metric, query string, use func(obj firetest.Object, list []metrics.Series, short bool)) error {
	var failed error
	kept, of, err := askWhole(ctx, r.q, query, ByPod, r.to, func(list []metrics.Series, short bool) {
		groups, err := r.group(ctx, ByPod, list)
		if err != nil {
			failed = err
			return
		}
		for _, g := range groups {
			use(g.obj, g.series, short)
		}
	})
	if err = cmp.Or(err, failed); err != nil {
		return err
	}
	r.short(namespace, metric, kept, of)
	return nil
}

// errMoved ends a read of a constant's series at the first that moved.
var errMoved = errors.New("the series moved")

// constantOutside says whether a metric's series on an object, so many,
// kept one value each over the history outside the spans.
func (r *run) constantOutside(ctx context.Context, name string, obj firetest.Object, spans []stats.Span, series int) (bool, error) {
	if len(spans) == 0 {
		return false, nil
	}
	narrowed := withPods([]*labels.Matcher{labels.MustNewMatcher(labels.MatchEqual, labels.MetricName, name)}, obj)
	p := &part{r: r, by: ByPod, namespace: obj.Namespace, query: fmt.Sprintf(`min_over_time(%s[%s])`, narrowed, lookback(Step))}
	sh := everything()
	if series > pieceSeries {
		// More series than one answer keeps, whatever its span: some pods'
		// at a time.
		pods, err := r.pods(ctx, obj.Namespace)
		if err != nil {
			return false, err
		}
		p.known = map[string][]string{obj.Namespace: pods}
		var own []string
		for _, pod := range pods {
			if wl, ok, err := r.objectOf(ctx, ByPod, map[string]string{"namespace": obj.Namespace, "pod": pod}); err != nil {
				return false, err
			} else if ok && keyText(wl) == keyText(obj) {
				own = append(own, pod)
			}
		}
		sh = &shard{names: series, filters: p.filters(obj.Namespace, own, max(1, pieceSeries*len(own)/series))}
	}
	values := map[string]map[float64]bool{}
	for _, fn := range []string{"min_over_time", "max_over_time"} {
		err := p.read(ctx, fmt.Sprintf(`%s(%s[%s])`, fn, narrowed, lookback(Step)), sh, maxPoints, func(list []metrics.Series) error {
			for _, s := range list {
				k := seriesKey(s.Labels)
				if values[k] == nil {
					values[k] = map[float64]bool{}
				}
				for _, p := range outside(s.Points, spans) {
					if values[k][p.V] = true; len(values[k]) > 1 {
						return errMoved
					}
				}
			}
			return nil
		})
		if errors.Is(err, errMoved) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	return len(values) > 0, nil
}

// seriesKey names a series by its labels.
func seriesKey(ls map[string]string) string {
	keys := make([]string, 0, len(ls))
	for k := range ls {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + ls[k] + ",")
	}
	return b.String()
}
