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
}

type podRef struct{ namespace, name string }

// NewOwners ties pods to workloads as of at, looking back over look.
func NewOwners(q firetest.Querier, cache platform.Source, at time.Time, look time.Duration) *Owners {
	return &Owners{q: q, cache: cache, at: at, look: max(look, 5*time.Minute), pods: map[podRef]firetest.Object{}, asked: map[string]bool{}}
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

// Learn reads the owners of a namespace's pods from the store, once.
func (o *Owners) Learn(ctx context.Context, namespace string) error {
	if o.asked[namespace] || o.all {
		return nil
	}
	o.asked[namespace] = true
	// "" is every namespace at once: the lanes ask the cluster in one go.
	ns := `namespace!=""`
	if namespace != "" {
		ns = labels.MustNewMatcher(labels.MatchEqual, "namespace", namespace).String()
	}
	w := lookback(o.look)
	res, err := o.q.Query(ctx, fmt.Sprintf(`last_over_time(kube_pod_info{%s}[%s])`, ns, w), o.at)
	if err != nil {
		return err
	}
	rs := map[string]string{}
	for _, s := range res.Series {
		ref := podRef{s.Labels["namespace"], s.Labels["pod"]}
		kind, name := s.Labels["created_by_kind"], s.Labels["created_by_name"]
		if ref.name == "" {
			continue
		}
		obj := firetest.Object{Kind: kind, Namespace: ref.namespace, Name: name, Node: s.Labels["node"]}
		o.pods[ref] = obj
		if kind == "ReplicaSet" {
			rs[ref.namespace+"/"+name] = ""
		}
	}
	if namespace == "" {
		for k := range o.asked {
			o.asked[k] = true
		}
		o.all = true
	}
	res, err = o.q.Query(ctx, fmt.Sprintf(`last_over_time(kube_pod_owner{%s}[%s])`, ns, w), o.at)
	if err != nil {
		return err
	}
	for _, s := range res.Series {
		ref := podRef{s.Labels["namespace"], s.Labels["pod"]}
		if _, ok := o.pods[ref]; ok || ref.name == "" {
			continue
		}
		kind, name := s.Labels["owner_kind"], s.Labels["owner_name"]
		o.pods[ref] = firetest.Object{Kind: kind, Namespace: ref.namespace, Name: name}
		if kind == "ReplicaSet" {
			rs[ref.namespace+"/"+name] = ""
		}
	}
	if len(rs) > 0 {
		res, err = o.q.Query(ctx, fmt.Sprintf(`last_over_time(kube_replicaset_owner{%s}[%s])`, ns, w), o.at)
		if err != nil {
			return err
		}
		for _, s := range res.Series {
			if _, ok := rs[s.Labels["namespace"]+"/"+s.Labels["replicaset"]]; ok && s.Labels["owner_kind"] == "Deployment" && s.Labels["owner_name"] != "" {
				rs[s.Labels["namespace"]+"/"+s.Labels["replicaset"]] = s.Labels["owner_name"]
			}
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
	return nil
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
		res, err := o.q.Query(ctx, fmt.Sprintf(`last_over_time(kube_node_info[%s])`, lookback(o.look)), o.at)
		if err != nil {
			o.nodes = nil
			return "", err
		}
		for _, s := range res.Series {
			if ip, node := s.Labels["internal_ip"], s.Labels["node"]; ip != "" && node != "" {
				o.nodes[ip] = node
			}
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
