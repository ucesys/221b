package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/signatures"
)

// --- Observability › Anomalies (Phase 14 M2, MX-22, MX-25) ---

var (
	ewEighty = 80
	ewSig    = signatures.Signature{ID: "sig-fabric", Check: "engine.fabric-drop", State: signatures.StateLive}
	ewVer    = signatures.Version{ID: "ver-fabric-1", Title: "Fabric connection drop between executors", Detector: firetest.DetectorInvariantBreak,
		Metric: "fabric_connection_drops_total", Hold: 30 * time.Minute, Predicts: "Loss of the executor", Within: 20 * time.Minute, Likelihood: &ewEighty,
		Severity: "error", Outcomes: []signatures.Outcome{{Kind: firetest.OutcomeRestarted}}, Checks: []string{"The executor's node: network errors"},
		Counts: signatures.Counts{Followed: 4, NotFollowed: 1, Prevented: 2}}
)

// ewFiring is a firing of the fabric drop on a pod of the local cluster.
func ewFiring(id, group, ns, name, node string, at time.Time) lestrade.Firing {
	return lestrade.Firing{ID: id, Group: group, Cluster: "local", SignatureID: ewSig.ID, VersionID: ewVer.ID, Check: ewSig.Check, Severity: "error",
		Object: firetest.Object{Cluster: "local", Kind: "Pod", Namespace: ns, Name: name, Node: node, WorkloadKind: "StatefulSet", WorkloadName: "engine"},
		Value:  3, Raised: true, Began: at, Seen: at, HoldsUntil: at.Add(30 * time.Minute), OutcomeDue: at.Add(20 * time.Minute)}
}

func withAnomalies(m *lestrade.Memory) func(*Options) {
	return func(o *Options) {
		o.Anomalies = m
		o.AlertHistory = alerthistory.NewMemory()
		o.AlertHistoryDays = func(context.Context) (int, error) { return 90, nil }
	}
}

func askAnomalies(t *testing.T, c *http.Client, u string) (int, anomaliesAnswer, string) {
	t.Helper()
	resp, b := send(t, c, http.MethodGet, u, "")
	var a anomaliesAnswer
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal([]byte(b), &a); err != nil {
			t.Fatalf("%s: %v\n%s", u, err, b)
		}
	}
	return resp.StatusCode, a, b
}

func rowIDs(a anomaliesAnswer) []string {
	out := []string{}
	for _, r := range a.Anomalies {
		out = append(out, r.EarlyWarningID)
	}
	slices.Sort(out)
	return out
}

// The anomalies are those of every cluster the person may see, each with
// the objects they may see: a warning on objects they may not list is not
// shown, and a grouped one says its sentence again of those they may.
// What ended and what was recorded during a change come behind their
// flags, and a past moment shows what was active then.
func TestTheAnomaliesThePersonMaySee(t *testing.T) {
	m := lestrade.NewMemory()
	m.Watch(ewSig, ewVer)
	m.NameChannel("ch-1", "#ops-early-warnings")
	deny := map[string]bool{"pods/kube-system": true}
	srv, viewer, _, _, src, _ := multiSetupWith(t, "viewer@corp.example", deny, withAnomalies(m))
	now := time.Now().UTC().Truncate(time.Second)
	t1 := now.Add(-10 * time.Minute)
	ctx := context.Background()
	recorded := ewFiring("w4", "w4", "web", "shop-3", "n1", t1)
	recorded.Raised, recorded.DuringChange, recorded.ChangeKind = false, true, "rollout"
	recorded.Ended = &t1
	acked := ewFiring("w5", "w5", "web", "shop-5", "n1", now.Add(-time.Hour))
	if err := m.Add(ctx, []lestrade.Firing{
		ewFiring("w1", "w1", "web", "shop", "n1", t1),
		ewFiring("w2", "w2", "kube-system", "dns", "n2", t1.Add(time.Minute)),
		ewFiring("w2b", "w2", "web", "api-1", "n2", t1.Add(time.Minute)),
		ewFiring("w3", "w3", "kube-system", "dns-2", "n2", t1.Add(2*time.Minute)),
		recorded, acked,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.End(ctx, "w5", now.Add(-50*time.Minute), lestrade.EndedAcknowledged); err != nil {
		t.Fatal(err)
	}
	if err := m.SetCase(ctx, "w1", "C-52"); err != nil {
		t.Fatal(err)
	}

	base := srv.URL + "/api/v1/observability/anomalies"
	code, a, b := askAnomalies(t, viewer, base)
	if code != http.StatusOK || fmt.Sprint(rowIDs(a)) != "[w1 w2]" {
		t.Fatalf("the viewer: %d %v %s", code, rowIDs(a), b)
	}
	if strings.Contains(b, "dns") {
		t.Errorf("an object the viewer may not list: %s", b)
	}
	for _, r := range a.Anomalies {
		switch r.EarlyWarningID {
		case "w1":
			if r.Type != "early-warning" || r.State != lestrade.StateWaiting || !r.NeedsAttention || r.Case == nil || r.Case.ID != "C-52" || r.Case.Number != 52 ||
				r.Sentence != "shop: fabric_connection_drops_total rose by 3" || r.Severity != "error" || r.Metric != "fabric_connection_drops_total" ||
				r.Basis != "Followed by loss of the executor within 20 minutes in 4 of 5 past occurrences. The author's stated figure is 80%." ||
				r.Workload == nil || r.Workload.Name != "engine" || len(r.Told) != 0 || !r.HoldsUntil.Equal(t1.Add(30*time.Minute)) {
				t.Errorf("w1: %+v", r)
			}
		case "w2":
			if len(r.Objects) != 1 || r.Objects[0].Name != "api-1" || r.Sentence != "api-1: fabric_connection_drops_total rose by 3" {
				t.Errorf("w2, as the viewer sees it: %+v", r)
			}
		}
	}
	// Once Kubernetes lets them list the pods of kube-system, they see
	// every object, and the grouped warning says so.
	src.allow("pods", "kube-system")
	time.Sleep(500 * time.Millisecond)
	if _, a, _ := askAnomalies(t, viewer, base); fmt.Sprint(rowIDs(a)) != "[w1 w2 w3]" {
		t.Errorf("kube-system allowed: %v", rowIDs(a))
	} else {
		for _, r := range a.Anomalies {
			if r.EarlyWarningID == "w2" && (len(r.Objects) != 2 || r.Sentence != "fabric_connection_drops_total rose on 2 objects, all of them on node n2") {
				t.Errorf("w2 whole: %+v", r)
			}
		}
	}
	src.accessMu.Lock()
	src.deny["pods/kube-system"] = true
	src.accessMu.Unlock()
	time.Sleep(500 * time.Millisecond)
	if _, a, _ := askAnomalies(t, viewer, base+"?duringChange=1"); fmt.Sprint(rowIDs(a)) != "[w1 w2 w4]" || a.Anomalies[0].EarlyWarningID != "w1" && a.Anomalies[0].EarlyWarningID != "w2" {
		t.Errorf("with those during a change: %v", rowIDs(a))
	} else {
		for _, r := range a.Anomalies {
			if r.EarlyWarningID == "w4" && (r.Type != "recorded-during-change" || r.State != lestrade.StateRecorded || r.NeedsAttention || r.Change == nil || r.Change.Words != "a rollout of StatefulSet engine") {
				t.Errorf("w4: %+v %+v", r, r.Change)
			}
		}
	}
	if _, a, _ := askAnomalies(t, viewer, base+"?all=1"); fmt.Sprint(rowIDs(a)) != "[w1 w2 w5]" {
		t.Errorf("with those ended: %v", rowIDs(a))
	}
	if _, a, _ := askAnomalies(t, viewer, base+"?cluster=nope"); len(a.Anomalies) != 0 || len(a.Clusters) != 0 {
		t.Errorf("another cluster: %+v", a)
	}
	if _, a, _ := askAnomalies(t, viewer, base+"?"+asOfQuery(t1.Add(30*time.Second))); fmt.Sprint(rowIDs(a)) != "[w1]" || a.AsOf == nil {
		t.Errorf("as of before w2 began: %v", rowIDs(a))
	}
	if code, _, _ := askAnomalies(t, viewer, base+"?"+asOfQuery(now.Add(time.Hour))); code != http.StatusBadRequest {
		t.Errorf("as of an hour ahead: %d", code)
	}

	// One warning, by any of its firings; one the viewer may not see is
	// not there for them.
	resp, b := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/observability/early-warnings/w2b", "")
	var v earlyWarningView
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(b), &v) != nil || v.EarlyWarningID != "w2" || v.RaisedBy != "Lestrade, the watch · no AI" ||
		v.Score.Followed != 4 || v.Score.Estimate == nil || *v.Score.Estimate != 80 || v.WithinSeconds != 1200 || !v.MayAck || len(v.Checks) != 1 ||
		len(v.Outcomes) != 1 || v.Outcomes[0] != "restarted" {
		t.Fatalf("w2: %s %s", resp.Status, b)
	}
	for _, id := range []string{"w3", "nope", "w5x"} {
		if resp, _ := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/observability/early-warnings/"+id, ""); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %s", id, resp.Status)
		}
	}
}

// Acknowledging an early warning keeps it with the acknowledgments under
// its key, ends it at once and is audited; it is refused when it has
// ended, to someone not signed in, without JSON, and on one the person
// may not see (MX-22).
func TestAnEarlyWarningIsAcknowledged(t *testing.T) {
	m := lestrade.NewMemory()
	m.Watch(ewSig, ewVer)
	srv, viewer, _, auditOut, _, _ := multiSetupWith(t, "viewer@corp.example", map[string]bool{"pods/kube-system": true}, withAnomalies(m))
	now := time.Now().UTC().Truncate(time.Second)
	ctx := context.Background()
	if err := m.Add(ctx, []lestrade.Firing{ewFiring("w1", "w1", "web", "shop", "n1", now.Add(-5*time.Minute)), ewFiring("w3", "w3", "kube-system", "dns", "n2", now.Add(-5*time.Minute))}); err != nil {
		t.Fatal(err)
	}
	ack := func(c *http.Client, id, body string) (int, string) {
		t.Helper()
		resp, b := send(t, c, http.MethodPost, srv.URL+"/api/v1/observability/early-warnings/"+id+"/ack", body)
		return resp.StatusCode, b
	}
	if code, b := ack(viewer, "w3", "{}"); code != http.StatusNotFound {
		t.Fatalf("one the viewer may not see: %d %s", code, b)
	}
	if code, b := ack(viewer, "w1", ""); code != http.StatusUnsupportedMediaType {
		t.Fatalf("no JSON: %d %s", code, b)
	}
	if code, b := ack(viewer, "w1", `{"x":1}`); code != http.StatusBadRequest {
		t.Fatalf("what is not an acknowledgment: %d %s", code, b)
	}
	if code, b := ack(&http.Client{}, "w1", "{}"); code != http.StatusUnauthorized {
		t.Fatalf("not signed in: %d %s", code, b)
	}
	code, b := ack(viewer, "w1", "{}")
	var v earlyWarningView
	if code != http.StatusOK || json.Unmarshal([]byte(b), &v) != nil || v.State != lestrade.StateAcknowledged || v.MayAck || v.Acknowledged == nil ||
		v.Acknowledged.By != "viewer@corp.example" || v.Ended == nil {
		t.Fatalf("acknowledged: %d %s", code, b)
	}
	if code, b := ack(viewer, "w1", "{}"); code != http.StatusConflict {
		t.Fatalf("twice: %d %s", code, b)
	}
	if _, a, _ := askAnomalies(t, viewer, srv.URL+"/api/v1/observability/anomalies"); len(a.Anomalies) != 0 {
		t.Fatalf("still listed once acknowledged: %v", rowIDs(a))
	}
	if !strings.Contains(auditOut.String(), `"action":"early-warning.ack"`) || !strings.Contains(auditOut.String(), `"target":"early-warning:w1"`) {
		t.Fatalf("the audit log: %s", auditOut.String())
	}
}

// A console that keeps no early warnings says so.
func TestNoEarlyWarningsAreKept(t *testing.T) {
	srv, viewer, _, _, _, _ := multiSetupWith(t, "viewer@corp.example", nil)
	for _, u := range []string{"/api/v1/observability/anomalies", "/api/v1/observability/early-warnings/w1"} {
		if resp, b := send(t, viewer, http.MethodGet, srv.URL+u, ""); resp.StatusCode != http.StatusNotFound || !strings.Contains(b, "keeps no early warnings") {
			t.Errorf("%s: %s %s", u, resp.Status, b)
		}
	}
}
