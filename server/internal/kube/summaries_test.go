package kube

import (
	"fmt"
	"reflect"
	"runtime"
	"strconv"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func of[T any](v T) *T { return &v }

// nodeLease is a node's lease as the kubelet writes it.
func nodeLease(i int, renewed time.Time) *coordinationv1.Lease {
	name := fmt.Sprintf("worker-%05d.example.internal", i)
	return &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "kube-node-lease", ResourceVersion: strconv.Itoa(int(renewed.Unix())), CreationTimestamp: metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Node", Name: name, UID: "0b1c9f9e-1111-4222-8333-944445555666"}},
			ManagedFields:   []metav1.ManagedFieldsEntry{{Manager: "kubelet", Operation: "Update", APIVersion: "coordination.k8s.io/v1", FieldsType: "FieldsV1", FieldsV1: &metav1.FieldsV1{Raw: []byte(`{"f:metadata":{"f:ownerReferences":{".":{},"k:{\"uid\":\"0b1c9f9e-1111-4222-8333-944445555666\"}":{}}},"f:spec":{"f:holderIdentity":{},"f:leaseDurationSeconds":{},"f:renewTime":{}}}`)}}},
		},
		Spec: coordinationv1.LeaseSpec{HolderIdentity: of(name), LeaseDurationSeconds: of(int32(40)), RenewTime: of(metav1.NewMicroTime(renewed))},
	}
}

func leaseOf(t testing.TB, l *coordinationv1.Lease) *LeaseSummary {
	t.Helper()
	out, err := SummarizeLease(l)
	if err != nil {
		t.Fatal(err)
	}
	return out.(*LeaseSummary)
}

// owner-47: a renewal reaches neither the cached lease nor the rows: only
// its resource version differs, and the update marks nothing.
func TestALeasesRenewalChangesNothingShown(t *testing.T) {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	a, b := leaseOf(t, nodeLease(1, at)), leaseOf(t, nodeLease(1, at.Add(10*time.Second)))
	if a.ResourceVersion == b.ResourceVersion {
		t.Fatal("the two leases are one version: nothing is tested")
	}
	b.ResourceVersion = a.ResourceVersion
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("a renewal changed the cached lease:\n%+v\n%+v", a, b)
	}

	var changes int
	c := &Cluster{renewals: map[string]renewal{}, events: map[string]uint64{}, notify: func(Change) { changes++ }}
	kind, _ := KindByName("leases")
	renew := func(old, l *coordinationv1.Lease) {
		c.noteRenewal(l)
		c.changed(kind, leaseOf(t, old), leaseOf(t, l))
	}
	first := nodeLease(1, at)
	c.noteRenewal(first)
	for i := 1; i <= 5; i++ {
		renew(nodeLease(1, at), nodeLease(1, at.Add(time.Duration(i)*10*time.Second)))
	}
	if changes != 0 {
		t.Errorf("renewals in time marked rows %d times", changes)
	}
	if got, ok := c.LeaseRenewed("kube-node-lease", first.Name); !ok || !got.Equal(at.Add(50*time.Second)) {
		t.Errorf("last renewed %v %v", got, ok)
	}
	// Renewed after it had run out: it was expired and is held again.
	renew(nodeLease(1, at), nodeLease(1, at.Add(5*time.Minute)))
	if changes != 1 {
		t.Errorf("a lease held again marked rows %d times, want 1", changes)
	}
	// A new holder, duration or hand-over is a change.
	other := nodeLease(1, at.Add(5*time.Minute+10*time.Second))
	other.Spec.HolderIdentity = of("someone-else")
	renew(nodeLease(1, at), other)
	if changes != 2 {
		t.Errorf("a new holder marked rows %d times, want 2", changes)
	}
	// Without a duration a lease never runs out.
	none := func(at time.Time) *coordinationv1.Lease {
		l := nodeLease(2, at)
		l.Spec.LeaseDurationSeconds = nil
		return l
	}
	renew(none(at), none(at.Add(time.Minute)))
	renew(none(at), none(at.Add(time.Hour)))
	if changes != 2 {
		t.Errorf("renewals without a duration marked rows: %d", changes)
	}
}

func TestALeaseWithNothingSetIsSummarized(t *testing.T) {
	s := leaseOf(t, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: "empty", Namespace: "x"}})
	if s.Holder != "" || s.Seconds != 0 || !s.Acquired.IsZero() || s.Transitions != 0 {
		t.Errorf("%+v", s)
	}
	c := &Cluster{renewals: map[string]renewal{}}
	c.noteRenewal(&coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: "empty", Namespace: "x"}})
	if _, ok := c.LeaseRenewed("x", "empty"); ok {
		t.Error("a lease never renewed says when it was")
	}
}

// largeEndpoints is an Endpoints object with n pod addresses on 50 nodes.
func largeEndpoints(i, n int) *corev1.Endpoints {
	ns := "apps"
	e := &corev1.Endpoints{
		ObjectMeta: metav1.ObjectMeta{
			Name: fmt.Sprintf("service-%04d", i), Namespace: ns, ResourceVersion: "1",
			Annotations:   map[string]string{"endpoints.kubernetes.io/last-change-trigger-time": "2026-11-30T12:00:00Z"},
			ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "kube-controller-manager", Operation: "Update", FieldsV1: &metav1.FieldsV1{Raw: []byte(`{"f:subsets":{}}`)}}},
		},
		Subsets: []corev1.EndpointSubset{{Ports: []corev1.EndpointPort{{Name: "http", Port: 8080, Protocol: corev1.ProtocolTCP}}}},
	}
	for j := 0; j < n; j++ {
		e.Subsets[0].Addresses = append(e.Subsets[0].Addresses, corev1.EndpointAddress{
			IP: fmt.Sprintf("10.%d.%d.%d", i%250, j/250, j%250), NodeName: of(fmt.Sprintf("worker-%05d.example.internal", j%50)),
			TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: ns, Name: fmt.Sprintf("service-%04d-7c9f8d6b5-%05d", i, j), UID: "0b1c9f9e-1111-4222-8333-944445555666"},
		})
	}
	return e
}

func TestEndpointsAreSummarized(t *testing.T) {
	e := largeEndpoints(1, 3)
	e.Annotations[corev1.EndpointsOverCapacity] = "truncated"
	e.Subsets[0].NotReadyAddresses = []corev1.EndpointAddress{{IP: "10.9.9.9", TargetRef: &corev1.ObjectReference{Kind: "VM", Namespace: "vms", Name: "db"}}, {IP: "fd00::1"}}
	out, err := SummarizeEndpoints(e)
	if err != nil {
		t.Fatal(err)
	}
	s := out.(*EndpointsSummary)
	as := s.Subsets[0].Addresses
	if !s.Truncated || s.Annotations != nil || s.ManagedFields != nil || len(as) != 5 {
		t.Fatalf("%+v", s)
	}
	if want := (EndpointsAddress{IP: "10.1.0.0", Kind: "Pod", Name: "service-0001-7c9f8d6b5-00000", Node: "worker-00000.example.internal", Ready: true}); as[0] != want {
		t.Errorf("%+v", as[0])
	}
	if want := (EndpointsAddress{IP: "10.9.9.9", Kind: "VM", Namespace: "vms", Name: "db"}); as[3] != want {
		t.Errorf("%+v", as[3])
	}
	if want := (EndpointsAddress{IP: "fd00::1"}); as[4] != want {
		t.Errorf("%+v", as[4])
	}
	if out, _ := SummarizeEndpoints(&corev1.Endpoints{}); len(out.(*EndpointsSummary).Subsets) != 0 {
		t.Error("empty Endpoints have subsets")
	}

	// Annotations alone (the time of the last change, an election's
	// renewal) change nothing shown; an address does.
	c := &Cluster{}
	a, _ := SummarizeEndpoints(largeEndpoints(1, 3))
	again := largeEndpoints(1, 3)
	again.Annotations = map[string]string{"control-plane.alpha.kubernetes.io/leader": "{}"}
	b, _ := SummarizeEndpoints(again)
	more, _ := SummarizeEndpoints(largeEndpoints(1, 4))
	if !c.onlyRenewed(a, b) || c.onlyRenewed(a, more) {
		t.Error("only a change of addresses is one")
	}
}

// before is what the metadata watch cached of them until owner-47.
func partial(m metav1.ObjectMeta) *metav1.PartialObjectMetadata {
	return &metav1.PartialObjectMetadata{ObjectMeta: m}
}

type wire interface{ Marshal() ([]byte, error) }

func encodedOf(tb testing.TB, o wire) []byte {
	tb.Helper()
	b, err := o.Marshal()
	if err != nil {
		tb.Fatal(err)
	}
	return b
}

// measure decodes every object as the watch does, transforms it and keeps
// it, and reports the time it took and the memory they keep.
func measure(t *testing.T, what string, data [][]byte, decode func([]byte) any) {
	t.Helper()
	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	base := heap()
	kept := make([]any, 0, len(data))
	start := time.Now()
	for _, b := range data {
		kept = append(kept, decode(b))
	}
	took := time.Since(start)
	used := int64(heap()) - int64(base)
	t.Logf("MEASURE %-34s %6d objects %8.1f KB on the wire %8.1f KB kept %9s", what, len(kept), float64(total(data))/1024, float64(used)/1024, took.Round(10*time.Microsecond))
	runtime.KeepAlive(kept)
}

func total(data [][]byte) (n int) {
	for _, b := range data {
		n += len(b)
	}
	return n
}

// owner-47's numbers: run with -run TestMeasureTheWatches -v, without -race.
func TestMeasureTheWatches(t *testing.T) {
	if testing.Short() || !testing.Verbose() {
		t.Skip("measures only with -v")
	}
	must := func(o any, err error) any {
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	asPartial := func(b []byte) any {
		p := &metav1.PartialObjectMetadata{}
		if err := p.Unmarshal(b); err != nil {
			t.Fatal(err)
		}
		return must(stripMetadata(p))
	}
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	c := &Cluster{renewals: map[string]renewal{}}
	asLease := func(b []byte) any {
		l := &coordinationv1.Lease{}
		if err := l.Unmarshal(b); err != nil {
			t.Fatal(err)
		}
		c.noteRenewal(l)
		return must(SummarizeLease(l))
	}
	var oldLeases, newLeases [][]byte
	for i := 0; i < 15000; i++ {
		l := nodeLease(i, at)
		oldLeases, newLeases = append(oldLeases, encodedOf(t, partial(l.ObjectMeta))), append(newLeases, encodedOf(t, l))
	}
	measure(t, "15,000 leases, before (metadata)", oldLeases, asPartial)
	measure(t, "15,000 leases, after (and renewals)", newLeases, asLease)

	asEndpoints := func(b []byte) any {
		e := &corev1.Endpoints{}
		if err := e.Unmarshal(b); err != nil {
			t.Fatal(err)
		}
		return must(SummarizeEndpoints(e))
	}
	for _, size := range []struct{ objects, addresses int }{{100, 1000}, {5000, 10}} {
		var before, after [][]byte
		for i := 0; i < size.objects; i++ {
			e := largeEndpoints(i, size.addresses)
			before, after = append(before, encodedOf(t, partial(e.ObjectMeta))), append(after, encodedOf(t, e))
		}
		label := fmt.Sprintf("%d Endpoints of %d", size.objects, size.addresses)
		measure(t, label+", before", before, asPartial)
		measure(t, label+", after", after, asEndpoints)
	}
}
