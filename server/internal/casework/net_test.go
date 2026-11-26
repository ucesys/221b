package casework

import (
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
