package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/settings"
)

// optionsWorld is a console over a database, with All options: Sam and Tom
// are SuperAdmins, Vic a SuperViewer.
func optionsWorld(t *testing.T) (*httptest.Server, *lockedBuffer) {
	t.Helper()
	return optionsWorldWith(t)
}

// optionsWorldWith is optionsWorld with more groups of options.
func optionsWorldWith(t *testing.T, groups ...*options.Group) (*httptest.Server, *lockedBuffer) {
	t.Helper()
	d, ctx, out := dbtest.Open(t), context.Background(), &lockedBuffer{}
	hash, _ := auth.HashPassword("correct horse battery staple")
	log := audit.New(audit.Options{Out: out})
	svc, err := auth.New(auth.Config{Mode: auth.ModeLocal, SessionIdle: 30 * time.Minute, SessionMax: 2 * time.Hour, Local: []auth.LocalUser{
		{Username: "sam", Name: "Sam", Roles: []string{"superAdmin"}, PasswordHash: hash},
		{Username: "tom", Name: "Tom", Roles: []string{"superAdmin"}, PasswordHash: hash},
		{Username: "vic", Name: "Vic", Roles: []string{"superViewer"}, PasswordHash: hash},
	}}, quietLog(), log, nil)
	if err != nil {
		t.Fatal(err)
	}
	reg := options.NewRegistry(d, log)
	reg.Add(auth.OptionGroup, nil)
	for _, g := range groups {
		reg.Add(g, nil)
	}
	shared := settings.NewService(ctx, kube.KeyStorage{Backend: settings.NewPG(d), Key: settings.SettingsKey}, settings.Default, quietLog(), nil)
	src := &source{Source: fake.New("n1"), logs: map[string][]string{}}
	srv := httptest.NewServer(New(Options{Store: live.New(src, live.Options{}), Cluster: src, Settings: shared, Options: reg, Auth: svc, Audit: log, Logger: quietLog(),
		UI: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") })}))
	t.Cleanup(srv.Close)
	return srv, out
}

func optionIn(t *testing.T, body, id string) options.OptionView {
	t.Helper()
	var v options.View
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	for _, s := range v.Sets {
		for _, o := range s.Options {
			if o.ID == id {
				return o
			}
		}
	}
	t.Fatalf("no option %s in %s", id, body)
	return options.OptionView{}
}

// All options lists every option to a SuperAdmin alone, and changes each
// through its own page's save: the same refusal, the same audit record,
// read by the page at once, and never over a newer version (owner-41).
func TestAllOptionsIsASuperAdminsAndSavesAsThePages(t *testing.T) {
	srv, out := optionsWorld(t)
	sam, tom, vic := signIn(t, srv, "sam"), signIn(t, srv, "tom"), signIn(t, srv, "vic")
	list, put := srv.URL+"/api/v1/admin/options", srv.URL+"/api/v1/admin/options/"
	grace := `{"values":{"general.pending_grace_seconds":300},"versions":{"general.pending_grace_seconds":0}}`
	for _, req := range [][3]string{{"GET", list, ""}, {"PUT", put + "general.pending_grace_seconds", grace}} {
		if r, _ := send(t, vic, req[0], req[1], req[2]); r.StatusCode != http.StatusForbidden {
			t.Errorf("a SuperViewer's %s: %d", req[0], r.StatusCode)
		}
	}
	r, b := send(t, sam, "GET", list, "")
	if o := optionIn(t, b, "general.pending_grace_seconds"); r.StatusCode != http.StatusOK || string(o.Value) != "120" || o.Changed || o.Version != 0 || o.Max == nil || *o.Max != 3600 {
		t.Fatalf("the list: %d %+v", r.StatusCode, o)
	}
	for _, word := range []string{"password", "apiKey", "webhook", "Secret"} {
		if strings.Contains(strings.ToLower(b), `"id":"`+strings.ToLower(word)) {
			t.Errorf("the list has an option called %s", word)
		}
	}
	// Sam's change is the page's too, with who made it.
	r, b = send(t, sam, "PUT", put+"general.pending_grace_seconds", grace)
	if o := optionIn(t, b, "general.pending_grace_seconds"); r.StatusCode != http.StatusOK || string(o.Value) != "300" || !o.Changed || o.Version != 1 || o.UpdatedBy != "Sam" || o.UpdatedAt == nil {
		t.Fatalf("after the change: %d %+v", r.StatusCode, o)
	}
	if _, b := send(t, vic, "GET", srv.URL+"/api/v1/settings", ""); !strings.Contains(b, `"pendingGraceSeconds":300`) {
		t.Errorf("the settings say %s", b)
	}
	if !strings.Contains(out.String(), `"action":"`+audit.ActionSettings+`"`) {
		t.Errorf("the audit log says %s", out)
	}
	// Tom, who read it before, is asked to reload.
	if r, b := send(t, tom, "PUT", put+"general.pending_grace_seconds", grace); r.StatusCode != http.StatusConflict || !strings.Contains(b, "reload") {
		t.Errorf("a change over an older version: %d %s", r.StatusCode, b)
	}
	// One refusal, whichever way a value comes: the page, and here.
	_, page := send(t, sam, "PUT", srv.URL+"/api/v1/settings", `{"refreshSeconds": 9999}`)
	r, here := send(t, sam, "PUT", put+"general.refresh_seconds", `{"values":{"general.refresh_seconds":9999},"versions":{"general.refresh_seconds":0}}`)
	if r.StatusCode != http.StatusBadRequest || page != here {
		t.Errorf("the page says %s, All options %d %s", page, r.StatusCode, here)
	}
	// Options that depend on each other: all or none.
	limits := `"versions":{"sherlock.daily_usd":0,"sherlock.monthly_usd":0}`
	if r, b := send(t, sam, "PUT", put+"sherlock.limits", `{"values":{"sherlock.daily_usd":50,"sherlock.monthly_usd":40},`+limits+`}`); r.StatusCode != http.StatusBadRequest || !strings.Contains(b, "above the monthly cap") {
		t.Errorf("a daily limit above the monthly one: %d %s", r.StatusCode, b)
	}
	if _, b := send(t, sam, "GET", list, ""); optionIn(t, b, "sherlock.daily_usd").Version != 0 {
		t.Error("half of a refused change was kept")
	}
	if r, b := send(t, sam, "PUT", put+"sherlock.limits", `{"values":{"sherlock.daily_usd":5,"sherlock.monthly_usd":40},`+limits+`}`); r.StatusCode != http.StatusOK || string(optionIn(t, b, "sherlock.monthly_usd").Value) != "40" {
		t.Errorf("both limits: %d %s", r.StatusCode, b)
	}
	// A clock alone is saved with the date's default.
	if r, b := send(t, sam, "PUT", put+"general.time_format", `{"values":{"general.clock":"24h"},"versions":{"general.clock":0,"general.date_format":0}}`); r.StatusCode != http.StatusOK {
		t.Errorf("the clock alone: %d %s", r.StatusCode, b)
	}
	if _, b := send(t, sam, "GET", srv.URL+"/api/v1/settings", ""); !strings.Contains(b, `"timeFormat":{"date":"iso","clock":"24h"}`) {
		t.Errorf("the settings say %s", b)
	}
	// Set back: the default, with who set it back, over its version.
	r, b = send(t, tom, "PUT", put+"general.pending_grace_seconds", `{"reset":["general.pending_grace_seconds"],"versions":{"general.pending_grace_seconds":1}}`)
	if o := optionIn(t, b, "general.pending_grace_seconds"); r.StatusCode != http.StatusOK || string(o.Value) != "120" || o.Changed || o.Version != 2 || o.UpdatedBy != "Tom" {
		t.Errorf("after setting it back: %d %+v", r.StatusCode, o)
	}
	// The option with no page but this one.
	r, b = send(t, sam, "PUT", put+auth.SyncTimeoutOption, `{"values":{"ldap.sync_timeout":12},"versions":{"ldap.sync_timeout":0}}`)
	if r.StatusCode != http.StatusOK || string(optionIn(t, b, auth.SyncTimeoutOption).Value) != "12" || !strings.Contains(out.String(), options.ActionOptions) {
		t.Errorf("the directory sync's limit: %d %s", r.StatusCode, b)
	}
	for name, c := range map[string]struct {
		set, body string
		want      int
	}{
		"no versions":       {"general.refresh_seconds", `{"values":{"general.refresh_seconds":5}}`, http.StatusBadRequest},
		"an unknown set":    {"general.none", `{"reset":["general.none"],"versions":{}}`, http.StatusNotFound},
		"an unknown field":  {"general.refresh_seconds", `{"value":5}`, http.StatusBadRequest},
		"another kind":      {"general.refresh_seconds", `{"values":{"general.refresh_seconds":"5"},"versions":{"general.refresh_seconds":0}}`, http.StatusBadRequest},
		"nothing to change": {"general.refresh_seconds", `{"versions":{"general.refresh_seconds":0}}`, http.StatusBadRequest},
	} {
		if r, b := send(t, sam, "PUT", put+c.set, c.body); r.StatusCode != c.want || !strings.Contains(b, `"error"`) {
			t.Errorf("%s: %d %s, want %d", name, r.StatusCode, b, c.want)
		}
	}
}
