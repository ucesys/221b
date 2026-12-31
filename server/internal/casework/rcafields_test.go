package casework

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// The RCA's two fields (MX-29): when the problem really began, and its
// root-cause category, of twelve.
func TestAnRCASaysWhenTheProblemBeganAndItsCategory(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	c := openCase(t, w, NewCase{Title: "Executors restart", Cluster: "prod", Resource: "analytics/StatefulSet/engine-executor"})
	began := w.now.Add(-9 * time.Hour).UTC().Truncate(time.Second)
	later := w.now.Add(time.Hour)
	for what, rca := range map[string]*Completion{
		"a category of none":        {Cause: "A leak", Category: "leak"},
		"a beginning still to come": {Cause: "A leak", Began: &later},
	} {
		if _, err := w.svc.Fix(ctx, c, FixInput{Text: "Rolled back", RCA: rca}, olivia); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want it refused", what, err)
		}
	}
	// Both are kept in the draft, and leave it with the fix.
	v, err := w.svc.Keep(ctx, c, DraftInput{RCA: &Completion{Began: &began, Category: "software-defect"}}, olivia)
	if err != nil || v.Draft == nil || v.Draft.RCA == nil || v.Draft.RCA.Category != "software-defect" || v.Draft.RCA.Began == nil || !v.Draft.RCA.Began.Equal(began) {
		t.Fatalf("the draft: %+v (%v)", v.Draft, err)
	}
	var got []Completed
	done := make(chan struct{}, 4)
	w.svc.SetCompletedHook(func(_ context.Context, x Completed) { got = append(got, x); done <- struct{}{} })
	v, err = w.svc.Fix(ctx, c, FixInput{Text: "Rolled back", RCA: &Completion{Cause: "A leak", Began: &began, Category: "software-defect"}}, olivia)
	if err != nil || v.RCADetail == nil || v.RCADetail.Category != "software-defect" || !v.RCADetail.Began.Equal(began) {
		t.Fatalf("the RCA: %+v (%v)", v.RCADetail, err)
	}
	// Whoever learns from the cases hears it, with what it was about.
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("nobody heard the completed case")
	}
	if x := got[0]; x.Key != c || x.Object == nil || x.Object.Name != "engine-executor" || !x.ProblemBegan().Equal(began) || x.RCA == nil {
		t.Errorf("heard %+v", x)
	}
	// A case that needed no action teaches nothing.
	other := openCase(t, w, NewCase{Title: "A blip", Cluster: "prod", Resource: "analytics/StatefulSet/engine-executor"})
	if _, err := w.svc.Close(ctx, other, CloseInput{Outcome: "noAction", Explanation: "It was planned"}, olivia); err != nil {
		t.Fatal(err)
	}
	w.svc.wg.Wait()
	if len(got) != 1 {
		t.Errorf("heard %d cases, want the fixed one alone", len(got))
	}
}

func TestWhatAnAgentSaysOfTheBeginningAndTheCategory(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"2027-01-20T03:10:00Z": "2027-01-20T03:10:00Z", "2027-01-20 03:10 UTC": "2027-01-20T03:10:00Z", "2027-01-20T05:10:00+02:00": "2027-01-20T03:10:00Z",
		"2027-01-21T03:10:00Z": "", "this morning": "", "": "", "0001-01-01T00:00:00Z": "",
	} {
		got := ""
		if at := beganOf(in, now); at != nil {
			got = at.Format(time.RFC3339)
		}
		if got != want {
			t.Errorf("%q is %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"capacity": "capacity", "Software defect": "software-defect", " Not determined ": "not-determined", "a bug": ""} {
		if got := categoryOf(in); got != want {
			t.Errorf("%q is %q, want %q", in, got, want)
		}
	}
	if len(RCACategories) != 12 {
		t.Errorf("%d categories, want twelve", len(RCACategories))
	}
	for _, c := range RCACategories {
		if !strings.Contains(draftFormat, c.ID) {
			t.Errorf("the draft's format does not name %s", c.ID)
		}
	}
}

func openCase(t *testing.T, w *world, in NewCase) string {
	t.Helper()
	v, err := w.svc.Create(context.Background(), in, olivia)
	if err != nil {
		t.Fatal(err)
	}
	return v.ID
}
