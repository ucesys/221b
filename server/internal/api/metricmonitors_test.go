package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
)

func serviceMonitor(ns, name string, honour bool, selects map[string]any, targets ...any) *unstructured.Unstructured {
	ep := map[string]any{"port": "http"}
	if honour {
		ep["honorLabels"] = true
	}
	spec := map[string]any{"endpoints": []any{ep}, "selector": map[string]any{"matchLabels": selects}}
	if len(targets) > 0 {
		spec["namespaceSelector"] = map[string]any{"matchNames": targets}
	}
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "monitoring.coreos.com/v1", "kind": "ServiceMonitor",
		"metadata": map[string]any{"namespace": ns, "name": name}, "spec": spec}}
}

// Administration › Observability lists, for each cluster, the monitors
// that honour their targets' labels (the trap "The scoping trusts the
// namespace label"): kube-state-metrics and the kubelet expected in the
// exporters' namespaces (the source's, or the proposed store's, and
// kube-system), an application's not; a monitor that honours none is left
// out. Only a SuperAdmin sees them.
func TestMetricSourcesListTheMonitorsThatHonourLabels(t *testing.T) {
	svc := metrics.New(metrics.Options{Enabled: true})
	srv, c, _, _, local, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.Metrics = svc })
	local.Put(operatedService())
	local.Put(serviceMonitor("monitoring", "obs-kube-state-metrics", true, map[string]any{"app.kubernetes.io/name": "kube-state-metrics"}))
	local.Put(serviceMonitor("monitoring", "obs-kubelet", true, map[string]any{"k8s-app": "kubelet"}, "kube-system"))
	local.Put(serviceMonitor("analytics", "engine-metrics", true, map[string]any{"app": "engine"}))
	local.Put(serviceMonitor("monitoring", "obs-node-exporter", false, map[string]any{"app.kubernetes.io/name": "prometheus-node-exporter"}))
	base := srv.URL + "/api/v1/admin/metrics/sources"

	_, got := send(t, c, http.MethodGet, base+"/local", "")
	row := rowOf(t, got)
	if row.MonitorsState != "listed" || len(row.Monitors) != 3 {
		t.Fatalf("monitors %s %+v", row.MonitorsState, row.Monitors)
	}
	want := []struct {
		name     string
		expected bool
	}{{"obs-kube-state-metrics", true}, {"obs-kubelet", true}, {"engine-metrics", false}}
	for i, w := range want {
		if m := row.Monitors[i]; m.Name != w.name || m.Expected != w.expected || m.Kind != platform.KindServiceMonitor {
			t.Errorf("monitor %d: %+v, want %s expected=%v", i, m, w.name, w.expected)
		}
	}

	// A source saved elsewhere moves the trusted namespace with it.
	if resp, got := send(t, c, http.MethodPut, base+"/local", `{"kind":"proxy","namespace":"observability","service":"prom","port":9090}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("save: %s %s", resp.Status, got)
	}
	_, got = send(t, c, http.MethodGet, base, "")
	var list metricSourcesView
	if err := json.Unmarshal([]byte(got), &list); err != nil || len(list.Clusters) != 1 {
		t.Fatalf("%v %s", err, got)
	}
	for _, m := range list.Clusters[0].Monitors {
		if m.Expected != (m.Name == "obs-kubelet") {
			t.Errorf("with the source in observability: %+v", m)
		}
	}

	if resp, _ := send(t, signIn(t, srv, "viewer@corp.example"), http.MethodGet, base, ""); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a viewer: %s", resp.Status)
	}
}
