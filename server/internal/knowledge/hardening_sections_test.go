package knowledge

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// knowledge#5: a heading of more than 60 bytes of letters that take two
// (about 30 Cyrillic ones) is cut on a letter, never inside one: its
// section's key is the same in the manifest as in its excerpt's path, so
// removing the document removes the section from the search.
func TestALongNonASCIIHeadingIsCutOnALetter(t *testing.T) {
	heading := "Восстановление резервной копии базы данных"
	a := anchorOf([]string{heading})
	if !utf8.ValidString(a) || len(a) > 60 || !strings.HasPrefix(a, "восстановление-резервной") {
		t.Fatalf("the anchor %q", a)
	}
	f := newFixture(t)
	doc := "# Runbook\n\n" + prose("intro", 20<<10) + "## " + heading + "\n\nThe zebrafish restore runs from the archive.\n\n" + prose("restore", 20<<10) + "## Other\n\n" + prose("other", 20<<10)
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "runbook.md", Data: []byte(doc)}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	if !found(f.s.Search("zebrafish restore archive", "excerpt", 6), "zebrafish") {
		t.Fatal("the section is not searched")
	}
	// An excerpt an earlier build kept at the path of a key cut inside a
	// letter, the manifest holding it with U+FFFD.
	raw := itemKey(AddedSourceID, "runbook.md#runbook/восстановление-резервной-копии-\xd0")
	b, _ := json.Marshal(Excerpt{Key: raw, Source: AddedSourceID, Kind: SourceUpload, Title: "Runbook", Chunks: []string{"The kingfisher restore of before."}})
	if err := f.store.Write(ctx, []Change{{Path: excerptPath(raw), Body: b}}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if !found(f.s.Search("kingfisher", "excerpt", 6), "kingfisher") {
		t.Fatal("the stray excerpt is not searched")
	}
	if _, err := f.s.RemoveUpload(ctx, admin, AddedSourceID, "runbook.md"); err != nil {
		t.Fatal(err)
	}
	if found(f.s.Search("zebrafish restore archive", "excerpt", 6), "zebrafish") {
		t.Fatal("a removed document's section is still searched")
	}
	if found(f.s.Search("kingfisher", "excerpt", 6), "kingfisher") {
		t.Fatal("a removed document's stray excerpt is still searched")
	}
}

// found says a hit's text holds a word.
func found(hits []Hit, word string) bool {
	for _, h := range hits {
		if strings.Contains(h.Text, word) {
			return true
		}
	}
	return false
}

// knowledge#7: a document removed while a sync reads its new, long
// version is gone with every section that version added: none is
// written live, listed nowhere, nor searched.
func TestARemovalDuringASyncTakesTheNewSections(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "guide.md", Data: []byte("# Guide\n\nShort.")}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	started, release := holdOn(f, "added:guide.md#")
	long := "# Guide\n\n## One\n\nThe zebrafish rotation.\n\n" + prose("one", 30<<10) + "## Two\n\n" + prose("two", 30<<10)
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "guide.md", Data: []byte(long)}); err != nil {
		t.Fatal(err)
	}
	wait(t, started, "the sync's draft of the long version")
	if _, err := f.s.RemoveUpload(ctx, admin, AddedSourceID, "guide.md"); err != nil {
		t.Fatal(err)
	}
	close(release)
	f.s.Wait()
	if found(f.s.Search("zebrafish rotation", "excerpt", 6), "zebrafish") {
		t.Fatal("a section of the removed document is searched")
	}
	f.s.mu.RLock()
	defer f.s.mu.RUnlock()
	for k, st := range f.s.manifest.Items {
		if st.Of == "guide.md" && !st.Gone {
			t.Fatalf("a section of the removed document is live: %s", k)
		}
	}
}

// knowledge#10: the pages Mycroft drafted from a long document's sections
// are the document's: its row, its details and its removal name them (so
// the review offer of MY-14 appears), and a long correction is drafted.
func TestALongDocumentsPagesAreItsSections(t *testing.T) {
	f := newFixture(t)
	long := "# Handbook\n\n## Restore\n\n" + prose("restore", 30<<10) + "## Backups\n\n" + prose("backups", 30<<10)
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "handbook.md", Data: []byte(long)}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	if it := uploadOf(t, f, "handbook.md"); len(it.Pages) == 0 {
		t.Fatalf("the document's row names no page: %+v", it)
	}
	page, err := f.s.Items(ctx, admin, ItemsQuery{Source: AddedSourceID})
	if err != nil || len(page.Items) != 1 || page.Items[0].Pages == 0 {
		t.Fatalf("the items' page: %+v %v", page.Items, err)
	}
	d, err := f.s.Item(ctx, admin, AddedSourceID, "handbook.md")
	if err != nil || len(d.Pages) == 0 {
		t.Fatalf("the document's details: %+v %v", d.Pages, err)
	}
	res, err := f.s.RemoveUpload(ctx, admin, AddedSourceID, "handbook.md")
	if err != nil || len(res.Pages) == 0 {
		t.Fatalf("removing it names no page: %+v %v", res, err)
	}
	// A correction over 24 KiB is read by section, and drafted.
	f.model.mu.Lock()
	f.model.reply = redraft
	f.model.mu.Unlock()
	approvedPage(t, f, backupsPath, "Backups", "Backups are kept 30 days on nas-1.")
	if _, err := f.s.Outdated(ctx, bob, backupsPath, "# Correction\n\n## Retention\n\n"+prose("retention", 20<<10)+"## Where\n\n"+prose("where", 20<<10)); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	c, err := f.s.PendingCorrection(ctx, backupsPath)
	if err != nil || c == nil || c.State != CorrectionDrafted {
		t.Fatalf("a long correction: %+v %v", c, err)
	}
}

// knowledge-cut-2: a long document whose front matter's version changes
// tags all its sections with it, also those whose text did not change.
func TestASectionKeepsItsDocumentsTags(t *testing.T) {
	f := newFixture(t)
	doc := func(version string) []byte {
		return []byte("---\nproduct: kubernetes\nversion: " + version + "\n---\n\n# Guide\n\n## One\n\n" + prose("one", 20<<10) + "## Two\n\n" + prose("two", 20<<10))
	}
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "guide.md", Data: doc("1.32")}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "guide.md", Data: doc("1.33")}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	f.s.mu.RLock()
	defer f.s.mu.RUnlock()
	n := 0
	for p, file := range f.s.files {
		var e Excerpt
		if !strings.HasPrefix(p, ExcerptsDir) || json.Unmarshal(file.Body, &e) != nil || len(e.Chunks) == 0 || !strings.HasPrefix(e.Key, "added:guide.md#") {
			continue
		}
		n++
		if e.ProductVersion != "1.33" {
			t.Errorf("the section %s is tagged %q", e.Key, e.ProductVersion)
		}
	}
	if n < 2 {
		t.Fatalf("%d sections", n)
	}
}

// knowledge-cut-14: a sync's report counts documents, not their
// sections: a long document read for the search alone is one item.
func TestTheReportCountsDocuments(t *testing.T) {
	f := newFixture(t)
	long := "# Guide\n\n## One\n\n" + prose("one", 20<<10) + "## Two\n\n" + prose("two", 20<<10) + "## Three\n\n" + prose("three", 20<<10)
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "guide.md", Data: []byte(long), Trust: ptr(TrustNormal)}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	st, _ := f.s.Status(ctx)
	if st.Last == nil || st.Last.Read != 1 || !strings.Contains(st.Last.Text, " 1 of the changed items were indexed") {
		t.Fatalf("the report: %+v", st.Last)
	}
}
