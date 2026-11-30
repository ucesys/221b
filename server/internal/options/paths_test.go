package options_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/mail"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/s3"
	"github.com/ucesys/221b/server/internal/settings"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// What a group saves reads back the same, the defaults too: a value that
// is the default has no row, and still reads as itself, never as nothing
// (a port of 587 as 0).
func TestAGroupReadsBackWhatItSaved(t *testing.T) {
	ctx := context.Background()
	for _, g := range moved {
		t.Run(g.ID, func(t *testing.T) {
			d := dbtest.Open(t)
			doc := map[string]any{}
			for _, o := range g.Options() {
				put(doc, strings.Split(g.Prefix+o.Path, "."), o.Default)
			}
			write := func(v any) {
				t.Helper()
				if err := d.Tx(ctx, func(tx pgx.Tx) error { return g.Write(ctx, tx, v) }); err != nil {
					t.Fatal(err)
				}
			}
			read := func() map[string]any {
				t.Helper()
				out := map[string]any{}
				if err := d.Do(ctx, func(q db.Querier) error {
					found, err := g.Read(ctx, q, &out)
					if err == nil && !found {
						err = errors.New("nothing was saved")
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
				return out
			}
			write(doc)
			out := read()
			for _, o := range g.Options() {
				got, ok := at(out, strings.Split(g.Prefix+o.Path, "."))
				a, _ := json.Marshal(got)
				b := string(o.DefaultValue())
				if ok && string(a) != b && !o.Sparse || !ok && !o.Sparse && b != "[]" && b != "{}" {
					t.Errorf("%s saved at its default, %s, reads back %s (%v)", o.ID, b, a, ok)
				}
			}
			var n int
			if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM options").Scan(&n); err != nil || n != 0 {
				t.Errorf("%d rows of defaults were kept: %v", n, err)
			}
		})
	}
}

func put(t map[string]any, path []string, v any) {
	for _, k := range path[:len(path)-1] {
		next, ok := t[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			t[k] = next
		}
		t = next
	}
	t[path[len(path)-1]] = v
}

func at(t map[string]any, path []string) (any, bool) {
	for _, k := range path[:len(path)-1] {
		next, ok := t[k].(map[string]any)
		if !ok {
			return nil, false
		}
		t = next
	}
	v, ok := t[path[len(path)-1]]
	return v, ok
}

func shared(t *testing.T, d *db.DB) *settings.Service {
	t.Helper()
	return settings.NewService(context.Background(), kube.KeyStorage{Backend: settings.NewPG(d), Key: settings.SettingsKey}, settings.Default, nil, nil)
}

// Sherlock's limits, where it is on and the default provider, saved at
// once on two replicas, are all kept: each save changes its own part of
// what is there. Before, each wrote the whole it had read, and one of two
// saves at once was lost.
func TestSavesAtOnceKeepEachOthersOptions(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	a, b := shared(t, d), shared(t, d)
	var wg sync.WaitGroup
	errs := make([]error, 3)
	wg.Go(func() {
		_, errs[0] = a.EditSherlock(ctx, func(s *settings.Sherlock) error { s.DailyUSD, s.MonthlyUSD = 5, 50; return nil })
	})
	wg.Go(func() {
		_, errs[1] = b.EditSherlock(ctx, func(s *settings.Sherlock) error { s.Clusters = map[string]bool{"local": true}; return nil })
	})
	wg.Go(func() {
		_, errs[2] = b.EditSherlock(ctx, func(s *settings.Sherlock) error { s.Model = "claude-sonnet-5"; return nil })
	})
	wg.Wait()
	got := shared(t, d).Current().SherlockOrDefault()
	if err := errors.Join(errs...); err != nil || got.DailyUSD != 5 || got.MonthlyUSD != 50 || !got.Clusters["local"] || got.Model != "claude-sonnet-5" {
		t.Errorf("three saves at once leave %+v: %v", got, err)
	}
	// The limits depend on each other: refused together, and nothing of
	// them is kept.
	if _, err := a.EditSherlock(ctx, func(s *settings.Sherlock) error { s.DailyUSD, s.MonthlyUSD = 90, 60; return nil }); err == nil {
		t.Error("a daily limit above the monthly one was saved")
	}
	if got := shared(t, d).Current().SherlockOrDefault(); got.DailyUSD != 5 || got.MonthlyUSD != 50 {
		t.Errorf("a refused save left %+v", got)
	}
}

// The checks that were the endpoints' alone hold at every save.
func TestTheChecksOfASaveAreTheServices(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	svc := shared(t, d)
	svc.SetRules(settings.Rules{ProviderLocked: true, HasCluster: func(id string) bool { return id == "local" }})
	st, err := svc.EditSherlock(ctx, func(s *settings.Sherlock) error {
		s.Clusters = map[string]bool{"local": true, "gone": true, "off": false}
		return nil
	})
	if err != nil || len(st.SherlockOrDefault().Clusters) != 1 || !st.SherlockOrDefault().Clusters["local"] {
		t.Errorf("Sherlock is on at %v: %v", st.SherlockOrDefault().Clusters, err)
	}
	// A save of something else turns Sherlock off nowhere, not even where
	// the connection is not there now (a restore brings them back later).
	if _, err := svc.Update(ctx, settings.Settings{RefreshSeconds: 5, Sherlock: &settings.Sherlock{Model: "claude-opus-5-5", DailyUSD: 1, MonthlyUSD: 9, Clusters: map[string]bool{"local": true, "later": true}}}); err != nil {
		t.Fatal(err)
	}
	if st, err = svc.EditSherlock(ctx, func(s *settings.Sherlock) error { s.DailyUSD = 2; return nil }); err != nil || !st.SherlockOrDefault().Clusters["later"] || st.SherlockOrDefault().DailyUSD != 2 {
		t.Errorf("after a change of the limit alone: %+v, %v", st.SherlockOrDefault(), err)
	}
	sh := st.SherlockOrDefault()
	sh.Provider = &sherlock.Provider{Kind: sherlock.KindAnthropic, Endpoint: "https://elsewhere.example.com"}
	if _, err := svc.UpdateSherlock(ctx, sh); !errors.Is(err, settings.ErrProviderLocked) {
		t.Errorf("a save changed the provider the chart fixes: %v", err)
	}
	if _, err := svc.Update(ctx, settings.Settings{RefreshSeconds: 5, Sherlock: &sh}); !errors.Is(err, settings.ErrProviderLocked) {
		t.Errorf("a restore changed the provider the chart fixes: %v", err)
	}
	// Whoever may not change an option changes none, by any path; what is
	// no option stays open to them.
	vera := options.WithAuthor(ctx, options.Author{Name: "Vera"})
	if _, err := svc.UpdateWatson(vera, settings.Watson{TwoPerson: true}); !errors.Is(err, options.ErrDenied) {
		t.Errorf("a person who is no SuperAdmin changed the two-person rule: %v", err)
	}
	if shared(t, d).Current().WatsonOrDefault().TwoPerson {
		t.Error("what was refused was kept")
	}
	if _, err := svc.UpdateWatson(options.WithAuthor(ctx, sam), settings.Watson{TwoPerson: true}); err != nil {
		t.Fatal(err)
	}
	if v, n, by := row(t, d, "watson.two_person"); v != "true" || n != 1 || by != "Sam" {
		t.Errorf("the row is %s at version %d by %q", v, n, by)
	}
}

// An edit of All options goes through the service's own save: the same
// refusals, audit record and effects, over the versions it was made over,
// the other options of the document as they are (owner-40, owner-41).
func TestAnEditGoesThroughTheServicesSave(t *testing.T) {
	d := dbtest.Open(t)
	ctx := options.WithAuthor(context.Background(), sam)
	var out bytes.Buffer
	log := audit.New(audit.Options{Out: &out})
	backups := backup.NewScheduler(backup.Options{Repo: backup.NewPGRepo(d), Secrets: &backup.MemorySecret{}, Audit: log})
	email := mail.New(mail.Options{Backend: &kv.Keyed{Keys: map[string]kv.Backend{mail.ConfigKey: mail.NewPG(d)}, Rest: &kv.Memory{}}, Audit: log})
	reg := options.NewRegistry(d, log)
	reg.Add(backup.OptionGroup, backups.SaveOptions)
	reg.Add(mail.OptionGroup, email.SaveOptions, mail.ErrInvalid)

	versions := func(set string) map[string]int {
		t.Helper()
		out := map[string]int{}
		for _, g := range []*options.Group{backup.OptionGroup, mail.OptionGroup} {
			if s, ok := g.Set(set); ok {
				for _, o := range s.Options {
					var n int
					_ = d.Pool().QueryRow(ctx, "SELECT version FROM options WHERE option_id = $1", o.ID).Scan(&n)
					out[o.ID] = n
				}
			}
		}
		return out
	}
	save := func(set string, values map[string]string, reset ...string) error {
		e := options.Edit{Set: set, Values: map[string]json.RawMessage{}, Reset: reset, Versions: versions(set)}
		for id, v := range values {
			e.Values[id] = json.RawMessage(v)
		}
		return reg.Save(ctx, sam, e)
	}

	// The page's refusal, word for word, and the same kind.
	in := backup.DefaultSettings()
	in.Bucket = "NOT A BUCKET"
	_, _, page := backups.Save(ctx, in, backup.KeysChange{}, "Sam")
	if err := save("backup.destination", map[string]string{"backup.bucket": `"NOT A BUCKET"`}); page == nil || err == nil || err.Error() != page.Error() || !errors.Is(err, options.ErrInvalid) {
		t.Errorf("the page refuses with %v, All options with %v", page, err)
	}
	if err := save("backup.destination", map[string]string{"backup.bucket": `"backups"`, "backup.credentials": `"identity"`, "backup.sse": `""`}); err != nil {
		t.Fatal(err)
	}
	old := versions("backup.destination")
	if err := save("backup.schedule", map[string]string{"backup.schedule_kind": `"weekly"`, "backup.schedule_days": `["mon"]`, "backup.schedule_time_zone": `"Europe/Berlin"`}); err != nil {
		t.Fatal(err)
	}
	// All or none: the time alone would be fine, the zone is not.
	if err := save("backup.schedule", map[string]string{"backup.schedule_at": `"05:00"`, "backup.schedule_time_zone": `"Mars/Base"`}); !errors.Is(err, options.ErrInvalid) {
		t.Errorf("an unknown time zone: %v", err)
	}
	set, _, err := backups.Settings(ctx)
	if err != nil || set.Bucket != "backups" || set.SSE != "" || set.Prefix != "221b/" || set.Schedule.Kind != "weekly" || set.Schedule.At != "03:00" || set.Schedule.TimeZone != "Europe/Berlin" || set.By != "Sam" || set.Since.IsZero() {
		t.Errorf("the backups' settings are %+v: %v", set, err)
	}
	if n := strings.Count(out.String(), backup.ActionS3Settings); n != 2 {
		t.Errorf("%d of 2 saves are in the audit log as the page's are: %s", n, &out)
	}
	// The page saves meanwhile: an edit made before it is refused whole.
	set.Region = "eu-west-1"
	if _, _, err := backups.Save(ctx, set, backup.KeysChange{}, "Ann"); err != nil {
		t.Fatal(err)
	}
	err = reg.Save(ctx, sam, options.Edit{Set: "backup.destination", Values: map[string]json.RawMessage{"backup.bucket": json.RawMessage(`"others"`)}, Versions: old})
	if set, _, _ := backups.Settings(ctx); !errors.Is(err, options.ErrChanged) || set.Bucket != "backups" || set.Region != "eu-west-1" {
		t.Errorf("an edit over an older version: %v, the bucket is %q", err, set.Bucket)
	}
	// A restore leaves backups that are on going where they go.
	on, _, _ := backups.Settings(ctx)
	on.Enabled = true
	if _, _, err := backups.Save(ctx, on, backup.KeysChange{}, "Sam"); err != nil {
		t.Fatal(err)
	}
	var notes []string
	file := map[string]json.RawMessage{"backup.enabled": json.RawMessage("false"), "backup.bucket": json.RawMessage(`"elsewhere"`), "backup.credentials": json.RawMessage(`"identity"`),
		"backup.retention_count": json.RawMessage("1"), "backup.optional": json.RawMessage("true")}
	n := reg.Import(ctx, sam, file, func(f string, a ...any) { notes = append(notes, fmt.Sprintf(f, a...)) })
	if set, _, _ := backups.Settings(ctx); n != 1 || len(notes) != 3 || !set.Enabled || set.Bucket != "backups" || set.Retention.Count != 14 || !set.Optional {
		t.Errorf("a restore over backups that are on: %d restored, noted %q, %+v", n, notes, set)
	}
	if err := backups.SetEnabled(ctx, false, "Sam"); err != nil {
		t.Fatal(err)
	}
	if n := reg.Import(ctx, sam, file, func(string, ...any) {}); n != 4 {
		t.Errorf("a restore over paused backups restored %d options, want the 4 it may", n)
	}
	if set, _, _ := backups.Settings(ctx); set.Enabled || set.Bucket != "elsewhere" || set.Retention.Count != 1 {
		t.Errorf("after a restore over paused backups: %+v", set)
	}
	// Reset together: nothing is left of the destination while backups are
	// off, the bucket's default encryption not either.
	var all []string
	s, _ := backup.OptionGroup.Set("backup.destination")
	for _, o := range s.Options {
		all = append(all, o.ID)
	}
	if err := save("backup.destination", nil, all...); err != nil {
		t.Fatal(err)
	}
	if set, _, _ := backups.Settings(ctx); set.Bucket != "" || set.SSE != s3.SSES3 || set.Credentials != backup.CredentialsKeys || set.Schedule.Kind != "weekly" {
		t.Errorf("after resetting the destination: %+v", set)
	}

	// Email: a save moves the generation on, so it is off until tested.
	if err := save("email.server", map[string]string{"email.host": `"smtp.example.com"`, "email.from": `"221b@example.com"`}); err != nil {
		t.Fatal(err)
	}
	if v, err := email.Settings(ctx); err != nil || v.Port != 587 || v.Security != "starttls" || v.State != mail.StateNotTested || !strings.Contains(out.String(), mail.ActionSettings) {
		t.Errorf("email is %+v: %v", v, err)
	}
	// What leaves a server with no From address is refused, as on the page.
	if err := save("email.server", nil, "email.from"); !errors.Is(err, options.ErrInvalid) || !strings.Contains(err.Error(), "give both") {
		t.Errorf("a server with no From address: %v", err)
	}
}

// A refused save of email never takes the kept password out: before, it
// was removed first, and lost when the settings were then refused.
func TestARefusedEmailSaveKeepsThePassword(t *testing.T) {
	d := dbtest.Open(t)
	ctx := options.WithAuthor(context.Background(), sam)
	email := mail.New(mail.Options{Backend: &kv.Keyed{Keys: map[string]kv.Backend{mail.ConfigKey: mail.NewPG(d)}, Rest: &kv.Memory{}}})
	reg := options.NewRegistry(d, nil)
	reg.Add(mail.OptionGroup, email.SaveOptions, mail.ErrInvalid)
	if _, err := email.Save(ctx, mail.Input{Host: "smtp.example.com", Username: "console", From: "221b@example.com", Password: "not-a-real-one"}, mail.Person{Name: "Sam"}); err != nil {
		t.Fatal(err)
	}
	// An edit that turns email off, made over an older version.
	s, _ := mail.OptionGroup.Set("email.server")
	stale := map[string]int{}
	for _, o := range s.Options {
		stale[o.ID] = 0
	}
	err := reg.Save(ctx, sam, options.Edit{Set: "email.server", Reset: []string{"email.host", "email.from"}, Versions: stale})
	v, verr := email.Settings(ctx)
	if !errors.Is(err, options.ErrChanged) || verr != nil || !v.PasswordSet || v.Host != "smtp.example.com" {
		t.Errorf("after a refused save (%v) email is %+v: %v", err, v, verr)
	}
}
