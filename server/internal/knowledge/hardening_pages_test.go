package knowledge

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
)

// holdOn has the fixture's Mycroft wait, on a request that holds a
// text, until release is closed; started is closed when it begins.
func holdOn(f *fixture, text string) (started, release chan struct{}) {
	started, release = make(chan struct{}), make(chan struct{})
	plain := &model{}
	var once bool
	f.model.mu.Lock()
	f.model.reply = func(t string) string {
		if strings.Contains(t, text) && !once {
			once = true
			close(started)
			<-release
		}
		out, _ := plain.CompleteAs(ctx, MycroftID, audit.Who{}, "", "", syncPrompt, t)
		return out
	}
	f.model.mu.Unlock()
	return started, release
}

func wait(t *testing.T, c chan struct{}, what string) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not happen", what)
	}
}

// knowledge#1: a SuperAdmin's removal and trust change made while Mycroft
// drafts a page asked for stay: the page request's manifest keeps them,
// and adds only the pages it drafted.
func TestAPageRequestKeepsWhatChangedWhileItDrafted(t *testing.T) {
	f := newFixture(t)
	for _, d := range []struct{ name, text string }{
		{"target.md", "# Target\n\nHow the shop's queue drains."},
		{"vendor.md", "# Vendor\n\nThe vendor's appliance, restarted twice."},
		{"plan.md", "# Plan\n\nThe migration plan of the shop."},
	} {
		if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: d.name, Data: []byte(d.text)}); err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
	}
	started, release := holdOn(f, "added:target.md")
	done := make(chan PageRequestResult, 1)
	go func() {
		out, err := f.s.WritePage(ctx, admin, AddedSourceID, "target.md")
		if err != nil {
			t.Error(err)
		}
		done <- out
	}()
	wait(t, started, "the page request's draft")
	if _, err := f.s.RemoveUpload(ctx, admin, AddedSourceID, "vendor.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetDocumentTrust(ctx, admin, AddedSourceID, "plan.md", TrustLow); err != nil {
		t.Fatal(err)
	}
	close(release)
	var out PageRequestResult
	select {
	case out = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the page request did not end")
	}
	if out.Pages != 1 {
		t.Fatalf("the page request: %+v", out)
	}
	f.s.mu.RLock()
	defer f.s.mu.RUnlock()
	m := f.s.manifest
	if st := m.Items[itemKey(AddedSourceID, "vendor.md")]; st == nil || !st.Gone {
		t.Fatalf("the removed document is back: %+v", st)
	}
	if st := m.Items[itemKey(AddedSourceID, "plan.md")]; st == nil || st.Trust != TrustLow {
		t.Fatalf("the trust set while Mycroft drafted is undone: %+v", st)
	}
	if st := m.Items[itemKey(AddedSourceID, "target.md")]; st == nil || len(st.Pages) != 1 {
		t.Fatalf("the page drafted is not recorded: %+v", st)
	}
}

// ctxModel is the fixture's Mycroft answering as a provider's stream does:
// a request whose context ends fails.
type ctxModel struct{ *model }

func (m ctxModel) CompleteMeasured(ctx context.Context, agent string, who audit.Who, cluster, label, system, text string) (Completion, error) {
	c, err := m.model.CompleteMeasured(ctx, agent, who, cluster, label, system, text)
	if ctx.Err() != nil {
		return Completion{Model: c.Model, In: c.In, CostUSD: c.CostUSD}, ctx.Err()
	}
	return c, err
}

// knowledge#11: a page request goes on when the browser or a proxy goes
// away (its request's context ends): the tokens spent are not lost, and
// its run waits for review.
func TestAPageRequestOutlivesItsRequest(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "guide.md", Data: []byte("# Guide\n\nHow the shop's queue drains.")}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	f.s.o.Model = ctxModel{f.model}
	waiting, _ := f.s.Waiting(ctx, admin)
	started, release := holdOn(f, "added:guide.md")
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan PageRequestResult, 1)
	go func() {
		out, _ := f.s.WritePage(rctx, admin, AddedSourceID, "guide.md")
		done <- out
	}()
	wait(t, started, "the page request's draft")
	cancel()
	close(release)
	var out PageRequestResult
	select {
	case out = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the page request did not end")
	}
	if out.Pages != 1 || out.Run == "" {
		t.Fatalf("a page request whose browser went away: %+v", out)
	}
	if n, _ := f.s.Waiting(ctx, admin); n != waiting+1 {
		t.Fatalf("%d runs wait for review, %d before", n, waiting)
	}
}
