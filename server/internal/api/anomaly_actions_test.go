package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/lestrade"
)

// fakeActions is the watch's side of a person's actions (after M3): it
// keeps what it was asked, dismisses in the store, and refuses as told.
type fakeActions struct {
	mu      sync.Mutex
	obs     *obsStore
	asked   []string
	by      []casework.Caller
	refuse  map[string]error
	triages map[string][]lestrade.Triage
	opened  int
}

func (f *fakeActions) refused(what, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, what+" "+id)
	return f.refuse[what]
}

func (f *fakeActions) OpenCase(_ context.Context, id string, by casework.Caller) (string, int, error) {
	if err := f.refused("case", id); err != nil {
		return "", 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.by = append(f.by, by)
	f.opened++
	return fmt.Sprintf("C-%d", 70+f.opened), 70 + f.opened, nil
}

func (f *fakeActions) Diagnose(_ context.Context, id string) error { return f.refused("diagnose", id) }

func (f *fakeActions) Dismiss(_ context.Context, id, by, kind, reason string) (lestrade.Dismissal, error) {
	if err := f.refused("dismiss", id); err != nil {
		return lestrade.Dismissal{}, err
	}
	d := lestrade.Dismissal{At: time.Now().UTC(), By: by, ByKind: lestrade.DismissedByPerson, Reason: reason, ReasonKind: kind}
	f.obs.mu.Lock()
	defer f.obs.mu.Unlock()
	for i := range f.obs.list {
		if f.obs.list[i].ID == id {
			f.obs.list[i].Dismissed = &d
		}
	}
	return d, nil
}

func (f *fakeActions) Restore(_ context.Context, id, _ string) (lestrade.Dismissal, error) {
	if err := f.refused("restore", id); err != nil {
		return lestrade.Dismissal{}, err
	}
	f.obs.mu.Lock()
	defer f.obs.mu.Unlock()
	var d lestrade.Dismissal
	for i := range f.obs.list {
		if f.obs.list[i].ID == id && f.obs.list[i].Dismissed != nil {
			d = *f.obs.list[i].Dismissed
			f.obs.list[i].Dismissed = nil
		}
	}
	return d, nil
}

func (f *fakeActions) TriagesOf(_ context.Context, id string) ([]lestrade.Triage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.triages[id], nil
}

func (f *fakeActions) LatestTriages(_ context.Context, ids []string) (map[string]lestrade.Triage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]lestrade.Triage{}
	for _, id := range ids {
		if l := f.triages[id]; len(l) > 0 {
			out[id] = l[0]
		}
	}
	return out, nil
}

// refusal is the watch's refusal in its own words.
type refusal string

func (r refusal) Error() string        { return string(r) }
func (r refusal) Is(target error) bool { return target == lestrade.ErrActionRefused }

// A person's four actions on an anomaly (after M3): who works the cases
// may open a case, ask a diagnosis, dismiss with a reason and restore;
// each is audited; refused with 409 and the reason (a case open already
// names it), 401 to someone not signed in, 404 on one they may not see,
// 409 on a trend; a dismissed anomaly is listed only with dismissed=1; a
// row carries its newest triage, and the anomaly its triages.
func TestAPersonActsOnAnAnomaly(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	obs := observations(now)
	answered := now.Add(-time.Minute)
	act := &fakeActions{obs: obs, refuse: map[string]error{}, triages: map[string][]lestrade.Triage{
		"a2": {{ID: "t1", Anomaly: "a2", Created: now.Add(-time.Hour), Answered: &answered, State: lestrade.TriageAnswered, Mode: "pilot", Verdict: lestrade.VerdictWatch,
			Reason: "Unusual, not a fault yet.", Confidence: "low", Model: "claude-haiku-5-5", Provider: "Anthropic",
			Outcomes: []lestrade.TriageOutcome{{Kind: lestrade.OutcomeCaseOpened, Overruled: true, By: "olivia", At: now}}}},
	}}
	srv, ops, _, auditOut, _, _ := multiSetupWith(t, "ops@corp.example", map[string]bool{"pods/kube-system": true}, withObservations(obs), func(o *Options) {
		o.Observations.Actions = act
	})
	post := func(c *http.Client, id, action, body string) (int, string) {
		t.Helper()
		resp, b := send(t, c, http.MethodPost, srv.URL+"/api/v1/observability/anomalies/"+id+"/"+action, body)
		return resp.StatusCode, b
	}
	// Who may not: not signed in, one they may not see, a trend, no JSON.
	for _, c := range []struct {
		client     *http.Client
		id, action string
		body       string
		want       int
	}{
		{&http.Client{}, "a2", "case", "{}", http.StatusUnauthorized},
		{ops, "a5", "case", "{}", http.StatusNotFound},
		{ops, "a5", "dismiss", `{"reason":"x"}`, http.StatusNotFound},
		{ops, "a1", "diagnose", "{}", http.StatusConflict},
		{ops, "a2", "dismiss", "", http.StatusUnsupportedMediaType},
		{ops, "a2", "dismiss", "{}", http.StatusBadRequest},
		{ops, "a2", "dismiss", `{"reason":"  "}`, http.StatusBadRequest},
		{ops, "a2", "dismiss", `{"kind":"other"}`, http.StatusBadRequest},
		{ops, "a2", "dismiss", `{"kind":"bored","reason":"x"}`, http.StatusBadRequest},
		{ops, "a2", "case", `{"x":1}`, http.StatusBadRequest},
	} {
		if code, b := post(c.client, c.id, c.action, c.body); code != c.want {
			t.Errorf("%s %s %q: %d %s", c.action, c.id, c.body, code, b)
		}
	}
	// A viewer reads it and does none of the four; nor does one whom the
	// chart's lists of roles would let work the cases.
	viewer := signIn(t, srv, "viewer@corp.example")
	for action, body := range map[string]string{"case": "{}", "diagnose": "{}", "dismiss": `{"kind":"normal","reason":"x"}`, "restore": "{}"} {
		if code, b := post(viewer, "a2", action, body); code != http.StatusForbidden {
			t.Errorf("a viewer's %s: %d %s", action, code, b)
		}
	}
	if resp, b := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/observability/anomalies/a2", ""); resp.StatusCode != http.StatusOK || !strings.Contains(b, `"mayAct":false`) || !strings.Contains(b, `"mayAck":false`) {
		t.Errorf("a viewer reads it: %d %s", resp.StatusCode, b)
	}
	if len(act.asked) != 0 {
		t.Fatalf("a refused request reached the watch: %v", act.asked)
	}

	// The row and the anomaly carry the triage.
	_, list, _ := askAnomalies(t, ops, srv.URL+"/api/v1/observability/anomalies")
	var row *anomalyRow
	for i := range list.Anomalies {
		if list.Anomalies[i].AnomalyID == "a2" {
			row = &list.Anomalies[i]
		}
	}
	if row == nil || row.Triage == nil || row.Triage.Verdict != "watch" || row.Triage.Mode != "pilot" || len(row.Triage.Outcomes) != 1 || !row.Triage.Outcomes[0].Overruled {
		t.Fatalf("the row's triage: %+v", row)
	}
	resp, b := send(t, ops, http.MethodGet, srv.URL+"/api/v1/observability/anomalies/a2", "")
	var v anomalyView
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(b), &v) != nil || !v.MayAct || len(v.Triages) != 1 || v.Triage == nil {
		t.Fatalf("the anomaly: %d %s", resp.StatusCode, b)
	}

	// Open a case: opened as the person, audited.
	if code, b := post(ops, "a2", "case", "{}"); code != http.StatusOK {
		t.Fatalf("open a case: %d %s", code, b)
	}
	if len(act.by) != 1 || act.by[0].Email != "ops@corp.example" {
		t.Fatalf("opened by %+v", act.by)
	}
	// Refused where a case is open: 409, with the case.
	act.refuse["case"] = lestrade.CaseExists{Case: "C-71", Number: 71}
	code, b := post(ops, "a2", "case", "{}")
	var refused struct {
		Error string      `json:"error"`
		Case  anomalyCase `json:"case"`
	}
	if code != http.StatusConflict || json.Unmarshal([]byte(b), &refused) != nil || refused.Case.ID != "C-71" || refused.Case.Number != 71 {
		t.Fatalf("a case open already: %d %s", code, b)
	}
	// Diagnose: refused with the reason, then started.
	act.refuse["diagnose"] = refusal("the Alert diagnosis job is off, or does not cover this cluster: a SuperAdmin turns it on in AIOps › Jobs")
	if code, b := post(ops, "a2", "diagnose", "{}"); code != http.StatusConflict || !strings.Contains(b, "the Alert diagnosis job is off") {
		t.Fatalf("diagnose, the job off: %d %s", code, b)
	}
	delete(act.refuse, "diagnose")
	if code, b := post(ops, "a2", "diagnose", "{}"); code != http.StatusOK {
		t.Fatalf("diagnose: %d %s", code, b)
	}
	// Dismiss: hidden behind Show dismissed; restore: back.
	if code, b := post(ops, "a2", "dismiss", `{"kind":"normal","reason":"The nightly batch."}`); code != http.StatusOK || !strings.Contains(b, `"dismissed":{"by":"ops@corp.example"`) || !strings.Contains(b, `"reasonKind":"normal"`) {
		t.Fatalf("dismiss: %d %s", code, b)
	}
	ids := func(q string) string {
		_, a, _ := askAnomalies(t, ops, srv.URL+"/api/v1/observability/anomalies"+q)
		return fmt.Sprint(anomalyIDs(a))
	}
	if got := ids(""); strings.Contains(got, "a2") {
		t.Errorf("a dismissed anomaly is listed without Show dismissed: %s", got)
	}
	_, all, _ := askAnomalies(t, ops, srv.URL+"/api/v1/observability/anomalies?dismissed=1")
	shown := false
	for _, r := range all.Anomalies {
		if r.AnomalyID == "a2" {
			shown = r.Dismissed != nil && r.Dismissed.Reason == "The nightly batch." && !r.NeedsAttention
		}
	}
	if !shown {
		t.Errorf("not listed with dismissed=1, as dismissed: %+v", all.Anomalies)
	}
	if code, b := post(ops, "a2", "restore", "{}"); code != http.StatusOK || strings.Contains(b, `"dismissed":`) {
		t.Fatalf("restore: %d %s", code, b)
	}
	if got := ids(""); !strings.Contains(got, "a2") {
		t.Errorf("restored and not listed: %s", got)
	}
	// Each is audited, a refusal as denied.
	seen := map[string]bool{}
	for _, line := range strings.Split(auditOut.String(), "\n") {
		var e struct{ Action, Outcome, Target string }
		if json.Unmarshal([]byte(line), &e) == nil && strings.HasPrefix(e.Action, "anomaly.") && e.Target == "anomaly:a2" {
			seen[e.Action+" "+e.Outcome] = true
		}
	}
	for _, want := range []string{"anomaly.case ok", "anomaly.case denied", "anomaly.diagnose denied", "anomaly.diagnose ok", "anomaly.dismiss ok", "anomaly.restore ok"} {
		if !seen[want] {
			t.Errorf("the audit log lacks %s: %v", want, seen)
		}
	}
}
