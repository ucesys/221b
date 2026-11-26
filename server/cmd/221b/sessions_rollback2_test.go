package main

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kube"
)

// rollbackRig is a console without the database, its sessions in Secrets,
// on a clock that a test sets ahead of (or behind) the database's, and the
// starts of the upgraded console over the same Secrets and database.
type rollbackRig struct {
	t     *testing.T
	ctx   context.Context
	d     *db.DB
	old   *auth.Sessions
	mu    sync.Mutex
	ahead time.Duration
	cs    *fake.Clientset
}

func newRollbackRig(t *testing.T) *rollbackRig {
	r := &rollbackRig{t: t, ctx: t.Context(), d: dbtest.Open(t), cs: fake.NewClientset()}
	store := r.secrets()
	wctx, cancel := context.WithCancel(r.ctx)
	t.Cleanup(cancel)
	go store.Run(wctx)
	if !store.Synced(wctx) {
		t.Fatal("the session cache did not sync")
	}
	r.old = auth.NewSessions(8*time.Hour, 7*24*time.Hour, r.now)
	r.old.Share(store, slog.New(slog.DiscardHandler))
	return r
}

func (r *rollbackRig) secrets() *kube.SessionStore {
	return kube.NewSessionStoreFor(r.cs, "221b", "k8s-console-221b", map[string]string{"app.kubernetes.io/instance": "k8s-console-221b"})
}

func (r *rollbackRig) now() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Now().Add(r.ahead)
}

// at sets the old console's clock: d from the database's now.
func (r *rollbackRig) at(d time.Duration) { r.mu.Lock(); defer r.mu.Unlock(); r.ahead = d }

// start is a start of the upgraded console.
func (r *rollbackRig) start() *auth.Sessions {
	r.t.Helper()
	w := &wiring{database: r.d, log: slog.New(slog.DiscardHandler), auditLog: audit.New(audit.Options{Out: &lockedBuffer{}}), authCfg: auth.Config{SessionIdle: 8 * time.Hour}}
	s := auth.NewSessions(8*time.Hour, 7*24*time.Hour, nil)
	s.Share(w.sessionsInDatabase(r.ctx, r.secrets()), slog.New(slog.DiscardHandler))
	return s
}

// earlier moves what imports records under the prefix back by d, as if
// it had been written d before.
func (r *rollbackRig) earlier(prefix string, d time.Duration) {
	r.t.Helper()
	if _, err := r.d.Pool().Exec(r.ctx, "UPDATE imports SET imported_at = imported_at - make_interval(secs => $2) WHERE starts_with(import_id, $1)", prefix, d.Seconds()); err != nil {
		r.t.Fatal(err)
	}
}

// One roll forward signs everyone out once, however long before it the
// rolled-back console last signed someone in (cmd-221b#6): the window for
// the replicas of the release before that still serve is measured from the
// ending, not from the sign it was done for. Before, the copy at C, the
// rolled-back console's last sign-in at C+15m and the ending at C+45m let
// an old pod's sign-in at C+46m end every session again at the next start,
// those made on the upgraded console since included.
func TestARollForwardEndsOnceHoweverLateTheLastSignWas(t *testing.T) {
	r := newRollbackRig(t)
	r.old.Start(auth.Session{User: auth.User{Username: "ann"}, Method: "local"})
	r.start()
	// The copy was 45 minutes ago.
	r.earlier(auth.SessionsImportID, 45*time.Minute)
	// The rollback: bob signs in on it at C+15m.
	r.at(-30 * time.Minute)
	r.old.Start(auth.Session{User: auth.User{Username: "bob"}, Method: "local"})
	// The roll forward at C+45m ends what was from before, and zed signs
	// in on the upgraded console.
	r.at(0)
	zed := r.start().Start(auth.Session{User: auth.User{Username: "zed"}, Method: "local"})
	// The old pod, still serving until the new one is ready, signs yan in.
	r.at(time.Minute)
	r.old.Start(auth.Session{User: auth.User{Username: "yan"}, Method: "local"})
	if _, ok := r.start().Get(zed.ID); !ok {
		t.Fatal("zed, signed in on the upgraded console, was signed out again by the same roll forward")
	}
}

// A rollback soon after a roll forward still ends the sessions (cmd-221b#3):
// a sign taken for the same roll forward does not move the window on. The
// review's minutes: the copy at 0, rollback 1 signs at 15, roll forward 1
// ends at 20, old pods sign at 22 and 24 (taken for the same roll
// forward), gus signs in upgraded at 26, rollback 2 signs hal in at 30.5,
// and roll forward 2 at 33 must end gus's session, which rollback 2 may
// have signed out. Before, the sign at 24 moved the window to 34.
func TestARollbackSoonAfterARollForwardStillEnds(t *testing.T) {
	r := newRollbackRig(t)
	minute := func(m float64) time.Duration { return time.Duration((m - 33) * float64(time.Minute)) }
	r.old.Start(auth.Session{User: auth.User{Username: "ann"}, Method: "local"})
	r.start()
	r.earlier(auth.SessionsImportID, 33*time.Minute)
	r.at(minute(15))
	r.old.Start(auth.Session{User: auth.User{Username: "bob"}, Method: "local"})
	r.at(0)
	r.start()
	// Roll forward 1 ran at minute 20.
	r.earlier("auth/sessions-ended-after-rollback/", 13*time.Minute)
	r.at(minute(22))
	r.old.Start(auth.Session{User: auth.User{Username: "ed"}, Method: "local"})
	r.at(minute(24))
	r.old.Start(auth.Session{User: auth.User{Username: "fay"}, Method: "local"})
	r.at(0)
	gus := r.start().Start(auth.Session{User: auth.User{Username: "gus"}, Method: "local"})
	// Rollback 2.
	r.at(minute(30.5))
	r.old.Start(auth.Session{User: auth.User{Username: "hal"}, Method: "local"})
	r.at(0)
	if _, ok := r.start().Get(gus.ID); ok {
		t.Fatal("roll forward 2 ended nothing: gus's session, from before rollback 2, is live again")
	}
}
