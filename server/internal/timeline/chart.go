package timeline

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- Metric moments and the chart (decisions 27 and 29) ---

// moment is a metric moment RankChanges found, with the line it came from.
type moment struct {
	event Event
	size  float64
	chart metrics.Chart
}

// ranger asks a Viewer's Querier as the charts ask: its scoper is the
// Querier's own, so the charts' is not used.
type ranger struct{ q firetest.Querier }

func (r ranger) QueryRange(ctx context.Context, _ metrics.Scoper, query string, rg metrics.Range) (metrics.Result, error) {
	return r.q.QueryRange(ctx, query, rg)
}

// target is the requested object as the catalogue charts it; false for
// one it has no charts of.
func (b *building) target() (metrics.Target, bool) {
	o := b.req.Object
	switch o.Kind {
	case "Pod":
		return metrics.Target{Kind: metrics.ChartPod, Namespace: o.Namespace, Name: o.Name}, true
	case "StatefulSet", "Deployment", "DaemonSet", "ReplicaSet", "Job", "CronJob":
		return metrics.Target{Kind: metrics.ChartWorkload, Namespace: o.Namespace, Name: o.Name, WorkloadKind: strings.ToLower(o.Kind) + "s", Pods: b.cachePods()}, true
	case "PersistentVolumeClaim":
		return metrics.Target{Kind: metrics.ChartClaim, Namespace: o.Namespace, Name: o.Name}, true
	case "Node":
		if b.cache != nil {
			for _, n := range b.cache.Objects("nodes", "") {
				if node, ok := n.(*corev1.Node); ok && node.Name == o.Name {
					for _, a := range node.Status.Addresses {
						if a.Type == corev1.NodeInternalIP && a.Address != "" {
							return metrics.Target{Kind: metrics.ChartNode, Name: o.Name, Address: a.Address}, true
						}
					}
				}
			}
		}
	}
	return metrics.Target{}, false
}

// window is the window at the step metric moments are read at, a rate's
// window four scrapes at least.
func (b *building) window() metrics.Window {
	step := b.step()
	return metrics.Window{Start: b.req.From, End: b.req.To, Step: step, Rate: max(4*b.scrape, step), Scrape: b.scrape}
}

// momentCharts are the lines metric moments are looked for in: the
// catalogue's main lines of the object (the restarts, which have lines of
// their own, left out), and the p99 of each of its application's
// histograms, unless only the catalogue is read.
func (b *building) momentCharts(ctx context.Context, w metrics.Window) []metrics.Chart {
	var out []metrics.Chart
	if t, ok := b.target(); ok {
		charts, err := metrics.Catalogue(t, w)
		if err == nil {
			for _, ch := range charts {
				var main []metrics.Line
				for _, l := range ch.Lines {
					if l.Main && l.Role != metrics.RoleBars {
						main = append(main, l)
					}
				}
				if len(main) > 0 {
					ch.Lines = main
					out = append(out, ch)
				}
			}
		}
	}
	if b.req.CatalogueOnly {
		return out
	}
	sel, ok := b.podSelector()
	if !ok || sel == "" {
		return out
	}
	res, err := b.v.Querier.Query(ctx, fmt.Sprintf(`count by (__name__) ({__name__=~".+_bucket", %s})`, sel), b.req.To)
	if err != nil {
		b.cutf("the application's histograms: %v", err)
		return out
	}
	var names []string
	for _, s := range res.Series {
		if n := s.Labels["__name__"]; n != "" && !metrics.IsCatalogued(n) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names[:min(len(names), maxAppHistograms)] {
		base := strings.TrimSuffix(n, "_bucket")
		out = append(out, metrics.Chart{Key: "app:" + base, Title: base + " p99", Unit: unitOf(base), Lines: []metrics.Line{{Key: "p99", Name: "p99", Role: metrics.RoleUse, Main: true,
			Query: fmt.Sprintf(`histogram_quantile(0.99, sum by (le) (rate(%s{%s}[%s])))`, n, sel, promDuration(w.Rate))}}})
	}
	return out
}

// moments adds up to MaxMoments metric moments: what moved most in the
// window, by stats.RankChanges, each at its onset. A change late in a
// long window does not move the window's median, so the window is ranked
// a part at a time (an hour, or a twelfth of a longer window), each part
// against the hours just before the window; a series keeps the change of
// its first part that found one, and an onset that is only the part's
// start (no significant change point) is none. A metric a finding of the
// window already names is left out: its onset is a line of its own.
func (b *building) moments(ctx context.Context) {
	if b.s.o.RankChanges == nil {
		b.cutf("what moved most: the statistics are not wired")
		return
	}
	w := b.window()
	span := b.req.To.Sub(b.req.From)
	part := max(time.Hour, span/12)
	named := map[string]bool{}
	for _, f := range b.findings {
		named[f.Finding.Metric] = true
	}
	var found []moment
	for _, ch := range b.momentCharts(ctx, w) {
		if slices.ContainsFunc(metrics.MetricsOf(ch), func(m string) bool { return named[m] }) {
			continue
		}
		for _, l := range ch.Lines {
			win, err := b.v.Querier.QueryRange(ctx, l.Query, metrics.Range{Start: w.Start, End: w.End, Step: w.Step})
			if err != nil {
				b.cutf("%s: %v", ch.Title, err)
				continue
			}
			base, err := b.v.Querier.QueryRange(ctx, l.Query, metrics.Range{Start: w.Start.Add(-span), End: w.Start, Step: w.Step})
			if err != nil {
				b.cutf("%s, the hours before: %v", ch.Title, err)
				continue
			}
			b.partly(ch.Title, win.Cut, base.Cut)
			if len(win.Series) == 0 || len(base.Series) == 0 {
				continue
			}
			seen := map[string]bool{}
			for from := w.Start; from.Before(w.End); from = from.Add(part) {
				to := from.Add(part)
				if to.After(w.End) {
					to = w.End
				}
				for _, c := range b.s.o.RankChanges(slice(win.Series, from, to), base.Series, w.Step) {
					k := seriesKey(c.Labels)
					if seen[k] || !c.Onset.After(from) || c.Onset.After(to) {
						continue
					}
					seen[k] = true
					// The line says what moved as the chart's title says
					// it, of the pod whose series moved where the chart
					// has a line for each (MX-76).
					o := b.req.Object
					if pod := c.Labels["pod"]; pod != "" && l.By == "pod" {
						o = b.withWorkload(firetest.Object{Cluster: b.req.Cluster, Kind: "Pod", Namespace: b.req.Object.Namespace, Name: pod})
					}
					one := ch
					one.Lines = []metrics.Line{l}
					found = append(found, moment{event: Event{At: c.Onset.UTC(), About: true, Kind: KindMetric, Text: momentText(ofObject(ch.Title, o), c, ch.Unit), Source: SourcePrometheus, Object: o}, size: c.Size, chart: titled(one, b.req.Object)})
				}
			}
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].size > found[j].size })
	found = found[:min(len(found), MaxMoments)]
	b.mu.Lock()
	b.found = found
	b.mu.Unlock()
	for _, m := range found {
		b.add(m.event)
	}
}

// slice is the points of each series from from to to.
func slice(series []metrics.Series, from, to time.Time) []metrics.Series {
	out := make([]metrics.Series, 0, len(series))
	for _, s := range series {
		var pts []metrics.Point
		for _, p := range s.Points {
			if !p.T.Before(from) && !p.T.After(to) {
				pts = append(pts, p)
			}
		}
		if len(pts) > 1 {
			out = append(out, metrics.Series{Labels: s.Labels, Points: pts})
		}
	}
	return out
}

// seriesKey is a label set as one string.
func seriesKey(l map[string]string) string {
	ks := make([]string, 0, len(l))
	for k, v := range l {
		ks = append(ks, k+"="+v)
	}
	sort.Strings(ks)
	return strings.Join(ks, ",")
}

// NoChartStore is why a timeline has no chart (Answer.NoChart) where the
// store was not asked: the Timeline's API says in its place what stopped it.
const NoChartStore = "No chart: the cluster's store cannot be asked."

// charts are what the timeline draws above its lines: the chart of the
// earliest metric moment (decision 29), a finding's series as it reads it
// (its floors, for a rising floor) with its limit, shaded from its onset,
// or a metric moment's line, shaded from its onset; with no moment, the
// object's own figures (overview, MX-44), the whole cluster's its own
// (MX-72); or why there is none.
func (b *building) charts(ctx context.Context, events []Event, out *Answer) {
	var first *Event
	for i := range events {
		if events[i].Kind == KindMetric {
			first = &events[i]
			break
		}
	}
	if b.v.Querier == nil {
		out.NoChart = NoChartStore
		return
	}
	w := metrics.WindowOf(b.req.To, b.req.To.Sub(b.req.From), b.scrape)
	if first == nil {
		b.overview(ctx, w, events, out)
		return
	}
	var ch metrics.Chart
	if f := b.findings[first.Ref]; f != nil {
		ch = b.findingChart(ctx, f.Finding, b.withWorkload(f.Object))
		end := b.req.To
		if e := f.Ended; e != nil && e.Before(end) {
			end = *e
		}
		out.Shaded = &stats.Span{From: f.Finding.Onset, To: end, Reason: stats.SpanAnomaly, Ref: f.ID}
	} else {
		b.mu.Lock()
		for _, m := range b.found {
			if m.event.At.Equal(first.At) && m.event.Text == first.Text {
				ch = m.chart
			}
		}
		b.mu.Unlock()
		out.Shaded = &stats.Span{From: first.At, To: b.req.To}
	}
	if len(ch.Lines) == 0 {
		out.Shaded, out.NoChart = nil, "No chart: what moved in this window has no series to draw."
		return
	}
	out.Chart = &metrics.Charts(ctx, ranger{b.v.Querier}, nil, []metrics.Chart{ch}, w, out.Reach)[0]
}

// overview charts a window that holds no metric finding (MX-44): the
// object's memory, then its vCPU; a node's available memory and vCPU; a
// claim's space used, all as the catalogue asks them, as the viewer. With
// nothing to draw it says why, in one line.
func (b *building) overview(ctx context.Context, w metrics.Window, events []Event, out *Answer) {
	o := b.req.Object
	if o.Kind == "" || o.Kind == metrics.ObjectCluster {
		b.clusterOverview(ctx, w, events, out)
		return
	}
	t, ok := b.target()
	if !ok {
		out.NoChart = fmt.Sprintf("No chart: the console charts pods, workloads, nodes and volume claims, and this is a %s.", o.Kind)
		if o.Kind == "Node" {
			out.NoChart = fmt.Sprintf("No chart: the cluster lists no address of node %s now, and its series are found by it.", o.Name)
		}
		return
	}
	shapes, err := metrics.Overview(t, w)
	if err != nil {
		out.NoChart = "No chart: " + err.Error() + "."
		return
	}
	for i := range shapes {
		shapes[i] = titled(shapes[i], o)
	}
	answers := metrics.Charts(ctx, ranger{b.v.Querier}, nil, shapes, w, out.Reach)
	if !slices.ContainsFunc(answers, func(a metrics.ChartAnswer) bool { return a.State == metrics.ChartReady }) {
		out.NoChart = b.nothingDrawn(answers, figure(t), fullName(o), out.Reach)
		return
	}
	out.ChartWords = noFinding(events) + ": " + figure(t) + " of " + fullName(o)
	if len(answers) > 1 {
		out.ChartWords += ", with its vCPU below"
	}
	out.ChartWords += "."
	out.Chart, out.More = &answers[0], answers[1:]
}

// noFinding begins what the charts of a window with no metric finding
// show. An anomaly or a trend raised in the window whose series moved
// before it is listed: no finding began here, which is what is said.
func noFinding(events []Event) string {
	if slices.ContainsFunc(events, func(e Event) bool { return e.Kind == KindTrend || e.Kind == KindAnomaly || e.Kind == KindEarlyWarning }) {
		return "No metric finding began in this window"
	}
	return "No metric finding in this window"
}

// The whole cluster's charts' words (MX-72).
const (
	// clusterMine names the line of a person who may not see every
	// namespace, as the drawers name a node's "requested by pods": what
	// their scoper sums is the pods of their namespaces.
	clusterMine = "in use by the pods you may see"
	// clusterNoNodes says what is left out for one who may not list nodes.
	clusterNoNodes = " What its nodes can give is shown to people who may list nodes."
)

// clusterCharts are the whole cluster's own figures (MX-72): the memory
// and the vCPU its pods use, cAdvisor's figures as a pod's charts read
// them, summed, against what its nodes can give (kube-state-metrics'
// allocatable, summed). every says the viewer sees every namespace: one
// who does not gets the sum of the pods of theirs, which the store's
// scoping makes it, and the line says so. nodes says they may list nodes:
// what the nodes can give is drawn only for them, as the store's scoping
// would refuse it anyway.
func clusterCharts(w metrics.Window, every, nodes bool) []metrics.Chart {
	use := "in use"
	if !every {
		use = clusterMine
	}
	sub := "in use by its pods, against what its nodes can give"
	if !nodes {
		sub = "in use by its pods"
	}
	const own = `container!="",container!="POD"`
	charts := []metrics.Chart{
		{Key: "memory", Title: "Memory of the cluster", Subtitle: sub, Unit: metrics.UnitBytes, Lines: []metrics.Line{
			{Key: "use", Name: use, Role: metrics.RoleUse, Main: true, Query: fmt.Sprintf(`sum(container_memory_working_set_bytes{%s})`, own)},
		}},
		{Key: "cpu", Title: "vCPU of the cluster", Subtitle: sub, Unit: metrics.UnitVCPU, Lines: []metrics.Line{
			{Key: "use", Name: use, Role: metrics.RoleUse, Main: true, Query: fmt.Sprintf(`sum(rate(container_cpu_usage_seconds_total{%s}[%s]))`, own, promDuration(w.Rate))},
		}},
	}
	if nodes {
		for i, resource := range []string{"memory", "cpu"} {
			charts[i].Lines = append(charts[i].Lines, metrics.Line{Key: "allocatable", Name: "allocatable", Role: metrics.RoleAllocatable,
				Query: fmt.Sprintf(`sum(kube_node_status_allocatable{resource=%q})`, resource)})
		}
	}
	return charts
}

// clusterOverview charts the whole cluster where its window holds no
// metric finding (MX-72): its memory, then its vCPU, as the viewer may see
// them; with nothing to draw it says why, in one line.
func (b *building) clusterOverview(ctx context.Context, w metrics.Window, events []Event, out *Answer) {
	every := b.may(firetest.Object{})
	nodes := b.may(firetest.Object{Kind: "Node"})
	answers := metrics.Charts(ctx, ranger{b.v.Querier}, nil, clusterCharts(w, every, nodes), w, out.Reach)
	of := "the whole cluster"
	if !every {
		of = "the pods you may see"
	}
	if !slices.ContainsFunc(answers, func(a metrics.ChartAnswer) bool { return a.State == metrics.ChartReady }) {
		out.NoChart = b.nothingDrawn(answers, "memory", of, out.Reach)
		return
	}
	out.ChartWords = noFinding(events) + ": memory of " + of + ", with "
	if every {
		out.ChartWords += "its vCPU below."
	} else {
		out.ChartWords += "their vCPU below."
	}
	if !nodes {
		out.ChartWords += clusterNoNodes
	}
	out.Chart, out.More = &answers[0], answers[1:]
}

// nothingDrawn says why no chart of the object has a series: the store
// holds nothing that far back, or what its first chart says. what is the
// first chart's figure in words, of whose.
func (b *building) nothingDrawn(answers []metrics.ChartAnswer, what, of string, reach *metrics.Reach) string {
	if slices.ContainsFunc(answers, func(a metrics.ChartAnswer) bool { return a.State != metrics.ChartEmpty }) {
		for _, a := range answers {
			if a.State != metrics.ChartEmpty && a.Message != "" {
				return "No chart: " + strings.TrimSuffix(a.Message, ".") + "."
			}
		}
		if answers[0].State == metrics.ChartWaiting {
			return "No chart yet: the cluster's store has just started."
		}
	}
	if reach != nil && reach.From.After(b.req.From) && !reach.From.Before(b.req.To) {
		return fmt.Sprintf("No chart: the cluster's store holds data from %s UTC on, after this window.", reach.From.UTC().Format("Jan 2, 2006 15:04"))
	}
	if len(answers) > 1 {
		what += " or vCPU"
	}
	return fmt.Sprintf("No chart: the cluster's store holds no %s of %s in this window.", what, of)
}

// figure is what the first chart of an overview shows, in words.
func figure(t metrics.Target) string {
	switch t.Kind {
	case metrics.ChartNode:
		return "available memory"
	case metrics.ChartClaim:
		return "space used"
	}
	return "memory"
}

// fullName names the object a timeline is of, its namespace too.
func fullName(o firetest.Object) string {
	name := o.Name
	if o.Namespace != "" {
		name = o.Namespace + "/" + name
	}
	switch o.Kind {
	case "Node":
		return "node " + name
	case "PersistentVolumeClaim":
		return "volume claim " + name
	case "Pod":
		return name
	}
	return o.Kind + " " + name
}

// findingChart draws a finding's series as it reads it: a rising floor's
// floors, the lowest value in each cycle of the object's profile (30
// minutes with none), with its limit as a line.
func (b *building) findingChart(ctx context.Context, f stats.Finding, o firetest.Object) metrics.Chart {
	unit := unitOf(f.Metric)
	ch := metrics.Chart{Key: "finding", Title: noun(f), Unit: unit}
	q := f.Query
	if q == "" {
		q = f.Metric
	}
	line := metrics.Line{Key: "use", Name: "in use", Role: metrics.RoleUse, Main: true, By: "pod", Query: q}
	lowest := ""
	if f.Kind == stats.FindingRisingFloor || f.Kind == stats.FindingLeak {
		cycle := floorWindow
		if b.s.o.Profiles != nil {
			if p, ok, err := b.s.o.Profiles.Profile(ctx, b.req.Cluster, f.Check, f.Metric, o); err == nil && ok && p.Cycle > 0 {
				cycle = p.Cycle
			}
		}
		lowest = ", lowest value in each " + cycleWords(cycle)
		line.Name, line.Query = "lowest", fmt.Sprintf("min_over_time((%s)[%s:%s])", q, promDuration(cycle), promDuration(b.scrape))
	}
	ch.Lines = []metrics.Line{line}
	if f.Limit != nil && f.Limit.Value != 0 {
		ch.Lines = append(ch.Lines, metrics.Line{Key: "limit", Name: "limit " + valueWords(f.Limit.Value, unit), Role: metrics.RoleLimit, Query: fmt.Sprintf("vector(%g)", f.Limit.Value)})
	}
	ch = titled(ch, o)
	ch.Title += lowest
	if p := f.Peers; p != nil && p.Of > 1 {
		ch.Subtitle = strings.TrimPrefix(ch.Subtitle+fmt.Sprintf(" · %d replicas", p.Of), " · ")
	}
	return ch
}

// titled is a chart as the Timeline draws it (MX-76): its title names its
// metric and its object, "vCPU of pod engine-7c8b5-m9q4z", and its
// subtitle the object's namespace and workload, "analytics · Deployment
// engine"; a line with a series for each pod or container names each
// "pod …" or "container …". The drawers keep their short titles.
func titled(ch metrics.Chart, o firetest.Object) metrics.Chart {
	ch.Title = ofObject(ch.Title, o)
	ch.Subtitle = placeWords(o)
	lines := make([]metrics.Line, len(ch.Lines))
	for i, l := range ch.Lines {
		l.Labelled = l.By == "pod" || l.By == "container"
		lines[i] = l
	}
	ch.Lines = lines
	return ch
}

// cycleWords says a cycle: "20 minutes", "1 hour".
func cycleWords(d time.Duration) string {
	switch {
	case d%time.Hour == 0 && d == time.Hour:
		return "hour"
	case d%time.Hour == 0:
		return fmt.Sprintf("%d hours", d/time.Hour)
	}
	return fmt.Sprintf("%d minutes", int(d.Round(time.Minute)/time.Minute))
}
