package db_test

import (
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// The step of the profiles' review (MX-43) only adds: a replica of the
// build before, still running during the rolling update, keeps writing its
// profiles with the statement it has; those it wrote read as made at no
// known time and never changed. The new checks take what the pass writes
// and refuse what nobody should.
func TestTheStepOfTheProfilesReviewOnlyAdds(t *testing.T) {
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	ctx := ctxT(t)
	if _, err := d.MigrateTo(ctx, stepNamed(t, "profile_review")-1); err != nil {
		t.Fatal(err)
	}
	run := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool().Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	refused := func(why, sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool().Exec(ctx, sql, args...); err == nil {
			t.Errorf("%s was taken: %s", why, sql)
		}
	}
	at := time.Date(2026, 12, 17, 3, 30, 0, 0, time.UTC)
	// What the build before writes, as its statement writes it.
	write := func(name, kind string) {
		t.Helper()
		run(`INSERT INTO series_profiles (series_profile_id, cluster_id, watched_for, catalogue_key, metric_name, object_kind, object_namespace, object_name,
			profile_kind, history_start_at, history_end_at, profiled_at) VALUES ($1, 'dev', 'catalogue', 'workload.cpu', 'm', 'Deployment', 'analytics', $2, $3, $4, $4, $4)
			ON CONFLICT (cluster_id, catalogue_key, metric_name, object_kind, object_namespace, object_name) DO UPDATE SET profile_kind = excluded.profile_kind`,
			db.NewID(), name, kind, at)
	}
	write("before", "noisy")
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	write("before", "seasonal")
	write("after", "noisy")
	var n int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM series_profiles WHERE previous_profile_kind = '' AND kind_changed_at IS NULL
		AND first_profiled_at IS NULL AND passed_over_count = 0`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("%d of the 2 rows the build before wrote read as it wrote them: %v", n, err)
	}
	for _, kind := range []string{"", "constant", "quiet-counter", "seasonal", "oscillating", "noisy", "trending", "too-little-history"} {
		run("UPDATE series_profiles SET previous_profile_kind = $1", kind)
	}
	refused("a kind of none", "UPDATE series_profiles SET previous_profile_kind = 'odd'")
	refused("a count below none", "UPDATE series_profiles SET passed_over_count = -1")
	part := `INSERT INTO series_profile_parts (cluster_id, watched_for, catalogue_key, part_namespace, asked_at) VALUES ('dev', $1, 'workload.cpu', 'analytics', $2)`
	run(part, "catalogue", at)
	refused("a part twice", part, "catalogue", at)
	refused("a part watched for nothing", part, "somebody", at)
}
