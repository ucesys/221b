package cards

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/apps"
)

// farExec is a kubectl whose reading contacts an address that is not set
// up: it counts each time it does.
type farExec struct {
	fakeExec
	contacted int
	broken    error
	// at is the address, farAway when empty.
	at string
}

const farAway = "https://git.unknown.example/x/y"

func (f *farExec) Describe(ctx context.Context, cluster string, a Action) (Plan, error) {
	if RequesterFrom(ctx) == nil && AskedFrom(ctx) == AskedByNobody {
		return Plan{Summary: "far", Targets: []string{"release web/far"}}, fmt.Errorf("Watson could not fetch the chart: %w", apps.Elsewhere{Address: cmp.Or(f.at, farAway)})
	}
	f.contacted++
	if f.broken != nil {
		return Plan{Summary: "far"}, f.broken
	}
	return f.fakeExec.Describe(ctx, cluster, a)
}

// A card whose impact is not worked out says which address that waits
// for. Nobody approves it, a standing approval neither, and no check
// contacts the address, until someone who may approve the card asks for
// its impact; then it is approved as any other (owner-30).
func TestAnUnknownSourceWaitsForSomeoneWhoMayApprove(t *testing.T) {
	w := newWorld(t)
	w.firing["pod:shop/web-7f9"] = true
	far := &farExec{fakeExec: fakeExec{print: "v1"}}
	w.st.Register(KindKubectl, far)
	ctx := context.Background()
	if _, err := w.st.SaveStanding(ctx, Standing{Name: "Restarts", On: true, Clusters: []string{"dev-1"}, Actions: []string{"kubectl rollout restart"}, PerHour: 60}, Person{Key: "sam", Name: "Sam"}, RunAs{}); err != nil {
		t.Fatal(err)
	}
	pat, kim := Approver{Person: Person{Key: "pat", Name: "Pat"}}, Approver{Person: Person{Key: "kim", Name: "Kim"}}
	id, err := w.st.Propose(ctx, restart("dev-1", "far"))
	if err != nil {
		t.Fatal(err)
	}
	w.st.Wait()
	c, err := w.st.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	waits := func(c Card) bool {
		n, address, ok := c.Waits()
		return ok && n == 1 && address == farAway && c.State == Queued && c.Plans[0].Fingerprint == "" && len(c.Approvals) == 0
	}
	if !waits(c) || !strings.Contains(c.Plans[0].Unread, farAway) || len(c.Plans[0].Targets) != 1 {
		t.Fatalf("%+v", c)
	}
	if ok, why := (Standing{On: true, Clusters: []string{"dev-1"}}).Matches(c, ClusterInfo{}); ok || !strings.Contains(why, "not worked out") {
		t.Errorf("a standing approval: %v %s", ok, why)
	}
	if list, _ := w.st.Standings(ctx); len(list) != 1 || len(list[0].Applied) != 0 {
		t.Errorf("a standing approval was used: %+v", list)
	}
	if c, err = w.st.Approve(ctx, id, pat, ""); !errors.Is(err, ErrStale) || !strings.Contains(err.Error(), farAway) || !waits(c) {
		t.Fatalf("approved: %v %+v", err, c)
	}
	if c, err = w.st.approve(ctx, id, pat, "", "s1"); !errors.Is(err, ErrStale) || !waits(c) {
		t.Fatalf("approved by a standing approval: %v", err)
	}
	for _, may := range []bool{true, false} {
		if c, err = w.st.Recheck(ctx, id, pat, may); err != nil || c.Recheck.OK || !strings.Contains(c.Recheck.Why, farAway) || !waits(c) {
			t.Fatalf("checked again: %v %+v", err, c.Recheck)
		}
	}
	if far.contacted != 0 {
		t.Fatalf("contacted %d times before anyone asked", far.contacted)
	}
	// Asked for, and no chart: it waits on.
	far.broken = errors.New("the repository could not be fetched")
	if c, err = w.st.WorkOut(ctx, id, pat); err == nil || !strings.Contains(err.Error(), "could not be fetched") || !waits(c) || far.contacted != 1 {
		t.Fatalf("no chart: %v %+v", err, c)
	}
	far.broken = nil
	c, err = w.st.WorkOut(ctx, id, pat)
	if _, _, ok := c.Waits(); err != nil || ok || c.Plans[0].Fingerprint != "v1" || c.Plans[0].Unread != "" || len(c.Plans[0].Impact) == 0 || c.Recheck != nil || len(c.Approvals) != 0 {
		t.Fatalf("worked out: %v %+v", err, c)
	}
	if last := c.History[len(c.History)-1]; !strings.Contains(last.What, farAway) || last.By != "Pat" {
		t.Errorf("its history: %+v", last)
	}
	if log := w.audit.String(); strings.Count(log, `"cards.impact"`) != 2 || !strings.Contains(log, farAway) {
		t.Errorf("the audit log: %s", log)
	}
	if _, err := w.st.WorkOut(ctx, id, pat); !errors.Is(err, ErrState) {
		t.Errorf("worked out again: %v", err)
	}
	// Worked out, a check contacts it only for someone who may approve.
	before := far.contacted
	if c, err = w.st.Recheck(ctx, id, kim, false); err != nil || c.Recheck.OK || !strings.Contains(c.Recheck.Why, farAway) || far.contacted != before {
		t.Fatalf("checked by someone who may not approve: %v %+v", err, c.Recheck)
	}
	if c, err = w.st.approve(ctx, id, pat, "", "s1"); !errors.Is(err, ErrStale) || far.contacted != before {
		t.Fatalf("a standing approval contacted it: %v", err)
	}
	if c, err = w.st.Recheck(ctx, id, kim, true); err != nil || !c.Recheck.OK {
		t.Fatalf("checked by someone who may: %v %+v", err, c.Recheck)
	}
	// The same proposal again keeps the card, with its impact.
	if again, err := w.st.Propose(ctx, restart("dev-1", "far")); err != nil || again != id {
		t.Errorf("proposed again: %s, not %s (%v)", again, id, err)
	}
	if _, err = w.st.Approve(ctx, id, kim, ""); err != nil {
		t.Fatal(err)
	}
	waitState(t, w.st, id, Applied)
}

// A card that waits for its impact is kept when the same change is
// proposed again and waits for the same address, so it is not announced
// again each time; one that waits for another address replaces it.
func TestACardThatWaitsForItsImpactIsKeptWhenProposedAgain(t *testing.T) {
	w := newWorld(t)
	w.firing["pod:shop/web-7f9"] = true
	far := &farExec{fakeExec: fakeExec{print: "v1"}}
	w.st.Register(KindKubectl, far)
	ctx := context.Background()
	id, err := w.st.Propose(ctx, restart("dev-1", "far"))
	if err != nil {
		t.Fatal(err)
	}
	if again, err := w.st.Propose(ctx, restart("dev-1", "far")); err != nil || again != id {
		t.Fatalf("proposed again: %s, not %s (%v)", again, id, err)
	}
	c, _ := w.st.Get(ctx, id)
	if _, address, ok := c.Waits(); !ok || address != farAway || c.State != Queued || far.contacted != 0 {
		t.Fatalf("the card kept: %+v, contacted %d times", c, far.contacted)
	}
	far.at = "https://git.other.example/x/y"
	next, err := w.st.Propose(ctx, restart("dev-1", "far"))
	if err != nil || next == id {
		t.Fatalf("it waits for another address: %s (%v)", next, err)
	}
	c, _ = w.st.Get(ctx, next)
	if _, address, ok := c.Waits(); !ok || address != far.at || far.contacted != 0 {
		t.Fatalf("the newer card: %+v, contacted %d times", c, far.contacted)
	}
}

// Only who may approve the card has its impact worked out, and a card a
// person asked for in a chat is read at once, as before.
func TestWhoHasAnImpactWorkedOut(t *testing.T) {
	w := newWorld(t)
	far := &farExec{fakeExec: fakeExec{print: "v1"}}
	w.st.Register(KindKubectl, far)
	ctx := context.Background()
	id, err := w.st.Propose(ctx, restart("prod-1", ""))
	if err != nil {
		t.Fatal(err)
	}
	// With sign-in off nobody approves a change on production.
	if _, err := w.st.WorkOut(ctx, id, Approver{}); !errors.Is(err, ErrForbidden) || far.contacted != 0 {
		t.Errorf("nobody in particular: %v, contacted %d times", err, far.contacted)
	}
	if _, err := w.st.Reject(ctx, id, Person{Key: "pat", Name: "Pat"}, "no"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.WorkOut(ctx, id, Approver{Person: Person{Key: "pat", Name: "Pat"}}); !errors.Is(err, ErrState) || far.contacted != 0 {
		t.Errorf("a rejected card: %v, contacted %d times", err, far.contacted)
	}
	c, err := w.st.ProposeFor(ctx, restart("dev-1", ""), Person{Key: "pat", Name: "Pat"}, "")
	if _, _, ok := c.Waits(); err != nil || ok || c.Plans[0].Fingerprint != "v1" || far.contacted != 1 {
		t.Errorf("a person's card: %v %+v, contacted %d times", err, c, far.contacted)
	}
}

// A plan that could not be read for another reason waits for nothing.
func TestOnlyAnUnknownSourceIsWaitedFor(t *testing.T) {
	var p Plan
	p.unread(errors.New("the cluster cannot be reached"))
	if _, ok := p.Waits(); ok || p.Unread == "" {
		t.Errorf("%+v", p)
	}
	if _, ok := (Plan{Fingerprint: "x", Unread: waitsFor + farAway + waitsRest}).Waits(); ok {
		t.Error("a plan that was read waits")
	}
	long := strings.Repeat("a", 2*MaxText)
	p.unread(apps.Elsewhere{Address: farAway + "/" + long})
	if address, ok := p.Waits(); !ok || !strings.HasPrefix(address, farAway) {
		t.Errorf("a long address: %v %q", ok, address)
	}
}
