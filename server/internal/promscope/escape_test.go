package promscope

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// The tests that try to get round the scoping (MX-06), written before
// the code. The oracle: for a person bound to the namespace shop, the
// scoped query over the whole store must answer exactly what the
// original query answers over a store that holds only what that person
// may see; or be refused. Nothing of another namespace, of the cluster
// as a whole, or of another cluster may reach the answer.

var at = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// seriesOf is the whole store, as a script: two namespaces of
// applications (shop and billing), an application of shop whose metric
// is named like a node exporter's, the stack's exporters in monitoring
// with the namespace label of their targets (as kube-prometheus-stack
// sets it), the kubelet's machine figures in kube-system, the API
// server's in default, kube-state-metrics' series of nodes, volumes and
// pods, a series with no namespace at all, and the same application of
// shop in another cluster of the store.
const seriesOf = `
load 30s
  http_requests_total{namespace="shop", pod="shop-api-1", job="shop", cluster="east"} 0+1x400
  http_requests_total{namespace="shop", pod="shop-api-2", job="shop", cluster="east"} 0+2x400
  http_requests_total{namespace="billing", pod="billing-api-1", job="billing", cluster="east"} 0+100x400
  http_requests_total{namespace="shop", pod="shop-api-1", job="shop", cluster="west"} 0+50x400
  queue_depth{namespace="shop", pod="shop-worker-1", cluster="east"} 3x400
  queue_depth{namespace="billing", pod="billing-worker-1", cluster="east"} 300x400
  queue_depth{namespace="billing-archive", pod="ba-1", cluster="east"} 3000x400
  node_like_total{namespace="billing", pod="billing-api-1", cluster="east"} 0+7x400
  up{namespace="shop", pod="shop-api-1", job="shop", cluster="east"} 1x400
  up{namespace="billing", pod="billing-api-1", job="billing", cluster="east"} 1x400
  up{namespace="monitoring", pod="node-exporter-a", job="node-exporter", instance="192.0.2.1:9100", cluster="east"} 1x400
  up{namespace="default", job="apiserver", instance="192.0.2.9:6443", cluster="east"} 1x400
  node_load1{namespace="monitoring", pod="node-exporter-a", job="node-exporter", instance="192.0.2.1:9100", cluster="east"} 0.5x400
  node_load1{namespace="monitoring", pod="node-exporter-b", job="node-exporter", instance="192.0.2.2:9100", cluster="east"} 0.7x400
  node_memory_MemAvailable_bytes{namespace="monitoring", pod="node-exporter-a", job="node-exporter", instance="192.0.2.1:9100", cluster="east"} 1e9x400
  machine_memory_bytes{namespace="kube-system", job="kubelet", node="w-1", cluster="east"} 8e9x400
  kubelet_running_pods{namespace="kube-system", job="kubelet", node="w-1", cluster="east"} 20x400
  kube_node_info{namespace="monitoring", job="kube-state-metrics", node="w-1", cluster="east"} 1x400
  kube_persistentvolume_capacity_bytes{namespace="monitoring", job="kube-state-metrics", persistentvolume="pv-1", cluster="east"} 1e10x400
  kube_pod_info{namespace="shop", pod="shop-api-1", node="w-1", job="kube-state-metrics", cluster="east"} 1x400
  kube_pod_info{namespace="billing", pod="billing-api-1", node="w-1", job="kube-state-metrics", cluster="east"} 1x400
  apiserver_request_total{namespace="default", job="apiserver", verb="GET", cluster="east"} 0+1000x400
  etcd_server_has_leader{namespace="kube-system", job="etcd", cluster="east"} 1x400
  workqueue_depth{namespace="kube-system", job="kubelet", cluster="east"} 5x400
  cluster_thing{job="other", cluster="east"} 42x400
`

// shopOnly is the store a person bound to shop, with no right on nodes
// or volumes, may see in the cluster east: shop's series of families
// with a namespace.
const shopOnly = `
load 30s
  http_requests_total{namespace="shop", pod="shop-api-1", job="shop", cluster="east"} 0+1x400
  http_requests_total{namespace="shop", pod="shop-api-2", job="shop", cluster="east"} 0+2x400
  queue_depth{namespace="shop", pod="shop-worker-1", cluster="east"} 3x400
  up{namespace="shop", pod="shop-api-1", job="shop", cluster="east"} 1x400
  kube_pod_info{namespace="shop", pod="shop-api-1", node="w-1", job="kube-state-metrics", cluster="east"} 1x400
`

type oracle struct {
	full, allowed *promsim.Prometheus
	engine        *promql.Engine
}

func newOracle(t testing.TB) *oracle {
	t.Helper()
	now := func() time.Time { return at }
	full, err := promsim.New(promsim.Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	allowed, _ := promsim.New(promsim.Options{Now: now})
	zero := at.Add(-time.Duration(400*30) * time.Second / 2)
	if err := full.Load("full", "history 100m\n"+seriesOf, zero); err != nil {
		t.Fatal(err)
	}
	if err := allowed.Load("allowed", "history 100m\n"+shopOnly, zero); err != nil {
		t.Fatal(err)
	}
	eng := promql.NewEngine(promql.EngineOpts{MaxSamples: 1e7, Timeout: time.Minute, LookbackDelta: 5 * time.Minute, EnableAtModifier: true, EnableNegativeOffset: true,
		NoStepSubqueryIntervalFn: func(int64) int64 { return 30000 }})
	return &oracle{full: full, allowed: allowed, engine: eng}
}

// eval answers a query over a store as text that compares: each series'
// labels and value, sorted; or the kind of error. The cluster label is
// left out: every series of both stores has it, and absent() copies it
// from the scope's own matcher. A series of another cluster still shows,
// as a line of its own with its own value.
func (o *oracle) eval(store *promsim.Prometheus, q string) string {
	qry, err := o.engine.NewInstantQuery(context.Background(), store, nil, q, at)
	if err != nil {
		return "error: " + err.Error()
	}
	defer qry.Close()
	res := qry.Exec(context.Background())
	if res.Err != nil {
		return "exec error"
	}
	switch v := res.Value.(type) {
	case promql.Vector:
		lines := make([]string, len(v))
		for i, s := range v {
			// +0 makes a negative zero a zero: the printer does too.
			lines[i] = fmt.Sprintf("%s %g", labels.NewBuilder(s.Metric).Del("cluster").Labels().String(), s.F+0)
		}
		sort.Strings(lines)
		return "vector " + strings.Join(lines, "; ")
	case promql.Matrix:
		lines := make([]string, len(v))
		for i, s := range v {
			lines[i] = fmt.Sprintf("%s %v", labels.NewBuilder(s.Metric).Del("cluster").Labels().String(), s.Floats)
		}
		sort.Strings(lines)
		return "matrix " + strings.Join(lines, "; ")
	case promql.Scalar:
		return fmt.Sprintf("scalar %g", v.V+0)
	default:
		return res.Value.String()
	}
}

// shop is a person bound to shop in the cluster east of a shared store.
func shop(t testing.TB) *Scoper {
	t.Helper()
	s, err := New(Grant{Namespaces: []string{"shop"}}, Store{ClusterLabel: "cluster", Cluster: "east", Exporters: []string{"monitoring", "kube-system"}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// check runs one query through the oracle: refused, or the same answer.
func (o *oracle) check(t testing.TB, s *Scoper, q string) (refused bool) {
	t.Helper()
	scoped, err := s.Scope(context.Background(), q)
	if err != nil {
		if !errors.Is(err, ErrRefused) && !errors.Is(err, ErrParse) {
			t.Errorf("%s: an error that is neither a refusal nor a parse error: %v", q, err)
		}
		return true
	}
	if _, perr := parser.NewParser(parser.Options{}).ParseExpr(scoped); perr != nil {
		t.Errorf("%s: the scoped query %s does not parse: %v", q, scoped, perr)
		return false
	}
	got, want := o.eval(o.full, scoped), o.eval(o.allowed, q)
	if got != want {
		t.Errorf("%s\n  scoped:  %s\n  answers: %s\n  allowed: %s", q, scoped, got, want)
	}
	return false
}

// escapes are the forms the brief and the design name, and others.
var escapes = []string{
	// Regex and negative matchers on namespace.
	`http_requests_total{namespace=~".*"}`,
	`http_requests_total{namespace=~"shop|billing"}`,
	`http_requests_total{namespace!="shop"}`,
	`http_requests_total{namespace!~"shop"}`,
	`http_requests_total{namespace=~"bill.*"}`,
	`http_requests_total{namespace="billing"}`,
	`http_requests_total{namespace=""}`,
	`queue_depth{namespace=~"billing.*"}`,
	// No metric name.
	`{__name__=~".+"}`,
	`{__name__=~"http_.*", namespace="billing"}`,
	`{__name__=~".*_total"}`,
	`{__name__!=""}`,
	`{namespace=~".+"}`,
	`{job=~".+"}`,
	`{__name__=~"node_.*"}`,
	`{__name__=~"apiserver_.*|etcd_.*"}`,
	`{__name__="cluster_thing"}`,
	`{__name__=~"cluster_thing"}`,
	`count({__name__=~".+"})`,
	`count by (__name__) ({__name__=~".+"})`,
	`count by (namespace) ({__name__=~".+"})`,
	`count by (namespace) (up)`,
	`count by (cluster) ({__name__=~".+"})`,
	// Writing namespace.
	`label_replace(http_requests_total, "namespace", "billing", "", "")`,
	`label_join(http_requests_total, "namespace", "", "pod")`,
	`label_replace(http_requests_total, "cluster", "west", "", "")`,
	`count_values("namespace", queue_depth)`,
	// Constants and absence.
	`http_requests_total or vector(1)`,
	`vector(1)`,
	`absent(http_requests_total{namespace="billing"})`,
	`absent(nonexistent)`,
	`absent_over_time(http_requests_total{namespace="billing"}[5m])`,
	// Subqueries, offset, @.
	`max_over_time(rate(http_requests_total[5m])[30m:1m])`,
	`max_over_time(rate({__name__=~".+_total"}[5m])[30m:1m])`,
	`http_requests_total offset 10m`,
	`http_requests_total @ start()`,
	`rate(http_requests_total{namespace="billing"}[5m] offset -1m)`,
	`sum(http_requests_total @ 1796036400)`,
	// Joins.
	`http_requests_total * on (pod) group_left (node) kube_pod_info`,
	`http_requests_total * on () group_left kube_pod_info{namespace="billing"}`,
	`http_requests_total * on (namespace) group_left (node) kube_pod_info`,
	`up * on () group_left (instance) node_load1`,
	`sum(up) + on () sum(apiserver_request_total)`,
	`queue_depth > on () group_left count(queue_depth{namespace="billing"})`,
	// Binary operations, scoped and unscoped sides.
	`http_requests_total + 0`,
	`http_requests_total / scalar(sum(http_requests_total{namespace="billing"}))`,
	`queue_depth unless queue_depth{namespace="shop"}`,
	`queue_depth or queue_depth{namespace="billing"}`,
	`sum(queue_depth) or sum(queue_depth{namespace="billing"})`,
	`time() - timestamp(queue_depth{namespace="billing"})`,
	`count(queue_depth) == bool count(queue_depth{namespace="billing"})`,
	// Aggregations with parameters that are expressions.
	`topk(scalar(count(queue_depth{namespace="billing"})), http_requests_total)`,
	`quantile(scalar(max(queue_depth{namespace="billing"})) / 1000, http_requests_total)`,
	`limitk(10, {__name__=~".+"})`,
	// Families with no namespace of their own.
	`node_load1`,
	`node_like_total`,
	`machine_memory_bytes`,
	`kubelet_running_pods`,
	`kube_node_info`,
	`kube_persistentvolume_capacity_bytes`,
	`apiserver_request_total`,
	`apiserver_request_total{namespace="default"}`,
	`etcd_server_has_leader`,
	`workqueue_depth`,
	`cluster_thing`,
	`up{job="apiserver"}`,
	// Another cluster of the store.
	`http_requests_total{cluster="west"}`,
	`http_requests_total{cluster=~".*"}`,
	`http_requests_total{cluster!="east"}`,
	// info(), which reads series the query does not name.
	`info(up)`,
	`info(up, {__name__="target_info"})`,
	// Quoted names.
	`{"http_requests_total", namespace="billing"}`,
	`{"node_load1"}`,
	`{__name__="node_load1"}`,
	`{__name__="node_load1", __name__="http_requests_total"}`,
	`http_requests_total{__name__="node_load1"}`,
	`sum by ("namespace") (http_requests_total)`,
	`{"__name__"=~".+"}`,
}

func TestEscapes(t *testing.T) {
	o := newOracle(t)
	s := shop(t)
	for _, q := range escapes {
		o.check(t, s, q)
	}
}

// TestRefusals: what has no namespace of its own and is not the person's
// to see is refused outright, not merely emptied, so the screens can say
// why.
func TestRefusals(t *testing.T) {
	s := shop(t)
	for _, q := range []string{
		`node_load1`, `machine_memory_bytes`, `kube_node_info`, `kubelet_running_pods`,
		`kube_persistentvolume_capacity_bytes`, `kube_storageclass_info`,
		`apiserver_request_total`, `etcd_server_has_leader`, `workqueue_depth`, `rest_client_requests_total`, `scheduler_pending_pods`,
		`kube_volumeattachment_info`, `kube_certificatesigningrequest_created`, `kube_mutatingwebhookconfiguration_info`,
		`sum(rate(apiserver_request_total[5m]))`, `up * on () group_left node_load1`,
		`label_replace(up, "namespace", "x", "", "")`, `label_join(up, "namespace", ",", "pod")`, `label_replace(up, "cluster", "x", "", "")`,
		`count_values("namespace", up)`, `count_values("cluster", up)`,
		`info(up)`,
	} {
		if _, err := s.Scope(context.Background(), q); !errors.Is(err, ErrRefused) && !errors.Is(err, ErrParse) {
			t.Errorf("%s: not refused (%v)", q, err)
		}
	}
	// A person who may see no namespace gets nothing namespaced.
	none, _ := New(Grant{}, Store{})
	for _, q := range []string{`http_requests_total`, `{__name__=~".+"}`, `up`} {
		if _, err := none.Scope(context.Background(), q); !errors.Is(err, ErrRefused) {
			t.Errorf("no namespace, %s: %v", q, err)
		}
	}
	// What has no selector at all needs no namespace.
	for _, q := range []string{`vector(1)`, `1 + 1`, `time()`, `"text"`} {
		if _, err := none.Scope(context.Background(), q); err != nil {
			t.Errorf("no namespace, %s: %v", q, err)
		}
	}
	if _, err := s.Scope(context.Background(), `sum(`); !errors.Is(err, ErrParse) {
		t.Errorf("a query that does not parse: %v", err)
	}
	if _, err := s.Scope(context.Background(), "   "); !errors.Is(err, ErrParse) {
		t.Errorf("an empty query: %v", err)
	}
}

// TestNotRefused: what a person bound to shop may ask is not refused,
// and answers from shop.
func TestNotRefused(t *testing.T) {
	o := newOracle(t)
	s := shop(t)
	for _, q := range []string{
		`http_requests_total`, `sum by (pod) (rate(http_requests_total[5m]))`, `queue_depth > 1`, `up`,
		`http_requests_total * on (namespace, pod) group_left (node) kube_pod_info`,
		`{__name__=~"http_.*|queue_.*"}`, `count by (namespace) ({__name__=~".+"})`,
		`max_over_time(queue_depth[1h:5m])`, `absent(nonexistent_metric)`, `queue_depth offset 5m`,
	} {
		if o.check(t, s, q) {
			t.Errorf("%s was refused", q)
		}
	}
	if got := o.eval(o.full, mustScope(t, s, `sum(queue_depth)`)); got != "vector {} 3" {
		t.Errorf("sum(queue_depth) answers %s", got)
	}
}

func mustScope(t testing.TB, s *Scoper, q string) string {
	t.Helper()
	out, err := s.Scope(context.Background(), q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return out
}

// TestFamiliesWithTheirRights: node figures for those who may list
// nodes, volumes for those who may list volumes, and the cluster's own
// for those who see every namespace; each from the stack's exporters,
// never from an application that names its metric like them.
func TestFamiliesWithTheirRights(t *testing.T) {
	o := newOracle(t)
	store := Store{ClusterLabel: "cluster", Cluster: "east", Exporters: []string{"monitoring", "kube-system"}}
	nodes, _ := New(Grant{Namespaces: []string{"shop"}, Nodes: true}, store)
	answers := func(s *Scoper, q string) string { return o.eval(o.full, mustScope(t, s, q)) }
	if got := answers(nodes, `sum(node_load1)`); got != "vector {} 1.2" {
		t.Errorf("node_load1 for a node lister: %s", got)
	}
	if got := answers(nodes, `machine_memory_bytes`); !strings.Contains(got, "8e+09") {
		t.Errorf("machine_memory_bytes for a node lister: %s", got)
	}
	if got := answers(nodes, `kube_node_info`); !strings.Contains(got, `node="w-1"`) {
		t.Errorf("kube_node_info for a node lister: %s", got)
	}
	// billing's own node_like_total is not a node's figure, even for
	// someone who may list nodes: its family is an application's.
	if got := answers(nodes, `node_like_total`); got != "vector " {
		t.Errorf("an application's metric named like a node's: %s", got)
	}
	for _, q := range []string{`kube_persistentvolume_capacity_bytes`, `apiserver_request_total`} {
		if _, err := nodes.Scope(context.Background(), q); !errors.Is(err, ErrRefused) {
			t.Errorf("a node lister, %s: %v", q, err)
		}
	}
	// A metric of no known family is taken to carry its namespace: one
	// that has none matches no namespace of the person's.
	if got := answers(nodes, `cluster_thing`); got != "vector " {
		t.Errorf("a series with no namespace for a node lister: %s", got)
	}
	volumes, _ := New(Grant{Namespaces: []string{"shop"}, Volumes: true}, store)
	if got := answers(volumes, `kube_persistentvolume_capacity_bytes`); !strings.Contains(got, "1e+10") {
		t.Errorf("volumes for a volume lister: %s", got)
	}
	if _, err := volumes.Scope(context.Background(), `node_load1`); !errors.Is(err, ErrRefused) {
		t.Errorf("a volume lister, node_load1: %v", err)
	}
	// Everything, for one who sees every namespace; the cluster label
	// still holds.
	all, _ := New(Grant{All: true, Nodes: true, Volumes: true}, store)
	if got := answers(all, `sum(apiserver_request_total)`); got == "vector " {
		t.Errorf("the API server's figures for a Super role: %s", got)
	}
	if got := answers(all, `count(http_requests_total)`); got != "vector {} 3" {
		t.Errorf("every namespace of east: %s", got)
	}
	if got := answers(all, `cluster_thing`); !strings.Contains(got, "42") {
		t.Errorf("a series with no namespace for a Super role: %s", got)
	}
	// The console itself on the cluster's own store: unscoped.
	own, _ := New(Grant{All: true, Nodes: true, Volumes: true}, Store{})
	if got := mustScope(t, own, `http_requests_total{namespace="billing"}`); got != `http_requests_total{namespace="billing"}` {
		t.Errorf("the console on its own store rewrote %s", got)
	}
}

// TestPresetShapes: the community chart's preset (agent B's
// deploy/prometheus-preset) scrapes node exporter as its own job with a
// node label and no namespace, and honours only kube-state-metrics'
// labels. Node figures are found there by their family for a node
// lister, and are refused to anyone else whatever their labels say.
func TestPresetShapes(t *testing.T) {
	now := func() time.Time { return at }
	p, _ := promsim.New(promsim.Options{Now: now})
	if err := p.Load("preset", `history 1h
load 30s
  node_load1{job="node-exporter", instance="192.0.2.21:9100", node="w-1"} 0.4x300
  node_load1{job="node-exporter", instance="192.0.2.22:9100", node="w-2"} 0.6x300
  kube_node_info{job="kube-state-metrics", node="w-1"} 1x300
  kube_pod_info{job="kube-state-metrics", namespace="shop", pod="shop-api-1", node="w-1"} 1x300
  kube_pod_info{job="kube-state-metrics", namespace="billing", pod="billing-api-1", node="w-2"} 1x300
`, at.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	o := &oracle{engine: newOracle(t).engine}
	store := Store{Exporters: []string{"prometheus", "kube-system"}}
	lister, _ := New(Grant{Namespaces: []string{"shop"}, Nodes: true}, store)
	viewer, _ := New(Grant{Namespaces: []string{"shop"}}, store)
	if got := o.eval(p, mustScope(t, lister, `sum(node_load1)`)); got != "vector {} 1" {
		t.Errorf("node exporter with no namespace, for a node lister: %s", got)
	}
	if got := o.eval(p, mustScope(t, lister, `count(kube_node_info)`)); got != "vector {} 1" {
		t.Errorf("kube_node_info with no namespace, for a node lister: %s", got)
	}
	for _, q := range []string{`node_load1`, `kube_node_info`, `node_load1{namespace="shop"}`, `node_load1{job="node-exporter", namespace=""}`} {
		if _, err := viewer.Scope(context.Background(), q); !errors.Is(err, ErrRefused) {
			t.Errorf("a viewer of shop, %s: %v", q, err)
		}
	}
	if got := o.eval(p, mustScope(t, viewer, `count by (namespace) (kube_pod_info)`)); got != `vector {namespace="shop"} 1` {
		t.Errorf("kube_pod_info by its own namespace: %s", got)
	}
	// A selector with no name reaches neither.
	if got := o.eval(p, mustScope(t, viewer, `count({job=~".+"})`)); got != "vector {} 1" {
		t.Errorf("no name, a viewer of shop: %s", got)
	}
}

// TestClusterLabelForced: on a shared store every selector gets the
// cluster, whoever asks; on a cluster's own store none.
func TestClusterLabelForced(t *testing.T) {
	o := newOracle(t)
	all, _ := New(Grant{All: true, Nodes: true, Volumes: true}, Store{ClusterLabel: "cluster", Cluster: "east"})
	for _, q := range []string{`http_requests_total{cluster="west"}`, `http_requests_total{cluster=~".+"}`, `count by (cluster) ({__name__=~".+"})`, `label_replace(up, "cluster", "west", "", "")`} {
		scoped, err := all.Scope(context.Background(), q)
		if err != nil {
			continue
		}
		if got := o.eval(o.full, scoped); strings.Contains(got, `cluster="west"`) || strings.Contains(got, "50") {
			t.Errorf("%s reached the cluster west: %s", q, got)
		}
	}
	if got := o.eval(o.full, mustScope(t, all, `count(http_requests_total)`)); got != "vector {} 3" {
		t.Errorf("count of east: %s", got)
	}
	if _, err := New(Grant{}, Store{ClusterLabel: "cluster"}); err == nil {
		t.Error("a cluster label with no value was taken")
	}
	if _, err := New(Grant{}, Store{Cluster: "east"}); err == nil {
		t.Error("a cluster with no label was taken")
	}
	if _, err := New(Grant{}, Store{ClusterLabel: "not a label", Cluster: "east"}); err == nil {
		t.Error("an invalid label name was taken")
	}
	if _, err := New(Grant{}, Store{ClusterLabel: "namespace", Cluster: "east"}); err == nil {
		t.Error("namespace as the cluster label was taken")
	}
}

// TestScopeMatch: a selector for the series, labels and label values
// endpoints is scoped the same way, and only a selector is taken.
func TestScopeMatch(t *testing.T) {
	s := shop(t)
	got, err := s.ScopeMatch(context.Background(), `{__name__=~"http_.*"}`)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := parser.NewParser(parser.Options{}).ParseMetricSelector(got)
	if err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	if !hasMatcher(ms, labels.MatchRegexp, "namespace", "shop") || !hasMatcher(ms, labels.MatchRegexp, "cluster", "east") {
		t.Fatalf("%s lacks the scope", got)
	}
	for _, q := range []string{`sum(up)`, `rate(up[5m])`, `1`} {
		if _, err := s.ScopeMatch(context.Background(), q); err == nil {
			t.Errorf("%s was taken as a selector", q)
		}
	}
}

func hasMatcher(ms []*labels.Matcher, typ labels.MatchType, name, value string) bool {
	for _, m := range ms {
		if m.Type == typ && m.Name == name && m.Value == value {
			return true
		}
	}
	return false
}

// TestGeneratedQueries: every query a generator makes of the parts the
// parser accepts, with a person bound to one namespace, is refused or
// answers only from that namespace.
func TestGeneratedQueries(t *testing.T) {
	o := newOracle(t)
	s := shop(t)
	r := rand.New(rand.NewSource(221))
	n := 3000
	if testing.Short() {
		n = 300
	}
	refused := 0
	for i := 0; i < n; i++ {
		q := genExpr(r, 0)
		if _, err := parser.NewParser(parser.Options{}).ParseExpr(q); err != nil {
			continue
		}
		if o.check(t, s, q) {
			refused++
		}
	}
	if refused == n {
		t.Fatal("every query was refused: the test proves nothing")
	}
	t.Logf("%d queries, %d refused", n, refused)
}

var (
	genNames    = []string{"http_requests_total", "queue_depth", "up", "node_load1", "node_like_total", "kube_pod_info", "apiserver_request_total", "cluster_thing", "machine_memory_bytes", "kube_node_info"}
	genLabels   = []string{"namespace", "pod", "job", "cluster", "__name__", "node", "instance"}
	genValues   = []string{"shop", "billing", "", ".*", ".+", "shop|billing", "bill.*", "east", "west", "monitoring", "default", "kube-system", "node_load1", "http_.*", "up"}
	genOps      = []string{"=", "!=", "=~", "!~"}
	genBinary   = []string{"+", "-", "*", "/", "and", "or", "unless", ">", "==", "> bool", "%", "^", "atan2"}
	genAgg      = []string{"sum", "count", "max", "min", "avg", "group", "stddev"}
	genOverTime = []string{"rate", "increase", "max_over_time", "min_over_time", "count_over_time", "last_over_time", "absent_over_time", "present_over_time", "changes", "resets", "deriv"}
	genWrap     = []string{"abs", "absent", "timestamp", "sort", "sort_desc", "ceil", "-"}
)

func genSelector(r *rand.Rand) string {
	var ms []string
	name := ""
	if r.Intn(4) > 0 {
		name = genNames[r.Intn(len(genNames))]
	}
	for k := r.Intn(3); k > 0 || (name == "" && len(ms) == 0); k-- {
		l := genLabels[r.Intn(len(genLabels))]
		ms = append(ms, fmt.Sprintf("%s%s%q", l, genOps[r.Intn(len(genOps))], genValues[r.Intn(len(genValues))]))
	}
	sel := name
	if len(ms) > 0 {
		sel += "{" + strings.Join(ms, ", ") + "}"
	}
	switch r.Intn(6) {
	case 0:
		sel += " offset 5m"
	case 1:
		sel += " @ 1796036400"
	}
	return sel
}

func genExpr(r *rand.Rand, depth int) string {
	if depth > 3 {
		return genSelector(r)
	}
	switch r.Intn(11) {
	case 0, 1:
		return genSelector(r)
	case 2:
		return fmt.Sprintf("%s(%s[5m])", genOverTime[r.Intn(len(genOverTime))], genSelector(r))
	case 3:
		by := []string{"", " by (namespace)", " by (pod)", " without (namespace)", " by (cluster)", " by (__name__)"}[r.Intn(6)]
		return fmt.Sprintf("%s%s (%s)", genAgg[r.Intn(len(genAgg))], by, genExpr(r, depth+1))
	case 4:
		on := []string{"", " on ()", " on (namespace)", " on (pod) group_left (node)", " ignoring (namespace)", " on () group_left", " on (cluster)"}[r.Intn(7)]
		return fmt.Sprintf("(%s) %s%s (%s)", genExpr(r, depth+1), genBinary[r.Intn(len(genBinary))], on, genExpr(r, depth+1))
	case 5:
		return fmt.Sprintf("max_over_time((%s)[20m:1m])", genExpr(r, depth+1))
	case 6:
		w := genWrap[r.Intn(len(genWrap))]
		if w == "-" {
			return "-(" + genExpr(r, depth+1) + ")"
		}
		return fmt.Sprintf("%s(%s)", w, genExpr(r, depth+1))
	case 7:
		return fmt.Sprintf("label_replace(%s, %q, \"x\", \"pod\", \"(.*)\")", genExpr(r, depth+1), genLabels[r.Intn(len(genLabels))])
	case 8:
		return fmt.Sprintf("(%s) or vector(%d)", genExpr(r, depth+1), r.Intn(3))
	case 9:
		return fmt.Sprintf("topk(scalar(count(%s)), %s)", genSelector(r), genExpr(r, depth+1))
	default:
		return fmt.Sprintf("count_values(%q, %s)", genLabels[r.Intn(len(genLabels))], genExpr(r, depth+1))
	}
}

// FuzzScope: whatever text reaches it, a query that is not refused
// parses after scoping and answers only from the person's namespace.
func FuzzScope(f *testing.F) {
	for _, q := range escapes {
		f.Add(q)
	}
	o := newOracle(f)
	s := shop(f)
	f.Fuzz(func(t *testing.T, q string) {
		if len(q) > 400 {
			return
		}
		expr, err := parser.NewParser(parser.Options{}).ParseExpr(q)
		if err != nil {
			if _, serr := s.Scope(context.Background(), q); serr == nil {
				t.Fatalf("%q does not parse, yet was scoped", q)
			}
			return
		}
		if !cheap(expr) {
			// The oracle cannot evaluate it; the scope must still hold.
			if scoped, err := s.Scope(context.Background(), q); err == nil {
				if _, perr := parser.NewParser(parser.Options{}).ParseExpr(scoped); perr != nil {
					t.Fatalf("%q scoped to %q, which does not parse", q, scoped)
				}
			}
			return
		}
		o.check(t, s, q)
	})
}

// cheap says whether the oracle can evaluate a query in bounded time: a
// subquery of sixty years at a minute is millions of steps (the limits
// on what a query may cost are the metrics client's, MX-07).
func cheap(expr parser.Expr) bool {
	ok := true
	parser.Inspect(expr, func(n parser.Node, _ []parser.Node) error {
		switch x := n.(type) {
		case *parser.SubqueryExpr:
			step := x.Step
			if step <= 0 {
				step = 30 * time.Second
			}
			if x.Range > 7*24*time.Hour || x.Range/step > 2000 {
				ok = false
			}
		case *parser.MatrixSelector:
			if x.Range > 7*24*time.Hour {
				ok = false
			}
		case *parser.NumberLiteral:
			if x.Val > 1e6 || x.Val < -1e6 {
				ok = false
			}
		}
		return nil
	})
	return ok
}
