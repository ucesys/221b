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
	if b.finding != nil {
		named[b.finding.Finding.Metric] = true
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
					title := ch.Title
					o := b.req.Object
					if pod := c.Labels["pod"]; pod != "" && l.By == "pod" {
						title += " of " + pod
						o = b.withWorkload(firetest.Object{Cluster: b.req.Cluster, Kind: "Pod", Namespace: b.req.Object.Namespace, Name: pod})
					}
					one := ch
					one.Lines = []metrics.Line{l}
					found = append(found, moment{event: Event{At: c.Onset.UTC(), About: true, Kind: KindMetric, Text: momentText(title, c, ch.Unit), Source: SourcePrometheus, Object: o}, size: c.Size, chart: one})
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

// chart is the chart of the earliest metric moment: a finding's series as
// it reads it (its floors, for a rising floor) with its limit, shaded from
// its onset; a metric moment's line, shaded from its onset; with no
// moment, the catalogue's first chart of the object, not shaded.
func (b *building) chart(ctx context.Context, events []Event, reach *metrics.Reach) (*metrics.ChartAnswer, *stats.Span) {
	w := metrics.WindowOf(b.req.To, b.req.To.Sub(b.req.From), b.scrape)
	var first *Event
	for i := range events {
		if events[i].Kind == KindMetric {
			first = &events[i]
			break
		}
	}
	var ch metrics.Chart
	var shaded *stats.Span
	switch {
	case first != nil && b.finding != nil && first.Ref == b.finding.ID:
		ch = b.findingChart(ctx, b.finding.Finding, b.finding.Object)
		end := b.req.To
		if e := b.finding.Ended; e != nil && e.Before(end) {
			end = *e
		}
		shaded = &stats.Span{From: b.finding.Finding.Onset, To: end, Reason: stats.SpanAnomaly, Ref: b.finding.ID}
	case first != nil:
		b.mu.Lock()
		for _, m := range b.found {
			if m.event.At.Equal(first.At) && m.event.Text == first.Text {
				ch = m.chart
			}
		}
		b.mu.Unlock()
		shaded = &stats.Span{From: first.At, To: b.req.To}
	default:
		t, ok := b.target()
		if !ok {
			return nil, nil
		}
		charts, err := metrics.Catalogue(t, w)
		if err != nil || len(charts) == 0 {
			return nil, nil
		}
		ch = charts[0]
	}
	if len(ch.Lines) == 0 {
		return nil, nil
	}
	ans := metrics.Charts(ctx, ranger{b.v.Querier}, nil, []metrics.Chart{ch}, w, reach)
	return &ans[0], shaded
}

// findingChart draws a finding's series as it reads it: a rising floor's
// floors, the lowest value in each cycle of the object's profile (30
// minutes with none), with its limit as a line.
func (b *building) findingChart(ctx context.Context, f stats.Finding, o firetest.Object) metrics.Chart {
	unit := unitOf(f.Metric)
	ch := metrics.Chart{Key: "finding", Title: noun(f), Subtitle: objectWords(o), Unit: unit}
	if p := f.Peers; p != nil && p.Of > 1 {
		ch.Subtitle += fmt.Sprintf(" · %d replicas", p.Of)
	}
	q := f.Query
	if q == "" {
		q = f.Metric
	}
	line := metrics.Line{Key: "use", Name: "in use", Role: metrics.RoleUse, Main: true, By: "pod", Query: q}
	if f.Kind == stats.FindingRisingFloor {
		cycle := floorWindow
		if b.s.o.Profiles != nil {
			if p, ok, err := b.s.o.Profiles.Profile(ctx, b.req.Cluster, f.Check, f.Metric, o); err == nil && ok && p.Cycle > 0 {
				cycle = p.Cycle
			}
		}
		ch.Title += " in use, lowest value in each " + cycleWords(cycle)
		line.Name, line.Query = "lowest", fmt.Sprintf("min_over_time((%s)[%s:%s])", q, promDuration(cycle), promDuration(b.scrape))
	}
	ch.Lines = []metrics.Line{line}
	if f.Limit != nil && f.Limit.Value != 0 {
		ch.Lines = append(ch.Lines, metrics.Line{Key: "limit", Name: "limit " + valueWords(f.Limit.Value, unit), Role: metrics.RoleLimit, Query: fmt.Sprintf("vector(%g)", f.Limit.Value)})
	}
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
