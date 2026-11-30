package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/iamauth"
	"github.com/ucesys/221b/server/internal/kv"
)

// The database (Phase 13, ADR-162): PostgreSQL, the chart's bundled one or
// one the operator runs. It is the only store (DB-69): every record set
// the console keeps is kept there, and the console does not run without
// it. Nothing is copied into it from where a release before 0.13 kept its
// records (the owner, November 27, 2026: 0.14.0 upgrades only from
// 0.13.x, whose first start copied them): a release that still holds
// such records does not start (before.go).

// errNoRelease is why a console not told its release does not start
// (DB-97): the connections, the applications, the credentials and the
// sign-in sessions keep their secrets in Secrets named after the release,
// and nothing is kept in memory in their place.
var errNoRelease = errors.New("the console keeps its secrets in Secrets of its namespace, named after the release, and does not run without them (DB-97): give -release-namespace and -release-fullname; the chart does")

// errNoDatabase is why a console given no database does not start.
var errNoDatabase = errors.New("the console keeps its records in PostgreSQL and does not run without one (DB-69): name the database with -db-host and the other -db-* flags; the chart does, with database.mode bundled (the default) or external")

// databaseWait is how long a start waits for a database that does not
// answer, and databaseMigrate how long the schema's steps may take. The
// chart's startup probe (deployment.yaml) is sized from their sum. After
// the wait the console stops, and is started again: a console does not
// start without its database (DB-02).
const (
	databaseWait    = 2 * time.Minute
	databaseMigrate = 5 * time.Minute
)

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// wireDatabase opens the database and changes nothing in it: the check
// for the records of before 0.13 comes before its schema's steps
// (migrateDatabase). A console that is given none does not start.
func (w *wiring) wireDatabase(ctx context.Context) error {
	cfg, log := w.cfg.Database, w.log.With("component", "database")
	if !cfg.Enabled() {
		return errNoDatabase
	}
	if cfg.AppName == "" {
		host, _ := os.Hostname()
		cfg.AppName = "221b/" + host
	}
	// A token of the cloud's IAM in place of a password (DB-83).
	if cfg.IAM() {
		tokens, err := iamauth.Source(ctx, cfg)
		if err != nil {
			return err
		}
		cfg.Tokens = tokens
		log.Info("signing in to the database with an IAM token for each connection", "iamAuth", cfg.IAMAuth)
	}
	// The bundled database may still be starting, or failing over, when
	// the console does: try for the wait before giving up on it. The
	// chart's startup probe allows for this wait and the schema's steps
	// after it; the console does not listen until both are done.
	wait := w.databaseWait
	if wait <= 0 {
		wait = databaseWait
	}
	var d *db.DB
	var err error
	deadline := time.Now().Add(wait)
	for first := true; ; first = false {
		octx, cancel := context.WithDeadline(ctx, earlier(time.Now().Add(15*time.Second), deadline))
		d, err = db.Open(octx, cfg, log)
		cancel()
		pause := min(5*time.Second, wait/4)
		if err == nil || !time.Now().Add(pause).Before(deadline) {
			break
		}
		if first {
			log.Warn("the database does not answer yet; trying for a while", "host", cfg.Host, "for", wait.String(), "err", err)
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err != nil {
		return fmt.Errorf("the database (-db-host, database.* in the chart) did not answer in %s of trying, so the console stops here and is started again: a console does not start without its database: %w", wait, err)
	}
	w.database = d
	return nil
}

// migrateDatabase brings the open database's schema to this build's, and
// starts hearing the other replicas. It comes after the check for the
// records of before 0.13 (checkRecordsOfBefore): no release supports going
// back to an earlier one once a step is applied, so a start that refuses
// must have applied none (owner-32).
func (w *wiring) migrateDatabase(ctx context.Context) error {
	cfg, log, d := w.cfg.Database, w.log.With("component", "database"), w.database
	mctx, cancel := context.WithTimeout(ctx, databaseMigrate)
	defer cancel()
	n, err := d.Migrate(mctx)
	if err != nil {
		return fmt.Errorf("bringing the database's schema up to date: %w", err)
	}
	version, err := d.SchemaVersion(mctx)
	if err != nil {
		return fmt.Errorf("reading the database's schema version: %w", err)
	}
	log.Info("the database is open", "host", cfg.Host, "database", cfg.Name, "schema", version, "steps_applied", n)
	// The size of its volume, as the cluster has it now (cmd-221b#13).
	if w.cfg.DatabaseVolumeClaim != "" && w.restCfg != nil {
		if cs, err := kubernetes.NewForConfig(w.restCfg); err == nil {
			w.databaseVolume(ctx, cs)
		}
	}
	go d.Listen(ctx)
	go d.Watch(ctx, 10*time.Second)
	w.schemaVersion = version
	return nil
}

// databaseState is what GET /api/v1/database shows.
func (w *wiring) databaseState() api.DatabaseState {
	return api.DatabaseState{Health: w.database.Health(), SchemaVersion: w.schemaVersion, Domains: w.inDatabase}
}

// databaseGauges are the database's metrics.
func (w *wiring) databaseGauges() []api.Gauge {
	up := 0.0
	if w.database.Health().Available {
		up = 1
	}
	stat := w.database.Pool().Stat()
	return []api.Gauge{
		{Name: "b221_database_up", Help: "1 when the database answered the last time it was asked.", Value: up},
		{Name: "b221_database_schema_version", Help: "The newest step of the schema this replica applied or found.", Value: float64(w.schemaVersion)},
		{Name: "b221_database_connections", Help: "Connections this replica has open to the database.", Value: float64(stat.TotalConns())},
		{Name: "b221_database_connections_max", Help: "Most connections this replica opens to the database.", Value: float64(stat.MaxConns())},
	}
}

// notKept is the rest of a store whose record sets are all in the
// database: a key that no table and no scope keeps. Nothing is kept
// there (DB-69): a read finds nothing, a deletion deletes nothing, and a
// save is refused, so nothing is kept outside the database by oversight.
type notKept struct{}

func (notKept) LoadKey(context.Context, string) ([]byte, string, error) {
	return nil, "0", kv.ErrNotFound
}

func (notKept) SaveKey(_ context.Context, key string, _ []byte, _ string) (string, error) {
	return "", fmt.Errorf("the console keeps nothing under %q: every record set is kept in the database (DB-69)", key)
}

func (notKept) DeleteKey(context.Context, string) error { return nil }

// keptIn keeps the documents under the keys named each where keys says,
// in the database, and every other key nowhere (notKept).
func keptIn(keys map[string]kv.Backend) kv.Backend {
	return &kv.Keyed{Keys: keys, Rest: notKept{}}
}

// scopes keeps the documents under the keys named (key to scope) as
// scopes of the database's settings table. These are a service's
// singletons, read whole and written rarely (model rule 14), so they need
// no repository beyond the scope. It gives each key its backend, for
// keptIn.
func (w *wiring) scopes(scopes map[string]string) map[string]kv.Backend {
	s := db.NewScopeKV(w.database, scopes)
	keys := make(map[string]kv.Backend, len(scopes))
	for key := range scopes {
		keys[key] = s
	}
	return keys
}

// dbLog is where what the wiring does with the database is logged.
func (w *wiring) dbLog() *slog.Logger {
	if w.log == nil {
		return slog.Default().With("component", "database")
	}
	return w.log.With("component", "database")
}
