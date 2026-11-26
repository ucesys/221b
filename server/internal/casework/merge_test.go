package casework

import (
	"context"
	"encoding/json"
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
