package main

import (
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/fixes"
)

// A copy that failed at the start is tried again while the console runs
// (cards#3), not at the next start alone: once it is made, the record set
// is the database's, and the ConfigMap of before is deleted.
func TestACopyThatFailedIsTriedAgain(t *testing.T) {
	ctx := t.Context()
	d := dbtest.Open(t)
	cm := newOldConfigMap("r-casework", map[string]string{fixes.Key: oneFix})
	var tried atomic.Int32
	w := &wiring{log: slog.Default(), database: d, copyAgainEvery: 50 * time.Millisecond}
	b := w.inTables(ctx, cm, func(d *db.DB) map[string]movedDoc {
		return map[string]movedDoc{fixes.Key: failsOnce{fixes.NewPG(d), &tried}}
	})
	if fixRows(t, d) != 0 {
		t.Fatal("the failed copy wrote rows")
	}
	if !w.copyAgain(ctx) {
		t.Fatal("the copy was not made again")
	}
	if n := fixRows(t, d); n != 1 || tried.Load() != 2 {
		t.Fatalf("after the copy again: %d fixes, %d tries", n, tried.Load())
	}
	w.removeCopiedSources(ctx)
	if !cm.isGone() {
		t.Fatal("the ConfigMap of before is kept after its copy was made again")
	}
	if ids, _, _ := fixIDs(t, b); strings.Join(ids, ",") != "FX-1" {
		t.Fatalf("the console reads %v once the ConfigMap is gone", ids)
	}
	if w.copyAgain(ctx) {
		t.Fatal("a copy is made again with none waiting")
	}
}
