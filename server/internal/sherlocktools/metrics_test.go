package sherlocktools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/scrub"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// The metric tools (MX-15, MX-08) read a simulated Prometheus here, with
// the design's fabric-drop scenario and a made-up application beside it;
// every name and value is made up, and the credentials are obvious fakes.

var metricsNow = time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)

// apps is an application's series in another namespace, one in the
// tools' own namespace whose labels hold a signed address and fake
// credentials, and node exporter's series in the stack's namespace.
const appsScript = `# Made-up applications for the metric tools' tests.
history 1h
meta billing_invoices_total counter Invoices billed.
meta app_requests_total counter Requests served.
meta node_load1 gauge 1m load average.
load 30s
  billing_invoices_total{namespace="billing", pod="billing-0", job="billing", instance="192.0.2.31:8080"} 0+1x150
  app_requests_total{namespace="analytics", pod="executor-0", job="executor", report="https://bucket.example.com/report.csv?X-Amz-Signature=FAKE0signature0123456789", dsn="postgres://app:FAKE-pass-0123@db.example.com/shop", api_token="FAKE0token0abcdef0123456789", bearer="Bearer FAKE0bearer0abcdefghijklmnopqrstuv", plain="kept-value"} 0+2x150
  node_load1{namespace="monitoring", instance="192.0.2.11:9100", job="node-exporter", pod="node-exporter-1"} 0.5x150
`

// metricsStore is a simulated Prometheus with the scenario and the
// applications, and a client of it.
func metricsStore(t *testing.T) *metrics.Client {
	t.Helper()
	p, err := promsim.New(promsim.Options{Now: func() time.Time { return metricsNow }})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start("fabric-drop", metricsNow.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := p.Load("apps", appsScript, metricsNow.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Cluster: "c", Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return metrics.NewClient(tr, metrics.Limits{CacheFor: -1}, nil, nil, func() time.Time { return metricsNow })
}

// metricsBox is a toolbox whose metrics are read with the grant given,
// and whether application metrics are hidden.
func metricsBox(t *testing.T, g promscope.Grant, hide bool) *Toolbox {
	t.Helper()
	sc, err := promscope.New(g, promscope.Store{Exporters: []string{"monitoring", "kube-system"}})
	if err != nil {
		t.Fatal(err)
	}
	client := metricsStore(t)
	return New(Console{
		Metrics: func(context.Context) (Metrics, error) {
			return Metrics{Client: client, Scoper: sc, Scrape: 30 * time.Second, Retention: 15 * 24 * time.Hour, Now: func() time.Time { return metricsNow }}, nil
		},
		HideAppMetrics: func(context.Context) bool { return hide },
	}, "c", auth.Session{}, false)
}

func call(t *testing.T, tb *Toolbox, name string, in map[string]any) (string, bool) {
	t.Helper()
	b, _ := json.Marshal(in)
	r := tb.Run(context.Background(), name, b)
	return r.Text, r.Error
}

// metricNames are the names list_metrics answered.
func metricNames(t *testing.T, text string) []string {
	t.Helper()
	var out struct {
		Metrics []metricEntry `json:"metrics"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	var names []string
	for _, m := range out.Metrics {
		names = append(names, m.Name)
	}
	return names
}

type queryAnswer struct {
	Window     map[string]string `json:"window"`
	Step       string            `json:"step"`
	ResultType string            `json:"resultType"`
	Total      int               `json:"total"`
	Note       string            `json:"note"`
	Series     []seriesSummary   `json:"series"`
}

func answerOf(t *testing.T, text string) queryAnswer {
	t.Helper()
	var a queryAnswer
	if err := json.Unmarshal([]byte(text), &a); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return a
}

// MX-15: asked as a person bound to one namespace, each tool returns only
// that namespace's series, and refuses what describes another or the
// cluster; one who sees every namespace gets them all.
func TestAMetricToolReturnsOnlyThePersonsSeries(t *testing.T) {
	viewer := metricsBox(t, promscope.Grant{Namespaces: []string{"analytics"}}, false)
	text, failed := call(t, viewer, "list_metrics", map[string]any{"name": "total", "window": "2h"})
	if failed {
		t.Fatal(text)
	}
	if got := strings.Join(metricNames(t, text), ","); got != "app_requests_total,fabric_connection_drops_total,kube_pod_container_status_restarts_total" {
		t.Errorf("the viewer's metrics: %s", got)
	}
	if strings.Contains(text, "billing") {
		t.Errorf("another namespace's series is listed: %s", text)
	}
	for _, in := range []map[string]any{{"namespace": "billing"}, {"namespace": "billing", "pod": "billing-0"}} {
		if text, failed := call(t, viewer, "list_metrics", in); !failed || !strings.Contains(text, "you may not see the namespace billing") {
			t.Errorf("%v: %v %s", in, failed, text)
		}
	}
	// A query that names no namespace is narrowed to the person's.
	text, failed = call(t, viewer, "query_metrics", map[string]any{"query": `sum by (namespace) (billing_invoices_total)`, "instant": true})
	if a := answerOf(t, text); failed || a.Total != 0 || !strings.Contains(a.Note, "No series matched") {
		t.Errorf("another namespace's series answered: %s", text)
	}
	text, failed = call(t, viewer, "query_metrics", map[string]any{"query": `count by (namespace) ({__name__=~".+_total"})`, "instant": true})
	if a := answerOf(t, text); failed || a.Total != 1 || a.Series[0].Labels["namespace"] != "analytics" {
		t.Errorf("a selector with no name reaches another namespace: %s", text)
	}
	for q, why := range map[string]string{
		`billing_invoices_total{namespace="billing"}`: "you may not see the namespace billing",
		`node_load1`:              "only people who may list nodes read them",
		`apiserver_request_total`: "only people who may see every namespace read them",
		`label_replace(up, "namespace", "analytics", "", "")`:       "may not write the label namespace",
		`sum(rate(fabric_connection_drops_total[5m])) + node_load1`: "only people who may list nodes read them",
	} {
		text, failed := call(t, viewer, "query_metrics", map[string]any{"query": q})
		if !failed || !strings.HasPrefix(text, "Refused: ") || !strings.Contains(text, why) {
			t.Errorf("%s: %v %s", q, failed, text)
		}
	}
	if text, failed := call(t, viewer, "query_metrics", map[string]any{"query": "sum(("}); !failed || !strings.HasPrefix(text, "Not a PromQL query") {
		t.Errorf("a query that does not parse: %s", text)
	}
	// One who may list nodes reads node exporter's from the stack's namespace.
	nodes := metricsBox(t, promscope.Grant{Namespaces: []string{"analytics"}, Nodes: true}, false)
	if text, failed := call(t, nodes, "query_metrics", map[string]any{"query": "node_load1", "instant": true}); failed || answerOf(t, text).Total != 1 {
		t.Errorf("node exporter's for one who may list nodes: %s", text)
	}
	all := metricsBox(t, promscope.Grant{All: true, Nodes: true, Volumes: true}, false)
	text, failed = call(t, all, "list_metrics", map[string]any{"name": "total", "window": "2h"})
	if failed || !strings.Contains(strings.Join(metricNames(t, text), ","), "billing_invoices_total") {
		t.Errorf("who sees every namespace: %s", text)
	}
}

// MX-15: every tool takes a time window, which ends now unless told; a
// window's answer is a summary and a few points, never the samples.
func TestAMetricToolAnswersForItsWindow(t *testing.T) {
	tb := metricsBox(t, promscope.Grant{Namespaces: []string{"analytics"}}, false)
	text, failed := call(t, tb, "query_metrics", map[string]any{"query": `fabric_connection_drops_total`, "window": "1h"})
	if failed {
		t.Fatal(text)
	}
	a := answerOf(t, text)
	if a.ResultType != "matrix" || a.Total != 6 || a.Window["end"] != "2026-12-01T15:00:00Z" || a.Window["start"] != "2026-12-01T14:00:00Z" || a.Step != "30s" {
		t.Fatalf("the window: %s", text)
	}
	top := a.Series[0]
	if top.Labels["pod"] != "executor-3" || top.Highest == nil || top.Highest.Value != 1 || top.Highest.At != "2026-12-01T14:30:00Z" {
		t.Errorf("the drop, first: %+v", top)
	}
	// Its shape: zero, the drop counted for twelve minutes, the restart, zero.
	var shape []string
	for _, v := range top.Chart.Values {
		if v == nil {
			shape = append(shape, "_")
		} else {
			shape = append(shape, strconv.FormatFloat(*v, 'f', -1, 64))
		}
	}
	if got := strings.Join(shape, ""); got != "000000000000111110000000" {
		t.Errorf("the drop's shape: %s", got)
	}
	for _, s := range a.Series {
		if s.Chart == nil || len(s.Chart.Values) != chartPoints || s.Points < 100 || s.Chart.From != "2026-12-01T14:00:00Z" || s.Chart.Every != "2m37s" {
			t.Errorf("%s: %d points summed up, shape %+v", s.Labels["pod"], s.Points, s.Chart)
		}
	}
	// A window in the past: before the drop, every executor at zero.
	text, _ = call(t, tb, "query_metrics", map[string]any{"query": `max(fabric_connection_drops_total)`, "end": "2026-12-01T14:20:00Z", "window": "30m"})
	if a := answerOf(t, text); a.Total != 1 || a.Series[0].Highest.Value != 0 || a.Window["end"] != "2026-12-01T14:20:00Z" {
		t.Errorf("before the drop: %s", text)
	}
	// Its value at a moment.
	text, _ = call(t, tb, "query_metrics", map[string]any{"query": `fabric_connection_drops_total{pod="executor-3"}`, "end": "2026-12-01T14:35:00Z", "instant": true})
	if a := answerOf(t, text); a.Total != 1 || a.Series[0].Value == nil || a.Series[0].Value.Value != 1 || a.Series[0].Chart != nil {
		t.Errorf("at a moment: %s", text)
	}
	// A long window widens the step; the window is held to its bounds.
	text, _ = call(t, tb, "query_metrics", map[string]any{"query": `up{pod="executor-0"}`, "window": "2d"})
	if a := answerOf(t, text); a.Step != "12m" {
		t.Errorf("two days: step %s", a.Step)
	}
	text, _ = call(t, tb, "query_metrics", map[string]any{"query": `up{pod="executor-0"}`, "window": "400d"})
	if a := answerOf(t, text); a.Window["length"] != "90d" || !strings.Contains(text, "The store keeps about 15d") {
		t.Errorf("a window past the bound and the store's reach: %s", text)
	}
	for _, in := range []map[string]any{{"end": "2026-12-02T00:00:00Z"}, {"end": "yesterday"}, {"window": "a while"}} {
		in["query"] = "up"
		if text, failed := call(t, tb, "query_metrics", in); !failed || !strings.Contains(text, "end") && !strings.Contains(text, "window") {
			t.Errorf("%v: %s", in, text)
		}
	}
	// list_metrics too: the series of a window, by object.
	text, failed = call(t, tb, "list_metrics", map[string]any{"namespace": "analytics", "pod": "executor-3", "window": "2h"})
	var list struct {
		Metrics []metricEntry `json:"metrics"`
	}
	_ = json.Unmarshal([]byte(text), &list)
	if failed || len(list.Metrics) == 0 {
		t.Fatalf("the pod's metrics: %s", text)
	}
	for _, m := range list.Metrics {
		if m.Name == "fabric_connection_drops_total" && (m.Type != "counter" || !strings.Contains(m.Help, "dropped on the fabric network") || m.Series != 1) {
			t.Errorf("what the metric means: %+v", m)
		}
		if got := m.Labels["pod"]; len(got) != 1 || got[0] != "executor-3" {
			t.Errorf("%s's pods: %v", m.Name, got)
		}
	}
	text, _ = call(t, tb, "list_metrics", map[string]any{"namespace": "analytics", "workload": "executor", "name": "fabric", "end": "2026-12-01T13:00:00Z", "window": "30m"})
	if got := metricNames(t, text); len(got) != 1 {
		t.Errorf("a workload's, an hour back: %v", got)
	}
	// A node's: those that name it, and node exporter's by its address.
	node := New(Console{
		API: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/clusters/c/nodes/w-01" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(`{"name":"w-01","internalIP":"192.0.2.11"}`))
		}),
		Metrics: tb.c.Metrics,
	}, "c", auth.Session{}, false)
	nodesBox := metricsBox(t, promscope.Grant{All: true, Nodes: true, Volumes: true}, false)
	node.c.Metrics = nodesBox.c.Metrics
	text, failed = call(t, node, "list_metrics", map[string]any{"node": "w-01", "window": "2h"})
	if got := strings.Join(metricNames(t, text), ","); failed || got != "kube_pod_info,node_load1" {
		t.Errorf("a node's metrics: %s (%s)", got, text)
	}
	node.c.API = http.NotFoundHandler()
	text, _ = call(t, node, "list_metrics", map[string]any{"node": "w-01", "window": "2h"})
	if got := strings.Join(metricNames(t, text), ","); got != "kube_pod_info" {
		t.Errorf("a node whose address is not known: %s", got)
	}
	if text, failed := call(t, tb, "list_metrics", map[string]any{}); !failed || !strings.Contains(text, "Name an object") {
		t.Errorf("nothing named: %s", text)
	}
	if text, failed := call(t, tb, "list_metrics", map[string]any{"pod": "executor-3"}); !failed || !strings.Contains(text, "namespace") {
		t.Errorf("a pod with no namespace: %s", text)
	}
	if text, failed := call(t, metricsBox(t, promscope.Grant{All: true, Nodes: true, Volumes: true}, true), "list_metrics", map[string]any{}); !failed || !strings.Contains(text, "Name an object") {
		t.Errorf("nothing named, with the option on: %s", text)
	}
}

// MX-08: what a metric tool returns is scrubbed: a label value that looks
// like a credential or a signed address is masked, the others are kept.
func TestWhatAMetricToolReturnsIsScrubbed(t *testing.T) {
	tb := metricsBox(t, promscope.Grant{Namespaces: []string{"analytics"}}, false)
	list, _ := call(t, tb, "list_metrics", map[string]any{"namespace": "analytics", "name": "app_requests"})
	query, _ := call(t, tb, "query_metrics", map[string]any{"query": `app_requests_total`})
	instant, _ := call(t, tb, "query_metrics", map[string]any{"query": `app_requests_total`, "instant": true})
	for what, text := range map[string]string{"list_metrics": list, "query_metrics": query, "an instant query": instant} {
		for _, secret := range []string{"FAKE0signature", "FAKE-pass", "FAKE0token", "FAKE0bearer"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s returns %s: %s", what, secret, text)
			}
		}
		if !strings.Contains(text, "kept-value") || !strings.Contains(text, scrub.Redacted) || !strings.Contains(text, "executor-0") {
			t.Errorf("%s masks what it should not, or nothing: %s", what, text)
		}
	}
	labels := maskLabels(map[string]string{
		"__name__": "x_total", "url": "https://store.example.com/f?sv=2024-01-01&sig=FAKE", "link": "https://example.com/a?page=2",
		"jwt": "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJmYWtlIn0.ZmFrZXNpZ25hdHVyZQ", "secret_name": "anything", "pod": "web-0",
	})
	if labels["url"] != scrub.Redacted || labels["jwt"] != scrub.Redacted || labels["secret_name"] != scrub.Redacted {
		t.Errorf("not masked: %v", labels)
	}
	if labels["link"] != "https://example.com/a?page=2" || labels["pod"] != "web-0" || labels["__name__"] != "x_total" {
		t.Errorf("masked: %v", labels)
	}
}

// MX-08: with the option on, a tool refuses an application metric and
// answers for a catalogue one; off, as built in, it answers for both.
func TestTheOptionHidesApplicationMetrics(t *testing.T) {
	hidden := metricsBox(t, promscope.Grant{All: true, Nodes: true, Volumes: true}, true)
	for _, q := range []string{
		`fabric_connection_drops_total`,
		`sum(rate(fabric_connection_drops_total[5m]))`,
		`{namespace="analytics"}`,
		`{__name__=~"kube_.+"}`,
		`kube_pod_info * on (pod) group_left app_requests_total`,
	} {
		text, failed := call(t, hidden, "query_metrics", map[string]any{"query": q})
		if !failed || !strings.Contains(text, ErrAppMetricsHidden.Error()) {
			t.Errorf("%s: %v %s", q, failed, text)
		}
	}
	text, failed := call(t, hidden, "query_metrics", map[string]any{"query": `sum by (pod) (kube_pod_container_status_restarts_total{namespace="analytics"})`, "window": "1h"})
	if failed || answerOf(t, text).Total != 6 {
		t.Errorf("a catalogue metric: %s", text)
	}
	text, failed = call(t, hidden, "list_metrics", map[string]any{"namespace": "analytics", "window": "2h"})
	if got := strings.Join(metricNames(t, text), ","); failed || got != "kube_pod_container_status_restarts_total,kube_pod_info" {
		t.Errorf("listed with the option on: %s (%s)", got, text)
	}
	if !strings.Contains(text, `__name__=~\"container_.*|kube_.*|kubelet_.*|machine_.*|node_.*\"`) || !strings.Contains(text, `"selectors"`) {
		t.Errorf("the selector does not ask for the catalogue's alone: %s", text)
	}
	shown := metricsBox(t, promscope.Grant{All: true, Nodes: true, Volumes: true}, false)
	if text, failed := call(t, shown, "query_metrics", map[string]any{"query": `fabric_connection_drops_total`}); failed || answerOf(t, text).Total != 6 {
		t.Errorf("an application metric with the option off: %s", text)
	}
	for _, name := range []string{"node_load1", "kube_pod_info", "kubelet_volume_stats_used_bytes", "container_memory_working_set_bytes", "machine_cpu_cores"} {
		if !catalogueName(name) {
			t.Errorf("%s is the catalogue's", name)
		}
	}
	for _, name := range []string{"kubeproxy_sync_proxy_rules_duration_seconds", "up", "fabric_connection_drops_total", "apiserver_request_total", "nodejs_heap_size_used_bytes"} {
		if catalogueName(name) {
			t.Errorf("%s is not the catalogue's", name)
		}
	}
}

// With no store, or none to narrow the query to its asker, nothing is
// asked and the tool says why.
func TestNoMetricQueryWithoutAStoreAndAScoper(t *testing.T) {
	client := metricsStore(t)
	for what, c := range map[string]Console{
		"no metrics": {},
		"no source":  {Metrics: func(context.Context) (Metrics, error) { return Metrics{}, metrics.ErrNoSource }},
		"refused": {Metrics: func(context.Context) (Metrics, error) {
			return Metrics{}, errors.New("there is nobody to read the metrics as")
		}},
		"no scoper":    {Metrics: func(context.Context) (Metrics, error) { return Metrics{Client: client}, nil }},
		"metrics off ": {Metrics: func(context.Context) (Metrics, error) { return Metrics{}, metrics.ErrDisabled }},
	} {
		tb := New(c, "c", auth.Session{}, false)
		for _, tool := range []string{"list_metrics", "query_metrics"} {
			text, failed := call(t, tb, tool, map[string]any{"query": "up", "namespace": "analytics"})
			if !failed || !strings.Contains(text, "metrics") {
				t.Errorf("%s, %s: %v %s", what, tool, failed, text)
			}
		}
	}
}
