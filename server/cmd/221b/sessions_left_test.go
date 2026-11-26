package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// A start whose session copy is made but whose emptying never runs (the
// database cannot say the copy was made: here, nothing records it) is not
// taken for done (cmd-221b#7): the retry is armed. Before, only the
// emptying set the flag, so a start that never reached it armed nothing,
// and the copied session Secrets stayed whole until the next start. A copy
// that fails arms none; an emptying that goes through leaves none.
func TestASessionCopyWhoseEmptyingNeverRanIsTriedAgain(t *testing.T) {
	w := &wiring{database: dbtest.Open(t), log: slog.New(slog.DiscardHandler)}
	ctx := t.Context()
	emptied := 0
	empty := func(context.Context) (int, error) { emptied++; return 0, nil }
	copied := func(context.Context) (int, error) { return 2, nil }
	if !w.moveSessions(ctx, "secret/test-sessions", "the test's sessions", copied, empty) || emptied != 0 {
		t.Fatalf("a copy whose emptying never ran (emptied %d) is taken for done", emptied)
	}
	failing := func(context.Context) (int, error) { return 0, context.DeadlineExceeded }
	if w.moveSessions(ctx, "secret/test-sessions-2", "the test's sessions", failing, empty) {
		t.Fatal("a copy that failed armed the retry")
	}
	// Once the copy is recorded, the emptying runs and goes through.
	if _, err := w.database.Pool().Exec(ctx, "INSERT INTO imports (import_id, source, record_count) VALUES ('secret/test-sessions-3', 'secret', 2)"); err != nil {
		t.Fatal(err)
	}
	if w.moveSessions(ctx, "secret/test-sessions-3", "the test's sessions", copied, empty) || emptied != 1 {
		t.Fatalf("an emptying that went through (emptied %d) left the retry armed", emptied)
	}
}
