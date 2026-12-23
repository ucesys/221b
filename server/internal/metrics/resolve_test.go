package metrics

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/fake"
)

func ctrl(kind, name string) []metav1.OwnerReference {
	yes := true
	return []metav1.OwnerReference{{Kind: kind, Name: name, Controller: &yes}}
}

func pod(ns, name, node, ip string, labels map[string]string, owners []metav1.OwnerReference, containers ...string) *corev1.Pod {
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: labels, OwnerReferences: owners},
		Spec: corev1.PodSpec{NodeName: node}, Status: corev1.PodStatus{PodIP: ip}}
	for _, c := range containers {
		p.Spec.Containers = append(p.Spec.Containers, corev1.Container{Name: c})
	}
	return p
}

// A cluster with the exporters as kube-prometheus-stack runs them, every
// name and address made up: kube-state-metrics, node exporter on the host
// network, and an application of a Deployment, a StatefulSet and a CronJob.
func resolverCluster() *Resolver {
	src := fake.New()
	for _, n := range []struct{ name, ip string }{{"worker-a", "192.0.2.11"}, {"worker-b", "192.0.2.12"}} {
		src.Put(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: n.name}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: n.ip}, {Type: corev1.NodeHostName, Address: n.name}}}})
	}
	src.Put(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web"}})
	src.Put(&appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web-7d9f8c6b5", OwnerReferences: ctrl("Deployment", "web")}})
	src.Put(&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: "analytics", Name: "engine-executor"}})
	src.Put(&batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "nightly"}})
	src.Put(&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "nightly-29400000", OwnerReferences: ctrl("CronJob", "nightly")}})
	src.Put(&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring", Name: "stack-prometheus-node-exporter"}})
	src.Put(&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "analytics", Name: "data-engine-executor-0"}})

	src.Put(pod("shop", "web-7d9f8c6b5-x2x7q", "worker-a", "10.42.1.10", map[string]string{"app": "web"}, ctrl("ReplicaSet", "web-7d9f8c6b5"), "web"))
	src.Put(pod("analytics", "engine-executor-0", "worker-b", "10.42.2.20", nil, ctrl("StatefulSet", "engine-executor"), "executor"))
	src.Put(pod("analytics", "engine-coordinator-0", "worker-b", "10.42.2.21", nil, nil, "coordinator"))
	src.Put(pod("shop", "nightly-29400000-abcde", "worker-a", "10.42.1.11", nil, ctrl("Job", "nightly-29400000"), "job"))
	src.Put(pod("monitoring", "stack-kube-state-metrics-6c9d7b8f4-qq8zt", "worker-a", "10.42.1.50",
		map[string]string{"app.kubernetes.io/name": "kube-state-metrics"}, ctrl("ReplicaSet", "stack-kube-state-metrics-6c9d7b8f4"), "kube-state-metrics"))
	ne := pod("monitoring", "stack-prometheus-node-exporter-7xk2p", "worker-b", "192.0.2.12",
		map[string]string{"app.kubernetes.io/name": "prometheus-node-exporter"}, ctrl("DaemonSet", "stack-prometheus-node-exporter"), "node-exporter")
	ne.Spec.HostNetwork = true
	src.Put(ne)
	return NewResolver(src)
}

// Each label set, as the kubelet's cAdvisor, kube-state-metrics, node
// exporter, the kubelet's volume stats, the API server and an application
// send them (the shapes of a real kube-prometheus-stack's series, the
// values made up), resolves to the right object (MX-05).
func TestSeriesResolveToTheirObjects(t *testing.T) {
	r := resolverCluster()
	// kube-state-metrics is scraped with honorLabels: a series about a
	// pod carries that pod; one about a node carries the scrape target's
	// own namespace, pod and container beside its node.
	ksm := map[string]string{"container": "kube-state-metrics", "endpoint": "http", "instance": "10.42.1.50:8080", "job": "kube-state-metrics", "service": "stack-kube-state-metrics"}
	with := func(base map[string]string, kv ...string) map[string]string {
		out := map[string]string{}
		for k, v := range base {
			out[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			out[kv[i]] = kv[i+1]
		}
		return out
	}
	ksmTarget := with(ksm, "namespace", "monitoring", "pod", "stack-kube-state-metrics-6c9d7b8f4-qq8zt")
	nodeExporter := map[string]string{"container": "node-exporter", "endpoint": "http-metrics", "instance": "192.0.2.12:9100", "job": "node-exporter",
		"namespace": "monitoring", "pod": "stack-prometheus-node-exporter-7xk2p", "service": "stack-prometheus-node-exporter"}
	kubelet := map[string]string{"endpoint": "https-metrics", "instance": "192.0.2.11:10250", "job": "kubelet", "metrics_path": "/metrics/cadvisor", "service": "stack-kubelet"}

	cases := []struct {
		name   string
		labels map[string]string
		want   Object
	}{
		{"cAdvisor's container memory", with(kubelet, "__name__", "container_memory_working_set_bytes", "container", "web", "id", "/kubepods/x", "image", "registry.example.com/web:1",
			"name", "x", "namespace", "shop", "node", "worker-a", "pod", "web-7d9f8c6b5-x2x7q"),
			Object{Kind: ObjectPod, Namespace: "shop", Name: "web-7d9f8c6b5-x2x7q", Workload: &Ref{"Deployment", "web"}, Found: true, By: ByPod}},
		{"kube-state-metrics on a pod", with(ksm, "__name__", "kube_pod_container_status_restarts_total", "container", "executor", "namespace", "analytics", "pod", "engine-executor-0", "uid", "u-1"),
			Object{Kind: ObjectPod, Namespace: "analytics", Name: "engine-executor-0", Workload: &Ref{"StatefulSet", "engine-executor"}, Found: true, By: ByPod}},
		{"kube-state-metrics' pod info of its own pod", with(ksmTarget, "__name__", "kube_pod_info", "created_by_kind", "ReplicaSet", "node", "worker-a", "uid", "u-2"),
			Object{Kind: ObjectPod, Namespace: "monitoring", Name: "stack-kube-state-metrics-6c9d7b8f4-qq8zt", Workload: &Ref{"ReplicaSet", "stack-kube-state-metrics-6c9d7b8f4"}, Found: true, By: ByPod}},
		{"kube-state-metrics on a node", with(ksmTarget, "__name__", "kube_node_status_condition", "condition", "Ready", "node", "worker-b", "status", "true"),
			Object{Kind: ObjectNode, Name: "worker-b", Found: true, By: ByNode}},
		{"kube-state-metrics on a claim", with(ksmTarget, "__name__", "kube_persistentvolumeclaim_info", "namespace", "analytics", "persistentvolumeclaim", "data-engine-executor-0", "storageclass", "fast", "volumename", "pvc-1"),
			Object{Kind: ObjectClaim, Namespace: "analytics", Name: "data-engine-executor-0", Found: true, By: ByClaim}},
		{"kube-state-metrics on a Deployment", with(ksmTarget, "__name__", "kube_deployment_status_replicas", "namespace", "shop", "deployment", "web"),
			Object{Kind: "Deployment", Namespace: "shop", Name: "web", Found: true, By: ByWorkload}},
		{"kube-state-metrics on a volume", with(ksmTarget, "__name__", "kube_persistentvolume_info", "persistentvolume", "pvc-1", "storageclass", "fast"),
			Object{Kind: ObjectCluster, Found: true, By: ByCluster}},
		{"the kubelet's volume stats", with(kubelet, "__name__", "kubelet_volume_stats_used_bytes", "metrics_path", "/metrics", "namespace", "analytics", "node", "worker-b", "persistentvolumeclaim", "data-engine-executor-0"),
			Object{Kind: ObjectClaim, Namespace: "analytics", Name: "data-engine-executor-0", Found: true, By: ByClaim}},
		{"node exporter", with(nodeExporter, "__name__", "node_memory_MemAvailable_bytes"),
			Object{Kind: ObjectNode, Name: "worker-b", Found: true, By: ByInstance}},
		{"node exporter by a host name", map[string]string{"__name__": "node_load1", "instance": "worker-a:9100", "job": "node-exporter"},
			Object{Kind: ObjectNode, Name: "worker-a", Found: true, By: ByInstance}},
		{"node exporter's address unknown: the node of its pod", with(nodeExporter, "__name__", "node_cpu_seconds_total", "cpu", "0", "mode", "idle", "instance", "203.0.113.9:9100"),
			Object{Kind: ObjectNode, Name: "worker-b", Found: true, By: ByInstance}},
		{"an application's own metric", map[string]string{"__name__": "fabric_connection_drops_total", "container": "executor", "endpoint": "metrics", "instance": "10.42.2.20:9404",
			"job": "engine", "namespace": "analytics", "pod": "engine-executor-0", "service": "engine-metrics"},
			Object{Kind: ObjectPod, Namespace: "analytics", Name: "engine-executor-0", Workload: &Ref{"StatefulSet", "engine-executor"}, Found: true, By: ByPod}},
		{"a CronJob's pod", map[string]string{"__name__": "job_items_total", "namespace": "shop", "pod": "nightly-29400000-abcde"},
			Object{Kind: ObjectPod, Namespace: "shop", Name: "nightly-29400000-abcde", Workload: &Ref{"CronJob", "nightly"}, Found: true, By: ByPod}},
		{"a pod that is gone, of a Deployment that is not", map[string]string{"__name__": "http_requests_total", "namespace": "shop", "pod": "web-7d9f8c6b5-zzzzz"},
			Object{Kind: ObjectPod, Namespace: "shop", Name: "web-7d9f8c6b5-zzzzz", Workload: &Ref{"Deployment", "web"}, By: ByPod}},
		{"a StatefulSet's pod that is gone", map[string]string{"__name__": "x", "namespace": "analytics", "pod": "engine-executor-3"},
			Object{Kind: ObjectPod, Namespace: "analytics", Name: "engine-executor-3", Workload: &Ref{"StatefulSet", "engine-executor"}, By: ByPod}},
		{"the API server", map[string]string{"__name__": "apiserver_request_total", "code": "200", "instance": "192.0.2.11:6443", "job": "apiserver", "namespace": "default", "service": "kubernetes", "verb": "GET"},
			Object{Kind: ObjectCluster, Found: true, By: ByCluster}},
		{"a federated target with no Kubernetes labels", map[string]string{"__name__": "up", "cluster": "edge-01", "instance": "198.51.100.7:9000", "job": "edge"},
			Object{Kind: ObjectCluster, Found: true, By: ByCluster}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := r.Resolve(c.labels, nil)
			if got.Kind != c.want.Kind || got.Namespace != c.want.Namespace || got.Name != c.want.Name || got.Found != c.want.Found || got.By != c.want.By ||
				(got.Workload == nil) != (c.want.Workload == nil) || (got.Workload != nil && *got.Workload != *c.want.Workload) {
				t.Errorf("got %+v (workload %+v), want %+v (workload %+v)", got, got.Workload, c.want, c.want.Workload)
			}
		})
	}
}

// A signature's mapping names the object of an application whose labels
// are its own, before the scrape target's pod (the fifth step).
func TestSeriesResolveByASignaturesMapping(t *testing.T) {
	r := resolverCluster()
	// Scraped from the coordinator, about an executor.
	labels := map[string]string{"__name__": "fabric_connection_drops_total", "executor": "engine-executor-0", "peer_host": "192.0.2.12",
		"namespace": "analytics", "pod": "engine-coordinator-0", "job": "engine"}
	if got := r.Resolve(labels, &Mapping{PodLabel: "executor"}); got.Kind != ObjectPod || got.Name != "engine-executor-0" || got.By != ByMapping || got.Workload == nil || got.Workload.Name != "engine-executor" {
		t.Errorf("by pod: %+v", got)
	}
	if got := r.Resolve(labels, &Mapping{NodeLabel: "peer_host"}); got.Kind != ObjectNode || got.Name != "worker-b" || got.By != ByMapping {
		t.Errorf("by node address: %+v", got)
	}
	if got := r.Resolve(map[string]string{"volume": "data-engine-executor-0"}, &Mapping{Namespace: "analytics", ClaimLabel: "volume"}); got.Kind != ObjectClaim || got.Namespace != "analytics" || !got.Found {
		t.Errorf("by claim: %+v", got)
	}
	// A mapping whose label is not on the series leaves the usual steps.
	if got := r.Resolve(labels, &Mapping{PodLabel: "worker"}); got.Name != "engine-coordinator-0" || got.By != ByPod {
		t.Errorf("label absent: %+v", got)
	}
}
