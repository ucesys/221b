package knowledge

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ucesys/221b/server/internal/db"
)

// The indexes of the search made beside its tables, each with CREATE
// INDEX CONCURRENTLY, so the tables are written meanwhile (check-8). A
// build the server ends half-way (a restart, a failover, a cancel) leaves
// its index invalid: no search uses it, every write keeps it, and IF NOT
// EXISTS takes it for the index. So an index is looked at (indisvalid)
// before and after it is made, and an invalid one is dropped and made
// again.
//
// An index still being built is invalid too, and is never dropped. Who
// builds it says nothing: another console, one of an earlier release that
// takes no lock of ours, or a console that has gone, whose build the
// server finishes. What every build holds, from before its index is seen
// until it is valid, is a SHARE UPDATE EXCLUSIVE lock on the table, so
// dropInvalid takes that lock, looks again and drops the index in one
// transaction: while a build runs it gets no lock, and while it has the
// lock no build runs.
//
// It never waits for that lock, and one console at a time makes an index
// (indexLock): a build waits for the transactions older than it, and one
// of those that waits for the build's lock, another build of the index
// too, is a deadlock, which PostgreSQL ends by stopping either, the
// build among them.

// errIndexBusy is an invalid index left alone: it may be being built, or
// something else works on its table.
var errIndexBusy = errors.New("the index is being built, or its table is being worked on")

// indexLock is the advisory lock a console makes or drops an index
// under. It goes with its console, whose build may go on: it says only
// that no other console of this release begins one.
const indexLock = "knowledge-indexes"

// dropWait bounds how long dropping an invalid index, its table's lock in
// hand, waits for the table's reads and writes to end, and so how long
// those behind it wait.
const dropWait = 2 * time.Second

// When an index that is not there yet is tried again: one that was busy,
// and one that could not be made.
const (
	indexBusyAgain = 5 * time.Minute
	indexAgain     = time.Hour
)

// indexTries are a process's attempts at the indexes, by name.
type indexTries struct {
	mu sync.Mutex
	by map[string]*indexTry
}

type indexTry struct {
	done, logged bool
	// next is when it is tried again.
	next time.Time
}

// due says whether to look at an index now, and takes the attempt: no
// other is due until it ended, or for indexAgain. A valid one never is.
func (t *indexTries) due(name string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.by == nil {
		t.by = map[string]*indexTry{}
	}
	x := t.by[name]
	if x == nil {
		x = &indexTry{}
		t.by[name] = x
	}
	if x.done || now.Before(x.next) {
		return false
	}
	x.next = now.Add(indexAgain)
	return true
}

// ended notes how an attempt went, and says whether to warn of it: of
// the first failure of each index, not of a busy one.
func (t *indexTries) ended(name string, err error, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	x := t.by[name]
	switch {
	case err == nil:
		x.done = true
		return false
	case errors.Is(err, errIndexBusy):
		x.next = now.Add(indexBusyAgain)
		return false
	}
	x.next = now.Add(indexAgain)
	warn := !x.logged
	x.logged = true
	return warn
}

// makeIndex makes an index of a table with create, a CREATE INDEX
// CONCURRENTLY IF NOT EXISTS of its name, when it is due. One that cannot
// be made is logged, with what the search does without it.
func (x *PGIndex) makeIndex(ctx context.Context, table, name, create, without string) {
	if !x.tries.due(name, time.Now()) {
		return
	}
	err := x.ensureIndex(ctx, table, name, create)
	warn := x.tries.ended(name, err, time.Now())
	switch {
	case err == nil:
	case warn:
		x.log.Warn("an index of the knowledge search could not be made; "+without, "index", name, "err", err)
	default:
		x.log.Debug("an index of the knowledge search is not there yet", "index", name, "err", err)
	}
}

// ensureIndex makes an index of a table unless a valid one is there, in
// place of one an interrupted build left invalid. errIndexBusy when the
// one there may still be being built.
func (x *PGIndex) ensureIndex(ctx context.Context, table, name, create string) error {
	if _, valid, err := x.indexValid(ctx, table, name); err != nil || valid {
		return err
	}
	lock, ok, err := x.d.TryLock(ctx, indexLock)
	if err != nil {
		return err
	}
	if !ok {
		return errIndexBusy
	}
	defer lock.Unlock()
	// Another console may have made it, or begun to, until it had the lock.
	found, valid, err := x.indexValid(ctx, table, name)
	if err != nil || valid {
		return err
	}
	if found {
		if err := x.dropInvalid(ctx, table, name); err != nil {
			return err
		}
	}
	if err := x.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, create)
		return err
	}); err != nil {
		return err
	}
	// A console of an earlier release, which takes no indexLock, may have
	// begun one first, which IF NOT EXISTS took for it.
	if _, valid, err = x.indexValid(ctx, table, name); err == nil && !valid {
		err = errIndexBusy
	}
	return err
}

// indexValid says whether a table has an index of a name, and whether it
// is valid.
func (x *PGIndex) indexValid(ctx context.Context, table, name string) (found, valid bool, err error) {
	err = x.d.Do(ctx, func(q db.Querier) error {
		err := q.QueryRow(ctx, `SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
			WHERE i.indrelid = $1::text::regclass AND c.relname = $2`, table, name).Scan(&valid)
		found = err == nil
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return found, valid, err
}

// dropInvalid drops a table's index of a name if it is invalid and no
// build runs on the table; errIndexBusy when one may. A valid index, or
// none any more, is left as it is.
func (x *PGIndex) dropInvalid(ctx context.Context, table, name string) error {
	dropped := false
	err := x.d.Tx(ctx, func(tx pgx.Tx) error {
		dropped = false
		if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL lock_timeout = %d", dropWait.Milliseconds())); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "LOCK TABLE "+pgx.Identifier{table}.Sanitize()+" IN SHARE UPDATE EXCLUSIVE MODE NOWAIT"); err != nil {
			return err
		}
		// As it is now that no build runs: one that ran until then may
		// have made it valid.
		var schema string
		err := tx.QueryRow(ctx, `SELECT n.nspname FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE i.indrelid = $1::text::regclass AND c.relname = $2 AND NOT i.indisvalid`, table, name).Scan(&schema)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DROP INDEX "+pgx.Identifier{schema, name}.Sanitize())
		dropped = err == nil
		return err
	})
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "55P03" {
		return errIndexBusy
	}
	if err == nil && dropped {
		x.log.Info("an index of the knowledge search that an interrupted build left invalid was dropped, and is made again", "index", name)
	}
	return err
}
