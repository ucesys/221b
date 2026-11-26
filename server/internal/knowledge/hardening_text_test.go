package knowledge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
)

// within fails the test when f does not return within a few seconds.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s does not end", what)
	}
}

// knowledge-cut-19: text that is not UTF-8 (bytes that only continue a
// letter, with no space or full stop) is cut into chunks and sections all
// the same: the loops that cut on a letter's boundary never stop at 0.
func TestCuttingTextThatIsNotUTF8Ends(t *testing.T) {
	bad := strings.Repeat("\x80", 3*chunkSize)
	within(t, "cutting a paragraph of continuation bytes into chunks", func() {
		if got := chunks(bad); len(got) < 3 {
			t.Errorf("%d chunks", len(got))
		}
	})
	within(t, "cutting it into sections", func() {
		var out []section
		emitParts(nil, strings.Repeat("\x80", 3*sectionBytes), &out)
		if len(out) < 3 {
			t.Errorf("%d parts", len(out))
		}
	})
}

// knowledge-cut-17: fuzzy search's words are counted in letters, not
// bytes: a Cyrillic word of three letters (six bytes) is as short as an
// English one of three, and one of four is taken.
func TestFuzzyWordsCountLetters(t *testing.T) {
	if w, _ := fuzzyWords("кот ёж"); len(w) != 0 {
		t.Fatalf("short words taken: %v", w)
	}
	if w, _ := fuzzyWords("ключ"); len(w) != 1 {
		t.Fatalf("a word of four letters: %v", w)
	}
	if w, _ := fuzzyWords("db7 r74"); len(w) != 2 {
		t.Fatalf("three with a digit: %v", w)
	}
}

// knowledge-cut-3: repeated headings ("Notes", "Notes", "Notes 2") give
// every section an anchor of its own.
func TestRepeatedHeadingsHaveAnchorsOfTheirOwn(t *testing.T) {
	doc := "## Notes\n\n" + prose("a", 20<<10) + "## Notes\n\n" + prose("b", 20<<10) + "## Notes 2\n\n" + prose("c", 20<<10)
	seen := map[string]bool{}
	for _, s := range cutSections(doc) {
		if seen[s.Anchor] {
			t.Fatalf("two sections are %q", s.Anchor)
		}
		seen[s.Anchor] = true
	}
	if len(seen) != 3 {
		t.Fatalf("anchors: %v", seen)
	}
}

// knowledge-cut-4: a heading with no text under it (only subheadings) is
// no section of its own: none holds its heading's line alone.
func TestAHeadingWithoutTextIsNoSection(t *testing.T) {
	doc := "# Guide\n\n## Alpha\n\n" + prose("alpha", 20<<10) + "## Beta\n\n" + prose("beta", 20<<10) + "## Empty\n\n## Gamma\n\nSetup\n=====\n\n" + prose("gamma", 20<<10)
	for _, s := range cutSections(doc) {
		if strings.TrimSpace(strings.Trim(strings.TrimSpace(s.Text), "#=- ")) == "" || !strings.Contains(s.Text, "service keeps") {
			t.Fatalf("an empty section %q: %q", s.Anchor, s.Text)
		}
	}
}

// knowledge-cut-9: a document's YAML front matter is not read as
// headings: its last line over the closing --- is no setext heading.
func TestFrontMatterIsNoHeading(t *testing.T) {
	doc := "---\nproduct: kubernetes\nversion: 1.33\n---\n\n# Upgrade\n\n" + prose("upgrade", 30<<10)
	for _, b := range blocksOf(doc) {
		if b.level > 0 && b.title != "Upgrade" {
			t.Fatalf("a heading of the front matter: %+v", b.title)
		}
	}
	for _, s := range cutSections(doc) {
		if strings.Contains(strings.Join(s.Path, " › "), "version") {
			t.Fatalf("a section of the front matter: %v", s.Path)
		}
	}
}

// knowledge-cut-8: a source's last sync is not failed for one of its items
// that could not be read, and a page asked of Mycroft is no sync.
func TestASourcesLastSyncIsItsReads(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 11, 22, h, 0, 0, 0, time.UTC) }
	x := Source{ID: "docs", Name: "Docs", Kind: SourceGit}
	st := Status{History: []SyncResult{
		{Source: "docs", SourceName: "Docs", Started: at(0), Finished: at(1), Read: 2, Errors: []string{"Docs: “runbook.pdf” could not be read: it is encrypted"}},
	}}
	if ls := lastSync(st, x); ls == nil || ls.Failed {
		t.Fatalf("one item that could not be read fails its source: %+v", ls)
	}
	st.Last = &SyncResult{Source: "docs", SourceName: "Docs", Started: at(2), Finished: at(3), Read: 1, PageRequest: true}
	if ls := lastSync(st, x); ls == nil || !ls.At.Equal(at(1)) {
		t.Fatalf("a page request is the source's last sync: %+v", ls)
	}
}

// knowledge-cut-16: a question of the measure names its source as a
// person types it: by its id with spaces or capitals, as by its name.
func TestAMeasuredQuestionsSourceIsReadAsTyped(t *testing.T) {
	h := Hit{Kind: "excerpt", Source: "docs:runbooks/restore.md", Title: "Restore"}
	for _, src := range []string{"docs", " docs ", "DOCS", "Docs site"} {
		if !evalMatch(EvalQuestion{Source: src, Path: "restore.md"}, h, map[string]string{"docs site": "docs"}) {
			t.Errorf("the source %q does not match", src)
		}
	}
	if evalMatch(EvalQuestion{Source: "other", Path: "restore.md"}, h, map[string]string{"docs site": "docs"}) {
		t.Error("another source matches")
	}
}

// failing is Mycroft failing every request.
type failing struct{}

func (failing) CompleteAs(context.Context, string, audit.Who, string, string, string, string) (string, error) {
	return "", errors.New("the provider does not answer")
}

// knowledge-cut-18: excluding an item Mycroft never received (its model
// failed, so it is read again next time) empties its excerpt all the
// same: the item leaves the search.
func TestExcludingAnItemMycroftNeverHadEmptiesIt(t *testing.T) {
	f := newFixture(t)
	f.s.o.Model = failing{}
	home := f.conf.AddSpace("OPS")
	page := f.conf.AddPage("OPS", home, "Old platform", "The zebrafish platform ran on vm-1.")
	tok := "read-token-123456"
	if _, err := f.s.SaveSource(ctx, admin, Source{ID: "ops", Name: "OPS", Kind: SourceConfluence, BaseURL: f.conf.URL, Flavor: "datacenter", Space: "OPS"}, &tok, true); err != nil {
		t.Fatal(err)
	}
	if res := syncSource(t, f, "ops"); res.Unsent != 1 {
		t.Fatalf("the sync: %+v", res)
	}
	if !found(f.s.Search("zebrafish platform", "excerpt", 6), "zebrafish") {
		t.Fatal("its excerpt is not searched")
	}
	if _, err := f.s.Exclude(ctx, admin, "ops", ExcludeInput{Item: page}); err != nil {
		t.Fatal(err)
	}
	if found(f.s.Search("zebrafish platform", "excerpt", 6), "zebrafish") {
		t.Fatal("an excluded item Mycroft never had is still searched")
	}
}
