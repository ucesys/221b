package platform

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func svc(ns, name string, labels map[string]string, ports ...corev1.ServicePort) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: labels}, Spec: corev1.ServiceSpec{Ports: ports}}
}

func sport(name string, port int32) corev1.ServicePort {
	return corev1.ServicePort{Name: name, Port: port}
}

// The objects of each stack, with the products' own labels and naming
// patterns as their charts and operators make them (release names made
// up), yield the source the console proposes (MX-03).
func TestDetectMetricsStores(t *testing.T) {
	// kube-prometheus-stack, release "obs": the operator's Service, the
	// stack's own, and its other Services, none of them a store.
	kps := []runtime.Object{
		svc("monitoring", "prometheus-operated", map[string]string{"app.kubernetes.io/managed-by": "prometheus-operator", "managed-by": "prometheus-operator", "operated-prometheus": "true"},
			sport("http-web", 9090), sport("grpc", 10901)),
		svc("monitoring", "obs-kube-prometheus-stack-prometheus", map[string]string{"app": "kube-prometheus-stack-prometheus", "app.kubernetes.io/part-of": "kube-prometheus-stack", "release": "obs", "self-monitor": "true"},
			sport("http-web", 9090), sport("reloader-web", 8080)),
		svc("monitoring", "alertmanager-operated", map[string]string{"managed-by": "prometheus-operator", "operated-alertmanager": "true"}, sport("http-web", 9093)),
		svc("monitoring", "obs-kube-state-metrics", map[string]string{"app.kubernetes.io/name": "kube-state-metrics"}, sport("http", 8080)),
		svc("monitoring", "obs-prometheus-node-exporter", map[string]string{"app.kubernetes.io/name": "prometheus-node-exporter"}, sport("http-metrics", 9100)),
		svc("monitoring", "obs-grafana", map[string]string{"app.kubernetes.io/name": "grafana"}, sport("http-web", 80)),
		svc("monitoring", "thanos-query", nil, sport("http", 9090)),
		svc("monitoring", "thanos-query-grpc", nil, sport("grpc", 10901)),
	}
	sets := []runtime.Object{
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring", Name: "prometheus-obs-kube-prometheus-stack-prometheus",
			Labels: map[string]string{"app.kubernetes.io/name": "prometheus", "operator.prometheus.io/name": "obs-kube-prometheus-stack-prometheus", "operator.prometheus.io/shard": "0"}}},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring", Name: "alertmanager-obs", Labels: map[string]string{"app.kubernetes.io/name": "alertmanager"}}},
	}
	got := DetectMetrics(fake{"services": kps, "statefulsets": sets})
	want := []MetricsStore{
		{Stack: StackOperator, Namespace: "monitoring", Service: "prometheus-operated", Port: 9090, Instances: 1},
		{Stack: StackKubePrometheus, Namespace: "monitoring", Service: "obs-kube-prometheus-stack-prometheus", Port: 9090},
		{Stack: StackThanos, Namespace: "monitoring", Service: "thanos-query", Port: 9090},
	}
	if len(got) != len(want) {
		t.Fatalf("kube-prometheus-stack: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("kube-prometheus-stack %d: %+v, want %+v", i, got[i], want[i])
		}
	}

	for _, c := range []struct {
		name string
		objs []runtime.Object
		want MetricsStore
	}{
		{"Rancher's monitoring chart", []runtime.Object{
			svc(RancherNamespace, "rancher-monitoring-prometheus", map[string]string{"app": "rancher-monitoring-prometheus", "chart": "rancher-monitoring-100.0.0", "release": "rancher-monitoring"}, sport("nginx-http", 8081), sport("http-web", 9090)),
		}, MetricsStore{Stack: StackRancher, Namespace: RancherNamespace, Service: "rancher-monitoring-prometheus", Port: 9090}},
		{"kube-prometheus-stack where newer Rancher expects it", []runtime.Object{
			svc(RancherNamespace, "monitoring-kube-prometheus-stack-prometheus", map[string]string{"app": "kube-prometheus-stack-prometheus"}, sport("http-web", 9090)),
		}, MetricsStore{Stack: StackRancher, Namespace: RancherNamespace, Service: "monitoring-kube-prometheus-stack-prometheus", Port: 9090}},
		{"the community prometheus chart", []runtime.Object{
			svc("metrics", "lab-prom-server", map[string]string{"app.kubernetes.io/name": "prometheus", "app.kubernetes.io/component": "server", "app.kubernetes.io/instance": "lab-prom", "helm.sh/chart": "prometheus-27.0.0"}, sport("http", 80)),
			svc("metrics", "lab-prom-kube-state-metrics", map[string]string{"app.kubernetes.io/name": "kube-state-metrics"}, sport("http", 8080)),
		}, MetricsStore{Stack: StackPrometheusChart, Namespace: "metrics", Service: "lab-prom-server", Port: 80}},
		// A release named prometheus: the chart drops the release's name.
		{"the community prometheus chart, release prometheus", []runtime.Object{
			svc("monitoring", "prometheus-server", map[string]string{"app.kubernetes.io/name": "prometheus", "app.kubernetes.io/component": "server", "app.kubernetes.io/instance": "prometheus", "app.kubernetes.io/version": "v3.6.0"}, sport("http", 80)),
		}, MetricsStore{Stack: StackPrometheusChart, Namespace: "monitoring", Service: "prometheus-server", Port: 80}},
		{"the community prometheus chart, older labels", []runtime.Object{
			svc("metrics", "old-prometheus-server", map[string]string{"app": "prometheus", "component": "server"}, corev1.ServicePort{Port: 80}),
		}, MetricsStore{Stack: StackPrometheusChart, Namespace: "metrics", Service: "old-prometheus-server", Port: 80}},
		{"VictoriaMetrics single-node chart", []runtime.Object{
			svc("vm", "vms-victoria-metrics-single-server", map[string]string{"app": "server", "app.kubernetes.io/name": "victoria-metrics-single"}, sport("http", 8428)),
		}, MetricsStore{Stack: StackVictoriaMetrics, Namespace: "vm", Service: "vms-victoria-metrics-single-server", Port: 8428}},
		{"VictoriaMetrics cluster chart", []runtime.Object{
			svc("vm", "vmc-victoria-metrics-cluster-vmselect", map[string]string{"app": "vmselect", "app.kubernetes.io/name": "victoria-metrics-cluster"}, sport("http", 8481)),
			svc("vm", "vmc-victoria-metrics-cluster-vminsert", map[string]string{"app": "vminsert", "app.kubernetes.io/name": "victoria-metrics-cluster"}, sport("http", 8480)),
		}, MetricsStore{Stack: StackVictoriaMetrics, Namespace: "vm", Service: "vmc-victoria-metrics-cluster-vmselect", Port: 8481, PathPrefix: "/select/0/prometheus"}},
		{"VictoriaMetrics operator's VMSingle", []runtime.Object{
			svc("vm", "vmsingle-main", map[string]string{"app.kubernetes.io/name": "vmsingle", "managed-by": "vm-operator"}, sport("http", 8429)),
		}, MetricsStore{Stack: StackVictoriaMetrics, Namespace: "vm", Service: "vmsingle-main", Port: 8429}},
		{"VictoriaMetrics operator's VMCluster", []runtime.Object{
			svc("vm", "vmselect-main", map[string]string{"app.kubernetes.io/name": "vmselect", "managed-by": "vm-operator"}, sport("http", 8481)),
		}, MetricsStore{Stack: StackVictoriaMetrics, Namespace: "vm", Service: "vmselect-main", Port: 8481, PathPrefix: "/select/0/prometheus"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := DetectMetrics(fake{"services": c.objs})
			if len(got) != 1 || got[0] != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}

	// Nothing of a store: nothing proposed, and Install monitoring offered.
	none := fake{"services": {svc("default", "kubernetes", nil, sport("https", 443)), svc("web", "prometheus-exporter", map[string]string{"app": "prometheus-exporter"}, sport("metrics", 9100))}}
	if got := DetectMetrics(none); len(got) != 0 {
		t.Errorf("nothing: %+v", got)
	}
	// A store's Service with no port to read from is not one.
	if got := DetectMetrics(fake{"services": {svc("monitoring", "prometheus-operated", map[string]string{"operated-prometheus": "true"}, sport("grpc", 10901), sport("other", 1))}}); len(got) != 0 {
		t.Errorf("no port: %+v", got)
	}
	if StackName(StackRancher) != "Rancher monitoring" || StackName("x") != "x" {
		t.Error("names")
	}
}
