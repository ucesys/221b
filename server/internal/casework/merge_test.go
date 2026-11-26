package casework

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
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
