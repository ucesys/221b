package sim

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/sim/promsim"
)

func newPromSim(t *testing.T, o Options) (*Sim, *promsim.Prometheus, string) {
	t.Helper()
	now := time.Date(2026, 11, 30, 9, 10, 0, 0, time.UTC)
	o.Now = func() time.Time { return now }
	p, err := promsim.New(promsim.Options{Now: o.Now})
	if err != nil {
		t.Fatal(err)
	}
	o.Prometheus = p
	s, srv := newServer(t, o)
	return s, p, srv.URL
}

func fetch(t *testing.T, method, u string, body io.Reader) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, u, body)
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestPrometheusThroughServiceProxy: the names the API server's service
// proxy takes, and its refusals, as a real one answered each of them.
func TestPrometheusThroughServiceProxy(t *testing.T) {
	_, _, base := newPromSim(t, Options{Nodes: 4, Pods: 20})
	path := func(id string) string {
		return base + "/api/v1/namespaces/monitoring/services/" + id + "/proxy/api/v1/query?query=1"
	}
	for _, tc := range []struct {
		id   string
		code int
		has  string
	}{
		{"kube-prometheus-stack-prometheus:9090", 200, `"resultType":"scalar"`},
		{"kube-prometheus-stack-prometheus:http-web", 200, `"resultType":"scalar"`},
		{"http:kube-prometheus-stack-prometheus:9090", 200, `"resultType":"scalar"`},
		{":kube-prometheus-stack-prometheus:9090", 200, `"resultType":"scalar"`},
		{"http:kube-prometheus-stack-prometheus:http-web", 200, `"resultType":"scalar"`},
		{"prometheus-operated:9090", 200, `"resultType":"scalar"`},
		{"prometheus-operated:http-web", 200, `"resultType":"scalar"`},
		// The ports have names, so a name with no port reaches none.
		{"kube-prometheus-stack-prometheus", 503, `no endpoints available for service \"kube-prometheus-stack-prometheus\"`},
		{"kube-prometheus-stack-prometheus:", 503, `no endpoints available for service \"kube-prometheus-stack-prometheus:\"`},
		{"https:kube-prometheus-stack-prometheus:9090", 503, "tls: first record does not look like a TLS handshake"},
		{"tcp:kube-prometheus-stack-prometheus:9090", 400, `invalid service request \"tcp:kube-prometheus-stack-prometheus:9090\"`},
		{"http:kube-prometheus-stack-prometheus", 404, `services \"http\" not found`},
		{"kube-prometheus-stack-prometheus:9091", 503, `no service port 9091 found for service \"kube-prometheus-stack-prometheus\"`},
		{"a:b:c:d", 400, "invalid service request"},
		{"no-such:9090", 404, `services \"no-such\" not found`},
		// The config reloader's port answers, but serves no API.
		{"kube-prometheus-stack-prometheus:8080", 404, "404 page not found"},
		{"kube-prometheus-stack-prometheus:reloader-web", 404, "404 page not found"},
	} {
		code, body := fetch(t, "GET", path(tc.id), nil)
		if code != tc.code || !strings.Contains(body, tc.has) {
			t.Errorf("%s: %d %s, want %d with %q", tc.id, code, body, tc.code, tc.has)
		}
	}
	// A Service of another namespace, or with no Prometheus behind it.
	code, body := fetch(t, "GET", base+"/api/v1/namespaces/web/services/frontend:80/proxy/api/v1/query?query=1", nil)
	if code != 503 && code != 404 {
		t.Errorf("another Service: %d %s", code, body)
	}
	// POST with a form, as a client sends a long query.
	code, body = fetch(t, "POST", base+"/api/v1/namespaces/monitoring/services/kube-prometheus-stack-prometheus:9090/proxy/api/v1/query", strings.NewReader(url.Values{"query": {"2"}}.Encode()))
	if code != 200 || !strings.Contains(body, `"2"`) {
		t.Errorf("POST: %d %s", code, body)
	}
}

// TestServiceProxyAsTheRoleAllows: with a Role naming one form of the
// Service, the console may use that form only; with no Role, none.
func TestServiceProxyAsTheRoleAllows(t *testing.T) {
	_, _, base := newPromSim(t, Options{Nodes: 4, Pods: 20})
	allow := func(body string) {
		resp, err := http.Post(base+"/sim/prometheus/proxy", "application/json", strings.NewReader(body))
		if err != nil || resp.StatusCode != http.StatusNoContent {
			t.Fatalf("setting the proxy: %v %v", err, resp.Status)
		}
		resp.Body.Close()
	}
	q := func(id string) (int, string) {
		return fetch(t, "GET", base+"/api/v1/namespaces/monitoring/services/"+id+"/proxy/api/v1/status/buildinfo", nil)
	}
	allow(`{"names": ["kube-prometheus-stack-prometheus:9090"]}`)
	if code, _ := q("kube-prometheus-stack-prometheus:9090"); code != 200 {
		t.Fatalf("the named form: %d", code)
	}
	code, body := q("kube-prometheus-stack-prometheus:http-web")
	if code != 403 || !strings.Contains(body, `cannot get resource \"services/proxy\" in API group \"\" in the namespace \"monitoring\"`) || !strings.Contains(body, `"reason":"Forbidden"`) {
		t.Fatalf("another form: %d %s", code, body)
	}
	// The Role grants get: a POST through the proxy is create, refused.
	code, body = fetch(t, "POST", base+"/api/v1/namespaces/monitoring/services/kube-prometheus-stack-prometheus:9090/proxy/api/v1/query", strings.NewReader("query=1"))
	if code != 403 || !strings.Contains(body, `cannot create resource \"services/proxy\"`) {
		t.Fatalf("POST with the Role: %d %s", code, body)
	}
	allow(`{"names": []}`)
	if code, _ := q("kube-prometheus-stack-prometheus:9090"); code != 403 {
		t.Fatalf("with no Role: %d", code)
	}
	allow(`{}`)
	if code, _ := q("kube-prometheus-stack-prometheus:http-web"); code != 200 {
		t.Fatalf("every name again: %d", code)
	}
}

// TestServiceProxyFollowsTheAPIServer: a token the API server wants, and
// an API server that is down, reach the proxy too.
func TestServiceProxyFollowsTheAPIServer(t *testing.T) {
	s, _, base := newPromSim(t, Options{Nodes: 4, Pods: 20})
	u := base + "/api/v1/namespaces/monitoring/services/kube-prometheus-stack-prometheus:9090/proxy/api/v1/query?query=1"
	s.mu.Lock()
	s.token = "fake-token"
	s.mu.Unlock()
	if code, _ := fetch(t, "GET", u, nil); code != 401 {
		t.Fatalf("without the token: %d", code)
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", "Bearer fake-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("with the token: %v %v", err, resp.Status)
	}
	resp.Body.Close()
	s.mu.Lock()
	s.token, s.down = "", true
	s.mu.Unlock()
	if resp, err := http.Get(u); err == nil {
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatal("answered while the API server was down")
		}
	}
}

// TestPrometheusStackObjects: what detection reads, labelled as
// kube-prometheus-stack and the Prometheus Operator label them.
func TestPrometheusStackObjects(t *testing.T) {
	_, _, base := newPromSim(t, Options{Nodes: 4, Pods: 20})
	var svc struct {
		Metadata struct {
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
		Spec struct {
			Selector map[string]string `json:"selector"`
			Ports    []struct {
				Name string `json:"name"`
				Port int    `json:"port"`
			} `json:"ports"`
		} `json:"spec"`
	}
	_, body := fetch(t, "GET", base+"/api/v1/namespaces/monitoring/services/kube-prometheus-stack-prometheus", nil)
	json.Unmarshal([]byte(body), &svc)
	for k, v := range map[string]string{"app": "kube-prometheus-stack-prometheus", "release": "kube-prometheus-stack", "app.kubernetes.io/part-of": "kube-prometheus-stack", "app.kubernetes.io/managed-by": "Helm", "self-monitor": "true", "heritage": "Helm"} {
		if svc.Metadata.Labels[k] != v {
			t.Errorf("the Service's label %s is %q, want %q", k, svc.Metadata.Labels[k], v)
		}
	}
	if svc.Spec.Selector["app.kubernetes.io/name"] != "prometheus" || len(svc.Spec.Ports) != 2 || svc.Spec.Ports[0].Name != "http-web" || svc.Spec.Ports[0].Port != 9090 {
		t.Errorf("the Service's spec %+v", svc.Spec)
	}
	_, body = fetch(t, "GET", base+"/api/v1/namespaces/monitoring/services/prometheus-operated", nil)
	if !strings.Contains(body, `"operated-prometheus":"true"`) {
		t.Errorf("the operator's Service: %s", body)
	}
	var pods struct {
		Items []struct {
			Metadata struct {
				Name   string            `json:"name"`
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				NodeName string `json:"nodeName"`
			} `json:"spec"`
		} `json:"items"`
	}
	_, body = fetch(t, "GET", base+"/api/v1/namespaces/monitoring/pods?labelSelector="+url.QueryEscape("app.kubernetes.io/name=prometheus"), nil)
	json.Unmarshal([]byte(body), &pods)
	if len(pods.Items) != 1 || pods.Items[0].Metadata.Name != "prometheus-kube-prometheus-stack-prometheus-0" || pods.Items[0].Metadata.Labels["operator.prometheus.io/name"] != "kube-prometheus-stack-prometheus" {
		t.Errorf("the Prometheus pod: %s", body)
	}
	_, body = fetch(t, "GET", base+"/api/v1/namespaces/monitoring/pods?labelSelector="+url.QueryEscape("app.kubernetes.io/name=prometheus-node-exporter"), nil)
	json.Unmarshal([]byte(body), &pods)
	if len(pods.Items) != 4 {
		t.Errorf("%d node exporters on 4 nodes", len(pods.Items))
	}
	var list struct {
		Kind  string           `json:"kind"`
		Items []map[string]any `json:"items"`
	}
	_, body = fetch(t, "GET", base+"/apis/monitoring.coreos.com/v1/prometheuses", nil)
	json.Unmarshal([]byte(body), &list)
	if list.Kind != "PrometheusList" || len(list.Items) != 1 {
		t.Fatalf("prometheuses: %s", body)
	}
	spec := list.Items[0]["spec"].(map[string]any)
	if spec["retention"] != "15d" || spec["scrapeInterval"] != "30s" || spec["portName"] != "http-web" {
		t.Errorf("the Prometheus' spec %v", spec)
	}
	_, body = fetch(t, "GET", base+"/apis/monitoring.coreos.com/v1/namespaces/monitoring/prometheuses/kube-prometheus-stack-prometheus", nil)
	if !strings.Contains(body, `"kind":"Prometheus"`) {
		t.Errorf("one Prometheus: %s", body)
	}
	if code, _ := fetch(t, "GET", base+"/apis/monitoring.coreos.com/v1/namespaces/monitoring/prometheuses/nope", nil); code != 404 {
		t.Errorf("a Prometheus that is not there: %d", code)
	}
	_, body = fetch(t, "GET", base+"/apis/monitoring.coreos.com/v1/servicemonitors", nil)
	json.Unmarshal([]byte(body), &list)
	honour := map[string]bool{}
	for _, m := range list.Items {
		md := m["metadata"].(map[string]any)
		for _, ep := range m["spec"].(map[string]any)["endpoints"].([]any) {
			if ep.(map[string]any)["honorLabels"] == true {
				honour[md["namespace"].(string)+"/"+md["name"].(string)] = true
			}
		}
	}
	for _, want := range []string{"monitoring/kube-prometheus-stack-kube-state-metrics", "monitoring/kube-prometheus-stack-kubelet", "analytics/exporter"} {
		if !honour[want] {
			t.Errorf("%s does not honour labels; those that do: %v", want, honour)
		}
	}
	_, body = fetch(t, "GET", base+"/apis/monitoring.coreos.com/v1/namespaces/web/servicemonitors", nil)
	if !strings.Contains(body, `"items":[]`) {
		t.Errorf("monitors of web: %s", body)
	}
	// Discovery says the group and the proxy are there.
	_, body = fetch(t, "GET", base+"/apis", nil)
	if !strings.Contains(body, `"name":"monitoring.coreos.com"`) {
		t.Errorf("discovery lacks the operator's group")
	}
	_, body = fetch(t, "GET", base+"/apis/monitoring.coreos.com/v1", nil)
	if !strings.Contains(body, `"name":"servicemonitors"`) {
		t.Errorf("the operator's resources: %s", body)
	}
	_, body = fetch(t, "GET", base+"/api/v1", nil)
	if !strings.Contains(body, `"name":"services/proxy"`) {
		t.Errorf("discovery lacks services/proxy")
	}
}

// TestNoPrometheusNoStack: a cluster without one has none of it.
func TestNoPrometheusNoStack(t *testing.T) {
	_, srv := newServer(t, Options{Nodes: 4, Pods: 20})
	for _, p := range []string{
		"/api/v1/namespaces/monitoring/services/kube-prometheus-stack-prometheus:9090/proxy/api/v1/query?query=1",
		"/api/v1/namespaces/monitoring/services/kube-prometheus-stack-prometheus",
		"/apis/monitoring.coreos.com/v1/prometheuses",
		"/apis/monitoring.coreos.com/v1",
	} {
		if code, _ := fetch(t, "GET", srv.URL+p, nil); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
	_, body := fetch(t, "GET", srv.URL+"/apis", nil)
	if strings.Contains(body, "monitoring.coreos.com") {
		t.Error("discovery lists the operator's group")
	}
	_, body = fetch(t, "GET", srv.URL+"/api/v1", nil)
	if strings.Contains(body, "services/proxy") {
		t.Error("discovery lists services/proxy")
	}
}

// TestTheClusterSeries: the store holds the cluster's nodes, running pods
// and volumes as the exporters publish them.
func TestTheClusterSeries(t *testing.T) {
	s, p, base := newPromSim(t, Options{Nodes: 4, Pods: 40, Metrics: true})
	q := func(expr string) []map[string]any {
		_, body := fetch(t, "GET", base+"/api/v1/namespaces/monitoring/services/kube-prometheus-stack-prometheus:9090/proxy/api/v1/query?query="+url.QueryEscape(expr), nil)
		var r struct {
			Data struct {
				Result []map[string]any `json:"result"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &r); err != nil {
			t.Fatalf("%s: %s", expr, body)
		}
		return r.Data.Result
	}
	if got := q(`count by (instance) (node_memory_MemTotal_bytes)`); len(got) != 4 {
		t.Errorf("%d nodes with memory", len(got))
	}
	// A node never has more memory available than it has: on a quiet node
	// the wave of what is available went above its total, and "in use"
	// read negative.
	if got := q(`max_over_time((node_memory_MemAvailable_bytes - on (instance) node_memory_MemTotal_bytes)[2h:1m]) > 0`); len(got) != 0 {
		t.Errorf("more available than the total on %d nodes: %v", len(got), got)
	}
	if got := q(`min_over_time(node_memory_MemAvailable_bytes[2h]) < 0`); len(got) != 0 {
		t.Errorf("less than none available on %d nodes", len(got))
	}
	s.mu.Lock()
	running := 0
	for _, pod := range s.pods {
		if pod.Spec.NodeName != "" && pod.Status.Phase == "Running" {
			running++
		}
	}
	s.mu.Unlock()
	if got := q(`kube_pod_info`); len(got) != running {
		t.Errorf("%d pods in kube_pod_info, %d running", len(got), running)
	}
	if got := q(`sum by (namespace, pod) (rate(container_cpu_usage_seconds_total[5m])) > 0`); len(got) != running {
		t.Errorf("%d pods with a processor rate, %d running", len(got), running)
	}
	// The node exporter's instance is the node's address, its pod on the node.
	got := q(`node_load1 * on (instance) group_left () up{job="node-exporter"}`)
	if len(got) == 0 {
		t.Fatal("no node_load1")
	}
	inst := got[0]["metric"].(map[string]any)["instance"].(string)
	if !strings.HasSuffix(inst, ":9100") || !strings.HasPrefix(inst, "10.0.") {
		t.Errorf("instance %s", inst)
	}
	if got := q(`sum(node_cpu_seconds_total{mode="idle"}) > 0`); len(got) != 1 {
		t.Error("no idle processor time")
	}
	// The jobs and label shapes of kube-prometheus-stack: each exporter's
	// series carry the namespace of what was scraped, not of what they
	// describe; kube_pod_info carries each pod's own.
	for expr, ns := range map[string]string{
		`node_load1{job="node-exporter"}`:          "monitoring",
		`kube_node_info{job="kube-state-metrics"}`: "monitoring",
		`machine_memory_bytes{job="kubelet"}`:      "kube-system",
		`apiserver_request_total{job="apiserver"}`: "default",
	} {
		got := q(expr)
		if len(got) == 0 {
			t.Errorf("no %s", expr)
		}
		for _, r := range got {
			if r["metric"].(map[string]any)["namespace"] != ns {
				t.Errorf("%s carries %v, want %s", expr, r["metric"], ns)
			}
		}
	}
	if got := q(`count(kube_pod_info{namespace="monitoring"}) < count(kube_pod_info)`); len(got) != 1 {
		t.Error("kube_pod_info does not carry each pod's namespace")
	}
	if p.Requests() == 0 {
		t.Error("the store was not asked")
	}
	_, body := fetch(t, "GET", base+"/sim/prometheus/requests", nil)
	if !strings.Contains(body, fmt.Sprintf(`{"requests":%d}`, p.Requests())) {
		t.Errorf("the count of requests: %s", body)
	}
}

// TestScenariosAdmin: scenarios start, list and stop on a running simulator.
func TestScenariosAdmin(t *testing.T) {
	_, p, base := newPromSim(t, Options{Nodes: 4, Pods: 20})
	if code, body := fetch(t, "POST", base+"/sim/prometheus/scenarios/fabric-drop?at=-10m", nil); code != http.StatusNoContent {
		t.Fatalf("start: %d %s", code, body)
	}
	if z, ok := p.Running()["fabric-drop"]; !ok || !z.Equal(p.Now().Add(-10*time.Minute)) {
		t.Fatalf("running %v", p.Running())
	}
	_, body := fetch(t, "GET", base+"/sim/prometheus/scenarios", nil)
	if !strings.Contains(body, `"name":"fabric-drop","about":"The fabric drop followed by the loss of an executor`) || !strings.Contains(body, `"running":true`) {
		t.Fatalf("list: %s", body)
	}
	for _, bad := range []string{"/sim/prometheus/scenarios/no-such", "/sim/prometheus/scenarios/fabric-drop?at=soon"} {
		if code, _ := fetch(t, "POST", base+bad, nil); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if code, _ := fetch(t, "DELETE", base+"/sim/prometheus/scenarios/fabric-drop", nil); code != http.StatusNoContent {
		t.Fatalf("stop: %d", code)
	}
	if code, _ := fetch(t, "DELETE", base+"/sim/prometheus/scenarios/fabric-drop", nil); code != http.StatusNotFound {
		t.Fatalf("stop again: %d", code)
	}
}
