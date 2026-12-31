package lestrade

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The profile tests of the steady and slow lanes (decisions 15 to 21,
// 33) ---
//
// Each lane asks the store a few queries that cover every object at once
// (a catalogue item over the cluster, its floors one query per cycle's
// bucket, its limit), ties each series to its object as the profiles do,
// and runs the statistics' tests (part A's stats.Tests) on each object
// with its profile, where it has one. A change under way on the object
// holds the tests' judgement; after one, they read only the data since it,
// and the finding names it (decision 21).

// The lanes' windows and step.
const (
	// laneStep is the step of an object's points: the steady lane's
	// interval (the contract's "the object's series at the lane's step").
	laneStep = 5 * time.Minute
	// steadyWindow is the least a steady look reads; slowWindow what a
	// slow look reads; maxWindow the most either does.
	steadyWindow = 6 * time.Hour
	slowWindow   = 24 * time.Hour
	maxWindow    = 24 * time.Hour
	// noCycle is the floor's span of a series with no cycle (decision 5).
	noCycle = 30 * time.Minute
	// StaleAfter is how long an object's series may have no point before a
	// look takes it as stopped (MX-55): three of the lane's steps, so a
	// scrape or two missed is not enough. Its earlier points are then no
	// ground for a finding: a Deployment scaled to zero kept the window's
	// old points for hours, and with them an anomaly raised and a case
	// opened on a workload with no pods.
	StaleAfter = 3 * laneStep
)

// cycleBuckets are the spans a cycle is rounded up to, so that the lanes
// ask one floor query per bucket (decision 5).
var cycleBuckets = []time.Duration{5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 20 * time.Minute, 30 * time.Minute,
	time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour}

// Bucket is a cycle rounded up to its bucket; noCycle for none.
func Bucket(cycle time.Duration) time.Duration {
	if cycle <= 0 {
		return noCycle
	}
	for _, b := range cycleBuckets {
		if cycle <= b {
			return b
		}
	}
	return cycleBuckets[len(cycleBuckets)-1]
}

// laneTests are the tests a lane runs: trend-to-limit on the slow lane,
// the others on the steady one.
func laneTests(lane string, tests []string) []string {
	var out []string
	for _, t := range tests {
		if (t == stats.FindingTrendToLimit) == (lane == LaneSlow) {
			out = append(out, t)
		}
	}
	return out
}

// subject is what a lane evaluates on a cluster: a catalogue item, the
// profiles of a metric a signature names, or a signature whose detector
// is a profile test.
type subject struct {
	// check names a finding of a test (an item's key; metric.<test> for a
	// signature's metric; the signature's check).
	check func(test string) string
	title string
	// metric is the metric's name, query the series over every object
	// at once, by what they are labelled by (a profiles.By constant).
	metric, query, by string
	counter           bool
	// tests are the tests to run; testsFor, when set, narrows them for an
	// object by its profile.
	tests    []string
	testsFor func(p *stats.Profile) []string
	// limitQuery is the limit's series (none for ""), limitBelow says it
	// is fallen toward (0 when there is no query), limitText names it.
	limitQuery, limitText string
	limitBelow            bool
	unit                  string
	// item is the catalogue's, for an object's own query; nil for
	// another.
	item *profiles.Item
	// profiles are the cluster's profiles of the subject, by object;
	// onlyProfiled leaves out the objects with none.
	profiles     map[string]stats.Profile
	onlyProfiled bool
	// appliesKind keeps the objects of one kind (a signature's).
	appliesKind string
	// companionQuery is the workload's other metric over every object at
	// once, by the same labels, and companionName names it: vCPU for
	// memory, threads, sockets and open files, memory for vCPU (MX-61,
	// MX-63, MX-80); "" for none.
	companionQuery, companionName string
	// restartsQuery are its pods' restarts, a counter by pod, for the leak
	// test's sawtooth (MX-63); "" for none.
	restartsQuery string
}

// found is a test's finding on an object.
type found struct {
	obj     firetest.Object
	f       stats.Finding
	profile *stats.Profile
	subj    *subject
	// series is the object's own series as its row draws it, from what the
	// lane read for the tests (drawnSeries; MX-52); nil for none.
	series []metrics.Point
}

// objKey names an object in a look's maps.
func objKey(o firetest.Object) string { return o.Kind + "/" + o.Namespace + "/" + o.Name }

// laneLook is one lane's look at one cluster: what it read once.
type laneLook struct {
	w       *Watch
	c       Cluster
	q       firetest.Querier
	scrape  time.Duration
	now     time.Time
	lane    string
	owners  *profiles.Owners
	changes []profiles.ObjectSpan
	read    bool
	// spaces are the cluster's namespaces, read once when a subject is
	// asked a namespace at a time.
	spaces     []string
	spacesRead bool
	// reach is the store's oldest moment, read once (reachKnown it is
	// known); seasonal counts the objects whose earlier seasons were read
	// (seasonalPerLook).
	reach                 time.Time
	reachRead, reachKnown bool
	seasonal              int
	// taken counts the objects of the kind a signature applies to.
	taken int
	// stale are the object and check pairs (staleKey) whose series had no
	// point in the last StaleAfter, which the look judged nothing on;
	// fresh says some series of the look had one, so the store is current
	// (MX-55). The lane's subjects are evaluated one after the other.
	stale map[string]bool
	fresh bool
	// levels are, for an object's leak check (staleKey), the highest of
	// its pods' levels over the last LeakLevelOver: an open leak stays
	// open while it holds at what was found (leakHolds; MX-63).
	levels map[string]float64
	// th are the detection's thresholds, read once at the look's start
	// (MX-60 to MX-65); the zero value is stats.DefaultThresholds.
	th stats.Thresholds
	// less are the checks made less sensitive from what people dismissed,
	// by check and object (sensitivity.go).
	less map[string]LessSensitive
	// pooledRead are the series read for what else a workload did, by
	// query and window, each object's pooled: the vCPU of memory, threads,
	// sockets and open files is read once a look.
	pooledRead map[string]map[string][]metrics.Point
	// restartsRead are when each object's pods restarted, by the query and
	// the window: the leak tests of memory, threads, sockets and open files
	// share them.
	restartsRead map[string]map[string][]time.Time
	// What the look could not judge, for the ending of what it did not
	// find: judged are the object, check and metric (judgeKey) it judged;
	// held those a planned change is under way on, or has just been, with
	// too little data since it, and those whose floors a cut left out;
	// unread the checks and metrics (readKey)
	// whose series were not all read. short says that an answer was cut
	// since it was last cleared.
	judged, held, unread map[string]bool
	short                bool
}

// readKey names a check's series for laneLook.unread; judgeKey an object's
// for laneLook.judged and held. A signature's metrics share their checks
// (metric.level-shift), so the metric is part of both.
func readKey(check, metric string) string { return check + "|" + metric }

func judgeKey(o firetest.Object, check, metric string) string {
	return objKey(o) + "|" + readKey(check, metric)
}

func mark(m *map[string]bool, k string) {
	if *m == nil {
		*m = map[string]bool{}
	}
	(*m)[k] = true
}

// regrow is how long after a change an object's series are too short to
// say that an anomaly of it is over: a pod's first minutes, and the least
// points a level or a trend is read from.
const regrow = stats.LevelWarmUp + stats.TrendMinPoints*laneStep

// unjudgedFor is how long an anomaly no look can judge stays open, from
// when it was last found: a workload scaled again and again, or beyond
// every answer's cut, then ends as no data.
const unjudgedFor = maxWindow

// unjudged says whether the look could not judge what an open anomaly is
// about: a change on its object is under way or just over, or its object
// was missing from an answer that was cut or failed. Such a look says
// nothing of whether the anomaly is over.
func (l *laneLook) unjudged(a Anomaly) bool {
	k := judgeKey(a.Object, a.Check, a.Finding.Metric)
	if l.judged[k] || l.stale[staleKey(a.Object, a.Check)] {
		return false
	}
	return l.held[k] || l.unread[readKey(a.Check, a.Finding.Metric)]
}

// staleKey names an object's check for laneLook.stale.
func staleKey(o firetest.Object, check string) string { return objKey(o) + "|" + check }

// stopped says whether an open anomaly's series stopped: its object's
// check was stale in this look while the store was current (MX-55).
func (l *laneLook) stopped(a Anomaly) bool { return l.fresh && l.stale[staleKey(a.Object, a.Check)] }

// LeakLevelOver is the span an open leak's level is read over, for
// leakHolds: the last 15 minutes, as a level shift is held.
const LeakLevelOver = 15 * time.Minute

// keepLevel keeps the highest of an object's pods' median levels over the
// last LeakLevelOver, for its leak check.
func (l *laneLook) keepLevel(obj firetest.Object, check string, series []metrics.Series) {
	top, ok := 0.0, false
	for _, s := range series {
		var vs []float64
		for _, p := range s.Points {
			if !p.T.Before(l.now.Add(-LeakLevelOver)) {
				vs = append(vs, p.V)
			}
		}
		if len(vs) == 0 {
			continue
		}
		if m := stats.Median(vs); !ok || m > top {
			top, ok = m, true
		}
	}
	if !ok {
		return
	}
	if l.levels == nil {
		l.levels = map[string]float64{}
	}
	l.levels[staleKey(obj, check)] = top
}

// leakHolds says whether an open leak is still where it was found: a leak
// does not heal (the owner, December 21, 2026), it rises to a ceiling and
// stays there, so it is not ended while one of its pods stays within
// DipShare of the level it was last found at, even once its climb has
// left the lane's window and the test no longer finds it. It ends when
// that pod falls back: restarted, killed or mended (MX-63).
func (l *laneLook) leakHolds(a Anomaly) bool {
	if a.Finding.Kind != stats.FindingLeak || a.Finding.Value <= 0 {
		return false
	}
	v, ok := l.levels[staleKey(a.Object, a.Check)]
	return ok && v >= (1-l.thresholds().DipShare)*a.Finding.Value
}

// lastPoint is the newest moment of any of the series; false for none.
func lastPoint(series []metrics.Series) (time.Time, bool) {
	var last time.Time
	for _, s := range series {
		if n := len(s.Points); n > 0 && s.Points[n-1].T.After(last) {
			last = s.Points[n-1].T
		}
	}
	return last, !last.IsZero()
}

// newLaneLook starts a lane's look at a cluster.
func (w *Watch) newLaneLook(ctx context.Context, c Cluster, lane string, now time.Time) (*laneLook, error) {
	q, scrape, err := w.querier(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	if scrape <= 0 {
		scrape = firetest.DefaultScrape
	}
	var cache platform.Source
	if w.o.Cache != nil {
		cache = w.o.Cache(c.ID)
	}
	return &laneLook{w: w, c: c, q: q, scrape: scrape, now: now, lane: lane, owners: profiles.NewOwners(q, cache, now, maxWindow), stale: map[string]bool{}}, nil
}

// pastChanges are the planned changes of the look's window, read once.
func (l *laneLook) pastChanges(ctx context.Context) []profiles.ObjectSpan {
	if l.read || l.w.o.Changes == nil {
		return l.changes
	}
	l.read = true
	list, err := l.w.o.Changes(ctx, l.q, l.c.ID, l.now.Add(-maxWindow), l.now)
	if err != nil {
		l.w.o.Logger.Debug("the changes of the window cannot be read: the tests read the whole window", "cluster", l.c.ID, "err", err)
		return nil
	}
	l.changes = list
	return list
}

// window is how far back a subject is read: on the steady lane enough for
// six of the longest cycle and three times the longest gap, at least six
// hours; on the slow lane a day; never more than a day.
func (l *laneLook) window(s *subject) time.Duration {
	if l.lane == LaneSlow {
		return slowWindow
	}
	w := steadyWindow
	for _, p := range s.profiles {
		w = max(w, 8*Bucket(p.Cycle), 3*p.LongestMedianGap+time.Hour)
	}
	return min(w, maxWindow)
}

// rangeOf asks a query over a window ending now, at a step.
func (l *laneLook) rangeOf(ctx context.Context, query string, window, step time.Duration) ([]metrics.Series, error) {
	series, cut, err := l.rangeCut(ctx, query, window, step)
	if err != nil {
		return nil, err
	}
	if len(cut) > 0 {
		l.short = true
		l.w.o.Logger.Warn("a lane's answer was cut: the objects beyond it are not evaluated", "cluster", l.c.ID, "cut", strings.Join(cut, "; "))
	}
	return series, nil
}

// rangeWhole asks a subject's query over a window ending now, at a step,
// with every series of it: a catalogue item's answer that the store's caps
// cut is asked again by parts of its pods' names, as the nightly pass asks
// it (MX-48). Another's, a signature's own query, is asked as it is
// written. What could not be read is logged.
func (l *laneLook) rangeWhole(ctx context.Context, s *subject, query string, window, step time.Duration) ([]metrics.Series, error) {
	if s.item == nil || s.by == "" {
		return l.rangeOf(ctx, query, window, step)
	}
	end := l.now.Truncate(step)
	list, short, err := profiles.WholeRange(ctx, l.q, query, s.by, metrics.Range{Start: end.Add(-window), End: end, Step: step})
	if short != "" {
		l.short = true
		l.w.o.Logger.Warn("a lane's answer was cut: the objects beyond it are not evaluated", "cluster", l.c.ID, "item", s.item.Key, "cut", short)
	}
	return list, err
}

// rangeCut asks a query over a window ending now, at a step, and says
// how the store's caps cut the answer (nothing when they did not).
func (l *laneLook) rangeCut(ctx context.Context, query string, window, step time.Duration) ([]metrics.Series, []string, error) {
	end := l.now.Truncate(step)
	res, err := l.q.QueryRange(ctx, query, metrics.Range{Start: end.Add(-window), End: end, Step: step})
	if err != nil {
		return nil, nil, err
	}
	return res.Series, res.Cut, nil
}

// namespaces are the cluster's, sorted: those the store has pods in over
// the look's window, read once a look (as the nightly pass reads them).
func (l *laneLook) namespaces(ctx context.Context) ([]string, error) {
	if l.spacesRead {
		return l.spaces, nil
	}
	res, err := l.q.Query(ctx, fmt.Sprintf(`count by (namespace) (last_over_time(kube_pod_info[%ds]))`, int(maxWindow.Seconds())), l.now)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, sr := range res.Series {
		if ns := sr.Labels["namespace"]; ns != "" {
			out = append(out, ns)
		}
	}
	slices.Sort(out)
	l.spaces, l.spacesRead = slices.Compact(out), true
	return l.spaces, nil
}

// byNamespace says a subject can be asked a namespace at a time: a
// catalogue item whose query names the namespace.
func byNamespace(s *subject) bool {
	return s.item != nil && strings.Contains(s.item.Query, "namespace=$namespace")
}

// in is a catalogue item's subject in one namespace.
func (s *subject) in(namespace string) *subject {
	c := *s
	c.query = profiles.Fill(s.item.Query, namespace)
	if s.item.LimitQuery != "" {
		c.limitQuery = profiles.Fill(s.item.LimitQuery, namespace)
	}
	if s.companionQuery != "" {
		c.companionQuery = profiles.Fill(companionItem(s.item.Key).Query, namespace)
	}
	if s.restartsQuery != "" {
		c.restartsQuery = profiles.Fill(restartsItem().Query, namespace)
	}
	return &c
}

// objectSeries are an object's series.
type objectSeries struct {
	obj    firetest.Object
	series []metrics.Series
}

// group ties series to their objects.
func (l *laneLook) group(ctx context.Context, by string, list []metrics.Series) (map[string]*objectSeries, []string, error) {
	out := map[string]*objectSeries{}
	var order []string
	for _, s := range list {
		ls := s.Labels
		var obj firetest.Object
		switch by {
		case profiles.ByPod:
			if ls["namespace"] == "" || ls["pod"] == "" {
				continue
			}
			if err := l.owners.Learn(ctx, ""); err != nil {
				return nil, nil, err
			}
			wl, ok := l.owners.Workload(ls["namespace"], ls["pod"])
			if !ok {
				continue
			}
			obj = wl
		case profiles.ByClaim:
			if ls["namespace"] == "" || ls["persistentvolumeclaim"] == "" {
				continue
			}
			obj = firetest.Object{Kind: "PersistentVolumeClaim", Namespace: ls["namespace"], Name: ls["persistentvolumeclaim"]}
		case profiles.ByInstance:
			node := ls["node"]
			if node == "" {
				n, err := l.owners.Node(ctx, ls["instance"])
				if err != nil {
					return nil, nil, err
				}
				node = n
			}
			if node == "" {
				continue
			}
			obj = firetest.Object{Kind: "Node", Name: node, Node: node}
		}
		obj.Cluster = l.c.ID
		k := objKey(obj)
		g, ok := out[k]
		if !ok {
			g = &objectSeries{obj: obj}
			out[k] = g
			order = append(order, k)
		}
		g.series = append(g.series, s)
	}
	return out, order, nil
}

// evaluate runs a subject's tests of the look's lane on each of its
// objects, and returns what fired: the first of an object's tests that
// fired, in the subject's order (one open anomaly a check and object).
//
// A catalogue item is asked over every namespace at once. When the store's
// caps cut that answer, the objects beyond the cut would never be
// evaluated: the item is asked again a namespace at a time, as the nightly
// pass asks it, and on that cluster it is asked so from then on.
func (l *laneLook) evaluate(ctx context.Context, s *subject) ([]found, error) {
	if len(laneTests(l.lane, s.tests)) == 0 {
		return nil, nil
	}
	split := byNamespace(s) && l.w.splits(l.c.ID, s.item.Key)
	if !split {
		out, cut, err := l.evaluateIn(ctx, s, byNamespace(s))
		if err != nil || !cut {
			return out, err
		}
		l.w.split(l.c.ID, s.item.Key)
		l.w.o.Logger.Info("a lane's answer over the cluster was cut: the item is asked a namespace at a time", "cluster", l.c.ID, "item", s.item.Key)
	}
	spaces, err := l.namespaces(ctx)
	if err != nil {
		return nil, err
	}
	var out []found
	for _, ns := range spaces {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		f, _, err := l.evaluateIn(ctx, s.in(ns), false)
		if err != nil {
			return nil, err
		}
		out = append(out, f...)
	}
	return out, nil
}

// evaluateIn runs a subject's tests on the objects of its query. When
// whole is set and the store's caps cut the answer, it evaluates nothing
// and says so (cut), for the caller to ask a namespace at a time;
// otherwise it reads the answer whole, in pieces where the caps cut it.
func (l *laneLook) evaluateIn(ctx context.Context, s *subject, whole bool) (out []found, cut bool, err error) {
	w := l.w
	tests := laneTests(l.lane, s.tests)
	window := l.window(s)
	l.short = false
	var series []metrics.Series
	if whole {
		var cuts []string
		if series, cuts, err = l.rangeCut(ctx, s.query, window, laneStep); err == nil && len(cuts) > 0 {
			return nil, true, nil
		}
	} else {
		series, err = l.rangeWhole(ctx, s, s.query, window, laneStep)
	}
	if err != nil {
		return nil, false, err
	}
	groups, order, err := l.group(ctx, s.by, series)
	if err != nil {
		return nil, false, err
	}
	limits, err := l.limits(ctx, s)
	if err != nil {
		return nil, false, err
	}
	// The objects beyond a cut are not judged in this look.
	if l.short {
		for _, t := range tests {
			mark(&l.unread, readKey(s.check(t), s.metric))
		}
	}
	l.short = false
	leak := slices.Contains(tests, stats.FindingLeak)
	needFloors := leak || slices.Contains(tests, stats.FindingRisingFloor) || slices.Contains(tests, stats.FindingTrendToLimit) || slices.Contains(tests, stats.FindingNotComingBack)
	floors := map[string]*objectSeries{}
	// A leak's climb and the ceiling after it are read over the longest
	// window, a day: it climbs for hours before it is one (MX-63).
	floorsWindow := window
	if leak {
		floorsWindow = maxWindow
	}
	if needFloors {
		if floors, err = l.floors(ctx, s, groups, floorsWindow); err != nil {
			return nil, false, err
		}
	}
	floorsCut := l.short
	// The pods' other metric and restarts, for the leak test (MX-63),
	// asked once for the subject, as its own series are. Without them the
	// test still runs: it then says the vCPU was not read, and knows of no
	// restart.
	var companion map[string][]metrics.Point
	var restarts map[string][]time.Time
	if leak && l.lane == LaneSteady {
		if companion, err = l.companion(ctx, s, floorsWindow); err != nil {
			l.w.o.Logger.Warn("the workloads' vCPU cannot be read for the leak test", "cluster", l.c.ID, "item", s.title, "err", err)
		}
		if restarts, err = l.restarts(ctx, s, floorsWindow); err != nil {
			l.w.o.Logger.Warn("the workloads' restarts cannot be read for the leak test", "cluster", l.c.ID, "item", s.title, "err", err)
		}
	}
	// A seasonal object's earlier seasons, for a departure (after M3).
	var earlier map[string][]metrics.Point
	var reach time.Time
	if slices.Contains(tests, stats.FindingSeasonalDeparture) {
		earlier = l.earlierSeasons(ctx, s, groups, order, window)
		if r, ok := l.storeReach(ctx); ok {
			reach = r
		}
	}
	for _, k := range order {
		g := groups[k]
		if !takesKind(s.appliesKind, g.obj) {
			continue
		}
		l.taken++
		var prof *stats.Profile
		if p, ok := s.profiles[k]; ok {
			prof = &p
		}
		if prof == nil && s.onlyProfiled {
			continue
		}
		mine := tests
		if s.testsFor != nil {
			mine = laneTests(l.lane, s.testsFor(prof))
		}
		// A series with no point lately is of an object that sends none
		// now: its old points say nothing of it (MX-55).
		if last, ok := lastPoint(g.series); !ok || l.now.Sub(last) > StaleAfter {
			for _, test := range mine {
				l.stale[staleKey(g.obj, s.check(test))] = true
			}
			continue
		}
		l.fresh = true
		// A change under way holds the tests' judgement (decision 21).
		if w.o.Planned != nil {
			if _, ok := w.o.Planned.UnderWay(ctx, g.obj, l.now); ok {
				for _, test := range mine {
					mark(&l.held, judgeKey(g.obj, s.check(test), s.metric))
				}
				continue
			}
		}
		points := profiles.Pool(g.series)
		if slices.Contains(mine, stats.FindingLeak) {
			l.keepLevel(g.obj, s.check(stats.FindingLeak), g.series)
		}
		peers := slices.Clone(g.series)
		var fl []metrics.Point
		var peerFloors []metrics.Series
		if f := floors[k]; f != nil {
			fl = profiles.Pool(f.series)
			peerFloors = slices.Clone(f.series)
		}
		var changes []stats.Span
		words := ""
		// Whether what this look does not find is over (unjudged): not
		// with the object's floors beyond a cut, nor just after a change.
		whole := !floorsCut || floors[k] != nil
		if c, ok := l.lastChange(ctx, g.obj); ok {
			since := c.Span.To.Add(planned.Settle)
			points, fl = after(points, since), after(fl, since)
			for i := range peers {
				peers[i].Points = after(peers[i].Points, since)
			}
			for i := range peerFloors {
				peerFloors[i].Points = after(peerFloors[i].Points, since)
			}
			// The change as the statistics take it: over, its end and
			// Settle (part A holds a test on one still under way).
			c.Span.To = since
			changes = append(changes, c.Span)
			words = changeWords(c.Span)
			whole = whole && !l.now.Before(since.Add(regrow))
		}
		judges := &l.judged
		if !whole {
			judges = &l.held
		}
		for _, test := range mine {
			mark(judges, judgeKey(g.obj, s.check(test), s.metric))
		}
		var limit *stats.Limit
		switch {
		case s.limitQuery != "":
			if v, ok := limits[k]; ok {
				limit = &stats.Limit{Value: v, Text: s.limitText, Below: s.limitBelow}
			}
		case s.limitBelow:
			limit = &stats.Limit{Value: 0, Text: s.limitText, Below: true}
		}
		// The profile's limit is for a subject that asks for none: where one
		// was asked and has no answer, the object has no limit now.
		if limit == nil && s.limitQuery == "" && prof != nil && prof.Limit != nil {
			l := *prof.Limit
			limit = &l
		}
		query := s.query
		if s.item != nil {
			query = profiles.ObjectQuery(*s.item, g.obj, l.owners.Address(g.obj.Name))
		}
		if prof != nil && prof.Query != "" {
			query = prof.Query
		}
		// The other tests read the floors over the window they always
		// did: the leak's longer ones would move where a pod is taken
		// to have started.
		shortFl := fl
		if floorsWindow > window {
			b := noCycle
			if prof != nil {
				b = Bucket(prof.Cycle)
			}
			shortFl = after(fl, l.now.Add(-max(window, 6*b)))
		}
		for _, test := range mine {
			fn := w.o.Tests[test]
			if fn == nil {
				continue
			}
			in := stats.Input{Object: g.obj, Metric: s.metric, Unit: s.unit, Query: query, Check: s.check(test), Points: points, Floors: shortFl, Peers: peers,
				Profile: prof, Limit: limit, Now: l.now, Scrape: l.scrape, Changes: changes, ChangeWords: words, Thresholds: l.th}
			if test == stats.FindingSeasonalDeparture {
				in.Earlier, in.Reach = earlier[k], reach
			}
			if test == stats.FindingLeak {
				in.Floors, in.PeerFloors = fl, peerFloors
				in.Companion, in.CompanionName, in.Restarts = companion[k], s.companionName, restarts[k]
			}
			in.LeastHere = l.leastHere(test, in)
			res := fn(in)
			w.count(func(c *dayCounts) { c.profiled++ })
			if res.State != stats.Fired || res.Finding == nil {
				continue
			}
			f := *res.Finding
			f.Kind, f.Check, f.Object = firstNonEmpty(f.Kind, test), s.check(test), g.obj
			f.Metric, f.Query = firstNonEmpty(f.Metric, s.metric), firstNonEmpty(f.Query, query)
			if f.Onset.IsZero() {
				f.Onset = l.now
			}
			if f.Window.From.IsZero() {
				f.Window = stats.Span{From: l.now.Add(-window), To: l.now}
			}
			if f.Limit == nil && limit != nil {
				f.Limit = limit
			}
			if f.CoincidesWith == "" {
				f.CoincidesWith = words
			}
			if f.Profile == "" && prof != nil {
				f.Profile = prof.Kind
			}
			// "N of M pods" for every workload finding (MX-64): the
			// tests that count the replicas themselves keep theirs.
			if f.Peers == nil && s.by == profiles.ByPod {
				f.Peers = stats.PeersShowing(f, currentSeries(peers, l.now))
			}
			counter := s.counter
			if prof != nil {
				counter = prof.Counter
			}
			out = append(out, found{obj: g.obj, f: f, profile: prof, subj: s, series: drawnSeries(g.series, counter, prof)})
			break
		}
	}
	if err := l.together(ctx, s, out, window, companion); err != nil {
		w.o.Logger.Debug("what the workloads' other metric did cannot be read", "cluster", l.c.ID, "item", s.title, "err", err)
	}
	return out, false, nil
}

// takesKind says whether a signature's applies_to kind ("" for any) takes
// an object as the profile tests see it: a pod is judged with its
// workload, its series pooled, so a signature on pods takes every
// workload, and one on ReplicaSets their Deployments.
func takesKind(kind string, obj firetest.Object) bool {
	switch {
	case kind == "" || strings.EqualFold(kind, obj.Kind):
		return true
	case strings.EqualFold(kind, "Pod"):
		return workloadResources[obj.Kind] != ""
	case strings.EqualFold(kind, "ReplicaSet"):
		return obj.Kind == "Deployment"
	}
	return false
}

// neverProfiled says a kind has no profile a test could judge it by
// (signatures.ProfileTestKind): a signature saved before the form refused
// it says so.
func neverProfiled(kind string) bool { return !signatures.ProfileTestKind(kind) }

// notOnKind is why such a signature is not evaluated.
func notOnKind(test, kind string) string {
	return fmt.Sprintf("the profile test %s cannot judge a %s, which has no profile", test, kind)
}

// after are the points at or after a moment.
func after(ps []metrics.Point, t time.Time) []metrics.Point {
	i := sort.Search(len(ps), func(i int) bool { return !ps[i].T.Before(t) })
	return ps[i:]
}

// lastChange is the latest planned change on an object within the window,
// over by now.
func (l *laneLook) lastChange(ctx context.Context, obj firetest.Object) (profiles.ObjectSpan, bool) {
	var best profiles.ObjectSpan
	ok := false
	for _, c := range l.pastChanges(ctx) {
		if !profiles.Concerns(obj, c.Object, "") || c.Span.To.After(l.now) {
			continue
		}
		if !ok || c.Span.To.After(best.Span.To) {
			best, ok = c, true
		}
	}
	return best, ok
}

// changeWords names a past change as a finding says it ("the rollout at
// 09:10 UTC"), in UTC, which the console shows in the zone picked (MX-83).
func changeWords(s stats.Span) string {
	what := firstNonEmpty(s.Ref, "the change")
	return fmt.Sprintf("%s at %s", what, stamp(s.From))
}

// limits are each object's limit now, the greatest of its series'.
func (l *laneLook) limits(ctx context.Context, s *subject) (map[string]float64, error) {
	out := map[string]float64{}
	if s.limitQuery == "" {
		return out, nil
	}
	var list []metrics.Series
	if s.item != nil && s.by != "" {
		all, short, err := profiles.Whole(ctx, l.q, s.limitQuery, s.by, l.now)
		if err != nil {
			return nil, err
		}
		if short != "" {
			l.w.o.Logger.Warn("the limits of a lane's objects were cut", "cluster", l.c.ID, "item", s.item.Key, "cut", short)
		}
		list = all
	} else {
		res, err := l.q.Query(ctx, s.limitQuery, l.now)
		if err != nil {
			return nil, err
		}
		list = res.Series
	}
	groups, _, err := l.group(ctx, s.by, list)
	if err != nil {
		return nil, err
	}
	for k, g := range groups {
		best := math.Inf(-1)
		for _, sr := range g.series {
			for _, p := range sr.Points {
				if p.V > best {
					best = p.V
				}
			}
		}
		if best > 0 && !math.IsInf(best, 0) {
			out[k] = best
		}
	}
	return out, nil
}

// floors are each object's floors: the least of each series over each of
// its cycles, one point a cycle, asked as min_over_time(q[cycle]) once
// for each cycle's bucket (decisions 1, 5 and 8).
func (l *laneLook) floors(ctx context.Context, s *subject, groups map[string]*objectSeries, window time.Duration) (map[string]*objectSeries, error) {
	buckets := map[time.Duration][]string{}
	for k := range groups {
		var cycle time.Duration
		if p, ok := s.profiles[k]; ok {
			cycle = p.Cycle
		}
		b := Bucket(cycle)
		buckets[b] = append(buckets[b], k)
	}
	out := map[string]*objectSeries{}
	keys := make([]time.Duration, 0, len(buckets))
	for b := range buckets {
		keys = append(keys, b)
	}
	slices.Sort(keys)
	for _, b := range keys {
		// The floors of a series that falls toward its limit are its highs:
		// what it comes back up to (free memory, free disk).
		fn := "min_over_time"
		if s.limitBelow {
			fn = "max_over_time"
		}
		q, err := profiles.Over(s.query, fn, b)
		if err != nil {
			return nil, err
		}
		series, err := l.rangeWhole(ctx, s, q, max(window, 6*b), b)
		if err != nil {
			return nil, err
		}
		gs, _, err := l.group(ctx, s.by, series)
		if err != nil {
			return nil, err
		}
		for _, k := range buckets[b] {
			if g, ok := gs[k]; ok {
				out[k] = g
			}
		}
	}
	return out, nil
}

// clusterWide is a catalogue item's query over every namespace at once.
func clusterWide(it profiles.Item) string {
	return strings.ReplaceAll(it.Query, "namespace=$namespace", `namespace!=""`)
}

// catalogueSubjects are the catalogue's items as a lane evaluates them,
// with the cluster's profiles.
func catalogueSubjects(items []profiles.Item, list []stats.Profile, lane string) []*subject {
	var out []*subject
	for i := range items {
		it := items[i]
		if len(laneTests(lane, it.Tests)) == 0 {
			continue
		}
		s := &subject{check: func(string) string { return it.Key }, title: it.Title, metric: it.Metric, query: clusterWide(it), by: it.By,
			counter: it.Counter, tests: it.Tests, limitText: it.LimitText, limitBelow: it.LimitBelow, unit: it.Unit, item: &it,
			profiles: map[string]stats.Profile{}}
		if it.LimitQuery != "" {
			s.limitQuery = clusterWide(profiles.Item{Query: it.LimitQuery})
		}
		if c := companionItem(it.Key); c.Key != "" {
			s.companionQuery, s.companionName = clusterWide(c), companionNames[it.Key]
		}
		if it.Runs(stats.FindingLeak) {
			s.restartsQuery = clusterWide(restartsItem())
		}
		for _, p := range list {
			if p.CatalogueKey == it.Key {
				s.profiles[objKey(p.Object)] = p
			}
		}
		out = append(out, s)
	}
	return out
}

// testsByKind are the tests a signature's metric gets by its profile
// (docs/observability.md, "Every series has a character"): a constant one
// is the fast lane's, by its signature.
func testsByKind(p *stats.Profile) []string {
	if p == nil {
		return nil
	}
	switch p.Kind {
	case stats.ProfileQuietCounter:
		return []string{stats.FindingRateAboveHistory}
	case stats.ProfileSeasonal:
		return []string{stats.FindingSeasonalDeparture}
	case stats.ProfileOscillating:
		return []string{stats.FindingRisingFloor, stats.FindingNotComingBack, stats.FindingFlatTop, stats.FindingLevelShift}
	case stats.ProfileNoisy:
		return []string{stats.FindingLevelShift}
	}
	return nil
}

// MetricCheck is the check a finding on a signature's metric's profile is
// found under: metric.<test>.
func MetricCheck(test string) string { return "metric." + test }

// metricSubjects are the metrics signatures name, as the steady lane
// evaluates their profiles: by the profile's kind, on the objects with
// one.
func metricSubjects(watched []signatures.Watched, list []stats.Profile) []*subject {
	byMetric := map[string]map[string]stats.Profile{}
	for _, p := range list {
		if p.WatchedFor != stats.WatchedSignature {
			continue
		}
		if byMetric[p.Metric] == nil {
			byMetric[p.Metric] = map[string]stats.Profile{}
		}
		byMetric[p.Metric][objKey(p.Object)] = p
	}
	var out []*subject
	seen := map[string]bool{}
	for _, m := range signatureMetrics(watched) {
		sel, name, err := metricSelector(m.Metric, m.Namespace)
		if err != nil || seen[sel] || byMetric[name] == nil {
			continue
		}
		seen[sel] = true
		out = append(out, &subject{check: MetricCheck, title: name, metric: name, query: "sum by (namespace, pod) (" + sel + ")", by: profiles.ByPod,
			counter: strings.HasSuffix(name, "_total"), tests: []string{stats.FindingRateAboveHistory, stats.FindingSeasonalDeparture, stats.FindingRisingFloor,
				stats.FindingNotComingBack, stats.FindingFlatTop, stats.FindingLevelShift}, testsFor: testsByKind, profiles: byMetric[name], onlyProfiled: true})
	}
	return out
}

// profilesOnce gives a cluster's profiles, read once in a look.
type profilesOnce func(ctx context.Context) ([]stats.Profile, error)

// readProfiles reads a cluster's profiles when a look first needs them, and
// gives every other part of the look the same: a cluster may keep tens of
// thousands (MX-43), and each signature that is a profile test reads them.
func (w *Watch) readProfiles(c Cluster) profilesOnce {
	var list []stats.Profile
	read := false
	return func(ctx context.Context) ([]stats.Profile, error) {
		if read || w.o.Profiles == nil {
			return list, nil
		}
		got, err := w.o.Profiles.List(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		list, read = got, true
		return list, nil
	}
}

var promParser = parser.NewParser(parser.Options{})

// metricSelector is a signature's metric as a selector, narrowed to the
// namespace it applies to, and its name.
func metricSelector(metric, namespace string) (string, string, error) {
	ms, err := promParser.ParseMetricSelector(metric)
	if err != nil {
		return "", "", err
	}
	name := ""
	var rest []string
	for _, m := range ms {
		if m.Name == labels.MetricName && m.Type == labels.MatchEqual {
			name = m.Value
			continue
		}
		rest = append(rest, m.String())
	}
	if name == "" {
		return "", "", errors.New("the metric names no metric")
	}
	if namespace != "" {
		rest = append(rest, labels.MustNewMatcher(labels.MatchEqual, "namespace", namespace).String())
	}
	if len(rest) == 0 {
		return name, name, nil
	}
	return name + "{" + strings.Join(rest, ", ") + "}", name, nil
}

// profileSignature evaluates a signature whose detector is a profile test
// (decision 33): the statistics' test of its name on its metric, on each
// object it applies to, with the object's profile; what fired is a firing
// as any signature's.
func (w *Watch) profileSignature(ctx context.Context, c Cluster, q firetest.Querier, scrape time.Duration, wt signatures.Watched, now time.Time, profiled profilesOnce) (firetest.Verdict, error) {
	v := wt.Version
	if w.o.Tests[v.Detector] == nil {
		return firetest.Verdict{State: firetest.VerdictNoData, NoData: firetest.NoSeries,
			Reason: "not evaluated on this cluster: the profile test " + v.Detector + " is not wired"}, nil
	}
	if neverProfiled(v.AppliesKind) {
		return firetest.Verdict{State: firetest.VerdictNoData, NoData: firetest.NoObject,
			Reason: "not evaluated on this cluster: " + notOnKind(v.Detector, v.AppliesKind)}, nil
	}
	sel, name, err := metricSelector(v.Metric, v.AppliesNamespace)
	if err != nil {
		return firetest.Verdict{}, fmt.Errorf("the metric %q: %w", v.Metric, err)
	}
	list, err := profiled(ctx)
	if err != nil {
		return firetest.Verdict{}, err
	}
	s := &subject{check: func(string) string { return wt.Signature.Check }, title: firstNonEmpty(v.Title, wt.Signature.Check), metric: name,
		query: "sum by (namespace, pod) (" + sel + ")", by: profiles.ByPod, counter: strings.HasSuffix(name, "_total"), tests: []string{v.Detector},
		profiles: map[string]stats.Profile{}, appliesKind: v.AppliesKind}
	if strings.HasPrefix(name, "node_") {
		s.query, s.by = "sum by (instance) ("+sel+")", profiles.ByInstance
	}
	for _, p := range list {
		if p.WatchedFor == stats.WatchedSignature && p.Metric == name {
			s.profiles[objKey(p.Object)] = p
		}
	}
	l := &laneLook{w: w, c: c, q: q, scrape: scrape, now: now, lane: LaneOf(v), stale: map[string]bool{}, th: w.thresholds(ctx)}
	var cache platform.Source
	if w.o.Cache != nil {
		cache = w.o.Cache(c.ID)
	}
	l.owners = profiles.NewOwners(q, cache, now, maxWindow)
	founds, err := l.evaluate(ctx, s)
	if err != nil {
		return firetest.Verdict{}, err
	}
	if len(founds) == 0 {
		if len(s.profiles) == 0 {
			if n, err := l.rangeOf(ctx, s.query, laneStep, laneStep); err == nil && len(n) == 0 {
				return firetest.Verdict{State: firetest.VerdictNoData, NoData: firetest.NoSeries,
					Reason: fmt.Sprintf("not evaluated on this cluster: no such series (%s matches none)", name)}, nil
			}
		}
		// Series, and none of the kind it applies to: said, not taken for
		// a test that found nothing.
		if v.AppliesKind != "" && l.taken == 0 {
			return firetest.Verdict{State: firetest.VerdictNoData, NoData: firetest.NoObject,
				Reason: fmt.Sprintf("not evaluated on this cluster: nothing it applies to (no %s has %s)", v.AppliesKind, name)}, nil
		}
		return firetest.Verdict{State: firetest.VerdictFine}, nil
	}
	verdict := firetest.Verdict{State: firetest.VerdictFired}
	for _, f := range founds {
		verdict.Hits = append(verdict.Hits, firetest.Hit{Object: f.obj, Labels: map[string]string{labels.MetricName: name, "namespace": f.obj.Namespace},
			Value: f.f.Value, At: now})
	}
	return verdict, nil
}

// findingsOn runs a lane's profile tests on a cluster and raises what
// they find: anomalies on the steady lane, trends on the slow one.
func (w *Watch) findingsOn(ctx context.Context, c Cluster, watched []signatures.Watched, now time.Time, lane string, profiled profilesOnce) {
	if w.o.Anomalies == nil || len(w.o.Tests) == 0 {
		return
	}
	l, err := w.newLaneLook(ctx, c, lane, now)
	if errors.Is(err, ErrNoSource) {
		return
	}
	if err != nil {
		w.failed(c.ID, "its store cannot be asked: "+err.Error())
		return
	}
	l.th = w.thresholds(ctx)
	if lane == LaneSteady {
		l.less = w.lessSensitive(ctx, c.ID, now)
	}
	list, err := profiled(ctx)
	if err != nil {
		w.laneQuiet.Failed(w.o.Logger, "the profiles cannot be read: the "+lane+" lane runs no test until they are", err)
		return
	}
	subjects := catalogueSubjects(w.o.Catalogue(), list, lane)
	if lane == LaneSteady {
		subjects = append(subjects, metricSubjects(watched, list)...)
	}
	var all []found
	evaluated := map[string]bool{}
	for _, s := range subjects {
		if ctx.Err() != nil {
			return
		}
		founds, err := l.evaluate(ctx, s)
		if err != nil {
			w.failed(s.title+" on "+c.ID, err.Error())
			for _, t := range laneTests(lane, s.tests) {
				mark(&l.unread, readKey(s.check(t), s.metric))
			}
			continue
		}
		for _, t := range laneTests(lane, s.tests) {
			evaluated[s.check(t)] = true
		}
		all = append(all, founds...)
	}
	if lane == LaneSlow {
		w.trends(ctx, l, all, evaluated)
		return
	}
	w.anomalies(ctx, l, all, evaluated)
}

// --- What else the workload did: its other metric and its restarts
// (MX-61, MX-63) ---

// companions are the catalogue items whose series is a workload's other
// metric: vCPU for memory, threads, sockets and open files, memory for
// vCPU. The owner's rule: memory and vCPU that move together are most
// likely its load; a leak climbs while its vCPU does not (MX-63, MX-80).
var companions = map[string]string{
	"workload.memory-floor": "workload.cpu",
	"workload.threads":      "workload.cpu",
	"workload.sockets":      "workload.cpu",
	"workload.open-files":   "workload.cpu",
	"workload.cpu":          "workload.memory-floor",
}

// companionNames name the other metric as a finding says it.
var companionNames = map[string]string{
	"workload.memory-floor": "vCPU",
	"workload.threads":      "vCPU",
	"workload.sockets":      "vCPU",
	"workload.open-files":   "vCPU",
	"workload.cpu":          "memory",
}

// companionItem is the catalogue item of a key's other metric; the zero
// Item for none.
func companionItem(key string) profiles.Item {
	it, _ := profiles.ItemOf(companions[key])
	return it
}

// restartsItem is the catalogue's restarts of a workload's pods:
// kube_pod_container_status_restarts_total by pod. A container killed for
// running out of memory is restarted in place and counted there, as one
// that crashed is, on kube-state-metrics and on the simulator alike; the
// reason a container last ended has no time, so it cannot place a kill in
// a climb. A pod replaced by another is a new series, which the tests see
// begin.
func restartsItem() profiles.Item {
	it, _ := profiles.ItemOf("workload.restarts")
	return it
}

// thresholds are the look's thresholds, the built-in ones for a look that
// was given none.
func (l *laneLook) thresholds() stats.Thresholds {
	if l.th == (stats.Thresholds{}) {
		return stats.DefaultThresholds()
	}
	return l.th
}

// currentSeries are the series with a point in the last StaleAfter: the
// pods a workload has now.
func currentSeries(series []metrics.Series, now time.Time) []metrics.Series {
	var out []metrics.Series
	for _, s := range series {
		if n := len(s.Points); n > 0 && now.Sub(s.Points[n-1].T) <= StaleAfter {
			out = append(out, s)
		}
	}
	return out
}

// companion is each object's other metric, its pods pooled, over a window
// and the hours before it that MovedTogether compares with: one query for
// the subject (in pieces where the store's caps cut it).
func (l *laneLook) companion(ctx context.Context, s *subject, window time.Duration) (map[string][]metrics.Point, error) {
	if s.companionQuery == "" {
		return nil, nil
	}
	return l.pooled(ctx, s, s.companionQuery, window+stats.TogetherBeforeFrom)
}

// pooled is a query's series over a window at the lane's step, each
// object's pooled.
func (l *laneLook) pooled(ctx context.Context, s *subject, query string, window time.Duration) (map[string][]metrics.Point, error) {
	key := query + "|" + window.String()
	if got, ok := l.pooledRead[key]; ok {
		return got, nil
	}
	series, err := l.rangeWhole(ctx, s, query, window, laneStep)
	if err != nil {
		return nil, err
	}
	groups, _, err := l.group(ctx, s.by, series)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]metrics.Point, len(groups))
	for k, g := range groups {
		out[k] = profiles.Pool(g.series)
	}
	if l.pooledRead == nil {
		l.pooledRead = map[string]map[string][]metrics.Point{}
	}
	l.pooledRead[key] = out
	return out, nil
}

// restarts are when each object's pods restarted or were killed over a
// window: the moments their restarts counter rose, read at the lane's step
// in one query for the subject. A fall is a pod replaced, its counter
// begun again, not a restart.
func (l *laneLook) restarts(ctx context.Context, s *subject, window time.Duration) (map[string][]time.Time, error) {
	if s.restartsQuery == "" {
		return nil, nil
	}
	// Memory, threads, sockets and open files ask the same question.
	key := s.restartsQuery + "|" + window.String()
	if got, ok := l.restartsRead[key]; ok {
		return got, nil
	}
	series, err := l.rangeWhole(ctx, s, s.restartsQuery, window, laneStep)
	if err != nil {
		return nil, err
	}
	groups, _, err := l.group(ctx, s.by, series)
	if err != nil {
		return nil, err
	}
	out := map[string][]time.Time{}
	for k, g := range groups {
		var at []time.Time
		for _, sr := range g.series {
			for i := 1; i < len(sr.Points); i++ {
				if sr.Points[i].V > sr.Points[i-1].V {
					at = append(at, sr.Points[i].T)
				}
			}
		}
		slices.SortFunc(at, func(a, b time.Time) int { return a.Compare(b) })
		out[k] = at
	}
	if l.restartsRead == nil {
		l.restartsRead = map[string]map[string][]time.Time{}
	}
	l.restartsRead[key] = out
	return out, nil
}

// together sets what each finding's workload's other metric did over its
// onset (MX-61): its mean over the hour after against its mean from 4 to 1
// hours before, and the finding's own series' the same way. The two are
// read once for the subject, and only when something fired; the other
// metric a leak test read already is used again.
func (l *laneLook) together(ctx context.Context, s *subject, out []found, window time.Duration, companion map[string][]metrics.Point) error {
	if l.lane != LaneSteady || s.companionQuery == "" || len(out) == 0 {
		return nil
	}
	span := window
	for _, x := range out {
		span = max(span, l.now.Sub(x.f.Onset)+stats.TogetherAfter)
	}
	span = min(span, maxWindow)
	if companion == nil {
		var err error
		if companion, err = l.companion(ctx, s, span); err != nil {
			return err
		}
	}
	own, err := l.pooled(ctx, s, s.query, span+stats.TogetherBeforeFrom)
	if err != nil {
		return err
	}
	share := l.thresholds().TogetherShare
	for i := range out {
		k := objKey(out[i].obj)
		// What the lane could not measure leaves what a test measured.
		if t := stats.MovedTogether(own[k], companion[k], s.companionName, out[i].f.Onset, l.now, share); t != nil {
			out[i].f.Together = t
		}
	}
	return nil
}
