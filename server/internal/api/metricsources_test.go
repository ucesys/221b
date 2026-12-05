package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/credentials"
	"github.com/ucesys/221b/server/internal/metrics"
)

// --- Administration › Observability › Metrics sources (Phase 14, MX-01, MX-03, MX-04) ---

// fakeAPIServer answers the two things a proxy source's test asks the API
// server: the access review of services/proxy, and GET requests through
// the service proxy, which it answers as Prometheus does.
type fakeAPIServer struct {
	srv      *httptest.Server
	allow    atomic.Bool
	requests atomic.Int64
	mu       sync.Mutex
	reviewed []string
	proxied  []string
}

func newFakeAPIServer(t *testing.T) *fakeAPIServer {
	f := &fakeAPIServer{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews" {
			// client-go sends it as protobuf, the API server's own codec.
			b, _ := io.ReadAll(r.Body)
			obj, _, err := scheme.Codecs.UniversalDeserializer().Decode(b, nil, nil)
			rev, ok := obj.(*authzv1.SelfSubjectAccessReview)
			if err != nil || !ok || rev.Spec.ResourceAttributes == nil {
				t.Errorf("an access review that does not read (%s): %v", r.Header.Get("Content-Type"), err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			a := rev.Spec.ResourceAttributes
			f.mu.Lock()
			f.reviewed = append(f.reviewed, fmt.Sprintf("%s %s/%s %s/%s", a.Verb, a.Resource, a.Subresource, a.Namespace, a.Name))
			f.mu.Unlock()
			fmt.Fprintf(w, `{"kind":"SelfSubjectAccessReview","apiVersion":"authorization.k8s.io/v1","status":{"allowed":%v}}`, f.allow.Load())
			return
		}
		const base = "/api/v1/namespaces/monitoring/services/prometheus-operated:9090/proxy"
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, base) {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"kind":"Status","status":"Failure","code":404}`)
			return
		}
		f.mu.Lock()
		f.proxied = append(f.proxied, strings.TrimPrefix(r.URL.Path, base))
		f.mu.Unlock()
		switch strings.TrimPrefix(r.URL.Path, base) {
		case "/api/v1/status/buildinfo":
			io.WriteString(w, `{"status":"success","data":{"version":"3.12.0","revision":"abc","branch":"HEAD"}}`)
		case "/api/v1/status/runtimeinfo":
			io.WriteString(w, `{"status":"success","data":{"storageRetention":"15d"}}`)
		case "/api/v1/targets":
			io.WriteString(w, `{"status":"success","data":{"activeTargets":[{"labels":{"job":"a"},"scrapeInterval":"30s"},{"labels":{"job":"b"},"scrapeInterval":"30s"}],"droppedTargets":[]}}`)
		default:
			io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type apiScoper struct{}

func (apiScoper) Scope(_ context.Context, q string) (string, error) { return q, nil }

func operatedService() *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring", Name: "prometheus-operated", Labels: map[string]string{"operated-prometheus": "true", "managed-by": "prometheus-operator"}},
		Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http-web", Port: 9090}}}}
}

func rowOf(t *testing.T, body string) metricSourceRow {
	t.Helper()
	var row metricSourceRow
	if err := json.Unmarshal([]byte(body), &row); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return row
}

// A SuperAdmin sees what was found, confirms it, tests it (refused, then
// allowed once the Role is there), edits it by hand, and removes it; the
// tests' outcomes are kept with the source, and every change is audited.
// Nobody else sees or changes anything.
func TestMetricSourcesForASuperAdmin(t *testing.T) {
	api := newFakeAPIServer(t)
	creds := credentials.New(credentials.Options{})
	svc := metrics.New(metrics.Options{Enabled: true, Credentials: creds})
	srv, c, _, auditOut, local, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Metrics, o.Credentials = svc, creds
		o.MetricsScoper = func(*http.Request, string) (metrics.Scoper, error) { return apiScoper{}, nil }
	})
	local.Put(operatedService())
	local.restCfg = &rest.Config{Host: api.srv.URL}
	base := srv.URL + "/api/v1/admin/metrics/sources"

	// Nobody but a SuperAdmin.
	v := signIn(t, srv, "viewer@corp.example")
	for _, req := range []struct{ method, path, body string }{
		{http.MethodGet, "", ""}, {http.MethodGet, "/local", ""},
		{http.MethodPut, "/local", `{"kind":"none"}`}, {http.MethodPost, "/local/confirm", ""},
		{http.MethodPost, "/local/test", ""}, {http.MethodDelete, "/local", ""},
	} {
		if resp, got := send(t, v, req.method, base+req.path, req.body); resp.StatusCode != http.StatusForbidden {
			t.Errorf("a viewer's %s %s: %s %s", req.method, req.path, resp.Status, got)
		}
	}
	if n := api.requests.Load(); n != 0 {
		t.Fatalf("a viewer's requests reached the API server %d times", n)
	}

	// What was found is proposed, with the Role it needs.
	resp, got := send(t, c, http.MethodGet, base, "")
	var list metricSourcesView
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(got), &list) != nil || !list.Enabled || len(list.Clusters) != 1 {
		t.Fatalf("list: %s %s", resp.Status, got)
	}
	row := list.Clusters[0]
	if row.Cluster != "local" || row.Name != "Here" || row.From != metrics.FromNone || row.State != "proposed" || row.Proposed == nil ||
		row.Proposed.Service != "prometheus-operated" || row.Proposed.StackName != "Prometheus Operator" || row.Found != "Found: Prometheus Operator" || !row.Running {
		t.Fatalf("row %+v", row)
	}
	if !strings.Contains(row.Manifest, `resourceNames: ["prometheus-operated:9090"]`) || !strings.Contains(row.Manifest, "namespace: monitoring") {
		t.Errorf("manifest %s", row.Manifest)
	}

	// Confirmed as found.
	resp, got = send(t, c, http.MethodPost, base+"/local/confirm", "")
	row = rowOf(t, got)
	if resp.StatusCode != http.StatusOK || row.From != metrics.FromSaved || row.Source.Stack != "operator" || row.Source.ConfirmedBy != "ops@corp.example" ||
		row.Source.Version != 1 || row.State != "untested" || row.Found != "Found: Prometheus Operator" {
		t.Fatalf("confirm: %s %+v", resp.Status, row)
	}

	// Tested without the permission: the step says so and what to do,
	// and the outcome is kept.
	resp, got = send(t, c, http.MethodPost, base+"/local/test", "")
	var tv metricTestView
	_ = json.Unmarshal([]byte(got), &tv)
	if resp.StatusCode != http.StatusOK || tv.OK || tv.FailedStep != metrics.StepAccess || !tv.Recorded || !strings.Contains(tv.Error, "Apply the Role below") || tv.Manifest == "" {
		t.Fatalf("refused test: %s %s", resp.Status, got)
	}
	api.mu.Lock()
	reviewed := append([]string(nil), api.reviewed...)
	proxied := len(api.proxied)
	api.mu.Unlock()
	if len(reviewed) != 1 || reviewed[0] != "get services/proxy monitoring/prometheus-operated:9090" || proxied != 0 {
		t.Fatalf("reviewed %v, proxied %d", reviewed, proxied)
	}
	_, got = send(t, c, http.MethodGet, base+"/local", "")
	if row = rowOf(t, got); row.State != "permission-missing" || row.Source.Test == nil || row.Source.Test.By != "ops@corp.example" {
		t.Fatalf("after the refused test: %+v", row)
	}

	// With the Role: every step passes, and what it found is kept.
	api.allow.Store(true)
	_, got = send(t, c, http.MethodPost, base+"/local/test", "")
	tv = metricTestView{}
	_ = json.Unmarshal([]byte(got), &tv)
	if !tv.OK || !tv.Recorded || tv.RetentionSeconds != 15*86400 || tv.ScrapeIntervalSeconds != 30 || len(tv.Steps) != 5 {
		t.Fatalf("passing test: %s", got)
	}
	_, got = send(t, c, http.MethodGet, base+"/local", "")
	if row = rowOf(t, got); row.State != "ready" || row.Source.Test.RetentionSeconds != 15*86400 || row.Source.Test.ScrapeIntervalSeconds != 30 {
		t.Fatalf("after the passing test: %+v %+v", row, row.Source.Test)
	}

	// Edited by hand to read elsewhere: set by hand, its test gone.
	resp, got = send(t, c, http.MethodPut, base+"/local", `{"kind":"proxy","namespace":"monitoring","service":"prometheus-operated","port":9091,"detectedStack":"operator","version":1}`)
	if row = rowOf(t, got); resp.StatusCode != http.StatusOK || row.Source.Stack != "" || row.Found != "Set by hand" || row.State != "untested" || row.Source.Version != 2 {
		t.Fatalf("by hand: %s %+v", resp.Status, row)
	}
	if resp, got := send(t, c, http.MethodPut, base+"/local", `{"kind":"none","version":1}`); resp.StatusCode != http.StatusConflict {
		t.Errorf("over an older version: %s %s", resp.Status, got)
	}
	for _, bad := range []string{`{"kind":"proxy","namespace":"monitoring","service":"x","port":0,"version":2}`, `{"kind":"scrape","version":2}`,
		`{"kind":"direct","address":"https://user:pw@metrics.example.com","version":2}`} {
		if resp, got := send(t, c, http.MethodPut, base+"/local", bad); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %s %s", bad, resp.Status, got)
		}
	}
	if resp, _ := send(t, c, http.MethodPut, base+"/nowhere", `{"kind":"none"}`); resp.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown cluster: %s", resp.Status)
	}

	// A direct address with a credential that covers it, and is listed as
	// one of its uses; one that does not cover it is refused.
	ctx := context.Background()
	cr, err := creds.Create(ctx, credentials.Credential{Name: "mimir read", Kind: credentials.KindToken, Endpoint: "https://metrics.example.com"}, credentials.Secret{Token: "fake-token-for-tests"}, "ops@corp.example")
	if err != nil {
		t.Fatal(err)
	}
	if resp, got := send(t, c, http.MethodPut, base+"/local", `{"kind":"direct","address":"https://other.example.com","credentialId":"`+cr.ID+`","version":2}`); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a credential for another address: %s %s", resp.Status, got)
	}
	resp, got = send(t, c, http.MethodPut, base+"/local", `{"kind":"direct","address":"https://metrics.example.com/prometheus","credentialId":"`+cr.ID+`","clusterLabel":"cluster","clusterLabelValue":"here","version":2}`)
	if row = rowOf(t, got); resp.StatusCode != http.StatusOK || row.CredentialName != "mimir read" || row.Manifest != "" || row.Source.ClusterValue != "here" {
		t.Fatalf("direct: %s %+v", resp.Status, row)
	}
	if strings.Contains(got, "fake-token-for-tests") {
		t.Error("an answer holds the secret")
	}
	used, err := creds.UsedBy(ctx)
	if err != nil || len(used[cr.ID]) != 1 || used[cr.ID][0].What != "Metrics source of Here" {
		t.Errorf("used by %+v %v", used, err)
	}

	// A draft is tested and not kept.
	before := api.requests.Load()
	_, got = send(t, c, http.MethodPost, base+"/local/test", `{"kind":"proxy","namespace":"monitoring","service":"prometheus-operated","port":9090}`)
	tv = metricTestView{}
	_ = json.Unmarshal([]byte(got), &tv)
	if !tv.OK || tv.Recorded || api.requests.Load() == before {
		t.Fatalf("a draft's test: %s", got)
	}

	// Removed: back to what is found.
	if resp, _ := send(t, c, http.MethodDelete, base+"/local", ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove: %s", resp.Status)
	}
	_, got = send(t, c, http.MethodGet, base+"/local", "")
	if row = rowOf(t, got); row.From != metrics.FromNone || row.State != "proposed" {
		t.Fatalf("after removal: %+v", row)
	}
	a := auditOut.String()
	for _, want := range []string{"through the API server: monitoring/prometheus-operated:9090", ActionMetricSourceSave, ActionMetricSourceTest, ActionMetricSourceRemove, "failed at access", "passed", "with the credential " + cr.ID} {
		if !strings.Contains(a, want) {
			t.Errorf("the audit log has no %q", want)
		}
	}
	if strings.Contains(a, "fake-token-for-tests") {
		t.Error("the audit log holds the secret")
	}
	// Each names its cluster, so Activity's cluster filter finds it.
	for _, line := range strings.Split(strings.TrimSpace(a), "\n") {
		var e struct{ Action, Cluster string }
		if json.Unmarshal([]byte(line), &e) != nil || !strings.HasPrefix(e.Action, "metrics.source.") {
			continue
		}
		if e.Cluster != "local" {
			t.Errorf("%s names the cluster %q, want local", e.Action, e.Cluster)
		}
	}
}

// With the chart's metrics.enabled off the page says so, and a test asks
// neither the API server nor the store (MX-04). The chart's source of the
// console's own cluster holds until a SuperAdmin saves another.
func TestMetricSourcesWithMetricsOff(t *testing.T) {
	api := newFakeAPIServer(t)
	api.allow.Store(true)
	chart := metrics.Source{Cluster: "local", Kind: metrics.KindProxy, Namespace: "monitoring", Service: "prometheus-operated", Port: 9090}
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint("enabled=", enabled), func(t *testing.T) {
			svc := metrics.New(metrics.Options{Enabled: enabled, Chart: chart})
			srv, c, _, _, local, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
				o.Metrics = svc
				o.MetricsScoper = func(*http.Request, string) (metrics.Scoper, error) { return apiScoper{}, nil }
			})
			local.Put(operatedService())
			local.restCfg = &rest.Config{Host: api.srv.URL}
			base := srv.URL + "/api/v1/admin/metrics/sources"
			before := api.requests.Load()
			_, got := send(t, c, http.MethodGet, base+"/local", "")
			row := rowOf(t, got)
			if row.From != metrics.FromChart || row.Found != "From the chart's values (metrics.source)" || row.Source.Service != "prometheus-operated" {
				t.Fatalf("row %+v", row)
			}
			_, got = send(t, c, http.MethodPost, base+"/local/test", "")
			var tv metricTestView
			_ = json.Unmarshal([]byte(got), &tv)
			if enabled {
				// The chart's source is no saved row: its test is kept in
				// this replica's memory, and the row shows it.
				if !tv.OK || !tv.Recorded || row.State != "untested" {
					t.Errorf("on: %+v, state %s", tv, row.State)
				}
				_, got = send(t, c, http.MethodGet, base+"/local", "")
				if row = rowOf(t, got); row.State != "ready" || row.Source.Test == nil || !row.Source.Test.OK {
					t.Errorf("after its test: %+v", row)
				}
				return
			}
			if row.State != "off" || !strings.Contains(row.StateText, "metrics.enabled") {
				t.Errorf("state %s %q", row.State, row.StateText)
			}
			if tv.OK || !strings.Contains(tv.Error, "metrics.enabled") || tv.Recorded {
				t.Errorf("off: %s", got)
			}
			if n := api.requests.Load() - before; n != 0 {
				t.Errorf("%d requests with metrics off", n)
			}
		})
	}
}
