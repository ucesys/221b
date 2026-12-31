package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/ucesys/221b/server/internal/access"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/roles"
)

// putLinked gives namespace web objects that other pages tell of, each
// with a name found nowhere else, and a claim for each way a pod changes
// what is said of one (check-21).
func putLinked(s *source, st *live.Store) {
	db := map[string]string{"app": "db"}
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: "web", Name: name, UID: types.UID("uid-" + name)}
	}
	owned := func(m metav1.ObjectMeta, kind, name string) metav1.ObjectMeta {
		yes := true
		m.OwnerReferences = []metav1.OwnerReference{{Kind: kind, Name: name, Controller: &yes}}
		return m
	}
	mounts := func(claim string) []corev1.Volume {
		return []corev1.Volume{{Name: "d", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim}}}}
	}
	event := func(kind, name, ns, reason, message string) *corev1.Event {
		return &corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "ev-" + name + reason}, Type: "Warning", Reason: reason, Message: message, InvolvedObject: corev1.ObjectReference{Kind: kind, Namespace: "web", Name: name, UID: types.UID("uid-" + name)}, LastTimestamp: metav1.NewTime(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))}
	}
	labelled := owned(meta("hush-pod"), "ReplicaSet", "hush-rs")
	labelled.Labels = db
	s.Put(&corev1.Pod{ObjectMeta: labelled,
		Spec:   corev1.PodSpec{NodeName: "hush-pod-node", ServiceAccountName: "robot", Volumes: mounts("data"), Containers: []corev1.Container{{Name: "app", Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")}}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}, ContainerStatuses: []corev1.ContainerStatus{{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}})
	// A pod that cannot mount a claim that is well.
	s.Put(&corev1.Pod{ObjectMeta: meta("hush-waiter"), Spec: corev1.PodSpec{NodeName: "hush-pod-node", Volumes: mounts("stuck")}, Status: corev1.PodStatus{Phase: corev1.PodPending}})
	s.Put(event("Pod", "hush-waiter", "web", "FailedMount", `unable to mount volumes for pod hush-waiter: unmounted volumes=[d]`))
	s.Put(&corev1.PersistentVolumeClaim{ObjectMeta: meta("stuck"), Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "vol-stuck"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}})
	// A claim that a scheduled pod waits for, of a class that waits for one.
	wait, class := storagev1.VolumeBindingWaitForFirstConsumer, "on-use"
	s.Put(&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: class}, Provisioner: "example.com/disk", VolumeBindingMode: &wait})
	s.Put(&corev1.PersistentVolumeClaim{ObjectMeta: meta("first"), Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &class}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}})
	s.Put(&corev1.Pod{ObjectMeta: meta("hush-first"), Spec: corev1.PodSpec{NodeName: "hush-pod-node", Volumes: mounts("first")}, Status: corev1.PodStatus{Phase: corev1.PodPending}})
	// A claim that is nearly full, which is known only while a pod mounts it.
	s.Put(&corev1.PersistentVolumeClaim{ObjectMeta: meta("data"), Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "vol"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}})
	s.SetVolumeStats("web", "data", kube.VolumeStats{UsedBytes: 96, CapacityBytes: 100, Node: "hush-stats-node"})
	s.Put(event("PersistentVolumeClaim", "data", "web", "Note", "hush-event of the claim names hush-pod"))
	// Its volume, which failed.
	s.Put(&corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "vol", UID: "uid-vol"}, Spec: corev1.PersistentVolumeSpec{StorageClassName: "hush-class", PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain}, Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeFailed, Message: "hush-volume-message"}})
	s.Put(event("PersistentVolume", "vol", "default", "Note", "hush-volume-event"))
	pvName := "vol"
	s.Put(&storagev1.VolumeAttachment{ObjectMeta: metav1.ObjectMeta{Name: "hush-attachment"}, Spec: storagev1.VolumeAttachmentSpec{NodeName: "hush-attached-node", Source: storagev1.VolumeAttachmentSource{PersistentVolumeName: &pvName}}, Status: storagev1.VolumeAttachmentStatus{Attached: true}})

	s.Put(&networkingv1.NetworkPolicy{ObjectMeta: meta("hush-policy"), Spec: networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{MatchLabels: db}}})
	one := intstr.FromInt32(1)
	for _, name := range []string{"budget", "hush-budget"} {
		s.Put(&policyv1.PodDisruptionBudget{ObjectMeta: meta(name), Spec: policyv1.PodDisruptionBudgetSpec{MinAvailable: &one, Selector: &metav1.LabelSelector{MatchLabels: db}}})
	}
	s.Put(&corev1.ResourceQuota{ObjectMeta: meta("hush-quota"), Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{corev1.ResourcePods: resource.MustParse("1")}}})
	s.Put(&corev1.LimitRange{ObjectMeta: meta("hush-limits"), Spec: corev1.LimitRangeSpec{Limits: []corev1.LimitRangeItem{{Type: corev1.LimitTypeContainer, Default: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")}}}}})

	s.Put(&appsv1.Deployment{ObjectMeta: owned(meta("hush-deployment"), "Hush", "hush-top"), Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: db}}})
	s.Put(&appsv1.ReplicaSet{ObjectMeta: owned(meta("hush-rs"), "Deployment", "hush-deployment")})
	s.Put(event("ReplicaSet", "hush-rs", "web", "Note", "hush-event of the replica set"))
	s.Put(event("Pod", "hush-pod", "web", "Note", "hush-event of the pod"))
	s.Put(event("Service", "front", "web", "Note", "hush-event of the Service"))
	s.Put(&corev1.ServiceAccount{ObjectMeta: meta("robot")})

	s.Put(&corev1.Service{ObjectMeta: meta("front"), Spec: corev1.ServiceSpec{Selector: db, Ports: []corev1.ServicePort{{Port: 80}}}})
	node := "hush-slice-node"
	s.Put(&discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: "front-x", Labels: map[string]string{discoveryv1.LabelServiceName: "front"}}, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.77"}, NodeName: &node, TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: "web", Name: "hush-pod"}}}})
	s.Put(&networkingv1.Ingress{ObjectMeta: meta("hush-ingress"), Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{Host: "shop.example.com", IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{Path: "/hush-path", Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: "front", Port: networkingv1.ServiceBackendPort{Number: 80}}}}}}}}}},
		Status: networkingv1.IngressStatus{LoadBalancer: networkingv1.IngressLoadBalancerStatus{Ingress: []networkingv1.IngressLoadBalancerIngress{{IP: "192.0.2.8"}}}}})

	var rec kube.HelmRecord
	rec.Name, rec.Namespace, rec.Version = "hush-release", "web", 1
	for _, r := range []string{"apps/v1\nkind: Deployment\nmetadata:\n  name: hush-deployment", "v1\nkind: Service\nmetadata:\n  name: front", "rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  namespace: web\n  name: not-there", "v1\nkind: Service\nmetadata:\n  name: not-there"} {
		rec.Manifest += "---\napiVersion: " + r + "\n"
	}
	rec.Info.Status = "deployed"
	s.Put(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.hush-release.v1", Namespace: "web", Labels: map[string]string{"owner": "helm", "name": "hush-release", "version": "1", "status": "deployed"}}, Type: kube.HelmSecretType, Data: map[string][]byte{"release": kube.EncodeHelmRelease(rec)}})

	// check-30: a node to drain, a token, a StatefulSet's claim, and the
	// controller that serves the Ingress from a namespace of its own.
	s.Put(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "hush-pod-node"}})
	token := meta("hush-token")
	token.Annotations = map[string]string{corev1.ServiceAccountNameKey: "robot"}
	s.Put(&corev1.Secret{ObjectMeta: token, Type: corev1.SecretTypeServiceAccountToken})
	s.Put(&appsv1.StatefulSet{ObjectMeta: meta("queue"), Spec: appsv1.StatefulSetSpec{VolumeClaimTemplates: []corev1.PersistentVolumeClaim{{ObjectMeta: metav1.ObjectMeta{Name: "hush-template"}}}}})
	s.Put(&corev1.PersistentVolumeClaim{ObjectMeta: meta("hush-template-queue-0"), Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}})
	s.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "edge"}})
	s.Put(&networkingv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "web-class", Annotations: map[string]string{networkingv1.AnnotationIsDefaultIngressClass: "true"}}, Spec: networkingv1.IngressClassSpec{Controller: "k8s.io/ingress-nginx"}})
	s.Put(&corev1.Pod{ObjectMeta: owned(metav1.ObjectMeta{Namespace: "edge", Name: "hush-controller-x", UID: "uid-hush-controller-x", Labels: map[string]string{"app.kubernetes.io/name": "ingress-nginx", "app.kubernetes.io/component": "controller"}}, "DaemonSet", "hush-controller"),
		Spec:   corev1.PodSpec{NodeName: "hush-edge-node", Containers: []corev1.Container{{Name: "controller"}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}, ContainerStatuses: []corev1.ContainerStatus{{Name: "controller", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}})

	ch := everything()
	for _, view := range []string{live.ViewAlerts, live.ViewAccess, live.ViewPolicies, live.ViewStorage, live.ViewNetworks} {
		ch.Mark(view, kube.AllRows)
	}
	st.Notify(ch)
	st.Process()
}

// reading answers GETs as someone who may list everything but what deny
// says, over putLinked's objects.
func reading(t *testing.T, deny ...string) func(path string) string {
	t.Helper()
	no := map[string]bool{}
	for _, d := range deny {
		no[d] = true
		// As RBAC has it: who may not list a kind in a namespace may not
		// list it across the cluster.
		if kind, ns, _ := strings.Cut(d, "/"); ns != "" {
			no[kind+"/"] = true
		}
	}
	srv, viewer, _, _, local, store := multiSetupWith(t, "viewer@corp.example", no)
	putLinked(local, store)
	return func(path string) string {
		t.Helper()
		r, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/"+path, "")
		if r.StatusCode != 200 {
			t.Fatalf("%s: %d %s", path, r.StatusCode, body)
		}
		return body
	}
}

// rowIn is a row of a snapshot, "" when it is not there.
func rowIn(t *testing.T, snapshot, view, key string) string {
	t.Helper()
	var snap struct {
		Views map[string]struct{ Rows []json.RawMessage }
	}
	if err := json.Unmarshal([]byte(snapshot), &snap); err != nil {
		t.Fatal(err)
	}
	for _, raw := range snap.Views[view].Rows {
		if strings.HasPrefix(string(raw), `{"key":"`+key+`"`) || strings.HasPrefix(string(raw), `{"name":"`+key+`"`) {
			return string(raw)
		}
	}
	return ""
}

// check-21: a page says of other objects only what the person may list.
// Each case takes one right away, and checks first that with every right
// the same thing is there, so nothing is hidden by accident.
func TestPagesSayOnlyWhatThePersonMayList(t *testing.T) {
	all := reading(t)
	for _, c := range []struct {
		name, right, path string
		// view and key narrow a snapshot to one row.
		view, key string
		// hidden goes, kept stays.
		hidden, kept []string
	}{
		// (1) Policies.
		{"a network policy's pods", "pods/web", "snapshot?views=policies", "policies", "np:web/hush-policy", []string{"hush-pod"}, []string{`"selector":"app=db"`}},
		{"a budget's pods", "pods/web", "snapshot?views=policies", "policies", "pdb:web/budget", []string{"hush-pod", "hush-pod-node"}, []string{`"rule":"minAvailable 1"`}},
		{"a limit range's containers", "pods/web", "snapshot?views=policies", "policies", "limits:web/hush-limits", []string{"app (hush-top)"}, []string{`"type":"Container"`}},
		{"a namespace's policies", "networkpolicies/web", "snapshot?views=policies", "policies", "ns:web", []string{`"policies":1`, `"isolatedIn":1`}, []string{`"pods":4`}},
		{"a namespace's quotas", "resourcequotas/web", "snapshot?views=policies", "policies", "ns:web", []string{"hush-quota"}, []string{"hush-limits", `"pods":4`}},
		{"a namespace's limit ranges", "limitranges/web", "snapshot?views=policies", "policies", "ns:web", []string{"hush-limits"}, []string{"hush-quota"}},
		{"a namespace's budgets", "poddisruptionbudgets/web", "snapshot?views=policies", "policies", "ns:web", []string{`"budgets":2`}, []string{"hush-quota"}},
		{"what a quota leaves a rollout", "resourcequotas/web", "snapshot?views=policies", "policies", "rollout:web/hush-deployment", []string{"rollout:", "replicas"}, nil},
		// (2) The claims' rows.
		{"a claim's pods and space", "pods/web", "snapshot?views=storage", "storage", "pvc:web/data", []string{"hush-pod", "hush-stats-node", `"used":96`}, []string{`"volume":"vol"`}},
		{"a claim's reason, from its pod", "pods/web", "snapshot?views=storage", "storage", "pvc:web/stuck", []string{"hush-waiter", "FailedMount", `"attention":true`}, []string{`"phase":"Bound"`}},
		{"a claim's reason, that its pod is scheduled", "pods/web", "snapshot?views=storage", "storage", "pvc:web/first", []string{"hush-first", "waiting for the provisioner"}, []string{`"phase":"Pending"`}},
		{"a claim's reason, from its volume", "persistentvolumes/", "snapshot?views=storage", "storage", "pvc:web/data", []string{"hush-volume-message", "hush-class", "hush-attached-node"}, []string{`"volume":"vol"`, "hush-pod"}},
		{"where a volume is attached", "volumeattachments/", "snapshot?views=storage", "storage", "pvc:web/data", []string{"hush-attached-node"}, []string{`"reclaim":"Retain"`}},
		// (3) The claim's drawer.
		{"a claim's drawer, its pods", "pods/web", "storage/claims/web/data", "", "", []string{`"pods":[{`, "hush-pod-node", "hush-stats-node", `"used":96`, "96%"}, []string{`"volume":"vol"`}},
		{"a claim's drawer, its reason", "pods/web", "storage/claims/web/stuck", "", "", []string{"hush-waiter", "FailedMount", `"alert":true`, "no running pod mounts it"}, []string{`"phase":"Bound"`}},
		{"a claim's drawer, its volume", "persistentvolumes/", "storage/claims/web/data", "", "", []string{"hush-volume-message", "hush-class", "hush-volume-event"}, []string{"hush-pod"}},
		{"a claim's drawer, its attachment", "volumeattachments/", "storage/claims/web/data", "", "", []string{"hush-attached-node", "hush-attachment"}, []string{"hush-pod"}},
		{"a claim's drawer, its events", "events/web", "storage/claims/web/data", "", "", []string{"hush-event of the claim"}, []string{"hush-pod", "hush-volume-event"}},
		{"a claim's drawer, its volume's events", "events/default", "storage/claims/web/data", "", "", []string{"hush-volume-event"}, []string{"hush-event of the claim"}},
		{"a volume's drawer, its events", "events/default", "storage/volumes/vol", "", "", []string{"hush-volume-event"}, []string{`"volume":"vol"`}},
		// (4) The object drawer.
		{"an object's events", "events/web", "objects/replicasets/web/hush-rs", "", "", []string{"hush-event"}, []string{`"name":"hush-rs"`, "hush-pod"}},
		{"a claim's own events", "events/web", "objects/persistentvolumeclaims/web/data", "", "", []string{"hush-event"}, []string{`"phase":`}},
		{"an object's owners", "deployments/web", "objects/replicasets/web/hush-rs", "", "", []string{"hush-top"}, []string{"hush-deployment", "hush-pod"}},
		{"a workload's pods", "pods/web", "objects/replicasets/web/hush-rs", "", "", []string{"hush-pod", "hush-pod-node"}, []string{"hush-event"}},
		{"an object's release", "secrets/web", "objects/deployments/web/hush-deployment", "", "", []string{"hush-release"}, []string{"hush-pod"}},
		// (5) The release's drawer and row.
		{"a release's pods", "pods/web", "helm/web/hush-release", "", "", []string{"hush-pod", `"pods":1`, `"podsReady":1`}, []string{`"name":"front"`}},
		{"a release's Deployment", "deployments/web", "helm/web/hush-release", "", "", []string{"0/1 ready"}, []string{`"name":"hush-deployment"`, "hush-pod"}},
		{"a release's row", "pods/web", "snapshot?views=helm", "helm", "web/hush-release", []string{`"pods":1`, `"podsReady":1`}, []string{`"status":"deployed"`}},
		// Other pages with the same pattern.
		{"a claim's alert", "pods/web", "snapshot?views=alerts", "alerts", "pvc:web/stuck", []string{"pvc:", "hush-waiter"}, nil},
		{"a claim's alert, its pods", "pods/web", "snapshot?views=alerts", "alerts", "pvc:web/data", []string{`"users":[`}, []string{"hush-event of the claim"}},
		{"a ServiceAccount's pods", "pods/web", "snapshot?views=access", "access", "sa:web/robot", []string{"hush-pod"}, []string{`"name":"robot"`}},
		{"a Service's drawer, its pods", "pods/web", "services/web/front", "", "", []string{`"podStatus"`}, []string{"192.0.2.77"}},
		{"a Service's drawer, its endpoints", "endpointslices/web", "services/web/front", "", "", []string{"192.0.2.77", "hush-pod", "hush-slice-node"}, []string{"/hush-path"}},
		{"a Service's drawer, its Ingresses", "ingresses/web", "services/web/front", "", "", []string{"/hush-path", "hush-ingress"}, []string{"192.0.2.77"}},
		{"a Service's drawer, its events", "events/web", "services/web/front", "", "", []string{"hush-event"}, []string{"192.0.2.77"}},
		{"a pod's drawer, its events", "events/web", "pods/web/hush-pod", "", "", []string{"hush-event"}, []string{`"name":"hush-pod"`}},
		{"a pod's drawer, its claims", "persistentvolumeclaims/web", "pods/web/hush-pod", "", "", []string{`"claim":{`}, []string{`"source":"data"`}},
		{"a pod's drawer, its Services", "services/web", "pods/web/hush-pod", "", "", []string{`"front"`}, []string{`"source":"data"`}},
		{"a pod's drawer, its owners", "replicasets/web", "pods/web/hush-pod", "", "", []string{`{"kind":"Deployment","name":"hush-deployment"}`}, []string{"hush-rs"}},
		// check-30: the names of other objects in rows.
		{"a namespace's releases", "secrets/web", "snapshot?views=namespaces", "namespaces", "web", []string{"hush-release"}, []string{`"podsFailing":`, `"secrets":`}},
		{"a Service's host names", "ingresses/web", "snapshot?views=services", "services", "web/front", []string{"shop.example.com"}, []string{`"total":1`}},
		{"a Service's drawer, its host names", "ingresses/web", "services/web/front", "", "", []string{"shop.example.com"}, []string{`"total":1`}},
		{"a pod's release", "secrets/web", "snapshot?views=pods", "pods", "web/hush-pod", []string{"hush-release"}, []string{"hush-top"}},
		{"a pod's owner's owner", "replicasets/web", "snapshot?views=pods", "pods", "web/hush-pod", []string{"hush-deployment", "hush-top"}, []string{"hush-rs"}},
		{"the owner of that one", "deployments/web", "snapshot?views=pods", "pods", "web/hush-pod", []string{"hush-top"}, []string{"hush-deployment"}},
		{"a release's drawer, its pods' owners", "deployments/web", "helm/web/hush-release", "", "", []string{"hush-top"}, []string{"hush-pod"}},
		{"a pod's alert, its release", "secrets/web", "snapshot?views=alerts", "alerts", "pod:web/hush-pod", []string{"hush-release"}, []string{"hush-event of the pod"}},
		{"a ServiceAccount's tokens", "secrets/web", "snapshot?views=access", "access", "sa:web/robot", []string{"hush-token"}, []string{`"tokens":[{`, "hush-pod"}},
		{"a claim's StatefulSet", "statefulsets/web", "snapshot?views=storage", "storage", "pvc:web/hush-template-queue-0", []string{`"kind":"StatefulSet"`, `"name":"queue"`}, []string{`"phase":"Bound"`}},
		{"a claim's drawer, its StatefulSet", "statefulsets/web", "storage/claims/web/hush-template-queue-0", "", "", []string{"StatefulSet", `"queue"`}, []string{`"phase":"Bound"`}},
		{"a drain's budgets", "poddisruptionbudgets/web", "snapshot?views=policies", "policies", "drain:hush-pod-node", []string{"web/budget", "web/hush-budget"}, []string{`"verdict":"blocked"`}},
		{"a drain's budgets, in the brief row", "poddisruptionbudgets/web", "snapshot?views=policies-brief", "policies-brief", "drain:hush-pod-node", []string{"web/budget", "web/hush-budget"}, []string{`"verdict":"blocked"`}},
		{"a route's pods", "pods/web", "snapshot?views=networks", "networks", "route:web/hush-ingress/0/0", []string{"hush-pod"}, []string{`"t":"1 pod"`, "hush-policy", "hush-controller"}},
		{"a route's policy", "networkpolicies/web", "snapshot?views=networks", "networks", "route:web/hush-ingress/0/0", []string{"hush-policy"}, []string{`"text":"blocked"`, "hush-pod", "hush-controller"}},
		{"a route's controller", "pods/edge", "snapshot?views=networks", "networks", "route:web/hush-ingress/0/0", []string{"hush-controller", "hush-edge-node", `"edge"`}, []string{"1 of 1 ready", "hush-policy", "hush-pod"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			get := func(read func(string) string) string {
				body := read(c.path)
				if c.view != "" {
					body = rowIn(t, body, c.view, c.key)
				}
				return body
			}
			whole, cut := get(all), get(reading(t, c.right))
			for _, h := range c.hidden {
				// Said only of a person who lacks the right.
				if !strings.Contains(whole, h) && h != "no running pod mounts it" {
					t.Errorf("with every right it has no %q, so this checks nothing: %s", h, whole)
				}
				if strings.Contains(cut, h) {
					t.Errorf("without %s it has %q: %s", c.right, h, cut)
				}
			}
			for _, k := range c.kept {
				if !strings.Contains(whole, k) || !strings.Contains(cut, k) {
					t.Errorf("without %s, %q: %t, and with every right: %t\n%s", c.right, k, strings.Contains(cut, k), strings.Contains(whole, k), cut)
				}
			}
		})
	}
}

// The row of an object in a namespace's list names its own controller, not
// that one's owner, which another kind's right would have to show
// (check-30).
func TestAnObjectsRowNamesItsOwnController(t *testing.T) {
	row := rowIn(t, reading(t)("snapshot?views=ns:web"), "ns:web", "ReplicaSet/hush-rs")
	if !strings.Contains(row, "of Deployment hush-deployment") || strings.Contains(row, "hush-top") {
		t.Fatalf("the row: %s", row)
	}
}

// Someone limited to one namespace finds nothing of another anywhere, and
// what is in theirs is whole (check-21).
func TestSomeoneOfOneNamespaceSeesAllOfItAndNothingElse(t *testing.T) {
	only := func(ns string) (deny []string) {
		for _, k := range kube.Kinds {
			deny = append(deny, k.Resource+"/")
			for _, other := range []string{"default", "edge", "kube-system", "web"} {
				if other != ns {
					deny = append(deny, k.Resource+"/"+other)
				}
			}
		}
		return deny
	}
	first, second := "snapshot?views=nodes,pods,namespaces,services,fleets,networks,ns:web", "snapshot?views=helm,alerts,access,policies,storage"
	other := reading(t, only("kube-system")...)
	for _, snapshot := range []string{first, second} {
		if body := other(snapshot); strings.Contains(body, "hush") || strings.Contains(body, `"web`) {
			t.Errorf("someone of kube-system finds something of web: %s", body)
		}
	}
	read, all := reading(t, only("web")...), reading(t)
	mine, whole := read(second), all(second)
	for _, row := range [][2]string{{"policies", "np:web/hush-policy"}, {"policies", "pdb:web/budget"}, {"policies", "ns:web"}, {"policies", "rollout:web/hush-deployment"}, {"policies", "limits:web/hush-limits"}, {"alerts", "pvc:web/stuck"}, {"storage", "pvc:web/stuck"}, {"access", "sa:web/robot"}, {"helm", "web/hush-release"}} {
		if got, want := rowIn(t, mine, row[0], row[1]), rowIn(t, whole, row[0], row[1]); got != want || want == "" {
			t.Errorf("%s:\n got %s\nwant %s", row[1], got, want)
		}
	}
	for _, path := range []string{"objects/replicasets/web/hush-rs", "services/web/front", "pods/web/hush-pod"} {
		if got, want := read(path), all(path); got != want {
			t.Errorf("%s:\n got %s\nwant %s", path, got, want)
		}
	}
	if d := read("storage/claims/web/data"); !strings.Contains(d, "hush-pod") || strings.Contains(d, "hush-volume") || strings.Contains(d, "hush-attach") {
		t.Errorf("the claim's drawer: %s", d)
	}
}

// Someone who may not list Secrets still reads the release that an owner's
// own annotation names, which Helm sets on all it installs (check-21).
func TestAnOwnersAnnotationNamesTheReleaseWithoutSecrets(t *testing.T) {
	srv, viewer, _, _, local, store := multiSetupWith(t, "viewer@corp.example", map[string]bool{"secrets/web": true})
	putLinked(local, store)
	local.Update("deployments", "web", "hush-deployment", func(o runtime.Object) {
		o.(*appsv1.Deployment).Annotations = map[string]string{"meta.helm.sh/release-name": "told"}
	})
	for _, path := range []string{"pods/web/hush-pod", "objects/replicasets/web/hush-rs"} {
		if _, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/"+path, ""); !strings.Contains(body, `"release":"told"`) || strings.Contains(body, `"hidden"`) || strings.Contains(body, "hush-release") {
			t.Errorf("%s: %s", path, body)
		}
	}
}

// A pod's row and its alert keep the release that its Deployment says it
// is of, for someone who may list Deployments and no Secrets, as a
// SuperViewer; not for someone who may list neither (check-30).
func TestARowKeepsTheReleaseItsDeploymentSays(t *testing.T) {
	for _, c := range []struct {
		deny map[string]bool
		want bool
	}{
		{map[string]bool{"secrets/": true, "secrets/web": true}, true},
		{map[string]bool{"secrets/": true, "secrets/web": true, "deployments/": true, "deployments/web": true}, false},
	} {
		srv, viewer, _, _, local, store := multiSetupWith(t, "viewer@corp.example", c.deny)
		putLinked(local, store)
		local.Update("deployments", "web", "hush-deployment", func(o runtime.Object) {
			o.(*appsv1.Deployment).Annotations = map[string]string{"meta.helm.sh/release-name": "hush-release"}
		})
		ch := everything()
		ch.Mark(live.ViewAlerts, kube.AllRows)
		store.Notify(ch)
		store.Process()
		_, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/snapshot?views=pods,alerts", "")
		for view, key := range map[string]string{"pods": "web/hush-pod", "alerts": "pod:web/hush-pod"} {
			row := rowIn(t, body, view, key)
			if row == "" || strings.Contains(row, `"release":"hush-release"`) != c.want || strings.Contains(row, `"hidden":["secrets"]`) == c.want {
				t.Errorf("without %v: %s", c.deny, row)
			}
		}
	}
}

// A cluster-scoped object a release names with a namespace is still
// cluster-scoped: a right in that namespace does not open it (check-21).
func TestAReleaseAsksClusterWideForWhatIsClusterScoped(t *testing.T) {
	status := func(body, kind string) string {
		var d struct {
			Resources []struct{ Kind, Status string }
		}
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			t.Fatal(err)
		}
		for _, r := range d.Resources {
			if r.Kind == kind {
				return r.Status
			}
		}
		return "not listed"
	}
	if whole := status(reading(t)("helm/web/hush-release"), "ClusterRole"); whole != "missing" {
		t.Fatalf("with every right: %q", whole)
	}
	body := reading(t, "clusterroles/")("helm/web/hush-release")
	if got := status(body, "ClusterRole"); got != "—" || !strings.Contains(body, `"kind":"ClusterRole","name":"not-there"`) {
		t.Errorf("without clusterroles across the cluster: %q\n%s", got, body)
	}
}

// A right taken away or given while a page is open reaches it, also when
// something else of the same person asked first: a drawer, or another tab
// (check-21).
func TestAChangedRightReachesAnOpenPageWhoeverAskedFirst(t *testing.T) {
	deny := map[string]bool{}
	srv, viewer, _, _, local, store := multiSetupWith(t, "viewer@corp.example", deny, func(o *Options) { o.AccessRecheck = time.Second })
	putLinked(local, store)
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/events?views=pods", nil)
	res, err := viewer.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got := make(chan string, 16)
	go func() {
		defer close(got)
		event := ""
		for br := bufio.NewReader(res.Body); ; {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			if name, ok := strings.CutPrefix(line, "event: "); ok {
				event = strings.TrimSpace(name)
			} else if data, ok := strings.CutPrefix(line, "data: "); ok && event == "snapshot" {
				got <- data
			}
		}
	}()
	next := func() string {
		t.Helper()
		select {
		case s := <-got:
			return s
		case <-time.After(10 * time.Second):
			t.Fatal("no snapshot came")
		}
		return ""
	}
	if first := next(); !strings.Contains(first, "web/hush-pod") {
		t.Fatalf("with the right: %s", first)
	}
	local.accessMu.Lock()
	deny["pods/web"] = true
	local.accessMu.Unlock()
	// A drawer asks all along, so it is the one the new answer comes to.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
				if r, err := viewer.Get(srv.URL + "/api/v1/pods/web/hush-pod"); err == nil {
					r.Body.Close()
				}
			}
		}
	}()
	if again := next(); strings.Contains(again, "web/hush-pod") {
		t.Errorf("the page still has the pod: %s", again)
	}
}

// An alert of a claim that only its pods make does not exist for someone
// who may not list them, so it cannot be acknowledged (check-21).
func TestAnAlertOfHiddenPodsCannotBeAcknowledged(t *testing.T) {
	for deny, want := range map[string]int{"": http.StatusOK, "pods/web": http.StatusConflict} {
		srv, admin, _, _, local, store := multiSetupWith(t, "admin@corp.example", map[string]bool{deny: true})
		putLinked(local, store)
		if r, body := send(t, admin, http.MethodPost, srv.URL+"/api/v1/alerts/ack", `{"key":"pvc:web/stuck","acknowledge":true}`); r.StatusCode != want {
			t.Errorf("without %q: %d %s", deny, r.StatusCode, body)
		}
	}
}

// A right that cannot be asked about shows nothing, and says so: not a
// drawer without the part, which would say that there is none (check-21).
func TestAQuestionThatFailsShowsNothingAndSaysSo(t *testing.T) {
	for path, asks := range map[string]string{
		"objects/replicasets/web/hush-rs": "replicasets",
		"pods/web/hush-pod":               "pods",
		"services/web/front":              "services",
		"helm/web/hush-release":           "secrets",
		"storage/claims/web/data":         "persistentvolumeclaims",
		"policies/np/web/hush-policy":     "networkpolicies",
		"policies/ns/web":                 "pods",
	} {
		failing := &failingQuestions{but: asks}
		srv, viewer, _, _, local, store := multiSetupWith(t, "viewer@corp.example", map[string]bool{})
		putLinked(local, store)
		local.canI = failing.ask
		r, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/"+path, "")
		if r.StatusCode != http.StatusBadGateway || !strings.Contains(body, "asking Kubernetes what you may see failed") || strings.Contains(body, "hush") {
			t.Errorf("%s: %d %s", path, r.StatusCode, body)
		}
	}
}

// failingQuestions answers for one resource, and fails for the others.
type failingQuestions struct{ but string }

func (f *failingQuestions) ask(resource string) error {
	if resource == f.but {
		return nil
	}
	return errors.New("the API server is away")
}

// Sherlock's tools say no more than the pages (check-21).
func TestSherlockSaysNoMoreThanThePages(t *testing.T) {
	ask := func(deny, tool string, in map[string]any) string {
		t.Helper()
		var opts Options
		_, _, _, _, local, store := multiSetupWith(t, "viewer@corp.example", map[string]bool{deny: true}, func(o *Options) { opts = *o })
		putLinked(local, store)
		sess := auth.Session{ID: "v", User: auth.User{Username: "vera", Name: "Vera", KubeName: "221b-local:vera"}, Roles: []roles.ID{roles.Viewer}}
		raw, _ := json.Marshal(in)
		r := New(opts).newToolbox(clusters.LocalID, local, sess, true).Run(context.Background(), tool, raw)
		if r.Error {
			t.Fatalf("%s: %s", tool, r.Text)
		}
		return r.Text
	}
	for _, c := range []struct {
		right, tool string
		in          map[string]any
		hidden      string
	}{
		{"pods/web", "list_policies", map[string]any{"section": "netpol"}, "hush-pod"},
		{"pods/web", "get_helm_release", map[string]any{"namespace": "web", "name": "hush-release"}, "hush-pod"},
		{"events/web", "get_object", map[string]any{"kind": "ReplicaSet", "namespace": "web", "name": "hush-rs"}, "hush-event"},
		// A namespace whose policies are hidden is not one without any.
		{"networkpolicies/web", "review_cluster", map[string]any{"namespace": "web"}, "Namespaces with pods and no NetworkPolicy"},
	} {
		if whole := ask("", c.tool, c.in); c.tool != "review_cluster" && !strings.Contains(whole, c.hidden) {
			t.Errorf("%s with every right has no %s, so this checks nothing: %s", c.tool, c.hidden, whole)
		}
		if cut := ask(c.right, c.tool, c.in); strings.Contains(cut, c.hidden) {
			t.Errorf("%s without %s says %s: %s", c.tool, c.right, c.hidden, cut)
		}
	}
}

// The page's rows of Policies have counts, and the row that is open is
// read whole, each part under the right it needs in the rows. Both ask for
// no more rights than the page did (check-29).
func TestAnOpenPolicyIsReadUnderTheRightsOfItsRow(t *testing.T) {
	policy := func(deny ...string) (func(path string) (int, string), *source) {
		no := map[string]bool{}
		for _, d := range deny {
			no[d] = true
		}
		srv, viewer, _, _, local, store := multiSetupWith(t, "viewer@corp.example", no, func(o *Options) { o.Access = access.NewCache(access.Options{TTL: time.Hour}) })
		putLinked(local, store)
		return func(path string) (int, string) {
			r, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/"+path, "")
			return r.StatusCode, body
		}, local
	}
	all, _ := policy()
	for _, c := range []struct {
		path, key, right string
		hidden, kept     string
	}{
		{"policies/np/web/hush-policy", "np:web/hush-policy", "pods/web", `"pods":["hush-pod"]`, `"selector":"app=db"`},
		{"policies/pdb/web/budget", "pdb:web/budget", "pods/web", `"name":"hush-pod"`, `"rule":"minAvailable 1"`},
		{"policies/ns/web", "ns:web", "networkpolicies/web", `"isolatedIn":1`, `"restricted":{"level":"restricted"`},
		{"policies/ns/web", "ns:web", "resourcequotas/web", "hush-quota", "hush-waiter"},
	} {
		_, whole := all(c.path)
		_, rows := all("snapshot?views=policies")
		if strings.TrimSpace(whole) != rowIn(t, rows, "policies", c.key) || !strings.Contains(whole, c.hidden) {
			t.Errorf("%s with every right: %s", c.path, whole)
		}
		get, _ := policy(c.right)
		code, cut := get(c.path)
		if code != 200 || strings.Contains(cut, c.hidden) || !strings.Contains(cut, c.kept) || !strings.Contains(cut, `"hidden":[`) {
			t.Errorf("%s without %s: %d %s", c.path, c.right, code, cut)
		}
		_, rows = get("snapshot?views=policies")
		if strings.TrimSpace(cut) != rowIn(t, rows, "policies", c.key) {
			t.Errorf("%s without %s is not its row: %s", c.path, c.right, cut)
		}
		_, rows = get("snapshot?views=policies-brief")
		if b := rowIn(t, rows, "policies-brief", c.key); !strings.Contains(b, `"hidden":[`) || strings.Contains(b, c.hidden) || c.right == "pods/web" && (!strings.Contains(b, `"pods":0`) || strings.Contains(b, `"names"`)) {
			t.Errorf("the brief row without %s: %s", c.right, b)
		}
	}
	for path, want := range map[string]int{"policies/np/web/none": 404, "policies/ns/none": 404, "policies/quota/web/hush-quota": 404, "policies/drain/web/n1": 404} {
		if code, body := all(path); code != want {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	// Without the row's own right there is nothing, whether or not it is there.
	for right, path := range map[string]string{"networkpolicies/web": "policies/np/web/", "poddisruptionbudgets/web": "policies/pdb/web/", "pods/web": "policies/ns/"} {
		get, _ := policy(right)
		for _, name := range []string{"hush-policy", "budget", "none", "web"} {
			if path == "policies/ns/" {
				name = "web"
			}
			if code, body := get(path + name); code != http.StatusForbidden || strings.Contains(body, "hush-pod") {
				t.Errorf("%s%s without %s: %d %s", path, name, right, code, body)
			}
		}
	}

	asked := func(view string) int64 {
		get, src := policy()
		before := src.asked.Load()
		get("snapshot?views=" + view)
		return src.asked.Load() - before
	}
	if whole, brief := asked("policies"), asked("policies-brief"); whole == 0 || whole != brief {
		t.Errorf("the whole rows asked %d rights, and the page's %d", whole, brief)
	}
	// An open row asks for nothing that the page has not.
	get, src := policy()
	get("snapshot?views=policies-brief")
	before := src.asked.Load()
	for _, path := range []string{"policies/np/web/hush-policy", "policies/pdb/web/budget", "policies/ns/web"} {
		if code, body := get(path); code != 200 {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	if n := src.asked.Load() - before; n != 0 {
		t.Errorf("the open rows asked %d more", n)
	}
}
