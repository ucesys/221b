package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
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

// knowledge#13: an item an earlier release read and cut at 24 chunks is
// read again in whole after the upgrade, once, without being given to
// Mycroft again; an uploaded one, which cannot be, is named.
func TestAnExcerptCutBeforeIsReadAgainWhole(t *testing.T) {
	f := newFixture(t)
	var body strings.Builder
	for i := range 400 {
		fmt.Fprintf(&body, "<p>Paragraph %d of the long runbook: the shop's database is restored from the archive in order.</p>", i)
	}
	body.WriteString("<p>At the very end, the kingfisher check closes the restore.</p>")
	f.space(t, map[string]string{"Long runbook": body.String()})
	res, err := f.s.SyncWith(ctx, SyncRequest{Source: "infra", By: "test"})
	if err != nil || res.Read != 1 {
		t.Fatalf("the first read: %+v %v", res, err)
	}
	// As 0.13 kept it: one excerpt of the first 24 chunks, no sections.
	f.s.mu.RLock()
	m := f.s.manifest.clone()
	f.s.mu.RUnlock()
	var doc *ItemState
	var changes []Change
	var text []string
	for k, st := range m.Items {
		switch {
		case st.Source == "infra" && st.Of != "":
			delete(m.Items, k)
			changes = append(changes, Change{Path: excerptPath(k), Body: emptyExcerpt(k)})
		case st.Source == "infra" && st.Sections > 0:
			doc = st
		}
	}
	if doc == nil {
		t.Fatal("the long page was not read by its sections")
	}
	for _, f := range f.store.files {
		var e Excerpt
		if json.Unmarshal(f.Body, &e) == nil && e.Source == "infra" {
			// The page's start, as 0.13 kept it: never its end.
			for _, c := range e.Chunks {
				if !strings.Contains(c, "kingfisher") {
					text = append(text, c)
				}
			}
		}
	}
	doc.Sections = 0
	key := itemKey(doc.Source, doc.ID)
	b, _ := json.Marshal(Excerpt{Key: key, Source: "infra", Kind: SourceConfluence, Title: doc.Title, Version: doc.Version, Chunks: text[:oldExcerptChunks]})
	changes = append(changes, Change{Path: excerptPath(key), Body: b}, Change{Path: ManifestPath, Body: m.encode()})
	if err := f.store.Write(ctx, changes, "as 0.13 kept it"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if found(f.s.Search("kingfisher check", "excerpt", 6), "kingfisher") {
		t.Fatal("the end of the page is searched before")
	}
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "old.md", Data: []byte("# Old\n\nAn upload.")}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	up := itemKey(AddedSourceID, "old.md")
	b, _ = json.Marshal(Excerpt{Key: up, Source: AddedSourceID, Kind: SourceUpload, Title: "old.md", Chunks: text[:oldExcerptChunks]})
	if err := f.store.Write(ctx, []Change{{Path: excerptPath(up), Body: b}}, "as 0.13 kept it"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	n, uploads, err := f.s.MigrateCutExcerpts(ctx)
	if err != nil || n != 1 || len(uploads) != 1 || !strings.HasSuffix(uploads[0], "› old.md") {
		t.Fatalf("the migration: %d %v %v", n, uploads, err)
	}
	if n, _, _ := f.s.MigrateCutExcerpts(ctx); n != 0 {
		t.Fatal("the migration ran twice")
	}
	calls := len(f.model.calls())
	if res, err := f.s.SyncWith(ctx, SyncRequest{Source: "infra", By: "test"}); err != nil || res.Read != 1 {
		t.Fatalf("the read after: %+v %v", res, err)
	}
	if !found(f.s.Search("kingfisher check", "excerpt", 6), "kingfisher") {
		t.Fatal("the end of the page is not searched after the upgrade")
	}
	if len(f.model.calls()) != calls {
		t.Fatal("an unchanged page read again in whole went to Mycroft")
	}
}

// flaky is a store whose writes, or reads, fail while told to.
type flaky struct {
	Store
	failWrite, failPull atomic.Bool
}

func (s *flaky) Write(ctx context.Context, files []Change, msg string) error {
	if s.failWrite.Load() {
		return errors.New("the store refuses the write")
	}
	return s.Store.Write(ctx, files, msg)
}

func (s *flaky) Pull(ctx context.Context) (map[string]File, error) {
	if s.failPull.Load() {
		return nil, errors.New("the store cannot be read")
	}
	return s.Store.Pull(ctx)
}

// knowledge-cut-7: a document's trust set while it waits to be read again
// changes nothing when the manifest cannot be written; and once it is
// written, the change is audited even when reading the wiki after fails.
func TestADocumentsTrustIsKeptOnlyWhenWritten(t *testing.T) {
	f := newFixture(t)
	store := &flaky{Store: NewMemoryStore()}
	var audits []string
	f.s = New(Options{Backend: testStore(t), Store: store, Model: f.model, Console: f.console, Proposer: f.props, Dir: t.TempDir(), Now: f.clock.now,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Audit: func(e audit.Event) {
			if e.Action == ActionIndexSettings {
				audits = append(audits, e.Detail)
			}
		}})
	t.Cleanup(f.s.Wait)
	add := func() {
		t.Helper()
		if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "vendor.md", Data: []byte("# Vendor\n\nRestart the appliance " + f.clock.now().String())}); err != nil {
			t.Fatal(err)
		}
	}
	add()
	f.s.Wait()
	// Uploaded again, it waits for Mycroft.
	started, release := holdOn(f, "added:vendor.md")
	released := false
	t.Cleanup(func() {
		if !released {
			close(release)
		}
	})
	f.clock.add(time.Minute)
	add()
	wait(t, started, "the second read")
	store.failWrite.Store(true)
	if _, err := f.s.SetDocumentTrust(ctx, admin, AddedSourceID, "vendor.md", TrustLow); err == nil {
		t.Fatal("a trust that could not be written was taken")
	}
	f.s.pendingMu.Lock()
	p := f.s.pending[AddedSourceID+"/vendor.md"]
	f.s.pendingMu.Unlock()
	if p.setTrust {
		t.Fatalf("the waiting upload took a trust that was not written: %+v", p.trust)
	}
	store.failWrite.Store(false)
	close(release)
	released = true
	f.s.Wait()
	// Written, and the wiki not read after: audited all the same.
	store.failPull.Store(true)
	if _, err := f.s.SetDocumentTrust(ctx, admin, AddedSourceID, "vendor.md", TrustLow); err != nil {
		t.Fatalf("a trust written: %v", err)
	}
	if len(audits) != 1 || !strings.Contains(audits[0], "trust low") {
		t.Fatalf("audited: %v", audits)
	}
}
