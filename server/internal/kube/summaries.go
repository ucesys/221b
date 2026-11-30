package kube

import (
	"slices"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Leases and Endpoints are watched whole and cached as these summaries:
// what the Namespaces tab shows of them, and no more (owner-47).

// LeaseSummary is a Lease without its renewal, which changes every few
// seconds for each node: two renewals of the same holder give equal
// summaries but for the resource version, so no row changes with them.
type LeaseSummary struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	Holder string
	// Seconds is how long the lease is good for after a renewal; 0 when
	// it does not say.
	Seconds     int32
	Acquired    time.Time
	Transitions int32
}

// DeepCopyObject implements runtime.Object.
func (l *LeaseSummary) DeepCopyObject() runtime.Object {
	if l == nil {
		return nil
	}
	out := *l
	out.ObjectMeta = *l.ObjectMeta.DeepCopy()
	return &out
}

// SummarizeLease is the transform of leases.
func SummarizeLease(obj any) (any, error) {
	l, ok := obj.(*coordinationv1.Lease)
	if !ok {
		return obj, nil
	}
	out := &LeaseSummary{TypeMeta: l.TypeMeta, ObjectMeta: l.ObjectMeta}
	out.ManagedFields, out.Annotations = nil, nil
	if l.Spec.HolderIdentity != nil {
		out.Holder = *l.Spec.HolderIdentity
	}
	if out.Holder == out.Name {
		// A node's lease is named after its holder: one string, not two.
		out.Holder = out.Name
	}
	if l.Spec.LeaseDurationSeconds != nil {
		out.Seconds = *l.Spec.LeaseDurationSeconds
	}
	if l.Spec.AcquireTime != nil {
		out.Acquired = l.Spec.AcquireTime.UTC()
	}
	if l.Spec.LeaseTransitions != nil {
		out.Transitions = *l.Spec.LeaseTransitions
	}
	return out, nil
}

// EndpointsSummary is the addresses of an Endpoints object.
type EndpointsSummary struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	// Truncated says Kubernetes left out addresses past the 1,000 an
	// Endpoints object may have; its EndpointSlices have them all.
	Truncated bool
	Subsets   []EndpointsSubset
}

// EndpointsSubset is addresses that share their ports.
type EndpointsSubset struct {
	Ports     []EndpointsPort
	Addresses []EndpointsAddress
}

// EndpointsPort is a port of a subset.
type EndpointsPort struct {
	Name     string
	Protocol string
	Port     int32
}

// EndpointsAddress is one address and what is behind it. Namespace is the
// target's when it is not the object's own.
type EndpointsAddress struct {
	IP, Kind, Namespace, Name, Node string
	Ready                           bool
}

// DeepCopyObject implements runtime.Object.
func (e *EndpointsSummary) DeepCopyObject() runtime.Object {
	if e == nil {
		return nil
	}
	out := *e
	out.ObjectMeta = *e.ObjectMeta.DeepCopy()
	out.Subsets = slices.Clone(e.Subsets)
	for i := range out.Subsets {
		out.Subsets[i].Ports = slices.Clone(out.Subsets[i].Ports)
		out.Subsets[i].Addresses = slices.Clone(out.Subsets[i].Addresses)
	}
	return &out
}

// SummarizeEndpoints is the transform of Endpoints. Their annotations go:
// one holds the time of the last change, and one that older components
// elect a leader with holds its renewals.
func SummarizeEndpoints(obj any) (any, error) {
	e, ok := obj.(*corev1.Endpoints)
	if !ok {
		return obj, nil
	}
	out := &EndpointsSummary{TypeMeta: e.TypeMeta, ObjectMeta: e.ObjectMeta, Truncated: e.Annotations[corev1.EndpointsOverCapacity] == "truncated"}
	out.ManagedFields, out.Annotations = nil, nil
	// Many addresses are on the same few nodes: each name is kept once.
	seen := map[string]string{}
	once := func(s string) string {
		if kept, ok := seen[s]; ok {
			return kept
		}
		seen[s] = s
		return s
	}
	if len(e.Subsets) > 0 {
		out.Subsets = make([]EndpointsSubset, 0, len(e.Subsets))
	}
	for _, s := range e.Subsets {
		sub := EndpointsSubset{Addresses: make([]EndpointsAddress, 0, len(s.Addresses)+len(s.NotReadyAddresses))}
		for _, p := range s.Ports {
			sub.Ports = append(sub.Ports, EndpointsPort{Name: p.Name, Port: p.Port, Protocol: string(p.Protocol)})
		}
		add := func(as []corev1.EndpointAddress, ready bool) {
			for _, a := range as {
				to := EndpointsAddress{IP: a.IP, Ready: ready}
				if a.NodeName != nil {
					to.Node = once(*a.NodeName)
				}
				if t := a.TargetRef; t != nil {
					to.Kind, to.Name = once(t.Kind), t.Name
					if t.Namespace != e.Namespace {
						to.Namespace = once(t.Namespace)
					}
				}
				sub.Addresses = append(sub.Addresses, to)
			}
		}
		add(s.Addresses, true)
		add(s.NotReadyAddresses, false)
		out.Subsets = append(out.Subsets, sub)
	}
	return out, nil
}

// renewal is when a lease was last renewed, and the time before that.
type renewal struct{ at, before time.Time }

// noteRenewal keeps a lease's renewal beside the cache, for its drawer and
// to tell whether it is held: in the cached object it would change it, and
// every row made from it, every few seconds.
func (c *Cluster) noteRenewal(obj any) {
	l, ok := obj.(*coordinationv1.Lease)
	if !ok {
		return
	}
	key := l.Namespace + "/" + l.Name
	var at time.Time
	if l.Spec.RenewTime != nil {
		at = l.Spec.RenewTime.UTC()
	}
	c.renewMu.Lock()
	defer c.renewMu.Unlock()
	if old := c.renewals[key]; !old.at.Equal(at) {
		c.renewals[key] = renewal{at: at, before: old.at}
	}
}

// LeaseRenewed is when a lease was last renewed; ok is false when it never
// was, or is not known.
func (c *Cluster) LeaseRenewed(namespace, name string) (time.Time, bool) {
	c.renewMu.Lock()
	defer c.renewMu.Unlock()
	r, ok := c.renewals[namespace+"/"+name]
	return r.at, ok && !r.at.IsZero()
}

// onlyRenewed says whether an update changed nothing that is shown: a
// lease renewed in time, or Endpoints whose annotations changed. A lease
// renewed after it had run out changed: it was expired, and is held again.
func (c *Cluster) onlyRenewed(old, obj any) bool {
	switch o := old.(type) {
	case *LeaseSummary:
		n, ok := obj.(*LeaseSummary)
		if !ok || o.Holder != n.Holder || o.Seconds != n.Seconds || o.Transitions != n.Transitions || !o.Acquired.Equal(n.Acquired) || !sameMeta(&o.ObjectMeta, &n.ObjectMeta) {
			return false
		}
		if n.Seconds <= 0 {
			return true // without a duration it never runs out
		}
		c.renewMu.Lock()
		r := c.renewals[n.Namespace+"/"+n.Name]
		c.renewMu.Unlock()
		return r.before.IsZero() || !r.at.IsZero() && !r.at.After(r.before.Add(time.Duration(n.Seconds)*time.Second))
	case *EndpointsSummary:
		n, ok := obj.(*EndpointsSummary)
		return ok && o.Truncated == n.Truncated && sameMeta(&o.ObjectMeta, &n.ObjectMeta) && slices.EqualFunc(o.Subsets, n.Subsets, func(a, b EndpointsSubset) bool {
			return slices.Equal(a.Ports, b.Ports) && slices.Equal(a.Addresses, b.Addresses)
		})
	}
	return false
}

// sameMeta compares what is shown of an object's metadata: an object made
// again with the same name is another one.
func sameMeta(a, b *metav1.ObjectMeta) bool {
	return a.UID == b.UID && a.CreationTimestamp.Equal(&b.CreationTimestamp) && apiequality.Semantic.DeepEqual(a.Labels, b.Labels) && apiequality.Semantic.DeepEqual(a.OwnerReferences, b.OwnerReferences)
}
