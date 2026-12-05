package alerthistory

import (
	"testing"

	"github.com/ucesys/221b/server/internal/views"
)

// A row of the Alerts tab is an alert of the history while it is one: a
// recovered pod, node or claim is not, and neither is a kind the history
// does not keep.
func TestARowIsAnAlertWhileItIsOne(t *testing.T) {
	rows := []struct {
		row  views.AlertRow
		want bool
		kind string
	}{
		{views.AlertRow{Kind: views.AlertPod, Namespace: "web", Name: "api-0", UID: "u1", Severity: views.SevFailed, Status: "CrashLoopBackOff", Waiting: "CrashLoopBackOff", WaitingMessage: "back-off 5m0s"}, true, "Pod"},
		{views.AlertRow{Kind: views.AlertPod, Namespace: "web", Name: "api-1", Severity: views.SevPending, Status: "Pending"}, true, "Pod"},
		{views.AlertRow{Kind: views.AlertNode, Name: "w-1", Severity: views.SevError, Problems: []views.AlertProblem{{Title: "Not ready", Summary: "The kubelet stopped posting node status."}}}, true, "Node"},
		{views.AlertRow{Kind: views.AlertPVC, Namespace: "web", Name: "data", Severity: views.SevError, Status: "Lost"}, true, "PersistentVolumeClaim"},
		{views.AlertRow{Kind: views.AlertPod, Namespace: "web", Name: "api-2", Severity: views.SevRecovered}, false, ""},
		{views.AlertRow{Kind: "service", Namespace: "web", Name: "api", Severity: views.SevError}, false, ""},
	}
	for _, r := range rows {
		a, ok := FromRow("c1", r.row)
		if ok != r.want {
			t.Errorf("%s: an alert %v, want %v", r.row.Key, ok, r.want)
			continue
		}
		if !ok {
			continue
		}
		if a.Cluster != "c1" || a.Kind != r.row.Kind || a.ObjectKind != r.kind || a.Namespace != r.row.Namespace || a.Name != r.row.Name || a.UID != r.row.UID || a.Severity != r.row.Severity || a.Reason == "" {
			t.Errorf("%+v from %+v", a, r.row)
		}
	}
	a, _ := FromRow("c1", rows[0].row)
	if a.Reason != "CrashLoopBackOff" || a.Message != "back-off 5m0s" || a.Key() != "pod:web/api-0" {
		t.Errorf("what it says: %+v", a)
	}
	if a, _ := FromRow("c1", rows[3].row); a.Reason != "Lost" {
		t.Errorf("an alert that says nothing else says its status: %+v", a)
	}
}
