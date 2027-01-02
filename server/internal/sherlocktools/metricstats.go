package sherlocktools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/scrub"
	"github.com/ucesys/221b/server/internal/sherlock"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/timeline"
)

// The tools that explain (Phase 14 M3, MX-15; docs/observability.md, "The
// tools" and "Looking back at a past event"): describe_metric, a series'
// profile, its usual range, its trend and the time to its limit;
// find_changes, what changed most on an object between a window and a
// baseline; compare_peers, which pod, replica or node differs from its
// siblings; correlate_metrics, what moved with a series and what moved
// first; backtest_signature, how a signature would have done over the
// history the store holds; and incident_timeline, everything that
// happened on and around an object in a window, in order.
//
// Each takes a time window and answers with findings, never samples: the
// statistics package (stats) reads the points in the server and the tool
// returns what it found, a few figures and the moments that matter. Each
// asks the store as the person asking may read it, through the Scoper of
// list_metrics and query_metrics (MetricsScoperFor), refuses an object
// they may not see before it asks anything (a node needs list nodes), and
// reads only the profiles of objects they may see. What each returns is
// scrubbed, and with Hide application metrics from AI on, each reads the
// catalogue's metrics alone.

// Observe is what the explaining tools need beyond the store: who may see
// what, the profiles kept, the statistics, the timeline and the
// signatures, for one person or identity in one cluster. Package api gives
// it (Console.Observe, metrictools.go); a field left nil makes the tool
// that needs it say so.
type Observe struct {
	// May says whether the person asking may see an object: a node needs
	// list nodes, the cluster itself every namespace, anything else its
	// namespace. Nil sees nothing.
	May func(firetest.Object) bool
	// Profiles are the series' profiles the nightly pass keeps (B).
	Profiles profiles.Reader
	// Catalogue is the curated catalogue, whose keys describe_metric
	// takes for a metric.
	Catalogue profiles.CatalogueFunc
	// The statistics (A): a profile made on the fly, the profile tests,
	// the ranking of changes, the odd ones among peers and the
	// correlations.
	Classify     stats.ClassifyFunc
	Tests        map[string]stats.TestFunc
	RankChanges  stats.RankChangesFunc
	ComparePeers stats.ComparePeersFunc
	Correlate    stats.CorrelateFunc
	// TrendOf tests the floors of a window for a trend, with its slope's
	// range, and Arrival says when a trend reaches a limit, earliest to
	// latest, beyond a day too (stats.TrendOf, stats.Arrival).
	TrendOf func(points []metrics.Point) stats.Trend
	Arrival func(tr stats.Trend, lim stats.Limit, now time.Time) (stats.Span, bool)
	// Timeline builds the incident timeline (D).
	Timeline timeline.Builder
	// Backtest replays a signature (firetest.Backtest, or the backtest
	// that knows the profile tests, B's firetest.BacktestOptions.Backtest);
	// Signature finds one by its check name.
	Backtest  firetest.BacktestFunc
	Signature func(ctx context.Context, check string) (Signature, bool, error)
}

// Signature is what backtest_signature needs of a signature: its newest
// version's firing test, the time its outcome is looked for in, and
// whether it is live (a live signature's metric is read even with
// application metrics hidden, as the design says).
type Signature struct {
	Check, Title, State string
	Version             int
	Spec                firetest.Spec
	Within              time.Duration
	Live                bool
}

// Bounds of what the explaining tools read and return.
const (
	// maxFindings is how many changes, odd peers or correlations a tool
	// returns, the largest first.
	maxFindings = 10
	// maxObjectMetrics is how many of an object's metrics find_changes
	// and correlate_metrics read; maxOthers how many series correlate
	// against.
	maxObjectMetrics = 30
	maxOthers        = 200
	// maxProfiles is how many profiles describe_metric describes.
	maxProfiles = 10
	// maxTimelineLines is how many lines incident_timeline returns, and
	// maxTimelineWindow its longest window (as the Timeline's).
	maxTimelineLines  = 50
	maxTimelineWindow = 7 * 24 * time.Hour
	// profileHistory is how far back a profile made on the fly reads
	// (decision 6), at profileStep, by avg_over_time.
	profileHistory = 14 * 24 * time.Hour
	profileStep    = 5 * time.Minute
	// minPeers is the fewest siblings compare_peers compares (decision
	// 11); maxLag the steps correlate looks either way.
	minPeers = 3
	maxLag   = 10
	// backtestFor bounds a backtest run as a tool.
	backtestFor = 3 * time.Minute
	// noCycle is the floor's span when a series has no cycle (decision 5).
	noCycle = 30 * time.Minute
)

// objectProps are the properties that name an object.
var objectProps = map[string]string{
	"kind":      "enum:Pod,Deployment,StatefulSet,DaemonSet,Node,PersistentVolumeClaim|The object's kind.",
	"namespace": "string|Its namespace (none for a node).",
	"name":      "string|Its name.",
}

func statsSchema(required []string, own map[string]string) json.RawMessage {
	props := map[string]string{}
	for k, v := range objectProps {
		props[k] = v
	}
	for k, v := range own {
		props[k] = v
	}
	return metricsSchema(required, props)
}

// statTools are the explaining tools, in the toolset after the metric
// tools.
var statTools = []tool{
	{
		def: sherlock.ToolDef{Name: "describe_metric", Description: "A metric's profile on a workload, node or volume claim: what kind of series it is (constant, a quiet counter, seasonal, oscillating, noisy, trending), its usual range (median, the 1st and 99th percentiles), its cycle, its trend per hour, its limit and how long until it reaches it at that trend; and, over the time window, whether it is on course to its limit. Read from the profile the console keeps, or made now over what the store holds when there is none, saying so: say which with any figure you quote. Never the samples. Without a metric, every profile kept for the object.", InputSchema: statsSchema([]string{"kind", "name"}, map[string]string{
			"metric": "string|The metric's name (container_memory_working_set_bytes) or a catalogue key (workload.memory-floor); none for every profile kept of the object.",
			"window": sixHours("90d"),
		})},
		label: func(in map[string]any) string {
			return "Describe " + firstOf(str(in, "metric"), "the metrics") + " of " + objectLabel(in)
		},
		run: (*Toolbox).describeMetric,
	},
	{
		def: sherlock.ToolDef{Name: "find_changes", Description: "Which series of an object changed most between the time window and a baseline, and when each change began: the hours just before the window, and the same hours a week earlier where the store reaches, the larger change counting. Ranked by how far each moved from its baseline in robust terms, not by a significance test. Answers the ten largest, each with its metric, labels, the level before and after, the direction and the onset; never the samples.", InputSchema: statsSchema([]string{"kind", "name"}, map[string]string{
			"metric": "string|Only metrics whose name contains this.",
		})},
		label: func(in map[string]any) string { return "Find what changed on " + objectLabel(in) },
		run:   (*Toolbox).findChanges,
	},
	{
		def: sherlock.ToolDef{Name: "compare_peers", Description: "Which pod of a workload, or which node of the cluster, differs from its siblings in a metric over the time window, and how far: each odd one with its value, the siblings' median and the direction (a robust z above 3.5, among at least 3). Give a workload, or a node to compare with every node.", InputSchema: statsSchema([]string{"kind", "metric"}, map[string]string{
			"metric": "string|The metric to compare, by its name: a counter is compared by how much each counted in the window.",
		})},
		label: func(in map[string]any) string {
			return "Compare " + str(in, "metric") + " among the peers of " + objectLabel(in)
		},
		run: (*Toolbox).comparePeers,
	},
	{
		def: sherlock.ToolDef{Name: "correlate_metrics", Description: "Which series of an object moved together with one of its metrics over the time window, and which moved first: each with its correlation (Spearman, on the changes from one step to the next, at least 0.6) and how long before or after the metric it moved. The ten strongest; never the samples.", InputSchema: statsSchema([]string{"kind", "name", "metric"}, map[string]string{
			"metric": "string|The metric the others are held against (a latency, an error rate), by its name.",
		})},
		label: func(in map[string]any) string { return "Correlate " + str(in, "metric") + " on " + objectLabel(in) },
		run:   (*Toolbox).correlateMetrics,
	},
	{
		def: sherlock.ToolDef{Name: "backtest_signature", Description: "How a signature (an early-warning rule of Observability › Signatures, by its check name) would have done over the history the store holds, as the person asking may read it: how often it would have fired, how many of those fell during a planned change, how many were followed by its outcome, and the median warning given. Nothing is saved; the signature's own backtest is on its page.", InputSchema: metricsSchema([]string{"check"}, map[string]string{
			"check":  "string|The signature's check name, such as engine.fabric-drop.",
			"window": "string|How far back to replay, as Prometheus writes durations (default: everything the store holds, at most 90d).",
		})},
		label: func(in map[string]any) string { return "Backtest the signature " + str(in, "check") },
		run:   (*Toolbox).backtestSignature,
	},
	{
		def: sherlock.ToolDef{Name: "incident_timeline", Description: "Everything that happened on and around an object in the time window, in order: Helm revisions, Watson commands and approved changes, rollouts and replica changes, pods deleted, nodes cordoned, restarts with their reason, node conditions, metric moments, trends, anomalies and early warnings, alerts of Kubernetes and of the cluster's Prometheus, and cases, each with its source. Without an object, the whole cluster. At most 50 lines.", InputSchema: metricsSchema(nil, map[string]string{
			"kind":      "enum:Pod,Deployment,StatefulSet,DaemonSet,Node,PersistentVolumeClaim|The object's kind; none for the whole cluster.",
			"namespace": "string|Its namespace (none for a node).",
			"name":      "string|Its name.",
			"show":      "enum:everything,changes,kubernetes,alerts,anomalies|Which lines (default everything); kubernetes is restarts and node conditions.",
			"window":    sixHours("7d"),
		})},
		label: func(in map[string]any) string {
			if str(in, "name") == "" {
				return "The cluster's timeline"
			}
			return "The timeline of " + objectLabel(in)
		},
		run: (*Toolbox).incidentTimeline,
	},
}

// objectLabel is an object as a step's label says it.
func objectLabel(in map[string]any) string {
	return firstOf(str(in, "kind"), "object") + " " + nsName(in)
}

// --- objects, access and windows ---

// kindOf reads a kind as a person or a model writes it.
func kindOf(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "pod", "pods":
		return "Pod"
	case "deployment", "deployments", "deploy":
		return "Deployment"
	case "statefulset", "statefulsets", "sts":
		return "StatefulSet"
	case "daemonset", "daemonsets", "ds":
		return "DaemonSet"
	case "node", "nodes":
		return "Node"
	case "persistentvolumeclaim", "persistentvolumeclaims", "pvc", "claim":
		return "PersistentVolumeClaim"
	}
	return ""
}

func workloadKind(kind string) bool {
	return kind == "Deployment" || kind == "StatefulSet" || kind == "DaemonSet"
}

// objectOf is the object a call names, in the toolbox's cluster.
func (tb *Toolbox) objectOf(in map[string]any) (firetest.Object, error) {
	raw, ns, name := str(in, "kind"), str(in, "namespace"), str(in, "name")
	kind := kindOf(raw)
	switch {
	case raw == "":
		return firetest.Object{}, errors.New("give the object's kind: Pod, Deployment, StatefulSet, DaemonSet, Node or PersistentVolumeClaim")
	case kind == "":
		return firetest.Object{}, fmt.Errorf("%q is not a kind these tools read: Pod, Deployment, StatefulSet, DaemonSet, Node or PersistentVolumeClaim", raw)
	case name == "":
		return firetest.Object{}, errors.New("give the object's name")
	case kind == "Node" && ns != "":
		return firetest.Object{}, errors.New("a node has no namespace")
	case kind != "Node" && ns == "":
		return firetest.Object{}, fmt.Errorf("give the namespace of the %s", objectWord(kind))
	}
	o := firetest.Object{Cluster: tb.clusterID(), Kind: kind, Namespace: ns, Name: name}
	if kind == "Node" {
		o.Node = name
	}
	if workloadKind(kind) {
		o.WorkloadKind, o.WorkloadName = kind, name
	}
	return o, nil
}

func (tb *Toolbox) clusterID() string {
	if tb.cluster == "" {
		return clusters.LocalID
	}
	return tb.cluster
}

// objectText is an object as a result names it.
func objectText(o firetest.Object) string {
	if o.Namespace == "" {
		return o.Kind + " " + o.Name
	}
	return o.Kind + " " + o.Namespace + "/" + o.Name
}

func objectRef(o firetest.Object) sherlock.Ref {
	return sherlock.Ref{Kind: o.Kind, Namespace: o.Namespace, Name: o.Name}
}

// may says whether the person asking may see an object.
func (o *Observe) may(obj firetest.Object) bool {
	return o != nil && o.May != nil && o.May(obj)
}

// refusedObject is the answer for an object the person may not see,
// before anything is asked of the store.
func refusedObject(obj firetest.Object) sherlock.ToolResult {
	why := "its namespace " + obj.Namespace + " is not one they may see"
	switch obj.Kind {
	case "Node":
		why = "seeing a node's metrics needs list nodes"
	case "Cluster":
		why = "the cluster as a whole is seen only by who sees every namespace"
	}
	return sherlock.ToolResult{Text: scrub.Text("Refused: " + objectText(obj) + ": " + why + ". The person asking may not see this, and nothing was asked of the store."), Error: true}
}

// observeOf is the store and what the explaining tools need, as the
// person asking may read them, or a failed result saying why there are
// none.
func (tb *Toolbox) observeOf(ctx context.Context) (Metrics, *Observe, *sherlock.ToolResult) {
	m, fail := tb.metricsOf(ctx)
	if fail != nil {
		return m, nil, fail
	}
	if tb.c.Observe == nil {
		return m, nil, &sherlock.ToolResult{Text: "This console does not explain metrics yet: its statistics are not wired.", Error: true}
	}
	o, err := tb.c.Observe(tb.ctx(ctx))
	if err == nil && o == nil {
		err = errors.New("there is nobody to read them as")
	}
	if err != nil {
		return m, nil, &sherlock.ToolResult{Text: scrub.Text("What the person asking may see cannot be asked, so nothing is read: " + strings.TrimSuffix(err.Error(), ".") + "."), Error: true}
	}
	return m, o, nil
}

// notWired is the answer of a tool whose part is missing.
func notWired(what string) sherlock.ToolResult {
	return sherlock.ToolResult{Text: "This console cannot " + what + " yet: that part is not wired.", Error: true}
}

// windowWith reads end and window, with a tool's own default and longest.
func windowWith(in map[string]any, now time.Time, def, longest time.Duration) (window, error) {
	if str(in, "window") == "" {
		in = withKey(in, "window", durationText(def))
	}
	w, err := windowOf(in, now)
	if err != nil {
		return w, err
	}
	if longest > 0 && w.End.Sub(w.Start) > longest {
		w.Start = w.End.Add(-longest)
	}
	return w, nil
}

// withKey is in with one more key, in left as it is.
func withKey(in map[string]any, k string, v any) map[string]any {
	out := make(map[string]any, len(in)+1)
	for a, b := range in {
		out[a] = b
	}
	out[k] = v
	return out
}

// stepOf is a range's step over a window: the larger of the scrape
// interval and a 240th of the window, as the drawers' charts take it.
func stepOf(m Metrics, d time.Duration) time.Duration {
	return max(m.Scrape, d/rangePoints, time.Second).Round(time.Second)
}

// rateWindow is a rate's window at a step: the larger of four scrape
// intervals and the step, as the charts take it.
func rateWindow(m Metrics, step time.Duration) time.Duration {
	scrape := m.Scrape
	if scrape <= 0 {
		scrape = firetest.DefaultScrape
	}
	return max(4*scrape, step)
}

// isCounter says whether a metric is a counter, read as a rate: its type
// as the store's metadata gives it, else by its name. On a real
// kube-prometheus-stack 600 of 842 counters were named so and 34 gauges
// were, so the name alone would read a quarter of the counters as gauges.
func isCounter(ctx context.Context, m Metrics, name string) bool {
	if md, err := m.Client.Metadata(ctx, m.Scoper, name); err == nil && len(md) > 0 && md[0].Type != "" && md[0].Type != "unknown" {
		return md[0].Type == "counter"
	}
	return counterName(name)
}

// counterName says whether a metric is a counter by its name, as the
// exporters name theirs.
func counterName(name string) bool {
	for _, s := range []string{"_total", "_count", "_sum"} {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	return false
}

// skippedName is a series no tool compares as it is: a histogram's
// buckets, a counter's creation time, the scrape's own.
func skippedName(name string) bool {
	return strings.HasSuffix(name, "_bucket") || strings.HasSuffix(name, "_created") || strings.HasPrefix(name, "scrape_") || name == "up"
}

// validName is a metric's name, of which a tool builds its queries.
var validName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// selectors are an object's series selectors, without their braces:
// one for a pod, a workload's pods or a claim, and for a node one by its
// name and, with its address known, one by node exporter's instance.
func (tb *Toolbox) selectors(ctx context.Context, obj firetest.Object) []string {
	q := strconv.Quote
	switch obj.Kind {
	case "Pod":
		return []string{promscope.NamespaceLabel + "=" + q(obj.Namespace) + ", pod=" + q(obj.Name)}
	case "PersistentVolumeClaim":
		return []string{promscope.NamespaceLabel + "=" + q(obj.Namespace) + ", persistentvolumeclaim=" + q(obj.Name)}
	case "Node":
		out := []string{"node=" + q(obj.Name)}
		if tb.c.API != nil {
			if ip := tb.nodeIP(ctx, obj.Name); ip != "" {
				out = append(out, "instance=~"+q(regexp.QuoteMeta(ip)+":[0-9]+"))
			}
		}
		return out
	}
	return []string{promscope.NamespaceLabel + "=" + q(obj.Namespace) + ", pod=~" + q(regexp.QuoteMeta(obj.Name)+"-.+")}
}

// seriesQuery is a metric on an object as a query: each selector's
// series, a counter as its rate, put together with or.
func seriesQuery(name string, sels []string, rate time.Duration) string {
	parts := make([]string, len(sels))
	for i, s := range sels {
		sel := name
		if s != "" {
			sel += "{" + s + "}"
		}
		if rate > 0 {
			sel = "rate(" + sel + "[" + durationText(rate) + "])"
		}
		parts[i] = sel
	}
	return strings.Join(parts, " or ")
}

// guard keeps a query to the catalogue's metrics, for Hide application
// metrics from AI, as catalogueOnly does, and allows the names given
// beside them (a live signature's metric).
func guard(query string, allow ...string) error {
	if len(allow) == 0 {
		return catalogueOnly(query)
	}
	expr, err := parser.NewParser(parser.Options{}).ParseExpr(query)
	if err != nil {
		return fmt.Errorf("%w: %v", promscope.ErrParse, err)
	}
	for _, sel := range parser.ExtractSelectors(expr) {
		named := false
		for _, m := range sel {
			if m.Name != labels.MetricName || m.Type != labels.MatchEqual {
				continue
			}
			named = true
			if !catalogueName(m.Value) && !slices.Contains(allow, m.Value) {
				return fmt.Errorf("%w: %s is not one of node exporter's, kube-state-metrics' or the kubelet's metrics, nor the live signature's, which alone may be read", ErrAppMetricsHidden, m.Value)
			}
		}
		if !named {
			return fmt.Errorf("%w: only node exporter's, kube-state-metrics' and the kubelet's metrics may be read, each named in full, and a selector here names none", ErrAppMetricsHidden)
		}
	}
	return nil
}

// asker is a Querier that asks the store as the person asking: every
// query is narrowed by their Scoper, and with application metrics hidden
// refused unless it reads the catalogue's (or the names allowed).
type asker struct {
	m     Metrics
	hide  bool
	allow []string
}

func (a asker) Query(ctx context.Context, q string, at time.Time) (metrics.Result, error) {
	if a.hide {
		if err := guard(q, a.allow...); err != nil {
			return metrics.Result{}, err
		}
	}
	return a.m.Client.Query(ctx, a.m.Scoper, q, at)
}

func (a asker) QueryRange(ctx context.Context, q string, r metrics.Range) (metrics.Result, error) {
	if a.hide {
		if err := guard(q, a.allow...); err != nil {
			return metrics.Result{}, err
		}
	}
	return a.m.Client.QueryRange(ctx, a.m.Scoper, q, r)
}

// hiddenName answers a metric that may not be read with application
// metrics hidden.
func hiddenName(name string) sherlock.ToolResult {
	return sherlock.ToolResult{Text: fmt.Sprintf("%v: %s is not one of node exporter's, kube-state-metrics' or the kubelet's metrics, which alone may be read.", ErrAppMetricsHidden, name), Error: true}
}

// objectMetrics are the names of an object's metrics in a window, as the
// person may see them: those whose name contains part, the catalogue's
// alone with application metrics hidden, without histograms' buckets,
// sorted; cut says how many were left out past maxObjectMetrics.
func (tb *Toolbox) objectMetrics(ctx context.Context, m Metrics, sels []string, part string, hide bool, w window) (names []string, cut int, err error) {
	match := make([]string, len(sels))
	for i, s := range sels {
		if hide {
			s += ", " + catalogueMatcher()
		}
		if part != "" {
			s += ", " + labels.MetricName + "=~" + strconv.Quote(".*"+regexp.QuoteMeta(part)+".*")
		}
		match[i] = "{" + s + "}"
	}
	list, _, err := m.Client.Series(ctx, m.Scoper, match, w.Start, w.End)
	if err != nil {
		return nil, 0, err
	}
	seen := map[string]bool{}
	for _, s := range list {
		n := s[labels.MetricName]
		if n == "" || seen[n] || skippedName(n) || !validName.MatchString(n) || hide && !catalogueName(n) {
			continue
		}
		seen[n] = true
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) > maxObjectMetrics {
		cut = len(names) - maxObjectMetrics
		names = names[:maxObjectMetrics]
	}
	return names, cut, nil
}

// named gives each series the metric's name, which a rate drops.
func named(list []metrics.Series, name string) []metrics.Series {
	out := make([]metrics.Series, 0, len(list))
	for _, s := range list {
		l := make(map[string]string, len(s.Labels)+1)
		for k, v := range s.Labels {
			l[k] = v
		}
		l[labels.MetricName] = name
		out = append(out, metrics.Series{Labels: l, Points: finite(s.Points)})
	}
	return out
}

// split cuts each series at a moment: the points before it, and those at
// and after it.
func split(list []metrics.Series, at time.Time) (before, after []metrics.Series) {
	for _, s := range list {
		b := metrics.Series{Labels: s.Labels}
		a := metrics.Series{Labels: s.Labels}
		for _, p := range s.Points {
			if p.T.Before(at) {
				b.Points = append(b.Points, p)
			} else {
				a.Points = append(a.Points, p)
			}
		}
		if len(b.Points) > 0 {
			before = append(before, b)
		}
		if len(a.Points) > 0 {
			after = append(after, a)
		}
	}
	return before, after
}

// shifted moves each series' points by d.
func shifted(list []metrics.Series, d time.Duration) []metrics.Series {
	out := make([]metrics.Series, len(list))
	for i, s := range list {
		pts := make([]metrics.Point, len(s.Points))
		for j, p := range s.Points {
			pts[j] = metrics.Point{T: p.T.Add(d), V: p.V}
		}
		out[i] = metrics.Series{Labels: s.Labels, Points: pts}
	}
	return out
}

// labelsOf is a finding's labels as a tool returns them: masked, without
// the metric's name, which is said beside them.
func labelsOf(l map[string]string) map[string]string {
	out := maskLabels(l)
	delete(out, labels.MetricName)
	return out
}

// seriesKey tells series apart by their labels.
func seriesKey(l map[string]string) string {
	keys := make([]string, 0, len(l))
	for k := range l {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + l[k] + "\x00")
	}
	return b.String()
}

func rfc(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func ptr(v float64) *float64 {
	v = round(v)
	return &v
}

// reachFrom is the oldest moment the store holds data of (its reach, as
// the charts read it: metrics.Client.Reach), else now less the retention
// its source's last test found, and whether either is known.
func reachFrom(m Metrics) (time.Time, bool) {
	if r := m.Reach; r != nil && !r.From.IsZero() {
		return r.From, true
	}
	if m.Retention > 0 {
		return m.Now().Add(-m.Retention), true
	}
	return time.Time{}, false
}

// withReach adds to an answer where its window starts before the store's
// reach, in the words of query_metrics.
func withReach(out map[string]any, m Metrics, w window) {
	if text := reachText(m, w); text != "" {
		out["reach"] = text
	}
}

// result is a tool's answer, scrubbed.
func result(out any, refs ...sherlock.Ref) sherlock.ToolResult {
	b, _ := json.Marshal(out)
	return sherlock.ToolResult{Text: string(scrub.JSON(b)), Refs: refs}
}

func failed(err error) sherlock.ToolResult {
	return sherlock.ToolResult{Text: scrub.Text(upper(strings.TrimSuffix(err.Error(), ".")) + "."), Error: true}
}

func upper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// --- describe_metric ---

// profileView is a profile as describe_metric returns it: what kind of
// series, its usual range, its cycle, trend and limit, and its basis.
type profileView struct {
	Metric       string           `json:"metric"`
	CatalogueKey string           `json:"catalogueKey,omitempty"`
	Kind         string           `json:"kind"`
	Counter      bool             `json:"counter,omitempty"`
	Constant     *float64         `json:"constant,omitempty"`
	Usual        map[string]any   `json:"usual"`
	Cycle        string           `json:"cycle,omitempty"`
	Season       string           `json:"season,omitempty"`
	TrendPerHour *float64         `json:"trendPerHour,omitempty"`
	Limit        map[string]any   `json:"limit,omitempty"`
	Now          *pointJSON       `json:"now,omitempty"`
	ToLimit      string           `json:"toLimit,omitempty"`
	Basis        map[string]any   `json:"basis"`
	Excluded     []map[string]any `json:"excluded,omitempty"`
	Trend        map[string]any   `json:"trendInWindow,omitempty"`
	Course       *stats.Finding   `json:"onCourse,omitempty"`
	CourseNote   string           `json:"onCourseNote,omitempty"`
	MadeNow      string           `json:"madeNow,omitempty"`
	ReadFrom     string           `json:"readFrom,omitempty"`
}

func viewOf(p stats.Profile) profileView {
	v := profileView{Metric: p.Metric, CatalogueKey: p.CatalogueKey, Kind: p.Kind, Counter: p.Counter,
		Usual: map[string]any{"median": round(p.Median), "low": round(p.Low), "high": round(p.High), "min": round(p.Min), "max": round(p.Max), "spread": round(p.MAD)},
		Basis: map[string]any{"from": rfc(p.HistoryStart), "to": rfc(p.HistoryEnd), "samples": p.Samples, "series": p.Series, "profiledAt": rfc(p.ProfiledAt)}}
	if p.Constant != nil {
		v.Constant = ptr(*p.Constant)
	}
	if p.Counter {
		v.Usual["maxHourlyIncrease"] = round(p.MaxHourlyIncrease)
	}
	if p.Cycle > 0 {
		v.Cycle = durationText(p.Cycle)
	}
	if p.Season > 0 {
		v.Season = durationText(p.Season)
	}
	if p.SlopePerHour != 0 {
		v.TrendPerHour = ptr(p.SlopePerHour)
	}
	if p.Limit != nil {
		v.Limit = map[string]any{"value": round(p.Limit.Value), "text": p.Limit.Text}
		if p.Limit.Below {
			v.Limit["falling"] = true
		}
	}
	if p.Excluded > 0 {
		v.Basis["excluded"] = durationText(p.Excluded)
	}
	for _, s := range p.Exclusions {
		v.Excluded = append(v.Excluded, map[string]any{"from": rfc(s.From), "to": rfc(s.To), "reason": s.Reason})
	}
	return v
}

// toLimit says how long a level takes to reach a limit at a slope.
func toLimit(now, perHour float64, l *stats.Limit) string {
	if l == nil {
		return ""
	}
	gap := l.Value - now
	if l.Below {
		gap, perHour = now-l.Value, -perHour
	}
	switch {
	case gap <= 0:
		return "at its limit now"
	case perHour <= 0:
		return "not on course to its limit: its trend does not lead there"
	}
	h := gap / perHour
	if h > 24*365 {
		return "more than a year at its trend"
	}
	return "about " + durationText(time.Duration(h*float64(time.Hour)).Round(time.Minute)) + " at its trend"
}

// knownLimits are the limits a profile made on the fly is held against,
// for the metrics whose limit the store has beside them.
var knownLimits = map[string]struct {
	query string // the limit's series, of the object's selector
	text  string
	below bool
}{
	"container_memory_working_set_bytes": {`kube_pod_container_resource_limits{resource="memory", %s}`, "container memory limit", false},
	"kubelet_volume_stats_used_bytes":    {`kubelet_volume_stats_capacity_bytes{%s}`, "the claim's capacity", false},
	"node_memory_MemAvailable_bytes":     {"", "no memory available", true},
	"node_filesystem_avail_bytes":        {"", "no space left", true},
}

// catalogueItem is the item of the catalogue a metric names by its key.
func (o *Observe) catalogueItem(key string) (profiles.Item, bool) {
	if o.Catalogue == nil {
		return profiles.Item{}, false
	}
	for _, it := range o.Catalogue() {
		if it.Key == key {
			return it, true
		}
	}
	return profiles.Item{}, false
}

// describeMetric is describe_metric.
func (tb *Toolbox) describeMetric(ctx context.Context, in map[string]any) sherlock.ToolResult {
	obj, err := tb.objectOf(in)
	if err != nil {
		return failed(err)
	}
	if obj.Kind == "Pod" {
		return sherlock.ToolResult{Text: "A pod's metrics are profiled as its workload's: give the Deployment, StatefulSet or DaemonSet it belongs to.", Error: true}
	}
	m, o, fail := tb.observeOf(ctx)
	if fail != nil {
		return *fail
	}
	if !o.may(obj) {
		return refusedObject(obj)
	}
	hide := tb.hideApps(ctx)
	metric, key := str(in, "metric"), ""
	if it, ok := o.catalogueItem(metric); ok {
		metric, key = it.Metric, it.Key
	}
	if metric != "" && !validName.MatchString(metric) {
		return sherlock.ToolResult{Text: fmt.Sprintf("%q is not a metric's name nor a catalogue key.", metric), Error: true}
	}
	if hide && metric != "" && !catalogueName(metric) {
		return hiddenName(metric)
	}
	w, err := windowWith(in, m.Now(), 6*time.Hour, 0)
	if err != nil {
		return failed(err)
	}
	var kept []stats.Profile
	if o.Profiles != nil {
		list, err := o.Profiles.Of(ctx, tb.clusterID(), obj)
		if err != nil {
			return failed(fmt.Errorf("the profiles cannot be read: %w", err))
		}
		for _, p := range list {
			// Only the asker's object, of what they may read.
			if p.Object.Kind != obj.Kind || p.Object.Namespace != obj.Namespace || p.Object.Name != obj.Name || !o.may(p.Object) {
				continue
			}
			if hide && !catalogueName(p.Metric) || metric != "" && p.Metric != metric || key != "" && p.CatalogueKey != key && p.CatalogueKey != "" {
				continue
			}
			kept = append(kept, p)
		}
	}
	out := map[string]any{"object": objectText(obj), "window": w}
	withReach(out, m, w)
	sels := tb.selectors(ctx, obj)
	views := []profileView{}
	if len(kept) == 0 {
		if metric == "" {
			out["note"] = "No profile is kept for this object: the nightly pass profiles the catalogue's metrics and those signatures name. Give a metric to have one made now over what the store holds."
			out["profiles"] = views
			return result(out, objectRef(obj))
		}
		p, note, err := tb.profileNow(ctx, m, o, obj, sels, metric)
		if err != nil {
			return metricFailure(err)
		}
		if p == nil {
			out["note"] = note
			out["profiles"] = views
			return result(out, objectRef(obj))
		}
		p.CatalogueKey = key
		v := viewOf(*p)
		v.MadeNow = note
		views = append(views, v)
		kept = append(kept, *p)
	} else {
		for _, p := range kept {
			views = append(views, viewOf(p))
		}
	}
	if len(views) > maxProfiles {
		out["cut"] = fmt.Sprintf("Only %d of %d profiles are described: give a metric for the others.", maxProfiles, len(views))
		views, kept = views[:maxProfiles], kept[:maxProfiles]
	}
	for i := range views {
		tb.courseOf(ctx, m, o, obj, sels, kept[i], &views[i], w)
	}
	out["profiles"] = views
	return result(out, objectRef(obj))
}

// appMetricOf is the application's own metric the catalogue reads where the
// store has none of a metric (process_open_fds for cAdvisor's open files);
// "" for none.
func appMetricOf(metric string) string {
	for _, it := range profiles.Catalogue() {
		if it.Metric == metric {
			return it.AppMetric
		}
	}
	return ""
}

// levelNow is a metric's level on an object at a moment: the highest of
// its series, as a limit is reached by the first to get there.
func levelNow(ctx context.Context, m Metrics, q string, t time.Time) (*pointJSON, error) {
	res, err := m.Client.Query(ctx, m.Scoper, "max("+q+")", t)
	if err != nil || len(res.Series) == 0 || len(res.Series[0].Points) == 0 {
		return nil, err
	}
	p := pointView(res.Series[0].Points[len(res.Series[0].Points)-1])
	return &p, nil
}

// courseOf fills a profile's level now and the time to its limit at its
// trend; then, over the window's floors (one a cycle), the trend test
// with its slope's range and when that reaches the limit, earliest to
// latest, beyond a day too (stats.TrendOf, stats.Arrival); and the
// trend-to-limit test, whose finding is what the watch would raise.
func (tb *Toolbox) courseOf(ctx context.Context, m Metrics, o *Observe, obj firetest.Object, sels []string, p stats.Profile, v *profileView, w window) {
	if !validName.MatchString(p.Metric) {
		return
	}
	rate := time.Duration(0)
	if p.Counter {
		rate = rateWindow(m, stepOf(m, w.End.Sub(w.Start)))
	}
	q := seriesQuery(p.Metric, sels, rate)
	now, err := levelNow(ctx, m, q, w.End)
	if app := appMetricOf(p.Metric); app != "" && (now == nil || now.Value == 0) {
		// The profile came from the application's own metric.
		if tb.hideApps(ctx) {
			*v = profileView{Metric: p.Metric, CatalogueKey: p.CatalogueKey, Kind: p.Kind, CourseNote: "Its figures are not given: " + ErrAppMetricsHidden.Error() + "."}
			return
		}
		if err != nil {
			return
		}
		q = seriesQuery(app, sels, rate)
		if now, err = levelNow(ctx, m, q, w.End); now != nil {
			v.ReadFrom = app
		}
	}
	if err != nil || now == nil {
		return
	}
	v.Now = now
	v.ToLimit = toLimit(now.Value, p.SlopePerHour, p.Limit)
	test := o.Tests[stats.FindingTrendToLimit]
	if test == nil && o.TrendOf == nil {
		return
	}
	step := stepOf(m, w.End.Sub(w.Start))
	pts, err := m.Client.QueryRange(ctx, m.Scoper, "max("+q+")", metrics.Range{Start: w.Start, End: w.End, Step: step})
	if err != nil || len(pts.Series) == 0 {
		return
	}
	cycle := p.Cycle
	if cycle <= 0 {
		cycle = noCycle
	}
	// The lowest of each cycle; the highest for a limit it falls toward.
	agg := "min_over_time"
	if p.Limit != nil && p.Limit.Below {
		agg = "max_over_time"
	}
	floorQ := "max(" + agg + "((" + q + ")[" + durationText(cycle) + ":" + durationText(step) + "]))"
	floors, err := m.Client.QueryRange(ctx, m.Scoper, floorQ, metrics.Range{Start: w.Start, End: w.End, Step: cycle})
	if err != nil {
		return
	}
	var fl []metrics.Point
	if len(floors.Series) > 0 {
		fl = finite(floors.Series[0].Points)
	}
	if o.TrendOf != nil && len(fl) >= 2 {
		tr := o.TrendOf(fl)
		t := map[string]any{"floors": len(fl), "every": durationText(cycle), "perHour": round(tr.Slope.PerHour), "low": round(tr.Slope.Low), "high": round(tr.Slope.High),
			"significant": tr.Significant(), "p": round(tr.P)}
		if p.Limit != nil && o.Arrival != nil && tr.Significant() {
			if a, ok := o.Arrival(tr, *p.Limit, w.End); ok {
				t["reachesLimit"] = map[string]any{"from": rfc(a.From), "to": rfc(a.To), "in": arrivalWords(a, w.End)}
			} else {
				t["reachesLimit"] = "not on course: its slope's range does not lead to its limit"
			}
		}
		v.Trend = t
	}
	if test == nil || p.Limit == nil {
		return
	}
	var unit string
	if it, ok := profiles.ItemOf(p.CatalogueKey); ok {
		unit = it.Unit
	}
	r := test(stats.Input{Object: obj, Metric: p.Metric, Unit: unit, Query: q, Check: p.CatalogueKey, Points: finite(pts.Series[0].Points), Floors: fl, Profile: &p, Limit: p.Limit, Now: w.End, Scrape: m.Scrape})
	switch {
	case r.State == stats.Fired && r.Finding != nil:
		v.Course = r.Finding
	case r.State == stats.NoData:
		v.CourseNote = "Too little in this window to say whether it is on course to its limit: " + r.Reason
	default:
		v.CourseNote = "Not on course to its limit in this window."
		if r.Reason != "" {
			v.CourseNote += " " + upper(r.Reason)
		}
	}
}

// arrivalWords says when a span begins and ends from a moment: "5h to 7h".
func arrivalWords(a stats.Span, now time.Time) string {
	from, to := a.From.Sub(now).Round(time.Minute), a.To.Sub(now).Round(time.Minute)
	if from <= 0 && to <= 0 {
		return "now"
	}
	if from == to {
		return "about " + durationText(from)
	}
	return durationText(from) + " to " + durationText(to)
}

// profileNow makes a metric's profile on an object now, over what the
// store holds (at most 14 days) at 5 minutes, for an object the nightly
// pass has not profiled; nil, with why, when there is nothing to make it
// of.
func (tb *Toolbox) profileNow(ctx context.Context, m Metrics, o *Observe, obj firetest.Object, sels []string, metric string) (*stats.Profile, string, error) {
	if o.Classify == nil {
		return nil, "No profile is kept for this metric on this object, and this console cannot make one now: its statistics are not wired.", nil
	}
	now := m.Now()
	from := now.Add(-profileHistory)
	if t, ok := reachFrom(m); ok && t.After(from) {
		from = t
	}
	counter := isCounter(ctx, m, metric)
	parts := make([]string, len(sels))
	for i, s := range sels {
		parts[i] = "avg_over_time(" + metric + "{" + s + "}[" + durationText(profileStep) + "])"
	}
	res, err := m.Client.QueryRange(ctx, m.Scoper, strings.Join(parts, " or "), metrics.Range{Start: from, End: now, Step: profileStep})
	if err != nil {
		return nil, "", err
	}
	// The series of all its pods are pooled (decision 12).
	var pts []metrics.Point
	for _, s := range res.Series {
		pts = append(pts, finite(s.Points)...)
	}
	if app := appMetricOf(metric); app != "" && !tb.hideApps(ctx) && !slices.ContainsFunc(pts, func(p metrics.Point) bool { return p.V != 0 }) {
		p, note, err := tb.profileNow(ctx, m, o, obj, sels, app)
		if p != nil {
			// The profile of the catalogue's item, whichever it is read from.
			p.Metric = metric
			note += " It was read from " + app + ", the application's own: the store has no " + metric + " of it."
		}
		return p, note, err
	}
	if len(pts) == 0 {
		return nil, "No series of " + metric + " on this object in what the store holds, or none the person asking may see.", nil
	}
	slices.SortStableFunc(pts, func(a, b metrics.Point) int { return a.T.Compare(b.T) })
	p := o.Classify(pts, profileStep, counter, nil, now)
	p.Object, p.Metric, p.Query, p.Counter = obj, metric, seriesQuery(metric, sels, 0), counter
	p.Series, p.Samples = len(res.Series), len(pts)
	if p.HistoryStart.IsZero() {
		p.HistoryStart, p.HistoryEnd = pts[0].T, pts[len(pts)-1].T
	}
	if p.Limit == nil {
		p.Limit = tb.limitNow(ctx, m, sels, metric, now)
	}
	note := "No profile is kept for this metric on this object: this one was made now, over " + durationText(pts[len(pts)-1].T.Sub(pts[0].T).Round(time.Minute)) + " the store holds at 5-minute steps, and leaves out no abnormal span."
	return &p, note, nil
}

// limitNow is a metric's limit on an object, where the store has it
// beside the metric.
func (tb *Toolbox) limitNow(ctx context.Context, m Metrics, sels []string, metric string, now time.Time) *stats.Limit {
	k, ok := knownLimits[metric]
	if !ok {
		return nil
	}
	if k.query == "" {
		return &stats.Limit{Value: 0, Text: k.text, Below: k.below}
	}
	parts := make([]string, len(sels))
	for i, s := range sels {
		parts[i] = fmt.Sprintf(k.query, s)
	}
	res, err := m.Client.Query(ctx, m.Scoper, "max("+strings.Join(parts, " or ")+")", now)
	if err != nil || len(res.Series) == 0 || len(res.Series[0].Points) == 0 {
		return nil
	}
	v := res.Series[0].Points[len(res.Series[0].Points)-1].V
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &stats.Limit{Value: v, Text: k.text, Below: k.below}
}

// --- find_changes ---

type changeView struct {
	Metric    string            `json:"metric"`
	Labels    map[string]string `json:"labels"`
	Size      float64           `json:"size"`
	Direction string            `json:"direction"`
	Before    float64           `json:"before"`
	After     float64           `json:"after"`
	Onset     string            `json:"onset,omitempty"`
	Baseline  string            `json:"baseline"`
}

// findChanges is find_changes.
func (tb *Toolbox) findChanges(ctx context.Context, in map[string]any) sherlock.ToolResult {
	obj, err := tb.objectOf(in)
	if err != nil {
		return failed(err)
	}
	m, o, fail := tb.observeOf(ctx)
	if fail != nil {
		return *fail
	}
	if !o.may(obj) {
		return refusedObject(obj)
	}
	if o.RankChanges == nil {
		return notWired("rank changes")
	}
	w, err := windowWith(in, m.Now(), time.Hour, 0)
	if err != nil {
		return failed(err)
	}
	hide := tb.hideApps(ctx)
	length := w.End.Sub(w.Start)
	sels := tb.selectors(ctx, obj)
	names, cut, err := tb.objectMetrics(ctx, m, sels, str(in, "metric"), hide, window{Start: w.Start.Add(-length), End: w.End})
	if err != nil {
		return metricFailure(err)
	}
	step := stepOf(m, 2*length)
	reach, known := reachFrom(m)
	weekAgo := !known || !w.Start.Add(-7*24*time.Hour).Before(reach)
	best := map[string]changeView{}
	for _, n := range names {
		rate := time.Duration(0)
		if isCounter(ctx, m, n) {
			rate = rateWindow(m, step)
		}
		q := seriesQuery(n, sels, rate)
		res, err := m.Client.QueryRange(ctx, m.Scoper, q, metrics.Range{Start: w.Start.Add(-length), End: w.End, Step: step})
		if err != nil {
			return metricFailure(err)
		}
		base, win := split(named(res.Series, n), w.Start)
		keep := func(list []stats.Change, baseline string) {
			for _, c := range list {
				if c.Metric == "" {
					c.Metric = c.Labels[labels.MetricName]
				}
				k := c.Metric + "\x00" + seriesKey(labelsOf(c.Labels))
				if old, ok := best[k]; ok && old.Size >= round(math.Abs(c.Size)) {
					continue
				}
				best[k] = changeView{Metric: c.Metric, Labels: labelsOf(c.Labels), Size: round(math.Abs(c.Size)), Direction: c.Direction, Before: round(c.Before), After: round(c.After), Onset: rfc(c.Onset), Baseline: baseline}
			}
		}
		if len(win) == 0 {
			continue
		}
		if len(base) > 0 {
			keep(o.RankChanges(win, base, step), "the "+durationText(length)+" before")
		}
		if weekAgo {
			past, err := m.Client.QueryRange(ctx, m.Scoper, q, metrics.Range{Start: w.Start.Add(-7 * 24 * time.Hour), End: w.End.Add(-7 * 24 * time.Hour), Step: step})
			if err == nil && len(past.Series) > 0 {
				keep(o.RankChanges(win, shifted(named(past.Series, n), 7*24*time.Hour), step), "the same hours a week before")
			}
		}
	}
	list := make([]changeView, 0, len(best))
	for _, c := range best {
		list = append(list, c)
	}
	slices.SortStableFunc(list, func(a, b changeView) int {
		return cmp.Or(cmp.Compare(b.Size, a.Size), cmp.Compare(a.Onset, b.Onset), cmp.Compare(a.Metric, b.Metric))
	})
	out := map[string]any{"object": objectText(obj), "window": w, "metricsRead": len(names), "total": len(list)}
	withReach(out, m, window{Start: w.Start.Add(-length), End: w.End})
	if cut > 0 {
		out["cut"] = fmt.Sprintf("Only %d of the object's %d metrics were read, by name: give part of a name to read the others.", len(names), len(names)+cut)
	}
	if !weekAgo {
		out["weekBefore"] = "The store does not reach a week back, so only the hours before the window are the baseline."
	}
	if len(list) > maxFindings {
		list = list[:maxFindings]
	}
	if len(list) == 0 {
		out["note"] = "Nothing of this object changed beyond its baseline in this window, or the person asking may see none of its series."
	}
	out["changes"] = list
	return result(out, objectRef(obj))
}

// --- compare_peers ---

type oddView struct {
	Name        string  `json:"name"`
	Value       float64 `json:"value"`
	PeersMedian float64 `json:"peersMedian"`
	Z           float64 `json:"z"`
	Direction   string  `json:"direction"`
	Asked       bool    `json:"asked,omitempty"`
}

// comparePeers is compare_peers.
func (tb *Toolbox) comparePeers(ctx context.Context, in map[string]any) sherlock.ToolResult {
	raw := str(in, "kind")
	kind := kindOf(raw)
	if kind == "" || !(workloadKind(kind) || kind == "Node") {
		return sherlock.ToolResult{Text: "Give a workload (Deployment, StatefulSet or DaemonSet) to compare its pods, or Node to compare the nodes.", Error: true}
	}
	var obj firetest.Object
	if kind == "Node" {
		obj = firetest.Object{Cluster: tb.clusterID(), Kind: "Node", Name: str(in, "name"), Node: str(in, "name")}
		if str(in, "namespace") != "" {
			return failed(errors.New("a node has no namespace"))
		}
	} else {
		o, err := tb.objectOf(in)
		if err != nil {
			return failed(err)
		}
		obj = o
	}
	metric := str(in, "metric")
	if !validName.MatchString(metric) {
		return sherlock.ToolResult{Text: "Give the metric to compare, by its name.", Error: true}
	}
	m, o, fail := tb.observeOf(ctx)
	if fail != nil {
		return *fail
	}
	if !o.may(obj) {
		return refusedObject(obj)
	}
	if tb.hideApps(ctx) && !catalogueName(metric) {
		return hiddenName(metric)
	}
	if o.ComparePeers == nil {
		return notWired("compare peers")
	}
	w, err := windowWith(in, m.Now(), time.Hour, 0)
	if err != nil {
		return failed(err)
	}
	step := stepOf(m, w.End.Sub(w.Start))
	// A counter is compared by how much each sibling counted in the
	// window, read from its raw values: the median of a rate misses a
	// burst, such as one drop on fourteen executors of forty.
	counter := isCounter(ctx, m, metric)
	by, sel := "pod", ""
	if kind == "Node" {
		// Node exporter's series carry the node's address, the kubelet's
		// and kube-state-metrics' its name.
		by = "node"
		if strings.HasPrefix(metric, "node_") {
			by = "instance"
		}
	} else {
		sel = tb.selectors(ctx, obj)[0]
	}
	q := "sum by (" + by + ") (" + seriesQuery(metric, []string{sel}, 0) + ")"
	res, err := m.Client.QueryRange(ctx, m.Scoper, q, metrics.Range{Start: w.Start, End: w.End, Step: step})
	if err != nil {
		return metricFailure(err)
	}
	var peers []metrics.Series
	for _, s := range res.Series {
		if s.Labels[by] == "" {
			continue
		}
		pts := finite(s.Points)
		if counter && len(pts) > 0 {
			pts = []metrics.Point{{T: pts[len(pts)-1].T, V: increase(pts)}}
		}
		peers = append(peers, metrics.Series{Labels: s.Labels, Points: pts})
	}
	out := map[string]any{"object": objectText(obj), "metric": metric, "by": by, "window": w, "peers": len(peers)}
	withReach(out, m, w)
	if kind == "Node" && obj.Name == "" {
		out["object"] = "every node"
	}
	if len(peers) < minPeers {
		out["note"] = fmt.Sprintf("Only %d siblings have this metric in this window, as the person asking may see them: at least %d are needed to tell an odd one out.", len(peers), minPeers)
		out["odd"] = []oddView{}
		return result(out)
	}
	ip := ""
	if kind == "Node" && obj.Name != "" && tb.c.API != nil {
		ip = tb.nodeIP(ctx, obj.Name)
	}
	odd := []oddView{}
	for _, x := range o.ComparePeers(peers, by) {
		v := oddView{Name: scrub.Text(x.Name), Value: round(x.Value), PeersMedian: round(x.PeersMedian), Z: round(x.Z), Direction: x.Direction}
		v.Asked = kind == "Node" && obj.Name != "" && (x.Name == obj.Name || ip != "" && strings.HasPrefix(x.Name, ip+":"))
		odd = append(odd, v)
	}
	slices.SortStableFunc(odd, func(a, b oddView) int { return cmp.Compare(math.Abs(b.Z), math.Abs(a.Z)) })
	if len(odd) > maxFindings {
		out["cut"] = fmt.Sprintf("Only the %d most different of %d are listed.", maxFindings, len(odd))
		odd = odd[:maxFindings]
	}
	if len(odd) == 0 {
		out["note"] = "None of them differs from its siblings beyond a robust z of 3.5 in this window."
	}
	out["odd"] = odd
	if kind == "Node" && obj.Name != "" {
		found := slices.ContainsFunc(odd, func(v oddView) bool { return v.Asked })
		out["asked"] = map[string]any{"node": obj.Name, "odd": found}
	}
	return result(out)
}

// increase is how much a counter counted over its points, a reset
// counting from zero, as Prometheus's increase does without its
// extrapolation.
func increase(pts []metrics.Point) float64 {
	total := 0.0
	for i := 1; i < len(pts); i++ {
		if d := pts[i].V - pts[i-1].V; d >= 0 {
			total += d
		} else {
			total += pts[i].V
		}
	}
	return total
}

// --- correlate_metrics ---

type correlationView struct {
	Metric string            `json:"metric"`
	Labels map[string]string `json:"labels"`
	Rho    float64           `json:"rho"`
	Lag    string            `json:"lag"`
	First  string            `json:"first"`
}

// correlateMetrics is correlate_metrics.
func (tb *Toolbox) correlateMetrics(ctx context.Context, in map[string]any) sherlock.ToolResult {
	obj, err := tb.objectOf(in)
	if err != nil {
		return failed(err)
	}
	metric := str(in, "metric")
	if !validName.MatchString(metric) {
		return sherlock.ToolResult{Text: "Give the metric the others are held against, by its name.", Error: true}
	}
	m, o, fail := tb.observeOf(ctx)
	if fail != nil {
		return *fail
	}
	if !o.may(obj) {
		return refusedObject(obj)
	}
	hide := tb.hideApps(ctx)
	if hide && !catalogueName(metric) {
		return hiddenName(metric)
	}
	if o.Correlate == nil {
		return notWired("correlate metrics")
	}
	w, err := windowWith(in, m.Now(), time.Hour, 0)
	if err != nil {
		return failed(err)
	}
	step := stepOf(m, w.End.Sub(w.Start))
	sels := tb.selectors(ctx, obj)
	rangeOf := func(n string, agg bool) ([]metrics.Series, error) {
		rate := time.Duration(0)
		if isCounter(ctx, m, n) {
			rate = rateWindow(m, step)
		}
		q := seriesQuery(n, sels, rate)
		if agg {
			q = "sum(" + q + ")"
		}
		res, err := m.Client.QueryRange(ctx, m.Scoper, q, metrics.Range{Start: w.Start, End: w.End, Step: step})
		if err != nil {
			return nil, err
		}
		return named(res.Series, n), nil
	}
	target, err := rangeOf(metric, true)
	if err != nil {
		return metricFailure(err)
	}
	out := map[string]any{"object": objectText(obj), "metric": metric, "window": w, "step": durationText(step)}
	withReach(out, m, w)
	if len(target) == 0 || len(target[0].Points) < 3 {
		out["note"] = "No series of " + metric + " on this object in this window, or none the person asking may see."
		out["correlations"] = []correlationView{}
		return result(out, objectRef(obj))
	}
	names, cut, err := tb.objectMetrics(ctx, m, sels, "", hide, w)
	if err != nil {
		return metricFailure(err)
	}
	var others []metrics.Series
	for _, n := range names {
		if n == metric || len(others) >= maxOthers {
			continue
		}
		list, err := rangeOf(n, false)
		if err != nil {
			return metricFailure(err)
		}
		others = append(others, list...)
	}
	if len(others) > maxOthers {
		out["cut"] = fmt.Sprintf("Only %d series were held against it.", maxOthers)
		others = others[:maxOthers]
	} else if cut > 0 {
		out["cut"] = fmt.Sprintf("Only %d of the object's %d metrics were read, by name.", len(names), len(names)+cut)
	}
	list := []correlationView{}
	for _, c := range o.Correlate(target[0], others, step, maxLag) {
		if c.Metric == "" {
			c.Metric = c.Labels[labels.MetricName]
		}
		v := correlationView{Metric: c.Metric, Labels: labelsOf(c.Labels), Rho: round(c.Rho), Lag: durationText(absDuration(c.Lag)), First: "together"}
		switch {
		case c.Lag > 0:
			v.First = "it moved first"
		case c.Lag < 0:
			v.First = metric + " moved first"
		default:
			v.Lag = "0s"
		}
		list = append(list, v)
	}
	slices.SortStableFunc(list, func(a, b correlationView) int { return cmp.Compare(math.Abs(b.Rho), math.Abs(a.Rho)) })
	out["total"] = len(list)
	if len(list) > maxFindings {
		list = list[:maxFindings]
	}
	if len(list) == 0 {
		out["note"] = "Nothing of this object moved with " + metric + " in this window (none at a correlation of 0.6 or more)."
	}
	out["correlations"] = list
	return result(out, objectRef(obj))
}

// --- backtest_signature ---

// backtestSignature is backtest_signature.
func (tb *Toolbox) backtestSignature(ctx context.Context, in map[string]any) sherlock.ToolResult {
	check := str(in, "check")
	if check == "" {
		return sherlock.ToolResult{Text: "Give the signature's check name, such as engine.fabric-drop.", Error: true}
	}
	m, o, fail := tb.observeOf(ctx)
	if fail != nil {
		return *fail
	}
	if o.Signature == nil || o.Backtest == nil {
		return notWired("backtest signatures")
	}
	sig, ok, err := o.Signature(ctx, check)
	if err != nil {
		return failed(fmt.Errorf("the signatures cannot be read: %w", err))
	}
	if !ok {
		return sherlock.ToolResult{Text: "Not found: no signature has the check name " + scrub.Text(check) + ".", Error: true}
	}
	sp := sig.Spec
	if ns := sp.AppliesNamespace; ns != "" && !o.may(firetest.Object{Cluster: tb.clusterID(), Kind: sp.AppliesKind, Namespace: ns}) {
		return sherlock.ToolResult{Text: scrub.Text("Refused: the signature " + sig.Check + " applies to the namespace " + ns + ", which the person asking may not see; nothing was asked of the store."), Error: true}
	}
	hide := tb.hideApps(ctx)
	var allow []string
	if hide {
		// A live signature's metric is read with application metrics
		// hidden; any other is not.
		if sig.Live && sp.Metric != "" {
			allow = append(allow, sp.Metric)
		}
		for _, q := range []string{sp.Metric, sp.Condition} {
			if q == "" {
				continue
			}
			if err := guard(q, allow...); err != nil {
				return sherlock.ToolResult{Text: err.Error() + ".", Error: true}
			}
		}
	}
	// A source detected and never tested does not say how often its store
	// scrapes: the replay takes the usual interval, as Lestrade's lanes
	// and the rates do, and the answer says so.
	scrape, assumed := m.Scrape, ""
	if scrape <= 0 {
		scrape = firetest.DefaultScrape
		assumed = fmt.Sprintf("taken as %s: the cluster's metrics source has not been tested, which would say how often its store scrapes", durationText(scrape))
	}
	now := m.Now()
	from, known := reachFrom(m)
	if str(in, "window") != "" {
		w, err := windowOf(in, now)
		if err != nil {
			return failed(err)
		}
		if !known || w.Start.After(from) {
			from = w.Start
		}
		now = w.End
	} else if !known {
		return sherlock.ToolResult{Text: "How far back the cluster's store keeps data is not known: give a window.", Error: true}
	}
	if now.Sub(from) > maxWindow {
		from = now.Add(-maxWindow)
	}
	q := asker{m: m, hide: hide, allow: allow}
	bctx, cancel := context.WithTimeout(ctx, backtestFor)
	defer cancel()
	res, err := o.Backtest(bctx, q, sp, firetest.StoreOutcomes(q, scrape), sig.Within, from, now, scrape)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return sherlock.ToolResult{Text: fmt.Sprintf("The backtest did not end within %s: give a shorter window.", durationText(backtestFor)), Error: true}
		}
		if errors.Is(err, ErrAppMetricsHidden) {
			return sherlock.ToolResult{Text: err.Error() + ".", Error: true}
		}
		return metricFailure(err)
	}
	out := map[string]any{"check": sig.Check, "title": sig.Title, "state": sig.State, "version": sig.Version, "window": window{Start: from, End: now},
		"within": durationText(sig.Within), "saved": "nothing: this replay is the asker's alone, as they may read the store; the signature's own backtest is on its page"}
	if assumed != "" {
		out["scrape"] = assumed
	}
	if res.TooLittle {
		out["tooLittle"] = res.Reason
		return result(out)
	}
	out["fired"], out["duringChange"], out["followed"] = res.Fired, res.DuringChange, res.Followed
	out["notFollowed"] = max(0, res.Fired-res.DuringChange-res.Followed)
	if res.Followed > 0 {
		out["medianWarning"] = durationText(res.MedianLead.Round(time.Second))
	}
	return result(out)
}

// --- incident_timeline ---

type timelineLine struct {
	At     string `json:"at"`
	About  bool   `json:"about,omitempty"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Source string `json:"source"`
	Object string `json:"object,omitempty"`
}

// incidentTimeline is incident_timeline.
func (tb *Toolbox) incidentTimeline(ctx context.Context, in map[string]any) sherlock.ToolResult {
	var obj firetest.Object
	if str(in, "kind") != "" || str(in, "name") != "" {
		o, err := tb.objectOf(in)
		if err != nil {
			return failed(err)
		}
		obj = o
	}
	show := str(in, "show")
	if show == "" {
		show = timeline.ShowEverything
	}
	if !slices.Contains(timeline.Shows, show) {
		return sherlock.ToolResult{Text: "show is everything, changes, kubernetes, alerts or anomalies.", Error: true}
	}
	m, o, fail := tb.observeOf(ctx)
	if fail != nil {
		return *fail
	}
	whole := firetest.Object{Cluster: tb.clusterID(), Kind: "Cluster"}
	switch {
	case obj.Kind == "" && !o.may(whole):
		return refusedObject(whole)
	case obj.Kind != "" && !o.may(obj):
		return refusedObject(obj)
	}
	if o.Timeline == nil {
		return notWired("build a timeline")
	}
	w, err := windowWith(in, m.Now(), 6*time.Hour, maxTimelineWindow)
	if err != nil {
		return failed(err)
	}
	hide := tb.hideApps(ctx)
	v := timeline.Viewer{Querier: asker{m: m, hide: hide}, May: o.May}
	a, err := o.Timeline.Build(ctx, v, timeline.Request{Cluster: tb.clusterID(), Object: obj, From: w.Start, To: w.End, Show: show})
	if err != nil {
		return metricFailure(err)
	}
	lines := []timelineLine{}
	for _, e := range a.Events {
		if e.Object.Kind != "" && !o.may(e.Object) {
			continue
		}
		if hide && appMetricOf(e.Metric) != "" {
			// Its figures may be the application's own, as in list_anomalies.
			e.Text = e.Metric + " left its usual course. Its figures are not given: " + ErrAppMetricsHidden.Error() + "."
		}
		l := timelineLine{At: rfc(e.At), About: e.About, Kind: e.Kind, Text: e.Text, Source: e.Source}
		if e.Object.Name != "" {
			l.Object = objectText(e.Object)
		}
		lines = append(lines, l)
	}
	out := map[string]any{"window": w, "show": show, "total": len(lines)}
	withReach(out, m, w)
	if obj.Kind != "" {
		out["object"] = objectText(obj)
	} else {
		out["object"] = "the whole cluster"
	}
	if len(lines) > maxTimelineLines {
		out["cut"] = fmt.Sprintf("Only the first %d of %d lines: narrow the window or the object.", maxTimelineLines, len(lines))
		lines = lines[:maxTimelineLines]
	}
	if len(a.Cut) > 0 {
		out["unread"] = a.Cut
	}
	if len(lines) == 0 {
		out["note"] = "Nothing happened on this object in this window that the console knows of and the person asking may see."
	}
	out["lines"] = lines
	if obj.Kind != "" {
		return result(out, objectRef(obj))
	}
	return result(out)
}
