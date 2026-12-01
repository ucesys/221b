package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// before migrates to the step before the one of that name.
func before(t *testing.T, d *db.DB, name string) {
	t.Helper()
	steps, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range steps {
		if s.Name == name {
			if _, err := d.MigrateTo(context.Background(), steps[i-1].ID); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("there is no step %s", name)
}

func execAll(t *testing.T, d *db.DB, list ...string) {
	t.Helper()
	for _, q := range list {
		if _, err := d.Pool().Exec(context.Background(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// limitOf is a profile's limit: "every fleet", or "limited:" and its
// fleets, cluster/fleet.
func limitOf(t *testing.T, d *db.DB, profile string) string {
	t.Helper()
	var limited bool
	var fleets string
	if err := d.Pool().QueryRow(context.Background(), `SELECT is_limited, coalesce((SELECT string_agg(cluster_id || '/' || fleet_key, ' ' ORDER BY cluster_id, fleet_key)
		FROM run_profile_limits l WHERE l.run_profile_id = p.run_profile_id), '') FROM run_profiles p WHERE run_profile_id = $1`, profile).Scan(&limited, &fleets); err != nil {
		t.Fatalf("%s: %v", profile, err)
	}
	if !limited && fleets == "" {
		return "every fleet"
	}
	if !limited {
		return "not limited, with fleets: " + fleets
	}
	return "limited: " + fleets
}

// The profiles of before: one of every fleet, and limits on a fleet of two
// clusters, on one of one cluster beside one no cluster has, on that one
// alone, and on what is no fleet a limit reaches: All nodes, and a fleet
// that only variables name.
var profilesOfBefore = []string{
	"INSERT INTO clusters (cluster_id) VALUES ('prod'), ('staging'), ('dev')",
	`INSERT INTO fleets (fleet_id, cluster_id, fleet_key, name, kind) VALUES
		('` + db.NewID() + `', 'prod', 'gpu', 'GPU', 'selector'), ('` + db.NewID() + `', 'staging', 'gpu', 'GPU', 'list'),
		('` + db.NewID() + `', 'prod', 'web', 'Web', 'selector'), ('` + db.NewID() + `', 'dev', 'db', 'DB', 'selector'),
		('` + db.NewID() + `', 'prod', '_all', 'All nodes', 'all'), ('` + db.NewID() + `', 'prod', 'left', 'left', 'unlisted'),
		('` + db.NewID() + `', NULL, 'gone', 'Gone', 'selector')`,
	`INSERT INTO run_profiles (run_profile_id, name, kind, privilege) VALUES ('any', 'any', 'ssh', 'full'), ('gpus', 'gpus', 'ssh', 'full'),
		('webs', 'webs', 'ssh', 'full'), ('lost', 'lost', 'ssh', 'full'), ('nofleet', 'nofleet', 'ssh', 'full')`,
	`INSERT INTO run_profile_fleets (run_profile_id, fleet_key) VALUES ('gpus', 'gpu'), ('webs', 'web'), ('webs', 'gone'), ('lost', 'gone'),
		('nofleet', '_all'), ('nofleet', 'left')`,
}

// The step gives each limit the clusters that have its fleets, so that it
// reaches what it reached, and no limit is lost: a fleet no cluster has
// stays in it, with no cluster, and the profile stays limited (owner-56).
func TestALimitIsCarriedToTheClustersThatHaveItsFleet(t *testing.T) {
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	ctx := ctxT(t)
	before(t, d, "run_profile_limits")
	execAll(t, d, profilesOfBefore...)
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for profile, want := range map[string]string{
		"any":     "every fleet",
		"gpus":    "limited: prod/gpu staging/gpu",
		"webs":    "limited: /gone prod/web",
		"lost":    "limited: /gone",
		"nofleet": "limited: /_all /left",
	} {
		if got := limitOf(t, d, profile); got != want {
			t.Errorf("%s: %s, want %s", profile, got, want)
		}
	}
	// A cluster added later that has the fleet is not in the limit, nor is
	// one whose fleet goes and comes back.
	execAll(t, d, "INSERT INTO clusters (cluster_id) VALUES ('new')",
		"INSERT INTO fleets (fleet_id, cluster_id, fleet_key, name) VALUES ('"+db.NewID()+"', 'new', 'gpu', 'GPU'), ('"+db.NewID()+"', 'new', 'gone', 'Gone')",
		"DELETE FROM fleets WHERE fleet_key = 'web'", "DELETE FROM clusters WHERE cluster_id = 'staging'")
	for profile, want := range map[string]string{"gpus": "limited: prod/gpu staging/gpu", "webs": "limited: /gone prod/web", "lost": "limited: /gone"} {
		if got := limitOf(t, d, profile); got != want {
			t.Errorf("after the fleets and clusters changed, %s: %s, want %s", profile, got, want)
		}
	}
}

// What a replica of the release before does to the profiles, in one
// transaction: it reads them all, changes one and writes them all
// (pg_defs.go of then).
type olderProfile struct {
	id     string
	fleets []string
}

func olderRead(ctx context.Context, tx pgx.Tx) ([]olderProfile, error) {
	rows, err := tx.Query(ctx, `SELECT p.run_profile_id,
			coalesce((SELECT array_agg(f.fleet_key ORDER BY f.fleet_key) FROM run_profile_fleets f WHERE f.run_profile_id = p.run_profile_id), '{}')
		FROM run_profiles p ORDER BY p.position, p.run_profile_id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p olderProfile, err error) {
		err = row.Scan(&p.id, &p.fleets)
		return p, err
	})
}

func olderSave(t *testing.T, d *db.DB, change func([]olderProfile) []olderProfile) error {
	t.Helper()
	ctx := context.Background()
	return pgx.BeginFunc(ctx, d.Pool(), func(tx pgx.Tx) error {
		list, err := olderRead(ctx, tx)
		if err != nil {
			return err
		}
		ids := []string{}
		for i, p := range change(list) {
			ids = append(ids, p.id)
			if _, err := tx.Exec(ctx, `INSERT INTO run_profiles (run_profile_id, position, name, kind, description, privilege, namespace, service_account, is_built_in)
				VALUES ($1, $2, $1, 'ssh', '', 'full', '', '', false)
				ON CONFLICT (run_profile_id) DO UPDATE SET position = excluded.position, name = excluded.name, kind = excluded.kind,
					description = excluded.description, privilege = excluded.privilege, namespace = excluded.namespace,
					service_account = excluded.service_account, is_built_in = excluded.is_built_in`, p.id, i); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "DELETE FROM run_profile_fleets WHERE run_profile_id = $1", p.id); err != nil {
				return err
			}
			for _, f := range p.fleets {
				if _, err := tx.Exec(ctx, "INSERT INTO run_profile_fleets (run_profile_id, fleet_key) VALUES ($1, $2) ON CONFLICT DO NOTHING", p.id, f); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec(ctx, "DELETE FROM run_profiles WHERE NOT (run_profile_id = ANY($1))", ids)
		return err
	})
}

// During a rolling update a replica of the release before saves the
// profiles as it knows them: it lifts no limit and widens none, none of
// what it saves is lost, and it reads no limited profile as one of every
// fleet (owner-56).
func TestAnOlderReplicaLiftsNoLimit(t *testing.T) {
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	ctx := ctxT(t)
	before(t, d, "run_profile_limits")
	execAll(t, d, profilesOfBefore...)
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	// This release has limited one to a single cluster's fleet, and one to
	// nothing.
	execAll(t, d, `INSERT INTO run_profiles (run_profile_id, name, kind, privilege, is_limited) VALUES ('one', 'one', 'ssh', 'full', true), ('none', 'none', 'ssh', 'full', true)`,
		"INSERT INTO run_profile_limits (run_profile_id, cluster_id, fleet_key) VALUES ('one', 'prod', 'gpu')")
	if err := pgx.BeginFunc(ctx, d.Pool(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('b221.limits_kept', 'yes', true)"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO run_profile_fleets (run_profile_id, fleet_key) VALUES ('one', 'prod/gpu'), ('none', '/')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"any":     "every fleet",
		"gpus":    "limited: prod/gpu staging/gpu",
		"webs":    "limited: /gone prod/web",
		"lost":    "limited: /gone",
		"nofleet": "limited: /_all /left",
		"one":     "limited: prod/gpu",
		"none":    "limited: ",
	}
	check := func(when string) {
		t.Helper()
		for profile, limit := range want {
			if got := limitOf(t, d, profile); got != limit {
				t.Errorf("%s, %s: %s, want %s", when, profile, got, limit)
			}
		}
		if err := pgx.BeginFunc(ctx, d.Pool(), func(tx pgx.Tx) error {
			list, err := olderRead(ctx, tx)
			for _, p := range list {
				if len(p.fleets) == 0 != (want[p.id] == "every fleet") {
					t.Errorf("%s, the older replica reads %s as limited to %q", when, p.id, p.fleets)
				}
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	check("after the step")

	// A cluster with the same fleet name comes, and the older replica
	// saves another profile, and so writes every profile's rows again.
	execAll(t, d, "INSERT INTO clusters (cluster_id) VALUES ('new')",
		"INSERT INTO fleets (fleet_id, cluster_id, fleet_key, name) VALUES ('"+db.NewID()+"', 'new', 'gpu', 'GPU'), ('"+db.NewID()+"', 'new', 'gone', 'Gone')")
	edit := func(id string, fleets ...string) func([]olderProfile) []olderProfile {
		return func(list []olderProfile) []olderProfile {
			for i := range list {
				if list[i].id == id {
					list[i].fleets = fleets
					return list
				}
			}
			return append(list, olderProfile{id, fleets})
		}
	}
	if err := olderSave(t, d, edit("any")); err != nil {
		t.Fatal(err)
	}
	check("after a save of another profile")

	// It adds a profile of every fleet and limited ones: theirs are kept.
	if err := olderSave(t, d, edit("theirs", "db", "nowhere")); err != nil {
		t.Fatal(err)
	}
	if err := olderSave(t, d, edit("open")); err != nil {
		t.Fatal(err)
	}
	want["theirs"], want["open"] = "limited: /nowhere dev/db", "every fleet"
	check("after it added two profiles")

	// It limits one, changes limits, and names by its id alone a fleet
	// this release limited to one cluster: that gains no cluster.
	for id, fleets := range map[string][]string{"open": {"web"}, "webs": {"gone", "db"}, "one": {"gpu"}} {
		if err := olderSave(t, d, edit(id, fleets...)); err != nil {
			t.Fatal(err)
		}
	}
	want["open"], want["webs"] = "limited: prod/web", "limited: /gone dev/db"
	check("after it changed limits")

	// It may not lift a limit, whatever the limit holds: the save fails,
	// with a reason, and changes nothing.
	for _, id := range []string{"gpus", "lost", "one", "none", "theirs"} {
		if err := olderSave(t, d, edit(id)); err == nil || !strings.Contains(err.Error(), "limited to fleets") {
			t.Errorf("the older replica lifted the limit of %s: %v", id, err)
		}
	}
	check("after it tried to lift limits")

	// A profile it deletes goes with its limit.
	if err := olderSave(t, d, func(list []olderProfile) []olderProfile {
		out := []olderProfile{}
		for _, p := range list {
			if p.id != "gpus" {
				out = append(out, p)
			}
		}
		return out
	}); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM run_profile_limits WHERE run_profile_id = 'gpus'").Scan(&left); err != nil || left != 0 {
		t.Errorf("the deleted profile left %d rows of its limit: %v", left, err)
	}
	delete(want, "gpus")
	check("after it deleted a profile")
}
