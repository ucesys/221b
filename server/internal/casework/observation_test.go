package casework

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The case of an anomaly or a trend (Phase 14 M3, MX-24) ---

var (
	engineExecutors = firetest.Object{Cluster: "prod", Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}
	engineExecutor2 = firetest.Object{Cluster: "prod", Kind: "Pod", Namespace: "analytics", Name: "engine-executor-2", Node: "w-07", WorkloadKind: "StatefulSet", WorkloadName: "engine-executor"}
)

func leakTrend(key, severity string, objects ...firetest.Object) ObservationInput {
	return ObservationInput{Cluster: "prod", Key: key, Check: "workload.memory-floor", Title: "Memory floor rising toward the limit", Kind: stats.FindingTrendToLimit,
		Severity: severity, Sentence: "engine-executor: the memory floor rises 0.6 GiB an hour, and reaches the 8 GiB limit in 5 to 7 hours.",
		Basis: "6 of 6 periods rising; trend test passed, p 0.003; the same slope on every replica.", Checks: []string{"The executors' heap settings", "What the release of 09:12 changed"},
		Objects: objects, Began: time.Date(2026, 11, 6, 9, 12, 0, 0, time.UTC)}
}

// A trend with no case open on its objects opens one as it is raised
// (decision 20): as Lestrade (no AI), P2 for a warning, about its first
// object, saying what was found, on what basis and what to check; the
// same trend again is held by its case, and once it is an error its case
// is P1. An anomaly's case is of type performance, a trend's capacity.
func TestATrendOpensItsCase(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	in := leakTrend("trend:prod/0a1", "warning", engineExecutors)
	id, n, joined, err := w.svc.OpenForObservation(ctx, in)
	if err != nil || joined || id != "C-1" || n != 1 {
		t.Fatalf("opened %s %d joined %v: %v", id, n, joined, err)
	}
	c := w.get(t, id)
	if c.Priority != 2 || c.Type != issues.TypeCapacity || !c.Status.Open() || c.Resource != "analytics/StatefulSet/engine-executor" {
		t.Errorf("the case: P%d %s %s about %q", c.Priority, c.Type, c.Status, c.Resource)
	}
	if c.Title != "Trend: Memory floor rising toward the limit (analytics/StatefulSet/engine-executor)" {
		t.Errorf("the title: %q", c.Title)
	}
	for _, want := range []string{in.Sentence, in.Basis, "1. The executors' heap settings", "workload.memory-floor", "no AI", "Began 2026-11-06 09:12 UTC"} {
		if !strings.Contains(c.Detail, want) {
			t.Errorf("the detail lacks %q:\n%s", want, c.Detail)
		}
	}
	if !strings.Contains(w.audit.String(), `"name":"Lestrade (no AI)"`) {
		t.Errorf("the audit log does not say Lestrade opened it: %s", w.audit.String())
	}
	// The same trend again, now an error: its case holds it, as P1.
	in.Severity = "error"
	if id2, n2, joined, err := w.svc.OpenForObservation(ctx, in); err != nil || !joined || id2 != id || n2 != n {
		t.Fatalf("the same trend again: %s %v %v", id2, joined, err)
	}
	c = w.get(t, id)
	if c.Priority != 1 || len(c.Signals) != 0 {
		t.Errorf("an error's case: P%d, signals %+v", c.Priority, c.Signals)
	}
	if !strings.Contains(eventText(c), "P1:") {
		t.Errorf("the history does not say it is P1 now: %s", eventText(c))
	}
	// An anomaly with no case and an error opens a P1 of type performance.
	a := leakTrend("anomaly:prod/0b2", "error", firetest.Object{Cluster: "prod", Kind: "Node", Name: "w-09", Node: "w-09"})
	id3, _, _, err := w.svc.OpenForObservation(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if c := w.get(t, id3); c.Priority != 1 || c.Type != issues.TypePerformance || c.Resource != "Node/w-09" || !strings.HasPrefix(c.Title, "Anomaly: ") {
		t.Errorf("an anomaly's case: P%d %s %q %q", c.Priority, c.Type, c.Resource, c.Title)
	}
	if _, _, _, err := w.svc.OpenForObservation(ctx, ObservationInput{Cluster: "prod", Key: "trend:prod/0c3"}); err == nil {
		t.Error("a trend about nothing opened a case")
	}
}

func eventText(v View) string {
	var b strings.Builder
	for _, e := range v.History {
		b.WriteString(e.What + "\n")
	}
	return b.String()
}

// An anomaly joins the case open on its object, on its workload or on its
// node as its evidence (decision 19), a row of the case's signals, and
// opens nothing; with none open JoinOpen joins nothing, and a closed case
// takes nothing.
func TestAnAnomalyJoinsTheCaseOnItsObjectWorkloadOrNode(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	if id, joined, err := w.svc.JoinOpen(ctx, leakTrend("anomaly:prod/1a", "warning", engineExecutor2)); err != nil || joined || id != "" {
		t.Fatalf("no case open: %q %v %v", id, joined, err)
	}
	// On its workload.
	wl, err := w.svc.Create(ctx, NewCase{Title: "The executors are slow", Cluster: "prod", Resource: "analytics/StatefulSet/engine-executor"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	id, joined, err := w.svc.JoinOpen(ctx, leakTrend("anomaly:prod/1b", "warning", engineExecutor2))
	if err != nil || !joined || id != wl.ID {
		t.Fatalf("the workload's case: %s %v %v", id, joined, err)
	}
	c := w.get(t, wl.ID)
	if len(c.Signals) != 1 || c.Signals[0].Key != "anomaly:prod/1b" || c.Signals[0].Why != "an anomaly "+obsWhyWorkload || c.Signals[0].By != ewCaller.Name || c.Signals[0].Object != "analytics/Pod/engine-executor-2" {
		t.Fatalf("the workload's case holds %+v", c.Signals)
	}
	// The same anomaly again is held, not added twice.
	if id, joined, err := w.svc.JoinOpen(ctx, leakTrend("anomaly:prod/1b", "warning", engineExecutor2)); err != nil || !joined || id != wl.ID {
		t.Fatalf("again: %s %v %v", id, joined, err)
	}
	if c := w.get(t, wl.ID); len(c.Signals) != 1 {
		t.Errorf("held twice: %+v", c.Signals)
	}
	// On its object, before its workload.
	pod, err := w.svc.Create(ctx, NewCase{Title: "executor-2 restarts", Cluster: "prod", Resource: "analytics/Pod/engine-executor-2"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	if id, _, err := w.svc.JoinOpen(ctx, leakTrend("anomaly:prod/1c", "warning", engineExecutor2)); err != nil || id != pod.ID {
		t.Fatalf("the object's case: %s %v", id, err)
	}
	if c := w.get(t, pod.ID); len(c.Signals) != 1 || c.Signals[0].Why != "an anomaly "+obsWhyObject {
		t.Errorf("the object's case holds %+v", c.Signals)
	}
	// On its node, for an object of another workload there.
	node, err := w.svc.Create(ctx, NewCase{Title: "w-07 is short of memory", Cluster: "prod", Resource: "Node/w-07"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	other := firetest.Object{Cluster: "prod", Kind: "Pod", Namespace: "batch", Name: "loader-0", Node: "w-07", WorkloadKind: "StatefulSet", WorkloadName: "loader"}
	tr := leakTrend("trend:prod/1d", "warning", other)
	if id, n, joined, err := w.svc.OpenForObservation(ctx, tr); err != nil || !joined || id != node.ID || n != node.Number {
		t.Fatalf("the node's case: %s %v %v", id, joined, err)
	}
	if c := w.get(t, node.ID); len(c.Signals) != 1 || c.Signals[0].Why != "a trend "+obsWhyNode {
		t.Errorf("the node's case holds %+v", c.Signals)
	}
	// Another cluster's case on the same names takes nothing.
	elsewhere := leakTrend("trend:local/1e", "warning", firetest.Object{Cluster: "local", Kind: "Node", Name: "w-07", Node: "w-07"})
	elsewhere.Cluster = "local"
	if id, joined, err := w.svc.JoinOpen(ctx, elsewhere); err != nil || joined {
		t.Errorf("another cluster's: %s %v %v", id, joined, err)
	}
	// A closed case takes nothing.
	if _, err := w.svc.Close(ctx, node.ID, CloseInput{Outcome: issues.OutcomeNoAction, Explanation: "Memory added."}, olivia); err != nil {
		t.Fatal(err)
	}
	if id, joined, err := w.svc.JoinOpen(ctx, leakTrend("anomaly:prod/1f", "warning", other)); err != nil || joined {
		t.Errorf("after the node's case closed: %s %v %v", id, joined, err)
	}
}

// The spans of the cases open on an object, its workload or its node are
// what a profile leaves out (decision 14), each clipped to the window and
// named by its case.
func TestTheSpansOfTheCasesOnTheObjects(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	opened := w.now
	wl, err := w.svc.Create(ctx, NewCase{Title: "The executors are slow", Cluster: "prod", Resource: "analytics/StatefulSet/engine-executor"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Create(ctx, NewCase{Title: "Another workload", Cluster: "prod", Resource: "batch/StatefulSet/loader"}, olivia); err != nil {
		t.Fatal(err)
	}
	w.now = w.now.Add(3 * time.Hour)
	if _, err := w.svc.Close(ctx, wl.ID, CloseInput{Outcome: issues.OutcomeNoAction, Explanation: "Load passed."}, olivia); err != nil {
		t.Fatal(err)
	}
	node, err := w.svc.Create(ctx, NewCase{Title: "w-07", Cluster: "prod", Resource: "Node/w-07"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	from, to := opened.Add(-time.Hour), w.now.Add(time.Hour)
	spans, err := w.svc.Spans(ctx, "prod", []firetest.Object{engineExecutor2}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(spans) != 2 || spans[0].Ref != wl.ID || !spans[0].From.Equal(opened) || !spans[0].To.Equal(opened.Add(3*time.Hour)) || spans[0].Reason != stats.SpanCase ||
		spans[1].Ref != node.ID || !spans[1].To.Equal(to) {
		t.Fatalf("spans: %+v", spans)
	}
	if spans, _ := w.svc.Spans(ctx, "local", []firetest.Object{engineExecutor2}, from, to); len(spans) != 0 {
		t.Errorf("another cluster: %+v", spans)
	}
	if spans, _ := w.svc.Spans(ctx, "prod", []firetest.Object{engineExecutor2}, to.Add(time.Hour), to.Add(2*time.Hour)); len(spans) != 1 || spans[0].Ref != node.ID {
		t.Errorf("a later window: %+v", spans)
	}
}
