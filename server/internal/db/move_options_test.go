package db_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/knowledge"
	"github.com/ucesys/221b/server/internal/mail"
	"github.com/ucesys/221b/server/internal/settings"
)

// The documents as 0.13.2 and the 0.14.0 build before the options saved
// them (the same but for general's starPrompt, which 0.13.2 sets), each
// with fields no release knows.
var oldDocuments = map[string]string{
	"general": `{"refreshSeconds":10,"timeFormat":{"date":"eu","clock":"24h","zone":"later"},"pendingGraceSeconds":0,"alertBanners":true,"fleetsPage":false,
		"imageChecks":false,"hideCosts":true,"starPrompt":false,"later":{"a":[1,2]}}`,
	"sherlock": `{"clusters":{"local":true,"c2":true},"model":"claude-opus-5-5","dailyUSD":0,"monthlyUSD":75.5,"viewControl":false,"priceIn":3,"priceOut":15,
		"provider":{"kind":"openai","endpoint":"https://llm.example.com","headers":{"x-team":"ops"}},"notes":"Ceph backs the volumes","later":1}`,
	"watson": `{"twoPerson":true,"approveAllMinutes":30,"waitingRunMinutes":1440,"later":"x"}`,
	"email": `{"host":"smtp.example.com","port":465,"security":"tls","username":"console","from":"221b@example.com","gen":7,
		"updated":"2026-11-20T10:00:00Z","updatedBy":"Ann","tested":{"at":"2026-11-20T10:01:00Z","by":"Ann","to":"ann@example.com","ok":true,"gen":7},"later":true}`,
	"backup": `{"enabled":true,"bucket":"prod-backups","prefix":"console/","region":"eu-west-1","credentials":"identity","schedule":{"kind":"weekly","at":"02:30",
		"days":["mon","thu"],"timeZone":"Europe/Berlin"},"retention":{"mode":"days","days":60},"encrypt":false,"since":"2026-11-01T00:00:00Z","by":"Ann","later":[]}`,
	"cases": `{"settings":{"keepAgentClosedDays":30,"lookBackDays":0,"exceptionStaleDays":45,"exceptionsPerAgent":10,"newCasesPerRun":5,"criticalAlertMinutes":0,"later":2},
		"duplicatesOfAgentCases":4,"analyzing":{"12":"2026-11-29T10:00:00Z"},"retained":"2026-11-29T00:00:00Z","later":null}`,
	"knowledge": `{"store":{"kind":"s3","bucket":"wiki","region":"us-east-1","prefix":"wiki/","pathStyle":true,"credentials":"identity","sse":"aws:kms","kmsKeyId":"k1",
		"pinnedCert":{"sha256":"ab"},"refreshMinutes":20,"savedBy":"Ann","savedAt":"2026-11-01T00:00:00Z"},"staleDays":45,"migrated":["kn46"],
		"embeddings":{"provider":"local","model":"embed-1"},"later":{}}`,
	"issues": `{"settings":{"company":"Example Corp IT","matchThreshold":70,"targets":{"0":{"responseMinutes":5,"resolveMinutes":60},"3":{"responseMinutes":0,"resolveMinutes":0}},
		"retentionDays":100,"ratePerHour":20,"reopenDays":3,"fixedDays":4,"needInfoDays":6,"duplicateHours":0,"bumpP2At":0,"bumpP1At":12,
		"webhook":{"url":"https://hooks.example.com/fake-path","events":["created"]},"reportURL":"https://old.example.com"},"later":0}`,
	"jobs":          `{"settings":{"editors":["admin","viewer"],"readerRole":"viewer","readerGroup":"team-a","setBy":"Ann","setAt":"2026-11-01T00:00:00Z"},"next":9,"later":"y"}`,
	"notifications": `{"link":"https://221b.example.com"}`,
	"approvals":     `{"next":41}`,
}

// moveStep is the number of the step that copies the options.
func moveStep(t *testing.T) int {
	t.Helper()
	steps, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.Name == "move_options" {
			return s.ID
		}
	}
	t.Fatal("no step move_options")
	return 0
}

// beforeTheMove is a database of the release before, with its documents.
func beforeTheMove(t *testing.T, docs map[string]string) *db.DB {
	t.Helper()
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	ctx := ctxT(t)
	if _, err := d.MigrateTo(ctx, moveStep(t)-1); err != nil {
		t.Fatal(err)
	}
	for scope, doc := range docs {
		if _, err := d.Pool().Exec(ctx, "INSERT INTO settings (scope, value, version, updated_by, updated_at) VALUES ($1, $2, 3, 'Ann', '2026-11-20T00:00:00Z')", scope, []byte(doc)); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func load[T any](t *testing.T, doc interface {
	LoadKey(ctx context.Context, key string) ([]byte, string, error)
}, key string) T {
	t.Helper()
	var v T
	b, _, err := doc.LoadKey(context.Background(), key)
	if err != nil {
		t.Fatalf("%s: %v", key, err)
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// Nothing saved in the documents of before is lost by the move: each
// option is what it was, what is no option stays in its document, and so
// does every field no release knows (owner-40).
func TestTheMoveOfTheOptionsLosesNothing(t *testing.T) {
	d := beforeTheMove(t, oldDocuments)
	ctx := ctxT(t)
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s := load[settings.Settings](t, settings.NewPG(d), settings.SettingsKey)
	if s.RefreshSeconds != 10 || s.TimeFormat == nil || *s.TimeFormat != (settings.TimeFormat{Date: "eu", Clock: "24h"}) || s.PendingGraceSeconds == nil || *s.PendingGraceSeconds != 0 ||
		s.AlertBanners == nil || !*s.AlertBanners || s.ShowsFleets() || s.ChecksImages() || s.ShowsCosts() || s.StarPrompt == nil || *s.StarPrompt {
		t.Errorf("the general settings are %+v", s)
	}
	if sh := s.Sherlock; sh == nil || !reflect.DeepEqual(sh.Clusters, map[string]bool{"local": true, "c2": true}) || sh.Model != "claude-opus-5-5" || sh.DailyUSD != 0 || sh.MonthlyUSD != 75.5 ||
		sh.ChangesView() || sh.PriceIn != 3 || sh.Provider == nil || sh.Provider.Endpoint != "https://llm.example.com" || sh.Provider.Headers["x-team"] != "ops" || sh.Notes == "" {
		t.Errorf("Sherlock's settings are %+v", s.Sherlock)
	}
	if s.Watson == nil || *s.Watson != (settings.Watson{TwoPerson: true, ApproveAllMinutes: 30, WaitingRunMinutes: 1440}) {
		t.Errorf("Watson's settings are %+v", s.Watson)
	}
	if m := load[mail.Config](t, mail.NewPG(d), mail.ConfigKey); m.Host != "smtp.example.com" || m.Port != 465 || m.Security != "tls" || m.Username != "console" || m.From != "221b@example.com" || !m.On() || m.UpdatedBy != "Ann" {
		t.Errorf("email is %+v, on %v", m, m.On())
	}
	b, saved, err := backup.NewPGRepo(d).Settings(ctx)
	if err != nil || !saved || !b.Enabled || b.Bucket != "prod-backups" || b.Prefix != "console/" || b.Region != "eu-west-1" || b.Credentials != "identity" || b.Schedule.Kind != "weekly" ||
		b.Schedule.At != "02:30" || strings.Join(b.Schedule.Days, " ") != "mon thu" || b.Schedule.TimeZone != "Europe/Berlin" || b.Retention.Mode != "days" || b.Retention.Days != 60 || b.SSE != "" || b.By != "Ann" || b.Since.IsZero() {
		t.Errorf("the backups' settings are %+v, saved %v: %v", b, saved, err)
	}
	var cs struct {
		Settings   casework.Settings `json:"settings"`
		Duplicates int               `json:"duplicatesOfAgentCases"`
		Analyzing  map[string]any    `json:"analyzing"`
		Retained   string            `json:"retained"`
	}
	raw, _, err := casework.NewSettingsPG(d).LoadKey(ctx, casework.SettingsKey)
	if err != nil || json.Unmarshal(raw, &cs) != nil {
		t.Fatal(err)
	}
	if c := cs.Settings; c.KeepAgentClosedDays != 30 || c.LookBackDays != 90 || c.ExceptionStaleDays != 45 || c.ExceptionsPerAgent != 10 || c.NewCasesPerRun != 5 || c.CriticalAlertMinutes == nil || *c.CriticalAlertMinutes != 0 ||
		cs.Duplicates != 4 || len(cs.Analyzing) != 1 || cs.Retained == "" {
		t.Errorf("the cases' record is %s", raw)
	}
	if k := load[knowledge.Settings](t, knowledge.NewSettingsPG(d), knowledge.SettingsKey); k.Store.Kind != "s3" || k.Store.Bucket != "wiki" || !k.Store.PathStyle || k.Store.SSE != "aws:kms" || k.Store.KMSKeyID != "k1" ||
		k.Store.RefreshMinutes != 20 || k.Store.PinnedCert.Fingerprint() == "" || k.Store.SavedBy != "Ann" || k.StaleDays != 45 || len(k.Migrated) != 1 || k.Embeddings.Provider != "local" || k.Embeddings.Model != "embed-1" {
		t.Errorf("the knowledge settings are %+v", k)
	}
	var is struct{ Settings issues.Settings }
	if err := d.Do(ctx, func(q db.Querier) error { _, err := issues.OptionGroup.Read(ctx, q, &is); return err }); err != nil {
		t.Fatal(err)
	}
	if x := is.Settings; x.Company != "Example Corp IT" || x.MatchThreshold != 70 || x.Targets["0"] != (issues.Target{ResponseMinutes: 5, ResolveMinutes: 60}) || x.Targets["3"] != (issues.Target{}) ||
		x.Targets["1"] != issues.DefaultSettings().Targets["1"] || x.DuplicateHours != 6 || x.BumpP2At != 0 || x.BumpP1At != 12 || x.Webhook.URL != "https://hooks.example.com/fake-path" || x.ReportURL == "" {
		t.Errorf("the issue settings are %+v", x)
	}
	var js struct {
		Settings jobs.Settings `json:"settings"`
		Next     int           `json:"next"`
	}
	raw, _, err = jobs.NewJobsPG(d).LoadKey(ctx, jobs.JobsKey)
	if err != nil || json.Unmarshal(raw, &js) != nil || strings.Join(js.Settings.Editors, " ") != "admin" || js.Settings.ReaderGroup != "team-a" || js.Settings.SetBy != "Ann" || js.Next != 9 {
		t.Errorf("the jobs' record is %s: %v", raw, err)
	}
	// The move keeps the editors as they were saved; reading them passes
	// over a role that only reads, since 0.15.1.
	var editors string
	if err := d.Pool().QueryRow(ctx, "SELECT value::text FROM options WHERE option_id = 'jobs.editors'").Scan(&editors); err != nil || editors != `["admin", "viewer"]` {
		t.Errorf("the editors moved are %s: %v", editors, err)
	}
	if n := load[cards.NotifySettings](t, cards.NewNotifyPG(d), cards.NotifyKey); n.Link != "https://221b.example.com" {
		t.Errorf("the link is %q", n.Link)
	}
	// Who saved each and when; the secret that the webhook's address may
	// carry is in no option; and every document is as it was.
	var n int
	if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM options WHERE updated_by = 'Ann' AND updated_at = '2026-11-20T00:00:00Z' AND version = 1").Scan(&n); err != nil || n < 60 {
		t.Errorf("%d options name who saved them and when: %v", n, err)
	}
	if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM options WHERE value::text LIKE '%hooks.example.com%' OR option_id LIKE '%webhook%'").Scan(&n); err != nil || n != 0 {
		t.Errorf("%d options hold the webhook: %v", n, err)
	}
	for scope, doc := range oldDocuments {
		if !sameAs(t, d, scope, doc) {
			t.Errorf("the move changed the document %s", scope)
		}
	}
}

func sameAs(t *testing.T, d *db.DB, scope, doc string) bool {
	t.Helper()
	var same bool
	if err := d.Pool().QueryRow(context.Background(), "SELECT value = $2::jsonb FROM settings WHERE scope = $1", scope, doc).Scan(&same); err != nil {
		t.Fatal(err)
	}
	return same
}

// Documents that are missing, empty, null or of another shape, and values
// this console refuses, stop nothing: each such option is its default,
// and the others of its document are kept, the two-person rule too.
func TestTheMoveTakesDocumentsOfAnyShape(t *testing.T) {
	for name, docs := range map[string]map[string]string{
		"missing": {},
		"empty":   {"general": `{}`, "watson": `{}`, "cases": `{}`, "jobs": `{}`, "knowledge": `{}`, "issues": `{"settings":null}`, "email": `{}`},
		"null":    {"general": `null`, "watson": `null`, "cases": `{"settings":null}`, "backup": `null`},
		"shapes":  {"general": `[1]`, "watson": `"x"`, "cases": `{"settings":[]}`, "jobs": `7`},
	} {
		d := beforeTheMove(t, docs)
		ctx := ctxT(t)
		if _, err := d.Migrate(ctx); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var n int
		if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM options").Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d options were made: %v", name, n, err)
		}
	}
	d := beforeTheMove(t, map[string]string{"watson": `{"twoPerson":true,"approveAllMinutes":9999,"waitingRunMinutes":"soon"}`, "general": `{"refreshSeconds":99999,"hideCosts":true}`})
	if _, err := d.Migrate(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	s := load[settings.Settings](t, settings.NewPG(d), settings.SettingsKey)
	if s.Watson == nil || !s.Watson.TwoPerson || s.Watson.ApproveAllMinutes != 0 || s.Watson.WaitingRunMinutes != settings.DefaultWaitingRunMinutes || s.RefreshSeconds != 3 || s.ShowsCosts() || s.Validate() != nil {
		t.Errorf("with values no console takes: %+v, %+v", s, s.Watson)
	}
}

// During a rolling update a replica of the release before saves its whole
// document. What it changed is carried to the options; what it did not,
// however old, undoes no save of this release; and it reads what this
// release saved (owner-40).
func TestASaveOfTheReleaseBeforeIsKept(t *testing.T) {
	d := beforeTheMove(t, oldDocuments)
	ctx := ctxT(t)
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	// The release before saves as it did (db.SaveScope, with no mark).
	before := func(scope, doc string) {
		t.Helper()
		if err := pgx.BeginFunc(ctx, d.Pool(), func(tx pgx.Tx) error {
			_, err := db.SaveScope(ctx, tx, scope, []byte(doc), db.AnyVersion, "Old")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	svc := settings.NewPG(d)
	_, version, err := svc.LoadKey(ctx, settings.SettingsKey)
	if err != nil {
		t.Fatal(err)
	}
	// This release turns Approve all off; the release before reads it.
	s := load[settings.Settings](t, svc, settings.SettingsKey)
	s.Watson.ApproveAllMinutes = 0
	out, _ := json.Marshal(s)
	if _, err := svc.SaveKey(ctx, settings.SettingsKey, out, version); err != nil {
		t.Fatal(err)
	}
	var old settings.Watson
	var raw []byte
	if err := d.Pool().QueryRow(ctx, "SELECT value FROM settings WHERE scope = 'watson'").Scan(&raw); err != nil || json.Unmarshal(raw, &old) != nil {
		t.Fatal(err)
	}
	if old != (settings.Watson{TwoPerson: true, WaitingRunMinutes: 1440}) || !strings.Contains(string(raw), `"later"`) {
		t.Errorf("the release before reads %s", raw)
	}
	// It saves a shorter wait, and nothing else.
	before("watson", `{"twoPerson":true,"waitingRunMinutes":90,"later":"x"}`)
	s = load[settings.Settings](t, svc, settings.SettingsKey)
	if *s.Watson != (settings.Watson{TwoPerson: true, WaitingRunMinutes: 90}) {
		t.Errorf("after the save of the release before: %+v", s.Watson)
	}
	var by string
	var v int
	if err := d.Pool().QueryRow(ctx, "SELECT updated_by, version FROM options WHERE option_id = 'watson.waiting_run_minutes'").Scan(&by, &v); err != nil || by != "Old" || v != 2 {
		t.Errorf("the carried option is by %q at version %d: %v", by, v, err)
	}
	if err := d.Pool().QueryRow(ctx, "SELECT version FROM options WHERE option_id = 'watson.two_person'").Scan(&v); err != nil || v != 1 {
		t.Errorf("an option it did not change is at version %d: %v", v, err)
	}
	// A save of this release made over what was there before is refused.
	if _, err := svc.SaveKey(ctx, settings.SettingsKey, out, version); err == nil {
		t.Error("a save over the version before both was taken")
	}
	// A document of options and state: its state changes carry nothing, a
	// value taken out is the default again, and the first save of a
	// document carries all it has.
	count := func() (n int) {
		_ = d.Pool().QueryRow(ctx, "SELECT coalesce(sum(version), 0) FROM options").Scan(&n)
		return n
	}
	was := count()
	before("jobs", strings.Replace(oldDocuments["jobs"], `"next":9`, `"next":10`, 1))
	if n := count(); n != was {
		t.Errorf("a counter's save changed %d options", n-was)
	}
	before("notifications", `{"link":""}`)
	if n := load[struct{ Link string }](t, cards.NewNotifyPG(d), cards.NotifyKey); n.Link != "" {
		t.Errorf("the link taken out reads %q", n.Link)
	}
	if _, err := d.Pool().Exec(ctx, "DELETE FROM settings WHERE scope = 'watson'"); err != nil {
		t.Fatal(err)
	}
	before("watson", `{"twoPerson":true}`)
	if s = load[settings.Settings](t, svc, settings.SettingsKey); s.Watson == nil || !s.Watson.TwoPerson || s.Watson.WaitingRunMinutes != settings.DefaultWaitingRunMinutes {
		t.Errorf("after a first save of the release before: %+v", s.Watson)
	}
}
