package db_test

import (
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// The step of Observability M3 only adds (MX-11, MX-21, MX-24, MX-28): a
// replica of M2, still running during the rolling update, keeps reading
// and writing on it with the statements it has, which name their columns;
// the rows it wrote before keep theirs. The new checks take what M3
// writes and refuse what nobody should, and one anomaly or trend is open
// for each cluster, check, kind and object.
func TestTheStepOfObservabilityExplainOnlyAdds(t *testing.T) {
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	ctx := ctxT(t)
	if _, err := d.MigrateTo(ctx, stepNamed(t, "observability_explain")-1); err != nil {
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
	at := time.Date(2026, 12, 14, 9, 10, 0, 0, time.UTC)
	signature, version := db.NewID(), db.NewID()
	// What M2 writes, as its statements write it.
	addVersion := func(id string, number int, detector string) {
		t.Helper()
		run(`INSERT INTO signature_versions (signature_version_id, signature_id, version_number, form_text, title, applies_kind, applies_namespace, applies_selector,
			detector, metric_name, condition_query, fires, during_change, hold_seconds, predicts, within_seconds, likelihood_percent, lead_time_text, severity,
			known_issue_key, created_at, created_by) VALUES ($1, $2, $3, '', 't', '', '', '', $4, 'm', '', 'at once', 'record', 0, '', 0, NULL, '', 'warning', '', $5, '')`,
			id, signature, number, detector, at)
	}
	saveJob := func() {
		t.Helper()
		run("DELETE FROM jobs WHERE job_id = 'lestrade'")
		run(`INSERT INTO jobs (job_id, is_kept, kind, name, task, cluster_ids, is_enabled, set_by) VALUES ('lestrade', true, 'lestrade', '', '', '{}', true, 'ann')`)
	}
	run("INSERT INTO signatures (signature_id, check_name, state_changed_at, created_at) VALUES ($1, 'engine.fabric-drop', $2, $2)", signature, at)
	addVersion(version, 1, "invariant-break")
	saveJob()

	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	var after int
	if err := d.Pool().QueryRow(ctx, "SELECT fires_after_seconds FROM signature_versions WHERE signature_version_id = $1", version).Scan(&after); err != nil || after != 0 {
		t.Errorf("M2's version fires after %d seconds: %v", after, err)
	}
	lanes := func() []string {
		t.Helper()
		var l []string
		if err := d.Pool().QueryRow(ctx, "SELECT lanes FROM jobs WHERE job_id = 'lestrade'").Scan(&l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	if l := lanes(); len(l) != 0 {
		t.Errorf("M2's job runs the lanes %v, want every lane (none listed)", l)
	}
	// M2 goes on writing: a version, and its save of a job, which leaves
	// the lanes at every lane.
	addVersion(db.NewID(), 2, "query")
	run("UPDATE jobs SET lanes = '{steady,slow}' WHERE job_id = 'lestrade'")
	if l := lanes(); len(l) != 2 {
		t.Errorf("the lanes kept are %v", l)
	}
	saveJob()
	if l := lanes(); len(l) != 0 {
		t.Errorf("after M2 saved the job its lanes are %v, want every lane", l)
	}

	// What M3 writes, and what nobody should.
	for i, detector := range []string{"constant-break", "rate-above-history", "seasonal-departure", "level-shift", "rising-floor", "not-coming-back", "flat-top", "trend-to-limit"} {
		addVersion(db.NewID(), 3+i, detector)
	}
	refused("a detector of no test", "UPDATE signature_versions SET detector = 'rising-ceiling' WHERE signature_version_id = $1", version)
	run("UPDATE signature_versions SET fires_after_seconds = 600 WHERE signature_version_id = $1", version)
	refused("a negative hold", "UPDATE signature_versions SET fires_after_seconds = -1 WHERE signature_version_id = $1", version)
	refused("a lane of no kind", "UPDATE jobs SET lanes = '{steady,weekly}' WHERE job_id = 'lestrade'")

	// One open anomaly or trend for each cluster, check, kind and object.
	row := func(kind, check, name string, ended *time.Time) (string, error) {
		id := db.NewID()
		_, err := d.Pool().Exec(ctx, `INSERT INTO alert_history (alert_history_id, cluster_id, alert_kind, object_kind, object_namespace, object_name, severity, reason, began_at, ended_at, seen_at)
			VALUES ($1, 'dev', $2, 'StatefulSet', 'analytics', $3, 'warning', $4, $5, $6, $5)`, id, kind, name, check, at, ended)
		return id, err
	}
	first, err := row("trend", "workload.memory-floor", "engine-executor", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := row("trend", "workload.memory-floor", "engine-executor", nil); err == nil {
		t.Error("a second open trend of one check on one object was taken")
	}
	ended := at.Add(time.Hour)
	for _, c := range []struct {
		kind, check, name string
		ended             *time.Time
	}{
		{"anomaly", "workload.memory-floor", "engine-executor", nil},  // another kind
		{"trend", "workload.threads", "engine-executor", nil},         // another check
		{"trend", "workload.memory-floor", "engine-driver", nil},      // another object
		{"trend", "workload.memory-floor", "engine-executor", &ended}, // one that ended
		{"early-warning", "engine.fabric-drop", "engine-executor", nil},
		{"early-warning", "engine.fabric-drop", "engine-executor", nil}, // M2's keep no such rule
	} {
		if _, err := row(c.kind, c.check, c.name, c.ended); err != nil {
			t.Errorf("%s %s on %s: %v", c.kind, c.check, c.name, err)
		}
	}

	// What an anomaly adds goes with its row; a profile that goes leaves
	// the anomaly that left it.
	pass, profile := db.NewID(), db.NewID()
	run("INSERT INTO series_profile_passes (series_profile_pass_id, cluster_id, started_at) VALUES ($1, 'dev', $2)", pass, at)
	run(`INSERT INTO series_profiles (series_profile_id, series_profile_pass_id, cluster_id, watched_for, catalogue_key, metric_name, object_kind, object_namespace, object_name,
		profile_kind, history_start_at, history_end_at, profiled_at) VALUES ($1, $2, 'dev', 'catalogue', 'workload.memory-floor', 'container_memory_working_set_bytes',
		'StatefulSet', 'analytics', 'engine-executor', 'oscillating', $3, $3, $3)`, profile, pass, at)
	refused("a profile kind of none", "UPDATE series_profiles SET profile_kind = 'leaking' WHERE series_profile_id = $1", profile)
	run(`INSERT INTO metric_anomalies (alert_history_id, series_profile_id, check_name, finding_kind, onset_at, window_start_at, window_end_at)
		VALUES ($1, $2, 'workload.memory-floor', 'trend-to-limit', $3, $3, $3)`, first, profile, at)
	run("INSERT INTO metric_anomaly_deliveries (alert_history_id, notification_channel_id, delivered_at) VALUES ($1, 'ops', $2)", first, at)
	run("DELETE FROM series_profiles WHERE series_profile_id = $1", profile)
	var left *string
	if err := d.Pool().QueryRow(ctx, "SELECT series_profile_id::text FROM metric_anomalies WHERE alert_history_id = $1", first).Scan(&left); err != nil || left != nil {
		t.Errorf("the anomaly's profile after the profile went: %v, %v", left, err)
	}
	run("DELETE FROM alert_history WHERE alert_history_id = $1", first)
	var kept int
	if err := d.Pool().QueryRow(ctx, "SELECT (SELECT count(*) FROM metric_anomalies) + (SELECT count(*) FROM metric_anomaly_deliveries)").Scan(&kept); err != nil || kept != 0 {
		t.Errorf("%d rows of the anomaly stayed after its row of the history went: %v", kept, err)
	}

	// A case's snapshot goes with the case.
	kase, chart, line := db.NewID(), db.NewID(), db.NewID()
	run("INSERT INTO cases (case_id, object_name) VALUES ($1, '12')", kase)
	run(`INSERT INTO case_evidence_charts (case_evidence_chart_id, case_id, position, window_start_at, window_end_at, step_seconds, reason, taken_at)
		VALUES ($1, $2, 0, $3, $3, 60, 'trend', $3)`, chart, kase, at)
	refused("a step of none", "UPDATE case_evidence_charts SET step_seconds = 0 WHERE case_evidence_chart_id = $1", chart)
	run("INSERT INTO case_evidence_series (case_evidence_series_id, case_evidence_chart_id, position, line_name, series_namespace) VALUES ($1, $2, 0, 'executor-0', 'analytics')", line, chart)
	refused("a line of no role", "UPDATE case_evidence_series SET line_role = 'use' WHERE case_evidence_series_id = $1", line)
	run("INSERT INTO case_evidence_points (case_evidence_series_id, position, sampled_at, value) VALUES ($1, 0, $2, 1.5), ($1, 1, $3, 'NaN')", line, at, at.Add(time.Minute))
	run("DELETE FROM cases WHERE case_id = $1", kase)
	if err := d.Pool().QueryRow(ctx, "SELECT (SELECT count(*) FROM case_evidence_charts) + (SELECT count(*) FROM case_evidence_series) + (SELECT count(*) FROM case_evidence_points)").Scan(&kept); err != nil || kept != 0 {
		t.Errorf("%d rows of the snapshot stayed after its case went: %v", kept, err)
	}
}
