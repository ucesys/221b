package kube

import (
	"context"
	"slices"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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

// EndpointsListed is how many addresses of Endpoints are kept.
const EndpointsListed = 3

// EndpointsSummary is what a list shows of Endpoints: the first few
// addresses, the ports, and how many addresses are ready. The drawer reads
// the rest from the one object (Cluster.Endpoints): a cluster's Endpoints
// can have hundreds of thousands of addresses.
type EndpointsSummary struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	IPs          []string
	Ports        []EndpointsPort
	Ready, Total int
}

// EndpointsPort is a port of Endpoints.
type EndpointsPort struct {
	Name     string
	Protocol string
	Port     int32
}

// DeepCopyObject implements runtime.Object.
func (e *EndpointsSummary) DeepCopyObject() runtime.Object {
	if e == nil {
		return nil
	}
	out := *e
	out.ObjectMeta = *e.ObjectMeta.DeepCopy()
	out.IPs, out.Ports = slices.Clone(e.IPs), slices.Clone(e.Ports)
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
	out := &EndpointsSummary{TypeMeta: e.TypeMeta, ObjectMeta: e.ObjectMeta}
	out.ManagedFields, out.Annotations = nil, nil
	for _, s := range e.Subsets {
		for _, p := range s.Ports {
			port := EndpointsPort{Name: p.Name, Port: p.Port, Protocol: string(p.Protocol)}
			if !slices.Contains(out.Ports, port) {
				out.Ports = append(out.Ports, port)
			}
		}
		out.Ready += len(s.Addresses)
		out.Total += len(s.Addresses) + len(s.NotReadyAddresses)
		for _, as := range [][]corev1.EndpointAddress{s.Addresses, s.NotReadyAddresses} {
			for _, a := range as[:min(len(as), EndpointsListed-len(out.IPs))] {
				out.IPs = append(out.IPs, a.IP)
			}
		}
	}
	return out, nil
}

// Endpoints reads one Endpoints object live, as the person.
func (c *Cluster) Endpoints(ctx context.Context, p Person, namespace, name string) (*corev1.Endpoints, error) {
	if err := CheckPathNames(namespace, name); err != nil {
		return nil, err
	}
	if namespace == "" {
		return nil, apierrors.NewBadRequest("Endpoints are in a namespace: name it")
	}
	cs, err := c.as(p)
	if err != nil {
		return nil, err
	}
	out := &corev1.Endpoints{}
	err = cs.CoreV1().RESTClient().Get().Namespace(namespace).Resource("endpoints").Name(name).Do(ctx).Into(out)
	return out, err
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
		return ok && o.Ready == n.Ready && o.Total == n.Total && sameMeta(&o.ObjectMeta, &n.ObjectMeta) && slices.Equal(o.IPs, n.IPs) && slices.Equal(o.Ports, n.Ports)
	}
	return false
}

// sameMeta compares what is shown of an object's metadata: an object made
// again with the same name is another one.
func sameMeta(a, b *metav1.ObjectMeta) bool {
	return a.UID == b.UID && a.CreationTimestamp.Equal(&b.CreationTimestamp) && apiequality.Semantic.DeepEqual(a.Labels, b.Labels) && apiequality.Semantic.DeepEqual(a.OwnerReferences, b.OwnerReferences)
}
