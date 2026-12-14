package profiles

import (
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
// not renewed in three passes goes; past the cap the rest are counted.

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
	// Renewed is how many passes a profile may go without being renewed:
	// one not renewed in that many is removed.
	Renewed = 3
	// StaleAfter is how long a pass may run before another replica takes
	// it for one whose replica stopped.
	StaleAfter = 6 * time.Hour
	// maxExclusions bounds the spans a profile lists.
	maxExclusions = 100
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
	// Cases are the cases open on objects over a span (part E's
	// ObservationCases.Spans); nil is none.
	Cases func(ctx context.Context, cluster string, objs []firetest.Object, from, to time.Time) ([]stats.Span, error)
	// Changes are the planned changes of a cluster over a span, from
	// kube-state-metrics' history (part D's past changes); nil is none.
	// Each is extended by planned.Settle.
	Changes func(ctx context.Context, q firetest.Querier, cluster string, from, to time.Time) ([]ObjectSpan, error)
	// Reach is the oldest moment a cluster's store holds (part R); false
	// when it is not known, and the history is then History.
	Reach  func(ctx context.Context, cluster string) (time.Time, bool)
	Now    func() time.Time
	Logger *slog.Logger
	// cap is the cap in a test of this package; 0 is Cap.
	cap int
}

// Passer runs the nightly pass.
type Passer struct {
	o PassOptions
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
	abnormal []ObjectSpan
}

// Run is the nightly pass on a cluster. It returns the pass as kept, and
// an error only where the pass could not begin (no source, the store or
// the database away); an item that could not be read makes the pass
// partial, and says why.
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
	r := &run{p: p, cluster: cluster, q: &counting{q: q}, scrape: scrape, now: now}
	r.to = now.Truncate(Step)
	r.from = r.to.Add(-History)
	if o.Reach != nil {
		if oldest, ok := o.Reach(ctx, cluster); ok && oldest.After(r.from) {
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
	tasks, err := r.tasks(ctx)
	if err != nil {
		pass.Queries = int(r.q.n.Load())
		return end(PassFailed, err.Error())
	}
	if err := r.spans(ctx); err != nil {
		pass.Queries = int(r.q.n.Load())
		return end(PassFailed, "the spans known to be abnormal cannot be read: "+err.Error())
	}
	r.each(ctx, tasks)

	// The cap, in the tasks' order: the catalogue, the signatures'
	// metrics, the watched namespaces' constant series (decision 13).
	limit := Cap
	if o.cap > 0 {
		limit = o.cap
	}
	var kept []stats.Profile
	var failed []string
	done := 0
	for _, t := range tasks {
		if t.err != nil {
			failed = append(failed, t.name()+": "+t.err.Error())
			continue
		}
		done++
		for _, pr := range t.out {
			if len(kept) >= limit {
				pass.Capped++
				continue
			}
			pr.PassID, pr.ProfiledAt = pass.ID, now
			pr.Object.Cluster = cluster
			kept = append(kept, pr)
		}
	}
	pass.Queries = int(r.q.n.Load())
	if done == 0 && len(tasks) > 0 {
		return end(PassFailed, firstOf(failed))
	}
	if err := o.Store.Upsert(ctx, kept); err != nil {
		return end(PassFailed, "the profiles cannot be kept: "+err.Error())
	}
	pass.Profiled = len(kept)
	// A profile not renewed in three passes goes: one last worked out
	// before the earlier of the two passes before this one.
	if before, err := o.Store.Passes(ctx, cluster, Renewed-1); err != nil {
		o.Logger.Warn("the passes before cannot be read: no profile is removed", "cluster", cluster, "err", err)
	} else if len(before) == Renewed-1 {
		n, err := o.Store.Remove(ctx, cluster, before[len(before)-1].Started)
		if err != nil {
			o.Logger.Warn("the profiles not renewed cannot be removed", "cluster", cluster, "err", err)
		}
		pass.Removed = n
	}
	if len(failed) > 0 {
		return end(PassPartial, strings.Join(failed, "; "))
	}
	return end(PassDone, "")
}

func firstOf(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return list[0]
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
	res, err := r.q.Query(ctx, fmt.Sprintf(`count by (namespace) (last_over_time(kube_pod_info[%s]))`, lookback(r.to.Sub(r.from))), r.to)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range res.Series {
		if ns := s.Labels["namespace"]; ns != "" {
			out = append(out, ns)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// spans reads what is known to be abnormal over the history once: the
// console's records and the planned changes, each change extended by
// planned.Settle.
func (r *run) spans(ctx context.Context) error {
	o := r.p.o
	if o.Abnormal != nil {
		list, err := o.Abnormal(ctx, r.cluster, r.from, r.to)
		if err != nil {
			return err
		}
		r.abnormal = append(r.abnormal, list...)
	}
	if o.Changes != nil {
		list, err := o.Changes(ctx, r.q, r.cluster, r.from, r.to)
		if err != nil {
			return err
		}
		for _, c := range list {
			c.Span.Reason = stats.SpanChange
			c.Span.To = c.Span.To.Add(planned.Settle)
			r.abnormal = append(r.abnormal, c)
		}
	}
	return nil
}

// each runs the tasks, InFlight at a time; each keeps its own result.
func (r *run) each(ctx context.Context, tasks []*task) {
	sem := make(chan struct{}, InFlight)
	var wg sync.WaitGroup
	for _, t := range tasks {
		if ctx.Err() != nil {
			t.err = ctx.Err()
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(t *task) {
			defer wg.Done()
			defer func() { <-sem }()
			switch {
			case t.item != nil:
				t.out, t.err = r.item(ctx, *t.item, t.namespace)
			case t.signature != nil:
				t.out, t.err = r.signature(ctx, *t.signature)
			default:
				t.out, t.err = r.constants(ctx, t.namespace)
			}
		}(t)
	}
	wg.Wait()
}

// objectSeries is an object's series over the history.
type objectSeries struct {
	obj    firetest.Object
	series []metrics.Series
	// address is a node's, for its query.
	address string
}

// group ties each series of an answer to its object, by what the item's
// series are labelled by.
func (r *run) group(ctx context.Context, by string, list []metrics.Series) ([]*objectSeries, error) {
	byKey := map[string]*objectSeries{}
	var order []string
	add := func(obj firetest.Object, s metrics.Series, address string) {
		k := obj.Kind + "/" + obj.Namespace + "/" + obj.Name
		g, ok := byKey[k]
		if !ok {
			g = &objectSeries{obj: obj, address: address}
			byKey[k] = g
			order = append(order, k)
		}
		g.series = append(g.series, s)
	}
	for _, s := range list {
		ls := s.Labels
		switch by {
		case ByPod:
			ns, pod := ls["namespace"], ls["pod"]
			if ns == "" || pod == "" {
				continue
			}
			r.ownersMu.Lock()
			err := r.owners.Learn(ctx, ns)
			wl, ok := r.owners.Workload(ns, pod)
			r.ownersMu.Unlock()
			if err != nil {
				return nil, err
			}
			if ok {
				add(wl, s, "")
			}
		case ByClaim:
			if ns, c := ls["namespace"], ls["persistentvolumeclaim"]; ns != "" && c != "" {
				add(firetest.Object{Kind: "PersistentVolumeClaim", Namespace: ns, Name: c}, s, "")
			}
		case ByInstance:
			node := ls["node"]
			if node == "" {
				r.ownersMu.Lock()
				n, err := r.owners.Node(ctx, ls["instance"])
				r.ownersMu.Unlock()
				if err != nil {
					return nil, err
				}
				node = n
			}
			if node != "" {
				add(firetest.Object{Kind: "Node", Name: node, Node: node}, s, hostOf(ls["instance"]))
			}
		}
	}
	out := make([]*objectSeries, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	return out, nil
}

// rangeOf asks a query over the history at the pass's step.
func (r *run) rangeOf(ctx context.Context, query string, from time.Time, step time.Duration) ([]metrics.Series, error) {
	res, err := r.q.QueryRange(ctx, query, metrics.Range{Start: from, End: r.to, Step: step})
	if err != nil {
		return nil, err
	}
	if len(res.Cut) > 0 {
		return nil, fmt.Errorf("the store's answer was cut: %s", strings.Join(res.Cut, "; "))
	}
	return res.Series, nil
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
	series, err := r.rangeOf(ctx, hist, r.from, Step)
	if err != nil {
		return nil, err
	}
	groups, err := r.group(ctx, it.By, series)
	if err != nil || len(groups) == 0 {
		return nil, err
	}
	limits, err := r.limits(ctx, it, namespace)
	if err != nil {
		return nil, err
	}
	cycles, err := r.cycles(ctx, it, query, groups)
	if err != nil {
		return nil, err
	}
	var out []stats.Profile
	for _, g := range groups {
		k := keyText(g.obj)
		pr, err := r.profile(ctx, g, it.Counter, func(points []metrics.Point) (bool, float64, error) {
			return r.constantOver(ctx, query, points)
		})
		if err != nil {
			return nil, err
		}
		pr.WatchedFor, pr.CatalogueKey, pr.Metric = stats.WatchedCatalogue, it.Key, it.Metric
		pr.Query = ObjectQuery(it, g.obj, g.address)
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
	return out, nil
}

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
	res, err := r.q.Query(ctx, Fill(it.LimitQuery, namespace), r.to)
	if err != nil {
		return nil, err
	}
	groups, err := r.group(ctx, it.By, res.Series)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		best := math.Inf(-1)
		for _, s := range g.series {
			for _, p := range s.Points {
				if p.V > best && !math.IsNaN(p.V) {
					best = p.V
				}
			}
		}
		if best > 0 && !math.IsInf(best, 0) {
			out[keyText(g.obj)] = best
		}
	}
	return out, nil
}

// cycles are each object's cycle, the median of its series' cycles over
// the last day at the scrape step (decisions 5 and 12), for an item whose
// tests read the floors; none without the statistics' Cycle.
func (r *run) cycles(ctx context.Context, it Item, query string, groups []*objectSeries) (map[string]time.Duration, error) {
	out := map[string]time.Duration{}
	cycle := r.p.o.Cycle
	if cycle == nil || !(it.Runs(stats.FindingRisingFloor) || it.Runs(stats.FindingFlatTop) || it.Runs(stats.FindingNotComingBack)) {
		return out, nil
	}
	step := max(r.scrape, CycleWindow/(firetest.MaxPoints-1))
	from := r.to.Add(-CycleWindow)
	if from.Before(r.from) {
		from = r.from
	}
	perObject := map[string][]time.Duration{}
	// The pods' series of the last day are asked a few pods at a time, so
	// that an answer stays within the client's points.
	if it.By == ByPod {
		pods := map[string][]string{}
		var nss []string
		for _, g := range groups {
			for _, s := range g.series {
				ns, pod := s.Labels["namespace"], s.Labels["pod"]
				if _, ok := pods[ns]; !ok {
					nss = append(nss, ns)
				}
				pods[ns] = append(pods[ns], pod)
			}
		}
		for _, ns := range nss {
			for _, chunk := range chunked(uniqueSorted(pods[ns]), batch) {
				narrowed := strings.ReplaceAll(query, fmt.Sprintf("namespace=%q", ns), fmt.Sprintf("namespace=%q,%s", ns, OneOf("pod", chunk)))
				series, err := r.rangeOf(ctx, narrowed, from, step)
				if err != nil {
					return nil, err
				}
				gs, err := r.group(ctx, it.By, series)
				if err != nil {
					return nil, err
				}
				for _, g := range gs {
					for _, s := range g.series {
						if c, ok := cycle(s.Points, step); ok && c > 0 {
							perObject[keyText(g.obj)] = append(perObject[keyText(g.obj)], c)
						}
					}
				}
			}
		}
	} else {
		series, err := r.rangeOf(ctx, query, from, step)
		if err != nil {
			return nil, err
		}
		gs, err := r.group(ctx, it.By, series)
		if err != nil {
			return nil, err
		}
		for _, g := range gs {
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

// profile works out one object's profile from its series: pooled, the
// abnormal spans left out, classified; constant only when its least and
// greatest values over the history, outside those spans, are one.
func (r *run) profile(ctx context.Context, g *objectSeries, counter bool, constant func([]metrics.Point) (bool, float64, error)) (stats.Profile, error) {
	ex, err := r.exclusions(ctx, g.obj)
	if err != nil {
		return stats.Profile{}, err
	}
	pooled := Pool(g.series)
	kept := outside(pooled, ex)
	pr := r.p.o.Classify(kept, Step, counter, ex, r.to)
	pr.Object = firetest.Object{Cluster: r.cluster, Kind: g.obj.Kind, Namespace: g.obj.Namespace, Name: g.obj.Name}
	if g.obj.Kind == "Node" {
		pr.Object.Namespace = ""
	}
	pr.Counter = counter
	pr.HistoryStart, pr.HistoryEnd = r.from, r.to
	if len(pooled) > 0 {
		pr.HistoryStart = pooled[0].T
	}
	pr.Series, pr.Samples = len(g.series), samples(g.series)
	pr.Exclusions = ex
	pr.Excluded = covered(ex, r.from, r.to)
	if len(kept) > 0 && pr.Kind != stats.ProfileTooLittleHistory && flat(kept) {
		// The averages are one value: the least and greatest samples over
		// the history say whether it truly is constant.
		ok, v, err := constant(kept)
		if err != nil {
			return stats.Profile{}, err
		}
		if ok {
			pr.Kind, pr.Constant = stats.ProfileConstant, &v
			pr.Median, pr.Min, pr.Max, pr.Low, pr.High, pr.MAD = v, v, v, v, v, 0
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

// constantOver says whether a query's least and greatest samples over the
// span of points are one, and its value.
func (r *run) constantOver(ctx context.Context, query string, points []metrics.Point) (bool, float64, error) {
	lo, err := Over(query, "min_over_time", Step)
	if err != nil {
		return false, 0, err
	}
	hi, err := Over(query, "max_over_time", Step)
	if err != nil {
		return false, 0, err
	}
	from := points[0].T
	keep := map[int64]bool{}
	for _, p := range points {
		keep[p.T.UnixMilli()] = true
	}
	values := map[float64]bool{}
	for _, q := range []string{lo, hi} {
		ss, err := r.rangeOf(ctx, q, from, Step)
		if err != nil {
			return false, 0, err
		}
		for _, s := range ss {
			for _, p := range s.Points {
				if keep[p.T.UnixMilli()] {
					values[p.V] = true
				}
			}
		}
	}
	if len(values) != 1 {
		return false, 0, nil
	}
	for v := range values {
		return true, v, nil
	}
	return false, 0, nil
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
// its planned changes, and its cases (part E).
func (r *run) exclusions(ctx context.Context, obj firetest.Object) ([]stats.Span, error) {
	var out []stats.Span
	for _, a := range r.abnormal {
		if Concerns(obj, a.Object, a.Span.Reason) {
			out = append(out, clip(a.Span, r.from, r.to))
		}
	}
	if f := r.p.o.Cases; f != nil {
		o := obj
		o.Cluster = r.cluster
		list, err := f(ctx, r.cluster, []firetest.Object{o}, r.from, r.to)
		if err != nil {
			return nil, err
		}
		for _, s := range list {
			s.Reason = stats.SpanCase
			out = append(out, clip(s, r.from, r.to))
		}
	}
	out = slices.DeleteFunc(out, func(s stats.Span) bool { return !s.To.After(s.From) && s.From.IsZero() })
	sort.SliceStable(out, func(i, j int) bool { return out[i].From.Before(out[j].From) })
	if len(out) > maxExclusions {
		out = out[len(out)-maxExclusions:]
	}
	return out, nil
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
	ms, err := promParser.ParseMetricSelector(s.Metric)
	if err != nil {
		return nil, fmt.Errorf("the metric %q is not a selector: %w", s.Metric, err)
	}
	name := ""
	for _, m := range ms {
		if m.Name == labels.MetricName && m.Type == labels.MatchEqual {
			name = m.Value
		}
	}
	if name == "" {
		return nil, fmt.Errorf("the metric %q names no metric", s.Metric)
	}
	if s.Namespace != "" {
		ms = append(ms, labels.MustNewMatcher(labels.MatchEqual, "namespace", s.Namespace))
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
		series, err := r.rangeOf(ctx, hist, r.from, Step)
		if err != nil {
			return nil, err
		}
		groups, err := r.group(ctx, x.by, series)
		if err != nil {
			return nil, err
		}
		for _, g := range groups {
			query := x.query
			if x.by == ByPod {
				query = strings.Replace(query, sel, withPods(ms, g.obj), 1)
			}
			pr, err := r.profile(ctx, g, counter, func(points []metrics.Point) (bool, float64, error) {
				return r.constantOver(ctx, query, points)
			})
			if err != nil {
				return nil, err
			}
			pr.WatchedFor, pr.Metric, pr.Query = stats.WatchedSignature, name, query
			out = append(out, pr)
		}
		if len(out) > 0 {
			break
		}
	}
	return out, nil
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
	res, err := r.q.Query(ctx, fmt.Sprintf(`count by (__name__) ({%s})`, ns), r.to)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, s := range res.Series {
		if n := s.Labels[labels.MetricName]; n != "" && !metrics.IsCatalogued(n) && !strings.Contains(n, ":") {
			names = append(names, n)
		}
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
		still, err := r.q.Query(ctx, fmt.Sprintf(`%s unless changes(%s[%s]) > 0`, sel, sel, look), r.to)
		if err != nil {
			return nil, err
		}
		moved, err := r.q.Query(ctx, fmt.Sprintf(`changes(%s[%s]) > 0`, sel, look), r.to)
		if err != nil {
			return nil, err
		}
		stillGroups, err := r.group(ctx, ByPod, still.Series)
		if err != nil {
			return nil, err
		}
		movedGroups, err := r.group(ctx, ByPod, moved.Series)
		if err != nil {
			return nil, err
		}
		changed := map[string]bool{}
		for _, g := range movedGroups {
			changed[keyText(g.obj)] = true
		}
		for _, g := range stillGroups {
			k := keyText(g.obj)
			var values []float64
			for _, s := range g.series {
				if len(s.Points) > 0 {
					values = append(values, s.Points[len(s.Points)-1].V)
				}
			}
			if len(values) == 0 {
				continue
			}
			ex, err := r.exclusions(ctx, g.obj)
			if err != nil {
				return nil, err
			}
			if changed[k] {
				// A series of the object changed: only within the spans known
				// to be abnormal may it stay constant.
				ok, err := r.constantOutside(ctx, name, g.obj, ex)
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
				HistoryStart: r.from, HistoryEnd: r.to, Series: len(g.series), Exclusions: ex, Excluded: covered(ex, r.from, r.to)}
			out = append(out, pr)
		}
		if len(out) >= Cap {
			break
		}
	}
	return out, nil
}

// constantOutside says whether a metric's series on an object kept one
// value each over the history outside the spans.
func (r *run) constantOutside(ctx context.Context, name string, obj firetest.Object, spans []stats.Span) (bool, error) {
	if len(spans) == 0 {
		return false, nil
	}
	narrowed := withPods([]*labels.Matcher{labels.MustNewMatcher(labels.MatchEqual, labels.MetricName, name)}, obj)
	lo, err := r.rangeOf(ctx, fmt.Sprintf(`min_over_time(%s[%s])`, narrowed, lookback(Step)), r.from, Step)
	if err != nil {
		return false, err
	}
	hi, err := r.rangeOf(ctx, fmt.Sprintf(`max_over_time(%s[%s])`, narrowed, lookback(Step)), r.from, Step)
	if err != nil {
		return false, err
	}
	values := map[string]map[float64]bool{}
	for _, ss := range [][]metrics.Series{lo, hi} {
		for _, s := range ss {
			k := seriesKey(s.Labels)
			if values[k] == nil {
				values[k] = map[float64]bool{}
			}
			for _, p := range outside(s.Points, spans) {
				values[k][p.V] = true
			}
		}
	}
	for _, v := range values {
		if len(v) > 1 {
			return false, nil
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
