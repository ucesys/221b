package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/fixes"
	"github.com/ucesys/221b/server/internal/kv"
)

// failsOnce is a record set whose first copy fails, as one does when the
// database is slow at the start, and whose later copies are made.
type failsOnce struct {
	movedDoc
	tried *atomic.Int32
}

func (f failsOnce) Import(ctx context.Context, from kv.Backend, source string) (bool, error) {
	if f.tried.Add(1) == 1 {
		return false, errors.New("the copy's minute ran out")
	}
	return f.movedDoc.Import(ctx, from, source)
}

// fixIDs reads the fixes' document through b, by id.
func fixIDs(t *testing.T, b kv.Backend) (ids []string, next int, version string) {
	t.Helper()
	raw, version, err := b.LoadKey(t.Context(), fixes.Key)
	if errors.Is(err, kv.ErrNotFound) {
		return nil, 0, version
	}
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Next  int `json:"next"`
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, it := range doc.Items {
		ids = append(ids, it.ID)
	}
	return ids, doc.Next, version
}

// A record set whose one-time copy failed at the start is not taken for one
// the database holds (cards#3, db#8): it is read from the ConfigMap while
// the database holds none of it, so what a save writes is the ConfigMap's
// records with the change, and the next copy leaves that save as it is.
// Before, the key went to the database at once: the fixes of before were
// not there, a new fix was numbered FX-1 again, and the next start's copy
// wrote the ConfigMap's FX-1 over it.
func TestARecordSetWhoseCopyFailedIsReadFromItsConfigMap(t *testing.T) {
	ctx := t.Context()
	d := dbtest.Open(t)
	cm := newOldConfigMap("r-casework", map[string]string{fixes.Key: oneFix})
	var tried atomic.Int32
	w := &wiring{log: slog.Default(), database: d}
	b := w.inTables(ctx, cm, func(d *db.DB) map[string]movedDoc {
		return map[string]movedDoc{fixes.Key: failsOnce{fixes.NewPG(d), &tried}}
	})
	ids, next, version := fixIDs(t, b)
	if strings.Join(ids, ",") != "FX-1" || next != 2 {
		t.Fatalf("after a failed copy the console reads fixes %v, next %d; want the ConfigMap's FX-1, next 2", ids, next)
	}
	// A fix is added, as the service adds one: read, change, save.
	add := `{"next":3,"items":[` + strings.TrimSuffix(strings.SplitN(oneFix, `"items":[`, 2)[1], `]}`) +
		`,{"id":"FX-2","title":"Drain the node","status":"active","created":"2026-11-26T02:00:00Z","updated":"2026-11-26T02:00:00Z","createdBy":"amy","updatedBy":"amy"}]}`
	if _, err := b.SaveKey(ctx, fixes.Key, []byte(add), version); err != nil {
		t.Fatalf("saving a fix while the copy waits: %v", err)
	}
	if n := fixRows(t, d); n != 2 {
		t.Fatalf("the save left %d fixes in the database, want the ConfigMap's and the new one", n)
	}
	// The next start copies: the save is kept as it is, and the copy is
	// recorded, so the ConfigMap goes.
	w2 := &wiring{log: slog.Default(), database: d}
	b2 := w2.inTables(ctx, cm, fixesIn)
	if ids, next, _ := fixIDs(t, b2); strings.Join(ids, ",") != "FX-1,FX-2" || next != 3 {
		t.Fatalf("after the next start's copy: fixes %v, next %d", ids, next)
	}
	if copied, err := d.Imported(ctx, fixes.NewPG(d).ImportID()); err != nil || !copied {
		t.Fatalf("the copy is not recorded: %v %v", copied, err)
	}
	w2.removeCopiedSources(ctx)
	if !cm.isGone() {
		t.Fatal("the ConfigMap of before is kept after its record set was copied")
	}
}
