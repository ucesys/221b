package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/signatures"
)

// --- Observability › Signatures (Phase 14 M2, MX-17 to MX-20) ---

// apiSignatureForm is the design's signature, as a SuperAdmin types it.
const apiSignatureForm = `id: engine.fabric-drop
title: Fabric connection drop between executors
applies_to: StatefulSet with label app.kubernetes.io/component=executor
detector: invariant-break
metric: fabric_connection_drops_total
predicts: loss of the executor
outcome: restarted or gone
within: 20m
likelihood: 80%
lead_time: 10 to 15 minutes, sometimes less
severity: error
notify: early-warnings
checks:
  - The executor's node: network errors and drops, in the last 30 minutes
`

type apiSigQuerier struct{}

func (apiSigQuerier) Query(context.Context, string, time.Time) (metrics.Result, error) {
	return metrics.Result{}, nil
}
func (apiSigQuerier) QueryRange(context.Context, string, metrics.Range) (metrics.Result, error) {
	return metrics.Result{}, nil
}

type apiSigOutcomes struct{}

func (apiSigOutcomes) Seen(context.Context, string, firetest.Object, []firetest.OutcomeSpec, time.Time, time.Time) (firetest.Seen, bool, error) {
	return firetest.Seen{}, false, nil
}

// signatureService is the signatures in memory, with a fake of part B's
// backtest that gives the numbers the fabric-drop scenario was made to
// give, and the channel early-warnings.
func signatureService(reach signatures.ReachFunc) (*signatures.Service, *signatures.Memory) {
	st := signatures.NewMemory()
	st.SetChannels([]signatures.Channel{{ID: "ch-1", Name: "early-warnings", Kind: "slack", EarlyWarnings: true}, {ID: "ch-2", Name: "approvals", Kind: "webhook"}})
	return signatures.New(signatures.Options{
		Store: st,
		Backtest: func(context.Context, firetest.Querier, firetest.Spec, firetest.Outcomes, time.Duration, time.Time, time.Time, time.Duration) (firetest.Result, error) {
			return firetest.Result{Fired: 6, DuringChange: 1, Followed: 4, MedianLead: 11 * time.Minute}, nil
		},
		Bind:     func(*metrics.Client, metrics.Scoper) firetest.Querier { return apiSigQuerier{} },
		Outcomes: func(firetest.Querier, time.Duration) firetest.Outcomes { return apiSigOutcomes{} },
		Reach:    reach,
	}), st
}

func detailOf(t *testing.T, body string) signatureDetail {
	t.Helper()
	var d signatureDetail
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return d
}

func formBody(form string) string {
	b, _ := json.Marshal(map[string]string{"form": form})
	return string(b)
}

// A SuperAdmin writes a signature, saves a new version, backtests it, and
// moves it through Test and Pilot to Live (MX-17 to MX-19): each step is
// audited, a form with errors is answered field by field, and what the
// states refuse is refused.
func TestSignaturesForASuperAdmin(t *testing.T) {
	reach := func(context.Context, string) (signatures.Reach, error) {
		return signatures.Reach{Scrape: 30 * time.Second, Keeps: 15 * 24 * time.Hour}, nil
	}
	svc, _ := signatureService(reach)
	srv, c, _, auditOut, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.Signatures = svc })
	base := srv.URL + "/api/v1/observability/signatures"

	// A form with errors: each on its line, nothing saved.
	resp, got := send(t, c, http.MethodPut, base+"/new", formBody(strings.Replace(apiSignatureForm, "outcome: restarted or gone", "outcome: loss of the executor", 1)))
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(got, `"field":"outcome","line":7`) {
		t.Fatalf("a bad outcome: %s %s", resp.Status, got)
	}
	resp, got = send(t, c, http.MethodPut, base+"/new", formBody(strings.Replace(apiSignatureForm, "notify: early-warnings", "notify: nowhere", 1)))
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(got, `"field":"notify","line":12`) {
		t.Fatalf("an unknown channel: %s %s", resp.Status, got)
	}

	// Made: in Draft, telling the channel switched on for early warnings.
	resp, got = send(t, c, http.MethodPut, base+"/new", formBody(apiSignatureForm))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("made: %s %s", resp.Status, got)
	}
	d := detailOf(t, got)
	id := d.ID
	if d.State != signatures.StateDraft || d.Check != "engine.fabric-drop" || d.Newest != 1 || d.InEffect != 0 || d.Text.Form != apiSignatureForm || d.Text.HoldSeconds != 1800 ||
		d.Estimate == nil || *d.Estimate != 80 || !d.MayChange || !d.CanBacktest || d.Tells.Nobody || len(d.Tells.Told) != 1 || d.Tells.Told[0].Name != "early-warnings" ||
		d.CreatedBy != "ops@corp.example" || len(d.Text.Channels) != 1 || d.Text.Channels[0].ID != "ch-1" {
		t.Errorf("made: %+v", d)
	}
	if resp, got := send(t, c, http.MethodPut, base+"/new", formBody(apiSignatureForm)); resp.StatusCode != http.StatusConflict || !strings.Contains(got, id) {
		t.Errorf("made twice: %s %s", resp.Status, got)
	}

	// A PUT to a key nobody has makes a signature with that key; one
	// that is not a key is none.
	chosen := db.NewID()
	other := strings.Replace(apiSignatureForm, "engine.fabric-drop", "engine.chosen", 1)
	if resp, got := send(t, c, http.MethodPut, base+"/"+chosen, formBody(other)); resp.StatusCode != http.StatusCreated || detailOf(t, got).ID != chosen {
		t.Errorf("made at a chosen key: %s %s", resp.Status, got)
	}
	if resp, got := send(t, c, http.MethodPut, base+"/not-a-key", formBody(other)); resp.StatusCode != http.StatusNotFound {
		t.Errorf("made at no key: %s %s", resp.Status, got)
	}

	// A new version.
	resp, got = send(t, c, http.MethodPut, base+"/"+id, formBody(strings.Replace(apiSignatureForm, "within: 20m", "within: 25m", 1)))
	if d = detailOf(t, got); resp.StatusCode != http.StatusOK || d.Newest != 2 || d.Text.WithinSeconds != 1500 || len(d.Versions) != 2 || d.Versions[0].Number != 2 {
		t.Errorf("version 2: %s %+v", resp.Status, d)
	}

	// Test needs a backtest; the backtest runs, and its four numbers are kept.
	if resp, got := send(t, c, http.MethodPost, base+"/"+id+"/state", `{"to":"test"}`); resp.StatusCode != http.StatusConflict || !strings.Contains(got, "backtest it first") {
		t.Errorf("test untested: %s %s", resp.Status, got)
	}
	if resp, got := send(t, c, http.MethodPost, base+"/"+id+"/backtests", `{"cluster":"nowhere"}`); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a backtest of no cluster: %s %s", resp.Status, got)
	}
	resp, got = send(t, c, http.MethodPost, base+"/"+id+"/backtests", `{"cluster":"local"}`)
	if resp.StatusCode != http.StatusAccepted || !strings.Contains(got, `"state":"running"`) || !strings.Contains(got, `"version":2`) {
		t.Fatalf("backtest: %s %s", resp.Status, got)
	}
	svc.Wait()
	_, got = send(t, c, http.MethodGet, base+"/"+id, "")
	d = detailOf(t, got)
	if len(d.Backtests) != 1 || d.Backtests[0].State != signatures.BacktestDone || d.Backtests[0].Fired != 6 || d.Backtests[0].DuringChange != 1 || d.Backtests[0].Followed != 4 ||
		d.Backtests[0].MedianLeadSeconds != 660 || d.Backtest == nil || d.Backtest.ClusterName != "Here" {
		t.Errorf("the backtest's numbers: %+v", d.Backtests)
	}
	for _, step := range []struct {
		body string
		code int
		has  string
	}{
		{`{"to":"live"}`, http.StatusBadRequest, `"needsReason":true`},
		{`{"to":"test"}`, http.StatusOK, `"state":"test"`},
		{`{"to":"pilot"}`, http.StatusOK, `"inEffect":2`},
		{`{"to":"pilot"}`, http.StatusConflict, "in Pilot already"},
		{`{"to":"live"}`, http.StatusOK, `"state":"live"`},
		{`{"to":"sideways"}`, http.StatusConflict, "is not a state"},
	} {
		if resp, got := send(t, c, http.MethodPost, base+"/"+id+"/state", step.body); resp.StatusCode != step.code || !strings.Contains(got, step.has) {
			t.Errorf("%s: %s %s", step.body, resp.Status, got)
		}
	}

	// The list: its row, and the built-in signature's.
	if err := svc.EnsureBuiltin(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, got = send(t, c, http.MethodGet, base, "")
	var list struct {
		Signatures []signatureRow `json:"signatures"`
		MayChange  bool           `json:"mayChange"`
	}
	// engine.chosen, engine.fabric-drop, then the built-ins by check name:
	// target.not-scraped and M3's six, in pilot (decision 31).
	if err := json.Unmarshal([]byte(got), &list); err != nil || len(list.Signatures) != 9 || !list.MayChange {
		t.Fatalf("list: %v %s", err, got)
	}
	row := list.Signatures[1]
	if row.Check != "engine.fabric-drop" || row.State != signatures.StateLive || row.InEffect != 2 || row.Version.Number != 2 || row.Version.Metric != "fabric_connection_drops_total" ||
		row.Backtest == nil || row.Backtest.Followed != 4 || *row.Version.Likelihood != 80 {
		t.Errorf("the row: %+v", row)
	}
	for _, b := range list.Signatures[2:] {
		want := signatures.StatePilot
		if b.Check == firetest.TargetNotScraped {
			want = signatures.StateLive
		}
		if b.Origin != signatures.OriginBuiltin || b.State != want || b.Tells.Named {
			t.Errorf("the built-in row: %+v", b)
		}
		if b.Check == firetest.TargetNotScraped && b.Tells.Nobody {
			t.Errorf("the built-in row: %+v", b)
		}
	}

	// Each change is in the audit log, with who and what.
	log := auditOut.String()
	for _, want := range []string{`"action":"signature.save"`, `"detail":"made, version 1"`, `"detail":"version 2"`, `"action":"signature.backtest"`,
		`"action":"signature.state"`, `"detail":"test → pilot, version 2"`, `"detail":"pilot → live, version 2"`} {
		if !strings.Contains(log, want) {
			t.Errorf("the audit log has no %s:\n%s", want, log)
		}
	}
	if n := strings.Count(log, `"action":"signature.state"`); n != 3 {
		t.Errorf("%d state records, want 3 (refusals are not changes)", n)
	}

	// Unknown ones.
	for _, path := range []string{"/" + db.NewID(), "/nope", "/nope/firings"} {
		if resp, got := send(t, c, http.MethodGet, base+path, ""); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %s %s", path, resp.Status, got)
		}
	}
	if resp, got := send(t, c, http.MethodPost, base+"/"+db.NewID()+"/state", `{"to":"live","reason":"x"}`); resp.StatusCode != http.StatusNotFound {
		t.Errorf("nothing's state: %s %s", resp.Status, got)
	}
}

// An Admin, whom Kubernetes lets do everything but who is not a
// SuperAdmin, reads the signatures and is refused every change (MX-19):
// nothing is saved, tested or promoted, and nothing is recorded.
func TestSignaturesAnAdminIsRefused(t *testing.T) {
	svc, st := signatureService(func(context.Context, string) (signatures.Reach, error) {
		return signatures.Reach{Scrape: 30 * time.Second, Keeps: time.Hour}, nil
	})
	srv, _, _, auditOut, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.Signatures = svc })
	e, err := svc.Create(context.Background(), "", apiSignatureForm, "ops@corp.example")
	if err != nil {
		t.Fatal(err)
	}
	id := e.Signature.ID
	admin := signIn(t, srv, "viewer@corp.example")
	base := srv.URL + "/api/v1/observability/signatures"
	for _, req := range []struct{ method, path, body string }{
		{http.MethodPut, "/new", formBody(strings.Replace(apiSignatureForm, "engine.fabric-drop", "engine.other", 1))},
		{http.MethodPut, "/" + id, formBody(apiSignatureForm)},
		{http.MethodPost, "/" + id + "/state", `{"to":"live","reason":"I say so"}`},
		{http.MethodPost, "/" + id + "/backtests", `{"cluster":"local"}`},
	} {
		if resp, got := send(t, admin, req.method, base+req.path, req.body); resp.StatusCode != http.StatusForbidden || !strings.Contains(got, "Only a SuperAdmin") {
			t.Errorf("an Admin's %s %s: %s %s", req.method, req.path, resp.Status, got)
		}
	}
	svc.Wait()
	after, _ := st.Get(context.Background(), id)
	if list, _ := st.List(context.Background()); len(list) != 1 || len(after.Versions) != 1 || after.Signature.State != signatures.StateDraft || len(after.Backtests) != 0 {
		t.Errorf("an Admin changed something: %+v", after)
	}
	if strings.Contains(auditOut.String(), "signature.") {
		t.Errorf("a refusal was recorded as a change:\n%s", auditOut.String())
	}
	// Reading is everyone's; the page says they may not change it.
	resp, got := send(t, admin, http.MethodGet, base+"/"+id, "")
	if d := detailOf(t, got); resp.StatusCode != http.StatusOK || d.MayChange || d.Check != "engine.fabric-drop" {
		t.Errorf("an Admin reads: %s %+v", resp.Status, d)
	}
	if resp, got := send(t, admin, http.MethodGet, base, ""); resp.StatusCode != http.StatusOK || !strings.Contains(got, `"mayChange":false`) {
		t.Errorf("an Admin lists: %s %s", resp.Status, got)
	}
}

// A pilot raises nothing and is scored (MX-19, decision 5): its firings
// are on the signature's page, each with its result, and its counts and
// estimate move. Of its firings each person sees those on objects they
// may see, and the page says how many it holds back.
func TestASignaturesPilotIsScoredAndItsFiringsAreFiltered(t *testing.T) {
	svc, st := signatureService(nil)
	deny := map[string]bool{"pods/kube-system": true}
	srv, c, _, _, _, _ := multiSetupWith(t, "viewer@corp.example", deny, func(o *Options) { o.Signatures = svc })
	ctx := context.Background()
	e, err := svc.Create(ctx, "", strings.Replace(apiSignatureForm, "notify: early-warnings", "notify: approvals", 1), "ops@corp.example")
	if err != nil {
		t.Fatal(err)
	}
	if e, _, err = svc.SetState(ctx, e.Signature.ID, signatures.StatePilot, "", "ops@corp.example"); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	ids := []string{db.NewID(), db.NewID(), db.NewID(), db.NewID()}
	objects := []struct{ ns, name string }{{"web", "executor-1"}, {"web", "executor-2"}, {"kube-system", "executor-3"}, {"", "n1"}}
	for i, id := range ids {
		began := t0.Add(time.Duration(i) * 10 * time.Minute)
		kind := "Pod"
		if objects[i].ns == "" {
			kind = "Node"
		}
		st.AddFiring(signatures.Firing{AlertHistoryID: id, SignatureID: e.Signature.ID, VersionID: e.Signature.LiveVersionID, Cluster: "local", ObjectKind: kind,
			Namespace: objects[i].ns, Name: objects[i].name, Began: began, Pilot: true, HoldsUntil: began.Add(30 * time.Minute), OutcomeDueAt: began.Add(20 * time.Minute)})
	}
	for _, r := range []signatures.FiringResult{
		{AlertHistoryID: ids[0], Result: signatures.ResultFollowed, OutcomeSeenKind: "restarted", OutcomeSeenAt: t0.Add(9 * time.Minute)},
		{AlertHistoryID: ids[1], Result: signatures.ResultNotFollowed},
		{AlertHistoryID: ids[2], Result: signatures.ResultPrevented, ActedRef: "W-7"},
	} {
		r.At = t0.Add(time.Hour)
		if err := st.AddResult(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	base := srv.URL + "/api/v1/observability/signatures/" + e.Signature.ID
	_, got := send(t, c, http.MethodGet, base, "")
	d := detailOf(t, got)
	if d.State != signatures.StatePilot || d.Version.Counts != (signatureCounts{Followed: 1, NotFollowed: 1, Prevented: 1}) || d.Estimate == nil || *d.Estimate != 75 ||
		d.MedianLeadSeconds == nil || *d.MedianLeadSeconds != 540 || d.LastFiredAt == nil || !d.LastFiredAt.Equal(t0.Add(30*time.Minute)) {
		t.Errorf("the pilot's score: %+v", d.signatureRow)
	}
	// It names a channel that is not switched on for early warnings: it
	// would tell nobody, and says so.
	if !d.Tells.Named || !d.Tells.Nobody || len(d.Tells.Told) != 0 {
		t.Errorf("tells: %+v", d.Tells)
	}

	resp, got := send(t, c, http.MethodGet, base+"/firings", "")
	var f signatureFirings
	if err := json.Unmarshal([]byte(got), &f); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("firings: %s %v %s", resp.Status, err, got)
	}
	var names []string
	for _, x := range f.Firings {
		names = append(names, x.Name)
		if !x.Pilot || x.Raised {
			t.Errorf("a pilot's firing raised: %+v", x)
		}
	}
	if strings.Join(names, " ") != "n1 executor-2 executor-1" || f.Hidden != 1 {
		t.Errorf("firings shown %v, hidden %d", names, f.Hidden)
	}
	if x := f.Firings[2]; x.Result != signatures.ResultFollowed || x.OutcomeSeenKind != "restarted" || x.Version != 1 || x.ClusterName != "Here" {
		t.Errorf("the followed one: %+v", x)
	}
}

// On a console that cannot reach a cluster's store, a backtest says why:
// with no metrics service at all, and on one without part B's backtest.
func TestASignaturesBacktestSaysWhyItCannotRun(t *testing.T) {
	svc, _ := signatureService(nil) // the API's own reach: no metrics here
	srv, c, _, auditOut, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.Signatures = svc })
	e, err := svc.Create(context.Background(), "", apiSignatureForm, "ops@corp.example")
	if err != nil {
		t.Fatal(err)
	}
	base := srv.URL + "/api/v1/observability/signatures/" + e.Signature.ID
	if resp, got := send(t, c, http.MethodPost, base+"/backtests", `{"cluster":"local"}`); resp.StatusCode != http.StatusConflict || !strings.Contains(got, "reads no metrics") {
		t.Errorf("no metrics: %s %s", resp.Status, got)
	}
	if !strings.Contains(auditOut.String(), `"outcome":"failed"`) {
		t.Errorf("the failed backtest is not recorded:\n%s", auditOut.String())
	}
	bare := signatures.New(signatures.Options{Store: signatures.NewMemory()})
	srv2, c2, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.Signatures = bare })
	e2, _ := bare.Create(context.Background(), "", strings.Replace(apiSignatureForm, "notify: early-warnings\n", "", 1), "ops")
	resp, got := send(t, c2, http.MethodPost, srv2.URL+"/api/v1/observability/signatures/"+e2.Signature.ID+"/backtests", `{"cluster":"local"}`)
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(got, "cannot be run on this console yet") {
		t.Errorf("no backtest: %s %s", resp.Status, got)
	}
	if _, got := send(t, c2, http.MethodGet, srv2.URL+"/api/v1/observability/signatures/"+e2.Signature.ID, ""); detailOf(t, got).CanBacktest {
		t.Error("it says it can backtest")
	}
}
