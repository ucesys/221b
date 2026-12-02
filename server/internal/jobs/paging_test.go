package jobs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// owner-4: the runs are paged on the server. The Runs tab asked for the
// newest 200 of the 400 kept, so runs 201 to 400 could not be reached;
// ?offset= now gives the runs past a page, newest first in one order, and
// total counts every run the filters keep. A client that sends no offset
// reads the newest, as before.
func TestRunsArePagedWithAnOffset(t *testing.T) {
	w := setup(t)
	on(t, w.s, "test", Change{})
	ctx := context.Background()
	for range 7 {
		if _, err := w.s.RunNow(ctx, "test", Person{Email: "bob"}); err != nil {
			t.Fatal(err)
		}
		w.s.Wait()
	}
	caller := Caller{Person: Person{Email: "sv@example.com"}, Roles: []string{"superViewer"}, Read: true}
	mux := http.NewServeMux()
	for _, rt := range w.s.Routes(func(*http.Request) (Caller, bool) { return caller, true }) {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	page := func(path string) (string, int) {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		var v runsView
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, len(v.Runs))
		for i, r := range v.Runs {
			ids[i] = r.ID
		}
		return strings.Join(ids, ","), v.Total
	}
	var got []string
	for _, p := range []string{"/api/v1/runs?limit=3", "/api/v1/runs?limit=3&offset=3", "/api/v1/runs?limit=3&offset=6"} {
		ids, total := page(p)
		if total != 7 {
			t.Fatalf("%s: total %d", p, total)
		}
		got = append(got, ids)
	}
	if s := strings.Join(got, "|"); s != "run-7,run-6,run-5|run-4,run-3,run-2|run-1" {
		t.Fatalf("the pages: %s", s)
	}
	// A job's own runs page the same way.
	if ids, total := page("/api/v1/jobs/test/runs?limit=2&offset=5"); ids != "run-2,run-1" || total != 7 {
		t.Fatalf("the job's runs: %s of %d", ids, total)
	}
	// Past the end: none, with the total.
	if ids, total := page("/api/v1/runs?offset=40"); ids != "" || total != 7 {
		t.Fatalf("past the end: %q of %d", ids, total)
	}
	// A bad offset reads from the first.
	if ids, _ := page("/api/v1/runs?limit=1&offset=-3"); ids != "run-7" {
		t.Fatalf("a bad offset: %s", ids)
	}
}
