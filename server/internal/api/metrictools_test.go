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
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/sim/promsim"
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
