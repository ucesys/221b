package metrics

import (
	"net"
	"regexp"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/platform"
)

// --- From a series to an object (MX-05) ---
//
// A series is a name and labels, and exporters do not agree on the labels.
// The console resolves a series to a pod and its workload, a claim, a node
// or the cluster, using its own cache of the cluster for ownership, so that
// it depends on no other metric to make the link.

// What a series is about.
const (
	ObjectPod     = "Pod"
	ObjectClaim   = "PersistentVolumeClaim"
	ObjectNode    = "Node"
	ObjectCluster = "Cluster"
)

// How a series was resolved: the step that named its object.
const (
	ByMapping  = "mapping"
	ByPod      = "pod"
	ByWorkload = "workload"
	ByClaim    = "claim"
	ByNode     = "node"
	ByInstance = "instance"
	ByCluster  = "cluster"
)

// Object is what a series is about.
type Object struct {
	// Kind is Pod, PersistentVolumeClaim, Node, Cluster, or a workload's
	// kind (Deployment…) for a series about the workload itself.
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"`
	// Workload is a pod's: its controller, through a ReplicaSet to its
	// Deployment and through a Job to its CronJob; nil for none.
	Workload *Ref `json:"workload,omitempty"`
	// Found says the object is in the cluster's cache now: a series of a
	// pod that is gone still names it.
	Found bool `json:"found"`
	// By is the step that resolved it.
	By string `json:"by"`
}

// Ref names a workload.
type Ref struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Mapping is how a signature says which labels of an application of its
// own name the object (the fifth step): each a label's name, or "". It is
// asked first, for whoever wrote it knows the application.
type Mapping struct {
	// Namespace is the namespace when no label gives it.
	Namespace      string `json:"namespace,omitempty"`
	NamespaceLabel string `json:"namespaceLabel,omitempty"`
	PodLabel       string `json:"podLabel,omitempty"`
	NodeLabel      string `json:"nodeLabel,omitempty"`
	ClaimLabel     string `json:"claimLabel,omitempty"`
}

// exporters are the exporters that describe other objects than their own
// pod: their scrape target's namespace and pod labels are not the subject.
var exporters = map[string]bool{"kube-state-metrics": true, "prometheus-node-exporter": true, "node-exporter": true}

// workloadLabels are kube-state-metrics' labels of a workload's series.
var workloadLabels = []struct{ label, kind string }{
	{"deployment", "Deployment"}, {"statefulset", "StatefulSet"}, {"daemonset", "DaemonSet"},
	{"replicaset", "ReplicaSet"}, {"job_name", "Job"}, {"cronjob", "CronJob"},
}

// Resolver resolves series against one look at a cluster's cache. Make one
// for a batch of series: it indexes the cache once.
type Resolver struct {
	src     platform.Source
	pods    map[string]*corev1.Pod // namespace/name
	podByIP map[string]*corev1.Pod
	nodes   map[string]*corev1.Node
	nodeIP  map[string]string // address -> node
	owners  map[string]metav1.Object
	claims  map[string]bool
	// exporterPods are the pods of exporters of other objects.
	exporterPods []*corev1.Pod
}

// NewResolver indexes a cluster's cache.
func NewResolver(src platform.Source) *Resolver {
	r := &Resolver{src: src, pods: map[string]*corev1.Pod{}, podByIP: map[string]*corev1.Pod{}, nodes: map[string]*corev1.Node{},
		nodeIP: map[string]string{}, owners: map[string]metav1.Object{}, claims: map[string]bool{}}
	for _, o := range src.Objects("pods", "") {
		if p, ok := o.(*corev1.Pod); ok {
			r.pods[p.Namespace+"/"+p.Name] = p
			if r.isExporter(p) {
				r.exporterPods = append(r.exporterPods, p)
			}
			if p.Status.PodIP != "" && !p.Spec.HostNetwork {
				r.podByIP[p.Status.PodIP] = p
			}
		}
	}
	for _, o := range src.Objects("nodes", "") {
		if n, ok := o.(*corev1.Node); ok {
			r.nodes[n.Name] = n
			for _, a := range n.Status.Addresses {
				if a.Address != "" {
					r.nodeIP[a.Address] = n.Name
				}
			}
		}
	}
	for _, kind := range []string{"replicasets", "deployments", "statefulsets", "daemonsets", "jobs", "cronjobs"} {
		for _, o := range src.Objects(kind, "") {
			if m, ok := o.(metav1.Object); ok {
				r.owners[kind+"/"+m.GetNamespace()+"/"+m.GetName()] = m
			}
		}
	}
	for _, o := range src.Objects("persistentvolumeclaims", "") {
		if c, ok := o.(*corev1.PersistentVolumeClaim); ok {
			r.claims[c.Namespace+"/"+c.Name] = true
		}
	}
	return r
}

// Resolve says what a series is about, from its labels; m is a signature's
// mapping, or nil. The order:
//
//  0. a signature's mapping, where its labels are on the series;
//  1. namespace and pod: the pod, and through its owner the workload,
//     unless the pod is an exporter that describes other objects (the
//     scrape target's own labels, as kube-state-metrics' node series and
//     node exporter's carry them);
//  2. such an exporter's workload labels: the workload;
//  3. namespace and persistentvolumeclaim: the claim;
//  4. a node label: the node;
//  5. node exporter's instance: the node of that address, or the node its
//     exporter pod runs on;
//  6. otherwise the cluster as a whole.
func (r *Resolver) Resolve(labels map[string]string, m *Mapping) Object {
	if o, ok := r.mapped(labels, m); ok {
		return o
	}
	ns, pod := labels["namespace"], labels["pod"]
	target := r.exporterTarget(labels)
	exporterPod := target != nil || r.fromExporter(labels)
	if ns != "" && pod != "" && !exporterPod {
		return r.pod(ns, pod, ByPod)
	}
	if exporterPod && ns != "" {
		for _, w := range workloadLabels {
			if name := labels[w.label]; name != "" {
				return Object{Kind: w.kind, Namespace: ns, Name: name, Found: r.owners[kindKey(w.kind)+"/"+ns+"/"+name] != nil, By: ByWorkload}
			}
		}
	}
	if claim := labels["persistentvolumeclaim"]; ns != "" && claim != "" {
		return Object{Kind: ObjectClaim, Namespace: ns, Name: claim, Found: r.claims[ns+"/"+claim], By: ByClaim}
	}
	if node := labels["node"]; node != "" {
		return Object{Kind: ObjectNode, Name: node, Found: r.nodes[node] != nil, By: ByNode}
	}
	if r.fromNodeExporter(labels, target) {
		if node := r.nodeOfInstance(labels["instance"]); node != "" {
			return Object{Kind: ObjectNode, Name: node, Found: true, By: ByInstance}
		}
		if target != nil && target.Spec.NodeName != "" {
			return Object{Kind: ObjectNode, Name: target.Spec.NodeName, Found: r.nodes[target.Spec.NodeName] != nil, By: ByInstance}
		}
	}
	return Object{Kind: ObjectCluster, Found: true, By: ByCluster}
}

func (r *Resolver) mapped(labels map[string]string, m *Mapping) (Object, bool) {
	if m == nil {
		return Object{}, false
	}
	ns := m.Namespace
	if m.NamespaceLabel != "" && labels[m.NamespaceLabel] != "" {
		ns = labels[m.NamespaceLabel]
	}
	if ns == "" {
		ns = labels["namespace"]
	}
	if v := labels[m.PodLabel]; m.PodLabel != "" && v != "" && ns != "" {
		return r.pod(ns, v, ByMapping), true
	}
	if v := labels[m.ClaimLabel]; m.ClaimLabel != "" && v != "" && ns != "" {
		return Object{Kind: ObjectClaim, Namespace: ns, Name: v, Found: r.claims[ns+"/"+v], By: ByMapping}, true
	}
	if v := labels[m.NodeLabel]; m.NodeLabel != "" && v != "" {
		node := v
		if n := r.nodeOfInstance(v); n != "" {
			node = n
		}
		return Object{Kind: ObjectNode, Name: node, Found: r.nodes[node] != nil, By: ByMapping}, true
	}
	return Object{}, false
}

// isExporter says whether a pod is an exporter of other objects than
// itself: kube-state-metrics or node exporter, by the products' labels.
func (r *Resolver) isExporter(p *corev1.Pod) bool {
	if p == nil {
		return false
	}
	if exporters[p.Labels["app.kubernetes.io/name"]] || exporters[p.Labels["app"]] {
		return true
	}
	for _, c := range p.Spec.Containers {
		if exporters[c.Name] {
			return true
		}
	}
	return false
}

// exporterTarget is the exporter pod a series' pod label names when that
// pod is the series' scrape target, not its subject: kube-state-metrics'
// series about a node or a claim carry its own pod beside the subject's
// namespace (it is scraped with honorLabels), so the pod is looked for
// by its name and the address it was scraped at, in any namespace.
func (r *Resolver) exporterTarget(labels map[string]string) *corev1.Pod {
	name := labels["pod"]
	if name == "" || strings.HasPrefix(labels["__name__"], "kube_pod_") {
		return nil
	}
	if p := r.pods[labels["namespace"]+"/"+name]; p != nil {
		if r.isExporter(p) {
			return p
		}
		return nil
	}
	host := hostOf(labels["instance"])
	for _, p := range r.exporterPods {
		if p.Name == name && (host == "" || p.Status.PodIP == host) {
			return p
		}
	}
	return nil
}

// fromExporter says, without its pod in the cache, whether a series is an
// exporter's about another object: node exporter's metrics, and
// kube-state-metrics' other than a pod's, whose container and job are the
// exporter's own.
func (r *Resolver) fromExporter(labels map[string]string) bool {
	name := labels["__name__"]
	if strings.HasPrefix(name, "node_") {
		return true
	}
	return strings.HasPrefix(name, "kube_") && !strings.HasPrefix(name, "kube_pod_") &&
		(labels["container"] == "kube-state-metrics" || labels["job"] == "kube-state-metrics")
}

// fromNodeExporter says whether a series is node exporter's: its own
// metric names, or its pod or job.
func (r *Resolver) fromNodeExporter(labels map[string]string, target *corev1.Pod) bool {
	if strings.HasPrefix(labels["__name__"], "node_") || strings.Contains(labels["job"], "node-exporter") {
		return true
	}
	if target == nil {
		return false
	}
	name := target.Labels["app.kubernetes.io/name"]
	return name == "prometheus-node-exporter" || name == "node-exporter" || target.Labels["app"] == "node-exporter"
}

// hostOf is an instance's host: its address without the port.
func hostOf(instance string) string {
	host := instance
	if h, _, err := net.SplitHostPort(instance); err == nil {
		host = h
	}
	return strings.Trim(host, "[]")
}

// nodeOfInstance is the node an instance (an address and a port, or a
// name) names: by the node's own addresses or name, else by a pod on the
// pod network that has the address.
func (r *Resolver) nodeOfInstance(instance string) string {
	if instance == "" {
		return ""
	}
	host := hostOf(instance)
	if n, ok := r.nodeIP[host]; ok {
		return n
	}
	if r.nodes[host] != nil {
		return host
	}
	if p, ok := r.podByIP[host]; ok && p.Spec.NodeName != "" {
		return p.Spec.NodeName
	}
	return ""
}

// pod is a pod's object, with its workload from the cache: through its
// controller, or from its name when it is gone and its owner is not.
func (r *Resolver) pod(ns, name, by string) Object {
	o := Object{Kind: ObjectPod, Namespace: ns, Name: name, By: by}
	p := r.pods[ns+"/"+name]
	if p != nil {
		o.Found = true
		o.Workload = r.workloadOf(ns, p.OwnerReferences)
		return o
	}
	o.Workload = r.workloadByName(ns, name)
	return o
}

func (r *Resolver) workloadOf(ns string, refs []metav1.OwnerReference) *Ref {
	for _, ref := range refs {
		if ref.Controller == nil || !*ref.Controller {
			continue
		}
		switch ref.Kind {
		case "ReplicaSet":
			if rs, ok := r.owners["replicasets/"+ns+"/"+ref.Name].(*appsv1.ReplicaSet); ok {
				if w := r.workloadOf(ns, rs.OwnerReferences); w != nil {
					return w
				}
			}
			return &Ref{Kind: "ReplicaSet", Name: ref.Name}
		case "Job":
			if j, ok := r.owners["jobs/"+ns+"/"+ref.Name].(*batchv1.Job); ok {
				if w := r.workloadOf(ns, j.OwnerReferences); w != nil {
					return w
				}
			}
			return &Ref{Kind: "Job", Name: ref.Name}
		default:
			return &Ref{Kind: ref.Kind, Name: ref.Name}
		}
	}
	return nil
}

var (
	// A Deployment's pod: <replicaset>-<5>, its ReplicaSet <deployment>-<hash>.
	podOfReplicaSet = regexp.MustCompile(`^(.+)-[a-z0-9]{5}$`)
	// A StatefulSet's pod: <set>-<ordinal>.
	podOfStatefulSet = regexp.MustCompile(`^(.+)-[0-9]+$`)
)

// workloadByName finds a gone pod's workload from its name, where the
// owner its name points at is still in the cache.
func (r *Resolver) workloadByName(ns, name string) *Ref {
	if m := podOfStatefulSet.FindStringSubmatch(name); m != nil && r.owners["statefulsets/"+ns+"/"+m[1]] != nil {
		return &Ref{Kind: "StatefulSet", Name: m[1]}
	}
	if m := podOfReplicaSet.FindStringSubmatch(name); m != nil {
		if rs, ok := r.owners["replicasets/"+ns+"/"+m[1]].(*appsv1.ReplicaSet); ok {
			if w := r.workloadOf(ns, rs.OwnerReferences); w != nil {
				return w
			}
			return &Ref{Kind: "ReplicaSet", Name: m[1]}
		}
		if r.owners["daemonsets/"+ns+"/"+m[1]] != nil {
			return &Ref{Kind: "DaemonSet", Name: m[1]}
		}
	}
	return nil
}

// kindKey is the cache's name of a workload kind.
func kindKey(kind string) string {
	switch kind {
	case "Deployment":
		return "deployments"
	case "StatefulSet":
		return "statefulsets"
	case "DaemonSet":
		return "daemonsets"
	case "ReplicaSet":
		return "replicasets"
	case "Job":
		return "jobs"
	case "CronJob":
		return "cronjobs"
	}
	return ""
}
