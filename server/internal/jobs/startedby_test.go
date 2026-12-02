package jobs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// Runs' Started by (owner-5): ?trigger= keeps the runs a schedule, an
// event or a person started, and ?by=me the caller's own Run now or
// Rebuild now, matched by their sign-in subject, and by their label on a
// run from before the subject was kept. Who set the job's trigger counts
// for nothing ("Jobs I set" is gone), and the subject is never shown.
func TestRunsStartedByOwner5(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	at := func(n int) time.Time { return day1.Add(time.Duration(n) * time.Minute) }
	ann := Person{Subject: "oidc|ann", Email: "ann@example.com"}
	// Super Admin set the job; ann pressed Run now twice (once before the
	// subject was kept), bob once; a schedule and an alert started the rest.
	seeded := []Run{
		{ID: "run-6", Job: "test", Started: at(6), Status: StatusOK, Trigger: Trigger{Kind: TriggerManual, What: "Run now by bob@example.com", SetBy: "Super Admin", By: "bob@example.com", BySubject: "oidc|bob"}},
		{ID: "run-5", Job: "test", Started: at(5), Status: StatusOK, Trigger: Trigger{Kind: TriggerManual, What: "Rebuild now by ann@example.com", SetBy: "Super Admin", By: "ann@example.com", BySubject: "oidc|ann", Rebuild: true}},
		{ID: "run-4", Job: "test", Started: at(4), Status: StatusOK, Trigger: Trigger{Kind: TriggerEvent, What: "Alert NotReady on node/worker-3", SetBy: "ann@example.com", Event: EventAlert}},
		{ID: "run-3", Job: "test", Started: at(3), Status: StatusOK, Trigger: Trigger{Kind: TriggerSchedule, What: "Every day at 02:00, UTC", SetBy: "ann@example.com"}},
		{ID: "run-2", Job: "test", Started: at(2), Status: StatusOK, Trigger: Trigger{Kind: TriggerManual, What: "Run now by ann@example.com", SetBy: "Super Admin", By: "ann@example.com"}},
		// Someone else whose label was ann's, before the subject was kept, and
		// another person who now has ann's email: neither is ann by subject.
		{ID: "run-1", Job: "test", Started: at(1), Status: StatusOK, Trigger: Trigger{Kind: TriggerManual, What: "Run now by ann@example.com", SetBy: "Super Admin", By: "ann@example.com", BySubject: "oidc|someone-else"}},
	}
	if err := w.s.updateRuns(ctx, func(rec *runsRecord) error {
		rec.Runs, rec.Next = seeded, 7
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	caller := Caller{Person: ann, Read: true}
	mux := http.NewServeMux()
	for _, rt := range w.s.Routes(func(*http.Request) (Caller, bool) { return caller, true }) {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	get := func(path string) (int, string, []string) {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		var out runsView
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		var ids []string
		for _, r := range out.Runs {
			ids = append(ids, r.ID)
		}
		return rec.Code, rec.Body.String(), ids
	}
	for _, c := range []struct {
		query string
		want  []string
	}{
		{"", []string{"run-6", "run-5", "run-4", "run-3", "run-2", "run-1"}},
		// Me: ann's Rebuild now by her subject, and her Run now from before
		// by her label; not run-1, whose subject is another person's.
		{"?by=me", []string{"run-5", "run-2"}},
		{"?trigger=schedule", []string{"run-3"}},
		{"?trigger=event", []string{"run-4"}},
		{"?trigger=manual", []string{"run-6", "run-5", "run-2", "run-1"}},
		// "Jobs I set" is gone: ann set the schedule's and the alert's job
		// then, which keeps nothing, and the old ?mine=1 keeps every run.
		{"?mine=1", []string{"run-6", "run-5", "run-4", "run-3", "run-2", "run-1"}},
		{"?by=me&job=test", []string{"run-5", "run-2"}},
	} {
		code, body, ids := get("/api/v1/runs" + c.query)
		if code != http.StatusOK || !slices.Equal(ids, c.want) {
			t.Errorf("%s: %d %v, want %v", c.query, code, ids, c.want)
		}
		if strings.Contains(body, "oidc|") || strings.Contains(body, "bySubject") {
			t.Errorf("%s: the list shows a sign-in subject: %s", c.query, body)
		}
	}
	// ann signs in with another email: her runs since the subject was kept
	// are still hers; the one from before reads her old label.
	caller.Person = Person{Subject: "oidc|ann", Email: "ann@new.example"}
	if _, _, ids := get("/api/v1/runs?by=me"); !slices.Equal(ids, []string{"run-5"}) {
		t.Errorf("Me after a new email: %v", ids)
	}
	for _, q := range []string{"?trigger=person", "?by=ann@example.com"} {
		if code, _, _ := get("/api/v1/runs" + q); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", q, code)
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/runs/run-5", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "oidc|") {
		t.Errorf("a run shows its sign-in subject: %d %s", rec.Code, rec.Body.String())
	}
}

// Run now and Rebuild now record who pressed them, by label and sign-in
// subject, and the job's setter (owner-5).
func TestRunNowRecordsWhoPressedItOwner5(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	on(t, w.s, "test", Change{})
	if _, err := w.s.RunNow(ctx, "test", Person{Subject: "oidc|bob", Email: "bob@example.com"}); err != nil {
		t.Fatal(err)
	}
	w.s.Wait()
	r, err := w.s.GetRun(ctx, runs(t, w.s)[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if tr := r.Trigger; tr.Kind != TriggerManual || tr.By != "bob@example.com" || tr.BySubject != "oidc|bob" || tr.SetBy != "alice@example.com" {
		t.Fatalf("trigger: %+v", tr)
	}
	list, _, err := w.s.Runs(ctx, RunFilter{By: &Person{Subject: "oidc|bob", Email: "robert@example.com"}})
	if err != nil || len(list) != 1 {
		t.Fatalf("bob's runs by his subject: %v %v", list, err)
	}
}
