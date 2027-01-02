package live

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/nodes"
	"github.com/ucesys/221b/server/internal/views"
)

type snapshot struct {
	At          time.Time       `json:"at"`
	RefreshedAt *time.Time      `json:"refreshedAt"`
	Cluster     *kube.Info      `json:"cluster"`
	Settings    json.RawMessage `json:"settings"`
	Unscheduled int             `json:"unscheduled"`
	Counts      map[string]int  `json:"counts"`
	Views       map[string]struct {
		Version uint64                     `json:"version"`
		Rows    []json.RawMessage          `json:"rows"`
		Usage   map[string]json.RawMessage `json:"usage"`
	} `json:"views"`
}

func decodeSnapshot(t *testing.T, b []byte) snapshot {
	t.Helper()
	var s snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatalf("snapshot is not JSON: %v\n%s", err, b)
	}
	return s
}

func rowName(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var r struct{ Name string }
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	return r.Name
}

// taken decodes the events waiting for a subscriber.
type taken struct {
	rows    []Rows
	meta    []Meta
	refresh []Refresh
}

func take(t *testing.T, sub *Sub) taken {
	t.Helper()
	events, resync := sub.Take()
	if resync {
		t.Fatal("unexpected resync")
	}
	var out taken
	for _, e := range events {
		switch e.Name {
		case "rows":
			var r Rows
			if err := json.Unmarshal(e.Data, &r); err != nil {
				t.Fatalf("rows event is not JSON: %v", err)
			}
			out.rows = append(out.rows, r)
		case "meta":
			var m Meta
			if err := json.Unmarshal(e.Data, &m); err != nil {
				t.Fatalf("meta event is not JSON: %v", err)
			}
			out.meta = append(out.meta, m)
		case "refresh":
			var r Refresh
			if err := json.Unmarshal(e.Data, &r); err != nil {
				t.Fatalf("refresh event is not JSON: %v", err)
			}
			out.refresh = append(out.refresh, r)
		default:
			t.Fatalf("unknown event %q", e.Name)
		}
	}
	return out
}

func listed() kube.Change {
	ch := kube.Change{Info: true, Totals: true}
	for _, v := range []string{ViewNodes, ViewPods, ViewNamespaces, ViewServices, ViewHelm} {
		ch.Mark(v, kube.AllRows)
	}
	return ch
}

func pod(ns, name, node string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID("uid-" + name)},
		Spec:       corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Name: "app", Image: "app:1"}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}},
	}
}

func TestSnapshotAndRows(t *testing.T) {
	src := fake.New("b", "a")
	s := New(src, Options{})
	s.Notify(listed())
	s.Process()

	snap := decodeSnapshot(t, s.Snapshot([]string{ViewNodes}, nil))
	v := snap.Views[ViewNodes]
	if v.Version != 1 || len(v.Rows) != 2 || snap.Cluster == nil || snap.Cluster.Name != "test" {
		t.Fatalf("snapshot %+v", snap)
	}
	if snap.Counts[ViewNodes] != 2 || snap.Counts[ViewHelm] != 0 {
		t.Fatalf("counts %v", snap.Counts)
	}
	if rowName(t, v.Rows[0]) != "a" || rowName(t, v.Rows[1]) != "b" {
		t.Fatal("rows are not sorted by name")
	}

	sub, start, err := s.Subscribe([]string{ViewNodes}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Unsubscribe(sub)
	if decodeSnapshot(t, start).Views[ViewNodes].Version != 1 {
		t.Fatal("subscription should start from the current snapshot")
	}

	// Recomputing an unchanged node publishes nothing.
	s.Notify(kube.Change{Views: map[string][]string{ViewNodes: {"a"}}})
	s.Process()
	if got := take(t, sub); len(got.rows) != 0 || len(got.meta) != 0 {
		t.Fatalf("unexpected events %+v", got)
	}

	// A cordoned node is sent as an upsert of its row only.
	src.Update("nodes", "", "a", func(o runtime.Object) { o.(*corev1.Node).Spec.Unschedulable = true })
	s.Notify(kube.Change{Views: map[string][]string{ViewNodes: {"a"}}})
	s.Process()
	got := take(t, sub)
	if len(got.rows) != 1 || len(got.meta) != 0 {
		t.Fatalf("got %+v", got)
	}
	r := got.rows[0]
	if r.View != ViewNodes || r.Version != 2 || len(r.Upserts) != 1 || rowName(t, r.Upserts[0]) != "a" || len(r.Removes) != 0 {
		t.Fatalf("rows %+v", r)
	}

	// A deleted node is removed, and the counts follow.
	src.Delete("nodes", "", "b")
	s.Notify(kube.Change{Views: map[string][]string{ViewNodes: {"b"}}})
	s.Process()
	got = take(t, sub)
	r = got.rows[0]
	if r.Version != 3 || len(r.Removes) != 1 || r.Removes[0] != "b" {
		t.Fatalf("rows %+v", r)
	}
	if len(got.meta) != 1 || got.meta[0].Counts[ViewNodes] != 1 {
		t.Fatalf("meta %+v", got.meta)
	}
	if _, ok := s.Row(ViewNodes, "b"); ok {
		t.Fatal("removed row still served")
	}

	// A connection change carries the cluster details, apart from rows.
	src.SetInfo(func(i *kube.Info) { i.State = kube.StateDisconnected })
	s.Notify(kube.Change{Info: true})
	s.Process()
	got = take(t, sub)
	if len(got.rows) != 0 || len(got.meta) != 1 || got.meta[0].Cluster == nil || got.meta[0].Cluster.State != kube.StateDisconnected {
		t.Fatalf("got %+v", got)
	}

	// Unscheduled pods change the count.
	src.Put(pod("default", "p", ""))
	s.Notify(kube.Change{Totals: true})
	s.Process()
	got = take(t, sub)
	if len(got.meta) != 1 || got.meta[0].Unscheduled == nil || *got.meta[0].Unscheduled != 1 {
		t.Fatalf("got %+v", got)
	}

	// A boot time read later reaches the row.
	src.SetBoot("a", time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC))
	s.Notify(kube.Change{Views: map[string][]string{ViewNodes: {"a"}}})
	s.Process()
	r = take(t, sub).rows[0]
	if len(r.Upserts) != 1 || !json.Valid(r.Upserts[0]) {
		t.Fatalf("rows %+v", r)
	}
	var row nodes.Row
	_ = json.Unmarshal(r.Upserts[0], &row)
	if row.BootedAt == nil || !row.BootedAt.Equal(time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("row %+v lacks the boot time", row)
	}
}

func TestSubscribersGetOnlyTheirViews(t *testing.T) {
	src := fake.New("a")
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}})
	src.Put(pod("default", "p1", "a"))
	s := New(src, Options{})
	s.Notify(listed())
	s.Process()

	nodesSub, _, _ := s.Subscribe([]string{ViewNodes}, nil)
	defer s.Unsubscribe(nodesSub)
	both, start, err := s.Subscribe([]string{ViewNodes, ViewPods}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Unsubscribe(both)
	snap := decodeSnapshot(t, start)
	if len(snap.Views) != 2 || len(snap.Views[ViewPods].Rows) != 1 || len(snap.Views[ViewNodes].Rows) != 1 {
		t.Fatalf("snapshot %+v", snap)
	}
	if !src.WantsPodUsage() {
		t.Fatal("pod usage should be wanted while someone shows pods")
	}

	src.Put(pod("default", "p2", "a"))
	s.Notify(kube.Change{Views: map[string][]string{ViewPods: {"default/p2"}, ViewNodes: {"a"}}})
	s.Process()
	if got := take(t, nodesSub); len(got.rows) != 1 || got.rows[0].View != ViewNodes {
		t.Fatalf("nodes subscriber got %+v", got)
	}
	got := take(t, both)
	if len(got.rows) != 2 || got.rows[0].View != ViewNodes || got.rows[1].View != ViewPods || rowName(t, got.rows[1].Upserts[0]) != "p2" {
		t.Fatalf("both subscriber got %+v", got)
	}

	s.Unsubscribe(both)
	if src.WantsPodUsage() {
		t.Fatal("pod usage should not be wanted once nobody shows pods")
	}
}

func TestPodUsageIsSentApartFromRows(t *testing.T) {
	src := fake.New("a")
	src.Put(pod("default", "p1", "a"))
	s := New(src, Options{})
	s.Notify(listed())
	s.Process()
	sub, start, _ := s.Subscribe([]string{ViewPods}, nil)
	defer s.Unsubscribe(sub)
	if snap := decodeSnapshot(t, start); len(snap.Views[ViewPods].Rows) != 1 || len(snap.Views[ViewPods].Usage) != 0 {
		t.Fatalf("snapshot %+v", snap)
	}

	// A usage reading changes nothing in the rows.
	src.SetPodUsage(map[string]nodes.Usage{"default/p1": {CPUMilli: 20, MemoryBytes: 1 << 20}, "default/gone": {CPUMilli: 1}})
	s.Notify(kube.Change{Views: map[string][]string{ViewPods: {kube.UsageOnly}}})
	s.Process()
	got := take(t, sub)
	if len(got.rows) != 1 {
		t.Fatalf("got %+v", got)
	}
	r := got.rows[0]
	if len(r.Upserts) != 0 || len(r.Removes) != 0 || len(r.Usage) != 1 || string(r.Usage["default/p1"]) != `{"cpuMilli":20,"memoryBytes":1048576}` {
		t.Fatalf("rows %+v", r)
	}
	if snap := decodeSnapshot(t, s.Snapshot([]string{ViewPods}, nil)); len(snap.Views[ViewPods].Usage) != 1 {
		t.Fatalf("snapshot %+v", snap)
	}

	// The same reading again publishes nothing; a reading gone is removed.
	s.Notify(kube.Change{Views: map[string][]string{ViewPods: {kube.UsageOnly}}})
	s.Process()
	if got := take(t, sub); len(got.rows) != 0 {
		t.Fatalf("got %+v", got)
	}
	src.SetPodUsage(nil)
	s.Notify(kube.Change{Views: map[string][]string{ViewPods: {kube.UsageOnly}}})
	s.Process()
	r = take(t, sub).rows[0]
	if len(r.UsageRemoves) != 1 || r.UsageRemoves[0] != "default/p1" {
		t.Fatalf("rows %+v", r)
	}
}

func TestNamespaceViewsExistWhileShown(t *testing.T) {
	src := fake.New("a")
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop"}})
	src.Put(pod("shop", "web", "a"))
	src.Put(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cfg", Namespace: "shop"}, Data: map[string]string{"k": "v"}})
	now := time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)
	s := New(src, Options{Idle: time.Minute, Now: func() time.Time { return now }})
	s.Notify(listed())
	s.Process()
	if views := s.Views(); strings.Join(views, ",") != "alerts,helm,namespaces,nodes,services" {
		t.Fatalf("views %v", views)
	}

	if _, _, err := s.Subscribe([]string{"ns:"}, nil); err == nil {
		t.Fatal("an empty namespace should be refused")
	}
	if _, _, err := s.Subscribe([]string{"bogus"}, nil); err == nil {
		t.Fatal("an unknown view should be refused")
	}
	if src.WantsPodUsage() {
		t.Fatal("nobody shows pods yet")
	}
	sub, start, err := s.Subscribe([]string{ViewNamespaces, "ns:shop"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A namespace's workload drawers list pods with their usage.
	if !src.WantsPodUsage() {
		t.Fatal("showing a namespace should read pod usage")
	}
	snap := decodeSnapshot(t, start)
	rows := snap.Views["ns:shop"].Rows
	if len(rows) != 2 || rowName(t, rows[0]) != "cfg" || rowName(t, rows[1]) != "web" {
		t.Fatalf("namespace rows %s", rows)
	}
	if len(snap.Views[ViewNamespaces].Rows) != 1 {
		t.Fatalf("namespaces %+v", snap.Views[ViewNamespaces])
	}

	// A change in the namespace rebuilds its objects.
	src.Put(&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "shop"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.0.0.1"}})
	s.Notify(kube.Change{Views: map[string][]string{"ns:shop": {kube.AllRows}, ViewNamespaces: {"shop"}, ViewServices: {"shop/web"}}})
	s.Process()
	got := take(t, sub)
	if len(got.rows) != 2 {
		t.Fatalf("got %+v", got)
	}
	var keys []string
	for _, r := range got.rows {
		keys = append(keys, r.View)
	}
	if strings.Join(keys, ",") != "namespaces,ns:shop" {
		t.Fatalf("views changed: %v", keys)
	}

	// Once nobody shows it, the view is dropped after a while.
	s.Unsubscribe(sub)
	if src.WantsPodUsage() {
		t.Fatal("pod usage should stop being read once nobody shows pods")
	}
	s.Notify(kube.Change{Views: map[string][]string{"ns:shop": {kube.AllRows}}})
	s.Process()
	if views := s.Views(); !strings.Contains(strings.Join(views, ","), "ns:shop") {
		t.Fatalf("the view should be kept a while: %v", views)
	}
	now = now.Add(2 * time.Minute)
	s.Process()
	if views := s.Views(); strings.Contains(strings.Join(views, ","), "ns:shop") {
		t.Fatalf("the idle view should be dropped: %v", views)
	}
}

func TestHelmViewIsEmptyWithSecretsOff(t *testing.T) {
	src := fake.New("a")
	src.SetSecrets(false)
	s := New(src, Options{})
	s.Notify(listed())
	s.Process()
	snap := decodeSnapshot(t, s.Snapshot([]string{ViewHelm}, nil))
	if len(snap.Views[ViewHelm].Rows) != 0 || snap.Cluster.Secrets != "off" {
		t.Fatalf("snapshot %+v", snap)
	}
}

func TestFullRecomputeRemovesVanishedNodes(t *testing.T) {
	src := fake.New("a", "b")
	s := New(src, Options{})
	s.Notify(listed())
	s.Process()
	src.Delete("nodes", "", "a")
	s.Notify(kube.Change{Views: map[string][]string{ViewNodes: {kube.AllRows}}})
	s.Process()
	snap := decodeSnapshot(t, s.Snapshot([]string{ViewNodes}, nil))
	if rows := snap.Views[ViewNodes].Rows; len(rows) != 1 || rowName(t, rows[0]) != "b" {
		t.Fatalf("rows %d", len(rows))
	}
}

func TestNoRowsBeforeSync(t *testing.T) {
	src := fake.New("a")
	src.SetInfo(func(i *kube.Info) { i.Synced = false })
	s := New(src, Options{})
	s.Notify(listed())
	s.Process()
	sub, start, _ := s.Subscribe([]string{ViewNodes, ViewPods}, nil)
	defer s.Unsubscribe(sub)
	snap := decodeSnapshot(t, start)
	if len(snap.Views[ViewNodes].Rows) != 0 || len(snap.Views[ViewPods].Rows) != 0 || snap.Cluster == nil || snap.Cluster.Synced {
		t.Fatalf("snapshot %+v", snap)
	}
	// Once listed, the rows arrive, for the lazy view too.
	src.SetInfo(func(i *kube.Info) { i.Synced = true })
	src.Put(pod("default", "p", "a"))
	s.Notify(listed())
	// Listed, and no row built yet: the console is not ready (/readyz).
	if s.Built() {
		t.Fatal("built before the first rows")
	}
	s.Process()
	if _, ok := s.Row(ViewNodes, "a"); !ok || !s.Built() {
		t.Fatalf("after the first rows: a node %v, built %v", ok, s.Built())
	}
	got := take(t, sub)
	if len(got.rows) != 2 || len(got.rows[0].Upserts) != 1 || len(got.rows[1].Upserts) != 1 {
		t.Fatalf("got %+v", got)
	}
}

func TestSlowSubscriberResyncs(t *testing.T) {
	src := fake.New("a")
	s := New(src, Options{})
	sub, _, _ := s.Subscribe([]string{ViewNodes}, nil)
	defer s.Unsubscribe(sub)
	for i := 0; i < maxPending+5; i++ {
		src.SetUsage("a", nodes.Usage{CPUMilli: int64(i + 1)})
		s.Notify(kube.Change{Views: map[string][]string{ViewNodes: {kube.AllRows}}})
		s.Process()
	}
	events, resync := sub.Take()
	if !resync || events != nil {
		t.Fatalf("resync %v with %d events", resync, len(events))
	}
	if events, resync = sub.Take(); resync || len(events) != 0 {
		t.Fatal("resync should clear after Take")
	}
}

// Rows wait for the refresh tick; the first rows and connection news do
// not.
func TestRowsWaitForTheRefresh(t *testing.T) {
	src := fake.New("a")
	s := New(src, Options{Refresh: 300 * time.Millisecond, Prompt: 10 * time.Millisecond})
	sub, _, _ := s.Subscribe([]string{ViewNodes}, nil)
	defer s.Unsubscribe(sub)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	// The first list goes out promptly.
	s.Notify(listed())
	waitWake(t, sub)
	if got := take(t, sub); len(got.rows) != 1 || len(got.rows[0].Upserts) != 1 {
		t.Fatalf("first rows: %+v", got)
	}
	views, subs, _ := s.Stats()
	if subs != 1 || len(views) != 5 {
		t.Fatalf("stats %+v %d", views, subs)
	}
	for _, v := range views {
		if v.Name == ViewNodes && (v.Version != 1 || v.Rows != 1 || v.Subscribers != 1) {
			t.Fatalf("nodes stats %+v", v)
		}
	}

	// A row change waits for the tick, which also polls the source.
	src.Update("nodes", "", "a", func(o runtime.Object) { o.(*corev1.Node).Spec.Unschedulable = true })
	changed := time.Now()
	s.Notify(kube.Change{Views: map[string][]string{ViewNodes: {"a"}}})
	var got taken
	for len(got.rows) == 0 {
		waitWake(t, sub)
		got = take(t, sub)
	}
	if since := time.Since(changed); since < 200*time.Millisecond {
		t.Fatalf("the row went out %v after the change, before the tick", since)
	}
	if len(got.rows[0].Upserts) != 1 {
		t.Fatalf("rows %+v", got.rows[0])
	}
	if src.Polls() == 0 {
		t.Fatal("the tick did not poll the source")
	}

	// Connection news goes out without waiting.
	src.SetInfo(func(i *kube.Info) { i.State = kube.StateDisconnected })
	changed = time.Now()
	s.Notify(kube.Change{Info: true})
	got = taken{}
	for len(got.meta) == 0 {
		waitWake(t, sub)
		got = take(t, sub)
	}
	if since := time.Since(changed); since > 150*time.Millisecond {
		t.Fatalf("connection news took %v", since)
	}
	if got.meta[0].Cluster == nil || got.meta[0].Cluster.State != kube.StateDisconnected {
		t.Fatalf("meta %+v", got.meta[0])
	}
}

func waitWake(t *testing.T, sub *Sub) {
	t.Helper()
	select {
	case <-sub.Wake():
	case <-time.After(3 * time.Second):
		t.Fatal("nothing was published")
	}
}

func TestRefreshEventsAndSettings(t *testing.T) {
	src := fake.New("a")
	now := time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)
	s := New(src, Options{Now: func() time.Time { return now }})
	s.SetSettings(10*time.Second, []byte(`{"refreshSeconds":10,"storage":"memory"}`))
	if s.RefreshInterval() != 10*time.Second {
		t.Fatalf("interval %v", s.RefreshInterval())
	}
	s.Notify(listed())
	s.Process()
	sub, start, _ := s.Subscribe([]string{ViewNodes, ViewPods}, nil)
	defer s.Unsubscribe(sub)
	snap := decodeSnapshot(t, start)
	if string(snap.Settings) != `{"refreshSeconds":10,"storage":"memory","showCosts":true}` || snap.RefreshedAt != nil || snap.Views[ViewNodes].Version != 1 {
		t.Fatalf("snapshot %+v", snap)
	}

	// A refresh with nothing to publish still tells browsers it happened,
	// with the versions of the views they show.
	s.Refresh(context.Background())
	got := take(t, sub)
	if len(got.refresh) != 1 || len(got.rows) != 0 || len(got.meta) != 0 {
		t.Fatalf("got %+v", got)
	}
	r := got.refresh[0]
	if !r.At.Equal(now) || len(r.Versions) != 2 || r.Versions[ViewNodes] != 1 || r.Versions[ViewPods] != 0 {
		t.Fatalf("refresh %+v", r)
	}
	if snap := decodeSnapshot(t, s.Snapshot([]string{ViewNodes}, nil)); snap.RefreshedAt == nil || !snap.RefreshedAt.Equal(now) {
		t.Fatalf("snapshot %+v", snap)
	}

	// New settings reach every browser.
	s.SetSettings(2*time.Second, []byte(`{"refreshSeconds":2,"storage":"memory"}`))
	got = take(t, sub)
	if len(got.meta) != 1 || string(got.meta[0].Settings) != `{"refreshSeconds":2,"storage":"memory","showCosts":true}` {
		t.Fatalf("got %+v", got)
	}
	// The same settings again publish nothing.
	s.SetSettings(2*time.Second, []byte(`{"refreshSeconds":2,"storage":"memory"}`))
	if got := take(t, sub); len(got.meta) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestRefreshPollsBeforeBuildingRows(t *testing.T) {
	src := fake.New("a")
	s := New(src, Options{})
	s.Notify(listed())
	s.Process()
	sub, _, _ := s.Subscribe([]string{ViewNodes}, nil)
	defer s.Unsubscribe(sub)
	// The poll brings a new usage reading, as metrics-server does, and the
	// same refresh publishes rows built from it.
	src.OnPoll = func() {
		src.SetUsage("a", nodes.Usage{CPUMilli: 250})
		s.Notify(kube.Change{Views: map[string][]string{ViewNodes: {kube.AllRows}}, Info: true})
	}
	s.Refresh(context.Background())
	got := take(t, sub)
	if len(got.rows) != 1 || len(got.rows[0].Upserts) != 1 {
		t.Fatalf("got %+v", got)
	}
	var row nodes.Row
	_ = json.Unmarshal(got.rows[0].Upserts[0], &row)
	if row.CPU.Used == nil || *row.CPU.Used != 250 {
		t.Fatalf("row %+v", row.CPU)
	}
}

func TestDelaysMeasureEventToPublication(t *testing.T) {
	src := fake.New("a")
	now := time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)
	s := New(src, Options{Now: func() time.Time { return now }})
	s.Notify(listed())
	now = now.Add(300 * time.Millisecond)
	s.Process()

	// A change that publishes nothing is not counted.
	s.Notify(kube.Change{Views: map[string][]string{ViewNodes: {"a"}}})
	now = now.Add(2 * time.Second)
	s.Process()

	d := s.Delays()
	if len(d.Counts) != len(DelayBuckets)+1 {
		t.Fatalf("counts %v", d.Counts)
	}
	// 0.3 s falls in the 0.5 s bucket and every larger one.
	want := []uint64{0, 0, 1, 1, 1, 1, 1, 1, 1}
	for i := range want {
		if d.Counts[i] != want[i] {
			t.Fatalf("counts %v, want %v", d.Counts, want)
		}
	}
	if d.Sum < 0.29 || d.Sum > 0.31 {
		t.Fatalf("sum %v", d.Sum)
	}
}

// onlyNamespaces is a filter for someone who may list everything in some
// namespaces and nothing cluster-wide. Filters are compared by identity,
// so it is used through a pointer.
type onlyNamespaces struct{ in map[string]bool }

func (f *onlyNamespaces) Allow(view, key string) bool {
	_, ns, cluster := Scope(view, key)
	if cluster {
		return false
	}
	return f.in[ns]
}
func (f *onlyNamespaces) AllowNamespace(ns string) bool { return f.in[ns] }
func (f *onlyNamespaces) AllowCluster(string) bool      { return false }
func (f *onlyNamespaces) AllowOther(_, ns string) bool  { return f.in[ns] }

// noReplicaSets is who may list all in their namespaces but ReplicaSets.
type noReplicaSets struct{ onlyNamespaces }

func (f *noReplicaSets) AllowOther(resource, ns string) bool {
	return resource != "replicasets" && f.in[ns]
}

func TestFilteredSubscribersSeeTheirNamespacesOnly(t *testing.T) {
	src := fake.New("a")
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "web"}})
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system"}})
	src.Put(pod("web", "shop", "a"))
	src.Put(pod("kube-system", "dns", "a"))
	s := New(src, Options{})
	s.Notify(listed())
	s.Process()

	f := &onlyNamespaces{in: map[string]bool{"web": true}}
	all, startAll, _ := s.Subscribe([]string{ViewNodes, ViewPods, ViewNamespaces}, nil)
	defer s.Unsubscribe(all)
	some, start, _ := s.Subscribe([]string{ViewNodes, ViewPods, ViewNamespaces}, f)
	defer s.Unsubscribe(some)

	// The snapshot: only web's pod and namespace, no nodes, and totals to match.
	full := decodeSnapshot(t, startAll)
	snap := decodeSnapshot(t, start)
	if len(full.Views[ViewPods].Rows) != 2 || len(full.Views[ViewNodes].Rows) != 1 || full.Counts[ViewPods] != 2 {
		t.Fatalf("unfiltered snapshot %+v", full)
	}
	if n := len(snap.Views[ViewPods].Rows); n != 1 || rowName(t, snap.Views[ViewPods].Rows[0]) != "shop" {
		t.Fatalf("filtered pods: %d %+v", n, snap.Views[ViewPods])
	}
	if len(snap.Views[ViewNodes].Rows) != 0 || len(snap.Views[ViewNamespaces].Rows) != 1 {
		t.Fatalf("filtered nodes/namespaces: %+v", snap.Views)
	}
	if snap.Counts[ViewPods] != 1 || snap.Counts[ViewNamespaces] != 1 || snap.Counts[ViewNodes] != 0 {
		t.Fatalf("filtered counts: %+v", snap.Counts)
	}
	// A change in kube-system reaches the unfiltered browser only; one in
	// web reaches both. Usage follows the rows.
	src.Put(pod("kube-system", "proxy", "a"))
	src.Put(pod("web", "cart", "a"))
	src.SetPodUsage(map[string]nodes.Usage{"web/cart": {CPUMilli: 5}, "kube-system/proxy": {CPUMilli: 7}})
	s.Notify(kube.Change{Views: map[string][]string{ViewPods: {"kube-system/proxy", "web/cart", kube.UsageOnly}, ViewNodes: {"a"}}, Totals: true})
	s.Process()
	gotAll, gotSome := take(t, all), take(t, some)
	var podsAll, podsSome *Rows
	for i := range gotAll.rows {
		if gotAll.rows[i].View == ViewPods {
			podsAll = &gotAll.rows[i]
		}
	}
	for i := range gotSome.rows {
		if gotSome.rows[i].View == ViewPods {
			podsSome = &gotSome.rows[i]
		}
		if gotSome.rows[i].View == ViewNodes {
			t.Fatalf("a node change reached a browser that may not list nodes: %+v", gotSome.rows[i])
		}
	}
	if podsAll == nil || len(podsAll.Upserts) != 2 || len(podsAll.Usage) != 2 {
		t.Fatalf("unfiltered change: %+v", podsAll)
	}
	if podsSome == nil || len(podsSome.Upserts) != 1 || rowName(t, podsSome.Upserts[0]) != "cart" || len(podsSome.Usage) != 1 || podsSome.Version != snap.Views[ViewPods].Version+1 {
		t.Fatalf("filtered change: %+v", podsSome)
	}
	for _, m := range gotSome.meta {
		if m.Counts != nil && (m.Counts[ViewPods] != 2 || m.Counts[ViewNodes] != 0) {
			t.Fatalf("filtered totals: %+v", m.Counts)
		}
	}
	for _, m := range gotAll.meta {
		if m.Counts != nil && m.Counts[ViewPods] != 4 {
			t.Fatalf("unfiltered totals: %+v", m.Counts)
		}
	}

	// A change only in a hidden namespace sends the filtered browser nothing.
	src.Put(pod("kube-system", "metrics", "a"))
	s.Notify(kube.Change{Views: map[string][]string{ViewPods: {"kube-system/metrics"}}})
	s.Process()
	if got := take(t, some); len(got.rows) != 0 {
		t.Fatalf("a hidden change reached the filtered browser: %+v", got.rows)
	}
	if got := take(t, all); len(got.rows) != 1 {
		t.Fatalf("the change did not reach the unfiltered browser: %+v", got.rows)
	}

	// Its going does not either: the key names the hidden pod (P3-02).
	src.Delete("pods", "kube-system", "metrics")
	s.Notify(kube.Change{Views: map[string][]string{ViewPods: {"kube-system/metrics"}}})
	s.Process()
	if got := take(t, some); len(got.rows) != 0 {
		t.Fatalf("a hidden removal reached the filtered browser: %+v", got.rows)
	}
	if got := take(t, all); len(got.rows) != 1 || len(got.rows[0].Removes) != 1 {
		t.Fatalf("the removal did not reach the unfiltered browser: %+v", got.rows)
	}

	// Resync asks for a snapshot instead of the pending events.
	some.Resync()
	if _, resync := some.Take(); !resync {
		t.Fatal("no resync")
	}
}

// Fleets saved in the console reach the browsers at once, not a refresh
// later (asked at the Phase 4 review).
func TestSavedFleetsGoOutAtOnce(t *testing.T) {
	src := fake.New("a")
	s := New(src, Options{Cluster: "local", Refresh: time.Hour, Prompt: 10 * time.Millisecond})
	sub, _, _ := s.Subscribe([]string{ViewFleets}, nil)
	defer s.Unsubscribe(sub)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	s.Notify(listed())
	waitWake(t, sub)
	take(t, sub)

	saved := time.Now()
	s.SetSettings(time.Hour, []byte(`{"fleets":{"local":[{"id":"workers","name":"Workers","color":0,"labels":["role=worker"],"taints":[]}]}}`))
	var rows []Rows
	for len(rows) == 0 {
		waitWake(t, sub)
		rows = take(t, sub).rows
	}
	if since := time.Since(saved); since > time.Second {
		t.Fatalf("the fleet went out %v after it was saved", since)
	}
	found := false
	for _, u := range rows[0].Upserts {
		found = found || strings.Contains(string(u), `"Workers"`)
	}
	if !found {
		t.Fatalf("rows %+v", rows[0])
	}
}

// countingSource counts the times a kind is listed.
type countingSource struct {
	*fake.Source
	reads map[string]int
}

func (s *countingSource) Objects(kind, namespace string) []runtime.Object {
	s.reads[kind+"/"+namespace]++
	return s.Source.Objects(kind, namespace)
}

// The rows of one pass over the policies share one reading of a namespace's
// budgets, so a pod's change does not cost the pods times the budgets.
func TestTheRowsOfAPassShareTheirReading(t *testing.T) {
	src := &countingSource{Source: fake.New("n1"), reads: map[string]int{}}
	one := intstr.FromInt32(1)
	for _, name := range []string{"a", "b", "c", "d"} {
		src.Put(&policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name}, Spec: policyv1.PodDisruptionBudgetSpec{MinAvailable: &one, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}}}})
		src.Put(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "pod-" + name, Labels: map[string]string{"app": name}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}})
	}
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop"}})
	s := New(src, Options{})
	s.Process()
	s.Snapshot([]string{ViewPolicies}, nil)
	if n := src.reads["poddisruptionbudgets/shop"]; n != 1 {
		t.Fatalf("a pass listed the budgets %d times", n)
	}
}

// someNodes is a filter for someone who may also list nodes.
type someNodes struct{ onlyNamespaces }

func (f *someNodes) AllowCluster(string) bool { return true }

// A browser's settings hold this cluster's fleets at most, in snapshots and
// in meta events alike, and node names only for someone who may list nodes.
func TestBrowsersGetTheSettingsTheyMaySee(t *testing.T) {
	src := fake.New("a")
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "web"}})
	s := New(src, Options{Cluster: "here"})
	s.Notify(listed())
	s.Process()
	raw := func(refresh int) []byte {
		return []byte(fmt.Sprintf(`{"refreshSeconds":%d,"storage":"memory",
			"fleets":{"here":[{"id":"mine","name":"Mine","color":0,"labels":[],"taints":[],"kind":"nodes","nodes":["node-name"],"deploy":"pool=mine"}],"other":[{"id":"elsewhere","name":"Elsewhere","color":0,"labels":[],"taints":[]}]},
			"acks":{"here":[{"key":"pod:web/acked","fp":"x","by":"someone@corp.example","at":"2026-10-30T10:00:00Z"}]},
			"sherlock":{"model":"m","dailyUSD":1,"monthlyUSD":2,"notes":"private notes"},"watson":{"twoPerson":true}}`, refresh))
	}
	s.SetSettings(time.Second, raw(1))

	never := []string{"elsewhere", "someone@corp.example", "private notes", "twoPerson", "dailyUSD"}
	for _, tc := range []struct {
		name string
		f    Filter
		want []string
		not  []string
	}{
		{"the console itself", nil, []string{"mine", "node-name"}, nil},
		{"someone who may list nodes", &someNodes{onlyNamespaces{in: map[string]bool{}}}, []string{"mine", "node-name"}, nil},
		{"someone with a namespace", &onlyNamespaces{in: map[string]bool{"web": true}}, []string{"pool=mine"}, []string{"node-name"}},
		{"someone with nothing here", &onlyNamespaces{in: map[string]bool{}}, []string{`"refreshSeconds"`}, []string{"mine", "node-name"}},
	} {
		sub, start, _ := s.Subscribe([]string{ViewPods}, tc.f)
		s.SetSettings(time.Second, raw(2))
		meta := take(t, sub).meta
		s.SetSettings(time.Second, raw(1))
		take(t, sub)
		s.Unsubscribe(sub)
		if len(meta) != 1 {
			t.Fatalf("%s: %d meta events", tc.name, len(meta))
		}
		for what, text := range map[string]string{"snapshot": string(decodeSnapshot(t, start).Settings), "meta event": string(meta[0].Settings)} {
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("%s: the %s lacks %s: %s", tc.name, what, w, text)
				}
			}
			for _, n := range append(append([]string{}, never...), tc.not...) {
				if strings.Contains(text, n) {
					t.Errorf("%s: the %s holds %s: %s", tc.name, what, n, text)
				}
			}
		}
	}
}

// The store acts on an acknowledgement or a fleet of its own cluster even
// though no browser receives the list.
func TestSettingsLeftOutOfBrowsersStillTakeEffect(t *testing.T) {
	s := New(fake.New("a"), Options{Cluster: "here"})
	s.SetSettings(time.Second, []byte(`{"refreshSeconds":1,"acks":{"here":[{"key":"pod:web/x","fp":"x","by":"b","at":"2026-10-30T10:00:00Z"}]}}`))
	if got := s.acks.Load(); got == nil || len(*got) != 1 {
		t.Fatalf("acknowledgements: %v", got)
	}
}

// Rows that stand for cluster-scoped objects do not name what lies in a
// namespace the person may not list; what they may list stays, as do counts.
func TestRowsNameNothingInHiddenNamespaces(t *testing.T) {
	f := &onlyNamespaces{in: map[string]bool{"web": true}}
	hidden := []string{"other-ns"}
	check := func(name, view string, row any, keep ...string) {
		t.Helper()
		b, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		out := string(Redact(view, b, f))
		for _, h := range hidden {
			if strings.Contains(out, h) {
				t.Errorf("%s names %s: %s", name, h, out)
			}
		}
		for _, k := range keep {
			if !strings.Contains(out, k) {
				t.Errorf("%s lost %s: %s", name, k, out)
			}
		}
		if out2 := Redact(view, b, nil); string(out2) != string(b) {
			t.Errorf("%s changed with no filter", name)
		}
	}
	check("a node's alert", ViewAlerts, views.AlertRow{Key: "node:n1", Kind: views.AlertNode, Name: "n1", Status: "Ready", Events: []views.AlertEntry{
		{Source: "event", Reason: "OOM", Message: "Killed pod other-ns/job-1", Pod: "other-ns/job-1"},
		{Source: "event", Reason: "Gone", Message: `pod "other-ns/job-2" was removed`},
		{Source: "event", Reason: "OOM", Message: "Killed pod web/shop", Pod: "web/shop"},
		{Source: "event", Reason: "Rebooted", Message: "The node rebooted"},
	}}, `"status":"Ready"`, "web/shop", "The node rebooted")
	check("a webhook", ViewPolicies, views.HookRow{Key: "hook:Validating/c/w", ServiceNamespace: "hooks", Reach: views.Reach{State: "ready", Ready: 1, Total: 1, Pods: []views.HookPod{{Name: "other-ns-pod", Ready: true}}}}, `"ready":1`, `"pods":[]`)
	check("a webhook of an allowed namespace", ViewPolicies, views.HookRow{Key: "hook:Validating/c/w", ServiceNamespace: "web", Reach: views.Reach{Pods: []views.HookPod{{Name: "web-pod"}}}}, "web-pod")
	check("a priority class", ViewPolicies, views.PriorityRow{Key: views.PolPriority + ":high", Name: "high", Pods: 3, Workloads: []string{"other-ns/job", "web/shop"}}, "web/shop", `"pods":3`)
	gaps := views.PolicyNSRow{Key: views.PolNamespace + ":web", Name: "web", NoProbes: &views.PodGap{Pods: 2, Workloads: []string{"Deployment/shop", "StatefulSet/db"}}}
	check("a namespace's gaps", ViewPolicies, gaps, "Deployment/shop", "StatefulSet/db")
	b, err := json.Marshal(gaps)
	if err != nil {
		t.Fatal(err)
	}
	if out := string(Redact(ViewPolicies, b, &noReplicaSets{*f})); strings.Contains(out, "Deployment/shop") || !strings.Contains(out, "StatefulSet/db") || !strings.Contains(out, `"pods":2`) {
		t.Errorf("who may not list ReplicaSets: %s", out)
	}
	for _, o := range []string{"replicasets", "jobs"} {
		if !slices.ContainsFunc(Others(ViewPolicies), func(x Other) bool { return x.Resource == o }) {
			t.Errorf("the policies' rights are not asked of %s", o)
		}
	}
	check("the network facts", ViewNetworks, views.NetFactsRow{Key: "facts:cluster", Policies: 2, PendingLBs: []string{"other-ns/lb", "web/lb"}, PolicyNS: []string{"other-ns", "web"}}, "web/lb", `"policies":2`)
}

// owner-55: a route names a sleeping node and its mark only to someone who
// may see nodes; for anyone else its verdict is the same.
func TestARouteNamesASleepingNodeOnlyToThoseWhoMaySeeNodes(t *testing.T) {
	src := fake.New("awake")
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "sleepy-node", Annotations: map[string]string{"nodepower/status": "asleep"}}}
	n.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.9.0.7"}}
	n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionUnknown}}
	src.Put(n)
	ing := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: "shop"}, Spec: networkingv1.IngressSpec{DefaultBackend: &networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: "shop"}}}}
	ing.Status.LoadBalancer.Ingress = []networkingv1.IngressLoadBalancerIngress{{IP: "10.9.0.7"}}
	src.Put(ing)
	s := New(src, Options{Cluster: "local"})
	s.Notify(listed())
	s.Process()
	verdicts := map[string]bool{}
	for name, c := range map[string]struct {
		f    Filter
		sees bool
	}{
		"the console itself":         {nil, true},
		"someone who may see nodes":  {&someNodes{onlyNamespaces{in: map[string]bool{"web": true}}}, true},
		"someone with the namespace": {&onlyNamespaces{in: map[string]bool{"web": true}}, false},
	} {
		sub, start, _ := s.Subscribe([]string{ViewNetworks}, c.f)
		s.Unsubscribe(sub)
		found := false
		for _, raw := range decodeSnapshot(t, start).Views[ViewNetworks].Rows {
			var r views.TraceRow
			if !strings.HasPrefix(string(raw), `{"key":"route:`) || json.Unmarshal(raw, &r) != nil {
				continue
			}
			found = true
			verdicts[r.Verdict+r.Tone] = true
			addr := r.Hops[0]
			if addr.Tone != "warn" || !strings.HasPrefix(addr.S, "1 address, 1 ") {
				t.Errorf("%s: the address: %+v", name, addr)
			}
			for _, mark := range []string{"sleepy-node", "nodepower", "asleep", "sleeping"} {
				if strings.Contains(string(raw), mark) != c.sees {
					t.Errorf("%s, %q: %s", name, mark, raw)
				}
			}
			if !c.sees && strings.Contains(string(raw), `"plain"`) {
				t.Errorf("%s gets both: %s", name, raw)
			}
		}
		if !found {
			t.Errorf("%s sees no route", name)
		}
	}
	if len(verdicts) != 1 {
		t.Errorf("the verdicts differ: %v", verdicts)
	}
	// A row with no such step is not decoded, and one that cannot be is
	// not sent.
	f := &onlyNamespaces{in: map[string]bool{"web": true}}
	for row, want := range map[string]string{`{"key":"route:a",  "t":1}`: `{"key":"route:a",  "t":1}`, `{"key":"route:a","hops":[{"plain":{]}`: ""} {
		if got := string(Redact(ViewNetworks, []byte(row), f)); got != want {
			t.Errorf("%s became %s", row, got)
		}
	}
}

// A write made through the console goes out as soon as the watch reports
// it, not a refresh later; a change after the window waits for the tick.
func TestAWriteMadeHereGoesOutAtOnce(t *testing.T) {
	src := fake.New("a")
	s := New(src, Options{Cluster: "local", Refresh: time.Hour, Prompt: 10 * time.Millisecond})
	sub, _, _ := s.Subscribe([]string{ViewNodes}, nil)
	defer s.Unsubscribe(sub)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	s.Notify(listed())
	waitWake(t, sub)
	take(t, sub)

	s.ExpectWrite()
	made := time.Now()
	src.Put(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "made-here"}})
	s.Notify(kube.Change{Views: map[string][]string{ViewNodes: {"made-here"}}})
	var rows []Rows
	for len(rows) == 0 {
		waitWake(t, sub)
		rows = take(t, sub).rows
	}
	if since := time.Since(made); since > time.Second {
		t.Fatalf("the new row went out %v after the write", since)
	}
	if len(rows[0].Upserts) == 0 || !strings.Contains(string(rows[0].Upserts[0]), "made-here") {
		t.Fatalf("rows %+v", rows[0])
	}
}

// rightsTo is a filter for someone who may list in web what it names.
type rightsTo struct{ kinds map[string]bool }

func (f *rightsTo) Allow(view, key string) bool {
	resource, ns, cluster := Scope(view, key)
	return !cluster && ns == "web" && f.kinds[resource]
}
func (f *rightsTo) AllowNamespace(string) bool          { return f.kinds["pods"] }
func (f *rightsTo) AllowCluster(string) bool            { return false }
func (f *rightsTo) AllowOther(resource, ns string) bool { return ns == "web" && f.kinds[resource] }

// owner-47: the space used of a claim changes only while a pod mounts it,
// so to someone who may not list pods it is not sent, and nothing is when
// only that changed. Their versions follow on, so there is no gap.
func TestAChangeOfWhatIsHiddenNamesNoRow(t *testing.T) {
	src := fake.New("a")
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "web"}})
	user := pod("web", "db-0", "a")
	user.Status.Phase = corev1.PodRunning
	user.Spec.Volumes = []corev1.Volume{{Name: "d", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data"}}}}
	src.Put(user)
	claim := func(class string) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: "data"}, Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &class}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
	}
	src.Put(claim("one"))
	used := func(n int64) {
		src.SetVolumeStats("web", "data", kube.VolumeStats{UsedBytes: n, CapacityBytes: 100})
	}
	used(10)
	s := New(src, Options{})
	s.Notify(listed())
	s.Process()
	const view = "ns:web"
	whole, startWhole, _ := s.Subscribe([]string{view}, &rightsTo{map[string]bool{"persistentvolumeclaims": true, "pods": true}})
	defer s.Unsubscribe(whole)
	cut, startCut, _ := s.Subscribe([]string{view}, &rightsTo{map[string]bool{"persistentvolumeclaims": true}})
	defer s.Unsubscribe(cut)
	if !strings.Contains(string(startWhole), `"usage":{"used":10`) || strings.Contains(string(startCut), `"used"`) || strings.Contains(string(startCut), "db-0") {
		t.Fatalf("snapshots:\n%s\n%s", startWhole, startCut)
	}
	change := func() (w, c []Rows) {
		ch := kube.Change{}
		ch.Mark(view, kube.AllRows)
		s.Notify(ch)
		s.Process()
		return take(t, whole).rows, take(t, cut).rows
	}
	used(20)
	w, c := change()
	if len(w) != 1 || len(w[0].Upserts) != 1 {
		t.Fatalf("with the right: %+v", w)
	}
	if len(c) != 0 {
		t.Fatalf("without it: %+v", c)
	}
	// What they may see still comes, with the next version.
	src.Put(claim("two"))
	used(30)
	w, c = change()
	if len(c) != 1 || len(c[0].Upserts) != 1 || c[0].Version != decodeSnapshot(t, startCut).Views[view].Version+1 || len(w) != 1 || !strings.Contains(string(c[0].Upserts[0]), `"class":"two"`) || strings.Contains(string(c[0].Upserts[0]), `"used"`) {
		t.Fatalf("a change they may see: %+v", c)
	}
}
