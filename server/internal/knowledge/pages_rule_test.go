package knowledge

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// askPage asks Mycroft for a page from an item, waits for its draft and
// gives how it ended.
func askPage(t *testing.T, f *fixture, c Caller, source, id string) PageRequestResult {
	t.Helper()
	if _, err := f.s.WritePage(ctx, c, source, id); err != nil {
		t.Fatalf("a page asked: %v", err)
	}
	f.s.Wait()
	out, err := f.s.PageRequest(c, source, id)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Mycroft writes pages from a source of high trust, not from a bulk one,
// whose items are excerpted and indexed alone; a person asks for a page
// from any item (KN-59).
func TestMycroftWritesPagesForWhatMatters(t *testing.T) {
	f, x := crawlFixture(t)
	res := webSite(t, f, Source{URL: x.URL + "/docs/", Depth: 2, Pages: 20, Trust: TrustNormal})
	if res.Read == 0 || res.Run != "" || res.Pages != 0 || len(f.model.calls()) != 0 {
		t.Fatalf("a source of normal trust went to Mycroft: %+v, %d calls", res, len(f.model.calls()))
	}
	if !strings.Contains(res.Text, "indexed for the search alone") {
		t.Fatalf("the report: %s", res.Text)
	}
	if hits := f.s.Search("restart web pods", "excerpt", 5); len(hits) == 0 {
		t.Fatal("its excerpts are not searched")
	}
	if n, _ := f.s.Waiting(ctx, admin); n != 0 {
		t.Fatalf("%d runs wait in the Inbox", n)
	}
	// On request: one item's page.
	if _, err := f.s.WritePage(ctx, viewer, "site", "/docs/runbook.html"); !errors.Is(err, ErrDenied) {
		t.Fatalf("a Viewer asks for a page: %v", err)
	}
	if _, err := f.s.WritePage(ctx, bob, "site", "/docs/nothing.html"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an item of none: %v", err)
	}
	out := askPage(t, f, bob, "site", "/docs/runbook.html")
	if out.State != PageDone || out.Run == "" || out.Pages != 1 || !strings.Contains(out.Text, "wait for review") {
		t.Fatalf("a page asked: %+v", out)
	}
	calls := f.model.calls()
	if len(calls) != 1 || strings.Count(calls[0], "<source ") != 1 || !strings.Contains(calls[0], "site:/docs/runbook.html") {
		t.Fatalf("Mycroft was given: %d calls", len(calls))
	}
	if acts := f.actions(); acts[len(acts)-1] != ActionPageRequest {
		t.Fatalf("audited: %v", acts)
	}
	f.s.mu.RLock()
	pages := f.s.manifest.Items[itemKey("site", "/docs/runbook.html")].Pages
	f.s.mu.RUnlock()
	if len(pages) != 1 {
		t.Fatalf("the item's pages: %v", pages)
	}
	// Trusted high, the source's changed items go to Mycroft.
	if _, err := f.s.SetSourceIndex(ctx, admin, "site", SourceIndex{Trust: TrustHigh}); err != nil {
		t.Fatal(err)
	}
	res, err := f.s.SyncWith(ctx, SyncRequest{Source: "site", Rebuild: true, By: "test"})
	if err != nil || res.Run == "" || len(f.model.calls()) < 2 {
		t.Fatalf("trusted high: %+v, %v", res, err)
	}
}

// web-api-out-1: a web page added in Mycroft before 0.12.1 is listed
// under the web site made of it until the site's first read (KN-46), but
// kept under Added in Mycroft: a page is asked from it where it is
// listed, and its details show the pages drawn from it.
func TestAPageIsAskedFromAWebPageMadeASite(t *testing.T) {
	f, x := crawlFixture(t)
	f.s.readSoon(ctx, bob, []pendingDoc{{source: AddedSourceID, name: "web " + strings.TrimPrefix(x.URL, "http://") + "/docs/runbook.html", title: "Runbook", url: x.URL + "/docs/runbook.html",
		text: "Restart the web pods after db-1.", hash: hashOf([]byte("old")), at: f.clock.now(), by: "Bob"}}, "addition")
	f.s.Wait()
	if n, err := f.s.MigrateWebItems(ctx); err != nil || n != 1 {
		t.Fatalf("migrated: %d %v", n, err)
	}
	set, _ := f.s.Settings(ctx)
	i := slices.IndexFunc(set.Sources, func(s Source) bool { return s.Kind == SourceWeb })
	if i < 0 {
		t.Fatalf("no web site: %+v", set.Sources)
	}
	w := set.Sources[i]
	items := itemsOf(t, f, ItemsQuery{Source: w.ID})
	if len(items) != 1 {
		t.Fatalf("listed under its web site: %+v", items)
	}
	var id string
	for k := range items {
		id = k
	}
	f.model.reply = func(string) string {
		return `{"pages":[{"path":"pages/runbook/web-pods.md","title":"Restarting the web pods","sources":["` + itemKey(AddedSourceID, id) + `"],"body":"Restart the web pods after db-1 (source: “Runbook”)."}]}`
	}
	if out := askPage(t, f, bob, w.ID, id); out.State != PageDone || out.Run == "" || out.Pages != 1 {
		t.Fatalf("a page asked from the web site's page: %+v", out)
	}
	d, err := f.s.Item(ctx, bob, w.ID, id)
	if err != nil || len(d.Excerpts) == 0 || !slices.ContainsFunc(d.Pages, func(p PageBrief) bool { return p.Path == "pages/runbook/web-pods.md" }) {
		t.Fatalf("its details: %+v, %v", d, err)
	}
}

// web-api-out-3: Write a page from it answers at once (202), Mycroft
// drafting on a context of its own, so no proxy's timeout loses it; a
// second press while it is written starts no second draft; the item's
// details and GET items/page say how it goes, and a failed draft why.
func TestAPageRequestAnswersAtOnce(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "guide.md", Data: []byte("# Guide\n\nHow the shop's queue drains.")}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	calls := len(f.model.calls())
	started, release := holdOn(f, "added:guide.md")
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	body := `{"source":"added","id":"guide.md"}`
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- serve(t, f.s, &bob, "POST", "items/page", body, nil) }()
	var w *httptest.ResponseRecorder
	select {
	case w = <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("the request waits for Mycroft's draft")
	}
	var r PageRequestResult
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &r) != nil || r.State != PageWriting || r.Run != "" || r.Title != "guide.md" {
		t.Fatalf("the answer: %d %s", w.Code, w.Body)
	}
	wait(t, started, "the draft")
	// A second press: the request under way, no second draft.
	w = serve(t, f.s, &bob, "POST", "items/page", body, nil)
	var again PageRequestResult
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &again) != nil || again.State != PageWriting || !again.Started.Equal(r.Started) {
		t.Fatalf("a second press: %d %s", w.Code, w.Body)
	}
	if d, err := f.s.Item(ctx, bob, AddedSourceID, "guide.md"); err != nil || d.PageRequest == nil || d.PageRequest.State != PageWriting {
		t.Fatalf("the details while Mycroft writes: %+v, %v", d.PageRequest, err)
	}
	if w := serve(t, f.s, &viewer, "GET", "items/page?source=added&id=guide.md", "", nil); w.Code != http.StatusForbidden {
		t.Fatalf("a Viewer reads the request: %d", w.Code)
	}
	free()
	f.s.Wait()
	w = serve(t, f.s, &bob, "GET", "items/page?source=added&id=guide.md", "", nil)
	var done PageRequestResult
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &done) != nil || done.State != PageDone || done.Run == "" || done.Pages != 1 || done.Finished.IsZero() || !strings.Contains(done.Text, "wait for review") {
		t.Fatalf("how it ended: %d %s", w.Code, w.Body)
	}
	if n := len(f.model.calls()) - calls; n != 1 {
		t.Fatalf("Mycroft was asked %d times", n)
	}
	if w := serve(t, f.s, &bob, "GET", "items/page?source=added&id=other.md", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("an item never asked: %d", w.Code)
	}
	// A failed draft says why, where the drawer reads it.
	f.s.o.Model = failing{}
	if out := askPage(t, f, bob, AddedSourceID, "guide.md"); out.State != PageFailed || !strings.Contains(out.Text, "the provider does not answer") {
		t.Fatalf("a failed draft: %+v", out)
	}
	if d, _ := f.s.Item(ctx, bob, AddedSourceID, "guide.md"); d.PageRequest == nil || d.PageRequest.State != PageFailed {
		t.Fatalf("the details after a failed draft: %+v", d.PageRequest)
	}
}
