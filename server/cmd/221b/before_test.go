package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// The refusal's words, as the owner gave them (November 27, 2026).
const refusalWords = "this release kept its records in ConfigMaps (before 0.13); upgrade to 0.13.2 first and let it start once, then upgrade to 0.14.0; roll back with helm rollback"

// ofBefore makes, through the API server, ConfigMaps of a release before
// 0.13 (the temporary wiki store's among them), a connection's Secret of
// before (its whole record, with its token) and a session's Secret of
// before.
func ofBefore(t *testing.T, cfg *rest.Config) {
	t.Helper()
	ctx := context.Background()
	// The simulator reads JSON.
	c := rest.CopyConfig(cfg)
	c.ContentType = "application/json"
	cs, err := kubernetes.NewForConfig(c)
	if err != nil {
		t.Fatal(err)
	}
	labels := func(component string) map[string]string {
		return map[string]string{"app.kubernetes.io/name": "221b", "app.kubernetes.io/instance": simRelease, "app.kubernetes.io/managed-by": "221b", "app.kubernetes.io/component": component}
	}
	for _, cm := range []*corev1.ConfigMap{
		{ObjectMeta: metav1.ObjectMeta{Name: simRelease + "-runs", Namespace: simNamespace}, Data: map[string]string{"jobs.json": `{"jobs":[{"id":"nightly-audit"}]}`}},
		// The temporary wiki store's, with a page.
		{ObjectMeta: metav1.ObjectMeta{Name: simRelease + "-wiki", Namespace: simNamespace}, Data: map[string]string{"wiki.json": `{"files":{"pages/system/db.md":{"body":"db","version":"c1"}}}`}},
		// Empty, as a tool that renders the chart makes it again.
		{ObjectMeta: metav1.ObjectMeta{Name: simRelease, Namespace: simNamespace}},
	} {
		if _, err := cs.CoreV1().ConfigMaps(simNamespace).Create(ctx, cm, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, sec := range []*corev1.Secret{
		{ObjectMeta: metav1.ObjectMeta{Name: simRelease + "-cluster-staging", Namespace: simNamespace, Labels: labels("cluster-connection")},
			Data: map[string][]byte{"spec.json": []byte(`{"id":"staging","name":"Staging","server":"https://127.0.0.1:1","auth":"token"}`), "token": []byte(secretToken)}},
		{ObjectMeta: metav1.ObjectMeta{Name: simRelease + "-session-" + secretCred, Namespace: simNamespace, Labels: labels("session")},
			Data: map[string][]byte{"session.json": []byte(`{"user":{"username":"ann"}}`)}},
	} {
		if _, err := cs.CoreV1().Secrets(simNamespace).Create(ctx, sec, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}

// DB-100: a release that kept its records in ConfigMaps and Secrets
// (before 0.13), none of which the database holds a copy of, does not
// start: the log, the readiness probe and every request but /healthz say
// why and what to do, naming where the records are and no value; nothing
// is written to the cluster; the empty database stays empty, with no
// schema step applied (owner-32); and the console stops when it is told to. Before
// 0.14.0 the console copied them and started.
func TestAReleaseThatKeptItsRecordsInConfigMapsDoesNotStartDB100(t *testing.T) {
	cfg := dbtest.Config(t)
	c := newSimCluster(t)
	ofBefore(t, c.cfg)
	before := c.records(t)
	c.written()
	con := c.start(t, consoleOptions{database: &cfg})
	if con.url == "" {
		t.Fatalf("the console did not listen: %v\n%s", con.stopped(time.Second), con.logs.String())
	}
	for path, want := range map[string]int{"/readyz": http.StatusServiceUnavailable, "/api/v1/me": http.StatusServiceUnavailable, "/": http.StatusServiceUnavailable, "/healthz": http.StatusOK} {
		code, body, _ := con.get(http.DefaultClient, path)
		if code != want {
			t.Errorf("%s answers %d, want %d: %s", path, code, want, body)
		}
		if want == http.StatusServiceUnavailable && (!strings.Contains(body, refusalWords) || !strings.Contains(body, "ConfigMap "+simRelease+"-runs (jobs.json)") || !strings.Contains(body, "ConfigMap "+simRelease+"-wiki (wiki.json)") ||
			!strings.Contains(body, "Secret "+simRelease+"-cluster-staging (spec.json)") || !strings.Contains(body, "session Secrets")) {
			t.Errorf("%s does not say why the console does not start: %s", path, body)
		}
	}
	log := con.logs.String()
	if !strings.Contains(log, "the console does not start: "+refusalWords) || strings.Contains(log, "msg=serving ") {
		t.Errorf("the log does not say the console does not start:\n%s", log)
	}
	if strings.Contains(log, "-session-"+secretCred) {
		t.Error("the log names a session's Secret, whose name is its key")
	}
	noSecretIn(t, con, secretCred)
	if got := c.written(); len(got) > 0 {
		t.Errorf("the console wrote to the cluster: %v", got)
	}
	if got := changed(before, c.records(t)); len(got) > 0 {
		t.Errorf("the console changed the records of before: %v", got)
	}
	// Not one schema step ran: not even the list of them is made.
	if got := tables(t, cfg); len(got) > 0 {
		t.Errorf("the refused start changed the empty database: %v", got)
	}
	if err := con.stop(); err != nil {
		t.Errorf("stopping: %v", err)
	}
}

// DB-100: what a 0.13 console copied and left behind is no reason to
// refuse: a ConfigMap of before whose record sets the database records a
// copy of, and one that holds nothing, are said once at Info, as left to
// be deleted by hand, and the console deletes none of them. Of a Secret
// that holds secrets only the key left is named, to be kept.
func TestRecordsOfBeforeThatWereCopiedAreLeftAndSaidDB100(t *testing.T) {
	cfg := dbtest.Config(t)
	d := dbtest.OpenConfig(t, cfg)
	if _, err := d.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	// What 0.13's copies recorded.
	for _, id := range []string{"jobs.json", "wiki-store", "secret/clusters", "secret/auth-sessions"} {
		if _, err := d.Pool().Exec(t.Context(), "INSERT INTO imports (import_id, source, record_count) VALUES ($1, 'configmap', 1)", id); err != nil {
			t.Fatal(err)
		}
	}
	c := newSimCluster(t)
	ofBefore(t, c.cfg)
	before := c.records(t)
	c.written()
	con := c.start(t, consoleOptions{database: &cfg})
	if con.url == "" || con.w.refused != "" {
		t.Fatalf("the console did not start: %q %v\n%s", con.w.refused, con.stopped(time.Second), con.logs.String())
	}
	log := con.logs.String()
	if n := strings.Count(log, "are left in the namespace"); n != 1 || !strings.Contains(log, "[ConfigMap "+simRelease+" ConfigMap "+simRelease+"-runs ConfigMap "+simRelease+"-wiki session Secrets") {
		t.Errorf("the log does not say once what is left (%d):\n%s", n, log)
	}
	// The connection's Secret holds its token: the log names only the key
	// left in it, and says to keep the Secret (check-1).
	if !strings.Contains(log, "key spec.json of Secret "+simRelease+"-cluster-staging") {
		t.Errorf("the log does not name the key left in the connection's Secret:\n%s", log)
	}
	for _, line := range strings.Split(log, "\n") {
		if !strings.Contains(line, "Secret "+simRelease+"-cluster-staging") {
			continue
		}
		if strings.Contains(line, "deleted by hand") || strings.Contains(line, "neither reads") || !strings.Contains(line, "keep each of them whole") {
			t.Errorf("the log does not say to keep the connection's Secret: %s", line)
		}
	}
	if strings.Contains(log, "level=ERROR") && strings.Contains(log, "does not start") {
		t.Errorf("the console says it does not start:\n%s", log)
	}
	for _, w := range c.written() {
		if w.Method == http.MethodDelete && (strings.Contains(w.Path, "/configmaps/") || strings.Contains(w.Path, "-session-") || strings.Contains(w.Path, "-cluster-staging")) {
			t.Errorf("the console deleted what was left: %v", w)
		}
	}
	after := c.records(t)
	for _, name := range []string{"configmap/" + simRelease + "-runs", "configmap/" + simRelease + "-wiki", "configmap/" + simRelease, "secret/" + simRelease + "-cluster-staging"} {
		if after[name] != before[name] {
			t.Errorf("%s changed: %q, then %q", name, before[name], after[name])
		}
	}
	if err := con.stop(); err != nil {
		t.Errorf("stopping: %v", err)
	}
}

// What the check finds of before 0.13, by kind: the ConfigMaps by their
// names and the keys 0.13 copied (a key no release copied, and an empty
// one, hold no record set), each case's own ConfigMap by its labels, the
// connections' and the applications' Secrets that still hold spec.json,
// the credentials' Secret that still holds index, and the session
// Secrets, counted and not named. Another release's objects are not
// taken, and an installation that never ran before 0.13 has nothing.
func TestTheRecordsOfBeforeAreFoundByTheNamesTheCopyUsed(t *testing.T) {
	ctx := context.Background()
	if got, err := recordsOfBefore(ctx, fake.NewClientset(), "ns", "r", "rel"); err != nil || len(got) != 0 {
		t.Fatalf("a namespace with nothing of before: %+v %v", got, err)
	}
	cm := func(name string, labels, data map[string]string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Labels: labels}, Data: data}
	}
	sec := func(name, component string, data map[string]string) *corev1.Secret {
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Labels: map[string]string{"app.kubernetes.io/component": component}}, Data: map[string][]byte{}}
		for k, v := range data {
			s.Data[k] = []byte(v)
		}
		return s
	}
	cs := fake.NewClientset(
		cm("r", nil, map[string]string{"settings.json": `{"refreshSeconds":5}`, "unknown.json": `{"x":1}`, "setup.json": "{}"}),
		cm("r-casework", nil, map[string]string{"issues-reports.json": `{"reports":[1]}`}),
		cm("r-wiki", nil, map[string]string{"wiki.json": `{"files":{"pages/a.md":{"body":"a"}}}`}),
		cm("r-case-7", map[string]string{"app.kubernetes.io/instance": "rel", "221b.io/case": "7"}, map[string]string{"case.json": `{"number":7}`}),
		cm("other-case-8", map[string]string{"app.kubernetes.io/instance": "rel", "221b.io/case": "8"}, map[string]string{"case.json": `{"number":8}`}),
		cm("other", nil, map[string]string{"settings.json": `{"refreshSeconds":5}`}),
		sec("r-cluster-staging", "cluster-connection", map[string]string{"spec.json": `{"id":"staging"}`, "token": "t0ken"}),
		sec("r-cluster-prod", "cluster-connection", map[string]string{"token": "t0ken"}),
		sec("r-app-1", "helm-app", map[string]string{"spec.json": `{"name":"shop"}`}),
		sec("r-app-2", "helm-app", map[string]string{"set.json": `{"values":"v"}`}),
		sec("r-credentials", "credentials", map[string]string{"index": `{"credentials":[]}`, "c1": "s3cret"}),
		sec("r-session-a", "session", map[string]string{"session.json": "{}x"}),
		sec("r-session-b", "session", map[string]string{"session.json": `{"user":{}}`}),
		sec("r-session-c", "session", nil),
		sec("other-session-d", "session", map[string]string{"session.json": `{"user":{}}`}),
	)
	got, err := recordsOfBefore(ctx, cs, "ns", "r", "rel")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, h := range got {
		var keys []string
		for _, r := range h.records {
			keys = append(keys, r.key+"="+r.copied)
		}
		seen[h.what] = strings.Join(keys, ",")
		if h.count != 1 {
			seen[h.what] += " ×" + strings.Repeat("I", h.count)
		}
	}
	want := map[string]string{
		"ConfigMap r":                       "settings.json=settings.json",
		"ConfigMap r-casework":              "",
		"ConfigMap r-wiki":                  "wiki.json=wiki-store",
		"ConfigMap r-case-7":                "case.json=cases/objects",
		"Secret r-cluster-staging":          "spec.json=secret/clusters",
		"Secret r-app-1":                    "spec.json=secret/applications",
		"Secret r-credentials":              "index=secret/credentials",
		"session Secrets r-session-…":       "session.json=secret/auth-sessions ×II",
		"empty session Secrets r-session-…": "",
	}
	for what, keys := range want {
		if g, ok := seen[what]; !ok || g != keys {
			t.Errorf("%s: %q (found %v), want %q", what, g, ok, keys)
		}
	}
	if len(seen) != len(want) {
		t.Errorf("found %v", seen)
	}
}

// What is left of before 0.13 can be deleted by hand only when it holds
// nothing else. The Secrets of the credentials, the connections and the
// applications never can, nor can a ConfigMap or a session Secret with a
// key no release copied: of those only the key left is named. A copy that
// is missing is a reason to refuse, whatever else the object holds.
func TestOnlyWhatHoldsNothingElseIsSaidToBeDeletable(t *testing.T) {
	cm := func(name string, labels map[string]string, keys ...string) *corev1.ConfigMap {
		c := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Labels: labels}, Data: map[string]string{}}
		for _, k := range keys {
			c.Data[k] = `{"x":1}`
		}
		return c
	}
	sec := func(name, component string, keys ...string) *corev1.Secret {
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Labels: map[string]string{"app.kubernetes.io/component": component}}, Data: map[string][]byte{}}
		for _, k := range keys {
			s.Data[k] = []byte(`{"x":1}`)
		}
		return s
	}
	aCase := map[string]string{"app.kubernetes.io/instance": "rel", "221b.io/case": "7"}
	binary := cm("r-audit", nil, "audit-log.json")
	binary.BinaryData = map[string][]byte{"mine": {1}}
	for _, tc := range []struct {
		name            string
		obj             runtime.Object
		deletable, kept string
	}{
		{"an empty ConfigMap", cm("r", nil), "ConfigMap r", ""},
		{"a copied ConfigMap", cm("r-runs", nil, "jobs.json"), "ConfigMap r-runs", ""},
		{"a ConfigMap with only another key", cm("r-ai", nil, "mine.json"), "", ""},
		{"a copied ConfigMap with another key", cm("r-wiki", nil, "wiki.json", "mine.json"), "", "key wiki.json of ConfigMap r-wiki"},
		{"a copied ConfigMap with binary data", binary, "", "key audit-log.json of ConfigMap r-audit"},
		{"a copied case", cm("r-case-7", aCase, "case.json"), "ConfigMap r-case-7", ""},
		{"a copied case with another key", cm("r-case-8", aCase, "case.json", "a-mine"), "", "key case.json of ConfigMap r-case-8"},
		{"the credentials", sec("r-credentials", "credentials", "index", "secret-c1"), "", "key index of Secret r-credentials"},
		{"a connection", sec("r-cluster-a", "cluster-connection", "spec.json", "token"), "", "key spec.json of Secret r-cluster-a"},
		{"a connection with the key alone", sec("r-cluster-b", "cluster-connection", "spec.json"), "", "key spec.json of Secret r-cluster-b"},
		{"an application", sec("r-app-a", "helm-app", "spec.json", "set.json"), "", "key spec.json of Secret r-app-a"},
		{"an application with the key alone", sec("r-app-b", "helm-app", "spec.json"), "", "key spec.json of Secret r-app-b"},
		{"a session", sec("r-session-a", "session", "session.json"), "session Secrets r-session-…", ""},
		{"a session with another key", sec("r-session-b", "session", "session.json", "mine"), "", "key session.json of session Secrets with other keys r-session-…"},
		{"an empty session Secret", sec("r-session-c", "session"), "empty session Secrets r-session-…", ""},
		{"a session Secret with only another key", sec("r-session-d", "session", "mine"), "", ""},
	} {
		held, err := recordsOfBefore(context.Background(), fake.NewClientset(tc.obj), "ns", "r", "rel")
		if err != nil {
			t.Fatal(err)
		}
		copied := map[string]bool{}
		for _, h := range held {
			for _, r := range h.records {
				copied[r.copied] = true
			}
		}
		notCopied, deletable, kept := sortHeld(held, copied)
		if len(notCopied) > 0 || strings.Join(deletable, "; ") != tc.deletable || strings.Join(kept, "; ") != tc.kept {
			t.Errorf("%s: not copied %q, deletable %q, kept %q; want deletable %q, kept %q", tc.name, notCopied, deletable, kept, tc.deletable, tc.kept)
		}
		if len(copied) == 0 {
			continue
		}
		if notCopied, deletable, kept := sortHeld(held, nil); len(notCopied) != 1 || len(deletable)+len(kept) > 0 {
			t.Errorf("%s, never copied: not copied %q, deletable %q, kept %q", tc.name, notCopied, deletable, kept)
		}
	}
}

// schemaOf0132 is the newest schema step of 0.13.2.
const schemaOf0132 = 55

// migrateTo brings an empty database to the schema step given, as an
// earlier release left it.
func migrateTo(t *testing.T, d *db.DB, last int) {
	t.Helper()
	steps, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	run := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool().Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	run(`CREATE TABLE schema_migrations (schema_migration_id integer PRIMARY KEY, name text NOT NULL, checksum text NOT NULL, applied_at timestamptz NOT NULL DEFAULT now())`)
	for _, m := range steps {
		if m.ID > last {
			break
		}
		run(m.SQL)
		run("INSERT INTO schema_migrations (schema_migration_id, name, checksum) VALUES ($1, $2, $3)", m.ID, m.Name, m.Checksum)
	}
}

// owner-32: a start that refuses changes nothing in a database an earlier
// release made, so stopping the upgrade is all there is to undo. Replicas
// that start together all refuse, and do so while another session holds
// the lock the schema's steps run behind: the check does not wait for it.
func TestARefusedStartAppliesNoSchemaStep(t *testing.T) {
	for name, last := range map[string]int{"0.13.2's schema": schemaOf0132, "a schema from before imports": 13} {
		t.Run(name, func(t *testing.T) {
			cfg := dbtest.Config(t)
			d := dbtest.OpenConfig(t, cfg)
			migrateTo(t, d, last)
			if last == schemaOf0132 {
				// One record set was copied, and the others never were.
				if _, err := d.Pool().Exec(t.Context(), "INSERT INTO imports (import_id, source, record_count) VALUES ('jobs.json', 'configmap', 1)"); err != nil {
					t.Fatal(err)
				}
			}
			before := tables(t, cfg)
			lock, err := d.Pool().Acquire(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Release()
			// db.migrationLock.
			if _, err := lock.Exec(t.Context(), "SELECT pg_advisory_lock($1)", int64(0x32323142_5343484d)); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_, _ = lock.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", int64(0x32323142_5343484d))
			}()
			c := newSimCluster(t)
			ofBefore(t, c.cfg)
			errs := make(chan error, 2)
			for range 2 {
				// With one copy recorded, a 0.13 console ran here and the
				// others failed: starting it again is not enough (check-12).
				go func() { errs <- refusedStart(t.Context(), c.cfg, cfg, last == schemaOf0132) }()
			}
			for range 2 {
				if err := <-errs; err != nil {
					t.Error(err)
				}
			}
			if got := differ(before, tables(t, cfg)); len(got) > 0 {
				t.Errorf("a refused start changed the database: %v", got)
			}
		})
	}
}

// refusedStart takes a replica's start up to the refusal, and says when
// it does not refuse, or does not say (only) when ran, that the copy
// failed.
func refusedStart(ctx context.Context, rc *rest.Config, cfg db.Config, ran bool) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	w := startingWiring(rc, cfg)
	if err := w.wireDatabase(ctx); err != nil {
		return fmt.Errorf("opening the database: %w", err)
	}
	defer w.database.Close()
	if err := w.checkRecordsOfBefore(ctx); err != nil {
		return fmt.Errorf("the check: %w", err)
	}
	if !strings.Contains(w.refused, refusalWords) {
		return fmt.Errorf("the start is not refused: %q", w.refused)
	}
	if strings.Contains(w.refused, "its copy of these failed") != ran {
		return fmt.Errorf("a 0.13 console ran here: %v, and the refusal says %q", ran, w.refused)
	}
	return nil
}

// startingWiring is a replica's wiring before it opens its database.
func startingWiring(rc *rest.Config, cfg db.Config) *wiring {
	w := &wiring{log: slog.New(slog.DiscardHandler)}
	w.restCfg = rest.CopyConfig(rc)
	w.restCfg.ContentType = "application/json"
	w.cfg.Database = cfg
	w.cfg.ReleaseNamespace, w.cfg.ReleaseFullname = simNamespace, simRelease
	return w
}

// owner-32: replicas that start together with nothing to refuse all pass
// the check and migrate, whoever applies the steps: on a new, empty
// database, and on one of 0.13.2 that recorded its copies.
func TestReplicasThatStartTogetherPassTheCheckAndMigrate(t *testing.T) {
	for name, last := range map[string]int{"a new database": 0, "0.13.2's": schemaOf0132} {
		t.Run(name, func(t *testing.T) {
			cfg := dbtest.Config(t)
			c := newSimCluster(t)
			if last > 0 {
				d := dbtest.OpenConfig(t, cfg)
				migrateTo(t, d, last)
				for _, id := range []string{"jobs.json", "wiki-store", "secret/clusters", "secret/auth-sessions"} {
					if _, err := d.Pool().Exec(t.Context(), "INSERT INTO imports (import_id, source, record_count) VALUES ($1, 'configmap', 1)", id); err != nil {
						t.Fatal(err)
					}
				}
				ofBefore(t, c.cfg)
			}
			steps, err := db.Migrations()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			errs := make(chan error, 3)
			for range 3 {
				go func() {
					w := startingWiring(c.cfg, cfg)
					if err := w.wireDatabase(ctx); err != nil {
						errs <- err
						return
					}
					defer w.database.Close()
					err := w.checkRecordsOfBefore(ctx)
					if err == nil && w.refused != "" {
						err = fmt.Errorf("refused: %s", w.refused)
					}
					if err == nil {
						err = w.migrateDatabase(ctx)
					}
					if err == nil && w.schemaVersion != len(steps) {
						err = fmt.Errorf("the schema is at %d, want %d", w.schemaVersion, len(steps))
					}
					errs <- err
				}()
			}
			for range 3 {
				if err := <-errs; err != nil {
					t.Error(err)
				}
			}
		})
	}
}
