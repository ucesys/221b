package main

import (
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/leader"
)

// A single replica, with no Lease, always leads: nothing changes for it.
func TestASingleReplicaAlwaysReads(t *testing.T) {
	e := leader.New(leader.Options{})
	if !e.Single() || !e.IsLeader() {
		t.Fatal("a replica without a Lease client stands alone and leads")
	}
	act := leader.NewActivity(false)
	if e.Single() {
		act.Set(true)
	}
	if !act.Active() || act.Standby() {
		t.Fatal("a single replica reads from the start")
	}
}

// Losing the Lease makes a warm standby stop its pollers and nothing
// more; a cold standby, whose watches cannot start again, exits instead
// (ADR-70).
func TestLosingTheLeaseStopsAWarmStandbyAndEndsAColdOne(t *testing.T) {
	for _, warm := range []bool{true, false} {
		act := leader.NewActivity(warm)
		var states []bool
		act.OnChange(func(active bool) { states = append(states, active) })
		exits := 0
		onLead, onStop := roleSwitch(act, func() { exits++ })
		onLead()
		if !act.Active() {
			t.Fatalf("warm=%v: winning the Lease did not make the replica active", warm)
		}
		onStop()
		if act.Active() || len(states) != 2 || states[0] != true || states[1] != false {
			t.Fatalf("warm=%v: the readers saw %v", warm, states)
		}
		if warm && exits != 0 {
			t.Fatal("a warm standby exited on losing the Lease")
		}
		if !warm && exits != 1 {
			t.Fatalf("a cold standby exited %d times on losing the Lease, want once", exits)
		}
	}
}

// A stopping console is out before the kubelet kills it: the wait for
// answers and commands, their stop and closing the audit log all fit in
// the pod's termination grace period, and a short one drops the wait.
func TestStoppingFitsTheTerminationGracePeriod(t *testing.T) {
	for _, grace := range []time.Duration{20 * time.Second, 30 * time.Second, time.Hour} {
		if got := workWithin(grace) + settleWithin + closeWithin; got >= grace {
			t.Errorf("%s of grace: stopping takes %s", grace, got)
		}
	}
	if got := workWithin(20 * time.Second); got != 14*time.Second {
		t.Errorf("the chart's 20 seconds wait %s", got)
	}
	if got := workWithin(3 * time.Second); got != 0 {
		t.Errorf("3 seconds wait %s", got)
	}
}

// The audit log is kept in the database (Phase 13), for the Audit log
// page. (The test that it was kept in memory or in the ConfigMap without a
// database went with that console: DB-69.)
func TestTheAuditLogIsKeptInTheDatabase(t *testing.T) {
	d := dbtest.Open(t)
	ctx := t.Context()
	l := audit.New(audit.Options{})
	w := &wiring{auditLog: l, database: d}
	st := w.keepAudit(ctx, slog.Default())
	if _, ok := st.(*audit.PGStore); !ok || !l.Stored() || !slices.Contains(w.inDatabase, "activity") {
		t.Fatalf("store %T, stored %v, domains %v", st, l.Stored(), w.inDatabase)
	}
	l.Record(audit.Event{Action: "settings.update", Outcome: "ok"})
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := l.Events(ctx)
		if err == nil && len(got) == 1 && got[0].Action == "settings.update" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the page lists %+v: %v", got, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := st.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

// A service's singleton settings are scopes of its settings table, read
// and written there. A key no scope or table names is kept nowhere
// (DB-69): a read finds nothing, a delete deletes nothing, and a save is
// refused, so nothing is kept outside the database by oversight.
func TestSingletonSettingsAreScopesAndNothingElseIsKept(t *testing.T) {
	ctx := t.Context()
	w := &wiring{log: slog.Default(), database: dbtest.Open(t)}
	b := keptIn(w.scopes(map[string]string{"setup.json": "setup"}))
	_, version, err := b.LoadKey(ctx, "setup.json")
	if !errors.Is(err, kv.ErrNotFound) {
		t.Fatalf("a scope never saved reads %v", err)
	}
	if _, err := b.SaveKey(ctx, "setup.json", []byte(`{"dismissed":["backup","sso"]}`), version); err != nil {
		t.Fatal(err)
	}
	if got, _, err := b.LoadKey(ctx, "setup.json"); err != nil || !strings.Contains(string(got), "sso") {
		t.Fatalf("the scope reads %s: %v", got, err)
	}
	if v, _, err := b.LoadKey(ctx, "left.json"); !errors.Is(err, kv.ErrNotFound) {
		t.Fatalf("a key no scope names reads %s: %v", v, err)
	}
	if _, err := b.SaveKey(ctx, "other.json", []byte(`1`), ""); err == nil {
		t.Fatal("a key no scope names was saved")
	}
	if err := b.(kv.Deleter).DeleteKey(ctx, "left.json"); err != nil {
		t.Fatal(err)
	}
}

// The database is opened before anything that keeps records is made
// (DB-59): the sign-in's stores, the local cluster, the election, the
// connections, the settings and the credentials are wired after it, so
// each can be given the database.
func TestTheDatabaseIsOpenedBeforeTheStoresAreMade(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(src), "\nfunc serve(")
	if !ok {
		t.Fatal("main.go has no run")
	}
	opened := strings.Index(body, "w.wireDatabase(ctx)")
	if opened < 0 {
		t.Fatal("run does not open the database")
	}
	// The check for the records of before 0.13 is before the schema's
	// first step (owner-32).
	check, migrated := strings.Index(body, "w.checkRecordsOfBefore(ctx)"), strings.Index(body, "w.migrateDatabase(ctx)")
	if check < opened || migrated < check {
		t.Errorf("the database is opened at %d, checked at %d and its schema brought up to date at %d, not in that order", opened, check, migrated)
	}
	opened = migrated
	for _, later := range []string{"w.wireAuth(ctx)", "w.wireLocalCluster()", "w.startAuth(ctx)", "w.wireLeader(ctx)", "w.wireClusters(ctx)", "w.wireSettings(ctx)", "w.wireCredentials(", "w.manager.Start(ctx)"} {
		if i := strings.Index(body, later); i < 0 || i < opened {
			t.Errorf("%s is not after the database is opened (at %d, the database at %d)", later, i, opened)
		}
	}
}
