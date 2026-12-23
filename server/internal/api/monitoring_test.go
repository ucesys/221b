package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/apps/appstest"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/watson"
)

// ranCommands records what Watson ran, dry runs apart.
type ranCommands struct {
	mu        sync.Mutex
	dry, real []string
}

func (r *ranCommands) run(_ context.Context, c *watson.Command, _ watson.Target, _, _ io.Writer, extra ...string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.Contains(extra, "--dry-run=server") {
		r.dry = append(r.dry, c.Name())
	} else {
		r.real = append(r.real, c.Name())
	}
	return 0
}

func (r *ranCommands) ran() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.real)
}

type monitoringSetup struct {
	srv    *httptest.Server
	ops    *http.Client
	store  apps.Store
	local  *source
	m      *clusters.Manager
	met    *metrics.Service
	ran    *ranCommands
	audit  *lockedBuffer
	server *Server
}

// monitoringConsole is a console with Watson, the applications and the
// metrics on, its cluster connected for changes, with no Prometheus, and a
// storage class marked default.
func monitoringConsole(t *testing.T, mode string, metricsOn bool) monitoringSetup {
	t.Helper()
	st := monitoringSetup{store: appstest.Store(t), ran: &ranCommands{}, met: metrics.New(metrics.Options{Enabled: metricsOn})}
	simSrv := httptest.NewServer(sim.New(sim.Options{Nodes: 3, Pods: 12, Seed: 7}))
	t.Cleanup(simSrv.Close)
	srv, ops, m, auditOut, local, liveStore := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Apps, o.Metrics = st.store, st.met
		o.Watson = watson.New(watson.Options{Audit: o.Audit, Logger: quietLog(), CheckEvery: 50 * time.Millisecond, Run: st.ran.run})
	})
	local.restCfg = &rest.Config{Host: simSrv.URL}
	if err := m.SetLocal(context.Background(), clusters.Spec{Name: "lab", Env: clusters.EnvOther, Mode: mode, Server: simSrv.URL, Auth: clusters.AuthInCluster, CA: clusters.CAPEM}, local, liveStore); err != nil {
		t.Fatal(err)
	}
	local.Put(&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "slow"}, Provisioner: "example.com/slow"})
	local.Put(&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "fast-ssd", Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}}, Provisioner: "example.com/ssd"})
	st.srv, st.ops, st.local, st.m, st.audit, st.server = srv, ops, local, m, auditOut, srv.Config.Handler.(*Server)
	return st
}

func (st monitoringSetup) form(t *testing.T, c *http.Client, query string) monitoringView {
	t.Helper()
	var v monitoringView
	aiJSON(t, c, http.MethodGet, st.srv.URL+"/api/v1/monitoring/install"+query, "", 200, &v)
	return v
}

// Install monitoring (MX-38): the dialog proposes the preset with the
// cluster's default class, the console's account and the values in full;
// Propose to Watson keeps it as an application and makes one card, the
// helm upgrade --install with --app, and nothing runs until it is approved.
func TestInstallMonitoringProposesOneCard(t *testing.T) {
	st := monitoringConsole(t, clusters.ModeWrite, true)
	v := st.form(t, st.ops, "")
	if !v.Offered || v.Refusal != "" || v.Invalid != "" {
		t.Fatalf("not offered: %+v", v)
	}
	if v.Input.Namespace != "monitoring" || v.Input.Release != "prometheus" || v.Input.Days != 15 || v.Input.Size != "8Gi" || v.Input.StorageClass != "fast-ssd" {
		t.Fatalf("the proposed answers: %+v", v.Input)
	}
	if len(v.StorageClasses) != 2 || v.StorageClasses[0] != (monitoringClass{Name: "fast-ssd", Default: true}) || v.StorageClasses[1].Name != "slow" {
		t.Fatalf("the classes: %+v", v.StorageClasses)
	}
	if v.Subject == nil || *v.Subject != (apps.MonitoringSubject{Kind: "ServiceAccount", Name: "k8s-console-221b", Namespace: "221b"}) {
		t.Fatalf("the console's account: %+v", v.Subject)
	}
	if v.Service != "prometheus-server" || v.Port != 80 || v.Role != "prometheus-server-221b" || v.Chart != apps.MonitoringChart || v.Version != "31.0.2" {
		t.Fatalf("%+v", v)
	}
	for _, want := range []string{"  retention: 15d\n", "    storageClass: \"fast-ssd\"\n", "    name: \"k8s-console-221b\"\n", "alertmanager:\n  enabled: false"} {
		if !strings.Contains(v.Values, want) {
			t.Errorf("the values lack %q", want)
		}
	}
	if !strings.Contains(v.PodSecurity, "privileged") || !strings.Contains(v.PodSecurity, "monitoring does not exist yet") {
		t.Errorf("Pod Security: %s", v.PodSecurity)
	}
	if v.Line != "helm upgrade prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2 -n monitoring --app --install --create-namespace" {
		t.Fatalf("the card's line: %s", v.Line)
	}
	// The answers in the query are what the dialog shows.
	v = st.form(t, st.ops, "?namespace=metrics&release=prom&days=30&size=20Gi&storageClass=slow")
	if v.Invalid != "" || v.Service != "prom-prometheus-server" || !strings.Contains(v.Values, "  retention: 30d\n") || !strings.Contains(v.Values, "    size: 20Gi\n") || !strings.Contains(v.Creates[0], "a volume of 20Gi of class slow, 30 days kept") {
		t.Fatalf("%+v", v)
	}
	if v = st.form(t, st.ops, "?size=lots"); v.Invalid == "" || v.Line != "" {
		t.Fatalf("a size that is not one: %+v", v)
	}

	var got monitoringProposed
	aiJSON(t, st.ops, http.MethodPost, st.srv.URL+"/api/v1/monitoring/install", `{"namespace":"monitoring","release":"prometheus","days":15,"size":"20Gi","storageClass":"fast-ssd"}`, http.StatusAccepted, &got)
	card := got.Card
	if card.Status != watson.StatusPending || card.Kind != "change" || card.From != monitoringFrom || card.Command != "helm upgrade prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2 -n monitoring --app --install --create-namespace" {
		t.Fatalf("the card: %+v", card)
	}
	if !strings.Contains(card.Why, "Installs Prometheus, node exporter and kube-state-metrics on lab as a release of its own") || len(got.Creates) != 5 {
		t.Fatalf("its words: %q %q", card.Why, got.Creates)
	}
	rec, _, err := st.store.Get(context.Background(), clusters.LocalID, "monitoring", "prometheus")
	if err != nil || rec.Source != apps.MonitoringSource() || !rec.CreateNamespace || !strings.Contains(rec.Values, "    size: 20Gi\n") || rec.CreatedBy == "" {
		t.Fatalf("the application kept: %+v %v", rec, err)
	}
	if !strings.Contains(st.audit.String(), `"app.save"`) || !strings.Contains(st.audit.String(), "preset=monitoring") {
		t.Fatal("the application's save is not audited")
	}
	// Nothing runs until the card is approved: at most its dry run.
	time.Sleep(300 * time.Millisecond)
	if r := st.ran.ran(); len(r) != 0 {
		t.Fatalf("ran before approval: %v", r)
	}
	// Proposed again, it is refused: the application is kept now.
	if r, body := send(t, st.ops, http.MethodPost, st.srv.URL+"/api/v1/monitoring/install", `{"namespace":"monitoring","release":"prometheus","days":15,"size":"20Gi","storageClass":""}`); r.StatusCode != http.StatusBadRequest || !strings.Contains(body, "already keeps an application") {
		t.Fatalf("twice: %d %s", r.StatusCode, body)
	}
}

// An install card that ends before it runs leaves no application behind,
// so the install is proposed again; one edited is followed as the card
// that takes its place; and an application changed in Apps meanwhile is
// somebody's, and stays.
func TestAnInstallThatDidNotRunIsProposedAgain(t *testing.T) {
	st := monitoringConsole(t, clusters.ModeWrite, true)
	const body = `{"namespace":"monitoring","release":"prometheus","days":15,"size":"20Gi","storageClass":""}`
	base := st.srv.URL + "/api/v1/watson/commands/"
	kept := func() bool {
		_, _, err := st.store.Get(context.Background(), clusters.LocalID, "monitoring", "prometheus")
		return err == nil
	}
	gone := func(why string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); kept(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: the application is still kept", why)
			}
		}
	}
	propose := func() string {
		t.Helper()
		var got monitoringProposed
		aiJSON(t, st.ops, http.MethodPost, st.srv.URL+"/api/v1/monitoring/install", body, http.StatusAccepted, &got)
		if !kept() {
			t.Fatal("the application is not kept while its card waits")
		}
		return got.Card.ID
	}
	id := propose()
	if r, b := send(t, st.ops, http.MethodPost, base+id+"/discard", "{}"); r.StatusCode != http.StatusOK {
		t.Fatalf("discard: %d %s", r.StatusCode, b)
	}
	gone("discarded")

	id = propose()
	r, b := send(t, st.ops, http.MethodPut, base+id, `{"command":"helm upgrade prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2 -n monitoring --app --install --create-namespace --timeout 10m"}`)
	var edited []watsonItem
	if r.StatusCode != http.StatusOK || json.Unmarshal([]byte(b), &edited) != nil || len(edited) != 1 || edited[0].Status != watson.StatusPending {
		t.Fatalf("edit: %d %s", r.StatusCode, b)
	}
	time.Sleep(200 * time.Millisecond)
	if !kept() {
		t.Fatal("editing the card removed its application")
	}
	if r, b := send(t, st.ops, http.MethodPost, base+edited[0].ID+"/discard", "{}"); r.StatusCode != http.StatusOK {
		t.Fatalf("discard the edited: %d %s", r.StatusCode, b)
	}
	gone("edited, then discarded")

	id = propose()
	rec, _, err := st.store.Get(context.Background(), clusters.LocalID, "monitoring", "prometheus")
	if err != nil {
		t.Fatal(err)
	}
	rec.Updated = rec.Updated.Add(time.Minute)
	if err := st.store.Save(context.Background(), rec, nil); err != nil {
		t.Fatal(err)
	}
	send(t, st.ops, http.MethodPost, base+id+"/discard", "{}")
	time.Sleep(300 * time.Millisecond)
	if !kept() {
		t.Fatal("an application changed in Apps was removed")
	}
}

// Only a SuperAdmin sees the dialog or proposes the card; answers that
// cannot be installed are refused with the reason, and nothing is kept.
func TestInstallMonitoringRefusals(t *testing.T) {
	st := monitoringConsole(t, clusters.ModeWrite, true)
	viewer := signIn(t, st.srv, "viewer@corp.example")
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		if r, _ := send(t, viewer, m, st.srv.URL+"/api/v1/monitoring/install", `{"namespace":"monitoring","release":"prometheus","days":15,"size":"8Gi"}`); r.StatusCode != http.StatusForbidden {
			t.Errorf("a viewer's %s: %d", m, r.StatusCode)
		}
	}
	if r, _ := send(t, st.ops, http.MethodGet, st.srv.URL+"/api/v1/clusters/nowhere/monitoring/install", ""); r.StatusCode != http.StatusNotFound {
		t.Errorf("no such cluster: %d", r.StatusCode)
	}
	// A namespace that enforces a stricter Pod Security level refuses
	// node exporter: the dialog says so, and the console labels nothing.
	st.local.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "strict", Labels: map[string]string{podSecurityEnforce: "restricted"}}})
	st.local.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "open", Labels: map[string]string{podSecurityEnforce: "privileged"}}})
	if v := st.form(t, st.ops, "?namespace=strict"); !strings.Contains(v.Invalid, `enforces Pod Security "restricted"`) || v.Line != "" {
		t.Fatalf("a restricted namespace: %+v", v)
	}
	if v := st.form(t, st.ops, "?namespace=open"); v.Invalid != "" || !strings.Contains(v.PodSecurity, `open enforces "privileged"`) {
		t.Fatalf("a privileged namespace: %+v", v)
	}
	for body, want := range map[string]string{
		`{"namespace":"strict","release":"prometheus","days":15,"size":"8Gi","storageClass":""}`: "refuses node exporter",
		`{"namespace":"Mon","release":"prometheus","days":15,"size":"8Gi","storageClass":""}`:    "the namespace is a name",
		`{"namespace":"monitoring","release":"prometheus","days":0,"size":"8Gi"}`:                "1 to 3650 days",
		`{"namespace":"monitoring","release":"prometheus","days":15,"size":"8Gi\nx: y"}`:         "whole number",
		`{"namespace":"monitoring","release":"prometheus","days":15,"size":"8Gi","extra":1}`:     "send the namespace",
	} {
		if r, text := send(t, st.ops, http.MethodPost, st.srv.URL+"/api/v1/monitoring/install", body); r.StatusCode != http.StatusBadRequest || !strings.Contains(text, want) {
			t.Errorf("%s: %d %s", body, r.StatusCode, text)
		}
	}
	if list, _ := st.store.List(context.Background()); len(list) != 0 {
		t.Fatalf("something was kept: %+v", list)
	}
	if r := st.ran.ran(); len(r) != 0 {
		t.Fatalf("ran: %v", r)
	}
}

// Where the console may not change the cluster, the card is not offered:
// the values are shown to apply by hand. Where metrics are off in the
// chart, or the cluster has a Prometheus already, it is not offered
// either.
func TestInstallMonitoringNotOffered(t *testing.T) {
	st := monitoringConsole(t, clusters.ModeRead, true)
	// Its row offers the values, not an install that cannot be made.
	var rows struct {
		Clusters []struct {
			Cluster       string `json:"cluster"`
			InstallByHand bool   `json:"installByHand"`
		} `json:"clusters"`
	}
	aiJSON(t, st.ops, http.MethodGet, st.srv.URL+"/api/v1/admin/metrics/sources", "", 200, &rows)
	if len(rows.Clusters) == 0 || !rows.Clusters[0].InstallByHand {
		t.Fatalf("the read-only row: %+v", rows)
	}
	w := monitoringConsole(t, clusters.ModeWrite, true)
	var writable struct {
		Clusters []struct {
			InstallByHand bool `json:"installByHand"`
		} `json:"clusters"`
	}
	aiJSON(t, w.ops, http.MethodGet, w.srv.URL+"/api/v1/admin/metrics/sources", "", 200, &writable)
	if len(writable.Clusters) == 0 || writable.Clusters[0].InstallByHand {
		t.Fatalf("the row of a connection that may change: %+v", writable)
	}
	v := st.form(t, st.ops, "")
	if v.Offered || !v.ReadOnly || !strings.Contains(v.Refusal, "read-only") || !strings.Contains(v.Refusal, "by hand") || v.Line != "" {
		t.Fatalf("read-only: %+v", v)
	}
	if !strings.Contains(v.Values, "extraManifests:") || !strings.Contains(v.Command, "helm upgrade --install prometheus "+apps.MonitoringChart+" --version 31.0.2 --namespace monitoring --create-namespace -f values.yaml") {
		t.Fatalf("the values to copy: %+v", v)
	}
	if r, body := send(t, st.ops, http.MethodPost, st.srv.URL+"/api/v1/monitoring/install", `{"namespace":"monitoring","release":"prometheus","days":15,"size":"8Gi","storageClass":""}`); r.StatusCode != http.StatusConflict || !strings.Contains(body, "read-only") {
		t.Fatalf("proposed on a read-only connection: %d %s", r.StatusCode, body)
	}

	off := monitoringConsole(t, clusters.ModeWrite, false)
	if v := off.form(t, off.ops, ""); v.Offered || v.ReadOnly || !strings.Contains(v.Refusal, "metrics.enabled") {
		t.Fatalf("metrics off: %+v", v)
	}

	there := monitoringConsole(t, clusters.ModeWrite, true)
	there.local.Put(&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "obs", Name: "prom-server", Labels: map[string]string{"app.kubernetes.io/name": "prometheus", "app.kubernetes.io/component": "server"}},
		Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http", Port: 80}}}})
	if found := platform.DetectMetrics(there.local); len(found) == 0 {
		t.Fatal("detection does not find the community chart's server")
	}
	if v := there.form(t, there.ops, ""); v.Offered || !strings.Contains(v.Refusal, "already has a Prometheus") {
		t.Fatalf("a Prometheus there: %+v", v)
	}
	if _, err := there.met.Repo().Save(context.Background(), metrics.Source{Cluster: clusters.LocalID, Kind: metrics.KindDirect, Address: "https://metrics.example.com"}, 0); err != nil {
		t.Fatal(err)
	}
	if v := there.form(t, there.ops, ""); v.Offered || !strings.Contains(v.Refusal, "already has a metrics source") {
		t.Fatalf("a source saved: %+v", v)
	}
}

// When the card is done, the release's server is found, saved as the
// cluster's source as confirmed by the approver, and tested until the test
// passes; a card that failed, or a source someone saved meanwhile, is left
// alone.
func TestInstallMonitoringAdoptsTheServer(t *testing.T) {
	st := monitoringConsole(t, clusters.ModeWrite, true)
	s := st.server
	var mu sync.Mutex
	found, tests := false, 0
	s.monitoring.every, s.monitoring.wait = 10*time.Millisecond, 5*time.Second
	s.monitoring.detect = func(string) []platform.MetricsStore {
		mu.Lock()
		defer mu.Unlock()
		if !found {
			found = true // the first look finds nothing yet
			return nil
		}
		return []platform.MetricsStore{{Namespace: "monitoring", Service: "prometheus-server", Port: 80, Stack: platform.StackPrometheusChart}}
	}
	s.monitoring.test = func(context.Context, metrics.Source) metrics.TestResult {
		mu.Lock()
		defer mu.Unlock()
		tests++
		if tests < 3 {
			return metrics.TestResult{FailedStep: metrics.StepPrometheus, Error: "the server is starting"}
		}
		return metrics.TestResult{OK: true}
	}
	approver := watson.Who{Name: "Ops Two", Audit: audit.Who{Email: "ops2@corp.example"}}
	// A failed card adopts nothing.
	s.monitoring.pending.Store("card-1", monitoringPending{cluster: clusters.LocalID, namespace: "monitoring", release: "prometheus"})
	s.monitoringEnded(watson.Item{ID: "card-1", Status: watson.StatusFailed, Exit: 1, Approver: &approver})
	// Another command is not one of these.
	s.monitoringEnded(watson.Item{ID: "card-2", Status: watson.StatusDone})
	time.Sleep(100 * time.Millisecond)
	if _, ok, _ := st.met.Repo().Get(context.Background(), clusters.LocalID); ok {
		t.Fatal("a failed card saved a source")
	}
	s.monitoring.pending.Store("card-3", monitoringPending{cluster: clusters.LocalID, namespace: "monitoring", release: "prometheus"})
	s.monitoringEnded(watson.Item{ID: "card-3", Status: watson.StatusDone, Approver: &approver})
	deadline := time.Now().Add(5 * time.Second)
	for {
		src, ok, _ := st.met.Repo().Get(context.Background(), clusters.LocalID)
		if ok && src.Test != nil && src.Test.OK {
			if src.Kind != metrics.KindProxy || src.Namespace != "monitoring" || src.Service != "prometheus-server" || src.Port != 80 || src.ConfirmedBy != "ops2@corp.example" || src.Stack != platform.StackPrometheusChart {
				t.Fatalf("the source: %+v", src)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no tested source: %+v %v", src, ok)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The test is audited once its outcome is kept.
	for log := st.audit.String(); !strings.Contains(log, `"metrics.source.save"`) || !strings.Contains(log, "installed by Install monitoring") || !strings.Contains(log, "passed, after Install monitoring"); log = st.audit.String() {
		if time.Now().After(deadline) {
			t.Fatalf("the audit log: %s", log)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// A second card that ends finds a source there and changes nothing.
	before, _, _ := st.met.Repo().Get(context.Background(), clusters.LocalID)
	s.monitoring.pending.Store("card-4", monitoringPending{cluster: clusters.LocalID, namespace: "monitoring", release: "prometheus"})
	s.monitoringEnded(watson.Item{ID: "card-4", Status: watson.StatusDone, Approver: &approver})
	time.Sleep(100 * time.Millisecond)
	if after, _, _ := st.met.Repo().Get(context.Background(), clusters.LocalID); after.Version != before.Version {
		t.Fatalf("a source there was saved over: %+v", after)
	}
}

// The records Install monitoring writes once its card is done (the source
// saved, then tested) are stamped in UTC, as every other audit record is,
// whatever the zone of the console's clock: on kind they were the only
// lines of the audit log with another offset (MX-38).
func TestInstallMonitoringAuditsInUTC(t *testing.T) {
	zone := time.FixedZone("UTC-5", -5*60*60)
	srv, _, _, auditOut, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Now = func() time.Time { return time.Now().In(zone) }
	})
	s := srv.Config.Handler.(*Server)
	by := watson.Who{Name: "Ops Two", Audit: audit.Who{Email: "ops2@corp.example"}}
	s.monitoringAudit(by, clusters.LocalID, ActionMetricSourceSave, "installed by Install monitoring")
	var rec struct {
		Time   string `json:"time"`
		Action string `json:"action"`
	}
	for _, line := range strings.Split(strings.TrimSpace(auditOut.String()), "\n") {
		if strings.Contains(line, `"`+ActionMetricSourceSave+`"`) {
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatal(err)
			}
		}
	}
	if rec.Action != ActionMetricSourceSave {
		t.Fatalf("no %s record: %s", ActionMetricSourceSave, auditOut.String())
	}
	if !strings.HasSuffix(rec.Time, "Z") {
		t.Fatalf("the record's time is %q, not in UTC", rec.Time)
	}
}
