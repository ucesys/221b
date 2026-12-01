package api

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
)

// An Administration or AIOps page opens its stream with no rows: the count
// of the alerts the person may see where it shows one, which asks
// Kubernetes what the alerts would, and no more than the rest of the
// stream where it shows none (check-29).
func TestAStreamCanCarryTheAlertsCountAndNoRows(t *testing.T) {
	deny := map[string]bool{"pods/kube-system": true, "persistentvolumeclaims/kube-system": true}
	open := func(query string) (snap map[string]json.RawMessage, asked int64) {
		t.Helper()
		srv, viewer, _, _, src, st := multiSetupWith(t, "viewer@corp.example", deny)
		for _, ns := range []string{"web", "kube-system"} {
			src.Put(&corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{Name: "lost", Namespace: ns, UID: "uid-lost"},
				Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost},
			})
			p := samplePod(ns, "loops", "n1")
			p.Status.ContainerStatuses[0] = corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}
			src.Put(p)
		}
		st.Notify(kube.Change{Views: map[string][]string{live.ViewAlerts: {kube.AllRows}}})
		st.Process()
		before := src.asked.Load()
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/events"+query, nil)
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := viewer.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		ev, data := readEvent(t, bufio.NewReader(resp.Body))
		if ev != "snapshot" || strings.Contains(data, `"rows":[{`) != (query == "" || strings.Contains(query, "views=alerts")) {
			t.Fatalf("%s: %s %.300s", query, ev, data)
		}
		if err := json.Unmarshal([]byte(data), &snap); err != nil {
			t.Fatal(err)
		}
		return snap, src.asked.Load() - before
	}

	none, askedNone := open("?views=")
	if string(none["views"]) != "{}" || none["alerts"] != nil || len(none["cluster"]) == 0 || len(none["settings"]) == 0 {
		t.Errorf("a stream of no rows: %v", none)
	}
	counted, askedCount := open("?views=&count=alerts")
	if string(counted["views"]) != "{}" || counted["alerts"] == nil {
		t.Fatalf("a stream with the count: %v", counted)
	}
	rows, askedRows := open("?views=alerts")
	var view map[string]struct {
		Rows []struct{ Key, Severity string } `json:"rows"`
	}
	if err := json.Unmarshal(rows["views"], &view); err != nil {
		t.Fatal(err)
	}
	want, claims := 0, 0
	for _, r := range view[live.ViewAlerts].Rows {
		if strings.Contains(r.Key, "kube-system") {
			t.Errorf("a hidden alert: %s", r.Key)
		}
		if strings.HasPrefix(r.Key, "pvc:") {
			claims++
		}
		if r.Severity != "recovered" {
			want++
		}
	}
	var got live.AlertCount
	if err := json.Unmarshal(counted["alerts"], &got); err != nil {
		t.Fatal(err)
	}
	if claims != 1 || got != (live.AlertCount{Count: want, Failing: true}) {
		t.Errorf("counted %+v of %d alerts, %d a claim's", got, want, claims)
	}
	// The count asks what the alerts do, claims included; none of it, less.
	if askedCount != askedRows || askedNone >= askedCount {
		t.Errorf("asked %d for no rows, %d for the count, %d for the alerts", askedNone, askedCount, askedRows)
	}
	// Who names no views still gets the nodes.
	if nodes, _ := open(""); !strings.Contains(string(nodes["views"]), `"nodes"`) {
		t.Errorf("without views: %s", nodes["views"])
	}
}
