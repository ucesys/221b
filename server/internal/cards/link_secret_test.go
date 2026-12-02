package cards

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/ucesys/221b/server/internal/audit"

	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/options"
)

const (
	fakePass   = "FAKE-pass-7k6j5h"
	secretLink = "https://zedname:" + fakePass + "@221b.example.com/console"
	cleanLink  = "https://221b.example.com/console"
)

// The address goes into every notification: a user or a password in it is
// refused wherever it can be set, and the one there stays (check-18).
func TestTheConsolesAddressTakesNoPassword(t *testing.T) {
	ctx := context.Background()
	d := dbtest.Open(t)
	for name, backend := range map[string]kv.Backend{"memory": &kv.Memory{}, "database": &kv.Keyed{Keys: map[string]kv.Backend{NotifyKey: NewNotifyPG(d)}, Rest: &kv.Memory{}}} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			log := audit.New(audit.Options{Out: &out})
			s := New(Options{Backend: backend, Audit: log})
			if _, err := s.SaveNotifications(ctx, NotifyInput{Link: cleanLink}, Person{Name: "Sam"}); err != nil {
				t.Fatal(err)
			}
			for _, link := range []string{secretLink, "https://" + fakePass + "@221b.example.com", "http://:" + fakePass + "@221b.example.com", "https://@221b.example.com"} {
				raw, _ := json.Marshal(link)
				edit := options.Edit{Set: "notifications.link", Values: map[string]json.RawMessage{"notifications.link": raw}}
				_, perr := s.SaveNotifications(ctx, NotifyInput{Link: link}, Person{Name: "Sam"})
				oerr := s.SaveOptions(edit.With(ctx, OptionGroup), options.Author{Name: "Sam", SuperAdmin: true}, edit)
				for _, err := range []error{perr, oerr} {
					if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "no user or password") || strings.Contains(err.Error(), fakePass) {
						t.Errorf("%v", err)
					}
				}
				_, notes, err := s.Import(ctx, Backup{Notify: &NotifyBackup{Link: link}}, func(string, string, string) (string, error) { return "", nil })
				if said := strings.Join(notes, " "); err != nil || !strings.Contains(said, "was not restored") || strings.Contains(said, fakePass) {
					t.Errorf("a restore: %v, noted %q", err, said)
				}
				if v, err := s.Notifications(ctx); err != nil || v.Link != cleanLink {
					t.Errorf("then the address is %q, %v", v.Link, err)
				}
			}
			if strings.Contains(out.String(), fakePass) {
				t.Errorf("the audit log says it:\n%s", out.String())
			}
		})
	}
	// Through the registry, as All options and a restore's options do.
	reg := options.NewRegistry(d, nil)
	s := New(Options{Backend: &kv.Keyed{Keys: map[string]kv.Backend{NotifyKey: NewNotifyPG(d)}, Rest: &kv.Memory{}}})
	reg.Add(OptionGroup, s.SaveOptions, ErrInvalid)
	raw, _ := json.Marshal(secretLink)
	var notes []string
	if n := reg.Import(ctx, options.Author{Name: "Sam", SuperAdmin: true}, map[string]json.RawMessage{"notifications.link": raw},
		func(format string, a ...any) { notes = append(notes, format) }); n != 0 || len(notes) != 1 {
		t.Errorf("restored %d, noted %q", n, notes)
	}
	// And whatever else would write its row.
	if err := d.Tx(ctx, func(tx pgx.Tx) error { return OptionGroup.Write(ctx, tx, notifyKept{Link: secretLink}) }); !errors.Is(err, options.ErrInvalid) || strings.Contains(err.Error(), fakePass) {
		t.Errorf("written: %v", err)
	}
}

// What of a saved address is used.
func TestAPlainAddress(t *testing.T) {
	for link, want := range map[string]string{
		"":                                  "",
		cleanLink:                           cleanLink,
		secretLink:                          cleanLink,
		"https://ops@221b.example.com":      "https://221b.example.com",
		"https://a:b@c:d@221b.example.com":  "https://221b.example.com",
		"https://a:b%zz@221b.example.com/x": "https://221b.example.com/x",
		"http://u:p@[2001:db8::1]:8443":     "http://[2001:db8::1]:8443",
		"https://221b.example.com/@team":    "https://221b.example.com/@team",
		"https://221b.example.com/?to=a@b":  "https://221b.example.com/?to=a@b",
		"https:ops:p@221b.example.com":      "",
		"ops:p@221b.example.com":            "",
		"https://u:p/w@221b.example.com":    "",
		"https://u:p#w@221b.example.com":    "",
	} {
		if got := plainLink(link); got != want {
			t.Errorf("%q: %q, want %q", link, got, want)
		}
	}
}

// An address saved with a password before they were refused loses it
// wherever it goes, and nothing else; it is taken out of the database at
// the start (check-18).
func TestASavedPasswordInTheConsolesAddressIsNeverUsed(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var sent []string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, string(b))
	}))
	t.Cleanup(hook.Close)
	d := dbtest.Open(t)
	var out bytes.Buffer
	log := audit.New(audit.Options{Out: &out})
	kept := &kv.Memory{}
	s := New(Options{Backend: kept, HTTP: hook.Client(), Audit: log, Cluster: func(string) (ClusterInfo, bool) { return ClusterInfo{}, false }})
	check := func(s *Store) {
		t.Helper()
		v, err := s.Notifications(ctx)
		if err != nil || v.Link != cleanLink || len(v.Channels) != 1 || !v.Channels[0].URLSet {
			t.Fatalf("shown: %+v %v", v, err)
		}
		if err := s.TestChannel(ctx, v.Channels[0].ID, Person{Name: "Sam"}); err != nil {
			t.Fatal(err)
		}
		s.notify(ctx, Card{ID: "c1"})
		b, err := s.notifySettings(ctx)
		if raw, _ := json.Marshal([]any{v, b}); err != nil || strings.Contains(string(raw), fakePass) {
			t.Errorf("read: %s %v", raw, err)
		}
		mu.Lock()
		defer mu.Unlock()
		if all := strings.Join(sent, "\n"); len(sent) != 2 || strings.Contains(all, fakePass) || strings.Contains(all, "zedname") || strings.Count(all, cleanLink+"/#/") != 2 {
			t.Errorf("sent:\n%s", all)
		}
		sent = nil
	}
	in := NotifyInput{Link: cleanLink, Channels: []ChannelInput{{Channel: Channel{Kind: ChannelWebhook, Name: "pager", On: true}, URL: hook.URL}}}
	if _, err := s.SaveNotifications(ctx, in, Person{Name: "Sam"}); err != nil {
		t.Fatal(err)
	}
	if err := changeJSON(ctx, kept, NotifyKey, func(x *NotifySettings) error { x.Link = secretLink; return nil }); err != nil {
		t.Fatal(err)
	}
	check(s)

	// In the database, as the release before saved it.
	pg := New(Options{Backend: &kv.Keyed{Keys: map[string]kv.Backend{NotifyKey: NewNotifyPG(d)}, Rest: &kv.Memory{}}, HTTP: hook.Client(), Audit: log, Cluster: s.opts.Cluster})
	if _, err := pg.SaveNotifications(ctx, in, Person{Name: "Sam"}); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(secretLink)
	for _, sql := range []string{"UPDATE options SET value = $1::jsonb WHERE option_id = 'notifications.link'", "UPDATE settings SET value = jsonb_set(value, '{link}', $1::jsonb) WHERE scope = 'notifications'"} {
		if _, err := d.Pool().Exec(ctx, sql, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	inDatabase := func() string {
		t.Helper()
		var all string
		if err := d.Pool().QueryRow(ctx, "SELECT coalesce((SELECT string_agg(value::text, ' ') FROM options), '') || coalesce((SELECT string_agg(value::text, ' ') FROM settings), '')").Scan(&all); err != nil {
			t.Fatal(err)
		}
		return all
	}
	if !strings.Contains(inDatabase(), fakePass) {
		t.Fatal("the password was not saved for the test")
	}
	reg := options.NewRegistry(d, log)
	reg.Add(OptionGroup, pg.SaveOptions, ErrInvalid)
	view, err := reg.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	export, err := reg.Export(ctx)
	if err != nil {
		t.Fatal(err)
	}
	value, err := reg.Value(ctx, "notifications.link")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal([]any{view, export, value}); strings.Contains(string(b), fakePass) || strings.Count(string(b), cleanLink) != 3 || strings.Contains(string(b), "problem") {
		t.Errorf("All options and the backup: %s", b)
	}
	check(pg)
	// Taken out, once, with the channels kept.
	for range 2 {
		if err := reg.Tidy(ctx); err != nil {
			t.Fatal(err)
		}
		if all := inDatabase(); strings.Contains(all, fakePass) || !strings.Contains(all, cleanLink) {
			t.Fatalf("in the database: %s", all)
		}
	}
	check(pg)
	if said := out.String(); strings.Contains(said, fakePass) || strings.Count(said, "saved without the user or password it had") != 1 {
		t.Errorf("the audit log:\n%s", said)
	}
}
