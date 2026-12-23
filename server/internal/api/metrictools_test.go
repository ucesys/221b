package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// The metric tools ask the cluster's store as the toolbox's reader may see
// it (MX-15, MX-06): the person of the session, the reader identity of an
// agent on its own, or the console itself with sign-in off; nothing when
// there is nobody to read as, or what they may see cannot be asked. Every
// name and value here is made up.

const toolStoreScript = `# Made-up series in three namespaces, and node exporter's.
history 1h
load 30s
  shop_orders_total{namespace="web", pod="shop", job="shop"} 0+1x150
  dns_requests_total{namespace="kube-system", pod="dns", job="dns"} 0+1x150
  batch_jobs_total{namespace="default", pod="batch-0", job="batch"} 0+1x150
  node_load1{namespace="monitoring", instance="192.0.2.11:9100", job="node-exporter", pod="node-exporter-1"} 0.5x150
`

// toolStore is a simulated Prometheus that records the queries it is sent.
type toolStore struct {
	srv  *httptest.Server
	mu   sync.Mutex
	sent []string
}

func newToolStore(t *testing.T, clusterLabel string) *toolStore {
	t.Helper()
	p, err := promsim.New(promsim.Options{ClusterLabel: clusterLabel})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Load("tools", toolStoreScript, time.Now().Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	st := &toolStore{}
	st.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		// The queries and series selectors, not the metadata it is asked.
		if sent := q.Get("query") + strings.Join(q["match[]"], " "); sent != "" {
			st.mu.Lock()
			st.sent = append(st.sent, sent)
			st.mu.Unlock()
		}
		p.ServeHTTP(w, r)
	}))
	t.Cleanup(st.srv.Close)
	return st
}

func (st *toolStore) last() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.sent) == 0 {
		return ""
	}
	return st.sent[len(st.sent)-1]
}

func (st *toolStore) count() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.sent)
}

// metricToolServer is a console whose local cluster's source is st, at a
// direct address, with deny the person's refusals.
func metricToolServer(t *testing.T, deny map[string]bool, src metrics.Source, mods ...func(*Options)) (*Server, *source) {
	t.Helper()
	var opts *Options
	all := append([]func(*Options){func(o *Options) {
		m := metrics.New(metrics.Options{Enabled: true, Limits: metrics.Limits{CacheFor: -1}})
		for _, id := range []string{clusters.LocalID, "gone"} {
			s := src
			s.Cluster = id
			if _, err := m.Repo().Save(context.Background(), s, 0); err != nil {
				t.Fatal(err)
			}
		}
		o.Metrics = m
		opts = o
	}}, mods...)
	_, _, _, _, local, _ := multiSetupWith(t, "ops@corp.example", deny, all...)
	return New(*opts), local
}

func toolSession(user string) auth.Session {
	return auth.Session{ID: "s-" + user, User: auth.User{Subject: user, Username: user, Email: user}}
}

func runMetricTool(t *testing.T, s *Server, cluster string, sess *auth.Session, name string, in map[string]any) (string, bool) {
	t.Helper()
	var as auth.Session
	if sess != nil {
		as = *sess
	}
	b, _ := json.Marshal(in)
	r := s.newToolbox(cluster, s.clusterOf(clusters.LocalID), as, sess != nil).Run(context.Background(), name, b)
	return r.Text, r.Error
}

// A person bound to namespaces gets only theirs, the query sent carrying
// the namespace matcher; what describes the cluster is refused, saying
// the right it needs.
func TestTheMetricToolsAskAsThePerson(t *testing.T) {
	st := newToolStore(t, "")
	deny := map[string]bool{"pods/": true, "pods/kube-system": true, "nodes/": true, "persistentvolumes/": true}
	s, _ := metricToolServer(t, deny, metrics.Source{Kind: metrics.KindDirect, Address: st.srv.URL})
	viewer := toolSession("viewer@corp.example")
	text, failed := runMetricTool(t, s, clusters.LocalID, &viewer, "query_metrics", map[string]any{"query": `count by (namespace) ({__name__=~".+_total"})`, "instant": true})
	if failed || !strings.Contains(text, `"web"`) || !strings.Contains(text, `"default"`) || strings.Contains(text, "kube-system") {
		t.Errorf("the viewer's namespaces: %v %s", failed, text)
	}
	if got := st.last(); !strings.Contains(got, `namespace=~"default|web"`) {
		t.Errorf("the query sent is not narrowed: %s", got)
	}
	text, failed = runMetricTool(t, s, clusters.LocalID, &viewer, "list_metrics", map[string]any{"name": "total"})
	if failed || !strings.Contains(text, "shop_orders_total") || strings.Contains(text, "dns_requests_total") {
		t.Errorf("listed for the viewer: %s", text)
	}
	if got := st.last(); !strings.Contains(got, `namespace=~"default|web"`) {
		t.Errorf("the selector sent is not narrowed: %s", got)
	}
	sent := st.count()
	for q, why := range map[string]string{
		`dns_requests_total{namespace="kube-system"}`: "you may not see the namespace kube-system",
		`node_load1`:                 "only people who may list nodes read them",
		`kube_persistentvolume_info`: "only people who may list persistent volumes read them",
		`apiserver_request_total`:    "only people who may see every namespace read them",
		`sum by (pod) (shop_orders_total) * on () group_left node_load1`: "list nodes",
	} {
		text, failed := runMetricTool(t, s, clusters.LocalID, &viewer, "query_metrics", map[string]any{"query": q})
		if !failed || !strings.Contains(text, why) {
			t.Errorf("%s: %v %s", q, failed, text)
		}
	}
	if st.count() != sent {
		t.Errorf("a refused query reached the store: %s", st.last())
	}
}

// One who may see every namespace and list nodes reads everything; with
// sign-in off the console itself does; with sign-in on and no session
// nothing is asked.
func TestTheMetricToolsOfWhoSeesEverything(t *testing.T) {
	st := newToolStore(t, "")
	s, _ := metricToolServer(t, nil, metrics.Source{Kind: metrics.KindDirect, Address: st.srv.URL})
	ops := toolSession("ops@corp.example")
	for what, sess := range map[string]*auth.Session{"a SuperAdmin": &ops} {
		text, failed := runMetricTool(t, s, clusters.LocalID, sess, "query_metrics", map[string]any{"query": `count by (namespace) ({__name__=~".+"})`, "instant": true})
		if failed || !strings.Contains(text, "kube-system") || !strings.Contains(text, "monitoring") {
			t.Errorf("%s: %s", what, text)
		}
	}
	// An agent on its own with sign-in on and no reader identity reads nothing.
	sent := st.count()
	reader, err := s.ReaderFor(context.Background(), clusters.LocalID, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := reader.Tools.Run(context.Background(), "query_metrics", json.RawMessage(`{"query":"node_load1"}`))
	if !r.Error || !strings.Contains(r.Text, "nobody to read the metrics as") || st.count() != sent {
		t.Errorf("no session: %+v", r)
	}
	// With sign-in off, the console itself.
	o := s.opts
	o.Auth = nil
	off := New(o)
	text, failed := runMetricTool(t, off, clusters.LocalID, nil, "query_metrics", map[string]any{"query": `node_load1`, "instant": true})
	if failed || !strings.Contains(text, "node-exporter-1") {
		t.Errorf("sign-in off: %s", text)
	}
}

// With sign-in off the console still has its sign-in service, which
// gives every request the anonymous session, and keeps no cache of what
// each person may see: the metric tools read as the console itself, as
// the drawers do, and do not refuse every query (found by MX-15's
// evaluation, which runs with sign-in off).
func TestTheMetricToolsWithSignInOffReadAsTheConsole(t *testing.T) {
	st := newToolStore(t, "")
	svc, err := auth.New(auth.Config{Mode: auth.ModeNone}, quietLog(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	on, _ := metricToolServer(t, nil, metrics.Source{Kind: metrics.KindDirect, Address: st.srv.URL})
	// As cmd/221b wires it: the sign-in service, and no cache of what each
	// person may see, since everyone is the same anonymous person.
	o := on.opts
	o.Auth = svc
	o.Access = nil
	s := New(o)
	r := svc.Gate(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/sherlock/ask", nil))
	if r == nil {
		t.Fatal("the gate refused a request with sign-in off")
	}
	anon, ok := auth.SessionFrom(r.Context())
	if !ok {
		t.Fatal("no session with sign-in off")
	}
	text, failed := runMetricTool(t, s, clusters.LocalID, &anon, "query_metrics", map[string]any{"query": `node_load1`, "instant": true})
	if failed || !strings.Contains(text, "node-exporter-1") {
		t.Errorf("sign-in off, as the anonymous session: %s", text)
	}
	// An agent on its own, with no reader identity: the console itself too.
	reader, err := s.ReaderFor(context.Background(), clusters.LocalID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res := reader.Tools.Run(context.Background(), "query_metrics", json.RawMessage(`{"query":"node_load1","instant":true}`)); res.Error || !strings.Contains(res.Text, "node-exporter-1") {
		t.Errorf("sign-in off, an agent on its own: %s", res.Text)
	}
	// With sign-in on, a session that names nobody still reads nothing.
	nobody := auth.Session{ID: "s-1"}
	if text, failed := runMetricTool(t, on, clusters.LocalID, &nobody, "query_metrics", map[string]any{"query": `node_load1`}); !failed || !strings.Contains(text, "cannot be asked") {
		t.Errorf("sign-in on, nobody: %s", text)
	}
}

// On a store several clusters share, the cluster's label is forced on
// every query, for everyone.
func TestTheMetricToolsForceTheClusterLabel(t *testing.T) {
	st := newToolStore(t, "cluster=east")
	s, _ := metricToolServer(t, nil, metrics.Source{Kind: metrics.KindDirect, Address: st.srv.URL, ClusterLabel: "cluster", ClusterValue: "east"})
	ops := toolSession("ops@corp.example")
	text, failed := runMetricTool(t, s, clusters.LocalID, &ops, "query_metrics", map[string]any{"query": `sum(shop_orders_total)`, "instant": true})
	if failed || !strings.Contains(text, `"series"`) {
		t.Errorf("%s", text)
	}
	if got := st.last(); !strings.Contains(got, `cluster=~"east"`) {
		t.Errorf("the cluster's label is not forced: %s", got)
	}
	if text, failed := runMetricTool(t, s, clusters.LocalID, &ops, "query_metrics", map[string]any{"query": `shop_orders_total{cluster="west"}`}); !failed || !strings.Contains(text, "for the cluster east only") {
		t.Errorf("another cluster: %s", text)
	}
}

// Nothing is asked of a cluster whose connection is not running, when
// what the person may see cannot be asked, with metrics off, or with no
// source; the option hides application metrics from the tools.
func TestTheMetricToolsSayWhyTheyCannotAsk(t *testing.T) {
	st := newToolStore(t, "")
	hide := false
	s, local := metricToolServer(t, map[string]bool{"pods/": true}, metrics.Source{Kind: metrics.KindDirect, Address: st.srv.URL}, func(o *Options) {
		o.HideAppMetrics = func(context.Context) bool { return hide }
	})
	viewer := toolSession("viewer@corp.example")
	ask := func(srv *Server, cluster, q string) (string, bool) {
		return runMetricTool(t, srv, cluster, &viewer, "query_metrics", map[string]any{"query": q})
	}
	if text, failed := ask(s, "gone", "shop_orders_total"); !failed || !strings.Contains(text, "not running") {
		t.Errorf("a stopped connection: %s", text)
	}
	local.away.Store(true)
	if text, failed := ask(s, clusters.LocalID, "shop_orders_total"); !failed || !strings.Contains(text, "Kubernetes could not be asked what you may see") {
		t.Errorf("a refused access review: %s", text)
	}
	local.away.Store(false)
	hide = true
	if text, failed := ask(s, clusters.LocalID, "shop_orders_total"); !failed || !strings.Contains(text, "application metrics are hidden from AI") {
		t.Errorf("the option on: %s", text)
	}
	hide = false
	if text, failed := ask(s, clusters.LocalID, "shop_orders_total"); failed {
		t.Errorf("the option off: %s", text)
	}
	o := s.opts
	o.Metrics = metrics.New(metrics.Options{Enabled: false})
	if text, failed := ask(New(o), clusters.LocalID, "shop_orders_total"); !failed || !strings.Contains(text, "metrics.enabled") {
		t.Errorf("metrics off: %s", text)
	}
	o.Metrics = metrics.New(metrics.Options{Enabled: true})
	if text, failed := ask(New(o), clusters.LocalID, "shop_orders_total"); !failed || !strings.Contains(text, "no metrics source") {
		t.Errorf("no source: %s", text)
	}
	o.Metrics = nil
	if text, failed := ask(New(o), clusters.LocalID, "shop_orders_total"); !failed || !strings.Contains(text, "reads no metrics") {
		t.Errorf("no metrics service: %s", text)
	}
	// Every refusal above was the console's: none reached the store.
	if n := st.count(); n != 1 {
		t.Errorf("%d queries reached the store, not the one allowed", n)
	}
}

// --- The tools that explain (Phase 14 M3, MX-15) ---

// explainStandIns are the statistics, the profiles and the backtest the
// console's parts give, as stand-ins that record what they were given.
type explainStandIns struct {
	mu        sync.Mutex
	ranked    []string
	backtests int
}

func (x *explainStandIns) Profile(context.Context, string, string, string, firetest.Object) (stats.Profile, bool, error) {
	return stats.Profile{}, false, nil
}

// Of answers a profile of every kind of object, whatever is asked.
func (x *explainStandIns) Of(_ context.Context, cluster string, obj firetest.Object) ([]stats.Profile, error) {
	return []stats.Profile{
		{Object: obj, Metric: "shop_orders_total", Kind: stats.ProfileNoisy},
		{Object: firetest.Object{Cluster: cluster, Kind: "Node", Name: "n1"}, Metric: "node_load1", Kind: stats.ProfileNoisy},
		{Object: firetest.Object{Cluster: cluster, Kind: "Deployment", Namespace: "kube-system", Name: "dns"}, Metric: "dns_requests_total", Kind: stats.ProfileNoisy},
	}, nil
}

func (x *explainStandIns) Watched(context.Context, string) (int, *profiles.Pass, error) {
	return 0, nil, nil
}

func (x *explainStandIns) observations() Observations {
	return Observations{
		Profiles: x,
		RankChanges: func(window, _ []metrics.Series, _ time.Duration) []stats.Change {
			x.mu.Lock()
			defer x.mu.Unlock()
			var out []stats.Change
			for _, s := range window {
				x.ranked = append(x.ranked, s.Labels["namespace"])
				out = append(out, stats.Change{Labels: s.Labels, Size: 5, Direction: stats.Up})
			}
			return out
		},
		Backtest: func(ctx context.Context, q firetest.Querier, spec firetest.Spec, _ firetest.Outcomes, _ time.Duration, _, to time.Time, _ time.Duration) (firetest.Result, error) {
			x.mu.Lock()
			x.backtests++
			x.mu.Unlock()
			_, err := q.Query(ctx, spec.Metric, to)
			return firetest.Result{Fired: 2, Followed: 1, MedianLead: 5 * time.Minute}, err
		},
	}
}

// The explaining tools see as the toolbox's reader, from the same review
// of their access the Scoper is built from: a namespace-bound person is
// refused another namespace's object, and a node, before anything is
// asked; reads only the profiles of objects they may see; and a
// signature's backtest is refused where it applies to a namespace they
// may not see. One who sees everything, and the console with sign-in
// off, read it all.
func TestTheExplainingToolsSeeAsThePerson(t *testing.T) {
	st := newToolStore(t, "")
	x := &explainStandIns{}
	sigs := signatures.New(signatures.Options{Store: signatures.NewMemory()})
	for _, form := range []string{
		"id: shop.orders\ntitle: Orders\napplies_to: Pod in namespace web\ndetector: invariant-break\nmetric: shop_orders_total\nfires: at once\nhold: 30m\npredicts: a lost order\noutcome: restarted\nwithin: 20m\nseverity: warning\n",
		"id: dns.requests\ntitle: DNS\napplies_to: Pod in namespace kube-system\ndetector: invariant-break\nmetric: dns_requests_total\nfires: at once\nhold: 30m\npredicts: a lost name\noutcome: restarted\nwithin: 20m\nseverity: warning\n",
	} {
		if _, err := sigs.Create(context.Background(), "", form, "ops@corp.example"); err != nil {
			t.Fatal(err)
		}
	}
	deny := map[string]bool{"pods/": true, "pods/kube-system": true, "nodes/": true, "persistentvolumes/": true}
	s, _ := metricToolServer(t, deny, metrics.Source{Kind: metrics.KindDirect, Address: st.srv.URL}, func(o *Options) {
		o.Observations = x.observations()
		o.Signatures = sigs
		// The store's last test says how often it scrapes, for the backtest.
		if err := o.Metrics.Repo().NoteTest(context.Background(), clusters.LocalID, 1, metrics.LastTest{OK: true, ScrapeIntervalSeconds: 30, RetentionSeconds: 3600}); err != nil {
			t.Fatal(err)
		}
	})
	viewer := toolSession("viewer@corp.example")
	sent := st.count()
	for _, c := range []struct {
		tool string
		in   map[string]any
		want string
	}{
		{"find_changes", map[string]any{"kind": "Pod", "namespace": "kube-system", "name": "dns"}, "its namespace kube-system is not one they may see"},
		{"find_changes", map[string]any{"kind": "Node", "name": "n1"}, "needs list nodes"},
		{"describe_metric", map[string]any{"kind": "Node", "name": "n1"}, "needs list nodes"},
		{"incident_timeline", map[string]any{}, "the cluster as a whole"},
		{"backtest_signature", map[string]any{"check": "dns.requests"}, "applies to the namespace kube-system"},
	} {
		if text, failed := runMetricTool(t, s, clusters.LocalID, &viewer, c.tool, c.in); !failed || !strings.Contains(text, c.want) {
			t.Errorf("%s %v: %v %s", c.tool, c.in, failed, text)
		}
	}
	if st.count() != sent || x.backtests != 0 {
		t.Errorf("a refusal reached the store or the backtest: %d queries, %d backtests", st.count()-sent, x.backtests)
	}
	// Their own namespace: read, and narrowed to it.
	text, failed := runMetricTool(t, s, clusters.LocalID, &viewer, "find_changes", map[string]any{"kind": "Pod", "namespace": "web", "name": "shop", "window": "20m"})
	if failed || !strings.Contains(text, "shop_orders_total") {
		t.Errorf("their own pod: %v %s", failed, text)
	}
	for _, ns := range x.ranked {
		if ns != "web" {
			t.Errorf("ranked a series of %s", ns)
		}
	}
	// The profiles of objects they may see only: the node's and kube-system's are left out.
	text, failed = runMetricTool(t, s, clusters.LocalID, &viewer, "describe_metric", map[string]any{"kind": "Deployment", "namespace": "web", "name": "shop"})
	if failed || !strings.Contains(text, "shop_orders_total") || strings.Contains(text, "node_load1") || strings.Contains(text, "dns_requests_total") {
		t.Errorf("the profiles they may see: %v %s", failed, text)
	}
	text, failed = runMetricTool(t, s, clusters.LocalID, &viewer, "backtest_signature", map[string]any{"check": "shop.orders"})
	if failed || !strings.Contains(text, `"fired":2`) || x.backtests != 1 || !strings.Contains(st.last(), `namespace=~"default|web"`) {
		t.Errorf("their own signature's backtest, narrowed to them: %v %s; sent %s", failed, text, st.last())
	}
	// One who sees everything: the node and kube-system.
	ops := toolSession("ops@corp.example")
	s2, _ := metricToolServer(t, nil, metrics.Source{Kind: metrics.KindDirect, Address: st.srv.URL}, func(o *Options) { o.Observations = x.observations() })
	text, failed = runMetricTool(t, s2, clusters.LocalID, &ops, "describe_metric", map[string]any{"kind": "Deployment", "namespace": "web", "name": "shop"})
	if failed || !strings.Contains(text, "shop_orders_total") {
		t.Errorf("a SuperAdmin: %v %s", failed, text)
	}
	if text, failed := runMetricTool(t, s2, clusters.LocalID, &ops, "find_changes", map[string]any{"kind": "Pod", "namespace": "kube-system", "name": "dns"}); failed {
		t.Errorf("a SuperAdmin, kube-system: %s", text)
	}
	// With sign-in off, the console itself; with sign-in on and no session, nothing.
	o := s2.opts
	o.Auth = nil
	if text, failed := runMetricTool(t, New(o), clusters.LocalID, nil, "find_changes", map[string]any{"kind": "Node", "name": "n1"}); failed {
		t.Errorf("sign-in off, a node: %s", text)
	}
	sent = st.count()
	if text, failed := runMetricTool(t, s2, clusters.LocalID, nil, "find_changes", map[string]any{"kind": "Pod", "namespace": "web", "name": "shop"}); !failed || !strings.Contains(text, "nobody to read") || st.count() != sent {
		t.Errorf("no session: %v %s", failed, text)
	}
	// Nothing wired: the tools say so.
	s3, _ := metricToolServer(t, nil, metrics.Source{Kind: metrics.KindDirect, Address: st.srv.URL})
	if text, failed := runMetricTool(t, s3, clusters.LocalID, &ops, "find_changes", map[string]any{"kind": "Pod", "namespace": "web", "name": "shop"}); !failed || !strings.Contains(text, "not wired") {
		t.Errorf("not wired: %v %s", failed, text)
	}
}

// mayObject reads the families as the scoping does.
func TestMayObject(t *testing.T) {
	a := fakeGrant{pods: false, nodes: true, ns: map[string]bool{"web": true}}
	for _, c := range []struct {
		o    firetest.Object
		want bool
	}{
		{firetest.Object{Kind: "Node", Name: "n1"}, true},
		{firetest.Object{Kind: "Cluster"}, false},
		{firetest.Object{Kind: "Deployment", Namespace: "web", Name: "shop"}, true},
		{firetest.Object{Kind: "PersistentVolumeClaim", Namespace: "web", Name: "data"}, true},
		{firetest.Object{Kind: "Pod", Namespace: "kube-system", Name: "dns"}, false},
		{firetest.Object{Kind: "Pod", Name: "nameless"}, false},
	} {
		if got := mayObject(a, c.o); got != c.want {
			t.Errorf("%+v: %v", c.o, got)
		}
	}
	if !mayObject(fakeGrant{pods: true}, firetest.Object{Kind: "Cluster"}) || mayObject(fakeGrant{pods: true}, firetest.Object{Kind: "Node", Name: "n1"}) {
		t.Error("every namespace is not list nodes")
	}
}

type fakeGrant struct {
	pods, nodes bool
	ns          map[string]bool
}

func (g fakeGrant) Cluster(r string) bool {
	if r == "nodes" {
		return g.nodes
	}
	return r == "pods" && g.pods
}

func (g fakeGrant) AllowNamespace(ns string) bool { return g.ns[ns] }
