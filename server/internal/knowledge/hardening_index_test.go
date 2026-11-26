package knowledge

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// knowledge#2, db#2: a NUL byte in a source's text (a UTF-16 file without
// its BOM is valid UTF-8 full of them) no longer stops the index: it is
// taken out of what is written, and a document the database still refuses
// is skipped and logged while every other document is written, the
// approved pages after it too.
func TestOneBadDocumentDoesNotStopTheIndex(t *testing.T) {
	d := dbtest.Open(t)
	store := NewMemoryStore()
	leader := pgReplica(t, d, store, true)
	// UTF-16LE without a BOM: each ASCII byte followed by 0x00.
	var utf16 strings.Builder
	for _, r := range "The backup of db-7 runs at night." {
		utf16.WriteRune(r)
		utf16.WriteByte(0)
	}
	// A title too long for a tsvector (1 MiB), which no stripping helps.
	var huge strings.Builder
	for i := range 160000 {
		fmt.Fprintf(&huge, "w%07d ", i)
	}
	page := Page{Path: "pages/runbook/backups.md", Title: "Backups", Kind: "runbook", Body: "The nightly backup of the shop's database, and how to restore it."}
	if err := store.Write(ctx, []Change{
		excerptFile("documents:a-notes.txt", "Notes\x00", utf16.String()),
		excerptFile("documents:b-huge.md", huge.String(), "The zebrafish rotation."),
		excerptFile("documents:c-network.md", "Network", "The database db-3 sits behind the firewall fw-1."),
		{Path: page.Path, Body: page.Format()},
		{Path: ManifestPath, Body: newManifest().encode()},
	}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := leader.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	if res, err := leader.SyncIndex(ctx); err != nil {
		t.Fatalf("the index stops at a bad document: %+v %v", res, err)
	}
	if docs, _, err := leader.pg.Count(ctx); err != nil || docs != 3 {
		t.Fatalf("%d documents indexed, not the 3 the database takes: %v", docs, err)
	}
	if hits := leader.Search("backup db-7", "excerpt", 6); len(hits) == 0 || hits[0].Source != "documents:a-notes.txt" || strings.ContainsRune(hits[0].Text, 0) || !strings.Contains(hits[0].Text, "The backup of db-7") {
		t.Fatalf("the text with its NULs taken out: %+v", hits)
	}
	if hits := leader.Search("restore the backup", "page", 6); len(hits) != 1 || hits[0].Path != page.Path {
		t.Fatalf("the page after a bad document: %+v", hits)
	}
}
