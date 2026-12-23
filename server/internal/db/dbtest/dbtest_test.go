package dbtest

import (
	"context"
	"testing"

	"github.com/ucesys/221b/server/internal/db"
)

// Two tests' databases are copies of the migrated template: each has every
// step of this build applied, with its file's checksum, and neither sees
// the other's rows.
func TestEachTestsDatabaseIsMigratedAndItsOwn(t *testing.T) {
	steps, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, b := Open(t), Open(t)
	for _, d := range []*db.DB{a, b} {
		var n int
		var last string
		if err := d.Pool().QueryRow(ctx, "SELECT count(*), max(checksum) FILTER (WHERE schema_migration_id = $1) FROM schema_migrations", len(steps)).Scan(&n, &last); err != nil {
			t.Fatal(err)
		}
		if n != len(steps) || last != steps[len(steps)-1].Checksum {
			t.Fatalf("%d steps applied, the last with %.12s; want %d, %.12s", n, last, len(steps), steps[len(steps)-1].Checksum)
		}
	}
	if _, err := a.Pool().Exec(ctx, "CREATE TABLE only_in_a (x int)"); err != nil {
		t.Fatal(err)
	}
	var there bool
	if err := b.Pool().QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_tables WHERE tablename = 'only_in_a')").Scan(&there); err != nil {
		t.Fatal(err)
	}
	if there {
		t.Fatal("a table made in one test's database is in the other's")
	}
	name, err := TemplateName()
	if err != nil {
		t.Fatal(err)
	}
	var tmpl, conns bool
	if err := a.Pool().QueryRow(ctx, "SELECT datistemplate, datallowconn FROM pg_database WHERE datname = $1", name).Scan(&tmpl, &conns); err != nil {
		t.Fatalf("the template %s: %v", name, err)
	}
	if !tmpl || conns {
		t.Fatalf("the template %s: a template %v, takes connections %v", name, tmpl, conns)
	}
}
