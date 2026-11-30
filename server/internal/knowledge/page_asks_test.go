package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// The fakes of these tests: a secret and a document's text, which no
// reason may hold.
const (
	fakeSecret = "hunter2-not-a-real-password"
	docText    = "Quokka-17 is restarted on Thursdays"
)

// quoting is a model whose error quotes the document and a credential.
type quoting struct{}

func (quoting) CompleteAs(context.Context, string, audit.Who, string, string, string, string) (string, error) {
	return "", errors.New("400 from https://ann:" + fakeSecret + "@ai.example.test: invalid prompt: " + docText)
}

// brokenWiki is a wiki's store that cannot be read, or written, as its
// error, which quotes a credential, says.
type brokenWiki struct {
	*MemoryStore
	read, write bool
}

var errBroken = errors.New("https://ann:" + fakeSecret + "@git.example.test refused: " + docText)

func (b *brokenWiki) Pull(ctx context.Context) (map[string]File, error) {
	if b.read {
		return nil, errBroken
	}
	return b.MemoryStore.Pull(ctx)
}

func (b *brokenWiki) Write(ctx context.Context, ch []Change, msg string) error {
	if b.write {
		return errBroken
	}
	return b.MemoryStore.Write(ctx, ch, msg)
}

// brokenAsks is a book that cannot be written while broken.
type brokenAsks struct {
	askBook
	broken bool
}

func (b *brokenAsks) fail(ctx context.Context, key, why string, at time.Time) error {
	if b.broken {
		return errBroken
	}
	return b.askBook.fail(ctx, key, why, at)
}

func (b *brokenAsks) drop(ctx context.Context, keys []string) (int, error) {
	if b.broken {
		return 0, errBroken
	}
	return b.askBook.drop(ctx, keys)
}

// askFixture is a wiki with one item a page may be asked from, over book.
func askFixture(t *testing.T, book askBook) *fixture {
	t.Helper()
	f := newFixture(t)
	if book != nil {
		f.s.asks = book
	}
	f.s.readSoon(ctx, bob, []pendingDoc{{source: AddedSourceID, name: "guide.md", title: "Guide password=" + fakeSecret, text: docText, hash: hashOf([]byte("g")), at: f.clock.now(), by: "Bob"}}, "addition")
	f.s.Wait()
	f.s.mu.RLock()
	st := f.s.manifest.Items[itemKey(AddedSourceID, "guide.md")]
	f.s.mu.RUnlock()
	if st == nil {
		t.Fatal("the item was not read")
	}
	return f
}

func failedPages(t *testing.T, s *Service, c Caller) []FailedPage {
	t.Helper()
	list, err := s.FailedPages(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// owner-38: a page request that fails shows in the Inbox with its item,
// why, who asked and when, whatever failed and before the draft too, and
// another console, or this one restarted, shows it as well. No reason
// holds the document's text or a secret, though each error does.
func TestAFailedPageRequestIsListed(t *testing.T) {
	d := dbtest.Open(t)
	for _, x := range []struct {
		name, why string
		breaks    func(f *fixture)
	}{
		{"the wiki cannot be read", whyWiki, func(f *fixture) { f.s.o.Store = &brokenWiki{MemoryStore: f.store, read: true} }},
		{"the item is gone", whyGone, func(f *fixture) { f.store.Put(ManifestPath, newManifest().encode()) }},
		{"no excerpt is kept", whyExcerpt, func(f *fixture) {
			f.store.Put(excerptPath(itemKey(AddedSourceID, "guide.md")), []byte(`{"chunks": []}`))
		}},
		{"the model fails", whyModel, func(f *fixture) { f.s.o.Model = quoting{} }},
		{"the answer cannot be read", whyTooLarge, func(f *fixture) { f.model.reply = func(string) string { return docText + " " + fakeSecret } }},
		{"no page the wiki can keep", whyPath, func(f *fixture) {
			f.model.reply = func(string) string {
				return `{"pages":[{"path":"../` + fakeSecret + `","title":"` + docText + `","sources":[],"body":"x"}]}`
			}
		}},
	} {
		t.Run(x.name, func(t *testing.T) {
			f := askFixture(t, pgAsks{d})
			x.breaks(f)
			asked := f.clock.now()
			if out := askPage(t, f, bob, AddedSourceID, "guide.md"); out.State != PageFailed {
				t.Fatalf("it did not fail: %+v", out)
			}
			list := failedPages(t, f.s, bob)
			if len(list) != 1 {
				t.Fatalf("%d failed requests", len(list))
			}
			got := list[0]
			if got.Why != x.why || got.Source != AddedSourceID || got.SourceName == "" || got.Item != "guide.md" || !strings.HasPrefix(got.Title, "Guide") || got.By != bob.label() || !got.Mine || !got.At.Equal(asked) || got.Failed.Before(asked) {
				t.Errorf("listed: %+v", got)
			}
			// Another person, on another console.
			other := newFixture(t)
			other.s.asks = pgAsks{d}
			theirs := failedPages(t, other.s, admin)
			if len(theirs) != 1 || theirs[0].ID != got.ID || theirs[0].Mine || theirs[0].By != bob.label() || theirs[0].Why != x.why {
				t.Errorf("another console lists: %+v", theirs)
			}
			b, _ := json.Marshal(theirs)
			for _, secret := range []string{fakeSecret, docText, "example.test"} {
				if strings.Contains(string(b), secret) {
					t.Errorf("the list holds %q: %s", secret, b)
				}
				if held := dbtest.Holding(t, d, secret); len(held) != 0 {
					t.Errorf("the database holds %q: %v", secret, held)
				}
			}
			if err := f.s.DismissFailedPage(ctx, bob, got.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// owner-38: why a request failed is chosen by what failed, also when more
// than one thing did.
func TestWhyAPageRequestFailed(t *testing.T) {
	err := errors.New(fakeSecret)
	failed, large := SyncResult{Batches: []BatchOutcome{{Outcome: BatchFailed}}}, SyncResult{Batches: []BatchOutcome{{Outcome: BatchTooLarge}}}
	for _, x := range []struct {
		got, want string
	}{
		{whyFailed(true, true, err, failed, true), whyTime},
		{whyFailed(false, false, nil, SyncResult{}, true), whyReview},
		{whyFailed(false, true, err, failed, false), whyModel},
		{whyFailed(false, true, err, SyncResult{}, true), whyReview},
		{whyFailed(false, true, nil, large, false), whyTooLarge},
		{whyFailed(false, true, nil, SyncResult{}, false), whyManifest},
		{whyFailed(false, true, nil, SyncResult{}, true), whyPath},
	} {
		if x.got != x.want {
			t.Errorf("%q, want %q", x.got, x.want)
		}
	}
}

// owner-38: a failed request goes away when it is dismissed, by whoever
// may ask and audited, when its item is asked again (and is back when
// that fails), and when a page is written from the item, by a request or
// by a sync that was given the item.
func TestAFailedPageRequestGoesAway(t *testing.T) {
	written := func(string) string {
		return `{"pages":[{"path":"pages/runbook/guide.md","title":"The guide","sources":["` + itemKey(AddedSourceID, "guide.md") + `"],"body":"Restart it."}]}`
	}
	books := map[string]func(t *testing.T) askBook{"memory": func(*testing.T) askBook { return nil }, "database": func(t *testing.T) askBook { return pgAsks{dbtest.Open(t)} }}
	for kind, book := range books {
		t.Run(kind, func(t *testing.T) {
			f := askFixture(t, book(t))
			model := f.s.o.Model
			failOnce := func() FailedPage {
				t.Helper()
				f.s.o.Model = quoting{}
				f.clock.add(time.Minute)
				askPage(t, f, bob, AddedSourceID, "guide.md")
				f.s.o.Model = model
				list := failedPages(t, f.s, admin)
				if len(list) != 1 {
					t.Fatalf("%d failed requests", len(list))
				}
				return list[0]
			}
			first := failOnce()
			second := failOnce()
			if second.ID == first.ID || !second.At.After(first.At) {
				t.Fatalf("asked again and failed again: %+v, then %+v", first, second)
			}
			if err := f.s.DismissFailedPage(ctx, admin, first.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("the one before, dismissed: %v", err)
			}
			// Who may not ask neither sees nor dismisses it.
			reader := Caller{ID: "carl", Reader: true}
			if _, err := f.s.FailedPages(ctx, reader); !errors.Is(err, ErrDenied) {
				t.Fatalf("a reader lists them: %v", err)
			}
			if err := f.s.DismissFailedPage(ctx, reader, second.ID); !errors.Is(err, ErrDenied) {
				t.Fatalf("a reader dismisses one: %v", err)
			}
			if w := serve(t, f.s, &reader, "GET", "items/page/failed", "", nil); w.Code != http.StatusForbidden {
				t.Fatalf("a reader's list: %d", w.Code)
			}
			w := serve(t, f.s, &admin, "GET", "items/page/failed", "", nil)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"id":"`+second.ID+`"`) {
				t.Fatalf("the list: %d %s", w.Code, w.Body)
			}
			if w := serve(t, f.s, &admin, "POST", "items/page/failed/"+second.ID+"/dismiss", "", nil); w.Code != http.StatusOK || !json.Valid(w.Body.Bytes()) {
				t.Fatalf("dismissed: %d %s", w.Code, w.Body)
			}
			if acts := f.actions(); acts[len(acts)-1] != ActionPageDismiss {
				t.Fatalf("audited: %v", acts)
			}
			if w := serve(t, f.s, &admin, "POST", "items/page/failed/"+second.ID+"/dismiss", "", nil); w.Code != http.StatusNotFound {
				t.Fatalf("dismissed again: %d", w.Code)
			}
			if n := len(failedPages(t, f.s, bob)); n != 0 {
				t.Fatalf("dismissed, %d are listed", n)
			}
			// Asked again, a page is written.
			failOnce()
			f.model.reply = written
			if out := askPage(t, f, bob, AddedSourceID, "guide.md"); out.State != PageDone || out.Pages != 1 {
				t.Fatalf("asked again: %+v", out)
			}
			if list := failedPages(t, f.s, bob); len(list) != 0 {
				t.Fatalf("written, %+v", list)
			}
			// A sync that reads nothing leaves it; one that writes a page
			// from the item takes it away.
			f.model.reply = func(string) string { return `{"pages":[]}` }
			failOnce()
			if _, err := f.s.SyncWith(ctx, SyncRequest{Source: AddedSourceID, By: "test"}); err != nil {
				t.Fatal(err)
			}
			if list := failedPages(t, f.s, bob); len(list) != 1 {
				t.Fatalf("after a sync that wrote nothing: %+v", list)
			}
			f.model.reply = written
			f.s.readSoon(ctx, bob, []pendingDoc{{source: AddedSourceID, name: "guide.md", title: "Guide", text: docText + ", again", hash: hashOf([]byte("g2")), at: f.clock.now(), by: "Bob"}}, "addition")
			f.s.Wait()
			if list := failedPages(t, f.s, bob); len(list) != 0 {
				t.Fatalf("a sync wrote a page from it: %+v", list)
			}
		})
	}
}

// owner-38: one whose console stopped while Mycroft wrote is listed as
// failed once its time is over, not before.
func TestAPageRequestCutShortIsListed(t *testing.T) {
	d := dbtest.Open(t)
	f := newFixture(t)
	f.s.asks = pgAsks{d}
	at := f.clock.now()
	if err := f.s.asks.start(ctx, pageAsk{Key: "7d4b8f0e-7a55-4c1c-9a53-0d1f7f6a1234", Source: AddedSourceID, Item: "guide.md", Title: "Guide", By: "bob", ByName: "Bob", At: at}); err != nil {
		t.Fatal(err)
	}
	f.clock.add(pageRequestTimeout)
	if list := failedPages(t, f.s, admin); len(list) != 0 {
		t.Fatalf("it may be being written: %+v", list)
	}
	f.clock.add(pageAskGrace)
	list := failedPages(t, f.s, admin)
	if len(list) != 1 || list[0].Why != whyStopped || !list[0].At.Equal(at) {
		t.Fatalf("cut short: %+v", list)
	}
	if err := f.s.DismissFailedPage(ctx, admin, list[0].ID); err != nil || len(failedPages(t, f.s, admin)) != 0 {
		t.Fatalf("dismissed: %v", err)
	}
}

// owner-38: how a request ended that could not be kept, the database
// away, is right at once on the console that knows, and kept later.
func TestHowAPageRequestEndedIsKeptLater(t *testing.T) {
	book := &brokenAsks{askBook: &memoryAsks{}}
	f := askFixture(t, book)
	model := f.s.o.Model
	book.broken = true
	f.s.o.Model = quoting{}
	askPage(t, f, bob, AddedSourceID, "guide.md")
	if list := failedPages(t, f.s, bob); len(list) != 1 || list[0].Why != whyModel {
		t.Fatalf("not kept yet: %+v", list)
	}
	book.broken = false
	failedPages(t, f.s, bob)
	if kept, _ := book.list(ctx); len(kept) != 1 || kept[0].Why != whyModel {
		t.Fatalf("kept later: %+v", kept)
	}
	book.broken = true
	f.s.o.Model = model
	f.model.reply = func(string) string { return `{"pages":[]}` }
	if out := askPage(t, f, bob, AddedSourceID, "guide.md"); out.State != PageDone {
		t.Fatalf("asked again: %+v", out)
	}
	f.clock.add(time.Hour)
	if list := failedPages(t, f.s, bob); len(list) != 0 {
		t.Fatalf("one that ended well is listed: %+v", list)
	}
	book.broken = false
	failedPages(t, f.s, bob)
	if kept, _ := book.list(ctx); len(kept) != 0 {
		t.Fatalf("it is kept: %+v", kept)
	}
}
