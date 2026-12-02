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

// ProbeOnly makes a handle of cfg without connecting, probes the database
// as a call that met it would have it probed, and says whether the probe
// found it answering, unable to say, or away.
func ProbeOnly(ctx context.Context, cfg Config) (answered, away bool, err error) {
	d := newDB(cfg, slog.New(slog.DiscardHandler))
	if d.pool, err = d.open(ctx, cfg.Host, cfg.Port, 2, cfg.pooled()); err != nil {
		return false, false, err
	}
	defer d.pool.Close()
	host, port := cfg.direct()
	if d.direct, err = d.open(ctx, host, port, 2, false); err != nil {
		return false, false, err
	}
	defer d.direct.Close()
	found, err := d.probe()
	return found == answers, found == silent, err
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
