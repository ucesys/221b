package platform

import (
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// --- Monitors that honour their targets' labels (Phase 14, the trap "The
// scoping trusts the namespace label", docs/observability.md) ---
//
// A person's metrics queries are narrowed by the series' namespace label
// (MX-06). With the Prometheus Operator's defaults that label says where
// the target runs, and a label of the same name the target sends is
// renamed. A ServiceMonitor or PodMonitor whose endpoint sets honorLabels
// lets the target's own labels win, so that target can name any namespace.
// kube-state-metrics and the kubelet are scraped that way on purpose: their
// series carry the namespace of the object they describe, which is what the
// scoping needs. Administration › Observability lists every such monitor,
// so that a SuperAdmin sees which targets are trusted to name their own
// namespace. The console's cache keeps only what that list needs.

// The kinds of monitor, as the operator names them.
const (
	KindServiceMonitor = "ServiceMonitor"
	KindPodMonitor     = "PodMonitor"
)

// MonitorSummary is what the console's cache keeps of a ServiceMonitor or
// PodMonitor (monitoring.coreos.com/v1): its name, how many endpoints it
// has and how many honour the target's labels, what it selects, and where.
type MonitorSummary struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	// Endpoints counts its endpoints (a PodMonitor's podMetricsEndpoints),
	// Honouring those with honorLabels: true.
	Endpoints int
	Honouring int
	// Selects is its selector's matchLabels.
	Selects map[string]string
	// AnyNamespace is namespaceSelector.any; Namespaces its matchNames.
	// With neither it scrapes its own namespace.
	AnyNamespace bool
	Namespaces   []string
}

// DeepCopyObject makes MonitorSummary a runtime.Object, for the cache.
func (m *MonitorSummary) DeepCopyObject() runtime.Object {
	if m == nil {
		return nil
	}
	out := *m
	out.ObjectMeta = *m.ObjectMeta.DeepCopy()
	out.Namespaces = slices.Clone(m.Namespaces)
	if m.Selects != nil {
		out.Selects = make(map[string]string, len(m.Selects))
		for k, v := range m.Selects {
			out.Selects[k] = v
		}
	}
	return &out
}

// TargetNamespaces are the namespaces whose targets it scrapes; nil with
// AnyNamespace.
func (m *MonitorSummary) TargetNamespaces() []string {
	switch {
	case m.AnyNamespace:
		return nil
	case len(m.Namespaces) > 0:
		return m.Namespaces
	}
	return []string{m.Namespace}
}

// SummarizeMonitor is the cache's transform of a monitor read as
// unstructured: anything else passes as it is.
func SummarizeMonitor(obj any) (any, error) {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return obj, nil
	}
	out := &MonitorSummary{TypeMeta: metav1.TypeMeta{Kind: u.GetKind(), APIVersion: u.GetAPIVersion()}}
	out.Name, out.Namespace, out.UID, out.ResourceVersion = u.GetName(), u.GetNamespace(), u.GetUID(), u.GetResourceVersion()
	out.Generation, out.CreationTimestamp, out.Labels = u.GetGeneration(), u.GetCreationTimestamp(), u.GetLabels()
	field := "endpoints"
	if u.GetKind() == KindPodMonitor {
		field = "podMetricsEndpoints"
	}
	eps, _, _ := unstructured.NestedSlice(u.Object, "spec", field)
	for _, e := range eps {
		out.Endpoints++
		if m, ok := e.(map[string]any); ok {
			if h, ok := m["honorLabels"].(bool); ok && h {
				out.Honouring++
			}
		}
	}
	out.Selects, _, _ = unstructured.NestedStringMap(u.Object, "spec", "selector", "matchLabels")
	out.AnyNamespace, _, _ = unstructured.NestedBool(u.Object, "spec", "namespaceSelector", "any")
	out.Namespaces, _, _ = unstructured.NestedStringSlice(u.Object, "spec", "namespaceSelector", "matchNames")
	return out, nil
}

// The exporters whose monitors honour labels on purpose.
const (
	ExporterKubeStateMetrics = "kube-state-metrics"
	ExporterKubelet          = "kubelet"
)

// LabelMonitor is a monitor whose targets may name their own labels, the
// namespace among them.
type LabelMonitor struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Endpoints counts its endpoints, Honouring those that honour labels.
	Endpoints int `json:"endpoints"`
	Honouring int `json:"honouring"`
	// Targets are the namespaces whose targets it scrapes; AnyNamespace,
	// every namespace.
	Targets      []string `json:"targets"`
	AnyNamespace bool     `json:"anyNamespace,omitempty"`
	// Exporter is kube-state-metrics or the kubelet when it selects one of
	// them, and Expected says it does so only in the exporters' namespaces
	// (the source's and kube-system), as the stacks do on purpose.
	Exporter string `json:"exporter,omitempty"`
	Expected bool   `json:"expected"`
}

// HonouringMonitors lists the monitors of the cluster's cache that honour
// their targets' labels, those expected first, then by namespace and name.
// exporters are the namespaces kube-state-metrics and the kubelet are
// trusted in: the metrics source's and kube-system, as the scoping reads
// the node and volume families only there.
func HonouringMonitors(src Source, exporters []string) []LabelMonitor {
	out := []LabelMonitor{}
	for _, kind := range []string{"servicemonitors", "podmonitors"} {
		for _, o := range src.Objects(kind, "") {
			m, ok := o.(*MonitorSummary)
			if !ok || m.Honouring == 0 {
				continue
			}
			lm := LabelMonitor{Kind: m.Kind, Namespace: m.Namespace, Name: m.Name, Endpoints: m.Endpoints, Honouring: m.Honouring,
				Targets: slices.Clone(m.TargetNamespaces()), AnyNamespace: m.AnyNamespace, Exporter: exporterOf(m.Selects)}
			if lm.Kind == "" {
				lm.Kind = map[string]string{"servicemonitors": KindServiceMonitor, "podmonitors": KindPodMonitor}[kind]
			}
			if lm.Targets == nil {
				lm.Targets = []string{}
			}
			lm.Expected = lm.Exporter != "" && !lm.AnyNamespace && len(lm.Targets) > 0 && !slices.ContainsFunc(lm.Targets, func(ns string) bool { return !slices.Contains(exporters, ns) })
			out = append(out, lm)
		}
	}
	slices.SortStableFunc(out, func(a, b LabelMonitor) int {
		if a.Expected != b.Expected {
			if a.Expected {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.Namespace, b.Namespace); c != 0 {
			return c
		}
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Kind, b.Kind)
	})
	return out
}

// exporterOf names the exporter a monitor's selector picks by the labels
// kube-prometheus-stack and the operator's own examples give their
// Services: app.kubernetes.io/name, or the kubelet's k8s-app.
func exporterOf(sel map[string]string) string {
	switch {
	case sel["app.kubernetes.io/name"] == ExporterKubeStateMetrics:
		return ExporterKubeStateMetrics
	case sel["app.kubernetes.io/name"] == ExporterKubelet, sel["k8s-app"] == ExporterKubelet:
		return ExporterKubelet
	}
	return ""
}
