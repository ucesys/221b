package firetest

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/metrics"
)

// The functions of the contract, of exactly its types.
var (
	_ EvaluateFunc    = Evaluate
	_ TargetsGoneFunc = TargetsGone
)

// DefaultScrape is the scrape interval taken where none is known.
const DefaultScrape = 30 * time.Second

// MinWindow is the shortest window of the firing test (decision 11).
const MinWindow = 2 * time.Minute

// Window is the firing test's window for a store that scrapes every
// scrape: the larger of four scrape intervals and two minutes (decision
// 11), so that an increase always has samples enough to compare.
func Window(scrape time.Duration) time.Duration {
	return max(4*scrapeOr(scrape), MinWindow)
}

func scrapeOr(s time.Duration) time.Duration {
	if s <= 0 {
		return DefaultScrape
	}
	return s
}

// promDur writes a duration as PromQL takes it (2m, 1m30s).
func promDur(d time.Duration) string { return model.Duration(d).String() }

var promParser = parser.NewParser(parser.Options{})

// Reasons a test was not evaluated, in the words of the signature's row
// (docs/observability.md, "When there is no data").
const notEvaluated = "not evaluated on this cluster: "

// Expr is the PromQL of spec's firing test for a store that scrapes every
// scrape: what Evaluate asks at a moment, and Backtest over a range. Each
// series it returns is a hit.
//
// The invariant break has the design's two arms: a counter that went up
// within the window, and a series that was not there a window ago and now
// is, above zero. The second arm leaves out a series whose target was down
// a window ago (up was 0): a target that comes back after an outage
// returns every counter it has, and those did not first appear. On a real
// Prometheus 3.12 the design's arm alone took every counter above zero of a
// target that came back for a new one.
//
// A spec with HeldFor fires only once its test has held that long
// (decision 32 of the M3 contract, the steady lane): see Held.
func Expr(spec Spec, scrape time.Duration) (string, error) {
	w := promDur(Window(scrape))
	var expr string
	switch spec.Detector {
	case DetectorInvariantBreak:
		sel, _, err := selector(spec.Metric, spec.AppliesNamespace)
		if err != nil {
			return "", err
		}
		// The first arm carries the counter's own rise, a whole count, where
		// it only rose; increase() extrapolates to the window's edges (1.17
		// for one drop) and is kept for a counter reset within the window.
		expr = fmt.Sprintf("(%[1]s - %[1]s offset %[2]s > 0 and increase(%[1]s[%[2]s]) > 0) or increase(%[1]s[%[2]s]) > 0 or ((%[1]s > 0 unless %[1]s offset %[2]s) unless on (job, instance) (up offset %[2]s == 0))", sel, w)
	case DetectorQuery:
		var err error
		if expr, _, err = condition(spec.Condition, spec.AppliesNamespace); err != nil {
			return "", err
		}
	case DetectorTargetNotScraped:
		if spec.HeldFor > 0 {
			return "", errors.New("target-not-scraped fires at once: a target down for a while is no longer one that was being scraped")
		}
		return targetsExpr(w), nil
	default:
		return "", fmt.Errorf("the detector %q is not one this console knows (%s, %s or %s)", spec.Detector, DetectorInvariantBreak, DetectorQuery, DetectorTargetNotScraped)
	}
	if spec.HeldFor > 0 {
		return Held(expr, spec.HeldFor, scrape), nil
	}
	return expr, nil
}

// MinHeld and MaxHeld bound how long a condition may be asked to hold
// (the form's "fires: after <d>", decision 32).
const (
	MinHeld = time.Minute
	MaxHeld = time.Hour
)

// Held is expr held for d, for a store that scrapes every scrape: expr
// now, and at every step of the last d, as count_over_time((expr)[d:step])
// >= d/step (decision 32). The step is the scrape interval, or the largest
// whole number of seconds below it that divides d: on a real Prometheus
// 3.12 a subquery's range is open at its start, so [10m:1m] holds exactly
// 10 steps at any moment, aligned or not, while [10m:45s] holds 13 or 14
// as the moment falls. The "and" keeps expr's own series and values (a
// table 91% full reads 0.91, not a count); it matches without __name__,
// which count_over_time drops.
func Held(expr string, d, scrape time.Duration) string {
	step := heldStep(d, scrapeOr(scrape))
	return fmt.Sprintf("(%[1]s) and count_over_time((%[1]s)[%[2]s:%[3]s]) >= %[4]d", expr, promDur(d), promDur(step), int(d/step))
}

// heldStep is the step of Held: the scrape interval when it divides d,
// else the largest whole number of seconds below it that does.
func heldStep(d, scrape time.Duration) time.Duration {
	step := max(scrape.Truncate(time.Second), time.Second)
	if step > d {
		step = d.Truncate(time.Second)
	}
	for step > time.Second && d%step != 0 {
		step -= time.Second
	}
	return max(step, time.Second)
}

// targetsExpr is the built-in signature target.not-scraped: a target whose
// scrape fails now and succeeded within the window.
func targetsExpr(w string) string {
	return fmt.Sprintf("up == 0 and max_over_time(up[%s]) == 1", w)
}

// selector is the metric's selector, narrowed to the namespace the
// signature applies to (none for ""), and the metric's name.
func selector(metric, namespace string) (string, string, error) {
	if strings.TrimSpace(metric) == "" {
		return "", "", errors.New("a signature of a change from a constant names the metric it watches, and this one names none")
	}
	ms, err := promParser.ParseMetricSelector(metric)
	if err != nil {
		return "", "", fmt.Errorf("the metric %q is not a metric's name or selector: %w", metric, err)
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
		return "", "", fmt.Errorf("the metric %q names no metric", metric)
	}
	if namespace != "" {
		rest = append(rest, labels.MustNewMatcher(labels.MatchEqual, "namespace", namespace).String())
	}
	if len(rest) == 0 {
		return name, name, nil
	}
	return name + "{" + strings.Join(rest, ", ") + "}", name, nil
}

// condition is a signature's own PromQL condition, each selector narrowed
// to the namespace it applies to, and its selectors.
func condition(cond, namespace string) (string, []string, error) {
	if strings.TrimSpace(cond) == "" {
		return "", nil, errors.New("a signature whose detector is a query gives its PromQL condition, and this one gives none")
	}
	expr, err := promParser.ParseExpr(cond)
	if err != nil {
		return "", nil, fmt.Errorf("the condition is not PromQL: %w", err)
	}
	var sels []string
	parser.Inspect(expr, func(n parser.Node, _ []parser.Node) error {
		vs, ok := n.(*parser.VectorSelector)
		if !ok {
			return nil
		}
		if namespace != "" {
			vs.LabelMatchers = append(vs.LabelMatchers, labels.MustNewMatcher(labels.MatchEqual, "namespace", namespace))
		}
		plain := &parser.VectorSelector{Name: vs.Name, LabelMatchers: vs.LabelMatchers}
		sels = append(sels, plain.String())
		return nil
	})
	return expr.String(), sels, nil
}

// Evaluate is the firing test of spec at the moment at (now at zero), for a
// cluster whose store scrapes every scrape (MX-12, MX-13): fired, with a
// hit for each series that fired and applies; fine; or no data, with the
// reason, where the metric matches no series or nothing it applies to.
//
// What a signature applies to is checked in the store: its namespace on
// the metric's selector, its kind through kube-state-metrics' kube_pod_info
// (a pod's controller). Its label selector is not: kube-state-metrics
// exports no object's labels unless told to (kube-prometheus-stack 87 has
// no kube_pod_labels series at all), so the caller checks it against the
// cluster's cache. The hits' objects name no cluster: the caller, which
// knows the cluster it asked, sets Object.Cluster.
func Evaluate(ctx context.Context, q Querier, spec Spec, at time.Time, scrape time.Duration) (Verdict, error) {
	if spec.Detector == DetectorTargetNotScraped {
		return TargetsGone(ctx, q, at, scrape)
	}
	expr, err := Expr(spec, scrape)
	if err != nil {
		return Verdict{}, err
	}
	res, err := q.Query(ctx, expr, at)
	if err != nil {
		return Verdict{}, err
	}
	hits := hitsOf(res, at, metricName(spec))
	if err := complete(ctx, q, hits, at); err != nil {
		return Verdict{}, err
	}
	if hits = applying(spec, hits); len(hits) > 0 {
		return Verdict{State: VerdictFired, Hits: hits}, nil
	}
	return noData(ctx, q, spec, at)
}

// TargetsGone is the built-in signature target.not-scraped at the moment at
// (now at zero): the targets that were scraped within the window and whose
// scrape now fails (MX-13). Each hit is a target, its object the pod it
// scrapes, or the node for node exporter's.
func TargetsGone(ctx context.Context, q Querier, at time.Time, scrape time.Duration) (Verdict, error) {
	res, err := q.Query(ctx, targetsExpr(promDur(Window(scrape))), at)
	if err != nil {
		return Verdict{}, err
	}
	hits := hitsOf(res, at, "up")
	if err := complete(ctx, q, hits, at); err != nil {
		return Verdict{}, err
	}
	if len(hits) > 0 {
		return Verdict{State: VerdictFired, Hits: hits}, nil
	}
	n, err := count(ctx, q, "up", at)
	if err != nil {
		return Verdict{}, err
	}
	if n == 0 {
		return Verdict{State: VerdictNoData, NoData: NoSeries, Reason: notEvaluated + "no such series (the store has no up series: it lists no target)"}, nil
	}
	return Verdict{State: VerdictFine}, nil
}

// metricName is the name a hit of the invariant break is given under
// __name__, which increase() drops.
func metricName(spec Spec) string {
	if spec.Detector != DetectorInvariantBreak {
		return ""
	}
	_, name, _ := selector(spec.Metric, "")
	return name
}

// hitsOf are the series of an answer, as hits.
func hitsOf(res metrics.Result, at time.Time, name string) []Hit {
	var out []Hit
	for _, s := range res.Series {
		if len(s.Points) == 0 {
			continue
		}
		p := s.Points[len(s.Points)-1]
		ls := make(map[string]string, len(s.Labels)+1)
		for k, v := range s.Labels {
			ls[k] = v
		}
		if ls[labels.MetricName] == "" && name != "" {
			ls[labels.MetricName] = name
		}
		when := at
		if when.IsZero() {
			when = p.T
		}
		out = append(out, Hit{Object: objectOf(ls), Labels: ls, Value: p.V, At: when})
	}
	sort.SliceStable(out, func(i, j int) bool { return seriesKey(out[i].Labels) < seriesKey(out[j].Labels) })
	return out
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
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(ls[k])
		b.WriteByte(',')
	}
	return b.String()
}

// isNodeExporter says a series is node exporter's: it is about the node,
// whatever pod scraped it.
func isNodeExporter(ls map[string]string) bool {
	return strings.HasPrefix(ls[labels.MetricName], "node_") || strings.Contains(ls["job"], "node-exporter")
}

// objectOf is what a series is about, as far as its labels say: a pod by
// its namespace and name, a volume claim, or a node; Kind is "" when they
// say none.
func objectOf(ls map[string]string) Object {
	switch {
	case isNodeExporter(ls):
		return Object{Kind: "Node", Name: ls["node"], Node: ls["node"]}
	case ls["namespace"] != "" && ls["pod"] != "":
		return Object{Kind: "Pod", Namespace: ls["namespace"], Name: ls["pod"], Node: ls["node"]}
	case ls["namespace"] != "" && ls["persistentvolumeclaim"] != "":
		return Object{Kind: "PersistentVolumeClaim", Namespace: ls["namespace"], Name: ls["persistentvolumeclaim"]}
	case ls["node"] != "":
		return Object{Kind: "Node", Name: ls["node"], Node: ls["node"]}
	}
	return Object{}
}

// batch is how many names one query of kube-state-metrics names, so that
// the request stays well under the client's 8 KiB.
const batch = 40

// complete fills in what the labels do not say of each hit's object, from
// kube-state-metrics in the store at the moment at: a pod's node and its
// controller (through a ReplicaSet to its Deployment, through a Job to its
// CronJob), and the node of node exporter's address.
func complete(ctx context.Context, q Querier, hits []Hit, at time.Time) error {
	var pods []podRef
	var hosts []string
	for _, h := range hits {
		switch {
		case h.Object.Kind == "Pod":
			pods = append(pods, podRef{h.Object.Namespace, h.Object.Name})
		case h.Object.Kind == "Node" && h.Object.Name == "":
			if host := hostOf(h.Labels["instance"]); host != "" {
				hosts = append(hosts, host)
			}
		}
	}
	info, err := podInfo(ctx, q, pods, at)
	if err != nil {
		return err
	}
	nodes, err := nodesByAddress(ctx, q, hosts, at)
	if err != nil {
		return err
	}
	for i := range hits {
		o := &hits[i].Object
		switch o.Kind {
		case "Pod":
			if pi, ok := info[podRef{o.Namespace, o.Name}]; ok {
				if o.Node == "" {
					o.Node = pi.node
				}
				o.WorkloadKind, o.WorkloadName = pi.workloadKind, pi.workloadName
			}
		case "Node":
			if o.Name == "" {
				o.Name = nodes[hostOf(hits[i].Labels["instance"])]
				o.Node = o.Name
			}
		}
	}
	return nil
}

type podRef struct{ namespace, name string }

type podFacts struct {
	node, uid                  string
	workloadKind, workloadName string
}

// podInfo reads kube_pod_info of pods at a moment, and their controllers.
func podInfo(ctx context.Context, q Querier, pods []podRef, at time.Time) (map[podRef]podFacts, error) {
	out := map[podRef]podFacts{}
	if len(pods) == 0 {
		return out, nil
	}
	want := map[podRef]bool{}
	for _, p := range pods {
		want[p] = true
	}
	var replicaSets, jobs []podRef
	for _, chunk := range chunked(keys(want), batch) {
		var ns, names []string
		for _, p := range chunk {
			ns, names = append(ns, p.namespace), append(names, p.name)
		}
		res, err := q.Query(ctx, "kube_pod_info{"+oneOf("namespace", ns)+", "+oneOf("pod", names)+"}", at)
		if err != nil {
			return nil, err
		}
		for _, s := range res.Series {
			ref := podRef{s.Labels["namespace"], s.Labels["pod"]}
			if !want[ref] {
				continue
			}
			f := out[ref]
			if f.node == "" {
				f.node = s.Labels["node"]
			}
			if f.uid == "" {
				f.uid = s.Labels["uid"]
			}
			if f.workloadKind == "" {
				f.workloadKind, f.workloadName = s.Labels["created_by_kind"], s.Labels["created_by_name"]
				switch f.workloadKind {
				case "ReplicaSet":
					replicaSets = append(replicaSets, podRef{ref.namespace, f.workloadName})
				case "Job":
					jobs = append(jobs, podRef{ref.namespace, f.workloadName})
				case "Node", "<none>":
					// A static pod, or none: no controller.
					f.workloadKind, f.workloadName = "", ""
				}
			}
			out[ref] = f
		}
	}
	rs, err := owners(ctx, q, "kube_replicaset_owner", "replicaset", replicaSets, at)
	if err != nil {
		return nil, err
	}
	js, err := owners(ctx, q, "kube_job_owner", "job_name", jobs, at)
	if err != nil {
		return nil, err
	}
	for ref, f := range out {
		var o map[podRef]ownerRef
		switch f.workloadKind {
		case "ReplicaSet":
			o = rs
		case "Job":
			o = js
		}
		if owner, ok := o[podRef{ref.namespace, f.workloadName}]; ok {
			f.workloadKind, f.workloadName = owner.kind, owner.name
			out[ref] = f
		}
	}
	return out, nil
}

// ownerRef is an object's controller.
type ownerRef struct{ kind, name string }

// owners reads the controllers of ReplicaSets or Jobs, by their namespace
// and name.
func owners(ctx context.Context, q Querier, metric, label string, objs []podRef, at time.Time) (map[podRef]ownerRef, error) {
	out := map[podRef]ownerRef{}
	want := map[podRef]bool{}
	for _, o := range objs {
		want[o] = true
	}
	for _, chunk := range chunked(keys(want), batch) {
		var ns, names []string
		for _, o := range chunk {
			ns, names = append(ns, o.namespace), append(names, o.name)
		}
		res, err := q.Query(ctx, metric+"{"+oneOf("namespace", ns)+", "+oneOf(label, names)+"}", at)
		if err != nil {
			return nil, err
		}
		for _, s := range res.Series {
			kind, name := s.Labels["owner_kind"], s.Labels["owner_name"]
			if kind == "" || kind == "<none>" || name == "" || name == "<none>" {
				continue
			}
			ref := podRef{s.Labels["namespace"], s.Labels[label]}
			if want[ref] {
				out[ref] = ownerRef{kind, name}
			}
		}
	}
	return out, nil
}

// nodesByAddress finds the nodes of addresses through kube_node_info.
func nodesByAddress(ctx context.Context, q Querier, hosts []string, at time.Time) (map[string]string, error) {
	out := map[string]string{}
	set := map[string]bool{}
	for _, h := range hosts {
		set[h] = true
	}
	var all []string
	for h := range set {
		all = append(all, h)
	}
	sort.Strings(all)
	for _, chunk := range chunked(all, batch) {
		res, err := q.Query(ctx, "kube_node_info{"+oneOf("internal_ip", chunk)+"}", at)
		if err != nil {
			return nil, err
		}
		for _, s := range res.Series {
			if ip, node := s.Labels["internal_ip"], s.Labels["node"]; set[ip] && node != "" {
				out[ip] = node
			}
		}
	}
	return out, nil
}

// hostOf is the host of an instance, host:port.
func hostOf(instance string) string {
	if i := strings.LastIndexByte(instance, ':'); i > 0 {
		instance = instance[:i]
	}
	return strings.Trim(instance, "[]")
}

// oneOf is a matcher of a label that is any of values.
func oneOf(label string, values []string) string {
	set := map[string]bool{}
	var quoted []string
	for _, v := range values {
		if !set[v] {
			set[v] = true
			quoted = append(quoted, regexp.QuoteMeta(v))
		}
	}
	sort.Strings(quoted)
	if len(set) == 1 {
		return labels.MustNewMatcher(labels.MatchEqual, label, values[0]).String()
	}
	return labels.MustNewMatcher(labels.MatchRegexp, label, strings.Join(quoted, "|")).String()
}

func keys(m map[podRef]bool) []podRef {
	out := make([]podRef, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].namespace != out[j].namespace {
			return out[i].namespace < out[j].namespace
		}
		return out[i].name < out[j].name
	})
	return out
}

func chunked[T any](s []T, n int) [][]T {
	var out [][]T
	for len(s) > n {
		out = append(out, s[:n])
		s = s[n:]
	}
	if len(s) > 0 {
		out = append(out, s)
	}
	return out
}

// workloadKinds are the kinds a signature may apply to through a pod's
// controller.
var workloadKinds = []string{"StatefulSet", "Deployment", "DaemonSet", "ReplicaSet", "Job", "CronJob"}

// applying keeps the hits on objects of the kind the signature applies to.
// A pod whose controller the store does not say is kept: it cannot be told
// apart, and a warning is not dropped for that. The label selector is not
// checked here (see Spec): kube-state-metrics exports no labels unless told
// to, so the store cannot say which objects carry one.
func applying(spec Spec, hits []Hit) []Hit {
	kind := spec.AppliesKind
	if kind == "" {
		return hits
	}
	out := hits[:0:0]
	for _, h := range hits {
		switch {
		case slices.Contains(workloadKinds, kind):
			if h.Object.Kind == "Pod" && (h.Object.WorkloadKind == "" || strings.EqualFold(h.Object.WorkloadKind, kind)) {
				out = append(out, h)
			}
		case strings.EqualFold(h.Object.Kind, kind):
			out = append(out, h)
		}
	}
	return out
}

// noData says whether a test that found nothing was evaluated at all: fine
// where the signature has series to watch, no data with the reason where
// the metric has none on the cluster, or none on anything it applies to.
func noData(ctx context.Context, q Querier, spec Spec, at time.Time) (Verdict, error) {
	switch spec.Detector {
	case DetectorQuery:
		_, sels, err := condition(spec.Condition, spec.AppliesNamespace)
		if err != nil {
			return Verdict{}, err
		}
		for _, s := range sels {
			n, err := count(ctx, q, s, at)
			if err != nil {
				return Verdict{}, err
			}
			if n > 0 {
				return Verdict{State: VerdictFine}, nil
			}
		}
		if len(sels) == 0 {
			return Verdict{State: VerdictFine}, nil
		}
		return Verdict{State: VerdictNoData, NoData: NoSeries, Reason: notEvaluated + "no such series (no selector of the condition matches one)"}, nil
	}
	sel, name, err := selector(spec.Metric, spec.AppliesNamespace)
	if err != nil {
		return Verdict{}, err
	}
	n, err := count(ctx, q, sel, at)
	if err != nil {
		return Verdict{}, err
	}
	if n == 0 {
		if spec.AppliesNamespace != "" {
			all, err := count(ctx, q, name, at)
			if err != nil {
				return Verdict{}, err
			}
			if all > 0 {
				return Verdict{State: VerdictNoData, NoData: NoObject, Reason: fmt.Sprintf("%snothing it applies to (%s has no series in the namespace %s)", notEvaluated, name, spec.AppliesNamespace)}, nil
			}
		}
		return Verdict{State: VerdictNoData, NoData: NoSeries, Reason: fmt.Sprintf("%sno such series (%s matches none)", notEvaluated, name)}, nil
	}
	created := map[string]string{"StatefulSet": "StatefulSet", "DaemonSet": "DaemonSet", "Job": "Job", "CronJob": "Job", "Deployment": "ReplicaSet", "ReplicaSet": "ReplicaSet"}[spec.AppliesKind]
	if created == "" {
		return Verdict{State: VerdictFine}, nil
	}
	ksm, err := count(ctx, q, "kube_pod_info", at)
	if err != nil {
		return Verdict{}, err
	}
	if ksm == 0 {
		// Without kube-state-metrics nothing says what controls a pod.
		return Verdict{State: VerdictFine}, nil
	}
	mine, err := count(ctx, q, fmt.Sprintf("%s and on (namespace, pod) kube_pod_info{created_by_kind=%q}", sel, created), at)
	if err != nil {
		return Verdict{}, err
	}
	if mine == 0 {
		return Verdict{State: VerdictNoData, NoData: NoObject, Reason: fmt.Sprintf("%snothing it applies to (no pod of a %s has %s)", notEvaluated, spec.AppliesKind, name)}, nil
	}
	return Verdict{State: VerdictFine}, nil
}

// count is how many series a selector matches at a moment.
func count(ctx context.Context, q Querier, sel string, at time.Time) (int, error) {
	res, err := q.Query(ctx, "count("+sel+")", at)
	if err != nil {
		return 0, err
	}
	if len(res.Series) == 0 || len(res.Series[0].Points) == 0 {
		return 0, nil
	}
	return int(res.Series[0].Points[0].V), nil
}
