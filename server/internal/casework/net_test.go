package casework

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
)

// crashing is a pod's crashloop on a node that is Ready.
func crashing(name, node string) jobs.Alert {
	return jobs.Alert{Cluster: "prod", Key: "pod:shop/" + name, Kind: "pod", Severity: jobs.SeverityError, Name: name, Namespace: "shop", Status: "CrashLoopBackOff",
		Message: "back-off restarting failed container", Node: node, Fingerprint: "failed|CrashLoopBackOff"}
}

// openAbout are the open cases about an object, or with a correlation key.
func (w *world) openAbout(t *testing.T, object, key string) []issues.Line {
	t.Helper()
	var out []issues.Line
	for _, l := range w.openLines(t) {
		if (object != "" && l.Object == object) || (key != "" && l.CorrelationKey == key) {
			out = append(out, l)
		}
	}
	return out
}

// A node's case stops taking its pods' alerts once the node is back
// (casework#3): two days after n2 recovered, its case still open for its
// RCA, a crashloop on n2 opens its own case.
func TestANodeCaseTakesNoPodAlertOnceTheNodeIsBack(t *testing.T) {
	w := setup(t)
	list := []jobs.Alert{nodeUnknown("n2"), podUnknown("shop", "app-1", "n2")}
	w.watch(&list, 16)
	nodeCases := w.openAbout(t, "Node/n2", "")
	if len(nodeCases) != 1 {
		t.Fatalf("the node's case %+v", w.openLines(t))
	}
	list = nil
	w.watch(&list, 1)
	w.now = w.now.Add(48 * time.Hour)
	list = []jobs.Alert{crashing("web-9", "n2")}
	w.watch(&list, 16)
	if own := w.openAbout(t, "shop/Pod/web-9", ""); len(own) != 1 {
		t.Fatalf("the crashloop has no case of its own: %+v", w.openLines(t))
	}
	if got := signalKeys(w.get(t, caseID(nodeCases[0].Number))); len(got) != 1 {
		t.Errorf("the node's case took %v", got)
	}
}


// A node alert a diagnosis concluded on (CF-82: put to sleep by its power
// manager, acknowledged by the job) opens no P0 node case through one of
// its pods (casework#5): the pod keeps its own case, as before CF-117.
func TestAConcludedNodeAlertOpensNoNodeCaseThroughItsPods(t *testing.T) {
	w := setup(t)
	node := nodeUnknown("r620-worker")
	node.JobAck = true
	list := []jobs.Alert{node, podUnknown("kube-system", "canal-x", "r620-worker")}
	w.watch(&list, 16)
	if got := w.openAbout(t, "Node/r620-worker", "node:prod/r620-worker"); len(got) != 0 {
		t.Fatalf("a case for the concluded node: %+v", got)
	}
	if own := w.openAbout(t, "kube-system/Pod/canal-x", ""); len(own) != 1 {
		t.Fatalf("the pod's own case: %+v", w.openLines(t))
	}
}

// A pod's alert a diagnosis concluded on is not attached to its node's
// case when the case opens (casework#5).
func TestAConcludedPodIsNotAttachedToItsNodesCase(t *testing.T) {
	w := setup(t)
	done := podUnknown("shop", "app-2", "r620-worker")
	done.JobAck = true
	list := []jobs.Alert{nodeUnknown("r620-worker"), podUnknown("shop", "app-1", "r620-worker"), done}
	w.watch(&list, 16)
	open := w.openLines(t)
	if len(open) != 1 {
		t.Fatalf("open %+v", open)
	}
	if got := signalKeys(w.get(t, caseID(open[0].Number))); len(got) != 1 || got[0] != "pod:shop/app-1" {
		t.Errorf("attached %v", got)
	}
}

// A short NotReady blip opens no node case and takes no pod's alert
// (casework#6): web-1 has crashlooped on n1 since 10:00; n1 is NotReady at
// 10:15 only. web-1 opens its own case once n1 is Ready again, and no
// case says n1's alert was critical for 15 minutes.
func TestANotReadyBlipOpensNoNodeCase(t *testing.T) {
	w := setup(t)
	list := []jobs.Alert{crashing("web-1", "n1")}
	w.watch(&list, 15)
	if open := w.openLines(t); len(open) != 0 {
		t.Fatalf("too soon: %+v", open)
	}
	blip := nodeUnknown("n1")
	blip.Status = "NotReady"
	list = []jobs.Alert{crashing("web-1", "n1"), blip}
	w.watch(&list, 1)
	list = []jobs.Alert{crashing("web-1", "n1")}
	w.watch(&list, 2)
	if got := w.openAbout(t, "Node/n1", "node:prod/n1"); len(got) != 0 {
		t.Fatalf("a node case for a blip: %+v", got)
	}
	if own := w.openAbout(t, "shop/Pod/web-1", ""); len(own) != 1 {
		t.Fatalf("the crashloop's own case: %+v", w.openLines(t))
	}
}

// Pods that go Unknown before their node's alert is due wait for it, and
// join the one node case (CF-117).
func TestPodsBeforeTheirNodeWaitForItsCase(t *testing.T) {
	w := setup(t)
	pods := sixPods("r620-worker")
	list := append([]jobs.Alert(nil), pods...)
	w.watch(&list, 2)
	list = append(list, nodeUnknown("r620-worker"))
	w.watch(&list, 20)
	open := w.openLines(t)
	if len(open) != 1 || open[0].CorrelationKey != "node:prod/r620-worker" {
		t.Fatalf("open %+v", open)
	}
	if got := signalKeys(w.get(t, caseID(open[0].Number))); len(got) != 6 {
		t.Errorf("attached %v", got)
	}
}

// The safety net does not open a second node case for one occurrence
// (casework#4): a person closed the node's case while the node stays
// down; a later pod's alert on it opens its own case, and the pods
// already handled are not attached again.
func TestAClosedNodeCaseIsNotOpenedAgainForTheSameOccurrence(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	list := append([]jobs.Alert{nodeUnknown("r620-worker")}, sixPods("r620-worker")...)
	w.watch(&list, 16)
	open := w.openLines(t)
	if len(open) != 1 {
		t.Fatalf("open %+v", open)
	}
	if _, err := w.svc.Close(ctx, caseID(open[0].Number), CloseInput{Outcome: issues.OutcomeNoAction, Explanation: "Known maintenance."}, olivia); err != nil {
		t.Fatal(err)
	}
	list = append(list, podUnknown("shop", "app-7", "r620-worker"))
	w.watch(&list, 20)
	if got := w.openAbout(t, "Node/r620-worker", "node:prod/r620-worker"); len(got) != 0 {
		t.Fatalf("a second node case for one occurrence: %+v", got)
	}
	if own := w.openAbout(t, "shop/Pod/app-7", ""); len(own) != 1 {
		t.Errorf("the later pod's case: %+v", w.openLines(t))
	}
}

// A node's case merged into another (CF-119) still takes its node's pods'
// alerts (casework#4, issues#2): the target takes the node's correlation
// key when it has none, and covers the node's alert, so the next pod's
// alert on the node attaches there instead of opening a second P0 case.
func TestAMergedNodeCaseStillTakesItsPods(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	list := append([]jobs.Alert{nodeUnknown("worker-3")}, sixPods("worker-3")...)
	w.watch(&list, 16)
	open := w.openLines(t)
	if len(open) != 1 {
		t.Fatalf("open %+v", open)
	}
	incident, err := w.svc.Create(ctx, NewCase{Title: "Shop outage", Cluster: "prod"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Merge(ctx, caseID(open[0].Number), MergeInput{Into: incident.ID}, olivia); err != nil {
		t.Fatal(err)
	}
	if v := w.get(t, incident.ID); v.CorrelationKey != "node:prod/worker-3" || v.SignalCount != 7 {
		t.Fatalf("the target %+v key %q, %d alerts", v.Brief, v.CorrelationKey, v.SignalCount)
	}
	list = append(list, podUnknown("shop", "app-7", "worker-3"))
	w.watch(&list, 20)
	if open := w.openLines(t); len(open) != 1 || open[0].Number != incident.Number {
		t.Fatalf("a second case for the node: %+v", open)
	}
	if got := signalKeys(w.get(t, incident.ID)); len(got) != 8 || got[7] != "pod:shop/app-7" {
		t.Errorf("the target's alerts %v", got)
	}
	// A target with a key of its own keeps it, and still covers the node.
	w2 := setup(t)
	list2 := append([]jobs.Alert{nodeUnknown("worker-3"), nodeUnknown("worker-4")}, append(sixPods("worker-3"), podUnknown("shop", "x", "worker-4"))...)
	w2.watch(&list2, 16)
	cases := w2.openLines(t)
	if len(cases) != 2 {
		t.Fatalf("two nodes %+v", cases)
	}
	if _, err := w2.svc.Merge(ctx, caseID(cases[0].Number), MergeInput{Into: caseID(cases[1].Number)}, olivia); err != nil {
		t.Fatal(err)
	}
	list2 = append(list2, podUnknown("shop", "app-7", "worker-3"))
	w2.watch(&list2, 20)
	if open := w2.openLines(t); len(open) != 1 {
		t.Fatalf("after merging one node's case into another's: %+v", open)
	}
	if v := w2.get(t, caseID(cases[1].Number)); v.CorrelationKey != cases[1].CorrelationKey || !slices.Contains(signalKeys(v), "pod:shop/app-7") {
		t.Errorf("the target %q %v", v.CorrelationKey, signalKeys(v))
	}
}
