package jobs

import (
	"context"
	"testing"

	"github.com/ucesys/221b/server/internal/schedule"
)

// A watch shown as a job (Lestrade, Phase 14 M2, MX-21) asks whether its
// job is on for a cluster before it looks at it: on by its kind until
// someone pauses it, for the clusters the job covers; and the job's row
// and the kinds' list carry its badge, "no AI".
func TestKindOnFollowsTheJobAndItsClusters(t *testing.T) {
	w := setup(t)
	w.kinds.Register(Kind{ID: "watch", Label: "Watch", On: true, NoFindings: true, Badge: "no AI",
		Default: When{Schedule: &schedule.Spec{Kind: schedule.Daily, At: "00:05"}}, Schedulable: true,
		Run: func(context.Context, *RunEnv) (Outcome, error) { return Outcome{Report: "looked"}, nil }})
	ctx := context.Background()
	if !w.s.KindOn(ctx, "watch", "local") || !w.s.KindOn(ctx, "watch", "prod") {
		t.Fatal("a kind on by default is not on for every cluster")
	}
	if w.s.KindOn(ctx, "test", "local") {
		t.Fatal("a kind off by default is on")
	}
	if w.s.KindOn(ctx, "nothing", "local") {
		t.Fatal("a kind nobody registered is on")
	}
	only := []string{"prod"}
	on(t, w.s, "watch", Change{Clusters: &only})
	if w.s.KindOn(ctx, "watch", "local") || !w.s.KindOn(ctx, "watch", "prod") {
		t.Fatal("the job's clusters are not followed")
	}
	off := false
	on(t, w.s, "watch", Change{On: &off})
	if w.s.KindOn(ctx, "watch", "prod") {
		t.Fatal("a paused job is on")
	}
	list, err := w.s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range list {
		if v.ID == "watch" {
			found = true
			if v.Badge != "no AI" || !v.NoAI {
				t.Fatalf("the watch's row: badge %q, noAI %v", v.Badge, v.NoAI)
			}
		} else if v.Badge != "" {
			t.Fatalf("%s has the badge %q", v.ID, v.Badge)
		}
	}
	if !found {
		t.Fatal("the watch is not listed")
	}
}

// An alert of a kind of its own (an early warning) names its object by
// its ObjectKind: its case's object, and the scope of its diagnosis.
func TestAnAlertOfItsOwnKindNamesItsObjectByObjectKind(t *testing.T) {
	pod := Alert{Kind: "early-warning", ObjectKind: "Pod", Namespace: "analytics", Name: "executor-3"}
	if o := pod.CaseObject(); o != "analytics/Pod/executor-3" {
		t.Errorf("a pod's early warning names %q", o)
	}
	if o := alertObject(pod); o != "analytics/Pod/executor-3" {
		t.Errorf("a pod's early warning is scoped to %q", o)
	}
	node := Alert{Kind: "early-warning", ObjectKind: "Node", Name: "w-07"}
	if o := node.CaseObject(); o != "Node/w-07" {
		t.Errorf("a node's early warning names %q", o)
	}
	if o := alertObject(node); o != "Node/w-07" {
		t.Errorf("a node's early warning is scoped to %q", o)
	}
	// The Alerts tab's alerts are as they were.
	if o := (Alert{Kind: "pod", Namespace: "shop", Name: "web-1"}).CaseObject(); o != "shop/Pod/web-1" {
		t.Errorf("a pod's alert names %q", o)
	}
	if o := alertObject(Alert{Kind: "node", Name: "n1"}); o != "Node/n1" {
		t.Errorf("a node's alert is scoped to %q", o)
	}
}
