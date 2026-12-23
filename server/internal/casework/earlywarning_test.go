package casework

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/issues"
)

// --- The case of an early warning (Phase 14 M2, MX-23) ---

func fabricDrop(key string, objects ...firetest.Object) EarlyWarningInput {
	return EarlyWarningInput{Cluster: "prod", Key: key, Check: "engine.fabric-drop", Title: "Fabric connection drop between executors",
		Severity: "error", Sentence: "executor-3: fabric drops went from 0 to 3 at 14:02.", Basis: "The author's stated figure is 80%.",
		Checks: []string{"The executor's node: network errors and drops", "Other executors on the same node"}, Objects: objects,
		Began: time.Date(2026, 11, 6, 9, 58, 0, 0, time.UTC)}
}

var (
	executor3 = firetest.Object{Cluster: "prod", Kind: "Pod", Namespace: "analytics", Name: "executor-3", Node: "w-02", WorkloadKind: "StatefulSet", WorkloadName: "executor"}
	executor4 = firetest.Object{Cluster: "prod", Kind: "Pod", Namespace: "analytics", Name: "executor-4", Node: "w-03", WorkloadKind: "StatefulSet", WorkloadName: "executor"}
	executor2 = firetest.Object{Cluster: "prod", Kind: "Pod", Namespace: "analytics", Name: "executor-2", Node: "w-02", WorkloadKind: "StatefulSet", WorkloadName: "executor"}
)

// A warning with no case open on its objects or their nodes opens one: as
// Lestrade (no AI), P1 for a signature of severity error, about its first
// object, saying what happened, what it has meant and what to check; the
// same warning again joins it, as nothing new.
func TestAnEarlyWarningOpensItsCase(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	in := fabricDrop("early-warning:prod/01a2", executor3, executor4)
	id, n, joined, err := w.svc.OpenForEarlyWarning(ctx, in)
	if err != nil || joined || id != "C-1" || n != 1 {
		t.Fatalf("opened %s %d joined %v: %v", id, n, joined, err)
	}
	c := w.get(t, id)
	if c.Priority != 1 || c.Type != issues.TypeAvailability || !c.Status.Open() {
		t.Errorf("the case: P%d %s %s", c.Priority, c.Type, c.Status)
	}
	if c.Title != "Early warning: Fabric connection drop between executors (analytics/Pod/executor-3)" || c.Resource != "analytics/Pod/executor-3" {
		t.Errorf("the case is %q about %q", c.Title, c.Resource)
	}
	for _, want := range []string{in.Sentence, in.Basis, "1. The executor's node", "analytics/Pod/executor-4 on node w-03", "engine.fabric-drop"} {
		if !strings.Contains(c.Detail, want) {
			t.Errorf("the detail lacks %q:\n%s", want, c.Detail)
		}
	}
	if !strings.Contains(w.audit.String(), `"name":"Lestrade (no AI)"`) || !strings.Contains(w.audit.String(), `"action":"case.create"`) {
		t.Errorf("the audit log does not say Lestrade opened it, with no AI: %s", w.audit.String())
	}
	// The issue it reports is recorded under the caller's name, the case
	// under ewWho's: Activity lists one actor, not two.
	if ewCaller.Person.Name != ewWho.Name {
		t.Errorf("the issue names Lestrade %q, the case %q", ewCaller.Person.Name, ewWho.Name)
	}
	// The same warning again: its case holds it.
	if id2, n2, joined, err := w.svc.OpenForEarlyWarning(ctx, in); err != nil || !joined || id2 != id || n2 != n {
		t.Fatalf("the same warning again: %s %v %v", id2, joined, err)
	}
	// A warning of severity warning is P2.
	in2 := fabricDrop("early-warning:prod/01a3", firetest.Object{Cluster: "prod", Kind: "Node", Name: "w-09", Node: "w-09"})
	in2.Severity = "warning"
	id3, _, _, err := w.svc.OpenForEarlyWarning(ctx, in2)
	if err != nil {
		t.Fatal(err)
	}
	if c := w.get(t, id3); c.Priority != 2 || c.Resource != "Node/w-09" {
		t.Errorf("a warning's case: P%d about %q", c.Priority, c.Resource)
	}
}

// A case open on the warning's object takes it as its evidence; so does
// one open on its node. Nothing new opens.
func TestAnEarlyWarningJoinsTheCaseOnItsObjectOrItsNode(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	pod, err := w.svc.Create(ctx, NewCase{Title: "executor-3 is slow", Cluster: "prod", Resource: "analytics/Pod/executor-3"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	id, _, joined, err := w.svc.OpenForEarlyWarning(ctx, fabricDrop("early-warning:prod/01b1", executor3))
	if err != nil || !joined || id != pod.ID {
		t.Fatalf("joined %s %v: %v", id, joined, err)
	}
	c := w.get(t, pod.ID)
	if len(c.Signals) != 1 || c.Signals[0].Key != "early-warning:prod/01b1" || c.Signals[0].Object != "analytics/Pod/executor-3" || c.Signals[0].Why != ewWhyObject {
		t.Fatalf("the object's case holds %+v", c.Signals)
	}
	node, err := w.svc.Create(ctx, NewCase{Title: "w-02 drops packets", Cluster: "prod", Resource: "Node/w-02"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	id, _, joined, err = w.svc.OpenForEarlyWarning(ctx, fabricDrop("early-warning:prod/01b2", executor2))
	if err != nil || !joined || id != node.ID {
		t.Fatalf("joined %s %v: %v", id, joined, err)
	}
	c = w.get(t, node.ID)
	if len(c.Signals) != 1 || c.Signals[0].Why != ewWhyNode || c.Signals[0].By != ewCaller.Name {
		t.Fatalf("the node's case holds %+v", c.Signals)
	}
	// One on another node and another object opens its own.
	if id, _, joined, err := w.svc.OpenForEarlyWarning(ctx, fabricDrop("early-warning:prod/01b3", executor4)); err != nil || joined || id == pod.ID || id == node.ID {
		t.Fatalf("another object: %s %v %v", id, joined, err)
	}
	// A closed case takes nothing.
	if _, err := w.svc.Close(ctx, node.ID, CloseInput{Outcome: issues.OutcomeNoAction, Explanation: "Cable replaced."}, olivia); err != nil {
		t.Fatal(err)
	}
	if id, _, joined, err := w.svc.OpenForEarlyWarning(ctx, fabricDrop("early-warning:prod/01b4", executor2)); err != nil || joined || id == node.ID {
		t.Fatalf("after the node's case closed: %s %v %v", id, joined, err)
	}
}

// A signature that is a known issue records each of its warnings on it:
// the case is created closed as the known issue (MX-25). One that is no
// more opens a case of its own.
func TestAnEarlyWarningOfAKnownIssueIsRecordedOnIt(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	src, err := w.svc.Create(ctx, NewCase{Title: "fabric drops on the old switch", Cluster: "prod", Resource: "Node/w-05"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Known(ctx, src.ID, KnownLink{Create: &NewKnown{Title: "The old switch drops"}}, olivia); err != nil {
		t.Fatal(err)
	}
	ki := w.get(t, src.ID).KnownIssue
	if ki == "" {
		t.Fatal("no known issue")
	}
	in := fabricDrop("early-warning:prod/01c1", executor3)
	in.KnownIssue = ki
	id, _, joined, err := w.svc.OpenForEarlyWarning(ctx, in)
	if err != nil || joined {
		t.Fatalf("%s %v %v", id, joined, err)
	}
	if c := w.get(t, id); c.Status.Open() || c.Outcome != issues.OutcomeKnownIssue || c.KnownIssue != ki {
		t.Fatalf("the warning's case: %s %s %q", c.Status, c.Outcome, c.KnownIssue)
	}
	in = fabricDrop("early-warning:prod/01c2", executor4)
	in.KnownIssue = "KI-404"
	id, _, _, err = w.svc.OpenForEarlyWarning(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if c := w.get(t, id); !c.Status.Open() || c.KnownIssue != "" {
		t.Fatalf("a known issue that is no more: %s %q", c.Status, c.KnownIssue)
	}
}

// A warning names its cluster, its key and an object.
func TestAnEarlyWarningWithoutItsObjectsIsRefused(t *testing.T) {
	w := setup(t)
	if _, _, _, err := w.svc.OpenForEarlyWarning(context.Background(), fabricDrop("early-warning:prod/01d1")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no object: %v", err)
	}
	in := fabricDrop("", executor3)
	if _, _, _, err := w.svc.OpenForEarlyWarning(context.Background(), in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no key: %v", err)
	}
}
