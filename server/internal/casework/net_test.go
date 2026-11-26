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

