package live

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/fleets"
	"github.com/ucesys/221b/server/internal/kube"
)

// podsAsked counts how often a node's pods are read.
type podsAsked struct {
	*fake.Source
	n int
}

func (s *podsAsked) PodsOn(node string) []*corev1.Pod {
	s.n++
	return s.Source.PodsOn(node)
}

// A pod that changes is one node's, though the fleets are built again:
// the other nodes' pods are not read for it (check-29). The fleets say
// what they would if every node were worked out.
func TestAPodThatChangesReadsItsOwnNodesPodsAlone(t *testing.T) {
	var names []string
	for i := range 50 {
		names = append(names, fmt.Sprintf("n%02d", i))
	}
	src := &podsAsked{Source: fake.New(names...)}
	src.Update("nodes", "", "n01", func(o runtime.Object) { o.(*corev1.Node).Labels = map[string]string{"pool": "a"} })
	s := New(src, Options{Cluster: "local"})
	s.SetSettings(0, []byte(`{"fleets":{"local":[{"id":"a","name":"A","color":0,"labels":["pool=a"],"taints":[]}]}}`))
	sub, _, err := s.Subscribe([]string{ViewFleets, ViewNodes}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Unsubscribe(sub)
	ch := listed()
	ch.Mark(ViewFleets, kube.AllRows)
	s.Notify(ch)
	s.Process()

	changed := func(node string) {
		t.Helper()
		src.n = 0
		s.Notify(kube.Change{Views: map[string][]string{ViewNodes: {node}, ViewFleets: {kube.AllRows}}})
		s.Process()
		if src.n > 2 {
			t.Errorf("a change on %s read the pods of %d nodes", node, src.n)
		}
		want := map[string]any{}
		for _, r := range fleets.Build(*s.fleets.Load(), freshMembers(src)) {
			want[r.Key] = r
		}
		rows := decodeSnapshot(t, s.Snapshot([]string{ViewFleets}, nil)).Views[ViewFleets].Rows
		if len(rows) != len(want) || len(rows) == 0 {
			t.Fatalf("%d fleets, want %d", len(rows), len(want))
		}
		for _, row := range rows {
			var k struct{ Key string }
			if err := json.Unmarshal(row, &k); err != nil {
				t.Fatal(err)
			}
			if b, _ := json.Marshal(want[k.Key]); string(b) != string(row) {
				t.Errorf("after a change on %s, %s is\n%s\nwant\n%s", node, k.Key, row, b)
			}
		}
	}
	p := pod("web", "shop", "n01")
	p.Spec.Containers[0].Resources.Requests = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m")}
	src.Put(p)
	changed("n01")
	// The node's own object: its labels, so its fleet, and its mark.
	n2 := src.Node("n02").DeepCopy()
	n2.Labels, n2.Spec.Unschedulable = map[string]string{"pool": "a"}, true
	src.Put(n2)
	changed("n02")
	src.Delete("pods", "web", "shop")
	changed("n01")
	src.Delete("nodes", "", "n02")
	changed("n02")
	if _, kept := s.members["n02"]; kept {
		t.Error("a node that is gone is still kept")
	}
	// One that came back is another node.
	back := n2.DeepCopy()
	back.Labels = nil
	src.Put(back)
	changed("n02")
}

// What changes with time alone marks nothing: the fleets change with the
// node's row, when every row is built again, and not one recompute later
// (check-29).
func TestTheFleetsChangeWithTheirNodesRows(t *testing.T) {
	src := fake.New("n1")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s := New(src, Options{Now: func() time.Time { return now }, Recompute: 30 * time.Second})
	s.Notify(listed())
	s.Process()
	// The fleets are built later than the nodes, so they are due later.
	now = now.Add(20 * time.Second)
	sub, _, err := s.Subscribe([]string{ViewFleets, ViewNodes}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Unsubscribe(sub)
	s.Process()
	take(t, sub)
	src.Put(pod("web", "shop", "n1")) // unmarked, as a change of the time is
	now = now.Add(11 * time.Second)
	s.Process()
	var changed []string
	for _, r := range take(t, sub).rows {
		changed = append(changed, r.View)
	}
	if strings.Join(changed, " ") != "nodes fleets" {
		t.Errorf("changed: %v", changed)
	}
	// With nothing new, neither is sent again.
	now = now.Add(31 * time.Second)
	s.Process()
	if got := take(t, sub).rows; len(got) != 0 {
		t.Errorf("sent again: %+v", got)
	}
}

// freshMembers works every node out, as the fleets did before.
func freshMembers(src Source) []fleets.Node {
	fresh := New(src, Options{})
	fresh.Notify(listed())
	fresh.Process()
	var out []fleets.Node
	for _, name := range src.Keys("nodes") {
		out = append(out, fresh.members[name].fleet)
	}
	return out
}
