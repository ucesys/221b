package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// Behind a pooler in transaction mode, the console prepares no statement
// under a name (db#11): pgx caches named statements per client connection,
// and the pooler runs the next one on whichever server session it has,
// which never saw it (26000, before PgBouncer 1.21). A server session that
// lost them (DEALLOCATE ALL, as a session handed to another client looks)
// is what the test makes.
func TestAPoolerInTransactionModeIsSentNoNamedStatement(t *testing.T) {
	cfg := dbtest.Config(t)
	// listenerHost given: host is a pooler in transaction mode (DB-06).
	cfg.ListenerHost = cfg.Host
	d := dbtest.OpenConfig(t, cfg)
	ctx := ctxT(t)
	conn, err := d.Pool().Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	var n int
	for i := range 3 {
		if err := conn.QueryRow(ctx, "SELECT $1::integer + 1", i).Scan(&n); err != nil {
			t.Fatalf("statement %d through the pooler: %v", i, err)
		}
		if _, err := conn.Exec(ctx, "DEALLOCATE ALL"); err != nil {
			t.Fatal(err)
		}
	}
}

// listenerHost may listen on another port than the pooler (db#12): the
// direct sessions (the migrations, the locks, the listener) dial
// listenerPort, here a relay in front of the server, while everything else
// goes to host:port. Before, the direct pool dialled listenerHost on the
// pooler's port.
func TestTheListenerHasAPortOfItsOwn(t *testing.T) {
	cfg := dbtest.Config(t)
	away, relayed := dbtest.NewAway(t, cfg)
	cfg.ListenerHost, cfg.ListenerPort = relayed.Host, relayed.Port
	d := dbtest.OpenConfig(t, cfg)
	ctx := ctxT(t)
	away.Cut()
	short, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := d.Migrate(short); err == nil {
		t.Fatal("the migration ran with the listener's address cut: it did not dial listenerPort")
	}
	away.Back()
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatalf("the migration through listenerPort: %v", err)
	}
	if err := (db.Config{Host: "h", Port: 6432, Name: "n", User: "u", SSLMode: "disable", MaxConns: 2, ListenerPort: 70000}).Validate(); err == nil {
		t.Error("a listenerPort of 70000 was taken")
	}
}
