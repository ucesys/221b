package casework

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
)

// A merged case keeps its conversation with Sherlock (CF-119,
// casework#1), as the target's history says: the merge's close does not
// delete it, nor does Housekeeping's reconciling of closed cases after.
func TestAMergedCaseKeepsItsConversation(t *testing.T) {
	w, node, pod := mergeWorld(t)
	ctx := context.Background()
	chat := `{"cluster":"prod","messages":[` + strings.Repeat(`{"id":1,"role":"user","text":"Why?","at":"2026-11-06T09:00:00Z"},`, 7) + `{"id":8,"role":"user","text":"Why?","at":"2026-11-06T09:00:00Z"}]}`
	if _, _, version, err := w.svc.caseOpen(ctx, pod.Number); err != nil {
		t.Fatal(err)
	} else if _, err := w.svc.cases().Save(ctx, "2", ChatKey, []byte(chat), version); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Merge(ctx, pod.ID, MergeInput{Into: node.ID}, olivia); err != nil {
		t.Fatal(err)
	}
	messages := func() int {
		t.Helper()
		_, keys, _, err := w.svc.caseOpen(ctx, pod.Number)
		if err != nil {
			t.Fatal(err)
		}
		var rec chatRecord
		_ = json.Unmarshal(keys[ChatKey], &rec)
		return len(rec.Messages)
	}
	if n := messages(); n != 8 {
		t.Fatalf("the merged case's conversation has %d messages", n)
	}
	if out := w.audit.String(); strings.Contains(out, "the conversation deleted") {
		t.Errorf("audited as deleted: %s", out)
	}
	text, err := w.svc.Housekeep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, pod.ID+":") {
		t.Errorf("Housekeeping put the merged case right: %s", text)
	}
	if n := messages(); n != 8 {
		t.Fatalf("after Housekeeping the conversation has %d messages", n)
	}
	// A case closed otherwise still loses its conversation (CF-47).
	other, err := w.svc.Create(ctx, NewCase{Title: "the shop is slow", Cluster: "prod"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, version, err := w.svc.caseOpen(ctx, other.Number); err != nil {
		t.Fatal(err)
	} else if _, err := w.svc.cases().Save(ctx, "3", ChatKey, []byte(chat), version); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Close(ctx, other.ID, CloseInput{Outcome: "noAction", Explanation: "It went away."}, olivia); err != nil {
		t.Fatal(err)
	}
	if _, keys, _, _ := w.svc.caseOpen(ctx, other.Number); string(keys[ChatKey]) != "{}" && len(keys[ChatKey]) != 0 {
		t.Errorf("a case closed as no action kept its conversation: %s", keys[ChatKey])
	}
}

// Merging an agent-found case counts it under "Agent-found cases people
// closed as duplicates" (CF-42, CF-119, casework#15), as closing it as a
// duplicate does; merging a person's case does not.
func TestMergingAnAgentFoundCaseCountsADuplicate(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	w.route(t, "nightly-audit", true, finding("pod.no-limits", "shop/Pod/web", "web has no limits"), finding("pod.root-user", "shop/Pod/api", "api runs as root"))
	if v := w.get(t, "C-1"); !v.AgentFound {
		t.Fatalf("C-1 %+v", v.Brief)
	}
	if _, err := w.svc.Merge(ctx, "C-1", MergeInput{Into: "C-2"}, olivia); err != nil {
		t.Fatal(err)
	}
	if set, _ := w.svc.Settings(ctx); set.DuplicatesOfAgentCases != 1 {
		t.Fatalf("the counter after a merge: %d", set.DuplicatesOfAgentCases)
	}
	mine, err := w.svc.Create(ctx, NewCase{Title: "the shop is slow", Cluster: "prod"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Merge(ctx, mine.ID, MergeInput{Into: "C-2"}, olivia); err != nil {
		t.Fatal(err)
	}
	if set, _ := w.svc.Settings(ctx); set.DuplicatesOfAgentCases != 1 {
		t.Errorf("a person's case merged counted: %d", set.DuplicatesOfAgentCases)
	}
}

// An analysis that names more than ten cases as sharing the cause keeps
// the root it names (CF-118, casework#11): the suggestion is to merge into
// the root, not into the first of the others.
func TestTheRootIsKeptAmongManySameCauseCases(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	for i := 1; i <= 14; i++ {
		if _, err := w.svc.Create(ctx, NewCase{Title: fmt.Sprintf("case %d", i), Cluster: "prod"}, olivia); err != nil {
			t.Fatal(err)
		}
	}
	var refs []string
	for i := 2; i <= 12; i++ {
		refs = append(refs, fmt.Sprintf("C-%d", i))
	}
	refs = append(refs, "C-13")
	same, root := w.svc.sameCause(ctx, caseInfo{Number: 14, Cluster: "prod"}, refs, "C-13")
	if root != "C-13" || len(same) != maxSameCause || !slices.Contains(same, "C-13") {
		t.Fatalf("same cause %v, root %q", same, root)
	}
	// The case itself as the root, with others named: it stays the root.
	if same, root = w.svc.sameCause(ctx, caseInfo{Number: 14, Cluster: "prod"}, refs, "C-14"); root != "C-14" || len(same) != maxSameCause {
		t.Errorf("itself as the root: %v, %q", same, root)
	}
}

// fill attaches made-up alerts to a case up to MaxSignals.
func (w *world) fill(t *testing.T, n, upTo int) {
	t.Helper()
	if err := w.iss.Batch(context.Background(), func(tx *issues.Tx) error {
		r, err := tx.Case(n)
		if err != nil {
			return err
		}
		for i := len(r.Signals); i < upTo; i++ {
			issues.AttachSignal(r, issues.Signal{Cluster: "prod", Key: fmt.Sprintf("pod:old/gone-%d", i), Why: "same node"}, tx.Now())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A node's case that holds MaxSignals alerts takes no more (casework#10,
// issues#6): a further pod's alert on the node is not marked handled with
// no case, it opens its own, and the log says why.
func TestAFullNodeCaseLetsAPodAlertOpenItsOwnCase(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	node, err := w.svc.Create(ctx, NewCase{Title: "r620-worker stopped reporting", Cluster: "prod", Resource: "Node/r620-worker"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	w.fill(t, node.Number, issues.MaxSignals)
	list := []jobs.Alert{nodeUnknown("r620-worker"), podUnknown("shop", "api-7c9", "r620-worker")}
	w.watch(&list, 16)
	open := w.openLines(t)
	if len(open) != 2 || open[1].Object != "shop/Pod/api-7c9" {
		t.Fatalf("open %+v", open)
	}
	if v := w.get(t, node.ID); v.SignalCount != issues.MaxSignals {
		t.Errorf("the node's case holds %d", v.SignalCount)
	}
	covers, _ := w.svc.AlertCovers(ctx, "prod")
	if got := covers.For("pod:shop/api-7c9", "shop/Pod/api-7c9"); len(got) != 1 || got[0].Number != open[1].Number {
		t.Errorf("covered by %+v", got)
	}
}

func TestAttachSignalTellsFullFromHeld(t *testing.T) {
	r := &issues.Case{}
	now := time.Now()
	if got := issues.AttachSignal(r, issues.Signal{Cluster: "prod", Key: "pod:a/b"}, now); got != issues.SignalAttached {
		t.Fatalf("first %v", got)
	}
	if got := issues.AttachSignal(r, issues.Signal{Cluster: "prod", Key: "pod:a/b"}, now); got != issues.SignalHeld {
		t.Fatalf("again %v", got)
	}
	for i := len(r.Signals); i < issues.MaxSignals; i++ {
		issues.AttachSignal(r, issues.Signal{Cluster: "prod", Key: fmt.Sprintf("pod:a/%d", i)}, now)
	}
	if got := issues.AttachSignal(r, issues.Signal{Cluster: "prod", Key: "pod:a/new"}, now); got != issues.SignalFull {
		t.Fatalf("full %v", got)
	}
	if got := issues.AttachSignal(r, issues.Signal{Cluster: "prod", Key: "pod:a/b"}, now); got != issues.SignalHeld {
		t.Fatalf("held when full %v", got)
	}
}

// Merged into a case with no cluster, or on another, the alerts moved
// stay covered (casework#7, issues#2): the Alerts tab shows the target
// on them, and the safety net opens no new case for them.
func TestAlertsMergedIntoACaseOnAnotherClusterStayCovered(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	shop, err := w.svc.Create(ctx, NewCase{Title: "Shop outage"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	local, err := w.svc.Create(ctx, NewCase{Title: "the mirror is down too", Cluster: "local"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	a3, a4 := crashing("app-3", "n1"), crashing("app-4", "n1")
	for i, into := range []View{shop, local} {
		a := []jobs.Alert{a3, a4}[i]
		id, err := w.svc.openForAlert(ctx, a, 15*time.Minute, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.Merge(ctx, id, MergeInput{Into: into.ID}, olivia); err != nil {
			t.Fatal(err)
		}
	}
	covers, err := w.svc.AlertCovers(ctx, "prod")
	if err != nil {
		t.Fatal(err)
	}
	if got := numbers(covers.For(a3.Key, a3.CaseObject())); len(got) != 1 || got[0] != shop.Number {
		t.Errorf("app-3 is covered by %v", got)
	}
	if got := numbers(covers.For(a4.Key, a4.CaseObject())); len(got) != 1 || got[0] != local.Number {
		t.Errorf("app-4 is covered by %v", got)
	}
	// Not on the cluster of the target's own.
	if other, _ := w.svc.AlertCovers(ctx, "local"); len(other.For(a4.Key, a4.CaseObject())) != 0 {
		t.Errorf("a prod alert covered on local: %+v", other)
	}
	before := len(w.openLines(t))
	list := []jobs.Alert{a3, a4}
	w.now = w.now.Add(netForget + time.Minute)
	w.watch(&list, 20)
	if n := len(w.openLines(t)); n != before {
		t.Errorf("the safety net opened %d cases for alerts merged", n-before)
	}
}

// A merge whose alerts do not all fit in the target is refused, saying
// how many do not (casework#9, issues#4): no alert ends up on neither
// case. One that fits moves them all.
func TestAMergePastTheAlertCapIsRefused(t *testing.T) {
	w, node, pod := mergeWorld(t)
	ctx := context.Background()
	w.fill(t, node.Number, issues.MaxSignals-5)
	if err := w.iss.Batch(ctx, func(tx *issues.Tx) error {
		r, err := tx.Case(pod.Number)
		if err != nil {
			return err
		}
		for i := range 12 {
			issues.AttachSignal(r, issues.Signal{Cluster: "prod", Key: fmt.Sprintf("pod:shop/p-%d", i), Why: "same node"}, tx.Now())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err := w.svc.Merge(ctx, pod.ID, MergeInput{Into: node.ID}, olivia)
	if !errors.Is(err, ErrFull) || !strings.Contains(err.Error(), "8 of the 13 alerts of C-2 do not fit") {
		t.Fatalf("merged past the cap: %v", err)
	}
	if v := w.get(t, pod.ID); v.Status != issues.StatusNew || v.SignalCount != 12 {
		t.Errorf("the source after a refused merge %+v, %d alerts", v.Brief, v.SignalCount)
	}
	if v := w.get(t, node.ID); v.SignalCount != issues.MaxSignals-5 {
		t.Errorf("the target holds %d", v.SignalCount)
	}
	// With room for all: every alert moves, its own too.
	w.svc.o.Issues.Batch(ctx, func(tx *issues.Tx) error {
		r, err := tx.Case(node.Number)
		if err != nil {
			return err
		}
		r.Signals = r.Signals[:issues.MaxSignals-13]
		return nil
	})
	v, err := w.svc.Merge(ctx, pod.ID, MergeInput{Into: node.ID}, olivia)
	if err != nil || v.MergedInto != node.ID {
		t.Fatalf("a merge that fits: %v", err)
	}
	if tg := w.get(t, node.ID); tg.SignalCount != issues.MaxSignals {
		t.Errorf("the target holds %d", tg.SignalCount)
	}
}

// A case that covers an alert by its object alone (opened by hand, or
// agent-found) hands that cover to the case it is merged into
// (casework#8): the safety net opens no P0 case for the alert once the
// merged case is closed, and the Alerts tab shows the target on it.
func TestAMergedCaseHandsOnTheAlertsItCoveredByObject(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	web, err := w.svc.Create(ctx, NewCase{Title: "web rollout", Cluster: "prod", Resource: "shop/Deployment/web"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	pod, err := w.svc.Create(ctx, NewCase{Title: "web-1 keeps restarting", Cluster: "prod", Resource: "shop/Pod/web-1"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	list := []jobs.Alert{crashing("web-1", "n1")}
	w.watch(&list, 60)
	if n := len(w.openLines(t)); n != 2 {
		t.Fatalf("%d open", n)
	}
	v, err := w.svc.Merge(ctx, pod.ID, MergeInput{Into: web.ID}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	if last := v.History[len(v.History)-1].What; last != "Merged into C-1; its 1 alert moved there" {
		t.Errorf("its history %q", last)
	}
	w.watch(&list, 2)
	if open := w.openLines(t); len(open) != 1 || open[0].Number != web.Number {
		t.Fatalf("the net opened a case for the alert the merged case covered: %+v", open)
	}
	covers, _ := w.svc.AlertCovers(ctx, "prod")
	if got := numbers(covers.For("pod:shop/web-1", "shop/Pod/web-1")); len(got) != 1 || got[0] != web.Number {
		t.Errorf("covered by %v", got)
	}
	if got := signalKeys(w.get(t, web.ID)); len(got) != 1 || got[0] != "pod:shop/web-1" {
		t.Errorf("the target's alerts %v", got)
	}
}

// A merged case reopened takes back the alerts its merge moved (CF-119,
// casework#14): the target no longer holds or covers them, and both
// histories say so; alerts the target held of its own stay there.
func TestAReopenedMergedCaseTakesBackItsAlerts(t *testing.T) {
	w, node, pod := mergeWorld(t)
	ctx := context.Background()
	w.fill(t, node.Number, 2)
	if _, err := w.svc.Merge(ctx, pod.ID, MergeInput{Into: node.ID}, olivia); err != nil {
		t.Fatal(err)
	}
	if got := signalKeys(w.get(t, node.ID)); len(got) != 3 {
		t.Fatalf("the target after the merge %v", got)
	}
	r, err := w.svc.Reopen(ctx, pod.ID, "Not the node after all.", olivia)
	if err != nil {
		t.Fatal(err)
	}
	if got := signalKeys(r); len(got) != 1 || got[0] != "pod:shop/app-3" || r.SignalCount != 1 || r.MergedInto != "" {
		t.Fatalf("the reopened case %v %+v", got, r.Brief)
	}
	tg := w.get(t, node.ID)
	if got := signalKeys(tg); len(got) != 2 || slices.Contains(got, "pod:shop/app-3") {
		t.Errorf("the target keeps %v", got)
	}
	covers, _ := w.svc.AlertCovers(ctx, "prod")
	if got := numbers(covers.For("pod:shop/app-3", "shop/Pod/app-3")); len(got) != 1 || got[0] != pod.Number {
		t.Errorf("covered by %v", got)
	}
	if last := tg.History[len(tg.History)-1].What; last != "C-2 was reopened: its 1 alert moved back to it" {
		t.Errorf("the target's history %q", last)
	}
	if last := r.History[len(r.History)-1].What; last != "Reopened: Not the node after all.; its 1 alert moved back from C-1" {
		t.Errorf("its history %q", last)
	}
}

// A finding on a merged case's object is not routed to the case it was
// merged into when that one is about another object (casework#13): the
// pod's finding opens a case of its own, naming the merged one as its
// earlier close, and no regression of the node's case later. A merge
// into a case about the same object is followed, as a duplicate is.
func TestAFindingOnAMergedCasesObjectIsNotRoutedAcrossObjects(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	canal := finding("pod.not-ready", "kube-system/Pod/canal-x", "canal-x is not ready")
	w.route(t, "nightly-audit", true, canal)
	node, err := w.svc.Create(ctx, NewCase{Title: "r620-worker stopped reporting", Cluster: "prod", Resource: "Node/r620-worker"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Merge(ctx, "C-1", MergeInput{Into: node.ID}, olivia); err != nil {
		t.Fatal(err)
	}
	w.now = w.now.Add(72 * time.Hour)
	res := w.route(t, "nightly-audit", true, canal)
	if f := res.Findings[0]; f.Routing != jobs.RoutedOpened || f.Case == node.ID || f.Case == "C-1" {
		t.Fatalf("routed %+v", f)
	}
	if v := w.get(t, res.Findings[0].Case); v.Previous == nil || v.Previous.Case != "C-1" || v.RegressionOf != "" {
		t.Errorf("the new case %+v previous %+v", v.Brief, v.Previous)
	}
	// Into a case about the same object: followed.
	w2 := setup(t)
	web := finding("pod.no-limits", "shop/Pod/web", "web has no limits")
	w2.route(t, "nightly-audit", true, web)
	same, err := w2.svc.Create(ctx, NewCase{Title: "web pod", Cluster: "prod", Resource: "shop/Pod/web"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w2.svc.Merge(ctx, "C-1", MergeInput{Into: same.ID}, olivia); err != nil {
		t.Fatal(err)
	}
	if f := w2.route(t, "nightly-audit", true, web).Findings[0]; f.Routing != jobs.RoutedSeen || f.Case != same.ID {
		t.Errorf("into the same object %+v", f)
	}
}
