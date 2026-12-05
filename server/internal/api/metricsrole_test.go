package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/watson"
)

// ApplyMetricsRole of the test's cluster: refused where the person may not
// write roles there, nothing written on a dry run.
func (s *source) ApplyMetricsRole(_ context.Context, p kube.Person, role *rbacv1.Role, binding *rbacv1.RoleBinding, dry bool) error {
	if s.denied("roles", role.Namespace) && !p.Nobody() {
		return apierrors.NewForbidden(schema.GroupResource{Group: "rbac.authorization.k8s.io", Resource: "roles"}, role.Name, errors.New("RBAC: no"))
	}
	if dry {
		return nil
	}
	s.wroteAs(p, "role "+role.Namespace+"/"+role.Name)
	s.Put(role.DeepCopy())
	s.Put(binding.DeepCopy())
	return nil
}

// promConnection adds a connection to a simulated cluster with a
// kube-prometheus-stack, in mode, and waits for it to be listed.
func promConnection(t *testing.T, e *cardEnv, name, mode string) (string, string) {
	t.Helper()
	p, err := promsim.New(promsim.Options{})
	if err != nil {
		t.Fatal(err)
	}
	other := httptest.NewServer(sim.New(sim.Options{Nodes: 3, Pods: 6, Prometheus: p}))
	// The connection's watches are still open when this runs (its manager
	// stops later): they are cut, or Close would wait for them.
	t.Cleanup(func() { other.CloseClientConnections(); other.Close() })
	tok := saToken(time.Now().Add(48 * time.Hour))
	if resp, err := http.Post(other.URL+"/sim/token", "application/json", strings.NewReader(`{"token":"`+tok+`"}`)); err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("sim token: %v %v", err, resp)
	}
	draft, _ := json.Marshal(map[string]any{"name": name, "env": "development", "server": other.URL, "ca": "system", "auth": "token", "mode": mode, "token": tok})
	if resp, b := send(t, e.ops, http.MethodPost, e.url+"/clusters", string(draft)); resp.StatusCode != http.StatusCreated {
		t.Fatalf("add %s: %s %s", name, resp.Status, b)
	}
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if resp, b := send(t, e.ops, http.MethodGet, e.url+"/clusters/"+name+"/snapshot", ""); resp.StatusCode == http.StatusOK && strings.Contains(b, `"synced":true`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never listed", name)
		}
	}
	return other.URL, tok
}

func rowNamed(t *testing.T, e *cardEnv, cluster string) metricSourceRow {
	t.Helper()
	_, got := send(t, e.ops, http.MethodGet, e.url+"/admin/metrics/sources/"+cluster, "")
	return rowOf(t, got)
}

// Apply through Watson (MX-02): on a connected cluster that takes
// changes, the dialog's Role is one Watson card, made as the person who
// approves it: the Role names the one Service by "<service>:<port>", the
// binding the account the connection signs in as; the card shows the
// manifest and its dry run, and the run is audited. It is not offered on
// the console's own cluster (the chart's metrics.source grants it there),
// with metrics off, on a read-only connection, for a Service that is not
// there, or to anyone but a SuperAdmin.
func TestApplyTheMetricsRoleThroughWatson(t *testing.T) {
	svc := metrics.New(metrics.Options{Enabled: true})
	e := cardSetup(t, clusters.EnvDevelopment, nil, func(o *Options) { o.Metrics = svc })
	simURL, tok := promConnection(t, e, "analytics-dev", "write")

	local := rowNamed(t, e, "local")
	if local.MayApply || !strings.Contains(local.ApplyRefused, "metrics.source") {
		t.Errorf("the local cluster: %v %q", local.MayApply, local.ApplyRefused)
	}
	row := rowNamed(t, e, "analytics-dev")
	if !row.MayApply || row.ApplyRefused != "" || row.Proposed == nil || row.Proposed.Service != sim.PromOperated {
		t.Fatalf("the connection: %+v", row)
	}
	if !strings.Contains(row.Manifest, "kind: ServiceAccount\n  name: cluster-console\n  namespace: kube-system") {
		t.Errorf("the manifest binds no account: %s", row.Manifest)
	}

	body := `{"kind":"proxy","namespace":"monitoring","service":"kube-prometheus-stack-prometheus","port":9090}`
	path := "/admin/metrics/sources/analytics-dev/role"
	if resp, got := send(t, signIn(t, e.srv, "viewer@corp.example"), http.MethodPost, e.url+path, body); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a viewer: %s %s", resp.Status, got)
	}
	if resp, got := send(t, e.ops, http.MethodPost, e.url+"/admin/metrics/sources/local/role", body); resp.StatusCode != http.StatusConflict || !strings.Contains(got, "metrics.source") {
		t.Errorf("the local cluster: %s %s", resp.Status, got)
	}
	if resp, got := send(t, e.ops, http.MethodPost, e.url+path, `{"kind":"proxy","namespace":"monitoring","service":"prometheus","port":9090}`); resp.StatusCode != http.StatusConflict || !strings.Contains(got, "no Service prometheus") {
		t.Errorf("a Service that is not there: %s %s", resp.Status, got)
	}

	// The card is the connection's: Watson's addresses under its id.
	r, b := send(t, e.ops, http.MethodPost, e.url+path, body)
	var it watsonItem
	if r.StatusCode != http.StatusAccepted || json.Unmarshal([]byte(b), &it) != nil || it.ID == "" {
		t.Fatalf("ask: %d %s", r.StatusCode, b)
	}
	card := e.url + "/clusters/analytics-dev/watson/commands/" + it.ID
	until := func(ok func(watsonItem) bool) watsonItem {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			it = watsonItem{}
			if r, b := send(t, e.ops, http.MethodGet, card, ""); r.StatusCode == http.StatusOK && json.Unmarshal([]byte(b), &it) == nil && ok(it) {
				return it
			}
		}
		t.Fatalf("the card never got there: %+v", it)
		return it
	}
	it = until(func(it watsonItem) bool { return it.Status != watson.StatusPending || it.Plan != nil && it.Plan.Ready })
	if it.Action == nil || it.Action.Kind != watson.KindMetricsRole || it.Plan == nil || !it.Plan.Ready {
		t.Fatalf("card %+v", it)
	}
	raw, _ := json.Marshal(it)
	for _, want := range []string{`resourceNames: [\"kube-prometheus-stack-prometheus:9090\"]`, "verbs: [\\\"get\\\"]", "role.rbac.authorization.k8s.io/221b-metrics applied (server dry run)", "system:serviceaccount:kube-system:cluster-console"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the card has no %s: %s", want, raw)
		}
	}
	if r, b := send(t, e.ops, http.MethodPost, card+"/approve", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("approve: %d %s", r.StatusCode, b)
	}
	done := until(ended)
	if done.Status != watson.StatusDone {
		t.Fatalf("approved: %s %q", done.Status, done.Reason)
	}
	for _, obj := range []string{"roles", "rolebindings"} {
		req, _ := http.NewRequest(http.MethodGet, simURL+"/apis/rbac.authorization.k8s.io/v1/namespaces/monitoring/"+obj+"/221b-metrics", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		want := `"resourceNames":["kube-prometheus-stack-prometheus:9090"]`
		if obj == "rolebindings" {
			want = `"subjects":[{"kind":"ServiceAccount","name":"cluster-console","namespace":"kube-system"}]`
		}
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), want) {
			t.Errorf("%s: %s %s", obj, resp.Status, b)
		}
	}
	if a := e.audit.String(); !strings.Contains(a, ActionMetricSourceRole) || !strings.Contains(a, "monitoring/kube-prometheus-stack-prometheus:9090") {
		t.Errorf("the audit log: %s", a)
	}

	// A read-only connection takes no change: the manifest is to copy.
	promConnection(t, e, "analytics-ro", "read")
	if ro := rowNamed(t, e, "analytics-ro"); ro.MayApply || !strings.Contains(ro.ApplyRefused, "read-only") || ro.Manifest == "" {
		t.Errorf("read-only: %v %q", ro.MayApply, ro.ApplyRefused)
	}
	if resp, got := send(t, e.ops, http.MethodPost, e.url+"/admin/metrics/sources/analytics-ro/role", body); resp.StatusCode != http.StatusConflict || !strings.Contains(got, "read-only") {
		t.Errorf("read-only: %s %s", resp.Status, got)
	}
}

// With metrics off in the chart nothing is granted for them, through
// Watson neither.
func TestNoMetricsRoleWithMetricsOff(t *testing.T) {
	e := cardSetup(t, clusters.EnvDevelopment, nil, func(o *Options) { o.Metrics = metrics.New(metrics.Options{Enabled: false}) })
	promConnection(t, e, "analytics-dev", "write")
	if row := rowNamed(t, e, "analytics-dev"); row.MayApply || !strings.Contains(row.ApplyRefused, "metrics.enabled") {
		t.Errorf("off: %v %q", row.MayApply, row.ApplyRefused)
	}
	if resp, got := send(t, e.ops, http.MethodPost, e.url+"/admin/metrics/sources/analytics-dev/role", `{"kind":"proxy","namespace":"monitoring","service":"kube-prometheus-stack-prometheus","port":9090}`); resp.StatusCode != http.StatusConflict || !strings.Contains(got, "metrics.enabled") {
		t.Errorf("off: %s %s", resp.Status, got)
	}
}

// The objects a card applies are the manifest the dialog shows.
func TestRoleObjectsAreTheManifest(t *testing.T) {
	src := metrics.Source{Cluster: "c", Kind: metrics.KindProxy, Namespace: "monitoring", Service: "prometheus-server", Port: 80}
	role, binding, err := metrics.RoleObjects(src, "system:serviceaccount:consoles:k8s-console-221b")
	if err != nil {
		t.Fatal(err)
	}
	m := metrics.Manifest(src, "system:serviceaccount:consoles:k8s-console-221b")
	if role.Rules[0].ResourceNames[0] != "prometheus-server:80" || role.Namespace != "monitoring" || !strings.Contains(m, `resourceNames: ["prometheus-server:80"]`) ||
		binding.Subjects[0].Name != "k8s-console-221b" || binding.Subjects[0].Namespace != "consoles" || !strings.Contains(m, "name: k8s-console-221b\n  namespace: consoles") {
		t.Fatalf("%+v %+v\n%s", role, binding, m)
	}
	for _, who := range []string{"", "system:anonymous", "system:serviceaccount:only-namespace"} {
		if _, _, err := metrics.RoleObjects(src, who); !errors.Is(err, metrics.ErrNoSubject) {
			t.Errorf("%q: %v", who, err)
		}
	}
	if _, b, err := metrics.RoleObjects(src, "ops@corp.example"); err != nil || b.Subjects[0].Kind != rbacv1.UserKind {
		t.Errorf("a user: %+v %v", b, err)
	}
	if _, _, err := metrics.RoleObjects(metrics.Source{Cluster: "c", Kind: metrics.KindDirect, Address: "https://metrics.example.com"}, "ops@corp.example"); err == nil {
		t.Error("a direct source has a Role")
	}
}
