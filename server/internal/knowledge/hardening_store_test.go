package knowledge

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// knowledge#12, knowledge-cut-20: a sync whose excerpts do not all fit in
// the wiki's store in the database writes what fits, with the manifest,
// fails its run visibly, and keeps what did not fit to be read again (an
// upload's text held, not let go); once there is room, the next sync
// reads it.
func TestASyncThatDoesNotFitWritesWhatFits(t *testing.T) {
	f := newFixture(t)
	d := dbtest.Open(t)
	store := NewDBStore(d, 400<<10)
	f.s = New(Options{Backend: testStore(t), Store: store, Model: f.model, Console: f.console, Proposer: f.props, Dir: t.TempDir(), Now: f.clock.now,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	t.Cleanup(f.s.Wait)
	add := func(name string, n int) {
		t.Helper()
		if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: name, Data: []byte("# " + name + "\n\n" + prose(strings.TrimSuffix(name, ".md"), n))}); err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
	}
	add("small.md", 150<<10)
	add("large.md", 300<<10)
	st, _ := f.s.Status(ctx)
	if st.Last == nil || !strings.Contains(strings.Join(st.Last.Errors, "\n"), "full") {
		t.Fatalf("a sync that does not fit says nothing: %+v", st.Last)
	}
	f.s.mu.RLock()
	small, large := f.s.manifest.Items[itemKey(AddedSourceID, "small.md")], f.s.manifest.Items[itemKey(AddedSourceID, "large.md")]
	f.s.mu.RUnlock()
	if small == nil || small.Gone || small.Version == "" {
		t.Fatalf("what was written before is lost: %+v", small)
	}
	if large != nil && large.Version != "" {
		t.Fatalf("what did not fit counts as read: %+v", large)
	}
	if !f.s.holds(AddedSourceID, "large.md") {
		t.Fatal("the text of what did not fit was let go")
	}
	// Room again: the next sync reads it.
	if _, err := f.s.RemoveUpload(ctx, admin, AddedSourceID, "small.md"); err != nil {
		t.Fatal(err)
	}
	res, err := f.s.SyncWith(ctx, SyncRequest{Source: AddedSourceID, By: "test"})
	if err != nil || len(res.Errors) > 0 || res.Read != 1 {
		t.Fatalf("the sync after: %+v %v", res, err)
	}
	if !found(f.s.Search("large service keeps its state", "excerpt", 6), "large") {
		t.Fatal("what did not fit is not read once there is room")
	}
}
