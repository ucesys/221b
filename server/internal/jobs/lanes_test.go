package jobs

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/schedule"
)

// lanesKind is a watch with lanes, as Lestrade is (Phase 14 M3, decision
// 15).
func lanesKind() Kind {
	return Kind{ID: "watch", Label: "Watch", On: true, NoFindings: true, Badge: "no AI", Lanes: []string{"fast", "steady", "slow", "nightly"},
		Default: When{Schedule: &schedule.Spec{Kind: schedule.Daily, At: "00:05"}}, Schedulable: true,
		Run: func(context.Context, *RunEnv) (Outcome, error) { return Outcome{Report: "looked"}, nil }}
}

// A job of a kind with lanes keeps the lanes ticked, in the kind's order,
// read back as saved (jobs.lanes); every lane ticked is none kept, which
// is every lane; the audit record says the change; its row and the
// kinds' list carry the kind's lanes (MX-21).
func TestAJobKeepsItsLanes(t *testing.T) {
	w := setup(t)
	w.kinds.Register(lanesKind())
	ctx := context.Background()
	v, err := w.s.Get(ctx, "watch")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Lanes) != 0 || !slices.Equal(v.KindLanes, []string{"fast", "steady", "slow", "nightly"}) {
		t.Fatalf("as built in: lanes %v, the kind's %v", v.Lanes, v.KindLanes)
	}
	some := []string{"slow", "fast", "fast"}
	v = on(t, w.s, "watch", Change{Lanes: &some})
	if !slices.Equal(v.Lanes, []string{"fast", "slow"}) {
		t.Fatalf("saved: %v", v.Lanes)
	}
	// A new service over the same store reads them back.
	again, err := w.service(w.kv).Get(ctx, "watch")
	if err != nil || !slices.Equal(again.Lanes, []string{"fast", "slow"}) {
		t.Fatalf("read back: %v %v", again.Lanes, err)
	}
	if !strings.Contains(w.audit.String(), "lanes every lane → fast, slow") {
		t.Fatalf("the audit record: %s", w.audit.String())
	}
	all := []string{"nightly", "slow", "steady", "fast"}
	if v = on(t, w.s, "watch", Change{Lanes: &all}); len(v.Lanes) != 0 {
		t.Fatalf("every lane is kept as none: %v", v.Lanes)
	}
	// A job of a kind with no lanes keeps none; the kinds' list carries
	// the kind's lanes for the dialog.
	if v, _ := w.s.Get(ctx, "test"); len(v.KindLanes) != 0 {
		t.Fatalf("a kind without lanes offers %v", v.KindLanes)
	}
}

// A lane the kind does not offer, no lane at all, and lanes for a kind
// without lanes are refused, and nothing is saved.
func TestAJobsLanesAreChecked(t *testing.T) {
	w := setup(t)
	w.kinds.Register(lanesKind())
	ctx := context.Background()
	for name, c := range map[string]struct {
		id    string
		lanes []string
		says  string
	}{
		"a lane not offered": {"watch", []string{"fast", "hourly"}, `"hourly" is none of them`},
		"no lane":            {"watch", []string{}, "tick one lane at least"},
		"a kind with none":   {"test", []string{"fast"}, "has no lanes to choose"},
	} {
		_, err := w.s.Update(ctx, c.id, Change{Lanes: &c.lanes}, Person{Email: "alice@example.com"})
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if v, _ := w.s.Get(ctx, "watch"); len(v.Lanes) != 0 {
		t.Fatalf("saved: %v", v.Lanes)
	}
}

// LanesOn are the lanes a kind's jobs run on a cluster: of each job on
// that covers it, the lanes it ticks, every lane for one that ticks none;
// none while none is on (MX-21).
func TestLanesOnFollowsTheJobs(t *testing.T) {
	w := setup(t)
	w.kinds.Register(lanesKind())
	ctx := context.Background()
	if got := w.s.LanesOn(ctx, "watch", "local"); !slices.Equal(got, []string{"fast", "steady", "slow", "nightly"}) {
		t.Fatalf("as built in: %v", got)
	}
	fast, prod := []string{"fast"}, []string{"prod"}
	on(t, w.s, "watch", Change{Lanes: &fast})
	if got := w.s.LanesOn(ctx, "watch", "local"); !slices.Equal(got, []string{"fast"}) {
		t.Fatalf("one lane: %v", got)
	}
	// Another job of the kind, on prod, adds its lanes there only.
	added, err := w.s.Add(ctx, "watch", Person{Email: "alice@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	nightly := []string{"nightly", "slow"}
	on(t, w.s, added.ID, Change{Lanes: &nightly, Clusters: &prod})
	if got := w.s.LanesOn(ctx, "watch", "prod"); !slices.Equal(got, []string{"fast", "slow", "nightly"}) {
		t.Fatalf("on prod: %v", got)
	}
	if got := w.s.LanesOn(ctx, "watch", "local"); !slices.Equal(got, []string{"fast"}) {
		t.Fatalf("on local: %v", got)
	}
	off := false
	on(t, w.s, "watch", Change{On: &off})
	on(t, w.s, added.ID, Change{On: &off})
	if got := w.s.LanesOn(ctx, "watch", "prod"); len(got) != 0 {
		t.Fatalf("all paused: %v", got)
	}
	if got := w.s.LanesOn(ctx, "nothing", "prod"); len(got) != 0 {
		t.Fatalf("a kind nobody registered: %v", got)
	}
}
