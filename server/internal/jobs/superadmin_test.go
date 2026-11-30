package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/schedule"
)

// What starts a run of a kind of SuperAdmins (Kind.SuperAdmin, owner-44)
// is theirs, whoever else may edit jobs: turning it on, also after a
// pause, its schedule, its clusters, what it does about a time missed or
// taken, and Run now. It is refused where the change is made, not only in
// the API, and audited. Another kind is as before.
func TestAKindOfSuperAdmins(t *testing.T) {
	w := setup(t)
	ran := make(chan struct{}, 10)
	w.kinds.Register(Kind{ID: "reads", Label: "Reads", SuperAdmin: true, Single: true, NoFindings: true, Schedulable: true, Rebuild: true,
		Default: When{Schedule: &schedule.Spec{Kind: schedule.Daily, At: "04:00"}},
		Run: func(context.Context, *RunEnv) (Outcome, error) {
			ran <- struct{}{}
			return Outcome{Report: "read"}, nil
		}})
	ctx := context.Background()
	if _, err := w.s.SaveSettings(ctx, Settings{Editors: []string{"viewer"}}, Person{Email: "ada@example.com"}); err != nil {
		t.Fatal(err)
	}
	editor := Caller{Person: Person{Email: "vic@example.com"}, Roles: []string{"viewer"}}
	admin := Caller{Person: Person{Email: "ada@example.com"}, Admin: true}
	caller := editor
	mux := http.NewServeMux()
	for _, rt := range w.s.Routes(func(*http.Request) (Caller, bool) { return caller, true }) {
		mux.HandleFunc(rt.Pattern, rt.Handler)
	}
	do := func(method, path, body string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	// The starts, as the API takes them: refused to the editor while the
	// job is off, and while it is on (but for turning it on).
	starts := []struct{ method, path, body, words string }{
		{"PUT", "/api/v1/jobs/reads", `{"on":true}`, "Only a SuperAdmin turns Reads on"},
		{"PUT", "/api/v1/jobs/reads", `{"when":{"schedule":{"kind":"daily","at":"05:00","timeZone":"UTC"}}}`, "Only a SuperAdmin sets when Reads runs"},
		{"PUT", "/api/v1/jobs/reads", `{"skipOverlap":false}`, "Only a SuperAdmin sets when Reads runs"},
		{"PUT", "/api/v1/jobs/reads", `{"catchUp":false}`, "Only a SuperAdmin sets when Reads runs"},
		{"PUT", "/api/v1/jobs/reads", `{"clusters":["prod"]}`, "Only a SuperAdmin sets the clusters Reads covers"},
		{"POST", "/api/v1/jobs/reads/run", ``, "Only a SuperAdmin runs Reads"},
		{"POST", "/api/v1/jobs/reads/rebuild", ``, "Only a SuperAdmin runs Reads"},
	}
	refused := func(state string, from int) {
		t.Helper()
		for _, x := range starts[from:] {
			w.audit.Reset()
			code, out := do(x.method, x.path, x.body)
			if msg, _ := out["error"].(string); code != http.StatusForbidden || !strings.HasPrefix(msg, x.words) {
				t.Errorf("%s, %s %s %s: %d %v", state, x.method, x.path, x.body, code, out)
			}
			if got := w.audit.String(); !strings.Contains(got, `"outcome":"denied"`) || !strings.Contains(got, "vic@example.com") || !strings.Contains(got, x.words) {
				t.Errorf("%s, %s %s: audit %s", state, x.path, x.body, got)
			}
		}
	}
	refused("off", 0)
	// What the page sends with a new name, the rest as it is, is taken.
	same := `"when":{"schedule":{"kind":"daily","at":"04:00","timeZone":"UTC"}},"clusters":[],"budget":{},"skipOverlap":true,"catchUp":true`
	if code, out := do("PUT", "/api/v1/jobs/reads", `{"name":"Nightly reads",`+same+`}`); code != http.StatusOK || out["label"] != "Nightly reads" || out["superAdmin"] != true {
		t.Fatalf("an editor's new name: %d %v", code, out)
	}
	caller = admin
	if code, out := do("PUT", "/api/v1/jobs/reads", `{"on":true}`); code != http.StatusOK || out["on"] != true {
		t.Fatalf("a SuperAdmin turns it on: %d %v", code, out)
	}
	if code, out := do("PUT", "/api/v1/jobs/reads", `{"clusters":["prod"],"catchUp":false}`); code != http.StatusOK {
		t.Fatalf("a SuperAdmin sets its clusters: %d %v", code, out)
	}
	if code, out := do("PUT", "/api/v1/jobs/reads", `{"clusters":[],"catchUp":true}`); code != http.StatusOK {
		t.Fatalf("a SuperAdmin sets its clusters again: %d %v", code, out)
	}
	if code, out := do("POST", "/api/v1/jobs/reads/run", ""); code != http.StatusAccepted {
		t.Fatalf("a SuperAdmin runs it: %d %v", code, out)
	}
	<-ran
	w.s.Wait()
	caller = editor
	refused("on", 1)
	// Saying on again to a job that is on, and pausing it, are an editor's.
	if code, out := do("PUT", "/api/v1/jobs/reads", `{"on":true}`); code != http.StatusOK {
		t.Errorf("on, as it is: %d %v", code, out)
	}
	if code, out := do("PUT", "/api/v1/jobs/reads", `{"on":false}`); code != http.StatusOK || out["on"] != false {
		t.Errorf("an editor pauses it: %d %v", code, out)
	}
	refused("paused", 0)
	// A request cannot say that its caller is one.
	if code, _ := do("PUT", "/api/v1/jobs/reads", `{"on":true,"superAdmin":true}`); code != http.StatusBadRequest {
		t.Errorf("a request that says so: %d", code)
	}

	// The service itself, whoever calls it: the console's own starts too.
	for name, f := range map[string]func() error{
		"SetOn": func() error {
			return w.s.SetOn(ctx, "reads", true, Person{Subject: "221b", Name: "221b"}, "why")
		},
		"Start":      func() error { _, err := w.s.Start(ctx, "reads", "a source added", editor.Person); return err },
		"RunNow":     func() error { _, err := w.s.RunNow(ctx, "reads", editor.Person); return err },
		"RebuildNow": func() error { _, err := w.s.RebuildNow(ctx, "reads", editor.Person); return err },
	} {
		if err := f(); !errors.Is(err, ErrDenied) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if v, _ := w.s.Get(ctx, "reads"); v.On {
		t.Error("it was turned on")
	}
	w.s.Wait()
	if len(ran) != 0 || len(runs(t, w.s)) != 1 {
		t.Errorf("%d runs more", len(ran))
	}
	// Another kind's job is a job editor's, as before.
	if code, out := do("PUT", "/api/v1/jobs/test", `{"on":true,"clusters":["prod"]}`); code != http.StatusOK || out["superAdmin"] != nil {
		t.Errorf("another kind: %d %v", code, out)
	}
}
