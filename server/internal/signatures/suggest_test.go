package signatures

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
)

const suggestedForm = `id: engine.memory-not-released
title: The engine's memory floor keeps rising
applies_to: StatefulSet in namespace analytics
detector: rising-floor
metric: container_memory_working_set_bytes
during_change: record
hold: 8h
predicts: an executor is killed for memory
outcome: oom-killed
within: 8h
severity: warning
source: mined from C-41
`

// MX-29: a signature suggested from a case keeps its reason and its run,
// waits for a person as a draft and in Test, and no more once promoted or
// dismissed; it names its case, and a reason, or is not made.
func TestASuggestedSignatureWaitsForAPerson(t *testing.T) {
	for name, open := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			svc := New(Options{Store: open(t), Now: func() time.Time { return t0 }})
			for what, c := range map[string][2]string{
				"no case":   {strings.Replace(suggestedForm, "source: mined from C-41\n", "", 1), "It is never given back."},
				"no reason": {suggestedForm, "  "},
			} {
				if _, err := svc.Suggest(ctx, c[0], c[1], "R-7", "Troubleshooter (AI)"); err == nil {
					t.Errorf("%s: it was made", what)
				}
			}
			e, err := svc.Suggest(ctx, suggestedForm, " It is never given back. ", "R-7", "Troubleshooter (AI)")
			if err != nil {
				t.Fatal(err)
			}
			id := e.Signature.ID
			kept := func() Entry {
				t.Helper()
				e, err := svc.Store().Get(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				return e
			}
			if e = kept(); !e.Waiting() || e.Signature.Suggestion != "It is never given back." || e.Signature.SuggestionRun != "R-7" || e.Signature.OriginCase != "C-41" || e.Signature.State != StateDraft {
				t.Fatalf("kept %+v", e.Signature)
			}
			var taken *CheckTakenError
			if _, err := svc.Suggest(ctx, suggestedForm, "Again.", "R-8", "Troubleshooter (AI)"); !errors.As(err, &taken) {
				t.Errorf("suggested twice: %v", err)
			}
			if _, _, err := svc.SetState(ctx, id, StatePilot, "", "ada"); err != nil {
				t.Fatal(err)
			}
			if e = kept(); e.Waiting() || e.Signature.State != StatePilot || e.Signature.Suggestion == "" {
				t.Errorf("promoted: %+v", e.Signature)
			}
			// One a person wrote never waits.
			if Entry.Waiting(Entry{Signature: Signature{State: StateDraft}}) {
				t.Error("a person's draft waits")
			}
		})
	}
}

// Learning's point 7: a signature most of whose firings were not followed
// is offered for review; kept, it is offered again after five more.
func TestASignatureThatScoresPoorlyIsOffered(t *testing.T) {
	for name, open := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			withChannels(t, st)
			now := t0
			svc := New(Options{Store: st, Now: func() time.Time { return now }})
			sig, v := fabric(t)
			e, err := st.Create(ctx, sig, v)
			if err != nil {
				t.Fatal(err)
			}
			id := e.Signature.ID
			if e, _, err = svc.SetState(ctx, id, StatePilot, "", "ada"); err != nil {
				t.Fatal(err)
			}
			ver := e.Signature.LiveVersionID
			fired := func(result string, n int) Entry {
				t.Helper()
				for range n {
					now = now.Add(time.Hour)
					f := Firing{AlertHistoryID: db.NewID(), SignatureID: id, VersionID: ver, Cluster: "c1", ObjectKind: "Pod", Namespace: "analytics", Name: "engine-0", Pilot: true, Began: now, HoldsUntil: now.Add(time.Minute), OutcomeDueAt: now.Add(time.Minute)}
					addFiring(t, st, f)
					if err := st.AddResult(ctx, FiringResult{AlertHistoryID: f.AlertHistoryID, VersionID: ver, Result: result, At: now.Add(2 * time.Minute)}); err != nil {
						t.Fatal(err)
					}
				}
				e, err := st.Get(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				return e
			}
			if e := fired(ResultNotFollowed, 4); e.ScoresPoorly() {
				t.Errorf("four results are too few to say: %+v", e.Scored().Counts)
			}
			if e := fired(ResultNotFollowed, 1); !e.ScoresPoorly() {
				t.Errorf("five of five not followed: %+v", e.Scored().Counts)
			}
			if e, err = svc.KeepScore(ctx, id, "ada"); err != nil || e.ScoresPoorly() || e.Signature.ReviewedBy != "ada" || e.Signature.ReviewedAt == nil || !e.Signature.ReviewedAt.Equal(now) || e.Signature.ReviewedNotFollowed != 5 {
				t.Fatalf("kept: %+v (%v)", e.Signature, err)
			}
			if e := fired(ResultNotFollowed, 4); e.ScoresPoorly() {
				t.Error("offered again after four more")
			}
			if e := fired(ResultNotFollowed, 1); !e.ScoresPoorly() {
				t.Error("not offered again after five more")
			}
			if e := fired(ResultFollowed, 10); e.ScoresPoorly() {
				t.Errorf("half of them followed: %+v", e.Scored().Counts)
			}
			// A version made since it was kept has a score of its own.
			if e, err = svc.KeepScore(ctx, id, "ada"); err != nil || e.ScoresPoorly() {
				t.Fatalf("kept again: %+v (%v)", e.Signature, err)
			}
			now = now.Add(time.Hour)
			if e, err = svc.Save(ctx, id, strings.Replace(e.Newest().Form, "title: ", "title: Again, ", 1), "ada"); err != nil {
				t.Fatal(err)
			}
			if e, _, err = svc.SetState(ctx, id, StatePilot, "", "ada"); err != nil || e.Signature.LiveVersionID == ver {
				t.Fatalf("the new version is not in effect: %+v (%v)", e.Signature, err)
			}
			ver = e.Signature.LiveVersionID
			if e := fired(ResultNotFollowed, 5); !e.ScoresPoorly() {
				t.Errorf("the new version's five of five are not offered: %+v, kept at %d", e.Scored().Counts, e.Signature.ReviewedNotFollowed)
			}
			if _, err := svc.KeepScore(ctx, db.NewID(), "ada"); !errors.Is(err, ErrNotFound) {
				t.Errorf("one there is not: %v", err)
			}
		})
	}
}
