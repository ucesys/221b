package jobs

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/options"
)

// Editors saved before 0.15.1 may name a role that only reads: it is left
// out where the list is read, the Admin beside it stays an editor, and an
// Admin's own save of a job, which saves the settings beside it, is no
// change of them that only a SuperAdmin makes.
func TestEditorsSavedBefore0151(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	if err := d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO options (option_id, value, updated_by) VALUES ('jobs.editors', '["admin", "superViewer", "viewer"]', 'root@example.com')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	pg := NewJobsPG(d)
	var rec jobsRecord
	if _, err := loadJSON(ctx, pg, JobsKey, &rec); err != nil {
		t.Fatal(err)
	}
	if e := rec.Settings.Editors; len(e) != 1 || e[0] != "admin" {
		t.Fatalf("the editors: %v", e)
	}
	admin := options.WithAuthor(ctx, options.Author{Email: "al@example.com"})
	if err := update(admin, pg, JobsKey, func(r *jobsRecord) error { r.Next++; return nil }, func(r *jobsRecord) []byte { b, _ := json.Marshal(r); return b }); err != nil {
		t.Fatalf("an Admin's save: %v", err)
	}
}
