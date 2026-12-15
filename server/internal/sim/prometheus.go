package sim

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// The simulated cluster's Prometheus (MX-32): a kube-prometheus-stack as
// it looks in a real cluster (the Prometheus Operator's Prometheus and
// monitors, the Services and pods with the labels the chart and the
// operator put on them, node exporter and kube-state-metrics), whose
// store answers through the API server's service proxy, as a console
// reaches a cluster's own Prometheus. The store is a promsim.Prometheus;
// it holds the series of the cluster's nodes, pods and volumes, and the
// scenarios started on it.

// The stack's names, as kube-prometheus-stack makes them for a release
// named kube-prometheus-stack in the namespace monitoring.
const (
	PromNamespace  = "monitoring"
	PromService    = "kube-prometheus-stack-prometheus"
	PromOperated   = "prometheus-operated"
	PromPort       = 9090
	PromPortName   = "http-web"
	promRelease    = "kube-prometheus-stack"
	promChart      = "kube-prometheus-stack-80.1.0"
	promName       = "kube-prometheus-stack-prometheus"
	promPod        = "prometheus-kube-prometheus-stack-prometheus-0"
	nodeExporter   = "kube-prometheus-stack-prometheus-node-exporter"
	stateMetrics   = "kube-prometheus-stack-kube-state-metrics"
	reloaderPort   = 8080
	reloaderName   = "reloader-web"
	consoleAccount = "system:serviceaccount:221b:k8s-console-221b"
)

// chartLabels are the labels kube-prometheus-stack puts on what it makes.
func chartLabels(app string) map[string]string {
	return map[string]string{
		"app":                          app,
		"app.kubernetes.io/instance":   promRelease,
		"app.kubernetes.io/managed-by": "Helm",
		"app.kubernetes.io/part-of":    "kube-prometheus-stack",
		"app.kubernetes.io/version":    "80.1.0",
		"chart":                        promChart,
		"heritage":                     "Helm",
		"release":                      promRelease,
	}
}

// prometheusObjects adds the stack's objects to the cluster.
func (s *Sim) prometheusObjects(now time.Time) {
	created := now.Add(-40 * 24 * time.Hour).Truncate(time.Second)
	ctrl := true

	// The Prometheus server: a StatefulSet the operator makes, its pod on
	// the first worker, the chart's Service and the operator's.
	workers := []string{}
	for _, name := range s.sortedNodeNames() {
		if _, cp := s.nodes[name].Labels["node-role.kubernetes.io/control-plane"]; !cp {
			workers = append(workers, name)
		}
	}
	if len(workers) == 0 {
		workers = s.sortedNodeNames()
	}
	podLabels := map[string]string{
		"app.kubernetes.io/instance":         promName,
		"app.kubernetes.io/managed-by":       "prometheus-operator",
		"app.kubernetes.io/name":             "prometheus",
		"app.kubernetes.io/version":          promsim.Version,
		"apps.kubernetes.io/pod-index":       "0",
		"controller-revision-hash":           "prometheus-" + promName + "-6b8f7d9c4",
		"operator.prometheus.io/name":        promName,
		"operator.prometheus.io/shard":       "0",
		"prometheus":                         promName,
		"statefulset.kubernetes.io/pod-name": promPod,
	}
	sts := &appsv1.StatefulSet{TypeMeta: typeMeta("StatefulSet"), ObjectMeta: objectMeta(PromNamespace, "prometheus-"+promName, created, map[string]string{
		"app.kubernetes.io/instance": promName, "app.kubernetes.io/managed-by": "prometheus-operator", "app.kubernetes.io/name": "prometheus",
		"operator.prometheus.io/mode": "server", "operator.prometheus.io/name": promName, "operator.prometheus.io/shard": "0",
	})}
	one := int32(1)
	sts.Spec = appsv1.StatefulSetSpec{Replicas: &one, ServiceName: PromOperated,
		Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/instance": promName, "app.kubernetes.io/managed-by": "prometheus-operator", "app.kubernetes.io/name": "prometheus", "operator.prometheus.io/name": promName, "operator.prometheus.io/shard": "0", "prometheus": promName}},
		Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: podLabels}}}
	sts.Status = appsv1.StatefulSetStatus{Replicas: 1, ReadyReplicas: 1, CurrentReplicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1, ObservedGeneration: 1}
	sts.Generation = 1
	s.addLocked(sts)

	pod := s.newPod(PromNamespace, promPod, workers[0], 500, 2048, now)
	pod.Labels = podLabels
	pod.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: sts.Name, UID: sts.UID, Controller: &ctrl, BlockOwnerDeletion: &ctrl}}
	pod.Spec.Containers[0].Name = "prometheus"
	pod.Spec.Containers[0].Image = "quay.io/prometheus/prometheus:v" + promsim.Version
	pod.Spec.Containers[0].Ports = []corev1.ContainerPort{{Name: PromPortName, ContainerPort: PromPort, Protocol: corev1.ProtocolTCP}}
	pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "config-reloader", Image: "quay.io/prometheus-operator/prometheus-config-reloader:v0.90.0", Ports: []corev1.ContainerPort{{Name: reloaderName, ContainerPort: reloaderPort, Protocol: corev1.ProtocolTCP}}})
	pod.Spec.ServiceAccountName = "kube-prometheus-stack-prometheus"
	for i := range pod.Status.ContainerStatuses {
		pod.Status.ContainerStatuses[i].Name = "prometheus"
	}
	s.placePod(pod)
	s.putPodLocked(pod, watch.Added)

	svc := &corev1.Service{TypeMeta: typeMeta("Service"), ObjectMeta: objectMeta(PromNamespace, PromService, created, mergeLabels(chartLabels(PromService), map[string]string{"self-monitor": "true"}))}
	svc.Spec = corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP,
		Selector:        map[string]string{"app.kubernetes.io/name": "prometheus", "operator.prometheus.io/name": promName},
		Ports:           []corev1.ServicePort{{Name: PromPortName, Port: PromPort, TargetPort: intstr.FromInt32(PromPort), Protocol: corev1.ProtocolTCP}, {Name: reloaderName, Port: reloaderPort, TargetPort: intstr.FromString(reloaderName), Protocol: corev1.ProtocolTCP}},
		SessionAffinity: corev1.ServiceAffinityNone, IPFamilies: []corev1.IPFamily{corev1.IPv4Protocol},
		ClusterIP: "10.96.200.90", ClusterIPs: []string{"10.96.200.90"}}
	s.addLocked(svc)
	operated := &corev1.Service{TypeMeta: typeMeta("Service"), ObjectMeta: objectMeta(PromNamespace, PromOperated, created, map[string]string{"app.kubernetes.io/managed-by": "prometheus-operator", "managed-by": "prometheus-operator", "operated-prometheus": "true"})}
	operated.Spec = corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: corev1.ClusterIPNone, ClusterIPs: []string{corev1.ClusterIPNone},
		Selector: map[string]string{"app.kubernetes.io/name": "prometheus"},
		Ports:    []corev1.ServicePort{{Name: PromPortName, Port: PromPort, TargetPort: intstr.FromString(PromPortName), Protocol: corev1.ProtocolTCP}, {Name: "grpc", Port: 10901, TargetPort: intstr.FromString("grpc"), Protocol: corev1.ProtocolTCP}}}
	s.addLocked(operated)
	for _, sv := range []*corev1.Service{svc, operated} {
		s.addLocked(promSlice(sv, []*corev1.Pod{pod}, created))
	}

	// Node exporter on every node, on the host's network, and
	// kube-state-metrics on the first worker, each with its Service.
	neLabels := mergeLabels(chartLabels("prometheus-node-exporter"), map[string]string{"app.kubernetes.io/name": "prometheus-node-exporter", "app.kubernetes.io/component": "metrics", "jobLabel": "node-exporter"})
	delete(neLabels, "app")
	ds := &appsv1.DaemonSet{TypeMeta: typeMeta("DaemonSet"), ObjectMeta: objectMeta(PromNamespace, nodeExporter, created, neLabels)}
	ds.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/instance": promRelease, "app.kubernetes.io/name": "prometheus-node-exporter"}}
	ds.Spec.Template.Labels = neLabels
	n := int32(len(s.nodes))
	ds.Status = appsv1.DaemonSetStatus{DesiredNumberScheduled: n, CurrentNumberScheduled: n, NumberReady: n, NumberAvailable: n, UpdatedNumberScheduled: n, ObservedGeneration: 1}
	s.addLocked(ds)
	var exporters []*corev1.Pod
	for i, node := range s.sortedNodeNames() {
		p := s.newPod(PromNamespace, fmt.Sprintf("%s-%s", nodeExporter, exporterSuffix(i)), node, 10, 32, now)
		p.Labels = mergeLabels(neLabels, map[string]string{"controller-revision-hash": "7b9d6c5f4", "pod-template-generation": "1"})
		p.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "DaemonSet", Name: ds.Name, UID: ds.UID, Controller: &ctrl, BlockOwnerDeletion: &ctrl}}
		p.Spec.Containers[0].Name = "node-exporter"
		p.Spec.Containers[0].Image = "quay.io/prometheus/node-exporter:v1.10.2"
		p.Spec.Containers[0].Ports = []corev1.ContainerPort{{Name: "http-metrics", ContainerPort: 9100, HostPort: 9100, Protocol: corev1.ProtocolTCP}}
		p.Spec.HostNetwork = true
		for j := range p.Status.ContainerStatuses {
			p.Status.ContainerStatuses[j].Name = "node-exporter"
		}
		ip := address(s.nodes[node], corev1.NodeInternalIP)
		p.Status.PodIP, p.Status.HostIP, p.Status.PodIPs = ip, ip, []corev1.PodIP{{IP: ip}}
		s.putPodLocked(p, watch.Added)
		exporters = append(exporters, p)
	}
	neSvc := &corev1.Service{TypeMeta: typeMeta("Service"), ObjectMeta: objectMeta(PromNamespace, nodeExporter, created, neLabels)}
	neSvc.Spec = corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.96.200.91", ClusterIPs: []string{"10.96.200.91"}, Selector: ds.Spec.Selector.MatchLabels,
		Ports: []corev1.ServicePort{{Name: "http-metrics", Port: 9100, TargetPort: intstr.FromInt32(9100), Protocol: corev1.ProtocolTCP}}}
	s.addLocked(neSvc)
	s.addLocked(promSlice(neSvc, exporters, created))

	ksmLabels := mergeLabels(chartLabels("kube-state-metrics"), map[string]string{"app.kubernetes.io/name": "kube-state-metrics", "app.kubernetes.io/component": "metrics"})
	delete(ksmLabels, "app")
	dep := &appsv1.Deployment{TypeMeta: typeMeta("Deployment"), ObjectMeta: objectMeta(PromNamespace, stateMetrics, created, ksmLabels)}
	dep.Spec.Replicas = &one
	dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/instance": promRelease, "app.kubernetes.io/name": "kube-state-metrics"}}
	dep.Spec.Template.Labels = ksmLabels
	dep.Status = appsv1.DeploymentStatus{Replicas: 1, ReadyReplicas: 1, AvailableReplicas: 1, UpdatedReplicas: 1, ObservedGeneration: 1}
	s.addLocked(dep)
	ksm := s.newPod(PromNamespace, stateMetrics+"-5d8f6b7c9-x4k2m", workers[len(workers)-1], 20, 128, now)
	ksm.Labels = mergeLabels(ksmLabels, map[string]string{"pod-template-hash": "5d8f6b7c9"})
	ksm.Spec.Containers[0].Name = "kube-state-metrics"
	ksm.Spec.Containers[0].Image = "registry.k8s.io/kube-state-metrics/kube-state-metrics:v2.18.0"
	ksm.Spec.Containers[0].Ports = []corev1.ContainerPort{{Name: "http", ContainerPort: 8080, Protocol: corev1.ProtocolTCP}}
	for j := range ksm.Status.ContainerStatuses {
		ksm.Status.ContainerStatuses[j].Name = "kube-state-metrics"
	}
	s.placePod(ksm)
	s.putPodLocked(ksm, watch.Added)
	ksmSvc := &corev1.Service{TypeMeta: typeMeta("Service"), ObjectMeta: objectMeta(PromNamespace, stateMetrics, created, ksmLabels)}
	ksmSvc.Spec = corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.96.200.92", ClusterIPs: []string{"10.96.200.92"}, Selector: dep.Spec.Selector.MatchLabels,
		Ports: []corev1.ServicePort{{Name: "http", Port: 8080, TargetPort: intstr.FromString("http"), Protocol: corev1.ProtocolTCP}}}
	s.addLocked(ksmSvc)
	s.addLocked(promSlice(ksmSvc, []*corev1.Pod{ksm}, created))
}

// exporterSuffix is a stable five-letter suffix for a DaemonSet's pod.
func exporterSuffix(i int) string {
	const letters = "bcdfghjklmnpqrstvwxz"
	b := []byte{'n', 'e', 'x', 'p', 't'}
	for k := 4; k >= 0 && i > 0; k-- {
		b[k] = letters[i%len(letters)]
		i /= len(letters)
	}
	return string(b)
}

// placePod gives a pod an address from its node's range.
func (s *Sim) placePod(p *corev1.Pod) {
	n := s.nodes[p.Spec.NodeName]
	if n == nil {
		return
	}
	cidr := strings.TrimSuffix(n.Spec.PodCIDR, ".0/24")
	p.Status.PodIP = fmt.Sprintf("%s.%d", cidr, 200+int(uid(p.Name)[0])%50)
	p.Status.PodIPs = []corev1.PodIP{{IP: p.Status.PodIP}}
	p.Status.HostIP = address(n, corev1.NodeInternalIP)
}

func mergeLabels(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// promSlice is the EndpointSlice of one of the stack's Services.
func promSlice(svc *corev1.Service, pods []*corev1.Pod, created time.Time) *discoveryv1.EndpointSlice {
	ctrl := true
	slice := &discoveryv1.EndpointSlice{TypeMeta: typeMeta("EndpointSlice"), ObjectMeta: objectMeta(svc.Namespace, svc.Name+"-sim01", created, map[string]string{"kubernetes.io/service-name": svc.Name, "endpointslice.kubernetes.io/managed-by": "endpointslice-controller.k8s.io"}), AddressType: discoveryv1.AddressTypeIPv4}
	slice.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: svc.Name, UID: svc.UID, Controller: &ctrl, BlockOwnerDeletion: &ctrl}}
	for i := range svc.Spec.Ports {
		sp := svc.Spec.Ports[i]
		port := sp.TargetPort.IntVal
		if sp.TargetPort.Type == intstr.String {
			port = sp.Port
		}
		slice.Ports = append(slice.Ports, discoveryv1.EndpointPort{Name: &svc.Spec.Ports[i].Name, Port: &port, Protocol: &svc.Spec.Ports[i].Protocol})
	}
	for _, p := range pods {
		ready := true
		node := p.Spec.NodeName
		slice.Endpoints = append(slice.Endpoints, discoveryv1.Endpoint{Addresses: []string{p.Status.PodIP}, Conditions: discoveryv1.EndpointConditions{Ready: &ready, Serving: &ready, Terminating: ptrBool(false)}, NodeName: &node,
			TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: p.Namespace, Name: p.Name, UID: p.UID}})
	}
	return slice
}

// operatorObjects are the Prometheus Operator's custom resources of the
// stack, as the API server serves them: the Prometheus, and the monitors
// kube-prometheus-stack makes (kube-state-metrics and the kubelet are
// scraped honouring their labels, as the chart does), with one of an
// application that honours labels too.
func operatorObjects(now time.Time) map[string][]map[string]any {
	created := now.Add(-40 * 24 * time.Hour).UTC().Format(time.RFC3339)
	obj := func(kind, ns, name string, lbl map[string]string, spec map[string]any) map[string]any {
		return map[string]any{"apiVersion": "monitoring.coreos.com/v1", "kind": kind,
			"metadata": map[string]any{"name": name, "namespace": ns, "labels": lbl, "uid": string(uid(kind + "/" + ns + "/" + name)), "creationTimestamp": created, "generation": 1, "resourceVersion": "1"},
			"spec":     spec}
	}
	// A monitor of the chart lives in the stack's namespace and selects
	// Services of the namespace it names.
	monitor := func(ns, name, target, job string, honor bool, selector map[string]string) map[string]any {
		ep := map[string]any{"port": "http-metrics", "interval": "30s"}
		if honor {
			ep["honorLabels"] = true
		}
		return obj("ServiceMonitor", ns, name, chartLabels(name), map[string]any{"jobLabel": job, "endpoints": []any{ep}, "selector": map[string]any{"matchLabels": selector}, "namespaceSelector": map[string]any{"matchNames": []any{target}}})
	}
	prom := obj("Prometheus", PromNamespace, promName, chartLabels(promName), map[string]any{
		"replicas": 1, "retention": "15d", "scrapeInterval": "30s", "evaluationInterval": "30s", "portName": PromPortName,
		"version": "v" + promsim.Version, "image": "quay.io/prometheus/prometheus:v" + promsim.Version,
		"serviceMonitorSelector": map[string]any{"matchLabels": map[string]any{"release": promRelease}},
		"podMonitorSelector":     map[string]any{"matchLabels": map[string]any{"release": promRelease}},
		"ruleSelector":           map[string]any{"matchLabels": map[string]any{"release": promRelease}},
		"serviceAccountName":     "kube-prometheus-stack-prometheus",
	})
	prom["status"] = map[string]any{"availableReplicas": 1, "replicas": 1, "updatedReplicas": 1, "unavailableReplicas": 0, "paused": false,
		"conditions": []any{map[string]any{"type": "Available", "status": "True", "lastTransitionTime": created}, map[string]any{"type": "Reconciled", "status": "True", "lastTransitionTime": created}}}
	return map[string][]map[string]any{
		"prometheuses": {prom},
		"servicemonitors": {
			monitor(PromNamespace, stateMetrics, PromNamespace, "app.kubernetes.io/name", true, map[string]string{"app.kubernetes.io/name": "kube-state-metrics"}),
			monitor(PromNamespace, "kube-prometheus-stack-kubelet", "kube-system", "k8s-app", true, map[string]string{"k8s-app": "kubelet"}),
			monitor(PromNamespace, nodeExporter, PromNamespace, "jobLabel", false, map[string]string{"app.kubernetes.io/name": "prometheus-node-exporter"}),
			monitor(PromNamespace, "kube-prometheus-stack-apiserver", "default", "component", false, map[string]string{"component": "apiserver", "provider": "kubernetes"}),
			// An application whose own labels win, namespace among them.
			monitor("analytics", "exporter", "analytics", "app", true, map[string]string{"app": "exporter"}),
		},
		"podmonitors": {},
	}
}

// ---------- the API server's service proxy ----------

// splitService reads the name of a service proxy request as the API
// server does: "name", "name:port" or "scheme:name:port", the scheme
// http, https or empty, the port a number, a name or empty.
func splitService(id string) (scheme, name, port string, ok bool) {
	parts := strings.Split(id, ":")
	switch len(parts) {
	case 1:
		name = parts[0]
	case 2:
		name, port = parts[0], parts[1]
	case 3:
		scheme, name, port = parts[0], parts[1], parts[2]
	default:
		return "", "", "", false
	}
	if name == "" || (scheme != "" && scheme != "http" && scheme != "https") {
		return "", "", "", false
	}
	return scheme, name, port, true
}

// serviceProxy forwards a request to the stack's Prometheus as the API
// server's service proxy does, with its refusals: an invalid name, a
// Service that is not there, a port it has not, no port named where the
// ports have names, https to a server that speaks http, and a console
// whose Role does not name the Service as asked (see /sim/prometheus/proxy).
func (s *Sim) serviceProxy(w http.ResponseWriter, r *http.Request) {
	ns, id := r.PathValue("ns"), r.PathValue("name")
	s.mu.Lock()
	allowed := s.proxyNames
	s.mu.Unlock()
	// The chart's Role grants get only: a POST through the proxy is the
	// verb create, which it does not grant.
	if allowed != nil && (!allowed[id] || r.Method != http.MethodGet) {
		status(w, http.StatusForbidden, "Forbidden", fmt.Sprintf(`services %q is forbidden: User %q cannot %s resource "services/proxy" in API group "" in the namespace %q`, id, consoleAccount, verbOf(r.Method), ns))
		return
	}
	scheme, name, port, ok := splitService(id)
	if !ok {
		status(w, http.StatusBadRequest, "BadRequest", fmt.Sprintf("invalid service request %q", id))
		return
	}
	s.mu.Lock()
	obj := s.objectLocked("services", ns+"/"+name)
	s.mu.Unlock()
	svc, _ := obj.(*corev1.Service)
	if svc == nil {
		status(w, http.StatusNotFound, "NotFound", fmt.Sprintf("services %q not found", name))
		return
	}
	var sp *corev1.ServicePort
	if n, err := strconv.Atoi(port); err == nil {
		for i := range svc.Spec.Ports {
			if int(svc.Spec.Ports[i].Port) == n {
				sp = &svc.Spec.Ports[i]
			}
		}
		if sp == nil {
			status(w, http.StatusServiceUnavailable, "ServiceUnavailable", fmt.Sprintf("no service port %d found for service %q", n, name))
			return
		}
	} else {
		for i := range svc.Spec.Ports {
			if svc.Spec.Ports[i].Name == port {
				sp = &svc.Spec.Ports[i]
			}
		}
		if sp == nil {
			status(w, http.StatusServiceUnavailable, "ServiceUnavailable", fmt.Sprintf("no endpoints available for service %q", id))
			return
		}
	}
	backend := s.proxyBackend(ns, name, sp)
	if backend == nil {
		status(w, http.StatusServiceUnavailable, "ServiceUnavailable", fmt.Sprintf("no endpoints available for service %q", id))
		return
	}
	if scheme == "https" {
		status(w, http.StatusServiceUnavailable, "ServiceUnavailable", "error trying to reach service: tls: first record does not look like a TLS handshake")
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL = &url.URL{Path: "/" + r.PathValue("path"), RawQuery: r.URL.RawQuery}
	r2.RequestURI = r2.URL.RequestURI()
	r2.Header.Del("Authorization")
	backend.ServeHTTP(w, r2)
}

// proxyBackend is what answers on a Service's port: the Prometheus on
// the stack's web port, the config reloader (which serves no API) on its
// port, and nothing on other Services.
func (s *Sim) proxyBackend(ns, name string, sp *corev1.ServicePort) http.Handler {
	if s.prom == nil || ns != PromNamespace || (name != PromService && name != PromOperated) {
		return nil
	}
	if sp.Port == PromPort {
		return s.prom
	}
	if sp.Port == reloaderPort {
		return http.NotFoundHandler()
	}
	return nil
}

// operatorList serves the operator's resources, read only, and a watch of
// them for the console's cache, which lists and watches its monitors: the
// objects never change, so a watch sends what a streaming list asks for
// (each object, then the bookmark that ends them) and nothing more.
func (s *Sim) operatorList(resource string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ns := r.PathValue("ns")
		var items []any
		for _, o := range s.operator[resource] {
			if ns == "" || o["metadata"].(map[string]any)["namespace"] == ns {
				items = append(items, o)
			}
		}
		if items == nil {
			items = []any{}
		}
		kind := map[string]string{"prometheuses": "Prometheus", "servicemonitors": "ServiceMonitor", "podmonitors": "PodMonitor"}[resource]
		if q := r.URL.Query(); q.Get("watch") == "true" || q.Get("watch") == "1" {
			operatorWatch(w, r, kind, items)
			return
		}
		writeJSON(w, map[string]any{"apiVersion": "monitoring.coreos.com/v1", "kind": kind + "List", "metadata": map[string]any{"resourceVersion": "1"}, "items": items})
	}
}

// operatorWatch is the watch of resources that never change: with
// sendInitialEvents (a streaming list) each as ADDED and the bookmark that
// ends them, then nothing until the client or its timeout ends it.
func operatorWatch(w http.ResponseWriter, r *http.Request, kind string, items []any) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	timeout := 10 * time.Minute
	if t, err := strconv.Atoi(r.URL.Query().Get("timeoutSeconds")); err == nil && t > 0 {
		timeout = time.Duration(t) * time.Second
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if r.URL.Query().Get("sendInitialEvents") == "true" {
		for _, it := range items {
			b, _ := json.Marshal(map[string]any{"type": "ADDED", "object": it})
			w.Write(append(b, '\n'))
		}
		b, _ := json.Marshal(map[string]any{"type": "BOOKMARK", "object": map[string]any{"apiVersion": "monitoring.coreos.com/v1", "kind": kind,
			"metadata": map[string]any{"resourceVersion": "1", "annotations": map[string]any{"k8s.io/initial-events-end": "true"}}}})
		w.Write(append(b, '\n'))
	}
	flusher.Flush()
	select {
	case <-r.Context().Done():
	case <-time.After(timeout):
	}
}

func (s *Sim) operatorGet(resource string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		for _, o := range s.operator[resource] {
			m := o["metadata"].(map[string]any)
			if m["namespace"] == r.PathValue("ns") && m["name"] == r.PathValue("name") {
				writeJSON(w, o)
				return
			}
		}
		status(w, http.StatusNotFound, "NotFound", fmt.Sprintf("%s.monitoring.coreos.com %q not found", resource, r.PathValue("name")))
	}
}

// prometheusRoutes adds the service proxy, the operator's resources and
// the admin API of the stack, when the cluster has one.
func (s *Sim) prometheusRoutes(m *http.ServeMux) {
	if s.prom == nil {
		return
	}
	for _, method := range []string{"GET", "POST"} {
		m.HandleFunc(method+" /api/v1/namespaces/{ns}/services/{name}/proxy/{path...}", s.api(s.serviceProxy))
	}
	for _, res := range []string{"prometheuses", "servicemonitors", "podmonitors"} {
		m.HandleFunc("GET /apis/monitoring.coreos.com/v1/"+res, s.api(s.operatorList(res)))
		m.HandleFunc("GET /apis/monitoring.coreos.com/v1/namespaces/{ns}/"+res, s.api(s.operatorList(res)))
		m.HandleFunc("GET /apis/monitoring.coreos.com/v1/namespaces/{ns}/"+res+"/{name}", s.api(s.operatorGet(res)))
	}
	m.HandleFunc("POST /sim/prometheus/proxy", s.admin(s.setProxy))
	PrometheusAdmin(m, s.prom)
}

// setProxy says which names of the service proxy the console's account
// may use, as the resourceNames of its Role (verb get) do: POST
// /sim/prometheus/proxy with {"names": ["kube-prometheus-stack-prometheus:9090"]}
// allows GET with those only, {"names": []} nothing (no Role), and {}
// every name and method again.
func (s *Sim) setProxy(r *http.Request) error {
	var in struct {
		Names *[]string `json:"names"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.Names == nil {
		s.proxyNames = nil
		return nil
	}
	s.proxyNames = map[string]bool{}
	for _, n := range *in.Names {
		s.proxyNames[n] = true
	}
	return nil
}

// PrometheusAdmin adds the admin API of a simulated Prometheus to a mux:
//
//	GET    /sim/prometheus/scenarios          the scenarios, and which run
//	POST   /sim/prometheus/scenarios/{name}   start one, its zero now or at ?at=-10m
//	DELETE /sim/prometheus/scenarios/{name}   stop one
//	GET    /sim/prometheus/requests           {"requests": n}: how many API requests it answered,
//	                                          for a test that must prove nothing asked (MX-04)
func PrometheusAdmin(m *http.ServeMux, p *promsim.Prometheus) {
	m.HandleFunc("GET /sim/prometheus/requests", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]int{"requests": p.Requests()})
	})
	m.HandleFunc("GET /sim/prometheus/scenarios", func(w http.ResponseWriter, _ *http.Request) {
		running := p.Running()
		type entry struct {
			Name    string `json:"name"`
			About   string `json:"about"`
			Running bool   `json:"running"`
			Zero    string `json:"zero,omitempty"`
		}
		var out []entry
		for _, n := range promsim.ScenarioNames() {
			e := entry{Name: n, About: promsim.ScenarioAbout(n)}
			if z, ok := running[n]; ok {
				e.Running, e.Zero = true, z.UTC().Format(time.RFC3339)
			}
			out = append(out, e)
		}
		writeJSON(w, out)
	})
	m.HandleFunc("POST /sim/prometheus/scenarios/{name}", func(w http.ResponseWriter, r *http.Request) {
		zero := p.Now()
		if at := r.URL.Query().Get("at"); at != "" {
			d, err := time.ParseDuration(at)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			zero = zero.Add(d)
		}
		if err := p.Start(r.PathValue("name"), zero); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	m.HandleFunc("DELETE /sim/prometheus/scenarios/{name}", func(w http.ResponseWriter, r *http.Request) {
		if !p.Stop(r.PathValue("name")) {
			http.Error(w, "not running", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// ---------- the cluster's own series ----------

// SeedPrometheus gives a simulated Prometheus the series of this cluster
// as node exporter, the kubelet and kube-state-metrics publish them,
// varying smoothly around the usage the simulator reports, from its
// retention ago on: the nodes' processor time, memory, file system,
// network and pressure; the pods' processor time and memory against
// their requests and limits, and restarts; the volumes' use.
func (s *Sim) SeedPrometheus(p *promsim.Prometheus) {
	now := s.opts.Now()
	from := now.Add(-p.Retention()).Truncate(time.Minute)
	step := p.ScrapeInterval()
	var gens []promsim.Generated
	s.mu.Lock()
	exporterPod := map[string]string{}
	for _, pod := range s.pods {
		if pod.Namespace == PromNamespace && strings.HasPrefix(pod.Name, nodeExporter+"-") {
			exporterPod[pod.Spec.NodeName] = pod.Name
		}
	}
	const kubelet = "kube-prometheus-stack-kubelet"
	for i, name := range s.sortedNodeNames() {
		n := s.nodes[name]
		ip := address(n, corev1.NodeInternalIP)
		u := s.usage[name]
		cores := n.Status.Capacity.Cpu().Value()
		memTotal := n.Status.Capacity.Memory().Value()
		phase := float64(i) * 0.7
		ready := isReady(n)
		ne := map[string]string{"job": "node-exporter", "instance": ip + ":9100", "namespace": PromNamespace, "pod": firstOf(exporterPod[name], nodeExporter+"-"+exporterSuffix(i)), "service": nodeExporter, "endpoint": "http-metrics", "container": "node-exporter"}
		kl := map[string]string{"job": "kubelet", "instance": ip + ":10250", "namespace": "kube-system", "service": kubelet, "endpoint": "https-metrics", "metrics_path": "/metrics", "node": name}
		with := func(base map[string]string, kv ...string) map[string]string {
			out := mergeLabels(base, nil)
			for k := 0; k+1 < len(kv); k += 2 {
				out[kv[k]] = kv[k+1]
			}
			return out
		}
		up := 0.0
		if ready {
			up = 1
		}
		gens = append(gens,
			constant(with(ne, "__name__", "up"), from, step, up),
			constant(with(kl, "__name__", "up"), from, step, up),
			constant(with(kl, "__name__", "machine_cpu_cores"), from, step, float64(cores)),
			constant(with(kl, "__name__", "machine_memory_bytes"), from, step, float64(memTotal)),
			constant(with(ne, "__name__", "node_memory_MemTotal_bytes"), from, step, float64(memTotal)),
			available(with(ne, "__name__", "node_memory_MemAvailable_bytes"), from, step, float64(memTotal), float64(u[1]), 0.05, phase),
			constant(with(ne, "__name__", "node_filesystem_size_bytes", "device", "/dev/sda1", "fstype", "ext4", "mountpoint", "/"), from, step, 200e9),
			wave(with(ne, "__name__", "node_filesystem_avail_bytes", "device", "/dev/sda1", "fstype", "ext4", "mountpoint", "/"), from, step, 120e9-float64(i)*3e9, 0.02, phase),
			counter(with(ne, "__name__", "node_network_receive_bytes_total", "device", "eth0"), from, step, 2e6+float64(i)*1e5, 0.3, phase),
			counter(with(ne, "__name__", "node_network_transmit_bytes_total", "device", "eth0"), from, step, 1e6+float64(i)*1e5, 0.3, phase+1),
			counter(with(ne, "__name__", "node_pressure_cpu_waiting_seconds_total"), from, step, 0.02, 0.5, phase),
			counter(with(ne, "__name__", "node_pressure_memory_waiting_seconds_total"), from, step, 0.002, 0.5, phase),
			wave(with(ne, "__name__", "node_load1"), from, step, float64(u[0])/1000, 0.2, phase),
			constant(with(ne, "__name__", "node_boot_time_seconds"), from, step, float64(s.boots[name].Unix())),
			constant(map[string]string{"__name__": "kube_node_info", "job": "kube-state-metrics", "instance": "10.96.200.92:8080", "namespace": PromNamespace, "service": stateMetrics, "endpoint": "http", "node": name, "internal_ip": ip, "kubelet_version": n.Status.NodeInfo.KubeletVersion, "os_image": n.Status.NodeInfo.OSImage}, from, step, 1),
		)
		// Processor time by mode: what the node uses, the rest idle.
		used := float64(u[0]) / 1000
		for c := int64(0); c < cores; c++ {
			share := used / float64(cores)
			gens = append(gens,
				counter(with(ne, "__name__", "node_cpu_seconds_total", "cpu", strconv.FormatInt(c, 10), "mode", "user"), from, step, share*0.8, 0.2, phase),
				counter(with(ne, "__name__", "node_cpu_seconds_total", "cpu", strconv.FormatInt(c, 10), "mode", "system"), from, step, share*0.2, 0.2, phase),
				counter(with(ne, "__name__", "node_cpu_seconds_total", "cpu", strconv.FormatInt(c, 10), "mode", "idle"), from, step, math.Max(0.01, 1-share), 0.0, phase),
			)
		}
	}
	ksm := func(kv ...string) map[string]string {
		out := map[string]string{"job": "kube-state-metrics", "instance": "10.96.200.92:8080", "service": stateMetrics, "endpoint": "http"}
		for k := 0; k+1 < len(kv); k += 2 {
			out[kv[k]] = kv[k+1]
		}
		return out
	}
	keys := make([]string, 0, len(s.pods))
	for k := range s.pods {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, key := range keys {
		pod := s.pods[key]
		if pod.Spec.NodeName == "" || pod.Status.Phase != corev1.PodRunning || len(pod.Spec.Containers) == 0 {
			continue
		}
		u, ok := s.podUsage[key]
		if !ok {
			u = [2]int64{5, 16 << 20}
		}
		c := pod.Spec.Containers[0]
		n := s.nodes[pod.Spec.NodeName]
		cad := map[string]string{"job": "kubelet", "instance": address(n, corev1.NodeInternalIP) + ":10250", "metrics_path": "/metrics/cadvisor", "service": kubelet, "endpoint": "https-metrics",
			"namespace": pod.Namespace, "pod": pod.Name, "container": c.Name, "node": pod.Spec.NodeName, "image": c.Image}
		phase := float64(i) * 0.37
		ownerKind, ownerName := "<none>", "<none>"
		if len(pod.OwnerReferences) > 0 {
			ownerKind, ownerName = pod.OwnerReferences[0].Kind, pod.OwnerReferences[0].Name
		}
		gens = append(gens,
			counter(mergeLabels(cad, map[string]string{"__name__": "container_cpu_usage_seconds_total"}), from, step, float64(u[0])/1000, 0.25, phase),
			wave(mergeLabels(cad, map[string]string{"__name__": "container_memory_working_set_bytes"}), from, step, float64(u[1]), 0.08, phase),
			constant(ksm("__name__", "kube_pod_info", "namespace", pod.Namespace, "pod", pod.Name, "node", pod.Spec.NodeName, "host_ip", pod.Status.HostIP, "pod_ip", pod.Status.PodIP, "uid", string(pod.UID), "created_by_kind", ownerKind, "created_by_name", ownerName), from, step, 1),
			constant(ksm("__name__", "kube_pod_owner", "namespace", pod.Namespace, "pod", pod.Name, "uid", string(pod.UID), "owner_kind", ownerKind, "owner_name", ownerName, "owner_is_controller", "true"), from, step, 1),
			constant(ksm("__name__", "kube_pod_container_status_restarts_total", "namespace", pod.Namespace, "pod", pod.Name, "container", c.Name, "uid", string(pod.UID)), from, step, float64(restarts(pod))),
		)
		if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
			gens = append(gens, constant(ksm("__name__", "kube_pod_container_resource_requests", "namespace", pod.Namespace, "pod", pod.Name, "container", c.Name, "node", pod.Spec.NodeName, "uid", string(pod.UID), "resource", "cpu", "unit", "core"), from, step, float64(q.MilliValue())/1000))
		}
		if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
			gens = append(gens, constant(ksm("__name__", "kube_pod_container_resource_requests", "namespace", pod.Namespace, "pod", pod.Name, "container", c.Name, "node", pod.Spec.NodeName, "uid", string(pod.UID), "resource", "memory", "unit", "byte"), from, step, float64(q.Value())))
		}
		if q, ok := c.Resources.Limits[corev1.ResourceCPU]; ok {
			gens = append(gens, constant(ksm("__name__", "kube_pod_container_resource_limits", "namespace", pod.Namespace, "pod", pod.Name, "container", c.Name, "node", pod.Spec.NodeName, "uid", string(pod.UID), "resource", "cpu", "unit", "core"), from, step, float64(q.MilliValue())/1000))
		}
		if q, ok := c.Resources.Limits[corev1.ResourceMemory]; ok {
			gens = append(gens, constant(ksm("__name__", "kube_pod_container_resource_limits", "namespace", pod.Namespace, "pod", pod.Name, "container", c.Name, "node", pod.Spec.NodeName, "uid", string(pod.UID), "resource", "memory", "unit", "byte"), from, step, float64(q.Value())))
		}
	}
	vkeys := make([]string, 0, len(s.volumeUsage))
	for k := range s.volumeUsage {
		vkeys = append(vkeys, k)
	}
	sort.Strings(vkeys)
	for _, key := range vkeys {
		v := s.volumeUsage[key]
		ns, claim, _ := strings.Cut(key, "/")
		lbl := map[string]string{"job": "kubelet", "metrics_path": "/metrics", "service": kubelet, "endpoint": "https-metrics", "namespace": ns, "persistentvolumeclaim": claim}
		gens = append(gens,
			wave(mergeLabels(lbl, map[string]string{"__name__": "kubelet_volume_stats_used_bytes"}), from, step, float64(v[0]), 0.01, 0),
			constant(mergeLabels(lbl, map[string]string{"__name__": "kubelet_volume_stats_capacity_bytes"}), from, step, float64(v[1])),
		)
	}
	// The API server, scraped through the kubernetes Service of default,
	// as kube-prometheus-stack does: its series carry that namespace.
	api := map[string]string{"job": "apiserver", "instance": "10.0.0.1:6443", "namespace": "default", "service": "kubernetes", "endpoint": "https"}
	gens = append(gens,
		constant(mergeLabels(api, map[string]string{"__name__": "up"}), from, step, 1),
		counter(mergeLabels(api, map[string]string{"__name__": "apiserver_request_total", "verb": "GET", "code": "200", "resource": "pods"}), from, step, 20, 0.3, 0),
		counter(mergeLabels(api, map[string]string{"__name__": "apiserver_request_total", "verb": "LIST", "code": "200", "resource": "nodes"}), from, step, 2, 0.3, 1),
	)
	gens = append(gens,
		constant(ksm("__name__", "up", "namespace", PromNamespace, "pod", stateMetrics+"-5d8f6b7c9-x4k2m", "container", "kube-state-metrics"), from, step, 1),
		constant(map[string]string{"__name__": "up", "job": promName, "instance": "10.96.200.90:9090", "namespace": PromNamespace, "pod": promPod, "service": PromService, "endpoint": PromPortName, "container": "prometheus"}, from, step, 1),
		constant(map[string]string{"__name__": "prometheus_build_info", "job": promName, "instance": "10.96.200.90:9090", "namespace": PromNamespace, "pod": promPod, "service": PromService, "endpoint": PromPortName, "container": "prometheus", "version": promsim.Version, "branch": "HEAD", "goarch": "amd64", "goos": "linux"}, from, step, 1),
	)
	s.mu.Unlock()
	p.AddGenerated("cluster", gens, nil)
}

func firstOf(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// constant is a series that keeps one value.
func constant(lbl map[string]string, from time.Time, step time.Duration, v float64) promsim.Generated {
	return promsim.Generated{Labels: lbl, From: from, Step: step, Value: func(time.Time) (float64, bool) { return v, true }}
}

// The period of the simulated series' daily rise and fall.
const wavePeriod = 24 * time.Hour

// wave is a gauge that rises and falls by a share of its base over the day.
func wave(lbl map[string]string, from time.Time, step time.Duration, base, share, phase float64) promsim.Generated {
	w := 2 * math.Pi / wavePeriod.Seconds()
	return promsim.Generated{Labels: lbl, From: from, Step: step, Value: func(t time.Time) (float64, bool) {
		x := float64(t.Unix())
		return base * (1 + share*math.Sin(w*x+phase)), true
	}}
}

// available is what is left of a total as the use waves by a share of
// it over the day, never more than the total nor less than none: the use
// waves, not what is left, so a quiet node's is not above its memory.
func available(lbl map[string]string, from time.Time, step time.Duration, total, used, share, phase float64) promsim.Generated {
	w := 2 * math.Pi / wavePeriod.Seconds()
	return promsim.Generated{Labels: lbl, From: from, Step: step, Value: func(t time.Time) (float64, bool) {
		x := float64(t.Unix())
		return min(total, max(0, total-used*(1+share*math.Sin(w*x+phase)))), true
	}}
}

// counter is a counter whose rate rises and falls by a share of its base
// rate over the day: the integral of that rate since from.
func counter(lbl map[string]string, from time.Time, step time.Duration, rate, share, phase float64) promsim.Generated {
	w := 2 * math.Pi / wavePeriod.Seconds()
	t0 := float64(from.Unix())
	return promsim.Generated{Labels: lbl, From: from, Step: step, Value: func(t time.Time) (float64, bool) {
		x := float64(t.UnixMilli()) / 1000
		return rate * ((x - t0) - share/w*(math.Cos(w*x+phase)-math.Cos(w*t0+phase))), true
	}}
}

// scenarioPods gives the cluster the pods that the scenarios running when
// it starts name in kube_pod_info, so that what their series say is of
// pods the cluster has (MX-15's evaluation asks about analytics/executor-3
// by name, and Sherlock looks it up first): each in its namespace, with
// its StatefulSet, on its node where the cluster has one, else on the
// workers in turn. They are added after the cluster's own series are
// seeded, so the scenario's are their only ones. A scenario started later
// (POST /sim/prometheus/scenarios/…, as the browser tests start them) only
// replays its series, so that it does not change the cluster under the
// other tests, and makes its Helm releases' Secrets, which change no pod
// (releaseSecretsLocked); those of the scenarios running at the start are
// made here.
func (s *Sim) scenarioPods(p *promsim.Prometheus, now time.Time) {
	var names []string
	for name := range p.Running() {
		names = append(names, name)
	}
	sort.Strings(names)
	// The scenarios' Helm releases, now and whenever one is loaded later.
	for _, name := range names {
		s.releaseSecretsLocked(p, name, now)
	}
	p.OnLoad(func(name string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.releaseSecretsLocked(p, name, s.opts.Now())
	})
	// The Ready workers, as a scheduler places pods: on a node planted
	// down, a pod's series would keep arriving from a node that reports
	// nothing.
	var workers []string
	for _, name := range s.sortedNodeNames() {
		if _, cp := s.nodes[name].Labels["node-role.kubernetes.io/control-plane"]; !cp && isReady(s.nodes[name]) {
			workers = append(workers, name)
		}
	}
	if len(workers) == 0 {
		workers = s.sortedNodeNames()
	}
	if len(workers) == 0 {
		return
	}
	created := now.Add(-3 * 24 * time.Hour).Truncate(time.Second)
	ctrl := true
	next := 0
	owned := map[string][]*corev1.Pod{}
	var order []string
	for _, name := range names {
		for _, m := range p.ScenarioPods(name) {
			ns, podName := m["namespace"], m["pod"]
			if s.pods[ns+"/"+podName] != nil {
				continue
			}
			if s.objects["namespaces"] == nil || s.objects["namespaces"][ns] == nil {
				n := &corev1.Namespace{TypeMeta: typeMeta("Namespace"), ObjectMeta: objectMeta("", ns, created, map[string]string{"kubernetes.io/metadata.name": ns})}
				n.Status.Phase = corev1.NamespaceActive
				s.addLocked(n)
			}
			node := m["node"]
			if s.nodes[node] == nil {
				node = workers[next%len(workers)]
				next++
			}
			pod := s.newPod(ns, podName, node, 250, 512, now)
			scenarioContainers(p, pod, now)
			app := firstOf(m["created_by_name"], podName)
			pod.Labels = map[string]string{"app.kubernetes.io/name": app, "statefulset.kubernetes.io/pod-name": podName}
			if m["uid"] != "" {
				pod.UID = types.UID(m["uid"])
			}
			if m["created_by_kind"] == "StatefulSet" && m["created_by_name"] != "" {
				key := ns + "/" + m["created_by_name"]
				if owned[key] == nil {
					order = append(order, key)
				}
				owned[key] = append(owned[key], pod)
			} else {
				delete(pod.Labels, "statefulset.kubernetes.io/pod-name")
				s.placePod(pod)
				s.putPodLocked(pod, watch.Added)
			}
		}
	}
	for _, key := range order {
		ns, name, _ := strings.Cut(key, "/")
		pods := owned[key]
		selector := map[string]string{"app.kubernetes.io/name": name}
		sts, _ := s.objects["statefulsets"][key].(*appsv1.StatefulSet)
		if sts == nil {
			n := int32(len(pods))
			sts = &appsv1.StatefulSet{TypeMeta: typeMeta("StatefulSet"), ObjectMeta: objectMeta(ns, name, created, map[string]string{"app.kubernetes.io/name": name})}
			sts.Spec = appsv1.StatefulSetSpec{Replicas: &n, ServiceName: name, Selector: &metav1.LabelSelector{MatchLabels: selector},
				Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: selector}, Spec: corev1.PodSpec{Containers: templateContainers(pods[0])}}}
			sts.Status = appsv1.StatefulSetStatus{Replicas: n, ReadyReplicas: n, CurrentReplicas: n, UpdatedReplicas: n, AvailableReplicas: n, ObservedGeneration: 1}
			sts.Generation = 1
			s.addLocked(sts)
		}
		for _, pod := range pods {
			pod.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: sts.Name, UID: sts.UID, Controller: &ctrl, BlockOwnerDeletion: &ctrl}}
			s.placePod(pod)
			s.putPodLocked(pod, watch.Added)
		}
	}
}

// releaseSecretsLocked makes the Helm release Secrets a scenario names
// (its release lines, promsim.Release), as Helm 3 and 4 keep a release's
// revisions: one Secret of type helm.sh/release.v1 a revision, named
// sh.helm.release.v1.<release>.v<revision>, labelled name, owner, status,
// version, createdAt and (once superseded) modifiedAt, as Helm labels
// them, its record deployed at the revision's moment;
// the newest revision is deployed and the older ones superseded. Its
// manifest names the scenario's workloads in the release's namespace, as
// kube_pod_info's created_by says them, so that the console tells which
// objects a revision changed. A scenario loaded again replaces them.
func (s *Sim) releaseSecretsLocked(p *promsim.Prometheus, scenario string, now time.Time) {
	rels := p.ScenarioReleases(scenario)
	if len(rels) == 0 {
		return
	}
	newest := map[string]int{}
	// nextOf is when each revision was superseded: the next one's moment.
	nextOf := map[string]time.Time{}
	for i, r := range rels {
		k := r.Namespace + "/" + r.Name
		newest[k] = max(newest[k], r.Revision)
		if i > 0 && rels[i-1].Namespace == r.Namespace && rels[i-1].Name == r.Name {
			nextOf[k+"/"+strconv.Itoa(rels[i-1].Revision)] = r.At
		}
	}
	workloads := map[string][]string{}
	for _, m := range p.ScenarioPods(scenario) {
		kind, name := m["created_by_kind"], m["created_by_name"]
		switch kind {
		case "ReplicaSet":
			if i := strings.LastIndex(name, "-"); i > 0 {
				kind, name = "Deployment", name[:i]
			}
		case "StatefulSet", "DaemonSet", "Job":
		default:
			continue
		}
		doc := "---\napiVersion: apps/v1\nkind: " + kind + "\nmetadata:\n  name: " + name + "\n  namespace: " + m["namespace"] + "\n"
		if kind == "Job" {
			doc = strings.Replace(doc, "apps/v1", "batch/v1", 1)
		}
		if !slices.Contains(workloads[m["namespace"]], doc) {
			workloads[m["namespace"]] = append(workloads[m["namespace"]], doc)
		}
	}
	for _, r := range rels {
		if s.objects["namespaces"] == nil || s.objects["namespaces"][r.Namespace] == nil {
			created := now.Add(-3 * 24 * time.Hour).Truncate(time.Second)
			n := &corev1.Namespace{TypeMeta: typeMeta("Namespace"), ObjectMeta: objectMeta("", r.Namespace, created, map[string]string{"kubernetes.io/metadata.name": r.Namespace})}
			n.Status.Phase = corev1.NamespaceActive
			s.addLocked(n)
		}
		status := "superseded"
		if r.Revision == newest[r.Namespace+"/"+r.Name] {
			status = "deployed"
		}
		at := r.At.Truncate(time.Second)
		rec := kube.HelmRecord{Name: r.Name, Namespace: r.Namespace, Version: r.Revision, Config: map[string]any{"image": map[string]any{"tag": r.Version}},
			Manifest: strings.Join(workloads[r.Namespace], "")}
		rec.Info = kube.HelmRecordInfo{Status: status, Description: "Upgrade complete", FirstDeployed: rels[0].At.Truncate(time.Second).Format(time.RFC3339), LastDeployed: at.Format(time.RFC3339)}
		if r.Revision == 1 {
			rec.Info.Description = "Install complete"
		}
		rec.Chart.Metadata = kube.HelmChartMetadata{Name: r.Chart, Version: r.Version, AppVersion: r.Version}
		name := fmt.Sprintf("sh.helm.release.v1.%s.v%d", r.Name, r.Revision)
		lbl := map[string]string{"name": r.Name, "owner": "helm", "status": status, "version": strconv.Itoa(r.Revision), "createdAt": strconv.FormatInt(at.Unix(), 10)}
		if next, ok := nextOf[r.Namespace+"/"+r.Name+"/"+strconv.Itoa(r.Revision)]; ok {
			lbl["modifiedAt"] = strconv.FormatInt(next.Truncate(time.Second).Unix(), 10)
		}
		sec := &corev1.Secret{TypeMeta: typeMeta("Secret"), ObjectMeta: objectMeta(r.Namespace, name, at, lbl), Type: kube.HelmSecretType, Data: map[string][]byte{"release": kube.EncodeHelmRelease(rec)}}
		event := watch.Added
		if s.objects["secrets"] != nil && s.objects["secrets"][r.Namespace+"/"+name] != nil {
			event = watch.Modified
		}
		s.storeLocked(sec, event)
	}
}

// templateContainers are a pod's containers as its controller's template
// names them: name, image and resources.
func templateContainers(p *corev1.Pod) []corev1.Container {
	out := make([]corev1.Container, 0, len(p.Spec.Containers))
	for _, c := range p.Spec.Containers {
		out = append(out, corev1.Container{Name: c.Name, Image: c.Image, Resources: *c.Resources.DeepCopy()})
	}
	return out
}
