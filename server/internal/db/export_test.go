package db

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// MigrateTo applies the schema's steps up to the one numbered last and no
// further: what a test of a later step needs, to put rows in before it.
func (d *DB) MigrateTo(ctx context.Context, last int) (int, error) {
	steps, err := Migrations()
	if err != nil {
		return 0, err
	}
	var upTo []Migration
	for _, m := range steps {
		if m.ID <= last {
			upTo = append(upTo, m)
		}
	}
	return d.migrate(ctx, upTo)
}

// MigrateSteps applies the steps given, as Migrate applies the build's.
func (d *DB) MigrateSteps(ctx context.Context, steps []Migration) (int, error) {
	return d.migrate(ctx, steps)
}

// SetStepLockTimeout sets how long a step waits for a lock, until the test
// ends.
func SetStepLockTimeout(t interface{ Cleanup(func()) }, d time.Duration) {
	was := stepLockTimeout
	stepLockTimeout = d
	t.Cleanup(func() { stepLockTimeout = was })
}

// Unreachable and Note are what a call's error is made of (note), for the
// test of what a person is shown.
func Unreachable(err error) bool { return unreachable(err) }

func (d *DB) Note(err error) error { return d.note(err) }

// BeforeConnect is what a pool of a database of cfg runs before each
// connection, for the tests of the IAM tokens (DB-83).
func BeforeConnect(cfg Config) func(context.Context, *pgx.ConnConfig) error {
	return newDB(cfg, slog.New(slog.DiscardHandler)).password
}
