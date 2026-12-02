package main

import (
	"bytes"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/config"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// lockedBuffer is a log the test reads while the console writes it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Where the sessions are kept, by what the console is given (DB-66): with
// Secrets, the database, and no session Secret is read or made; without
// Secrets (a console run by hand), no start (DB-97). With sign-in off,
// nothing is kept anywhere. A console always has its database (DB-69).
func TestWhereTheSessionsAreKept(t *testing.T) {
	ctx := t.Context()
	// An API server that is not there: the sessions do not need it.
	nowhere := &rest.Config{Host: "https://127.0.0.1:1", Timeout: 2 * time.Second}
	wire := func(d *db.DB, secrets string, mode auth.Mode) *wiring {
		t.Helper()
		w := &wiring{cfg: config.Config{ConnectionsSecrets: secrets}, log: slog.New(slog.DiscardHandler), auditLog: audit.New(audit.Options{Out: &bytes.Buffer{}}),
			restCfg: nowhere, database: d, authCfg: auth.Config{Mode: mode, SetupToken: "s3cret"}}
		if err := w.wireAuth(ctx); err != nil {
			t.Fatal(err)
		}
		return w
	}
	d := dbtest.Open(t)
	rows := func() int {
		t.Helper()
		var n int
		if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM auth_sessions").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Secrets and a database: the database.
	w := wire(d, "221b/k8s-console-221b", auth.ModeLocal)
	if _, ok := w.authCfg.SessionStore.(*auth.PGSessions); !ok || !slices.Contains(w.inDatabase, "identity") {
		t.Fatalf("with Secrets and a database: the store %T, the domains %v", w.authCfg.SessionStore, w.inDatabase)
	}
	sess := w.authSvc.Sessions().Start(auth.Session{User: auth.User{Username: "ann"}, Method: "local"})
	if n := rows(); n != 1 || sess.Signed {
		t.Fatalf("a sign-in with Secrets and a database: %d rows, signed %v", n, sess.Signed)
	}
	// Nothing is recorded as copied: there is no copy (DB-100).
	var imports int
	if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM imports").Scan(&imports); err != nil || imports != 0 {
		t.Fatalf("the start wrote %d rows of imports: %v", imports, err)
	}

	// No Secrets: no start (DB-97), nothing kept in memory.
	nw := &wiring{cfg: config.Config{}, log: slog.New(slog.DiscardHandler), auditLog: audit.New(audit.Options{Out: &bytes.Buffer{}}),
		restCfg: nowhere, database: d, authCfg: auth.Config{Mode: auth.ModeLocal, SetupToken: "s3cret"}}
	if err := nw.wireAuth(ctx); !errors.Is(err, errNoRelease) || nw.authSvc != nil {
		t.Fatalf("without Secrets the sessions are kept somewhere: %v", err)
	}
	// Sign-in off: nobody signs in, and nothing is kept anywhere.
	w = wire(d, "221b/k8s-console-221b", auth.ModeNone)
	if w.authCfg.SessionStore != nil || slices.Contains(w.inDatabase, "identity") {
		t.Fatalf("with sign-in off: the store %T, the domains %v", w.authCfg.SessionStore, w.inDatabase)
	}
}
