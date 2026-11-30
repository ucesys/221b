package views

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/netpol"
)

// What the Namespaces tab shows of a kind beyond its status (owner-47).
//
// A row's own columns and its Details say only what its object says
// itself, so they are for anyone who may list the object. Whatever else
// shows them must ask for that right first: a Helm release's drawer needs
// only Secrets, so it cuts them (ReleaseDetails.Cut). What a row says of other objects is in Linked alone, each part of
// it under the right to list them, and goes from the row of someone
// without it, counts too: a count says that the hidden objects are there.
// The drawer's Related is built for the person, from what they may list.

// Linked is what a row says of objects other than its own. Unlink drops
// what the person may not see.
type Linked struct {
	// Pods counts the pods a policy or a budget selects now, or the ones
	// that use a claim; PodNames are the first few of those (pods).
	Pods     *int     `json:"pods,omitempty"`
	PodNames []string `json:"podNames,omitempty"`
	// Usage is the space used of a claim (pods: it is known only while a
	// running pod mounts it).
	Usage *ClaimUsage `json:"usage,omitempty"`
	// Service is the Service that Endpoints are named after (services).
	Service string `json:"service,omitempty"`
	// Bindings counts the RoleBindings that grant a Role (rolebindings).
	Bindings *int `json:"bindings,omitempty"`
	// RoleExists says whether a binding's role is there (roles, or
	// clusterroles across the cluster).
	RoleExists *bool `json:"roleExists,omitempty"`
}

// Need is something a drawer asks whether the person may list: a resource
// in a namespace, or cluster-wide when Namespace is empty.
type Need struct{ Resource, Namespace string }

// Can says whether the person may list a resource in a namespace, or
// cluster-wide ("").
type Can func(resource, namespace string) bool

// Links says whether the rows of a kind may have a Linked part.
func Links(kind string) bool {
	switch kind {
	case "Endpoints", "NetworkPolicy", "PersistentVolumeClaim", "Role", "RoleBinding", "PodDisruptionBudget":
		return true
	}
	return false
}

// linkedRight is what the Linked part of a row needs, as Links names the
// kinds; a kind it does not know needs what nobody has.
func (r *ObjectRow) linkedRight() (resource string, cluster bool) {
	switch r.Kind {
	case "NetworkPolicy", "PersistentVolumeClaim", "PodDisruptionBudget":
		return "pods", false
	case "Endpoints":
		return "services", false
	case "Role":
		return "rolebindings", false
	case "RoleBinding":
		if r.Binding != nil {
			return roleResource(r.Binding.RoleKind)
		}
	}
	return "", false
}

// linkRows adds to the rows of a namespace what they say of its other
// objects. What several rows need is worked out once.
func linkRows(src Source, namespace string, rows []ObjectRow) {
	pass := NewPass(src)
	var pods []*corev1.Pod
	podsRead := false
	var claims map[string][]*corev1.Pod
	for i := range rows {
		r := &rows[i]
		switch r.Kind {
		case "Endpoints":
			if s := serviceNamed(src, namespace, r.Name); s != "" {
				r.Linked = &Linked{Service: s}
			}
		case "NetworkPolicy":
			p, _ := src.Object("networkpolicies", namespace, r.Name).(*networkingv1.NetworkPolicy)
			if p == nil {
				continue
			}
			if !podsRead {
				pods, podsRead = podsIn(src, namespace), true
			}
			n := len(selectedPods(p, pods))
			r.Linked = &Linked{Pods: &n}
		case "PersistentVolumeClaim":
			if claims == nil {
				claims = claimPods(src, namespace)
			}
			used := claims[r.Name]
			n := len(used)
			r.Linked = &Linked{Pods: &n}
			for _, p := range used[:min(n, listed)] {
				r.Linked.PodNames = append(r.Linked.PodNames, p.Name)
			}
			if c, _ := src.Object("persistentvolumeclaims", namespace, r.Name).(*corev1.PersistentVolumeClaim); c != nil {
				r.Linked.Usage = claimSpace(src, c, used)
			}
		case "Role":
			role, _ := src.Object("roles", namespace, r.Name).(*rbacv1.Role)
			if role != nil {
				n := len(bindingsOf(src, role))
				r.Linked = &Linked{Bindings: &n}
			}
		case "RoleBinding":
			b, _ := src.Object("rolebindings", namespace, r.Name).(*rbacv1.RoleBinding)
			if b != nil {
				if exists := roleExists(src, b); exists != nil {
					r.Linked = &Linked{RoleExists: exists}
				}
			}
		case "PodDisruptionBudget":
			n := len(budgetPodsIn(pass, namespace)[r.Name])
			r.Linked = &Linked{Pods: &n}
		}
	}
}

// selectedPods are the live pods a policy applies to.
func selectedPods(p *networkingv1.NetworkPolicy, pods []*corev1.Pod) []*corev1.Pod {
	var out []*corev1.Pod
	selects := netpol.Selector(p)
	for _, pod := range pods {
		if live(pod) && selects(pod) {
			out = append(out, pod)
		}
	}
	return out
}

// relatedPods are pods for a drawer, with their status.
func relatedPods(pods []*corev1.Pod, now time.Time) []RelatedPod {
	out := []RelatedPod{}
	for _, p := range pods {
		status, tone, _ := podStatus(p, now)
		out = append(out, RelatedPod{Name: p.Name, Node: p.Spec.NodeName, Status: status, Tone: tone})
	}
	return out
}

// Unlink drops from a row what it says of objects the person may not list;
// may answers for a resource of the row's namespace, or for a
// cluster-scoped one. It reports whether it dropped anything.
func (r *ObjectRow) Unlink(may func(resource string, cluster bool) bool) bool {
	if r.Linked == nil {
		return false
	}
	if resource, cluster := r.linkedRight(); resource != "" && may(resource, cluster) {
		return false
	}
	r.Linked = nil
	return true
}

// Related is what the drawer of an object shows of it and of the objects
// around it, for one person.
type Related struct {
	// Hidden are the kinds the drawer would show and the person may not
	// list, so that it says so rather than "none".
	Hidden    []string          `json:"hidden,omitempty"`
	Endpoints *EndpointsDetails `json:"endpoints,omitempty"`
	NetPol    *NetPolDetails    `json:"netpol,omitempty"`
	Claim     *ClaimRelated     `json:"claim,omitempty"`
	RBAC      *RBACDetails      `json:"rbac,omitempty"`
	Budget    *BudgetDetails    `json:"budget,omitempty"`
	Lease     *LeaseDetails     `json:"lease,omitempty"`
}

// RelatedNeeds lists what BuildRelated will ask Can about an object.
func RelatedNeeds(src Source, k kube.Kind, namespace, name string) []Need {
	switch o := src.Object(k.Name, namespace, name).(type) {
	case *kube.LeaseSummary:
		return leaseNeeds(o)
	case *corev1.Endpoints:
		return endpointsNeeds(o, namespace)
	case *discoveryv1.EndpointSlice:
		return endpointsNeeds(o, namespace)
	case *networkingv1.NetworkPolicy, *policyv1.PodDisruptionBudget:
		return []Need{{Resource: "pods", Namespace: namespace}}
	case *corev1.PersistentVolumeClaim:
		return []Need{{Resource: "pods", Namespace: namespace}, {Resource: "persistentvolumes"}}
	case *rbacv1.Role:
		return roleNeeds(src, o)
	case *rbacv1.RoleBinding:
		return bindingNeeds(o)
	}
	return nil
}

// BuildRelated builds it; nil for a kind with none.
func BuildRelated(src Source, k kube.Kind, namespace, name string, can Can, now time.Time) *Related {
	switch o := src.Object(k.Name, namespace, name).(type) {
	case *kube.LeaseSummary:
		return &Related{Lease: leaseDetails(src, o, can)}
	case *corev1.Endpoints:
		return &Related{Endpoints: endpointsDetails(src, o, namespace, name, can)}
	case *kube.EndpointsSummary:
		// Not read whole: none of it is known here.
		return &Related{Endpoints: &EndpointsDetails{Addresses: []EndpointRow{}, Error: "The addresses could not be read."}}
	case *discoveryv1.EndpointSlice:
		return &Related{Endpoints: endpointsDetails(src, o, namespace, name, can)}
	case *networkingv1.NetworkPolicy:
		out := &Related{NetPol: netPolDetails(o)}
		if can("pods", namespace) {
			out.NetPol.Pods = relatedPods(selectedPods(o, podsIn(src, namespace)), now)
		} else {
			out.Hidden = []string{"pods"}
		}
		return out
	case *corev1.PersistentVolumeClaim:
		out := &Related{Claim: &ClaimRelated{}}
		if can("pods", namespace) {
			pods := claimPods(src, namespace)[name]
			out.Claim.Pods, out.Claim.Usage = relatedPods(pods, now), claimSpace(src, o, pods)
		} else {
			out.Hidden = append(out.Hidden, "pods")
		}
		if !can("persistentvolumes", "") {
			out.Hidden = append(out.Hidden, "volumes")
		} else if v, _ := src.Object("persistentvolumes", "", o.Spec.VolumeName).(*corev1.PersistentVolume); v != nil {
			out.Claim.Volume = &ClaimVolume{Name: v.Name, Phase: string(v.Status.Phase), Reclaim: string(v.Spec.PersistentVolumeReclaimPolicy)}
		}
		return out
	case *rbacv1.Role:
		d, hidden := roleDetails(src, o, can)
		return &Related{RBAC: d, Hidden: hidden}
	case *rbacv1.RoleBinding:
		d, hidden := bindingDetails(src, o, can)
		return &Related{RBAC: d, Hidden: hidden}
	case *policyv1.PodDisruptionBudget:
		pods := can("pods", namespace)
		out := &Related{Budget: budgetDetails(src, o, pods)}
		if !pods {
			out.Hidden = []string{"pods"}
		}
		return out
	}
	return nil
}
