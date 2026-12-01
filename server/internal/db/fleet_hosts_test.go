package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// listed is a fleet's list as the console reads it, and each host's
// cluster.
func listed(t *testing.T, d *db.DB, fleet string) string {
	t.Helper()
	var out string
	if err := d.Pool().QueryRow(context.Background(), `SELECT coalesce(string_agg(h.name || '@' || coalesce(h.cluster_id, ''), ' ' ORDER BY m.position, h.name), '')
		FROM fleet_hosts m JOIN hosts h ON h.host_id = m.host_id WHERE m.fleet_id = $1`, fleet).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// The step that holds a list fleet's members to its own cluster does not
// fail on members that break the rule: each becomes the host of its name
// in the fleet's own cluster, which is what the console took it for, so
// every list keeps its names (owner-56).
func TestAFleetKeepsItsListAndHasItsOwnClustersHosts(t *testing.T) {
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	ctx := ctxT(t)
	before(t, d, "fleet_hosts_of_one_cluster")
	prod, staging, none := db.NewID(), db.NewID(), db.NewID()
	a, b, outside, theirA, theirB, theirC, nobody := db.NewID(), db.NewID(), db.NewID(), db.NewID(), db.NewID(), db.NewID(), db.NewID()
	execAll(t, d,
		"INSERT INTO clusters (cluster_id) VALUES ('prod'), ('staging')",
		`INSERT INTO fleets (fleet_id, cluster_id, fleet_key, name, kind) VALUES ('`+prod+`', 'prod', 'gpu', 'GPU', 'list'),
			('`+staging+`', 'staging', 'gpu', 'GPU', 'list'), ('`+none+`', NULL, 'gpu', 'GPU', 'list')`,
		`INSERT INTO hosts (host_id, cluster_id, name, is_kubernetes_node, address) VALUES ('`+a+`', 'prod', 'a', true, ''), ('`+b+`', 'prod', 'b', true, ''),
			('`+outside+`', 'staging', 'outside', false, '192.0.2.7'), ('`+theirA+`', 'staging', 'a', true, ''), ('`+theirB+`', 'staging', 'b', true, ''),
			('`+theirC+`', NULL, 'b', true, ''), ('`+nobody+`', NULL, 'nobody', true, '')`,
		"INSERT INTO host_facts (host_id, facts) VALUES ('"+theirB+"', '{}')",
		// b is there twice more, of other clusters; a only as staging's;
		// outside is a host of staging alone.
		`INSERT INTO fleet_hosts (fleet_id, host_id, position) VALUES ('`+prod+`', '`+theirB+`', 0), ('`+prod+`', '`+theirA+`', 1), ('`+prod+`', '`+outside+`', 2),
			('`+prod+`', '`+theirC+`', 3), ('`+prod+`', '`+b+`', 4),
			('`+staging+`', '`+theirA+`', 0), ('`+staging+`', '`+outside+`', 1), ('`+none+`', '`+nobody+`', 0), ('`+none+`', '`+a+`', 1)`)
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for fleet, want := range map[string]string{prod: "b@prod a@prod outside@prod", staging: "a@staging outside@staging", none: "nobody@ a@"} {
		if got := listed(t, d, fleet); got != want {
			t.Errorf("after the step a list is %q, want %q", got, want)
		}
	}
	// The hosts that were there are as they were.
	var hosts int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM hosts h WHERE (h.host_id = $1 AND h.cluster_id = 'staging' AND NOT h.is_kubernetes_node AND h.address = '192.0.2.7')
		OR (h.host_id = $2 AND h.cluster_id = 'staging' AND EXISTS (SELECT FROM host_facts f WHERE f.host_id = h.host_id)) OR h.host_id = ANY($3)`,
		outside, theirB, []string{a, b, theirA, theirC, nobody}).Scan(&hosts); err != nil || hosts != 7 {
		t.Errorf("%d of the 7 hosts are as they were: %v", hosts, err)
	}
}

// A list fleet's members are hosts of its own cluster, and the database
// refuses any other (owner-56): a new member, one moved to another fleet,
// and a fleet or a host given another cluster. The cluster's row can still
// be deleted.
func TestAFleetsHostsAreItsOwnClusters(t *testing.T) {
	d := dbtest.Open(t)
	ctx := ctxT(t)
	prod, staging := db.NewID(), db.NewID()
	a, theirA := db.NewID(), db.NewID()
	execAll(t, d,
		"INSERT INTO clusters (cluster_id) VALUES ('prod'), ('staging')",
		`INSERT INTO fleets (fleet_id, cluster_id, fleet_key, name, kind) VALUES ('`+prod+`', 'prod', 'gpu', 'GPU', 'list'), ('`+staging+`', 'staging', 'gpu', 'GPU', 'list')`,
		"INSERT INTO hosts (host_id, cluster_id, name) VALUES ('"+a+"', 'prod', 'a'), ('"+theirA+"', 'staging', 'a')",
		"INSERT INTO fleet_hosts (fleet_id, host_id) VALUES ('"+prod+"', '"+a+"'), ('"+staging+"', '"+theirA+"')")
	for _, q := range []string{
		"INSERT INTO fleet_hosts (fleet_id, host_id) VALUES ('" + prod + "', '" + theirA + "')",
		"UPDATE fleet_hosts SET fleet_id = '" + staging + "' WHERE host_id = '" + a + "'",
		"UPDATE fleet_hosts SET host_id = '" + theirA + "' WHERE host_id = '" + a + "'",
		"UPDATE fleets SET cluster_id = 'dev' WHERE fleet_id = '" + prod + "'",
		"UPDATE fleets SET cluster_id = NULL WHERE fleet_id = '" + prod + "'",
		"UPDATE hosts SET cluster_id = NULL WHERE host_id = '" + a + "'",
	} {
		if err := pgx.BeginFunc(ctx, d.Pool(), func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "INSERT INTO clusters (cluster_id) VALUES ('dev')"); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, q)
			return err
		}); err == nil || !strings.Contains(err.Error(), "of its own cluster") {
			t.Errorf("%s: %v", q, err)
		}
	}
	// One that is made and goes again in one transaction is no member.
	if err := pgx.BeginFunc(ctx, d.Pool(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO fleet_hosts (fleet_id, host_id) VALUES ($1, $2)", prod, theirA); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM fleet_hosts WHERE fleet_id = $1 AND host_id = $2", prod, theirA)
		return err
	}); err != nil {
		t.Error(err)
	}
	execAll(t, d, "DELETE FROM clusters WHERE cluster_id = 'prod'")
	if got := listed(t, d, prod); got != "a@" {
		t.Errorf("after its cluster's row was deleted, the list is %q", got)
	}
	if got := listed(t, d, staging); got != "a@staging" {
		t.Errorf("another cluster's list is %q", got)
	}
}
