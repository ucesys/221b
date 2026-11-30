package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/nodessh"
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
// one asleep, powered off, not ready or gone, nor one Automation may not
// reach. A cordoned node, and a host outside Kubernetes, are asked. On a
// read-only connection, as Automation's runs, none is; and while a cluster
// is not connected only its hosts are, as a node's state is not known.
func TestNodeFactsLeavesTheNodesThatAreAway(t *testing.T) {
	nodes := map[string]*corev1.Node{
		"up":       aNode(corev1.ConditionTrue, nil),
		"cordoned": aNode(corev1.ConditionTrue, func(n *corev1.Node) { n.Spec.Unschedulable = true }),
		"awake":    aNode(corev1.ConditionTrue, func(n *corev1.Node) { n.Annotations[powerAnnotation] = "awake" }),
		"asleep":   aNode(corev1.ConditionUnknown, func(n *corev1.Node) { n.Annotations[powerAnnotation] = "asleep" }),
		"off":      aNode(corev1.ConditionFalse, func(n *corev1.Node) { n.Annotations[powerAnnotation] = "off" }),
		"shutdown": aNode(corev1.ConditionUnknown, func(n *corev1.Node) {
			n.Spec.Taints = []corev1.Taint{{Key: "node.cloudprovider.kubernetes.io/shutdown", Effect: corev1.TaintEffectNoSchedule}}
		}),
		"unknown": aNode(corev1.ConditionUnknown, nil),
		"down":    aNode(corev1.ConditionFalse, nil),
		"new":     {},
	}
	var reach []nodessh.Reach
	for _, n := range []string{"up", "cordoned", "awake", "asleep", "off", "shutdown", "unknown", "down", "new", "gone"} {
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
		"up": "", "cordoned": "", "awake": "", "box": "",
		"asleep": "asleep (nodepower/status: asleep)", "off": "powered off (nodepower/status: off)",
		"shutdown": "powered off (taint node.cloudprovider.kubernetes.io/shutdown)",
		"unknown":  "not ready", "down": "not ready", "new": "not ready", "gone": "no longer a node of its cluster",
		"again": "paired with another authority: pair it again", "cut": "its host key changed",
	}
	if got := targets(); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	cluster.ReadOnly = true
	for n, why := range targets() {
		if why == "" || want[n] == "" && !strings.Contains(why, "read-only") {
			t.Errorf("on a read-only connection, %s: %q", n, why)
		}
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

// The documents' facts of a node name when they were read, also after a
// read that failed; a node never read has none to name (owner-44).
func TestFactLinesAreOfFactsRead(t *testing.T) {
	if got := factLines(automation.NodeFacts{Facts: map[string]string{"os.id": "debian", "os.arch": "x86_64"}, Error: "refused"}); got != "- os.arch: x86_64\n- os.id: debian\n" {
		t.Errorf("%q", got)
	}
}
