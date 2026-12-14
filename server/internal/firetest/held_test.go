package firetest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/promscope"
)

// A condition that must hold for a while (the form's "fires: after", the
// steady lane; decision 32 of the M3 contract) is the condition now and at
// every step of the time it must hold.
func TestAHeldConditionIsCountedOverItsTime(t *testing.T) {
	spec := Spec{Detector: DetectorQuery, Condition: `node_nf_conntrack_entries / node_nf_conntrack_entries_limit > 0.9`, HeldFor: 5 * time.Minute}
	expr, err := Expr(spec, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	want := `(node_nf_conntrack_entries / node_nf_conntrack_entries_limit > 0.9) and count_over_time((node_nf_conntrack_entries / node_nf_conntrack_entries_limit > 0.9)[5m:30s]) >= 10`
	if expr != want {
		t.Fatalf("held for 5m at a 30 s scrape:\n%s\nwant\n%s", expr, want)
	}
	// An invariant break held is the break at every step.
	ib, err := Expr(Spec{Detector: DetectorInvariantBreak, Metric: "x_total", HeldFor: 2 * time.Minute}, time.Minute)
	if err != nil || !strings.HasSuffix(ib, "[2m:1m]) >= 2") {
		t.Fatalf("an invariant break held: %s %v", ib, err)
	}
	// target-not-scraped is a moment, and holds for no while.
	if _, err := Expr(Spec{Detector: DetectorTargetNotScraped, HeldFor: time.Minute}, 0); err == nil {
		t.Fatal("target-not-scraped was held")
	}
}

// The step divides the time held, so that the count is exact whatever the
// moment of the look.
func TestTheHeldStepDividesTheTimeHeld(t *testing.T) {
	for _, c := range []struct{ d, scrape, want time.Duration }{
		{10 * time.Minute, 30 * time.Second, 30 * time.Second},
		{10 * time.Minute, 45 * time.Second, 40 * time.Second},
		{time.Minute, 2 * time.Minute, time.Minute},
		{7 * time.Minute, 0, 30 * time.Second},
		{90 * time.Second, 15 * time.Second, 15 * time.Second},
		{61 * time.Second, 30 * time.Second, time.Second},
	} {
		if got := heldStep(c.d, scrapeOr(c.scrape)); got != c.want {
			t.Errorf("heldStep(%s, %s) = %s, want %s", c.d, c.scrape, got, c.want)
		}
	}
}

// heldScript has a gauge above its line from 12 minutes before the zero,
// and another only for the last 4 minutes.
const heldScript = `history 1h
load 30s
  held_ratio{namespace="a", pod="long-0", job="x", instance="192.0.2.1:80"} 0.5x95 0.95x25
  held_ratio{namespace="a", pod="short-0", job="x", instance="192.0.2.2:80"} 0.5x111 0.95x9
`

// On the simulated store, a held condition fires once it has held its
// time and not before; one that holds less does not fire.
func TestAHeldConditionFiresOnceItHeld(t *testing.T) {
	s := newStore(t, nil, heldScript)
	spec := Spec{Detector: DetectorQuery, Condition: `held_ratio > 0.9`, HeldFor: 10 * time.Minute}
	if v := evaluate(t, s, spec, zero.Add(-5*time.Minute)); v.State != VerdictFine {
		t.Fatalf("7 minutes held of 10: %+v", v)
	}
	v := evaluate(t, s, spec, zero)
	if v.State != VerdictFired || len(v.Hits) != 1 || v.Hits[0].Object.Name != "long-0" {
		t.Fatalf("12 minutes held of 10: %+v", v)
	}
	if v.Hits[0].Value != 0.95 {
		t.Fatalf("a hit's value is the condition's, not a count: %v", v.Hits[0].Value)
	}
	spec.HeldFor = 0
	if v := evaluate(t, s, spec, zero); len(v.Hits) != 2 {
		t.Fatalf("at once, both fire: %+v", v)
	}
}

// The scoping narrows the selectors inside the subquery too, so that a
// held condition asked for a person reads only their namespaces.
func TestAHeldConditionIsNarrowedInsideItsSubquery(t *testing.T) {
	sc, err := promscope.New(promscope.Grant{Namespaces: []string{"analytics"}}, promscope.Store{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := sc.Scope(context.Background(), Held(`up == 0`, 10*time.Minute, time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, `namespace=~"analytics"`); n != 2 {
		t.Fatalf("narrowed %d times, want both selectors: %s", n, out)
	}
}
