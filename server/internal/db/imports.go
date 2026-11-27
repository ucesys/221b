package db

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// The one copy of before 0.13 this release still makes, the temporary
// wiki store's (DB-96): copied into the database once, by whichever
// replica gets there first, and the copy written down in the same
// transaction, in the table imports. Every other copy is gone (DB-100):
// imports keeps what 0.13 wrote, which a start reads to tell a release
// that ran 0.13 from one that never did, and a 0.13.2 console rolled back
// onto this schema reads to copy nothing again.

// importing runs fn behind the lock of the copy named id, waiting for a
// replica that is making that copy (db#7): a replica that started with
// another must not take a copy under way for one made, and go on with
// what depends on it against rows not committed yet.
func (d *DB) importing(ctx context.Context, id string, fn func(ctx context.Context) error) error {
	l, err := d.WaitLock(ctx, "import/"+id)
	if err != nil {
		return err
	}
	defer l.Unlock()
	return fn(ctx)
}

// ImportOnce runs copy in a transaction unless the record set named id was
// copied before, and says whether it ran. copy returns how many records it
// wrote; an error rolls everything back, and the next start tries again.
// The replicas take turns behind a lock, so two never copy the same set,
// and one that finds another copying waits for it; false and no error is
// a copy made before, never one under way (db#7).
func (d *DB) ImportOnce(ctx context.Context, id, source string, copy func(ctx context.Context, tx pgx.Tx) (int, error)) (bool, error) {
	ran := false
	err := d.importing(ctx, id, func(ctx context.Context) error {
		return d.Tx(ctx, func(tx pgx.Tx) error {
			var one int
			err := tx.QueryRow(ctx, "SELECT 1 FROM imports WHERE import_id = $1", id).Scan(&one)
			if err == nil {
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			n, err := copy(ctx, tx)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO imports (import_id, source, record_count) VALUES ($1, $2, $3)", id, source, n); err != nil {
				return err
			}
			ran = true
			return nil
		})
	})
	return ran, err
}
