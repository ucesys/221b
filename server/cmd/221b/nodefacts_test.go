package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/options"
)

// aNode is a node of a test, Ready or not.
func aNode(ready corev1.ConditionStatus, change func(*corev1.Node)) *corev1.Node {
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{}}}
	n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionFalse}, {Type: corev1.NodeReady, Status: ready}}
	if change != nil {
		change(n)
	}
	return n
}

// The job Node facts asks the paired nodes that are there (owner-44): not
// one asleep, shut down, not ready or gone, nor one Automation may not
// reach. A cordoned node, and a host outside Kubernetes, are asked. What
// no mark says is not guessed: a node whose power annotation says off is
// not ready, or is asked when it is Ready (owner-51). While a cluster is
// not connected only its hosts are asked, as a node's state is not known.
func TestNodeFactsLeavesTheNodesThatAreAway(t *testing.T) {
	nodes := map[string]*corev1.Node{
		"up":       aNode(corev1.ConditionTrue, nil),
		"cordoned": aNode(corev1.ConditionTrue, func(n *corev1.Node) { n.Spec.Unschedulable = true }),
		"awake":    aNode(corev1.ConditionTrue, func(n *corev1.Node) { n.Annotations["nodepower/status"] = "awake" }),
		"asleep":   aNode(corev1.ConditionUnknown, func(n *corev1.Node) { n.Annotations["nodepower/status"] = "asleep" }),
		"off":      aNode(corev1.ConditionFalse, func(n *corev1.Node) { n.Annotations["nodepower/status"] = "off" }),
		"off-up":   aNode(corev1.ConditionTrue, func(n *corev1.Node) { n.Annotations["nodepower/status"] = "powered-off" }),
		"shutdown": aNode(corev1.ConditionUnknown, func(n *corev1.Node) {
			n.Spec.Taints = []corev1.Taint{{Key: "node.cloudprovider.kubernetes.io/shutdown", Effect: corev1.TaintEffectNoSchedule}}
		}),
		"unknown": aNode(corev1.ConditionUnknown, nil),
		"down":    aNode(corev1.ConditionFalse, nil),
		"new":     {},
	}
	var reach []nodessh.Reach
	for _, n := range []string{"up", "cordoned", "awake", "asleep", "off", "off-up", "shutdown", "unknown", "down", "new", "gone"} {
		reach = append(reach, nodessh.Reach{Name: n})
	}
	reach = append(reach, nodessh.Reach{Name: "again", Why: "paired with another authority: pair it again"}, nodessh.Reach{Name: "box", Host: true}, nodessh.Reach{Name: "cut", Host: true, Why: "its host key changed"})
	cluster, there := factsCluster{Listed: true, Node: func(n string) *corev1.Node { return nodes[n] }}, true
	var fail error
	src := factsSource{reach: func(context.Context, string) ([]nodessh.Reach, error) { return reach, fail },
		cluster: func(string) (factsCluster, bool) { return cluster, there }}
	targets := func() map[string]string {
		t.Helper()
		list, err := src.targets(context.Background(), "local")
		if err != nil || len(list) != len(reach) {
			t.Fatalf("%v %v", list, err)
		}
		m := map[string]string{}
		for _, x := range list {
			m[x.Name] = x.Skip
		}
		return m
	}
	want := map[string]string{
		"up": "", "cordoned": "", "awake": "", "box": "", "off-up": "",
		"asleep": "asleep (nodepower/status: asleep)", "off": "not ready",
		"shutdown": "shut down (taint node.cloudprovider.kubernetes.io/shutdown)",
		"unknown":  "not ready", "down": "not ready", "new": "not ready", "gone": "no longer a node of its cluster",
		"again": "paired with another authority: pair it again", "cut": "its host key changed",
	}
	if got := targets(); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	cluster = factsCluster{}
	for n, why := range targets() {
		if (why == "") != (n == "box") {
			t.Errorf("while the cluster is not connected, %s: %q", n, why)
		}
	}
	fail = errors.New("the database is away")
	if _, err := src.targets(context.Background(), "local"); err == nil || !strings.Contains(err.Error(), "the database is away") {
		t.Errorf("pairings that cannot be read: %v", err)
	}
	there = false
	if list, err := src.targets(context.Background(), "local"); err == nil {
		t.Errorf("a connection that is gone: %v", list)
	}
}

// How many nodes' facts are read at once is the option as it stands at
// each reading, and the last one read while the database is away
// (owner-51).
func TestTheFactsOptionIsReadAtEachReading(t *testing.T) {
	ctx := context.Background()
	d := dbtest.Open(t)
	w := &wiring{log: slog.New(slog.DiscardHandler), database: d}
	parallel := w.factsParallel(ctx)
	if n := parallel(); n != 20 {
		t.Errorf("by default: %d", n)
	}
	set := func(v string, version int) error {
		return w.options().Save(ctx, options.Author{Name: "Sam", SuperAdmin: true}, options.Edit{Set: automation.FactsParallelOption,
			Values: map[string]json.RawMessage{automation.FactsParallelOption: json.RawMessage(v)}, Versions: map[string]int{automation.FactsParallelOption: version}})
	}
	for _, bad := range []string{"0", "101", `"20"`} {
		if err := set(bad, 0); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
	for i, v := range []string{"1", "100", "45"} {
		if err := set(v, i); err != nil {
			t.Fatal(err)
		}
		if n := parallel(); fmt.Sprint(n) != v {
			t.Errorf("set to %s: %d", v, n)
		}
	}
	gone, cancel := context.WithCancel(ctx)
	away := w.factsParallel(gone)
	if n := away(); n != 45 {
		t.Errorf("read: %d", n)
	}
	cancel()
	if n := away(); n != 45 {
		t.Errorf("while it cannot be read: %d", n)
	}
}

// The documents' facts of a node name when they were read, also after a
// read that failed; a node never read has none to name (owner-44).
func TestFactLinesAreOfFactsRead(t *testing.T) {
	if got := factLines(automation.NodeFacts{Facts: map[string]string{"os.id": "debian", "os.arch": "x86_64"}, Error: "refused"}); got != "- os.arch: x86_64\n- os.id: debian\n" {
		t.Errorf("%q", got)
	}
}
