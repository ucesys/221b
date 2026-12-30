package sherlocktools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/scrub"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// The metric tools (MX-15, MX-08; docs/observability.md, "The tools" and
// "What an AI provider sees"): list_metrics, what metrics an object
// exposes and what each means, and query_metrics, the value of a query
// now or over a window, as a summary and a few points, never the samples.
// Each takes a time window, which ends now unless told otherwise.
//
// They ask the cluster's metrics store with the console's own account,
// through the metrics client and its limits (MX-07), and every query and
// series selector is narrowed by promscope to what the person asking may
// see, or the reader identity of an agent on its own (MX-06): Console's
// Metrics gives the Scoper with the client, and the client sends nothing
// that has not passed it. What they return is scrubbed: a label value
// that looks like a credential or a signed address is masked, and the
// whole result passes the scrubbing of every tool's. With the option
// "Hide application metrics from AI" on, they read only the catalogue's
// metrics (CatalogueFamilies).

// MetricsReader is what the tools ask of a cluster's store:
// *metrics.Client, or a stand-in in tests.
type MetricsReader interface {
	Query(ctx context.Context, s metrics.Scoper, query string, at time.Time) (metrics.Result, error)
	QueryRange(ctx context.Context, s metrics.Scoper, query string, r metrics.Range) (metrics.Result, error)
	Series(ctx context.Context, s metrics.Scoper, match []string, start, end time.Time) ([]map[string]string, []string, error)
	Metadata(ctx context.Context, s metrics.Scoper, metric string) ([]metrics.Metadata, error)
}

// Metrics is a cluster's metrics store as one person, or one identity,
// may read it.
type Metrics struct {
	Client MetricsReader
	// Scoper narrows every query to what the reader may see; the client
	// refuses to send a query without one.
	Scoper metrics.Scoper
	// Scrape is how often the store scrapes most of its targets, from the
	// source's last test; 0 when it is not known.
	Scrape time.Duration
	// Retention is how far back the store keeps data; 0 when not known.
	Retention time.Duration
	// Reach is how far back the store's data reaches, and when a young
	// store started (metrics.Client.Reach); nil when it does not say.
	Reach *metrics.Reach
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// CatalogueFamilies are the prefixes of the metrics of the catalogue's
// exporters (docs/observability.md, "Charts"): node exporter's, kube-state-
// metrics', and the kubelet's own and its cAdvisor's. With application
// metrics hidden from AI, the tools read these alone (and, from M2, those
// a live signature names): the charts' catalogue's own list (MX-09).
var CatalogueFamilies = metrics.ExporterFamilies

// catalogueName says whether a metric's name is of a catalogue family.
func catalogueName(name string) bool {
	for _, p := range CatalogueFamilies {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// catalogueMatcher is a selector's matcher that keeps the catalogue's
// metrics alone.
func catalogueMatcher() string {
	q := make([]string, len(CatalogueFamilies))
	for i, p := range CatalogueFamilies {
		q[i] = regexp.QuoteMeta(p) + ".*"
	}
	return `__name__=~"` + strings.Join(q, "|") + `"`
}

// Bounds of what the tools return, beside the client's own limits.
const (
	// maxDetailSeries is how many series query_metrics sums up.
	maxDetailSeries = 20
	// chartPoints is how many points of each series it returns, evenly
	// spread over the window: enough to see a shape, never the samples.
	chartPoints = 24
	// maxListNames is how many metrics list_metrics lists, and
	// maxHelpNames how many it reads the meaning of.
	maxListNames = 150
	maxHelpNames = 40
	// maxExampleLabels is how many label values it shows of each metric.
	maxExampleLabels = 8
	// The window: an hour unless told, from a minute to 90 days.
	defaultWindow = time.Hour
	minWindow     = time.Minute
	maxWindow     = 90 * 24 * time.Hour
	// rangePoints is the points a range query asks for at most in each
	// series: its step is the larger of the scrape interval and a 240th
	// of the window, as the drawers' charts take it.
	rangePoints = 240
)

var windowProps = map[string]string{
	"end":    "string|The window's end, a moment in RFC 3339 such as 2026-12-01T16:00:00Z; now when not given. Set it to look at a past event.",
	"window": "string|How long the window is, back from its end, as Prometheus writes durations: 30m, 6h, 2d (default 1h, at most 90d). The store keeps data only so far back.",
}

// sixHours is the window of the tools that look back six hours when none is
// given; longest is the most they read.
func sixHours(longest string) string {
	return "string|How long the window is, back from its end, as Prometheus writes durations: 30m, 6h, 2d (default 6h, at most " + longest + "). The store keeps data only so far back."
}

func metricsSchema(required []string, own map[string]string) json.RawMessage {
	props := map[string]string{}
	for k, v := range windowProps {
		props[k] = v
	}
	for k, v := range own {
		props[k] = v
	}
	return toolSchema(required, props)
}

// metricTools are list_metrics and query_metrics, in the toolset.
var metricTools = []tool{
	{
		def: sherlock.ToolDef{Name: "list_metrics", Description: "What metrics an object exposes in the cluster's metrics store (Prometheus), and what each means: each metric's name, type, help text, how many series it has and some of their label values, over a time window. Name an object (namespace, pod, workload or node), part of a metric's name, or both. Only what the person asking may see is listed, and label values that look like credentials are masked.", InputSchema: metricsSchema(nil, map[string]string{
			"namespace": "string|Only series of this namespace.",
			"pod":       "string|Only series of this pod (give its namespace too).",
			"workload":  "string|Only series of the pods of this workload, by the name its pods start with (a Deployment's, StatefulSet's or DaemonSet's name; give its namespace too).",
			"node":      "string|Only series of this node: those that name it (the kubelet's, cAdvisor's, kube-state-metrics') and node exporter's, by the node's address.",
			"name":      "string|Only metrics whose name contains this, such as memory or fabric_connection.",
		})},
		label: func(in map[string]any) string {
			return "List the metrics" + suffixIf(" of ", firstOf(nsPair(in, "pod"), nsPair(in, "workload"), str(in, "node"), str(in, "namespace"))) + suffixIf(" named like ", str(in, "name"))
		},
		run: (*Toolbox).listMetrics,
	},
	{
		def: sherlock.ToolDef{Name: "query_metrics", Description: "Runs a PromQL query on the cluster's metrics store (Prometheus) and answers with a summary of each series over the time window (its labels, first, last, lowest, highest with when, and mean) and its shape in at most 24 values evenly spread over its time (chart: from, every, values), never the raw samples; with instant, the values at the window's end. Read counters as rates (rate(x[5m])), histograms as quantiles (histogram_quantile). At most 20 series are summed up: aggregate (sum by, topk) to keep it small. The query is narrowed to what the person asking may see; a query of what they may not see is refused, saying why.", InputSchema: metricsSchema([]string{"query"}, map[string]string{
			"query":   "string|The PromQL query, such as sum by (pod) (rate(container_cpu_usage_seconds_total{namespace=\"shop\"}[5m])).",
			"instant": "boolean|Only the values at the window's end (default false: over the window).",
		})},
		label: func(in map[string]any) string {
			q := str(in, "query")
			if len(q) > 80 {
				q = q[:77] + "…"
			}
			return "Query the metrics: " + q
		},
		run: (*Toolbox).queryMetrics,
	},
}

func nsPair(in map[string]any, k string) string {
	v := str(in, k)
	if v == "" {
		return ""
	}
	if ns := str(in, "namespace"); ns != "" {
		return ns + "/" + v
	}
	return v
}

// window is a tool's time window.
type window struct {
	Start, End time.Time
}

// windowOf reads end and window, against now.
func windowOf(in map[string]any, now time.Time) (window, error) {
	end := now
	if s := str(in, "end"); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return window{}, fmt.Errorf("end is a moment in RFC 3339, such as 2026-12-01T16:00:00Z, not %q", s)
		}
		if t.After(now.Add(time.Minute)) {
			return window{}, fmt.Errorf("end %s is later than now: the store holds what was, not what will be", s)
		}
		if t.Before(now) {
			end = t
		}
	}
	d := defaultWindow
	if s := str(in, "window"); s != "" {
		v, err := metrics.ParseDuration(s)
		if err != nil {
			return window{}, fmt.Errorf("window is a duration as Prometheus writes it, such as 30m, 6h or 2d, not %q", s)
		}
		d = v
	}
	d = max(minWindow, min(maxWindow, d))
	return window{Start: end.Add(-d), End: end}, nil
}

func (w window) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"start": w.Start.UTC().Format(time.RFC3339), "end": w.End.UTC().Format(time.RFC3339), "length": durationText(w.End.Sub(w.Start))})
}

// durationText writes a duration as Prometheus does: 2d, 6h, 1h30m.
func durationText(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	var b strings.Builder
	for _, u := range []struct {
		s string
		d time.Duration
	}{{"d", 24 * time.Hour}, {"h", time.Hour}, {"m", time.Minute}, {"s", time.Second}} {
		if n := d / u.d; n > 0 {
			b.WriteString(strconv.FormatInt(int64(n), 10) + u.s)
			d -= n * u.d
		}
	}
	return b.String()
}

// metricsOf is the cluster's store as the person asking may read it, or a
// failed result saying why there is none.
func (tb *Toolbox) metricsOf(ctx context.Context) (Metrics, *sherlock.ToolResult) {
	if tb.c.Metrics == nil {
		return Metrics{}, &sherlock.ToolResult{Text: "This console reads no metrics.", Error: true}
	}
	m, err := tb.c.Metrics(tb.ctx(ctx))
	if err == nil && (m.Client == nil || m.Scoper == nil) {
		err = metrics.ErrNoScoper
	}
	if err != nil {
		return Metrics{}, &sherlock.ToolResult{Text: "The metrics cannot be read: " + strings.TrimSuffix(err.Error(), ".") + ".", Error: true}
	}
	if m.Now == nil {
		m.Now = time.Now
	}
	return m, nil
}

// hideApps says whether the tools read only the catalogue's metrics: the
// option, and hidden while it cannot be told.
func (tb *Toolbox) hideApps(ctx context.Context) bool {
	return tb.c.HideAppMetrics != nil && tb.c.HideAppMetrics(ctx)
}

// metricFailure turns an error of the store, the scoper or the client into
// a result that says why.
func metricFailure(err error) sherlock.ToolResult {
	msg := strings.TrimSuffix(err.Error(), ".")
	switch {
	case errors.Is(err, promscope.ErrRefused):
		msg = "Refused: " + strings.TrimPrefix(msg, promscope.ErrRefused.Error()+": ") + ". The person asking may not see this."
	case errors.Is(err, promscope.ErrParse):
		msg = "Not a PromQL query: " + strings.TrimPrefix(msg, promscope.ErrParse.Error()+": ") + "."
	default:
		msg = "The metrics store could not answer: " + msg + "."
	}
	return sherlock.ToolResult{Text: scrub.Text(msg), Error: true}
}

// ErrAppMetricsHidden is a query or a selector of an application's
// metrics while the option hides them from AI.
var ErrAppMetricsHidden = errors.New("application metrics are hidden from AI on this console (the option Hide application metrics from AI)")

// catalogueOnly checks that every selector of a query names a metric of
// the catalogue, by equality, for the option that hides application
// metrics.
func catalogueOnly(query string) error {
	expr, err := parser.NewParser(parser.Options{}).ParseExpr(query)
	if err != nil {
		return fmt.Errorf("%w: %v", promscope.ErrParse, err)
	}
	for _, sel := range parser.ExtractSelectors(expr) {
		var names []string
		for _, m := range sel {
			if m.Name == labels.MetricName && m.Type == labels.MatchEqual {
				names = append(names, m.Value)
			}
		}
		if len(names) == 0 {
			return fmt.Errorf("%w: only node exporter's, kube-state-metrics' and the kubelet's metrics may be read, each named in full, and a selector here names none", ErrAppMetricsHidden)
		}
		for _, n := range names {
			if !catalogueName(n) {
				return fmt.Errorf("%w: %s is not one of node exporter's, kube-state-metrics' or the kubelet's metrics, which alone may be read", ErrAppMetricsHidden, n)
			}
		}
	}
	return nil
}

// queryMetrics is query_metrics.
func (tb *Toolbox) queryMetrics(ctx context.Context, in map[string]any) sherlock.ToolResult {
	query := str(in, "query")
	if query == "" {
		return sherlock.ToolResult{Text: "Give the PromQL query.", Error: true}
	}
	m, fail := tb.metricsOf(ctx)
	if fail != nil {
		return *fail
	}
	w, err := windowOf(in, m.Now())
	if err != nil {
		return sherlock.ToolResult{Text: err.Error() + ".", Error: true}
	}
	if tb.hideApps(ctx) {
		if err := catalogueOnly(query); err != nil {
			if errors.Is(err, promscope.ErrParse) {
				return metricFailure(err)
			}
			return sherlock.ToolResult{Text: err.Error() + ".", Error: true}
		}
	}
	instant := flag(in, "instant")
	out := map[string]any{"query": query, "window": w}
	var res metrics.Result
	// ran keeps the query as the client sent it, narrowed to the asker:
	// the chart of the answer reads it again as each reader.
	ran := &ranQuery{Scoper: m.Scoper}
	var step time.Duration
	if instant {
		res, err = m.Client.Query(ctx, m.Scoper, query, w.End)
	} else {
		step = max(m.Scrape, w.End.Sub(w.Start)/rangePoints, time.Second).Round(time.Second)
		out["step"] = durationText(step)
		res, err = m.Client.QueryRange(ctx, ran, query, metrics.Range{Start: w.Start, End: w.End, Step: step})
	}
	if err != nil {
		return metricFailure(err)
	}
	out["resultType"] = res.Type
	if len(res.Warnings) > 0 {
		out["warnings"] = res.Warnings
	}
	if len(res.Cut) > 0 {
		out["cut"] = res.Cut
	}
	if text := reachText(m, w); text != "" {
		out["reach"] = text
	}
	drawn := false
	switch {
	case res.Scalar != nil:
		out["value"] = pointView(*res.Scalar)
	case res.Type == "string":
		out["value"] = res.Text
	default:
		series := summaries(res.Series, instant)
		out["total"] = len(series)
		if len(series) > maxDetailSeries {
			out["note"] = fmt.Sprintf("Only %d of %d series are summed up, those with the highest values; aggregate the query (sum by, topk) to see the rest.", maxDetailSeries, len(series))
			series = series[:maxDetailSeries]
		}
		if len(series) == 0 {
			out["note"] = "No series matched in this window: nothing by that name or those labels, nothing the person asking may see, or nothing kept so far back."
			if young := youngText(m, w, step); young != "" {
				out["note"] = young
			}
		}
		out["series"] = series
		drawn = !instant && len(series) > 0
	}
	b, _ := json.Marshal(out)
	result := sherlock.ToolResult{Text: string(scrub.JSON(b))}
	if drawn {
		result.Chart = chartOf(query, ran.query, w, step)
	}
	return result
}

// reachText says where the store's data begins, for a window that starts
// before it: what is before it is not missing, the store never had it.
func reachText(m Metrics, w window) string {
	if r := m.Reach; r != nil {
		if !w.Start.Before(r.From) {
			return ""
		}
		if !w.End.After(r.From) {
			return "The whole window is before the store's reach: " + r.BeforeText() + ". It holds nothing of this window; that is not a sign that nothing happened."
		}
		return "The window starts before the store's reach: " + r.BeforeText() + ". Before that it holds nothing; that is not a sign that nothing happened."
	}
	if m.Retention > 0 && w.Start.Before(m.Now().Add(-m.Retention)) {
		return fmt.Sprintf("The store keeps about %s of data: the window starts before that, so its start may be empty.", durationText(m.Retention))
	}
	return ""
}

// youngText says why a query matched nothing in a store that has just
// started, so that an empty answer is not read as no data.
func youngText(m Metrics, w window, step time.Duration) string {
	if !m.Reach.Waiting(w.End, step) {
		return ""
	}
	return "No series matched, because the store has just started: " + m.Reach.WaitingText(w.End, step) + ". A rate needs two scrapes, so this is not an absence of data: ask again after that, or read a gauge, which draws from the first scrape."
}

// ranQuery is a Scoper that keeps what it narrowed a query to.
type ranQuery struct {
	metrics.Scoper
	query string
}

func (r *ranQuery) Scope(ctx context.Context, query string) (string, error) {
	if r.Scoper == nil {
		return "", metrics.ErrNoScoper
	}
	out, err := r.Scoper.Scope(ctx, query)
	if err == nil {
		r.query = out
	}
	return out, err
}

// maxChartTitle bounds a chart's title.
const maxChartTitle = 100

// chartOf is the chart of a query_metrics call over a window, which the
// answer it runs in draws under its text (Phase 14): the query as it was
// asked and as it ran, narrowed to the asker, the window and step, and a
// title in the tool's own words: the metric, and the object or namespace
// the query names. None for a query that carries anything a scrub would mask: a
// chart's query is shown to everyone who reads the answer.
func chartOf(query, ran string, w window, step time.Duration) *sherlock.ChartRef {
	if ran == "" || scrub.Text(query) != query {
		return nil
	}
	expr, err := parser.NewParser(parser.Options{}).ParseExpr(query)
	if err != nil {
		return nil
	}
	var names []string
	equal := map[string]map[string]bool{}
	for _, sel := range parser.ExtractSelectors(expr) {
		for _, m := range sel {
			if m == nil || m.Type != labels.MatchEqual || m.Value == "" {
				continue
			}
			if m.Name == labels.MetricName {
				if !slices.Contains(names, m.Value) {
					names = append(names, m.Value)
				}
				continue
			}
			if equal[m.Name] == nil {
				equal[m.Name] = map[string]bool{}
			}
			equal[m.Name][m.Value] = true
		}
	}
	// one is the value a label is required to equal, when the query names
	// exactly one.
	one := func(label string) string {
		if len(equal[label]) != 1 {
			return ""
		}
		for v := range equal[label] {
			return v
		}
		return ""
	}
	obj := chartObject(one)
	title := "The query"
	switch len(names) {
	case 0:
	case 1:
		title = names[0]
	case 2:
		title = names[0] + " and " + names[1]
	default:
		title = fmt.Sprintf("%s and %d more", names[0], len(names)-1)
	}
	about := ""
	switch {
	case obj != nil && obj.Namespace != "":
		about = objectWord(obj.Kind) + " " + obj.Namespace + "/" + obj.Name
	case obj != nil:
		about = objectWord(obj.Kind) + " " + obj.Name
	case one(promscope.NamespaceLabel) != "":
		about = "namespace " + one(promscope.NamespaceLabel)
	}
	title, about = clipTitle(title), clipTitle(about)
	return &sherlock.ChartRef{Title: title, About: about, Query: query, Run: ran, Start: w.Start.UTC(), End: w.End.UTC(), StepSeconds: int(step / time.Second), Unit: chartUnit(expr, names), Object: obj}
}

// clipTitle cuts a title's words to maxChartTitle bytes, on a
// character's boundary.
func clipTitle(t string) string {
	if len(t) <= maxChartTitle {
		return t
	}
	return strings.ToValidUTF8(t[:maxChartTitle-len("…")], "") + "…"
}

// chartObject is the one object a query names by its labels: a pod, a
// claim or a workload (kube-state-metrics' labels) in a namespace, or a
// node.
func chartObject(one func(string) string) *sherlock.Ref {
	ns := one(promscope.NamespaceLabel)
	if ns != "" {
		for _, k := range []struct{ label, kind string }{{"pod", "Pod"}, {"persistentvolumeclaim", "PersistentVolumeClaim"}, {"deployment", "Deployment"}, {"statefulset", "StatefulSet"}, {"daemonset", "DaemonSet"}} {
			if name := one(k.label); name != "" {
				return &sherlock.Ref{Kind: k.kind, Namespace: ns, Name: name}
			}
		}
	}
	if node := one("node"); node != "" {
		return &sherlock.Ref{Kind: "Node", Name: node}
	}
	return nil
}

func objectWord(kind string) string {
	if kind == "PersistentVolumeClaim" {
		return "claim"
	}
	return strings.ToLower(kind)
}

// chartUnit is what a query's values are, read from its metrics' names as
// the drawers' application charts read them: a counter's rate of seconds
// is vCPU, of bytes a throughput, of anything else events a second; a
// quantile of a histogram of seconds or bytes is seconds or bytes; a
// gauge of bytes, seconds or a ratio is that. "" when it cannot be told:
// no name, names that disagree, a division of one series by another, or
// a count.
func chartUnit(expr parser.Expr, names []string) string {
	if len(names) == 0 {
		return ""
	}
	top := expr
	for {
		p, ok := top.(*parser.ParenExpr)
		if !ok {
			break
		}
		top = p.Expr
	}
	switch e := top.(type) {
	case *parser.BinaryExpr:
		if e.Op == parser.DIV {
			if _, ok := e.RHS.(*parser.NumberLiteral); !ok {
				return ""
			}
		}
	case *parser.AggregateExpr:
		if e.Op == parser.COUNT || e.Op == parser.COUNT_VALUES {
			return ""
		}
	}
	fns := map[string]bool{}
	parser.Inspect(expr, func(n parser.Node, _ []parser.Node) error {
		if c, ok := n.(*parser.Call); ok {
			fns[c.Func.Name] = true
		}
		return nil
	})
	unit := ""
	for i, n := range names {
		var u string
		switch {
		case fns["histogram_quantile"]:
			n = strings.TrimSuffix(n, "_bucket")
			u = suffixUnit(n, map[string]string{"_seconds": metrics.UnitSeconds, "_bytes": metrics.UnitBytes})
		case fns["rate"] || fns["irate"]:
			u = suffixUnit(n, map[string]string{"_seconds_total": metrics.UnitVCPU, "_bytes_total": metrics.UnitBytesPerSec})
			if u == "" {
				u = metrics.UnitPerSec
			}
		case fns["increase"]:
			u = suffixUnit(n, map[string]string{"_seconds_total": metrics.UnitSeconds, "_bytes_total": metrics.UnitBytes})
		default:
			u = suffixUnit(n, map[string]string{"_bytes": metrics.UnitBytes, "_seconds": metrics.UnitSeconds, "_ratio": metrics.UnitRatio})
		}
		if i > 0 && u != unit {
			return ""
		}
		unit = u
	}
	return unit
}

func suffixUnit(name string, by map[string]string) string {
	for suffix, unit := range by {
		if strings.HasSuffix(name, suffix) {
			return unit
		}
	}
	return ""
}

// seriesSummary is one series of query_metrics' answer.
type seriesSummary struct {
	Labels map[string]string `json:"labels"`
	// With instant, the value at the moment; otherwise the window's.
	Value   *pointJSON `json:"value,omitempty"`
	Points  int        `json:"points,omitempty"`
	First   *pointJSON `json:"first,omitempty"`
	Last    *pointJSON `json:"last,omitempty"`
	Lowest  *pointJSON `json:"lowest,omitempty"`
	Highest *pointJSON `json:"highest,omitempty"`
	Mean    *float64   `json:"mean,omitempty"`
	Chart   *chartJSON `json:"chart,omitempty"`
	top     float64
}

// pointJSON is a moment and a value, as the model reads it.
type pointJSON struct {
	At    string  `json:"at"`
	Value float64 `json:"value"`
}

func pointView(p metrics.Point) pointJSON {
	v := p.V
	if math.IsNaN(v) || math.IsInf(v, 0) {
		v = 0
	}
	return pointJSON{At: p.T.UTC().Format(time.RFC3339), Value: round(v)}
}

// round keeps six significant digits: enough to compare, short to read.
func round(v float64) float64 {
	if v == 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	f, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 6, 64), 64)
	return f
}

// summaries sums each series up, the highest first.
func summaries(list []metrics.Series, instant bool) []seriesSummary {
	out := make([]seriesSummary, 0, len(list))
	for _, s := range list {
		sum := seriesSummary{Labels: maskLabels(s.Labels)}
		pts := finite(s.Points)
		if len(pts) == 0 {
			continue
		}
		if instant || len(s.Points) == 1 {
			p := pointView(pts[len(pts)-1])
			sum.Value, sum.top = &p, pts[len(pts)-1].V
			out = append(out, sum)
			continue
		}
		lo, hi, total := pts[0], pts[0], 0.0
		for _, p := range pts {
			if p.V < lo.V {
				lo = p
			}
			if p.V > hi.V {
				hi = p
			}
			total += p.V
		}
		first, last, low, high := pointView(pts[0]), pointView(pts[len(pts)-1]), pointView(lo), pointView(hi)
		mean := round(total / float64(len(pts)))
		sum.Points, sum.First, sum.Last, sum.Lowest, sum.Highest, sum.Mean, sum.top = len(pts), &first, &last, &low, &high, &mean, hi.V
		sum.Chart = spread(pts, chartPoints)
		out = append(out, sum)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].top > out[j].top })
	return out
}

func finite(pts []metrics.Point) []metrics.Point {
	out := pts[:0:0]
	for _, p := range pts {
		if !math.IsNaN(p.V) && !math.IsInf(p.V, 0) {
			out = append(out, p)
		}
	}
	return out
}

// chartJSON is a series' shape: a value every so often from a moment,
// null where the series has no point near it. It is a few hundred bytes
// a series, where the points with their moments would be thousands.
type chartJSON struct {
	From   string     `json:"from"`
	Every  string     `json:"every"`
	Values []*float64 `json:"values"`
}

// spread is a series' shape in at most n values, at moments evenly spread
// from its first point to its last: each the point nearest that moment,
// within half the spacing.
func spread(pts []metrics.Point, n int) *chartJSON {
	n = min(n, len(pts))
	if n == 0 {
		return nil
	}
	from, to := pts[0].T, pts[len(pts)-1].T
	every := time.Duration(0)
	if n > 1 {
		every = (to.Sub(from) / time.Duration(n-1)).Round(time.Second)
	}
	out := &chartJSON{From: from.UTC().Format(time.RFC3339), Every: durationText(every), Values: make([]*float64, n)}
	j := 0
	for i := range n {
		at := from.Add(time.Duration(i) * every)
		for j+1 < len(pts) && absDuration(pts[j+1].T.Sub(at)) <= absDuration(pts[j].T.Sub(at)) {
			j++
		}
		if every == 0 || absDuration(pts[j].T.Sub(at)) <= every/2 {
			v := round(pts[j].V)
			out.Values[i] = &v
		}
	}
	return out
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// signedAddress is an address whose query carries a signature or a
// token: a presigned S3 or Cloud Storage link, an Azure SAS, an address
// with an access token.
var signedAddress = regexp.MustCompile(`(?i)[?&](?:x-amz-signature|x-amz-credential|x-amz-security-token|x-goog-signature|x-goog-credential|signature|sig|access_token|token|auth|api_key|apikey|key)=`)

// maskLabels is a series' labels as a tool returns them: a value under a
// name that holds secrets, a signed address and anything that looks like
// a credential masked (scrub's rules for every tool's result).
func maskLabels(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		switch {
		case k == labels.MetricName:
			out[k] = v
		case scrub.SecretName(k) || signedAddress.MatchString(v) || scrub.Credential(v):
			out[k] = scrub.Redacted
		default:
			out[k] = scrub.Text(v)
		}
	}
	return out
}

// selectorsOf are list_metrics' series selectors, or why there are none:
// one, and for a node with its address known a second for node exporter's
// series, which carry the node's address in instance and not its name.
func selectorsOf(in map[string]any, catalogue bool, nodeIP string) ([]string, error) {
	var m []string
	add := func(label, op, value string) { m = append(m, label+op+strconv.Quote(value)) }
	ns, pod, wl, node, name := str(in, "namespace"), str(in, "pod"), str(in, "workload"), str(in, "node"), str(in, "name")
	if ns != "" {
		add(promscope.NamespaceLabel, "=", ns)
	}
	switch {
	case pod != "":
		add("pod", "=", pod)
	case wl != "":
		add("pod", "=~", regexp.QuoteMeta(wl)+"-.+")
	}
	if name != "" {
		add(labels.MetricName, "=~", ".*"+regexp.QuoteMeta(name)+".*")
	}
	if catalogue {
		m = append(m, catalogueMatcher())
	}
	if (pod != "" || wl != "") && ns == "" {
		return nil, errors.New("give the namespace of the pod or workload too")
	}
	if node == "" {
		if len(m) == 0 || len(m) == 1 && catalogue {
			return nil, errors.New("name an object (namespace, pod, workload or node), part of a metric's name, or both")
		}
		return []string{"{" + strings.Join(m, ", ") + "}"}, nil
	}
	out := []string{"{" + strings.Join(append(slices.Clone(m), `node=`+strconv.Quote(node)), ", ") + "}"}
	if nodeIP != "" {
		out = append(out, "{"+strings.Join(append(slices.Clone(m), `instance=~`+strconv.Quote(regexp.QuoteMeta(nodeIP)+":[0-9]+")), ", ")+"}")
	}
	return out, nil
}

// nodeIP is a node's internal address, as the person asking may read the
// node; "" when they may not, or it has none.
func (tb *Toolbox) nodeIP(ctx context.Context, node string) string {
	code, b := tb.get(ctx, "nodes/"+pathEsc(node), nil)
	if code != http.StatusOK {
		return ""
	}
	var row struct {
		InternalIP string `json:"internalIP"`
	}
	_ = json.Unmarshal(b, &row)
	return row.InternalIP
}

// metricEntry is one metric of list_metrics' answer.
type metricEntry struct {
	Name   string              `json:"name"`
	Type   string              `json:"type,omitempty"`
	Help   string              `json:"help,omitempty"`
	Unit   string              `json:"unit,omitempty"`
	Series int                 `json:"series"`
	Labels map[string][]string `json:"labels,omitempty"`
}

// listMetrics is list_metrics.
func (tb *Toolbox) listMetrics(ctx context.Context, in map[string]any) sherlock.ToolResult {
	hide := tb.hideApps(ctx)
	ip := ""
	if node := str(in, "node"); node != "" && tb.c.API != nil {
		ip = tb.nodeIP(ctx, node)
	}
	sel, err := selectorsOf(in, hide, ip)
	if err != nil {
		return sherlock.ToolResult{Text: strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + ".", Error: true}
	}
	m, fail := tb.metricsOf(ctx)
	if fail != nil {
		return *fail
	}
	w, err := windowOf(in, m.Now())
	if err != nil {
		return sherlock.ToolResult{Text: err.Error() + ".", Error: true}
	}
	list, warn, err := m.Client.Series(ctx, m.Scoper, sel, w.Start, w.End)
	if err != nil {
		return metricFailure(err)
	}
	by := map[string]*metricEntry{}
	values := map[string]map[string]map[string]bool{}
	for _, s := range list {
		name := s[labels.MetricName]
		if name == "" || hide && !catalogueName(name) {
			continue
		}
		e, ok := by[name]
		if !ok {
			e = &metricEntry{Name: name}
			by[name], values[name] = e, map[string]map[string]bool{}
		}
		e.Series++
		for k, v := range maskLabels(s) {
			if k == labels.MetricName {
				continue
			}
			if values[name][k] == nil {
				values[name][k] = map[string]bool{}
			}
			values[name][k][v] = true
		}
	}
	names := make([]string, 0, len(by))
	for n := range by {
		names = append(names, n)
	}
	sort.Strings(names)
	out := map[string]any{"selectors": sel, "window": w, "total": len(names)}
	if len(warn) > 0 {
		out["warnings"] = warn
	}
	if len(names) > maxListNames {
		out["note"] = fmt.Sprintf("Only the first %d of %d metrics are listed: narrow the request, by a part of the name or an object.", maxListNames, len(names))
		names = names[:maxListNames]
	}
	if text := reachText(m, w); text != "" {
		out["reach"] = text
	}
	if len(names) == 0 {
		out["note"] = "No metric matched in this window: nothing scraped from that object, nothing by that name, nothing the person asking may see, or nothing kept so far back."
		if young := youngText(m, w, m.Scrape); young != "" {
			out["note"] = young
		}
	}
	entries := make([]metricEntry, 0, len(names))
	for i, n := range names {
		e := by[n]
		e.Labels = map[string][]string{}
		for k, set := range values[n] {
			vals := make([]string, 0, len(set))
			for v := range set {
				vals = append(vals, v)
			}
			sort.Strings(vals)
			if len(vals) > maxExampleLabels {
				vals = append(vals[:maxExampleLabels], fmt.Sprintf("… %d more", len(set)-maxExampleLabels))
			}
			e.Labels[k] = vals
		}
		if i < maxHelpNames {
			if md, err := m.Client.Metadata(ctx, m.Scoper, n); err == nil && len(md) > 0 {
				e.Type, e.Help, e.Unit = md[0].Type, md[0].Help, md[0].Unit
			}
		}
		entries = append(entries, *e)
	}
	if len(names) > maxHelpNames {
		out["help"] = fmt.Sprintf("The meaning is read for the first %d metrics; ask for a part of a name to read the others'.", maxHelpNames)
	}
	out["metrics"] = entries
	b, _ := json.Marshal(out)
	return sherlock.ToolResult{Text: string(scrub.JSON(b))}
}
