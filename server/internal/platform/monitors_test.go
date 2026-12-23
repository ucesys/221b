package platform

import (
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// monitor is a ServiceMonitor or PodMonitor as the API server serves it:
// its endpoints' honorLabels, its selector and its namespaces.
func monitor(kind, ns, name string, honour []bool, selects map[string]any, nsSel map[string]any) *unstructured.Unstructured {
	var eps []any
	for _, h := range honour {
		ep := map[string]any{"port": "http-metrics", "interval": "30s"}
		if h {
			ep["honorLabels"] = true
		}
		eps = append(eps, ep)
	}
	field := "endpoints"
	if kind == KindPodMonitor {
		field = "podMetricsEndpoints"
	}
	spec := map[string]any{field: eps, "selector": map[string]any{"matchLabels": selects}}
	if nsSel != nil {
		spec["namespaceSelector"] = nsSel
	}
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "monitoring.coreos.com/v1", "kind": kind,
		"metadata": map[string]any{"namespace": ns, "name": name, "uid": "u-" + name, "resourceVersion": "7", "annotations": map[string]any{"big": "dropped"}},
		"spec":     spec}}
}

func summary(t *testing.T, u *unstructured.Unstructured) runtime.Object {
	t.Helper()
	o, err := SummarizeMonitor(u)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := o.(*MonitorSummary)
	if !ok {
		t.Fatalf("%T", o)
	}
	return m
}

// The cache keeps of a monitor what the list needs: its endpoints, how
// many honour labels, what it selects and where; a PodMonitor's endpoints
// are its podMetricsEndpoints; anything else passes as it is.
func TestSummarizeMonitor(t *testing.T) {
	m := summary(t, monitor(KindServiceMonitor, "monitoring", "obs-kubelet", []bool{true, true, false},
		map[string]any{"app.kubernetes.io/name": "kubelet", "k8s-app": "kubelet"}, map[string]any{"matchNames": []any{"kube-system"}})).(*MonitorSummary)
	if m.Name != "obs-kubelet" || m.Namespace != "monitoring" || m.Kind != KindServiceMonitor || m.Endpoints != 3 || m.Honouring != 2 ||
		m.Selects["k8s-app"] != "kubelet" || !reflect.DeepEqual(m.TargetNamespaces(), []string{"kube-system"}) || m.AnyNamespace || len(m.Annotations) != 0 {
		t.Fatalf("%+v", m)
	}
	cp := m.DeepCopyObject().(*MonitorSummary)
	cp.Selects["k8s-app"], cp.Namespaces[0] = "x", "y"
	if m.Selects["k8s-app"] != "kubelet" || m.Namespaces[0] != "kube-system" {
		t.Error("a copy shares its maps")
	}
	p := summary(t, monitor(KindPodMonitor, "shop", "orders", []bool{true}, map[string]any{"app": "orders"}, map[string]any{"any": true})).(*MonitorSummary)
	if p.Kind != KindPodMonitor || p.Endpoints != 1 || p.Honouring != 1 || !p.AnyNamespace || p.TargetNamespaces() != nil {
		t.Fatalf("%+v", p)
	}
	own := summary(t, monitor(KindServiceMonitor, "shop", "web", []bool{false}, nil, nil)).(*MonitorSummary)
	if !reflect.DeepEqual(own.TargetNamespaces(), []string{"shop"}) || own.Honouring != 0 {
		t.Fatalf("%+v", own)
	}
	if o, _ := SummarizeMonitor("other"); o != "other" {
		t.Error("something else was changed")
	}
}

// Only the monitors that honour labels are listed: kube-state-metrics and
// the kubelet first, expected where they scrape only the exporters'
// namespaces; the same exporters scraped anywhere else, and every other
// monitor that honours labels (an application, Grafana), are not
// expected; a monitor that honours none is left out.
func TestHonouringMonitors(t *testing.T) {
	sum := func(u *unstructured.Unstructured) runtime.Object { return summary(t, u) }
	src := fake{
		"servicemonitors": {
			sum(monitor(KindServiceMonitor, "monitoring", "obs-kube-state-metrics", []bool{true}, map[string]any{"app.kubernetes.io/name": "kube-state-metrics", "app.kubernetes.io/instance": "obs"}, nil)),
			sum(monitor(KindServiceMonitor, "monitoring", "obs-kubelet", []bool{true, true, true}, map[string]any{"app.kubernetes.io/name": "kubelet", "k8s-app": "kubelet"}, map[string]any{"matchNames": []any{"kube-system"}})),
			sum(monitor(KindServiceMonitor, "monitoring", "obs-grafana", []bool{true}, map[string]any{"app.kubernetes.io/name": "grafana"}, nil)),
			sum(monitor(KindServiceMonitor, "monitoring", "obs-node-exporter", []bool{false}, map[string]any{"app.kubernetes.io/name": "prometheus-node-exporter"}, nil)),
			sum(monitor(KindServiceMonitor, "analytics", "engine-metrics", []bool{false, true}, map[string]any{"app": "engine"}, nil)),
			// kube-state-metrics' labels on a monitor of another namespace's
			// targets: it could name any namespace.
			sum(monitor(KindServiceMonitor, "shop", "kube-state-metrics", []bool{true}, map[string]any{"app.kubernetes.io/name": "kube-state-metrics"}, nil)),
			sum(monitor(KindServiceMonitor, "monitoring", "everywhere-kubelet", []bool{true}, map[string]any{"k8s-app": "kubelet"}, map[string]any{"any": true})),
		},
		"podmonitors": {
			sum(monitor(KindPodMonitor, "billing", "invoices", []bool{true}, map[string]any{"app": "invoices"}, nil)),
			sum(monitor(KindPodMonitor, "billing", "quiet", []bool{false}, map[string]any{"app": "quiet"}, nil)),
		},
	}
	got := HonouringMonitors(src, []string{"kube-system", "monitoring"})
	type row struct {
		kind, ns, name, exporter string
		expected                 bool
		honouring, endpoints     int
	}
	var rows []row
	for _, m := range got {
		rows = append(rows, row{m.Kind, m.Namespace, m.Name, m.Exporter, m.Expected, m.Honouring, m.Endpoints})
	}
	want := []row{
		{KindServiceMonitor, "monitoring", "obs-kube-state-metrics", ExporterKubeStateMetrics, true, 1, 1},
		{KindServiceMonitor, "monitoring", "obs-kubelet", ExporterKubelet, true, 3, 3},
		{KindServiceMonitor, "analytics", "engine-metrics", "", false, 1, 2},
		{KindPodMonitor, "billing", "invoices", "", false, 1, 1},
		{KindServiceMonitor, "monitoring", "everywhere-kubelet", ExporterKubelet, false, 1, 1},
		{KindServiceMonitor, "monitoring", "obs-grafana", "", false, 1, 1},
		{KindServiceMonitor, "shop", "kube-state-metrics", ExporterKubeStateMetrics, false, 1, 1},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("got\n%v\nwant\n%v", rows, want)
	}
	if !got[4].AnyNamespace || len(got[4].Targets) != 0 || !reflect.DeepEqual(got[1].Targets, []string{"kube-system"}) || !reflect.DeepEqual(got[0].Targets, []string{"monitoring"}) {
		t.Errorf("targets %+v", got)
	}
	// With no source, kube-state-metrics' own namespace is not trusted.
	if alone := HonouringMonitors(src, []string{"kube-system"}); alone[0].Name != "obs-kubelet" || !alone[0].Expected || alone[1].Expected {
		t.Errorf("without the source's namespace: %+v", alone[:2])
	}
	if none := HonouringMonitors(fake{}, nil); none == nil || len(none) != 0 {
		t.Errorf("none: %#v", none)
	}
}
