package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// The step that keeps a failed read of a node's facts beside them gives
// the failed reads there their time, and changes no facts (owner-44).
func TestTheFailedReadsThereKeepTheirTime(t *testing.T) {
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	ctx := context.Background()
	steps, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range steps {
		if s.Name == "facts_failed" {
			if _, err := d.MigrateTo(ctx, steps[i-1].ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	worked, failed := db.NewID(), db.NewID()
	for _, q := range []string{
		"INSERT INTO hosts (host_id, name) VALUES ('" + worked + "', 'worked'), ('" + failed + "', 'failed')",
		"INSERT INTO host_facts (host_id, facts, read_at, error) VALUES ('" + worked + `', '{"os.name": "Ubuntu"}', '2026-11-04 09:00:00+00', ''), ('` + failed + "', NULL, '2026-11-04 10:00:00+00', 'refused')",
	} {
		if _, err := d.Pool().Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	row := func(id string) (readAt, failedAt *time.Time, facts *string, problem string) {
		t.Helper()
		if err := d.Pool().QueryRow(ctx, "SELECT read_at, failed_at, facts->>'os.name', error FROM host_facts WHERE host_id = $1", id).Scan(&readAt, &failedAt, &facts, &problem); err != nil {
			t.Fatal(err)
		}
		return
	}
	at := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	if readAt, failedAt, facts, problem := row(worked); readAt == nil || !readAt.Equal(at) || failedAt != nil || facts == nil || *facts != "Ubuntu" || problem != "" {
		t.Errorf("the read that worked: %v %v %v %q", readAt, failedAt, facts, problem)
	}
	if readAt, failedAt, facts, problem := row(failed); readAt != nil || failedAt == nil || !failedAt.Equal(at.Add(time.Hour)) || facts != nil || problem != "refused" {
		t.Errorf("the failed read: %v %v %v %q", readAt, failedAt, facts, problem)
	}
}
