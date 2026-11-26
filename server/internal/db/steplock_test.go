package db_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

func step(id int, name, sql string) db.Migration {
	sum := sha256.Sum256([]byte(sql))
	return db.Migration{ID: id, Name: name, SQL: sql, Checksum: hex.EncodeToString(sum[:])}
}

// A schema step that waits for a table another session holds does not
// freeze the tables it has taken already (db#5, db-cut-1): it gives back
// every lock after stepLockTimeout and is tried again, so the release
// before, still running during the rollout, waits on them for that long at
// most, and the step is applied once the holder lets go.
func TestAStepWaitingForATableDoesNotFreezeTheOthers(t *testing.T) {
	db.SetStepLockTimeout(t, 500*time.Millisecond)
	cfg := dbtest.Config(t)
	d := dbtest.OpenConfig(t, cfg)
	ctx := ctxT(t)
	if _, err := d.MigrateSteps(ctx, []db.Migration{step(1, "tables", "CREATE TABLE agents_x (n integer); CREATE TABLE runs_x (n integer);")}); err != nil {
		t.Fatal(err)
	}
	// A long reader of runs_x, as a replica of the release before or a
	// pg_dump holds it, for 4 seconds.
	holder, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(ctx, "SELECT * FROM runs_x"); err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		time.Sleep(4 * time.Second)
		_ = holder.Rollback(context.Background())
		close(released)
	}()
	// The step alters agents_x, then waits for runs_x.
	applied := make(chan error, 1)
	go func() {
		_, err := d.MigrateSteps(ctx, []db.Migration{step(1, "tables", "CREATE TABLE agents_x (n integer); CREATE TABLE runs_x (n integer);"),
			step(2, "columns", "ALTER TABLE agents_x ADD COLUMN effort text; ALTER TABLE runs_x ADD COLUMN effort text;")})
		applied <- err
	}()
	time.Sleep(300 * time.Millisecond)
	// The release before reads agents_x meanwhile: it waits for the step's
	// lock at most about stepLockTimeout, not until the holder lets go.
	other := dbtest.OpenConfig(t, cfg)
	start := time.Now()
	var n int
	if err := other.Pool().QueryRow(ctx, "SELECT count(*) FROM agents_x").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("a read of a table the step had taken waited %s, while another table was held", took)
	}
	select {
	case <-released:
	case err := <-applied:
		t.Fatalf("the step was applied, or failed, while its table was held: %v", err)
	}
	select {
	case err := <-applied:
		if err != nil {
			t.Fatalf("the step failed after its table was let go: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the step was not applied after its table was let go")
	}
	var cols int
	if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM information_schema.columns WHERE column_name = 'effort' AND table_name IN ('agents_x', 'runs_x')").Scan(&cols); err != nil || cols != 2 {
		t.Fatalf("the step left %d of its 2 columns: %v", cols, err)
	}
}
