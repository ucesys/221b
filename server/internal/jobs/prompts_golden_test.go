package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/ai/prompttest"
)

// The tasks of the nightly audit, the alert diagnosis and the daily
// digest, as their runs give them to the agents with sample data, are
// kept in the golden directory (P-3).
func TestGoldenPrompts(t *testing.T) {
	w := setup(t)
	w.s.SetRouter(&fakeRouter{})
	w.s.o.Alerts = func(context.Context) []Alert {
		return []Alert{{Cluster: "local", Kind: "pods", Severity: SeverityError, Name: "web-0", Namespace: "shop", Status: "CrashLoopBackOff", Reason: "BackOff", Message: "Back-off restarting failed container web",
			Began: time.Date(2026, 11, 6, 9, 42, 30, 0, time.UTC)}}
	}
	w.s.RegisterBuiltins()
	w.agents.text = "Fine.\n\n```json\n{\"findings\": []}\n```"
	ctx := context.Background()
	for _, kind := range []string{KindAudit, KindAlert, KindDigest} {
		on(t, w.s, kind, Change{Clusters: &[]string{"local"}})
		if _, err := w.s.RunNow(ctx, kind, Person{Email: "bob"}); err != nil {
			t.Fatal(err)
		}
		w.s.Wait()
		w.agents.mu.Lock()
		task := w.agents.calls[len(w.agents.calls)-1].Task
		w.agents.mu.Unlock()
		prompttest.Check(t, "job."+kind, task)
	}
	// The AI judge's question on a metric, Wiggins' in one call with no
	// tools (after M3).
	prompttest.Check(t, "job.metric-verdict", VerdictSystem+"\n\n"+verdictTask(Alert{Name: "minio_heal_objects_errors_total", Reason: "counter", Message: "Number of objects whose heal failed."}, "lakehouse-prod"))
}

// The test cases that ship for the alert diagnosis ask as the job does
// (PT, step 2).
func TestTheShippedCasesAskAsTheJobsDo(t *testing.T) {
	for id, a := range map[string]Alert{
		"base-troubleshooter-alert-1": {Kind: "pods", Severity: SeverityError, Namespace: "shop", Name: "orders-5b7d9c-kx2lm", Status: "CrashLoopBackOff", Reason: "BackOff", Message: "Back-off restarting failed container orders", Began: time.Date(2026, 11, 20, 9, 14, 0, 0, time.UTC)},
		"base-troubleshooter-alert-2": {Kind: "nodes", Severity: SeverityError, Name: "worker-3", Status: "NotReady", Reason: "NodeStatusUnknown", Message: "Kubelet stopped posting node status.", Began: time.Date(2026, 11, 20, 1, 1, 32, 0, time.UTC)},
	} {
		a.Cluster = "local"
		w := setup(t)
		w.s.o.Alerts = func(context.Context) []Alert { return []Alert{a} }
		w.s.RegisterBuiltins()
		w.agents.text = "Fine.\n\n```json\n{\"findings\": []}\n```"
		on(t, w.s, KindAlert, Change{Clusters: &[]string{"local"}})
		if _, err := w.s.RunNow(context.Background(), KindAlert, Person{Email: "bob"}); err != nil {
			t.Fatal(err)
		}
		w.s.Wait()
		w.agents.mu.Lock()
		task := w.agents.calls[len(w.agents.calls)-1].Task
		w.agents.mu.Unlock()
		prompttest.Case(t, id, task)
	}
}

// The one that ships for the nightly audit asks as the job does.
func TestTheShippedCaseAsksAsTheAuditDoes(t *testing.T) {
	w := setup(t)
	w.s.RegisterBuiltins()
	w.agents.text = "Fine.\n\n```json\n{\"findings\": []}\n```"
	on(t, w.s, KindAudit, Change{Clusters: &[]string{"local"}})
	if _, err := w.s.RunNow(context.Background(), KindAudit, Person{Email: "bob"}); err != nil {
		t.Fatal(err)
	}
	w.s.Wait()
	w.agents.mu.Lock()
	defer w.agents.mu.Unlock()
	prompttest.Case(t, "base-auditor-nightly-1", w.agents.calls[len(w.agents.calls)-1].Task)
}
