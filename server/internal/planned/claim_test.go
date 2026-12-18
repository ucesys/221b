package planned

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/watson"
)

// TestAVolumeClaimResizedThroughWatsonIsPlannedMX53: a claim resized
// through Watson is a change under way on the claim from the command's
// approval to its result and for the settle time after, so Lestrade holds
// what the claim's series do meanwhile as during a change; and it is what
// the console did to the claim, so a firing on it that was not followed is
// prevented. Another claim and the pods are not changed by it. A card's
// plan and a case may name a claim too.
func TestAVolumeClaimResizedThroughWatsonIsPlannedMX53(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	l := &log{}
	tr := tracker(c, clk, Options{Audit: l.read})
	tr.Scan("c1", t0)
	line := `kubectl patch pvc data-0 -n shop --type merge -p '{"spec":{"resources":{"requests":{"storage":"150Gi"}}}}'`
	l.add(t0, watson.ActionCommand, "alice", line, `kind=change from="typed"`)
	approved := t0.Add(5 * time.Second)
	l.add(approved, watson.ActionApprove, "alice", watson.MaskLine(line), `requested_by="alice"`)
	now := later(clk, 10*time.Second)
	claim := firetest.Object{Cluster: "c1", Kind: "PersistentVolumeClaim", Namespace: "shop", Name: "data-0"}
	ch, ok := tr.UnderWay(ctx, claim, now)
	if !ok || ch.Kind != KindWatsonCommand || ch.On != claim || ch.OnNode || !ch.Began.Equal(approved) || !ch.Ended.IsZero() {
		t.Fatalf("in flight on the claim: %+v %v", ch, ok)
	}
	other := claim
	other.Name = "data-1"
	if ch, ok := tr.UnderWay(ctx, other, now); ok {
		t.Fatalf("on another claim: %+v", ch)
	}
	if ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), now); ok {
		t.Fatalf("on a pod: %+v", ch)
	}
	ended := t0.Add(40 * time.Second)
	l.add(ended, watson.ActionResult, "alice", watson.MaskLine(line), "exit=0 duration=30s")
	later(clk, recordsFor)
	settles(t, tr, claim, ended, KindWatsonCommand)
	on, err := tr.ActedOn(ctx, claim, t0, t0.Add(time.Hour))
	if err != nil || len(on) != 1 || on[0].On != claim || on[0].Others || !on[0].Began.Equal(approved) {
		t.Fatalf("acted on the claim: %v %+v", err, on)
	}
	if on, err := tr.ActedOn(ctx, other, t0, t0.Add(time.Hour)); err != nil || len(on) != 0 {
		t.Fatalf("acted on another claim: %v %+v", err, on)
	}
	// A card whose plan names a claim, and a case about one.
	if p, ok := targetPlace("persistentvolumeclaim shop/data-0"); !ok || p.kind != "PersistentVolumeClaim" || p.ns != "shop" || p.name != "data-0" {
		t.Errorf("a plan's target: %+v %v", p, ok)
	}
	if p, ok := caseObjectPlace("shop/PersistentVolumeClaim/data-0"); !ok || p.kind != "PersistentVolumeClaim" || p.ns != "shop" || p.name != "data-0" {
		t.Errorf("a case's object: %+v %v", p, ok)
	}
	pc := cards.Card{ID: "PC-9", Proposal: cards.Proposal{Cluster: "c1", Title: "Grow the claim"}, State: cards.Approved,
		Approvals: []cards.Decision{{By: cards.Person{Key: "alice"}, At: t0}}, Plans: []cards.Plan{{Targets: []string{"persistentvolumeclaim shop/data-1"}}}}
	tr = tracker(c, clk, Options{Cards: func(context.Context, string) ([]cards.Card, error) { return []cards.Card{pc}, nil }})
	tr.Scan("c1", clk.t)
	if ch, ok := tr.UnderWay(ctx, other, clk.t); !ok || ch.Kind != KindApprovedChange || ch.Ref != "PC-9" || ch.On != other {
		t.Fatalf("a card on a claim: %+v %v", ch, ok)
	}
}
