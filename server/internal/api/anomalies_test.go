package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/verdicts"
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
		v.Score.Followed != 4 || v.Score.Estimate == nil || *v.Score.Estimate != 80 || v.WithinSeconds != 1200 || v.MayAck || len(v.Checks) != 1 ||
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
	srv, ops, _, auditOut, _, _ := multiSetupWith(t, "ops@corp.example", map[string]bool{"pods/kube-system": true}, withAnomalies(m))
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
	if code, b := ack(ops, "w3", "{}"); code != http.StatusNotFound {
		t.Fatalf("one the viewer may not see: %d %s", code, b)
	}
	if code, b := ack(ops, "w1", ""); code != http.StatusUnsupportedMediaType {
		t.Fatalf("no JSON: %d %s", code, b)
	}
	if code, b := ack(ops, "w1", `{"x":1}`); code != http.StatusBadRequest {
		t.Fatalf("what is not an acknowledgment: %d %s", code, b)
	}
	if code, b := ack(&http.Client{}, "w1", "{}"); code != http.StatusUnauthorized {
		t.Fatalf("not signed in: %d %s", code, b)
	}
	if code, b := ack(signIn(t, srv, "viewer@corp.example"), "w1", "{}"); code != http.StatusForbidden || !strings.Contains(b, "only reads") {
		t.Fatalf("a viewer: %d %s", code, b)
	}
	code, b := ack(ops, "w1", "{}")
	var v earlyWarningView
	if code != http.StatusOK || json.Unmarshal([]byte(b), &v) != nil || v.State != lestrade.StateAcknowledged || v.MayAck || v.Acknowledged == nil ||
		v.Acknowledged.By != "ops@corp.example" || v.Ended == nil {
		t.Fatalf("acknowledged: %d %s", code, b)
	}
	if code, b := ack(ops, "w1", "{}"); code != http.StatusConflict {
		t.Fatalf("twice: %d %s", code, b)
	}
	if _, a, _ := askAnomalies(t, ops, srv.URL+"/api/v1/observability/anomalies"); len(a.Anomalies) != 0 {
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

// --- Anomalies and trends (Phase 14 M3, MX-24) ---

// obsStore is a stand-in of Lestrade's store of anomalies and trends (part
// B's), keeping the contract's promises: active at the moment, those
// ended in the day before it with Ended, those not confirmed only with
// Unconfirmed.
type obsStore struct {
	mu    sync.Mutex
	list  []lestrade.Anomaly
	ended []string
}

func (o *obsStore) Anomalies(_ context.Context, q lestrade.AnomalyQuery) ([]lestrade.Anomaly, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []lestrade.Anomaly
	for _, a := range o.list {
		if len(q.Clusters) > 0 && !slices.Contains(q.Clusters, a.Cluster) || a.Began.After(q.At) {
			continue
		}
		active := a.Ended == nil || a.Ended.After(q.At)
		if !active && !(q.Ended && a.Ended.After(q.At.Add(-24*time.Hour))) {
			continue
		}
		if !a.Confirmed && a.Kind == lestrade.AlertKindAnomaly && !q.Unconfirmed {
			continue
		}
		if a.Dismissed != nil && !q.Dismissed {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

func (o *obsStore) Anomaly(_ context.Context, id string) (lestrade.Anomaly, bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, a := range o.list {
		if a.ID == id {
			return a, true, nil
		}
	}
	return lestrade.Anomaly{}, false, nil
}

func (o *obsStore) EndAnomaly(_ context.Context, id string, at time.Time, reason string) (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for i, a := range o.list {
		if a.ID == id && a.Ended == nil {
			o.list[i].Ended, o.list[i].EndedReason = &at, reason
			o.ended = append(o.ended, id+":"+reason)
			return true, nil
		}
	}
	return false, nil
}

// EventAnomalies are a cluster event's anomalies, as lestrade's stores
// give them (MX-64).
func (o *obsStore) EventAnomalies(_ context.Context, event string) ([]lestrade.Anomaly, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []lestrade.Anomaly
	for _, a := range o.list {
		if event != "" && a.Event == event {
			out = append(out, a)
		}
	}
	return out, nil
}

func (o *obsStore) Between(context.Context, string, []firetest.Object, time.Time, time.Time) ([]lestrade.Anomaly, error) {
	return nil, nil
}

// observations are the anomalies and trends of the tests: a trend and a
// confirmed anomaly in web, one not confirmed, a constant break waiting
// for its verdict, one in kube-system, one on a node, one of the cluster
// as a whole, and one in web that returned ten minutes ago.
func observations(now time.Time) *obsStore {
	began := now.Add(-3 * time.Hour)
	diag := now.Add(-2 * time.Hour)
	ended := now.Add(-10 * time.Minute)
	confirmedAt := now.Add(-20 * time.Minute)
	engine := firetest.Object{Cluster: "local", Kind: "StatefulSet", Namespace: "web", Name: "engine", WorkloadKind: "StatefulSet", WorkloadName: "engine"}
	shop := firetest.Object{Cluster: "local", Kind: "Deployment", Namespace: "web", Name: "shop", WorkloadKind: "Deployment", WorkloadName: "shop"}
	finding := func(kind string, o firetest.Object) stats.Finding {
		return stats.Finding{Kind: kind, Object: o, Metric: "container_memory_working_set_bytes", Onset: began.Add(2 * time.Minute), Detail: "detail of " + kind, Basis: "basis of " + kind, Value: 5, Baseline: 3,
			Window: stats.Span{From: began.Add(-2 * time.Hour), To: now}, Profile: stats.ProfileOscillating}
	}
	trend := finding(stats.FindingRisingFloor, engine)
	trend.Check, trend.Slope, trend.Limit = "workload.memory-floor", &stats.Slope{PerHour: 0.6, Low: 0.5, High: 0.7}, &stats.Limit{Value: 8, Text: "8 GiB (container memory limit)"}
	trend.Arrives = &stats.Span{From: now.Add(5 * time.Hour), To: now.Add(7 * time.Hour)}
	trend.Peers, trend.CoincidesWith = &stats.Peers{Of: 6, Showing: 6, Words: "all 6 replicas show it"}, "Helm release engine revision 41, deployed 09:10Z"
	waiting := finding(stats.FindingConstantBreak, shop)
	waiting.Metric = "minio_heal_objects_errors_total"
	return &obsStore{list: []lestrade.Anomaly{
		{ID: "a1", Cluster: "local", Kind: lestrade.AlertKindTrend, Check: "workload.memory-floor", Severity: "warning", Sentence: "Memory floor rising 0.6 GiB an hour", Object: engine, Finding: trend,
			Confirmed: true, Began: began, Seen: now, Case: "C-51", DiagnosisStarted: &diag},
		{ID: "a2", Cluster: "local", Kind: lestrade.AlertKindAnomaly, Check: "workload.memory-floor", Severity: "warning", Sentence: "Flat at its highest for 25 minutes", Object: shop, Finding: finding(stats.FindingFlatTop, shop),
			Confirmed: true, ConfirmedAt: &confirmedAt, ConfirmedBy: lestrade.ConfirmedSecondMetric, Began: began.Add(time.Hour), Seen: now},
		{ID: "a3", Cluster: "local", Kind: lestrade.AlertKindAnomaly, Check: "workload.cpu-throttling", Sentence: "Throttled three times the same hour last week", Object: shop, Finding: finding(stats.FindingLevelShift, shop), Began: began.Add(2 * time.Hour), Seen: now},
		{ID: "a4", Cluster: "local", Kind: lestrade.AlertKindAnomaly, Check: "metric.constant-break", Sentence: "minio_heal_objects_errors_total changed from 0", Object: shop, Finding: waiting, Began: began.Add(150 * time.Minute), Seen: now,
			Verdict: &verdicts.Verdict{Metric: "minio_heal_objects_errors_total", State: verdicts.StateWaiting}},
		{ID: "a5", Cluster: "local", Kind: lestrade.AlertKindAnomaly, Check: "workload.memory-floor", Sentence: "dns", Object: firetest.Object{Cluster: "local", Kind: "Deployment", Namespace: "kube-system", Name: "coredns"}, Finding: finding(stats.FindingLevelShift, shop), Confirmed: true, Began: began, Seen: now},
		{ID: "a6", Cluster: "local", Kind: lestrade.AlertKindAnomaly, Check: "node.conntrack", Sentence: "n1", Object: firetest.Object{Cluster: "local", Kind: "Node", Name: "n1", Node: "n1"}, Finding: finding(stats.FindingLevelShift, shop), Confirmed: true, Began: began, Seen: now},
		{ID: "a7", Cluster: "local", Kind: lestrade.AlertKindAnomaly, Check: "cluster.thing", Sentence: "the cluster", Object: firetest.Object{Cluster: "local", Kind: "Cluster"}, Finding: finding(stats.FindingLevelShift, shop), Confirmed: true, Began: began, Seen: now},
		{ID: "a8", Cluster: "local", Kind: lestrade.AlertKindAnomaly, Check: "workload.restarts", Sentence: "restarts", Object: shop, Finding: finding(stats.FindingRateAboveHistory, shop), Confirmed: true, Began: began, Seen: ended, Ended: &ended, EndedReason: lestrade.AnomalyReturned},
	}}
}

func withObservations(o *obsStore) func(*Options) {
	return func(opts *Options) {
		opts.Observations = Observations{Anomalies: o}
		opts.AlertHistory = alerthistory.NewMemory()
	}
}

func anomalyIDs(a anomaliesAnswer) []string {
	out := []string{}
	for _, r := range a.Anomalies {
		if r.AnomalyID != "" {
			out = append(out, r.AnomalyID)
		}
	}
	slices.Sort(out)
	return out
}

// MX-24 (the listing): a trend and a confirmed anomaly are listed; one not
// confirmed only behind unconfirmed=1, and a constant break waiting for
// its verdict says so; each row is filtered by what the person may see,
// as an early warning's objects are: another namespace's, a node to one
// who may not list nodes, the cluster as a whole to one who may not see
// every namespace, are left out.
func TestTheAnomaliesAndTrendsThePersonMaySee(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	obs := observations(now)
	deny := map[string]bool{"pods/": true, "pods/kube-system": true, "nodes/": true}
	srv, viewer, _, _, src, _ := multiSetupWith(t, "viewer@corp.example", deny, withObservations(obs))
	base := srv.URL + "/api/v1/observability/anomalies"
	code, a, b := askAnomalies(t, viewer, base)
	if code != http.StatusOK || fmt.Sprint(anomalyIDs(a)) != "[a1 a2]" {
		t.Fatalf("the viewer, confirmed only: %d %v %s", code, anomalyIDs(a), b)
	}
	for _, leak := range []string{"coredns", `"n1"`, "the cluster"} {
		if strings.Contains(b, leak) {
			t.Errorf("a row the viewer may not see (%s): %s", leak, b)
		}
	}
	if _, a, _ = askAnomalies(t, viewer, base+"?unconfirmed=1"); fmt.Sprint(anomalyIDs(a)) != "[a1 a2 a3 a4]" {
		t.Fatalf("behind the switch: %v", anomalyIDs(a))
	}
	byID := map[string]anomalyRow{}
	for _, r := range a.Anomalies {
		byID[r.AnomalyID] = r
	}
	r := byID["a1"]
	if r.Type != "trend" || r.EarlyWarningID != "" || r.Shape != stats.FindingRisingFloor || r.Confirmed == nil || !*r.Confirmed || r.State != lestrade.AnomalyConfirmed ||
		!r.NeedsAttention || r.Case == nil || r.Case.ID != "C-51" || r.Diagnosis == nil || r.Diagnosis.State != "started" || r.Finding == nil ||
		r.Finding.Slope == nil || r.Finding.Slope.PerHour != 0.6 || r.Finding.Arrives == nil || r.Finding.Limit == nil || r.Finding.Limit.Text != "8 GiB (container memory limit)" ||
		r.Finding.Peers == nil || r.Finding.Peers.Showing != 6 || r.Finding.CoincidesWith == "" || r.Change == nil || r.Objects[0].Name != "engine" || r.Severity != "warning" ||
		r.Check != "workload.memory-floor" || r.Metric != "container_memory_working_set_bytes" || r.Basis != "basis of rising-floor" {
		t.Errorf("the trend: %+v %+v", r, r.Finding)
	}
	if r := byID["a2"]; r.Type != "anomaly" || r.State != lestrade.AnomalyConfirmed || r.ConfirmedBy != lestrade.ConfirmedSecondMetric || r.Shape != stats.FindingFlatTop || !r.NeedsAttention {
		t.Errorf("the confirmed anomaly: %+v", r)
	}
	if r := byID["a3"]; r.State != lestrade.AnomalyUnconfirmed || r.NeedsAttention || r.Confirmed == nil || *r.Confirmed || r.ConfirmedBy != "" {
		t.Errorf("the unconfirmed one: %+v", r)
	}
	if r := byID["a4"]; r.State != lestrade.AnomalyVerdictPending || r.Verdict == nil || r.Verdict.State != verdicts.StateWaiting || r.NeedsAttention {
		t.Errorf("the one waiting for its verdict: %+v", r)
	}
	// The rows of M3 carry no hold and no outcome.
	if strings.Contains(b, `"holdsUntil":"0001`) {
		t.Errorf("an empty hold is written: %s", b)
	}
	if _, a, _ = askAnomalies(t, viewer, base+"?unconfirmed=1&all=1"); fmt.Sprint(anomalyIDs(a)) != "[a1 a2 a3 a4 a8]" {
		t.Errorf("with those ended: %v", anomalyIDs(a))
	} else {
		for _, r := range a.Anomalies {
			if r.AnomalyID == "a8" && (r.State != lestrade.AnomalyReturned || r.NeedsAttention || r.Ended == nil) {
				t.Errorf("the one that returned: %+v", r)
			}
		}
	}
	if _, a, _ = askAnomalies(t, viewer, base+"?unconfirmed=1&type=trend"); fmt.Sprint(anomalyIDs(a)) != "[a1]" {
		t.Errorf("type=trend: %v", anomalyIDs(a))
	}
	if _, a, _ = askAnomalies(t, viewer, base+"?type=anomaly&type=early-warning"); fmt.Sprint(anomalyIDs(a)) != "[a2]" {
		t.Errorf("type=anomaly: %v", anomalyIDs(a))
	}
	// As of before the confirmed anomaly was confirmed, it was not; the
	// one that has returned since was active then.
	if _, a, _ = askAnomalies(t, viewer, base+"?"+asOfQuery(now.Add(-30*time.Minute))); fmt.Sprint(anomalyIDs(a)) != "[a1 a8]" {
		t.Errorf("as of before a2's confirmation: %v", anomalyIDs(a))
	}
	// Once Kubernetes lets them list nodes and every namespace, they see those too.
	src.allow("nodes", "")
	src.allow("pods", "")
	src.allow("pods", "kube-system")
	time.Sleep(500 * time.Millisecond)
	if _, a, _ = askAnomalies(t, viewer, base); fmt.Sprint(anomalyIDs(a)) != "[a1 a2 a5 a6 a7]" {
		t.Errorf("everything allowed: %v", anomalyIDs(a))
	}
}

// One anomaly or trend by its id, as the person may see it; acknowledging
// one keeps it with the acknowledgments under anomaly:<id>, ends it at
// once and is audited as anomaly.ack; refused when it has ended, to
// someone not signed in, without JSON, and on one the person may not see.
func TestAnAnomalyIsReadAndAcknowledged(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	obs := observations(now)
	srv, ops, _, auditOut, _, _ := multiSetupWith(t, "ops@corp.example", map[string]bool{"pods/kube-system": true}, withObservations(obs))
	one := func(id string) (int, anomalyView, string) {
		resp, b := send(t, ops, http.MethodGet, srv.URL+"/api/v1/observability/anomalies/"+id, "")
		var v anomalyView
		if resp.StatusCode == http.StatusOK {
			if err := json.Unmarshal([]byte(b), &v); err != nil {
				t.Fatal(err)
			}
		}
		return resp.StatusCode, v, b
	}
	if code, v, b := one("a3"); code != http.StatusOK || v.AnomalyID != "a3" || v.State != lestrade.AnomalyUnconfirmed || !v.MayAck || v.Finding == nil {
		t.Fatalf("an unconfirmed one, by its id: %d %s", code, b)
	}
	for _, id := range []string{"a5", "nope"} {
		if code, _, b := one(id); code != http.StatusNotFound {
			t.Errorf("%s: %d %s", id, code, b)
		}
	}
	ack := func(c *http.Client, id, body string) (int, string) {
		t.Helper()
		resp, b := send(t, c, http.MethodPost, srv.URL+"/api/v1/observability/anomalies/"+id+"/ack", body)
		return resp.StatusCode, b
	}
	for _, c := range []struct {
		client *http.Client
		id     string
		body   string
		want   int
	}{
		{ops, "a5", "{}", http.StatusNotFound},
		{ops, "a2", "", http.StatusUnsupportedMediaType},
		{ops, "a2", `{"x":1}`, http.StatusBadRequest},
		{&http.Client{}, "a2", "{}", http.StatusUnauthorized},
		{signIn(t, srv, "viewer@corp.example"), "a2", "{}", http.StatusForbidden},
		{ops, "a8", "{}", http.StatusConflict},
	} {
		if code, b := ack(c.client, c.id, c.body); code != c.want {
			t.Errorf("%s %q: %d %s", c.id, c.body, code, b)
		}
	}
	if len(obs.ended) != 0 {
		t.Fatalf("a refused acknowledgment ended one: %v", obs.ended)
	}
	code, b := ack(ops, "a2", "{}")
	var v anomalyView
	if code != http.StatusOK || json.Unmarshal([]byte(b), &v) != nil || v.State != lestrade.AnomalyAcknowledged || v.MayAck || v.Acknowledged == nil || v.Acknowledged.By != "ops@corp.example" || v.Ended == nil {
		t.Fatalf("acknowledged: %d %s", code, b)
	}
	if fmt.Sprint(obs.ended) != "[a2:acknowledged]" {
		t.Errorf("ended: %v", obs.ended)
	}
	if code, b := ack(ops, "a2", "{}"); code != http.StatusConflict {
		t.Errorf("twice: %d %s", code, b)
	}
	if _, a, _ := askAnomalies(t, ops, srv.URL+"/api/v1/observability/anomalies"); fmt.Sprint(anomalyIDs(a)) != "[a1 a6 a7]" {
		t.Errorf("still listed once acknowledged: %v", anomalyIDs(a))
	}
	if !strings.Contains(auditOut.String(), `"action":"anomaly.ack"`) || !strings.Contains(auditOut.String(), `"target":"anomaly:a2"`) {
		t.Errorf("the audit log: %s", auditOut.String())
	}
}

// A console that keeps early warnings but no anomalies yet lists its
// warnings, and says so of one anomaly; one that keeps anomalies but no
// early warnings lists the anomalies.
func TestAnomaliesWithOnlyOneOfTheStores(t *testing.T) {
	m := lestrade.NewMemory()
	m.Watch(ewSig, ewVer)
	srv, viewer, _, _, _, _ := multiSetupWith(t, "viewer@corp.example", nil, withAnomalies(m))
	if code, _, b := askAnomalies(t, viewer, srv.URL+"/api/v1/observability/anomalies?unconfirmed=1"); code != http.StatusOK {
		t.Errorf("warnings only: %d %s", code, b)
	}
	if resp, b := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/observability/anomalies/a1", ""); resp.StatusCode != http.StatusNotFound || !strings.Contains(b, "keeps no anomalies") {
		t.Errorf("one anomaly, none kept: %s %s", resp.Status, b)
	}
	now := time.Now().UTC().Truncate(time.Second)
	srv2, viewer2, _, _, _, _ := multiSetupWith(t, "viewer@corp.example", nil, withObservations(observations(now)))
	if code, a, b := askAnomalies(t, viewer2, srv2.URL+"/api/v1/observability/anomalies"); code != http.StatusOK || len(anomalyIDs(a)) == 0 {
		t.Errorf("anomalies only: %d %s", code, b)
	}
}
