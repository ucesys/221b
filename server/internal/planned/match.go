package planned

import (
	"strings"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/watson"
)

// The kinds a place names besides Kubernetes' own: a Helm release.
const kindRelease = "Release"

// HelmRelease is the kind of a release as an object (Act.Objects), as the
// Timeline names one.
const HelmRelease = "HelmRelease"

// ref names a pod's controller.
type ref struct{ kind, name string }

// place is what a change is on: a pod, a workload, a node or a Helm
// release; from a command, any other of Kubernetes' own kinds in a
// namespace too (MX-49). A name of "" is every one of its kind in the
// namespace (kubectl rollout restart deployment -n shop). A pod's place
// carries its node and its controllers, nearest first, so that its
// siblings know of it.
type place struct {
	kind, ns, name string
	node           string
	owners         []ref
}

// top is a pod's topmost controller: its workload.
func (p place) top() (ref, bool) {
	if len(p.owners) == 0 {
		return ref{}, false
	}
	return p.owners[len(p.owners)-1], true
}

// object is a place as the object it is; every one of a kind in a
// namespace is the namespace's.
func (p place) object(cluster string) firetest.Object {
	switch {
	case p.kind == kindRelease:
		return firetest.Object{Cluster: cluster, Kind: HelmRelease, Namespace: p.ns, Name: p.name}
	case p.name == "":
		return firetest.Object{Cluster: cluster, Kind: "Namespace", Namespace: p.ns, Name: p.ns}
	}
	return placeObject(cluster, p)
}

// subject is the object asked about, completed from the cluster's cache:
// a pod's controllers and node, and the Helm release it belongs to.
type subject struct {
	obj            firetest.Object
	kind, ns, name string
	node           string
	owners         []ref
	release        string
}

func (s subject) top() (ref, bool) {
	if len(s.owners) == 0 {
		return ref{}, false
	}
	return s.owners[len(s.owners)-1], true
}

// candidate is a change found on a subject: where it is (rank 0 the
// object itself, 1 its workload or a sibling, 2 its node) and on what.
type candidate struct {
	rank    int
	on      firetest.Object
	onNode  bool
	sibling bool
	change  Change
}

// with is c's change as the Detector answers it: on what it was found.
func (c candidate) with(ch Change) candidate {
	ch.On, ch.OnNode = c.on, c.onNode
	c.change = ch
	return c
}

func workloadObject(cluster, ns string, r ref) firetest.Object {
	return firetest.Object{Cluster: cluster, Kind: r.kind, Namespace: ns, Name: r.name}
}

func nodeObject(cluster, name string) firetest.Object {
	return firetest.Object{Cluster: cluster, Kind: "Node", Name: name, Node: name}
}

// match says whether a change on p is a change on s, and where.
func (p place) match(s subject) (candidate, bool) {
	cluster := s.obj.Cluster
	switch p.kind {
	case "":
		return candidate{}, false
	case "Pod":
		if s.kind == "Pod" && s.ns == p.ns && (p.name == "" || p.name == s.name) {
			return candidate{rank: 0, on: s.obj}, true
		}
		// A sibling: a pod of the same workload. When one is deleted on
		// purpose, its peers drop their connections to it.
		if pt, ok := p.top(); ok && s.ns == p.ns {
			if st, ok := s.top(); ok && st == pt {
				return candidate{rank: 1, on: workloadObject(cluster, s.ns, st), sibling: true}, true
			}
			if s.kind == pt.kind && s.name == pt.name {
				return candidate{rank: 0, on: s.obj, sibling: true}, true
			}
		}
	case "Node":
		if s.kind == "Node" && s.name == p.name {
			return candidate{rank: 0, on: s.obj}, true
		}
		if s.node != "" && s.node == p.name {
			return candidate{rank: 2, on: nodeObject(cluster, p.name), onNode: true}, true
		}
	case kindRelease:
		if s.release != "" && s.release == p.name && s.ns == p.ns {
			if st, ok := s.top(); ok {
				return candidate{rank: 1, on: workloadObject(cluster, s.ns, st)}, true
			}
			return candidate{rank: 0, on: s.obj}, true
		}
	default:
		// What the records name of other kinds (a ConfigMap, a Secret, a
		// claim) is on the whole cluster's Timeline and the object's own,
		// and under way on nothing (MX-49).
		if s.ns != p.ns || !Detects(p.kind) {
			return candidate{}, false
		}
		if s.kind == p.kind && (p.name == "" || p.name == s.name) {
			return candidate{rank: 0, on: s.obj}, true
		}
		for _, o := range s.owners {
			if o.kind == p.kind && (p.name == "" || p.name == o.name) {
				return candidate{rank: 1, on: workloadObject(cluster, s.ns, o)}, true
			}
		}
	}
	return candidate{}, false
}

// kindOf is the Kubernetes kind a kubectl TYPE, a Watson target's kind or
// a case's object names, for the kinds a change on a pod's workload or
// node is made through, and a volume claim, which a resize changes
// (MX-53); "" for any other.
func kindOf(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	if i := strings.IndexByte(t, '.'); i >= 0 {
		t = t[:i]
	}
	switch t {
	case "po", "pod", "pods":
		return "Pod"
	case "deploy", "deployment", "deployments":
		return "Deployment"
	case "sts", "statefulset", "statefulsets":
		return "StatefulSet"
	case "ds", "daemonset", "daemonsets":
		return "DaemonSet"
	case "rs", "replicaset", "replicasets":
		return "ReplicaSet"
	case "job", "jobs":
		return "Job"
	case "cj", "cronjob", "cronjobs":
		return "CronJob"
	case "no", "node", "nodes":
		return "Node"
	case "pvc", "persistentvolumeclaim", "persistentvolumeclaims":
		return "PersistentVolumeClaim"
	case "release":
		return kindRelease
	}
	return ""
}

// Detects says whether the Detector knows the changes on an object of a
// kind: a pod, a workload, a node (UnderWay, ActedOn, and so Lestrade's
// during_change and prevented), and a volume claim, whose changes are
// what the console's records say was done to it: a resize through Watson
// is planned, and what the claim's series do while it settles is held as
// during a change (MX-53). A Watson command on another object in a
// namespace (a ConfigMap, a Secret, a Service) is in Acted with it alone
// (MX-49).
func Detects(kind string) bool {
	switch kind {
	case "Pod", "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job", "CronJob", "Node", "PersistentVolumeClaim":
		return true
	}
	return false
}

// namespacedKinds are the kinds of Kubernetes' own resources that are in a
// namespace, those Watson knows (watson.NamespacedResources), by resource.
var namespacedKinds = map[string]string{
	"pods": "Pod", "services": "Service", "configmaps": "ConfigMap", "secrets": "Secret", "serviceaccounts": "ServiceAccount",
	"persistentvolumeclaims": "PersistentVolumeClaim", "replicationcontrollers": "ReplicationController", "endpoints": "Endpoints",
	"events": "Event", "limitranges": "LimitRange", "resourcequotas": "ResourceQuota", "podtemplates": "PodTemplate",
	"deployments": "Deployment", "statefulsets": "StatefulSet", "daemonsets": "DaemonSet", "replicasets": "ReplicaSet",
	"controllerrevisions": "ControllerRevision", "jobs": "Job", "cronjobs": "CronJob", "horizontalpodautoscalers": "HorizontalPodAutoscaler",
	"ingresses": "Ingress", "networkpolicies": "NetworkPolicy", "poddisruptionbudgets": "PodDisruptionBudget", "leases": "Lease",
	"endpointslices": "EndpointSlice", "csistoragecapacities": "CSIStorageCapacity",
}

// commandKind is the kind a kubectl command's TYPE names: those of kindOf,
// and any other of Kubernetes' own in a namespace (MX-49); "" for a kind of
// no namespace but a node (a namespace, a storage class, a ClusterRole)
// and for a custom kind, whose scope the record does not say.
func commandKind(t string) string {
	if k := kindOf(t); k != "" {
		return k
	}
	if gr, ok := watson.NamespacedResource(strings.TrimSpace(t)); ok {
		return namespacedKinds[gr.Resource]
	}
	return ""
}

// targetPlace reads a target as Watson's plans name one: "deployment
// shop/web", "node worker-002", "release shop/web"; false for one that is
// not on a pod, a workload, a node or a release (a host, a fleet).
func targetPlace(t string) (place, bool) {
	k, rest, ok := strings.Cut(strings.TrimSpace(t), " ")
	kind := kindOf(k)
	if !ok || kind == "" {
		return place{}, false
	}
	rest = strings.TrimSpace(rest)
	if ns, name, ok := strings.Cut(rest, "/"); ok && kind != "Node" {
		return place{kind: kind, ns: ns, name: name}, name != ""
	}
	if kind != "Node" || rest == "" {
		return place{}, false
	}
	return place{kind: kind, name: rest}, true
}

// Target reads what a plan says it acts on ("deployment shop/web", "node
// worker-7") as an object; false for what is no object of a cluster's.
func Target(t string) (firetest.Object, bool) {
	p, ok := targetPlace(t)
	if !ok || p.kind == kindRelease {
		return firetest.Object{}, false
	}
	return firetest.Object{Kind: p.kind, Namespace: p.ns, Name: p.name}, true
}

// caseObjectPlace reads a case's object as the console writes it:
// "shop/Pod/web-1", "Node/worker-002", "shop/StatefulSet/engine"; false
// for an object in words.
func caseObjectPlace(o string) (place, bool) {
	parts := strings.Split(strings.TrimSpace(o), "/")
	switch len(parts) {
	case 2:
		if kindOf(parts[0]) == "Node" && parts[1] != "" {
			return place{kind: "Node", name: parts[1]}, true
		}
	case 3:
		if k := kindOf(parts[1]); k != "" && k != "Node" && k != kindRelease && parts[0] != "" && parts[2] != "" {
			return place{kind: k, ns: parts[0], name: parts[2]}, true
		}
	}
	return place{}, false
}
