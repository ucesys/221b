package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/fleets"
	"github.com/ucesys/221b/server/internal/metrics"
)

func stepOf(v SetupView, id string) SetupStep {
	for _, st := range v.Steps {
		if st.ID == id {
			return st
		}
	}
	return SetupStep{}
}

// Getting started (GS-01 to GS-05): every step is worked out from the
// console as it is, links to its screen, and can be dismissed and brought
// back by a SuperAdmin only, each change audited; the dismissals go into
// a backup and come back from one. The step Metrics (MX-39), third, opens
// with no source, is done once one passes its test, and opens again when
// it stops passing.
func TestGettingStarted(t *testing.T) {
	var opts *Options
	met := metrics.New(metrics.Options{Enabled: true})
	srv, ops, _, auditOut, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { opts, o.Metrics = o, met })
	viewer := signIn(t, srv, "viewer@corp.example")
	if r, _ := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/setup", ""); r.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer read Getting started: %d", r.StatusCode)
	}
	if r, _ := send(t, viewer, http.MethodPost, srv.URL+"/api/v1/setup/dismiss", `{"steps":["fleets"],"dismiss":true}`); r.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer dismissed a step: %d", r.StatusCode)
	}
	var v SetupView
	aiJSON(t, ops, http.MethodGet, srv.URL+"/api/v1/setup", "", 200, &v)
	if len(v.Steps) != 10 || v.Steps[0].ID != "signin" || v.Steps[2].ID != "metrics" || v.Steps[2].N != 3 || v.Steps[9].ID != "backup" || v.Complete {
		t.Fatalf("%+v", v)
	}
	for _, st := range v.Steps {
		if st.Link == "" || st.Where == "" || st.Why == "" || st.Detail == "" || !strings.HasPrefix(st.Docs, "docs/getting-started.md#") {
			t.Errorf("step %s is missing its words or its link: %+v", st.ID, st)
		}
	}
	// The chart's local users sign in; the cluster is connected; nothing
	// else is set up yet.
	if st := stepOf(v, "signin"); st.State != StepDone {
		t.Errorf("sign-in: %+v", st)
	}
	for _, id := range []string{"metrics", "provider", "agents", "knowledge", "jobs", "fleets", "hosts", "backup"} {
		if st := stepOf(v, id); st.State != StepOpen {
			t.Errorf("%s: %+v", id, st)
		}
	}
	if v.Next != "clusters" && v.Next != "metrics" {
		t.Errorf("next: %q", v.Next)
	}
	// Clusters are added on Administration › Clusters, not the home page (MX-59).
	if st := stepOf(v, "clusters"); st.Link != "#/admin/clusters" || st.Where != "Administration › Clusters" {
		t.Errorf("clusters: %+v", st)
	}
	// Metrics: the connected cluster has no source, and says so.
	if st := stepOf(v, "metrics"); st.State != StepOpen || st.Detail != "No cluster has a metrics source that passes its test yet. Here has none." ||
		st.Link != "#/admin/observability" || st.Where != "Administration › Observability › Metrics sources" || st.Docs != "docs/getting-started.md#3-metrics" {
		t.Errorf("metrics, with no source: %+v", st)
	}
	// A source saved and not tested is not enough; one whose test passed
	// is; one whose test then fails opens the step again, saying why.
	ctx := context.Background()
	src, err := met.Repo().Save(ctx, metrics.Source{Cluster: "local", Kind: metrics.KindProxy, Namespace: "monitoring", Service: "prometheus-server", Port: 80}, 0)
	if err != nil {
		t.Fatal(err)
	}
	metricsStep := func(want, detail string) {
		t.Helper()
		var v SetupView
		aiJSON(t, ops, http.MethodGet, srv.URL+"/api/v1/setup", "", 200, &v)
		if st := stepOf(v, "metrics"); st.State != want || st.Detail != detail {
			t.Fatalf("metrics: %+v", st)
		}
	}
	metricsStep(StepOpen, "No cluster has a metrics source that passes its test yet. Here has a source not tested yet.")
	if err := met.Repo().NoteTest(ctx, "local", src.Version, metrics.LastTest{OK: true}); err != nil {
		t.Fatal(err)
	}
	metricsStep(StepDone, "Here has a metrics source that passes its test.")
	if err := met.Repo().NoteTest(ctx, "local", src.Version, metrics.LastTest{FailedStep: metrics.StepAccess, Error: "Forbidden"}); err != nil {
		t.Fatal(err)
	}
	metricsStep(StepOpen, "No cluster has a metrics source that passes its test yet. Here has a Prometheus the console may not reach.")
	if err := met.Repo().NoteTest(ctx, "local", src.Version, metrics.LastTest{FailedStep: metrics.StepPrometheus, Error: "not Prometheus"}); err != nil {
		t.Fatal(err)
	}
	metricsStep(StepOpen, "No cluster has a metrics source that passes its test yet. Here has a source whose test fails.")
	// Dismissed, it shows dismissed while it is open, and done once done.
	aiJSON(t, ops, http.MethodPost, srv.URL+"/api/v1/setup/dismiss", `{"steps":["metrics"],"dismiss":true}`, 200, &v)
	if st := stepOf(v, "metrics"); st.State != StepDismissed {
		t.Fatalf("metrics dismissed: %+v", st)
	}
	if err := met.Repo().NoteTest(ctx, "local", src.Version, metrics.LastTest{OK: true}); err != nil {
		t.Fatal(err)
	}
	metricsStep(StepDone, "Here has a metrics source that passes its test.")
	aiJSON(t, ops, http.MethodPost, srv.URL+"/api/v1/setup/dismiss", `{"steps":["metrics"],"dismiss":false}`, 200, &v)
	// A fleet made ticks Fleets, once the view is read again.
	if _, err := opts.Settings.UpdateFleets(context.Background(), "local", []fleets.Fleet{{ID: "web", Name: "Web", Labels: []string{"role=web"}, Taints: []string{}}}); err != nil {
		t.Fatal(err)
	}
	opts = nil
	// A download is the first backup.
	if r, _ := send(t, ops, http.MethodGet, srv.URL+"/api/v1/admin/backup", ""); r.StatusCode != 200 {
		t.Fatalf("backup: %d", r.StatusCode)
	}
	// Dismissing answers the view at once; a step not there is refused.
	if r, _ := send(t, ops, http.MethodPost, srv.URL+"/api/v1/setup/dismiss", `{"steps":["nowhere"],"dismiss":true}`); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("an unknown step: %d", r.StatusCode)
	}
	aiJSON(t, ops, http.MethodPost, srv.URL+"/api/v1/setup/dismiss", `{"steps":["knowledge","jobs","fleets"],"dismiss":true}`, 200, &v)
	if st := stepOf(v, "knowledge"); st.State != StepDismissed || st.DismissedBy == "" || st.DismissedAt == nil {
		t.Fatalf("knowledge: %+v", st)
	}
	if st := stepOf(v, "fleets"); st.State != StepDone {
		t.Fatalf("a dismissed step that is done shows done: %+v", st)
	}
	if st := stepOf(v, "backup"); st.State != StepDone || !strings.Contains(st.Detail, "first downloaded") {
		t.Fatalf("backup: %+v", st)
	}
	if v.Dismissed != 2 {
		t.Fatalf("dismissed: %+v", v)
	}
	log := auditOut.String()
	if !strings.Contains(log, `"setup.dismiss"`) || !strings.Contains(log, "step 6, Knowledge: connect Mycroft's sources, dismissed") || strings.Count(log, `"setup.dismiss"`) != 5 {
		t.Fatalf("the audit log: %s", log)
	}
	v = SetupView{}
	aiJSON(t, ops, http.MethodPost, srv.URL+"/api/v1/setup/dismiss", `{"steps":["knowledge"],"dismiss":false}`, 200, &v)
	if st := stepOf(v, "knowledge"); st.State != StepOpen || st.DismissedBy != "" {
		t.Fatalf("brought back: %+v", st)
	}
	if !strings.Contains(auditOut.String(), "Knowledge: connect Mycroft's sources, brought back") {
		t.Fatal("bringing a step back is not audited")
	}
	// Sherlock reads the same steps in words.
	words := SetupText(v)
	if !strings.Contains(words, "Next: step") || !strings.Contains(words, "(#/admin/ai/knowledge)") || !strings.Contains(words, "6. Knowledge: connect Mycroft's sources: open.") {
		t.Fatalf("%s", words)
	}
	if b, _ := json.Marshal(v); strings.Contains(string(b), "correct horse") {
		t.Fatal("a secret in Getting started")
	}
}

// The backup part keeps the dismissals and the first backup, and a
// restore brings them back, dropping a step that is not one.
func TestGettingStartedBackupPart(t *testing.T) {
	srv, ops, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil)
	s := srv.Config.Handler.(*Server)
	var v SetupView
	aiJSON(t, ops, http.MethodPost, srv.URL+"/api/v1/setup/dismiss", `{"steps":["hosts"],"dismiss":true}`, 200, &v)
	ctx := context.Background()
	rec, _, err := s.loadSetup(ctx)
	if err != nil || rec.Dismissed["hosts"].By == "" {
		t.Fatalf("%+v %v", rec, err)
	}
	if err := s.changeSetup(ctx, func(r *setupRecord) bool { r.Dismissed = nil; return true }); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(setupRecord{Dismissed: map[string]setupMark{"hosts": rec.Dismissed["hosts"], "gone": rec.Dismissed["hosts"]}})
	for _, p := range s.backups.Parts() {
		if p.Name != "gettingStarted" {
			continue
		}
		n, err := p.Restore(ctx, raw, &backup.Env{})
		if err != nil || n != 1 {
			t.Fatalf("restored %d: %v", n, err)
		}
	}
	aiJSON(t, ops, http.MethodGet, srv.URL+"/api/v1/setup", "", 200, &v)
	if st := stepOf(v, "hosts"); st.State != StepDismissed {
		t.Fatalf("hosts: %+v", st)
	}
}

// Sherlock's setup skill (GS-07 to GS-10): a SuperAdmin's Sherlock reads
// Getting started with setup_status while a step is open, and answers
// what is next from it; a viewer's never gets the skill, and it ends once
// every step is done or dismissed.
func TestSherlockSetupSkill(t *testing.T) {
	srv, ops, fake, _, svc := aiSetup(t)
	var o aiOverview
	aiJSON(t, ops, http.MethodPut, srv.URL+"/api/v1/ai/agents/sherlock", `{"sherlockClusters":["local"]}`, 200, &o)
	var st sherlockStatus
	aiJSON(t, ops, http.MethodGet, srv.URL+"/api/v1/sherlock", "", 200, &st)
	if !st.Setup {
		t.Fatalf("the skill is off for a SuperAdmin with steps open: %+v", st)
	}
	fake.Reset()
	m := askAndRead(t, srv, ops, svc, "What's next?")
	if !strings.Contains(m.Text, "Next is step") || !strings.Contains(m.Text, "never into this chat") {
		t.Fatalf("the answer: %q", m.Text)
	}
	offered := func() bool {
		for _, req := range fake.Requests() {
			if strings.Contains(string(req), `"name":"setup_status"`) && strings.Contains(string(req), "Setting the console up.") {
				return true
			}
		}
		return false
	}
	if !offered() {
		t.Fatal("setup_status and the skill's instructions were not sent")
	}
	// A viewer's Sherlock has no skill.
	viewer := signIn(t, srv, "viewer@corp.example")
	st = sherlockStatus{}
	aiJSON(t, viewer, http.MethodGet, srv.URL+"/api/v1/sherlock", "", 200, &st)
	if st.Setup {
		t.Fatal("a viewer has the setup skill")
	}
	// Every step dismissed: the skill is gone.
	var v SetupView
	aiJSON(t, ops, http.MethodPost, srv.URL+"/api/v1/setup/dismiss", `{"steps":["signin","clusters","metrics","provider","agents","knowledge","jobs","fleets","hosts","backup"],"dismiss":true}`, 200, &v)
	if !v.Complete || v.Open != 0 {
		t.Fatalf("%+v", v)
	}
	st = sherlockStatus{}
	aiJSON(t, ops, http.MethodGet, srv.URL+"/api/v1/sherlock", "", 200, &st)
	if st.Setup {
		t.Fatal("the skill stayed on with every step done or dismissed")
	}
	aiJSON(t, ops, http.MethodPost, srv.URL+"/api/v1/sherlock/new", "", 200, nil)
	fake.Reset()
	askAndRead(t, srv, ops, svc, "Why is web/shop slow?")
	if offered() {
		t.Fatal("the skill was offered after setup ended")
	}
}

// The step Metrics (MX-39) where the chart turns metrics off, or the
// console offers none: open, saying why, and it can be dismissed.
func TestGettingStartedMetricsOff(t *testing.T) {
	for _, c := range []struct {
		met  *metrics.Service
		want string
	}{
		{metrics.New(metrics.Options{}), "Metrics are off in the chart (metrics.enabled)"},
		{nil, "Metrics are not offered by this console."},
	} {
		srv, ops, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.Metrics = c.met })
		var v SetupView
		aiJSON(t, ops, http.MethodGet, srv.URL+"/api/v1/setup", "", 200, &v)
		if st := stepOf(v, "metrics"); st.State != StepOpen || !strings.HasPrefix(st.Detail, c.want) {
			t.Fatalf("%+v", st)
		}
		aiJSON(t, ops, http.MethodPost, srv.URL+"/api/v1/setup/dismiss", `{"steps":["metrics"],"dismiss":true}`, 200, &v)
		if st := stepOf(v, "metrics"); st.State != StepDismissed {
			t.Fatalf("%+v", st)
		}
	}
}

// The chart's source is set by the chart and never saved, so no person
// tests it from its row: Getting started's step Metrics has the console
// test it itself, with its own account, and the step is done once it
// passes (MX-39). The result stands ten minutes on this replica.
func TestGettingStartedTestsTheChartsSource(t *testing.T) {
	rec := newPromRecorder(t)
	met := metrics.New(metrics.Options{Enabled: true, Chart: metrics.Source{Cluster: "local", Kind: metrics.KindDirect, Address: rec.srv.URL}})
	srv, ops, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.Metrics = met })
	var v SetupView
	aiJSON(t, ops, http.MethodGet, srv.URL+"/api/v1/setup", "", 200, &v)
	if st := stepOf(v, "metrics"); st.State != StepDone || st.Detail != "Here has a metrics source that passes its test." {
		t.Fatalf("the chart's source, tested by the console: %+v", st)
	}
	src, from, err := met.Effective(context.Background(), "local")
	if err != nil || from != metrics.FromChart || src.Test == nil || !src.Test.OK || src.Test.By != "the console" {
		t.Fatalf("the chart's source after the test: %s %+v %v", from, src.Test, err)
	}
	if len(rec.queries()) == 0 {
		t.Fatal("the store was not asked")
	}
	aiJSON(t, ops, http.MethodGet, srv.URL+"/api/v1/setup", "", 200, &v)
	if again := rec.queries(); len(again) != 0 {
		t.Errorf("the chart's source was tested again within ten minutes: %v", again)
	}
}
