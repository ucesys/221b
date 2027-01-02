package profiles

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
)

// --- What the pass and the lanes ask of the store, and how a series is
// tied to its object ---

var promParser = parser.NewParser(parser.Options{})

// Over is a query of the catalogue read over a step: each raw series it
// names taken as fn over the step (avg_over_time, min_over_time,
// max_over_time), so that a 5-minute point says the whole 5 minutes and
// not the one sample at its end (decision 6). A series already read over
// a range (a rate's) is left as it is.
func Over(query, fn string, step time.Duration) (string, error) {
	expr, err := promParser.ParseExpr(query)
	if err != nil {
		return "", fmt.Errorf("the query %q is not PromQL: %w", query, err)
	}
	f, ok := parser.Functions[fn]
	if !ok {
		return "", fmt.Errorf("%q is no PromQL function", fn)
	}
	return over(expr, f, step).String(), nil
}

func over(n parser.Expr, fn *parser.Function, step time.Duration) parser.Expr {
	switch e := n.(type) {
	case *parser.VectorSelector:
		return &parser.Call{Func: fn, Args: parser.Expressions{&parser.MatrixSelector{VectorSelector: e, Range: step}}}
	case *parser.AggregateExpr:
		e.Expr = over(e.Expr, fn, step)
	case *parser.BinaryExpr:
		e.LHS, e.RHS = over(e.LHS, fn, step), over(e.RHS, fn, step)
	case *parser.ParenExpr:
		e.Expr = over(e.Expr, fn, step)
	case *parser.UnaryExpr:
		e.Expr = over(e.Expr, fn, step)
	case *parser.Call:
		for i, a := range e.Args {
			switch a.(type) {
			case *parser.MatrixSelector, *parser.SubqueryExpr, *parser.NumberLiteral, *parser.StringLiteral:
			default:
				e.Args[i] = over(a, fn, step)
			}
		}
	}
	return n
}

// Widened is a query whose ranges (a rate's [5m]) are at least a step, so
// that a point says what happened over the whole step before it, not over
// its last minutes.
func Widened(query string, step time.Duration) (string, error) {
	expr, err := promParser.ParseExpr(query)
	if err != nil {
		return "", fmt.Errorf("the query %q is not PromQL: %w", query, err)
	}
	parser.Inspect(expr, func(n parser.Node, _ []parser.Node) error {
		if m, ok := n.(*parser.MatrixSelector); ok {
			m.Range = max(m.Range, step)
		}
		return nil
	})
	return expr.String(), nil
}

// OneOf is a matcher of a label that is any of values.
func OneOf(label string, values []string) string {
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

// chunked splits a list.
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

// batch is how many names one matcher lists, so that a request stays well
// under the client's 8 KiB.
const batch = 40

// genChars are the characters of the names Kubernetes generates for a
// ReplicaSet's hash and a pod's suffix (k8s.io/apimachinery's rand.String).
const genChars = `[bcdfghjklmnpqrstvwxz2456789]`

// PodPattern is the regular expression a workload's pods' names match:
// its kind's way of naming them.
func PodPattern(kind, name string) string {
	n := regexp.QuoteMeta(name)
	switch kind {
	case "StatefulSet":
		return n + `-[0-9]+`
	case "Deployment":
		return n + `-` + genChars + `{1,10}-` + genChars + `{5}`
	case "DaemonSet":
		return n + `-` + genChars + `{5}`
	}
	return n
}

// replicaSetHash is a ReplicaSet's name less its Deployment's: the hash
// Kubernetes adds.
var replicaSetHash = regexp.MustCompile(`^(.+)-` + genChars + `{1,10}$`)

// ObjectQuery is a catalogue item's query for one object: its namespace
// and its pods for a workload, its claim for a claim, its address for a
// node. It is the query as the catalogue writes it, never narrowed to a
// person, and it is what a chart of the profile draws.
func ObjectQuery(it Item, obj firetest.Object, address string) string {
	q := it.Query
	switch it.By {
	case ByPod:
		q = strings.ReplaceAll(q, "namespace="+namespaceSlot, fmt.Sprintf("namespace=%q,pod=~%q", obj.Namespace, PodPattern(obj.Kind, obj.Name)))
	case ByClaim:
		q = strings.ReplaceAll(q, "namespace="+namespaceSlot, fmt.Sprintf("namespace=%q,persistentvolumeclaim=%q", obj.Namespace, obj.Name))
	case ByInstance:
		if address != "" {
			q = withInstance(q, address)
		}
	}
	return Fill(q, obj.Namespace)
}

// withInstance narrows every selector of a node's query to the node's
// address, as node exporter's instance carries it.
func withInstance(query, address string) string {
	expr, err := promParser.ParseExpr(query)
	if err != nil {
		return query
	}
	m := labels.MustNewMatcher(labels.MatchRegexp, "instance", regexp.QuoteMeta(address)+`:[0-9]+`)
	parser.Inspect(expr, func(n parser.Node, _ []parser.Node) error {
		if vs, ok := n.(*parser.VectorSelector); ok {
			vs.LabelMatchers = append(vs.LabelMatchers, m)
		}
		return nil
	})
	return expr.String()
}

// Owners ties pods to their workloads (decision 12): through the
// cluster's cache (metrics.Resolver) where it has the pod, else
// kube-state-metrics in the store over the window (kube_pod_info's
// creator, kube_pod_owner, then kube_replicaset_owner for a ReplicaSet's
// Deployment), else a ReplicaSet's name less its hash. A Deployment so
// survives its rollouts. A pod of no workload the profiles keep (a Job's,
// a static pod) is left out.
type Owners struct {
	q     firetest.Querier
	cache platform.Source
	at    time.Time
	look  time.Duration
	pods  map[podRef]firetest.Object
	nodes map[string]string
	asked map[string]bool
	all   bool
	r     *metrics.Resolver
	// names are the pods known, by namespace, and shorts what could not be
	// read whole.
	names  map[string][]string
	shorts []Short
}

type podRef struct{ namespace, name string }

// NewOwners ties pods to workloads as of at, looking back over look.
func NewOwners(q firetest.Querier, cache platform.Source, at time.Time, look time.Duration) *Owners {
	return &Owners{q: q, cache: cache, at: at, look: max(look, 5*time.Minute), pods: map[podRef]firetest.Object{}, asked: map[string]bool{}, names: map[string][]string{}}
}

// lookback is a range as PromQL writes it.
func lookback(d time.Duration) string {
	s := int64(d / time.Second)
	switch {
	case s%3600 == 0:
		return fmt.Sprintf("%dh", s/3600)
	case s%60 == 0:
		return fmt.Sprintf("%dm", s/60)
	}
	return fmt.Sprintf("%ds", max(s, 1))
}

// Learn reads the owners of a namespace's pods from the store, once, and
// every one of them, in as many questions as their number needs (MX-48).
// What could not be read is asked again by the next call.
func (o *Owners) Learn(ctx context.Context, namespace string) error {
	if o.asked[namespace] || o.all {
		return nil
	}
	// "" is every namespace at once: the lanes ask the cluster in one go.
	ns := `namespace!=""`
	if namespace != "" {
		ns = labels.MustNewMatcher(labels.MatchEqual, "namespace", namespace).String()
	}
	read := func(metric, label string, each func(ls map[string]string)) error {
		kept, of, err := askWhole(ctx, o.q, fmt.Sprintf(`last_over_time(%s{%s}[%s])`, metric, ns, lookback(o.look)), label, o.at, func(list []metrics.Series, _ bool) {
			for _, s := range list {
				each(s.Labels)
			}
		})
		if err == nil && of > kept {
			o.shorts = append(o.shorts, Short{Namespace: namespace, Metric: metric, Kept: kept, Of: of})
		}
		return err
	}
	rs := map[string]string{}
	learn := func(ref podRef, obj firetest.Object) {
		if _, ok := o.pods[ref]; !ok {
			o.names[ref.namespace] = append(o.names[ref.namespace], ref.name)
		}
		o.pods[ref] = obj
		if obj.Kind == "ReplicaSet" {
			rs[ref.namespace+"/"+obj.Name] = ""
		}
	}
	if err := read("kube_pod_info", "pod", func(ls map[string]string) {
		if ref := (podRef{ls["namespace"], ls["pod"]}); ref.name != "" {
			learn(ref, firetest.Object{Kind: ls["created_by_kind"], Namespace: ref.namespace, Name: ls["created_by_name"], Node: ls["node"]})
		}
	}); err != nil {
		return err
	}
	if err := read("kube_pod_owner", "pod", func(ls map[string]string) {
		ref := podRef{ls["namespace"], ls["pod"]}
		if _, ok := o.pods[ref]; !ok && ref.name != "" {
			learn(ref, firetest.Object{Kind: ls["owner_kind"], Namespace: ref.namespace, Name: ls["owner_name"]})
		}
	}); err != nil {
		return err
	}
	if len(rs) > 0 {
		if err := read("kube_replicaset_owner", "replicaset", func(ls map[string]string) {
			if _, ok := rs[ls["namespace"]+"/"+ls["replicaset"]]; ok && ls["owner_kind"] == "Deployment" && ls["owner_name"] != "" {
				rs[ls["namespace"]+"/"+ls["replicaset"]] = ls["owner_name"]
			}
		}); err != nil {
			return err
		}
	}
	for ref, obj := range o.pods {
		if obj.Kind != "ReplicaSet" || namespace != "" && ref.namespace != namespace {
			continue
		}
		dep := rs[ref.namespace+"/"+obj.Name]
		if dep == "" {
			if m := replicaSetHash.FindStringSubmatch(obj.Name); m != nil {
				dep = m[1]
			}
		}
		if dep != "" {
			obj.Kind, obj.Name = "Deployment", dep
			o.pods[ref] = obj
		}
	}
	o.asked[namespace] = true
	o.all = o.all || namespace == ""
	return nil
}

// Short is an answer about a namespace ("" for the cluster) that the
// store's caps cut and no narrower question made whole: how many of its
// series were read.
type Short struct {
	Namespace, Metric string
	Kept, Of          int
}

// Shorts are the answers about owners that could not be read whole.
func (o *Owners) Shorts() []Short { return o.shorts }

// Pods are the pods of a namespace learned so far and those of the cache,
// sorted.
func (o *Owners) Pods(namespace string) []string {
	out := slices.Clone(o.names[namespace])
	if o.cache != nil {
		for _, obj := range o.cache.Objects("pods", namespace) {
			if m, ok := obj.(metav1.Object); ok && m.GetNamespace() == namespace {
				out = append(out, m.GetName())
			}
		}
	}
	return uniqueSorted(out)
}

// Workload is a pod's workload, its kind one the profiles keep
// (Deployment, StatefulSet, DaemonSet); false for none.
func (o *Owners) Workload(namespace, pod string) (firetest.Object, bool) {
	if o.cache != nil {
		if o.r == nil {
			o.r = metrics.NewResolver(o.cache)
		}
		res := o.r.Resolve(map[string]string{"namespace": namespace, "pod": pod}, nil)
		if res.Found && res.Kind == "Pod" && res.Workload != nil && workloadKind(res.Workload.Kind) {
			return firetest.Object{Kind: res.Workload.Kind, Namespace: namespace, Name: res.Workload.Name}, true
		}
	}
	obj, ok := o.pods[podRef{namespace, pod}]
	if !ok || !workloadKind(obj.Kind) {
		return firetest.Object{}, false
	}
	// A workload's pods run on many nodes: the workload names none.
	obj.Node = ""
	return obj, true
}

func workloadKind(k string) bool { return k == "Deployment" || k == "StatefulSet" || k == "DaemonSet" }

// Node is the node of node exporter's instance, through kube_node_info's
// internal_ip; "" when not known.
func (o *Owners) Node(ctx context.Context, instance string) (string, error) {
	if o.nodes == nil {
		o.nodes = map[string]string{}
		kept, of, err := askWhole(ctx, o.q, fmt.Sprintf(`last_over_time(kube_node_info[%s])`, lookback(o.look)), "node", o.at, func(list []metrics.Series, _ bool) {
			for _, s := range list {
				if ip, node := s.Labels["internal_ip"], s.Labels["node"]; ip != "" && node != "" {
					o.nodes[ip] = node
				}
			}
		})
		if err != nil {
			o.nodes = nil
			return "", err
		}
		if of > kept {
			o.shorts = append(o.shorts, Short{Metric: "kube_node_info", Kept: kept, Of: of})
		}
	}
	return o.nodes[hostOf(instance)], nil
}

// Address is a node's address as node exporter's instance carries it;
// "" when not known.
func (o *Owners) Address(node string) string {
	for ip, n := range o.nodes {
		if n == node {
			return ip
		}
	}
	return ""
}

// hostOf is the host of an instance, host:port.
func hostOf(instance string) string {
	if i := strings.LastIndexByte(instance, ':'); i > 0 {
		instance = instance[:i]
	}
	return strings.Trim(instance, "[]")
}

// Pool is one series of an object's: at each moment, the median of its
// series' values then (decision 12: the series of all its pods are
// pooled, so that the profile is the workload's, not one pod's).
func Pool(series []metrics.Series) []metrics.Point {
	at := map[int64][]float64{}
	for _, s := range series {
		for _, p := range s.Points {
			if math.IsNaN(p.V) || math.IsInf(p.V, 0) {
				continue
			}
			at[p.T.UnixMilli()] = append(at[p.T.UnixMilli()], p.V)
		}
	}
	keys := make([]int64, 0, len(at))
	for k := range at {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]metrics.Point, 0, len(keys))
	for _, k := range keys {
		out = append(out, metrics.Point{T: time.UnixMilli(k).UTC(), V: Median(at[k])})
	}
	return out
}

// Median is the middle value.
func Median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	if n := len(s); n%2 == 1 {
		return s[n/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// finite is a value a column takes: NaN and infinities are 0.
func finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
