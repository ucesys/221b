package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/sherlock"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/watson"
)

// --- Sherlock answers with a chart (Phase 14; MX-09, MX-15) ---
//
// An answer keeps the chart of each query_metrics call over a window: the
// query as it ran, narrowed to the asker, and its window. The browser
// draws it by its answer and place, and the console reads its series
// again as the reader, never as the asker. Every name and value here is
// made up.

const chartStoreScript = `# The same counter in three namespaces, and node exporter's load.
history 1h
load 30s
  app_requests_total{namespace="web", pod="shop", job="shop"} 0+1x150
  app_requests_total{namespace="kube-system", pod="dns", job="dns"} 0+2x150
  app_requests_total{namespace="default", pod="batch-0", job="batch"} 0+3x150
  node_load1{namespace="monitoring", instance="192.0.2.11:9100", job="node-exporter", pod="node-exporter-1"} 0.5x150
`

// newChartStore is a simulated Prometheus of chartStoreScript that
// records the queries it is sent.
func newChartStore(t *testing.T) *toolStore {
	t.Helper()
	p, err := promsim.New(promsim.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Load("charts", chartStoreScript, time.Now().Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	st := &toolStore{}
	st.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query().Get("query"); q != "" {
			st.mu.Lock()
			st.sent = append(st.sent, q)
			st.mu.Unlock()
		}
		p.ServeHTTP(w, r)
	}))
	t.Cleanup(st.srv.Close)
	return st
}

// chartMetrics is the metrics service of a console whose local cluster
// reads st at a direct address, with no cache, so that every read is
// asked.
func chartMetrics(t *testing.T, st *toolStore, enabled bool) *metrics.Service {
	t.Helper()
	m := metrics.New(metrics.Options{Enabled: enabled, Limits: metrics.Limits{CacheFor: -1}})
	if st != nil {
		if _, err := m.Repo().Save(context.Background(), metrics.Source{Cluster: clusters.LocalID, Kind: metrics.KindDirect, Address: st.srv.URL}, 0); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// askedQueries is a question that has the simulated model call each
// query over 30 minutes, the last instant, one per round.
func askedQueries(instant string, queries ...string) string {
	var b strings.Builder
	b.WriteString("Show me")
	for _, q := range queries {
		in, _ := json.Marshal(map[string]any{"query": q, "window": "30m"})
		b.WriteString(" [[query_metrics " + string(in) + "]]")
	}
	if instant != "" {
		in, _ := json.Marshal(map[string]any{"query": instant, "instant": true})
		b.WriteString(" [[query_metrics " + string(in) + "]]")
	}
	return b.String()
}

// drawChart reads an answer's chart as c.
func drawChart(t *testing.T, c *http.Client, url string) (int, metricChartsView, string) {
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

// seriesNamesOf are the names of a drawn chart's lines.
func seriesNamesOf(v metricChartsView) []string {
	var out []string
	for _, c := range v.Charts {
		for _, s := range c.Series {
			out = append(out, s.Name)
		}
	}
	return out
}

// onlyWeb says a drawn chart has one series, web's: its counter grows by
// one every 30 s, the others' by two and three.
func onlyWeb(v metricChartsView) bool {
	if len(v.Charts) != 1 || len(v.Charts[0].Series) != 1 || len(v.Charts[0].Series[0].Points) == 0 {
		return false
	}
	for _, p := range v.Charts[0].Series[0].Points {
		if p.V < 0.033 || p.V > 0.034 {
			return false
		}
	}
	return true
}

// narrowTo binds every person of the console to the namespace web, as the
// fake authorizer answers them from now on.
func narrowTo(local *source) {
	local.accessMu.Lock()
	defer local.accessMu.Unlock()
	for _, k := range []string{"pods/", "pods/default", "pods/kube-system", "nodes/", "persistentvolumes/"} {
		local.deny[k] = true
	}
}

// An answer keeps the chart of each query_metrics call over a window, and
// the browser's view of it has no query as it ran. The chart is drawn by
// its answer and place, in the drawers' shape, read again through the
// reader's own Scoper: once the person may see only web, the same chart
// draws web's series alone, and a chart of another namespace is refused
// saying why, with nothing sent. A chart that is not in the answer, or not
// in the person's own conversation, is not drawn.
func TestAnAnswersChartIsDrawnAsTheReader(t *testing.T) {
	st := newChartStore(t)
	deny := map[string]bool{}
	srv, ops, _, _, local, svc, _, _ := sherlockConsole(t, "ops@corp.example", deny, nil, func(o *Options) { o.Metrics = chartMetrics(t, st, true) })
	enableSherlock(t, srv, ops, `{"clusters":{"local":true},"model":"claude-opus-5-5","dailyUSD":20,"monthlyUSD":200}`)
	byNamespace := `sum by (namespace) (rate(app_requests_total[5m]))`
	ofDNS := `rate(app_requests_total{namespace="kube-system",pod="dns"}[5m])`
	a := askAndRead(t, srv, ops, svc, askedQueries(`app_requests_total`, byNamespace, ofDNS, `nothing_here_total`, `rate(app_requests_total[5m]`))
	if a.Status != "done" || len(a.Steps) != 5 {
		t.Fatalf("the answer: %+v", a)
	}
	// Two charts: not the instant one, the one that matched nothing or
	// the one that did not parse.
	if len(a.Charts) != 2 || a.ChartsLeft != 0 {
		t.Fatalf("the answer's charts: %+v", a.Charts)
	}
	first, second := a.Charts[0], a.Charts[1]
	if first.Title != "app_requests_total" || first.About != "" || first.Query != byNamespace || first.Unit != metrics.UnitPerSec || first.Object != nil || first.StepSeconds != 8 || first.End.Sub(first.Start) != 30*time.Minute || first.Run != "" {
		t.Errorf("the first chart: %+v", first)
	}
	if second.Title != "app_requests_total" || second.About != "pod kube-system/dns" || second.Object == nil || *second.Object != (sherlock.Ref{Kind: "Pod", Namespace: "kube-system", Name: "dns"}) {
		t.Errorf("the second chart: %+v", second)
	}
	if _, raw := send(t, ops, http.MethodGet, srv.URL+"/api/v1/sherlock/conversation", ""); strings.Contains(raw, `"run"`) {
		t.Errorf("the conversation sent to the browser has the query as it ran: %s", raw)
	}
	charts := fmt.Sprintf("%s/api/v1/sherlock/charts/%d/", srv.URL, a.ID)

	// As the asker saw it: every namespace.
	code, v, body := drawChart(t, ops, charts+"0")
	if code != http.StatusOK || v.State != MetricsReady || len(v.Charts) != 1 || v.Kind != "answer" || v.Name != first.Title {
		t.Fatalf("drawn: %d %s", code, body)
	}
	c := v.Charts[0]
	if c.State != metrics.ChartReady || c.Unit != metrics.UnitPerSec || len(c.Queries) != 1 || c.Queries[0] != byNamespace || strings.Join(seriesNamesOf(v), ",") != "namespace=default,namespace=kube-system,namespace=web" {
		t.Errorf("the chart: %+v %v", c, seriesNamesOf(v))
	}
	if v.Window == nil || !v.Window.Start.Equal(first.Start) || !v.Window.End.Equal(first.End) || v.Window.StepSeconds != 8 {
		t.Errorf("the window: %+v", v.Window)
	}
	if code, v, body := drawChart(t, ops, charts+"1"); code != http.StatusOK || v.State != MetricsReady || strings.Join(seriesNamesOf(v), ",") != "value" {
		t.Errorf("the second, as the asker: %d %s", code, body)
	}

	// The same person, who may now see web alone: what they see now.
	narrowTo(local)
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, v, body = drawChart(t, ops, charts+"0")
		if onlyWeb(v) || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if v.State != MetricsReady || !onlyWeb(v) || v.Charts[0].Metrics[0] != "app_requests_total" {
		t.Fatalf("drawn for one of web: %s", body)
	}
	if sent := st.last(); !strings.Contains(sent, `namespace=~"web"`) || !strings.Contains(sent, "app_requests_total") {
		t.Errorf("the query sent for one of web: %s", sent)
	}
	sent := st.count()
	code, v, body = drawChart(t, ops, charts+"1")
	if code != http.StatusOK || v.State != MetricsRefused || !strings.Contains(v.Message, "kube-system") || len(v.Charts) != 1 || v.Charts[0].State != metrics.ChartRefused || len(v.Charts[0].Queries) != 0 {
		t.Errorf("another namespace's chart for one of web: %d %s", code, body)
	}
	if st.count() != sent {
		t.Errorf("a refused chart reached the store: %s", st.last())
	}

	// Nothing but the answer's own charts, by number.
	for path, want := range map[string]int{
		"2": http.StatusNotFound, "-1": http.StatusNotFound, "x": http.StatusBadRequest,
	} {
		if resp, body := send(t, ops, http.MethodGet, charts+path, ""); resp.StatusCode != want {
			t.Errorf("chart %s: %d %s", path, resp.StatusCode, body)
		}
	}
	if resp, body := send(t, ops, http.MethodGet, fmt.Sprintf("%s/api/v1/sherlock/charts/%d/0", srv.URL, a.ID-1), ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("the question's chart: %d %s", resp.StatusCode, body)
	}
	// Another person's session has its own conversation, without it.
	viewer := signIn(t, srv, "viewer@corp.example")
	if resp, body := send(t, viewer, http.MethodGet, charts+"0", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("another person drew it: %d %s", resp.StatusCode, body)
	}
	// Only a GET: the endpoint takes no query.
	if resp, _ := send(t, ops, http.MethodPost, charts+"0", `{"query":"node_load1"}`); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("a POST: %d", resp.StatusCode)
	}
	if st.count() != sent {
		t.Errorf("a refused read reached the store: %s", st.last())
	}
}

// With metrics off, a chart kept in an answer asks the store nothing and
// says why; with no source, it says so.
func TestAnAnswersChartWithMetricsOffAsksNothing(t *testing.T) {
	st := newChartStore(t)
	var o *Options
	srv, ops, _, _, _, svc, _, _ := sherlockConsole(t, "ops@corp.example", nil, nil, func(opts *Options) {
		opts.Metrics = chartMetrics(t, st, true)
		o = opts
	})
	enableSherlock(t, srv, ops, `{"clusters":{"local":true},"model":"claude-opus-5-5","dailyUSD":20,"monthlyUSD":200}`)
	a := askAndRead(t, srv, ops, svc, askedQueries("", `sum(rate(app_requests_total[5m]))`))
	if len(a.Charts) != 1 {
		t.Fatalf("the answer's charts: %+v", a)
	}
	sent := st.count()
	path := fmt.Sprintf("/api/v1/sherlock/charts/%d/0", a.ID)
	for _, tc := range []struct {
		name  string
		m     *metrics.Service
		state string
	}{
		{"off", chartMetrics(t, st, false), MetricsOff},
		{"no metrics at all", nil, MetricsOff},
		{"no source", chartMetrics(t, nil, true), MetricsNoSource},
	} {
		// The same console, the same Sherlock and sign-in, the metrics as named.
		other := *o
		other.Metrics = tc.m
		s2 := httptest.NewServer(New(other))
		code, v, body := drawChart(t, ops, s2.URL+path)
		s2.Close()
		if code != http.StatusOK || v.State != tc.state || len(v.Charts) != 0 || v.Message == "" {
			t.Errorf("%s: %d %s", tc.name, code, body)
		}
	}
	if st.count() != sent {
		t.Errorf("the store was asked: %s", st.last())
	}
}

// chartTeam is a console with cases, proposed changes and Sherlock, whose
// local cluster reads st.
func chartTeam(t *testing.T, st *toolStore, deny map[string]bool) (*httptest.Server, *http.Client, *source, *sherlock.Service, *cards.Store) {
	t.Helper()
	var cs *cards.Store
	srv, ops, _, _, local, svc, _, _ := sherlockConsole(t, "ops@corp.example", deny, nil, func(o *Options) {
		o.Metrics = chartMetrics(t, st, true)
		kinds := jobs.NewRegistry()
		js := jobs.New(jobs.Options{Kinds: kinds, Logger: quietLog()})
		t.Cleanup(js.Stop)
		cw := casework.New(casework.Options{Jobs: js, Logger: quietLog(), Audit: o.Audit})
		t.Cleanup(cw.Stop)
		kinds.Register(cw.Kind())
		cs = cards.New(cards.Options{Audit: o.Audit, Logger: quietLog(), Cluster: func(id string) (cards.ClusterInfo, bool) {
			return cards.ClusterInfo{Name: "Here"}, id == clusters.LocalID
		}})
		t.Cleanup(cs.Wait)
		o.Watson = watson.New(watson.Options{Audit: o.Audit, Logger: quietLog(), CheckEvery: 50 * time.Millisecond})
		o.Jobs, o.Casework, o.Cards = js, cw, cs
	})
	enableSherlock(t, srv, ops, `{"clusters":{"local":true},"model":"claude-opus-5-5","dailyUSD":20,"monthlyUSD":200}`)
	return srv, ops, local, svc, cs
}

// A case's and a proposed change's conversations are shared (SR-19): a
// chart one person's answer holds is drawn for another who reads it as
// that reader may see it, and refused to one who may not read the
// conversation.
func TestASharedAnswersChartIsDrawnAsEachReader(t *testing.T) {
	st := newChartStore(t)
	deny := map[string]bool{}
	srv, ops, local, svc, cs := chartTeam(t, st, deny)
	if r, b := send(t, ops, http.MethodPost, srv.URL+casework.Prefix, `{"title":"The shop answers slowly","cluster":"local","resource":"web/Pod/shop","priority":2}`); r.StatusCode != http.StatusCreated {
		t.Fatalf("open: %d %s", r.StatusCode, b)
	}
	id, err := cs.Propose(context.Background(), cards.Proposal{Agent: "troubleshooter", Source: cards.Source{Kind: cards.SourceCase, ID: "C-1", Label: "Case C-1"}, Cluster: clusters.LocalID, Title: "Scale the shop",
		Reasoning: "It is busy.", Actions: []cards.Action{{Kind: cards.KindKubectl, Args: map[string]any{"command": "kubectl -n web scale deployment shop --replicas=3"}, Impact: "more pods", Risk: "low"}}, Resolves: []string{"C-1"}})
	if err != nil {
		t.Fatal(err)
	}
	question := askedQueries("", `sum by (namespace) (rate(app_requests_total[5m]))`)
	body, _ := json.Marshal(map[string]string{"question": question})
	ops2 := signIn(t, srv, "ops2@corp.example")
	viewer := signIn(t, srv, "viewer@corp.example")
	for _, chat := range []string{srv.URL + casework.Prefix + "/C-1/sherlock", srv.URL + "/api/v1/aiops/proposals/" + id + "/sherlock"} {
		local.accessMu.Lock()
		clear(local.deny)
		local.accessMu.Unlock()
		if r, b := send(t, ops, http.MethodPost, chat+"/ask", string(body)); r.StatusCode != http.StatusAccepted {
			t.Fatalf("%s: ask: %d %s", chat, r.StatusCode, b)
		}
		svc.Wait()
		_, b := send(t, ops, http.MethodGet, chat+"/conversation", "")
		var conv sherlock.View
		_ = json.Unmarshal([]byte(b), &conv)
		if n := len(conv.Messages); n < 2 || len(conv.Messages[n-1].Charts) != 1 || strings.Contains(b, `"run"`) {
			t.Fatalf("%s: the conversation: %s", chat, b)
		}
		url := fmt.Sprintf("%s/charts/%d/0", chat, conv.Messages[len(conv.Messages)-1].ID)
		// Another who may read it, bound to web from now on: web's series.
		narrowTo(local)
		code, v, body := drawChart(t, ops2, url)
		if code != http.StatusOK || v.State != MetricsReady || !onlyWeb(v) {
			t.Errorf("%s: drawn for another reader of web: %d %s", chat, code, body)
		}
		if resp, body := send(t, viewer, http.MethodGet, url, ""); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: drawn for one who may not read it: %d %s", chat, resp.StatusCode, body)
		}
		if resp, body := send(t, ops2, http.MethodGet, fmt.Sprintf("%s/charts/%d/1", chat, conv.Messages[len(conv.Messages)-1].ID), ""); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: a chart the answer does not hold: %d %s", chat, resp.StatusCode, body)
		}
	}
}

// A Viewer of one namespace asks: the answer's chart keeps the query as
// it ran for them, narrowed to web, so that it is drawn with web's series
// alone, and still so once they may see more: an answer shows no more
// than its asker could see when it was given.
func TestAViewersChartKeepsWhatTheyCouldSee(t *testing.T) {
	st := newChartStore(t)
	deny := map[string]bool{}
	for k := range viewerOfWeb {
		deny[k] = true
	}
	srv, viewer, _, _, local, svc, _, _ := sherlockConsole(t, "viewer@corp.example", deny, nil, func(o *Options) { o.Metrics = chartMetrics(t, st, true) })
	ops := signIn(t, srv, "ops@corp.example")
	enableSherlock(t, srv, ops, `{"clusters":{"local":true},"model":"claude-opus-5-5","dailyUSD":20,"monthlyUSD":200}`)
	a := askAndRead(t, srv, viewer, svc, askedQueries("", `sum by (namespace) (rate(app_requests_total[5m]))`))
	if len(a.Charts) != 1 {
		t.Fatalf("the answer: %+v", a)
	}
	if asked := st.last(); !strings.Contains(asked, `namespace=~"web"`) || a.Charts[0].Query != `sum by (namespace) (rate(app_requests_total[5m]))` {
		t.Fatalf("the query the tool ran: %s; the chart: %+v", asked, a.Charts[0])
	}
	url := fmt.Sprintf("%s/api/v1/sherlock/charts/%d/0", srv.URL, a.ID)
	if code, v, body := drawChart(t, viewer, url); code != http.StatusOK || v.State != MetricsReady || !onlyWeb(v) {
		t.Fatalf("drawn for the viewer: %d %s", code, body)
	}
	// They may see every namespace now: the chart is still what they asked.
	local.accessMu.Lock()
	clear(local.deny)
	local.accessMu.Unlock()
	time.Sleep(600 * time.Millisecond)
	if code, v, body := drawChart(t, viewer, url); code != http.StatusOK || !onlyWeb(v) {
		t.Errorf("drawn once they may see more: %d %s", code, body)
	}
	if sent := st.last(); !strings.Contains(sent, `namespace=~"web"`) {
		t.Errorf("the query sent once they may see more: %s", sent)
	}
}
