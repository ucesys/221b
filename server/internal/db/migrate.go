package db

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The schema, one file per step, applied in the order of their numbers
// (DB-07). A file that has shipped in a release is never edited; a change
// is a new file. Within a release line the steps only add, so the replicas
// of the release before go on working while the new ones roll out
// (docs/upgrading.md).
//
//go:embed migrations/*.sql
var migrationFiles embed.FS

// migrationLock is the advisory lock the replicas take turns behind to
// migrate: "221B" and "schema" as two 32-bit halves.
const migrationLock int64 = 0x32323142_5343484d

// Migration is one step of the schema.
type Migration struct {
	// ID is the file's number, Name the rest of its name.
	ID   int
	Name string
	SQL  string
	// Checksum is the SHA-256 of the file, kept with the step once applied
	// so an edited file is noticed.
	Checksum string
}

// Migrations are the steps this build knows, in order.
func Migrations() ([]Migration, error) {
	return loadMigrations(migrationFiles, "migrations")
}

func loadMigrations(fsys fs.FS, dir string) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var out []Migration
	for _, e := range entries {
		num, name, ok := strings.Cut(strings.TrimSuffix(e.Name(), ".sql"), "_")
		id, err := strconv.Atoi(num)
		if !ok || err != nil || !strings.HasSuffix(e.Name(), ".sql") {
			return nil, fmt.Errorf("migration %s: name it NNNN_what.sql", e.Name())
		}
		b, err := fs.ReadFile(fsys, dir+"/"+e.Name())
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(b)
		out = append(out, Migration{ID: id, Name: name, SQL: string(b), Checksum: hex.EncodeToString(sum[:])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	for i, m := range out {
		if m.ID != i+1 {
			return nil, fmt.Errorf("migration %04d_%s: the numbers must run from 1 without gaps", m.ID, m.Name)
		}
	}
	return out, nil
}

// Migrate brings the schema to this build's. Every replica calls it at
// start; one of them does the work while the others wait on the lock, then
// find nothing left to do. It returns how many steps it applied.
//
// A database whose schema is newer than this build's is left alone and is
// not an error: during a rollout the older replicas run against the newer
// schema, which only added.
func (d *DB) Migrate(ctx context.Context) (int, error) {
	steps, err := Migrations()
	if err != nil {
		return 0, err
	}
	// Not note(): a step that waits for a lock past its time, or that the
	// database refuses, is the step's failure with its cause, and not the
	// database away (db#13). A connection not made is said as the driver
	// says it, which names no secret.
	return d.migrate(ctx, steps)
}

func (d *DB) migrate(ctx context.Context, steps []Migration) (int, error) {
	// The lock belongs to a session, so the whole migration runs on one
	// connection, a direct one.
	conn, err := d.direct.Acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLock); err != nil {
		return 0, fmt.Errorf("waiting for the schema's lock: %w", err)
	}
	defer func() {
		// Without ctx: the lock is given back also when ctx ended.
		_, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrationLock)
	}()
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		schema_migration_id integer PRIMARY KEY,
		name text NOT NULL,
		checksum text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return 0, fmt.Errorf("making the list of schema steps: %w", err)
	}
	applied := map[int]string{}
	rows, err := conn.Query(ctx, "SELECT schema_migration_id, checksum FROM schema_migrations")
	if err != nil {
		return 0, err
	}
	var id int
	var sum string
	if _, err := pgx.ForEachRow(rows, []any{&id, &sum}, func() error { applied[id] = sum; return nil }); err != nil {
		return 0, err
	}
	done := 0
	for _, m := range steps {
		if sum, ok := applied[m.ID]; ok {
			if sum != m.Checksum {
				return done, fmt.Errorf("schema step %04d_%s was applied to this database from a different file than this build's (applied %.12s, this build %.12s). A step is never edited once a database has applied it, so this database was made by another build of the schema: a development build's database is made again, empty; one made by a release is a fault to report", m.ID, m.Name, sum, m.Checksum)
			}
			continue
		}
		for try := 0; ; try++ {
			err := d.applyStep(ctx, conn, m)
			if err == nil {
				break
			}
			if !lockedOut(err) {
				return done, err
			}
			// A table the step changes is held by another session (a
			// replica of the release before reading it, a long reader, a
			// pg_dump), or two waited for each other: the step gave its
			// locks back rather than hold the tables it has while it
			// waits, and is tried again (db#5).
			pause := min(time.Second<<min(try, 4), 15*time.Second)
			d.log.Info("a schema step waits for a table another session holds; it gave back what it held and tries again", "step", fmt.Sprintf("%04d_%s", m.ID, m.Name), "in", pause.String(), "err", err)
			select {
			case <-ctx.Done():
				return done, fmt.Errorf("schema step %04d_%s: waited for tables other sessions hold until its time ran out: %w", m.ID, m.Name, err)
			case <-time.After(pause):
			}
		}
		d.log.Info("applied a schema step", "step", fmt.Sprintf("%04d_%s", m.ID, m.Name))
		done++
	}
	return done, nil
}

// stepLockTimeout is the longest a schema step waits for a lock on a table
// before it gives back every lock it took and is tried again: the time the
// replicas still running the release before may wait on a table the step
// has taken (db#5). Without it a step that waits for one table, holding
// another, froze every query of the release before on the table it held,
// until the migration's own deadline.
var stepLockTimeout = 3 * time.Second

// applyStep applies one step in a transaction of its own, waiting at most
// stepLockTimeout for each lock.
func (d *DB) applyStep(ctx context.Context, conn *pgxpool.Conn, m Migration) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL lock_timeout = %d", stepLockTimeout.Milliseconds())); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return err
	}
	// A step is several statements, which only the simple protocol
	// takes in one call.
	if _, err := tx.Conn().PgConn().Exec(ctx, m.SQL).ReadAll(); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return fmt.Errorf("schema step %04d_%s: %w", m.ID, m.Name, describe(err))
	}
	if _, err := tx.Exec(ctx, "INSERT INTO schema_migrations (schema_migration_id, name, checksum) VALUES ($1, $2, $3)", m.ID, m.Name, m.Checksum); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("schema step %04d_%s: %w", m.ID, m.Name, describe(err))
	}
	return nil
}

// lockedOut says a step failed for a lock it could not have in its time
// (55P03) or a deadlock (40P01): nothing it did was kept, and it can be
// tried again.
func lockedOut(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "55P03" || pg.Code == "40P01")
}

// SchemaVersion is the newest step the database has, 0 before the first.
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	if err := d.gate(); err != nil {
		return 0, err
	}
	var v int
	err := d.pool.QueryRow(ctx, "SELECT coalesce(max(schema_migration_id), 0) FROM schema_migrations").Scan(&v)
	return v, d.note(err)
}
