package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
)

// --- The scoping of a person's metric queries, and the Metrics tabs (MX-06, MX-09) ---

// promRecorder is a store at a direct address that keeps every query it is
// asked and answers each range with one series.
type promRecorder struct {
	srv *httptest.Server
	mu  sync.Mutex
	qs  []string
}

func newPromRecorder(t *testing.T) *promRecorder {
	p := &promRecorder{}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if q := r.URL.Query().Get("query"); q != "" {
			p.mu.Lock()
			p.qs = append(p.qs, q)
			p.mu.Unlock()
		}
		for _, m := range r.URL.Query()["match[]"] {
			p.mu.Lock()
			p.qs = append(p.qs, "match "+m)
			p.mu.Unlock()
		}
		switch r.URL.Path {
		case "/api/v1/series":
			io.WriteString(w, `{"status":"success","data":[{"__name__":"engine_tasks_running","namespace":"web","pod":"shop"},{"__name__":"container_cpu_usage_seconds_total","namespace":"web","pod":"shop"}]}`)
		case "/api/v1/metadata":
			io.WriteString(w, `{"status":"success","data":{"engine_tasks_running":[{"type":"gauge","help":"Tasks this executor is running now","unit":""}]}}`)
		case "/api/v1/query_range":
			io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"pod":"shop","container":"app","mountpoint":"/"},"values":[[1764856200,"1"],[1764856290,"2"]]}]}}`)
		case "/api/v1/query":
			io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1764856200,"1"]}]}}`)
		case "/api/v1/status/buildinfo":
			io.WriteString(w, `{"status":"success","data":{"version":"3.12.0"}}`)
		case "/api/v1/targets":
			io.WriteString(w, `{"status":"success","data":{"activeTargets":[{"scrapeInterval":"30s"}]}}`)
		default:
			io.WriteString(w, `{"status":"success","data":{}}`)
		}
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *promRecorder) queries() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.qs
	p.qs = nil
	return out
}

// metricsSetup runs the console with the local cluster's source saved at
// the recorder's address (label/value on a shared store), a node with an
// address, and the fake authorizer refusing deny to every person.
func metricsSetup(t *testing.T, who string, deny map[string]bool, label, value string, mods ...func(*Options)) (*httptest.Server, *http.Client, *source, *promRecorder, *Options) {
	t.Helper()
	rec := newPromRecorder(t)
	repo := metrics.NewMemoryRepo()
	src := metrics.Source{Cluster: clusters.LocalID, Kind: metrics.KindDirect, Address: rec.srv.URL, ClusterLabel: label, ClusterValue: value}
	if err := src.Check(); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Save(context.Background(), src, 0); err != nil {
		t.Fatal(err)
	}
	var opts Options
	mods = append([]func(*Options){func(o *Options) { o.Metrics = metrics.New(metrics.Options{Enabled: true, Repo: repo}) }}, mods...)
	mods = append(mods, func(o *Options) { opts = *o })
	srv, c, _, _, local, _ := multiSetupWith(t, who, deny, mods...)
	local.Put(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "w-07"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeHostName, Address: "w-07"}, {Type: corev1.NodeInternalIP, Address: "192.0.2.17"}}}})
	return srv, c, local, rec, &opts
}

func askMetrics(t *testing.T, c *http.Client, url string) (int, metricChartsView, string) {
	t.Helper()
	resp, body := send(t, c, http.MethodGet, url, "")
	var v metricChartsView
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
	}
	return resp.StatusCode, v, body
}

// Only the viewer's namespace web (and nothing cluster-wide but what deny
// leaves): pods everywhere and in the other namespaces are refused.
var viewerOfWeb = map[string]bool{"pods/": true, "pods/default": true, "pods/kube-system": true}

// A SuperAdmin's queries go as the catalogue writes them: they see
// everything, so nothing is added.
func TestASuperAdminsMetricQueriesGoWhole(t *testing.T) {
	srv, admin, _, rec, _ := metricsSetup(t, "ops@corp.example", nil, "", "")
	code, v, body := askMetrics(t, admin, srv.URL+"/api/v1/metrics/pods/web/shop?window=1h")
	if code != http.StatusOK || v.State != MetricsReady || len(v.Charts) != 4 || !v.MaySetSource {
		t.Fatalf("%d %s", code, body)
	}
	for _, c := range v.Charts {
		if c.State != metrics.ChartReady || len(c.Series) == 0 || len(c.Queries) == 0 {
			t.Errorf("%s: %+v", c.Key, c)
		}
	}
	if v.Window == nil || v.Window.Span != "1h" || v.Window.StepSeconds != 30 || v.Window.RateSeconds != 120 {
		t.Errorf("the window: %+v", v.Window)
	}
	sent := rec.queries()
	if len(sent) != 8 {
		t.Fatalf("sent %d queries: %v", len(sent), sent)
	}
	for _, q := range sent {
		if strings.Contains(q, `namespace=~`) || strings.Contains(q, "cluster") {
			t.Errorf("a SuperAdmin's query was narrowed: %s", q)
		}
	}
	// A node's charts, the same.
	if code, v, body := askMetrics(t, admin, srv.URL+"/api/v1/metrics/nodes/w-07"); code != http.StatusOK || v.State != MetricsReady || len(v.Charts) != 7 {
		t.Fatalf("the node: %d %s", code, body)
	}
	for _, q := range rec.queries() {
		if strings.Contains(q, "node_") && !strings.Contains(q, "kube_node_") && !strings.Contains(q, `instance=~"192\\.0\\.2\\.17:[0-9]+"`) {
			t.Errorf("node exporter's series not by the node's address: %s", q)
		}
	}
}

// A viewer of one namespace: every query sent carries the namespace
// matcher where it does not name the namespace itself, the node's own
// series only from the exporters' namespaces; another namespace's pod is
// refused before anything is sent.
func TestAViewersMetricQueriesCarryTheirNamespace(t *testing.T) {
	srv, _, _, rec, _ := metricsSetup(t, "ops@corp.example", viewerOfWeb, "", "")
	viewer := signIn(t, srv, "viewer@corp.example")
	code, v, body := askMetrics(t, viewer, srv.URL+"/api/v1/metrics/nodes/w-07")
	if code != http.StatusOK || v.State != MetricsReady || v.MaySetSource {
		t.Fatalf("%d %s", code, body)
	}
	sent := rec.queries()
	if len(sent) == 0 {
		t.Fatal("nothing was sent")
	}
	requested := 0
	for _, q := range sent {
		switch {
		case strings.Contains(q, "kube_pod_container_resource_requests"):
			requested++
			if !strings.Contains(q, `namespace=~"web"`) {
				t.Errorf("the pods' requests on the node, not narrowed to web: %s", q)
			}
		case strings.Contains(q, "node_") || strings.Contains(q, "kube_node_"):
			if !strings.Contains(q, `namespace=~"kube-system|web|"`) {
				t.Errorf("a node's series not read from its exporters' namespaces: %s", q)
			}
		default:
			t.Errorf("a query not of the node's charts: %s", q)
		}
	}
	if requested != 2 {
		t.Errorf("the requests of the pods on the node were asked %d times", requested)
	}
	// Its own pod: the query names web, which it may see, and goes so.
	if code, v, body := askMetrics(t, viewer, srv.URL+"/api/v1/metrics/pods/web/shop"); code != http.StatusOK || v.State != MetricsReady {
		t.Fatalf("its pod: %d %s", code, body)
	}
	for _, q := range rec.queries() {
		if !strings.Contains(q, `namespace="web"`) {
			t.Errorf("its pod's query: %s", q)
		}
	}
	// Another namespace's pod: its drawer is refused, and nothing sent.
	if resp, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/metrics/pods/kube-system/dns", ""); resp.StatusCode != http.StatusForbidden {
		t.Errorf("another namespace's pod: %s %s", resp.Status, body)
	}
	// A workload and a claim there, whose drawers Kubernetes allows: the
	// scoping refuses every query, which says why.
	for _, path := range []string{"workloads/deployments/kube-system/coredns", "claims/kube-system/data"} {
		code, v, body := askMetrics(t, viewer, srv.URL+"/api/v1/metrics/"+path)
		if code != http.StatusOK || v.State != MetricsRefused || v.Message != "You may not see the namespace kube-system" {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	if sent := rec.queries(); len(sent) != 0 {
		t.Errorf("sent for what the viewer may not see: %v", sent)
	}
}

// One who may not list nodes asks a node's charts: each is refused, saying
// the right it needs, and none of the node's own series is asked.
func TestOneWhoMayNotListNodesIsToldTheRight(t *testing.T) {
	deny := map[string]bool{"nodes/": true}
	for k := range viewerOfWeb {
		deny[k] = true
	}
	srv, _, _, rec, _ := metricsSetup(t, "ops@corp.example", deny, "", "")
	viewer := signIn(t, srv, "viewer@corp.example")
	code, v, body := askMetrics(t, viewer, srv.URL+"/api/v1/metrics/nodes/w-07")
	if code != http.StatusOK || v.State != MetricsRefused || !strings.Contains(v.Message, "list nodes") {
		t.Fatalf("%d %s", code, body)
	}
	for _, c := range v.Charts {
		if c.State != metrics.ChartRefused || !strings.Contains(c.Message, "list nodes") || len(c.Queries) != 0 {
			t.Errorf("%s: %+v", c.Key, c)
		}
	}
	for _, q := range rec.queries() {
		if strings.Contains(q, "node_") || !strings.Contains(q, `namespace=~"web"`) {
			t.Errorf("sent: %s", q)
		}
	}
}

// On a store several clusters share, every query carries the cluster's
// label, the SuperAdmin's too, and the source's test is narrowed so.
func TestASharedStoreGetsTheClustersLabel(t *testing.T) {
	srv, admin, _, rec, _ := metricsSetup(t, "ops@corp.example", nil, "cluster", "east")
	if code, v, body := askMetrics(t, admin, srv.URL+"/api/v1/metrics/claims/web/data"); code != http.StatusOK || v.State != MetricsReady {
		t.Fatalf("%d %s", code, body)
	}
	if code, v, body := askMetrics(t, admin, srv.URL+"/api/v1/metrics/workloads/statefulsets/web/db?window=24h"); code != http.StatusOK || v.State != MetricsReady || v.Window.StepSeconds != 360 {
		t.Fatalf("%d %s", code, body)
	}
	sent := rec.queries()
	if len(sent) != 3+8 {
		t.Errorf("sent %d", len(sent))
	}
	for _, q := range sent {
		if strings.Count(q, `cluster=~"east"`) != strings.Count(q, "{") {
			t.Errorf("a selector without the cluster's label: %s", q)
		}
	}
	// The source's test: its queries are narrowed as a person's are.
	resp, body := send(t, admin, http.MethodPost, srv.URL+"/api/v1/admin/metrics/sources/local/test", `{"kind":"direct","address":"`+rec.srv.URL+`","clusterLabel":"cluster","clusterLabelValue":"west"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the test: %s %s", resp.Status, body)
	}
	tested := strings.Join(rec.queries(), "\n")
	if !strings.Contains(tested, `count(up{cluster=~"west"})`) || strings.Contains(tested, "east") {
		t.Errorf("the source's test, as sent:\n%s", tested)
	}
}

// A stopped connection: the scoping refuses, saying so, and the tab with
// it; nothing is sent.
func TestAStoppedConnectionRefusesMetricQueries(t *testing.T) {
	_, admin, _, rec, opts := metricsSetup(t, "ops@corp.example", nil, "", "")
	s := New(*opts)
	_, err := s.MetricsScoperFor(context.Background(), "gone", kube.Person{User: "viewer@corp.example"}, metrics.Source{Kind: metrics.KindDirect})
	var mr *MetricsRefusal
	if !errors.As(err, &mr) || mr.Status != http.StatusServiceUnavailable || !strings.Contains(mr.Message, "is not running") {
		t.Fatalf("a stopped connection: %v", err)
	}
	if _, err := s.MetricsScoperFor(context.Background(), "gone", kube.Person{}, metrics.Source{Kind: metrics.KindDirect}); !errors.As(err, &mr) {
		t.Errorf("the console itself on a stopped connection: %v", err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	_ = admin
	c := signIn(t, srv, "ops@corp.example")
	if resp, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/clusters/gone/metrics/nodes/w-07", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown cluster: %s %s", resp.Status, body)
	}
	if sent := rec.queries(); len(sent) != 0 {
		t.Errorf("sent: %v", sent)
	}
}

// When Kubernetes cannot be asked what the person may see, nothing is
// sent: the tab says why.
func TestARefusedAccessReviewSendsNothing(t *testing.T) {
	srv, _, local, rec, _ := metricsSetup(t, "ops@corp.example", viewerOfWeb, "", "")
	viewer := signIn(t, srv, "viewer@corp.example")
	local.away.Store(true)
	resp, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/metrics/nodes/w-07", "")
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "Kubernetes could not be asked what you may see") {
		t.Errorf("%s %s", resp.Status, body)
	}
	if sent := rec.queries(); len(sent) != 0 {
		t.Errorf("sent: %v", sent)
	}
	// With sign-in's person the console itself (no access cache), it
	// reads everything, and asks nobody.
	srv2, _, _, rec2, _ := metricsSetup(t, "ops@corp.example", nil, "", "", func(o *Options) { o.Access = nil })
	c2 := signIn(t, srv2, "viewer@corp.example")
	if code, v, body := askMetrics(t, c2, srv2.URL+"/api/v1/metrics/nodes/w-07"); code != http.StatusOK || v.State != MetricsReady {
		t.Fatalf("the console itself: %d %s", code, body)
	}
	for _, q := range rec2.queries() {
		if strings.Contains(q, "namespace=~") {
			t.Errorf("the console itself was narrowed: %s", q)
		}
	}
}

// With metrics off or no source, the tab says so and nothing is asked;
// a window that is not one is refused.
func TestTheMetricsTabWithoutASource(t *testing.T) {
	srv, admin, _, rec, _ := metricsSetup(t, "ops@corp.example", nil, "", "", func(o *Options) { o.Metrics = metrics.New(metrics.Options{Enabled: false}) })
	if code, v, body := askMetrics(t, admin, srv.URL+"/api/v1/metrics/pods/web/shop"); code != http.StatusOK || v.State != MetricsOff || !strings.Contains(v.Message, "metrics.enabled") {
		t.Errorf("off: %d %s", code, body)
	}
	srv2, admin2, _, _, _ := metricsSetup(t, "ops@corp.example", nil, "", "", func(o *Options) { o.Metrics = metrics.New(metrics.Options{Enabled: true}) })
	if code, v, body := askMetrics(t, admin2, srv2.URL+"/api/v1/metrics/pods/web/shop"); code != http.StatusOK || v.State != MetricsNoSource || len(v.Charts) != 0 {
		t.Errorf("no source: %d %s", code, body)
	}
	if sent := rec.queries(); len(sent) != 0 {
		t.Errorf("sent: %v", sent)
	}
	srv3, admin3, _, _, _ := metricsSetup(t, "ops@corp.example", nil, "", "")
	for _, q := range []string{"?window=2h", "?start=2026-12-01T00:00:00Z&end=2026-12-01T00:01:00Z", "?start=yesterday&end=now"} {
		if resp, body := send(t, admin3, http.MethodGet, srv3.URL+"/api/v1/metrics/pods/web/shop"+q, ""); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %s %s", q, resp.Status, body)
		}
	}
	end := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	q := "?start=" + end.Add(-30*time.Minute).Format(time.RFC3339) + "&end=" + end.Format(time.RFC3339)
	if code, v, body := askMetrics(t, admin3, srv3.URL+"/api/v1/metrics/pods/web/shop"+q); code != http.StatusOK || v.Window.Span != "" || !v.Window.End.Equal(end) {
		t.Errorf("a narrowed window: %d %s", code, body)
	}
	if resp, body := send(t, admin3, http.MethodGet, srv3.URL+"/api/v1/metrics/workloads/services/web/shop", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a Service as a workload: %s %s", resp.Status, body)
	}
	if resp, body := send(t, admin3, http.MethodGet, srv3.URL+"/api/v1/metrics/nodes/nowhere", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("no such node: %s %s", resp.Status, body)
	}
}

// The scoper the server gives promscope's verdicts: the exporters of a
// direct source are where detection finds a Prometheus, and kube-system.
func TestTheStoreAsTheScopingSeesIt(t *testing.T) {
	_, _, local, _, _ := metricsSetup(t, "ops@corp.example", nil, "", "")
	local.Put(operatedService())
	st := metricsStoreOf(local, metrics.Source{Kind: metrics.KindDirect, ClusterLabel: "cluster", ClusterValue: "east"})
	if strings.Join(st.Exporters, ",") != "kube-system,monitoring" || st.ClusterLabel != "cluster" || st.Cluster != "east" {
		t.Errorf("direct: %+v", st)
	}
	if st := metricsStoreOf(local, metrics.Source{Kind: metrics.KindProxy, Namespace: "observability"}); strings.Join(st.Exporters, ",") != "kube-system,observability" {
		t.Errorf("proxy: %+v", st)
	}
	var _ = promscope.Store{}
}

// What a pod publishes beyond the catalogue is listed with its help text
// and charted when asked, narrowed to the viewer like every other query;
// a metric of the catalogue or an unknown kind is refused.
func TestAPodsApplicationMetrics(t *testing.T) {
	srv, _, _, rec, _ := metricsSetup(t, "ops@corp.example", viewerOfWeb, "", "")
	viewer := signIn(t, srv, "viewer@corp.example")
	resp, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/metrics/pods/web/shop/application", "")
	var v appMetricsView
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &v) != nil || v.State != MetricsReady || v.Application == nil {
		t.Fatalf("%s %s", resp.Status, body)
	}
	if v.Application.Total != 1 || v.Application.Metrics[0].Name != "engine_tasks_running" || v.Application.Metrics[0].Help != "Tasks this executor is running now" || v.Application.Metrics[0].Type != "gauge" {
		t.Errorf("the list: %+v", v.Application)
	}
	sent := rec.queries()
	if len(sent) != 1 || !strings.Contains(sent[0], `__name__!~"apiserver_.*`) || !strings.Contains(sent[0], `namespace="web",pod="shop"`) {
		t.Errorf("the series asked: %v", sent)
	}
	code, cv, body := askMetrics(t, viewer, srv.URL+"/api/v1/metrics/pods/web/shop/application/engine_tasks_running?type=gauge")
	if code != http.StatusOK || cv.State != MetricsReady || len(cv.Charts) != 1 || cv.Charts[0].Key != "app:engine_tasks_running" || cv.Charts[0].State != metrics.ChartReady {
		t.Fatalf("its chart: %d %s", code, body)
	}
	if sent := rec.queries(); len(sent) != 1 || sent[0] != `engine_tasks_running{namespace="web",pod="shop"}` {
		t.Errorf("the chart asked: %v", sent)
	}
	for _, path := range []string{"application/node_cpu_seconds_total", "application/engine_tasks_running?type=heatmap", "application/job:rate5m"} {
		if resp, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/metrics/pods/web/shop/"+path, ""); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %s %s", path, resp.Status, body)
		}
	}
	if resp, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/metrics/pods/kube-system/dns/application", ""); resp.StatusCode != http.StatusForbidden {
		t.Errorf("another namespace's pod: %s %s", resp.Status, body)
	}
	// A workload's, over its pods.
	if resp, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/metrics/workloads/statefulsets/web/shop/application", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, "engine_tasks_running") {
		t.Errorf("a workload's: %s %s", resp.Status, body)
	}
	if sent := rec.queries(); len(sent) != 1 || !strings.Contains(sent[0], `pod=~"shop-[0-9]+"`) {
		t.Errorf("a workload's series asked: %v", sent)
	}
}
