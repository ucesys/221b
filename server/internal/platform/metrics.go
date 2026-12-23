package platform

import (
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

// --- Observability (Phase 14, MX-03): where a cluster's metrics are kept ---
//
// The console proposes a metrics source from the cluster's cache: the
// Services of the stacks that run a Prometheus, or a store that answers its
// API. Only the products' own labels and naming patterns are matched,
// never a release's name, which is the installer's.

// The stacks a metrics store is found as, in the order the design looks
// for them (docs/observability.md, Finding it).
const (
	// StackOperator is a Prometheus object of the Prometheus Operator: the
	// Service the operator makes for it (prometheus-operated).
	StackOperator = "operator"
	// StackKubePrometheus is kube-prometheus-stack's own Service.
	StackKubePrometheus = "kube-prometheus-stack"
	// StackRancher is Rancher's monitoring, in cattle-monitoring-system:
	// the rancher-monitoring chart, or the kube-prometheus-stack newer
	// Rancher releases expect there.
	StackRancher = "rancher-monitoring"
	// StackPrometheusChart is the Prometheus community's plain prometheus
	// chart, the one 221B's preset installs (MX-38).
	StackPrometheusChart = "prometheus"
	// StackVictoriaMetrics is VictoriaMetrics: its single-node or cluster
	// chart, or its operator's VMSingle or VMCluster.
	StackVictoriaMetrics = "victoriametrics"
	// StackThanos is a Thanos query in front of one or more Prometheus.
	// The design names no Thanos; it is offered, never proposed first.
	StackThanos = "thanos"
)

var stackNames = map[string]string{
	StackOperator:        "Prometheus Operator",
	StackKubePrometheus:  "kube-prometheus-stack",
	StackRancher:         "Rancher monitoring",
	StackPrometheusChart: "the Prometheus community chart",
	StackVictoriaMetrics: "VictoriaMetrics",
	StackThanos:          "Thanos query",
}

var stackOrder = map[string]int{
	StackOperator: 0, StackKubePrometheus: 1, StackRancher: 2, StackPrometheusChart: 3, StackVictoriaMetrics: 4, StackThanos: 5,
}

// StackName is how a page names a stack: "Prometheus Operator".
func StackName(stack string) string {
	if n, ok := stackNames[stack]; ok {
		return n
	}
	return stack
}

// RancherNamespace is where Rancher installs its monitoring.
const RancherNamespace = "cattle-monitoring-system"

// MetricsStore is a store found in a cluster's cache: a Service that
// answers Prometheus's HTTP API.
type MetricsStore struct {
	Stack     string `json:"stack"`
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
	Port      int    `json:"port"`
	// PathPrefix is where the API is under the Service: "" for
	// Prometheus, "/select/0/prometheus" for VictoriaMetrics' vmselect.
	PathPrefix string `json:"pathPrefix,omitempty"`
	// Instances is how many Prometheus objects the operator's Service
	// serves together (its StatefulSets); 0 when not counted.
	Instances int `json:"instances,omitempty"`
}

// DetectMetrics lists the metrics stores in a cluster's cache, the design's
// first choice first: the one the console proposes. Empty when there is
// none, and the page offers Install monitoring.
func DetectMetrics(src Source) []MetricsStore {
	var out []MetricsStore
	for _, o := range src.Objects("services", "") {
		svc, ok := o.(*corev1.Service)
		if !ok {
			continue
		}
		if m, ok := storeOf(svc); ok {
			if m.Stack == StackOperator {
				m.Instances = operatorInstances(src, svc.Namespace)
			}
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if stackOrder[a.Stack] != stackOrder[b.Stack] {
			return stackOrder[a.Stack] < stackOrder[b.Stack]
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Service < b.Service
	})
	return out
}

// storeOf says whether a Service is a metrics store's, by its labels.
func storeOf(svc *corev1.Service) (MetricsStore, bool) {
	l := svc.Labels
	m := MetricsStore{Namespace: svc.Namespace, Service: svc.Name}
	switch {
	// The operator labels the Service it governs its Prometheus pods with.
	case l["operated-prometheus"] == "true":
		m.Stack, m.Port = StackOperator, port(svc, 9090, "web", "http-web")
	// kube-prometheus-stack's Service of its Prometheus; Rancher's
	// monitoring chart is a fork of it whose app label says rancher.
	case l["app"] == "rancher-monitoring-prometheus":
		m.Stack, m.Port = StackRancher, port(svc, 9090, "http-web", "web")
	case l["app"] == "kube-prometheus-stack-prometheus":
		m.Stack, m.Port = StackKubePrometheus, port(svc, 9090, "http-web", "web")
		if svc.Namespace == RancherNamespace {
			m.Stack = StackRancher
		}
	// The community chart labels its server's Service as the server
	// component of prometheus (older releases: app and component).
	case l["app.kubernetes.io/name"] == "prometheus" && l["app.kubernetes.io/component"] == "server",
		l["app"] == "prometheus" && l["component"] == "server":
		m.Stack, m.Port = StackPrometheusChart, port(svc, 80, "http")
	// VictoriaMetrics: the single-node chart, the cluster chart's vmselect,
	// and its operator's VMSingle and VMCluster's vmselect.
	case l["app.kubernetes.io/name"] == "victoria-metrics-single" && (l["app"] == "server" || l["app.kubernetes.io/component"] == "server"),
		l["app.kubernetes.io/name"] == "vmsingle":
		m.Stack, m.Port = StackVictoriaMetrics, port(svc, 8428, "http")
	case l["app.kubernetes.io/name"] == "victoria-metrics-cluster" && (l["app"] == "vmselect" || l["app.kubernetes.io/component"] == "vmselect"),
		l["app.kubernetes.io/name"] == "vmselect":
		m.Stack, m.Port, m.PathPrefix = StackVictoriaMetrics, port(svc, 8481, "http"), "/select/0/prometheus"
	// Thanos query: the Bitnami chart's labels, kube-thanos' component, or
	// the name most installations give it.
	case l["app.kubernetes.io/name"] == "thanos" && l["app.kubernetes.io/component"] == "query",
		l["app.kubernetes.io/component"] == "query-layer",
		strings.HasSuffix(svc.Name, "thanos-query") && !strings.HasSuffix(svc.Name, "-grpc"):
		m.Stack, m.Port = StackThanos, port(svc, 9090, "http")
	default:
		return m, false
	}
	return m, m.Port > 0
}

// port is the Service's port of one of the names, else the one numbered
// def, else its only port; 0 when none fits.
func port(svc *corev1.Service, def int, names ...string) int {
	for _, n := range names {
		for _, p := range svc.Spec.Ports {
			if p.Name == n {
				return int(p.Port)
			}
		}
	}
	for _, p := range svc.Spec.Ports {
		if int(p.Port) == def {
			return def
		}
	}
	if len(svc.Spec.Ports) == 1 {
		return int(svc.Spec.Ports[0].Port)
	}
	return 0
}

// operatorInstances counts the Prometheus objects whose pods the operator's
// Service of a namespace selects: the StatefulSets it made for them.
func operatorInstances(src Source, namespace string) int {
	names := map[string]bool{}
	for _, o := range src.Objects("statefulsets", namespace) {
		if s, ok := o.(*appsv1.StatefulSet); ok {
			if n := s.Labels["operator.prometheus.io/name"]; n != "" && s.Labels["app.kubernetes.io/name"] == "prometheus" {
				names[n] = true
			}
		}
	}
	return len(names)
}
