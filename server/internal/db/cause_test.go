package db_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// What is not the database away is not reported as the database away
// (db#13): a transaction's own failure, a call to the Kubernetes API made
// inside it that was reset or ran out of time, comes back as it is, with
// its cause, and the health does not change; and a schema step that waits
// for a lock past its time says so, not "the database is unavailable".
func TestOnlyTheDriverSaysTheDatabaseIsAway(t *testing.T) {
	d := dbtest.Open(t)
	ctx := ctxT(t)
	reset := fmt.Errorf("reading the variable's Secret: %w", &url.Error{Op: "Get", URL: "https://10.43.0.1:443/api/v1/namespaces/x/secrets/y", Err: syscall.ECONNRESET})
	late := fmt.Errorf("asking the API server: %w", context.DeadlineExceeded)
	for _, own := range []error{reset, late, errors.New("unexpected EOF reading the chart")} {
		err := d.Tx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT 1"); err != nil {
				return err
			}
			return own
		})
		if errors.Is(err, db.ErrUnavailable) || err != own {
			t.Errorf("a transaction that failed of itself (%v) returned %v", own, err)
		}
		if err := d.Snapshot(ctx, func(q db.Querier) error { return own }); err != own {
			t.Errorf("a read that failed of itself (%v) returned %v", own, err)
		}
	}
	if !d.Health().Available {
		t.Error("a transaction's own failure changed the health")
	}
	// What the driver met inside a transaction is still the database not
	// reached: its time ran out on the way.
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	err := d.Tx(short, func(tx pgx.Tx) error { _, err := tx.Exec(short, "SELECT pg_sleep(5)"); return err })
	if !errors.Is(err, db.ErrUnavailable) {
		t.Errorf("a statement whose time ran out in the driver returned %v", err)
	}
	// A refusal keeps its code, for code that asks.
	err = d.Tx(ctx, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, "SELECT 1/0"); return err })
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "22012" {
		t.Errorf("a refusal returned %v", err)
	}

	// A step that waits for the schema's lock past its time.
	holder, err := d.Pool().Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_lock(x'323231425343484d'::bigint)"); err != nil {
		t.Fatal(err)
	}
	wait, cancelWait := context.WithTimeout(ctx, time.Second)
	defer cancelWait()
	_, err = d.Migrate(wait)
	if err == nil || errors.Is(err, db.ErrUnavailable) || !strings.Contains(err.Error(), "lock") {
		t.Errorf("a migration that waited for the schema's lock past its time returned %v", err)
	}
	_, _ = holder.Exec(ctx, "SELECT pg_advisory_unlock_all()")
}
