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
