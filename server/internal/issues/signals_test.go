package issues

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The alerts attached to a case and its correlation key (CF-117) name the
// cluster, the namespace and the pod or node: a reporter, a follower and
// a contact of its service never see them (CU-01, IS-22), not in the
// report, not in a list row, and not over the issue API. An operator does.
func TestAReporterSeesNoAlertsNorCorrelationKey(t *testing.T) {
	f := newFixture(t, Options{})
	seed(t, f)
	rec, err := f.s.Submit(ctx, alice, Submission{Text: "the shop is down"})
	if err != nil {
		t.Fatal(err)
	}
	n := rec.Report.Number
	if err := f.s.Batch(ctx, func(tx *Tx) error {
		r, err := tx.Case(n)
		if err != nil {
			return err
		}
		r.CorrelationKey = NodeKey("prod", "r620-worker")
		AttachSignal(r, Signal{Cluster: "prod", Key: "pod:shop/app-3", Name: "Pod status Unknown: node r620-worker stopped reporting", Object: "shop/Pod/app-3",
			ByKey: "system:alert-net", By: "The console (alert safety net)", Why: "same node"}, tx.Now())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Watch(ctx, carol, n, true); err != nil {
		t.Fatal(err)
	}
	who := alice
	h := f.s.Handler(func(*http.Request) (Caller, bool) { return who, true })
	get := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	hidden := []string{"r620-worker", "app-3", "prod", `"signals"`, `"correlationKey"`, "alert-net"}
	for _, c := range []Caller{alice, carol} {
		who = c
		for _, path := range []string{"/api/issues/v1/reports/1", "/api/issues/v1/reports", "/api/issues/v1/reports?scope=all"} {
			body := get(path)
			for _, s := range hidden {
				if strings.Contains(body, s) {
					t.Errorf("%s reads %q in %s: %s", c.ID, s, path, body)
				}
			}
		}
	}
	who = operator
	if body := get("/api/issues/v1/reports/1"); !strings.Contains(body, `"correlationKey":"node:prod/r620-worker"`) || !strings.Contains(body, `"key":"pod:shop/app-3"`) {
		t.Errorf("an operator reads %s", body)
	}
}

// A list row names a case's alerts by their cluster and key alone, as the
// index keeps them: with no made-up time (issues#11). The report itself
// gives each with when it was attached.
func TestAListRowsAlertsHaveNoMadeUpTime(t *testing.T) {
	f := newFixture(t, Options{})
	rec, err := f.s.Submit(ctx, alice, Submission{Text: "the shop is down"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Batch(ctx, func(tx *Tx) error {
		r, err := tx.Case(rec.Report.Number)
		if err != nil {
			return err
		}
		AttachSignal(r, Signal{Cluster: "prod", Key: "pod:shop/web-1", Why: "same node"}, tx.Now())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h := f.s.Handler(func(*http.Request) (Caller, bool) { return operator, true })
	get := func(path string) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Body.String()
	}
	if body := get("/api/issues/v1/reports?scope=all"); strings.Contains(body, "0001-01-01") || !strings.Contains(body, `"signals":[{"cluster":"prod","key":"pod:shop/web-1"}]`) {
		t.Errorf("the list row %s", body)
	}
	if body := get("/api/issues/v1/reports/1"); !strings.Contains(body, `"at":"2026-11-05T09:00:00Z"`) {
		t.Errorf("the report %s", body)
	}
}
