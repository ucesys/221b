package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/roles"
)

// helmAsk asks a console as a person, or as an agent's tool does.
func helmAsk(s *Server, sess auth.Session, ai bool, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(auth.WithSession(context.Background(), sess))
	rec := httptest.NewRecorder()
	if ai {
		asAI(s.mux).ServeHTTP(rec, req)
	} else {
		s.mux.ServeHTTP(rec, req)
	}
	return rec
}

func person(name string, admin bool, held ...roles.ID) auth.Session {
	return auth.Session{ID: name, User: auth.User{Subject: name, Username: name, Email: name + "@corp.example", Name: name}, Admin: admin, Roles: held}
}

var (
	superAdmin = person("root", true, roles.SuperAdmin)
	nsAdmin    = person("bob", false, roles.Admin)
	viewer     = person("vera", false, roles.Viewer)
)

// revealPaths are the two endpoints' addresses for a place: of the
// release, and of the application.
func revealPaths(t *testing.T, s *Server, place string) []string {
	t.Helper()
	rec, _, err := s.opts.Apps.Get(context.Background(), clusters.LocalID, "web", "conf")
	if err != nil {
		t.Fatal(err)
	}
	return []string{
		"/api/v1/helm/web/conf/value?revision=1&path=" + url.QueryEscape(place),
		"/api/v1/apps/web/conf/value?updated=" + url.QueryEscape(rec.Updated.Format(time.RFC3339Nano)) + "&path=" + url.QueryEscape(place),
	}
}

func hiding() *atomic.Int64 {
	var hide atomic.Int64
	hide.Store(1)
	return &hide
}

func withReveal(o *Options) { o.SecretsReveal = true }

func lastReveal(t *testing.T, aud *lockedBuffer) audit.Event {
	t.Helper()
	var out audit.Event
	for _, e := range auditEvents(t, aud.String()) {
		if e.Action == ActionHelmReveal {
			out = e
		}
	}
	return out
}

// Who may uncover a value, for a release's and an application's alike: a
// SuperAdmin, and an Admin of the namespace as Kubernetes says; nobody
// else, and no agent, whatever the option of owner-52 says. Each attempt
// is recorded with its place, and never with the value.
func TestAMaskedHelmValueIsShownToWhoMaySeeSecretsThere(t *testing.T) {
	const place, value = "/auth/bindPassword", "PLANTED-bind-1"
	for _, c := range []struct {
		name    string
		sess    auth.Session
		deny    string
		ai      bool
		hide    int64
		code    int
		outcome string
		reason  string
	}{
		{name: "a SuperAdmin", sess: superAdmin, code: 200, outcome: audit.OutcomeOK},
		{name: "a SuperAdmin whose role is read-only", sess: superAdmin, deny: "update secrets/web", code: 200, outcome: audit.OutcomeOK},
		{name: "an Admin of the namespace", sess: nsAdmin, code: 200, outcome: audit.OutcomeOK},
		{name: "an Admin of another namespace", sess: nsAdmin, deny: "update secrets/web", code: 403, outcome: audit.OutcomeDenied, reason: "not an Admin in this namespace"},
		{name: "a read-only Admin", sess: nsAdmin, deny: "update secrets/web", code: 403, outcome: audit.OutcomeDenied, reason: "not an Admin in this namespace"},
		{name: "a Viewer", sess: viewer, code: 403, outcome: audit.OutcomeDenied, reason: "neither an Admin nor a SuperAdmin"},
		{name: "someone with no role", sess: person("nora", false), code: 403, outcome: audit.OutcomeDenied, reason: "neither an Admin nor a SuperAdmin"},
		{name: "an agent of a SuperAdmin, option on", sess: superAdmin, ai: true, hide: 1, code: 403, outcome: audit.OutcomeDenied, reason: "not for an agent"},
		{name: "an agent of a SuperAdmin, option off", sess: superAdmin, ai: true, code: 403, outcome: audit.OutcomeDenied, reason: "not for an agent"},
	} {
		t.Run(c.name, func(t *testing.T) {
			hide := hiding()
			hide.Store(c.hide)
			_, _, s, local, aud, _ := helmSetup(t, hide, withReveal)
			if c.deny != "" {
				local.accessMu.Lock()
				local.deny = map[string]bool{c.deny: true}
				local.accessMu.Unlock()
			}
			for i, path := range revealPaths(t, s, place) {
				rec := helmAsk(s, c.sess, c.ai, path)
				if rec.Code != c.code || strings.Contains(rec.Body.String(), value) != (c.code == 200) {
					t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
				}
				if c.code == 200 {
					var got struct{ Path, Value string }
					if json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Path != place || got.Value != value || strings.Contains(rec.Body.String(), "PLANTED-alice") || rec.Header().Get("Cache-Control") != "no-store" {
						t.Errorf("%s: %s %v", path, rec.Body, rec.Header())
					}
				}
				e := lastReveal(t, aud)
				of := []string{"of=release", "of=application"}[i]
				if e.Outcome != c.outcome || e.Target != "web/conf" || e.Cluster != clusters.LocalID || e.Who.Email != c.sess.User.Email || !strings.Contains(e.Detail, of) || c.reason != "" && !strings.Contains(e.Detail, c.reason) {
					t.Errorf("%s: the record %+v", path, e)
				}
				if !strings.Contains(e.Detail, place) || i == 0 && !strings.Contains(e.Detail, `revision="1"`) {
					t.Errorf("%s: the record has no place or revision: %s", path, e.Detail)
				}
			}
			if strings.Contains(aud.String(), "PLANTED") {
				t.Error("the audit log holds a value")
			}
		})
	}
}

// secrets.reveal alone is the switch; with it or secrets.read off, or when
// Kubernetes refuses, nothing is shown.
func TestNoHelmValueIsShownWhereSecretsAreNot(t *testing.T) {
	_, _, s, _, aud, _ := helmSetup(t, hiding())
	for _, path := range revealPaths(t, s, "/auth/bindPassword") {
		if rec := helmAsk(s, superAdmin, false, path); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "secrets.reveal") {
			t.Errorf("with secrets.reveal off, %s: %d %s", path, rec.Code, rec.Body)
		}
		if e := lastReveal(t, aud); e.Outcome != audit.OutcomeDenied || !strings.Contains(e.Detail, "secrets.reveal is off") || !strings.Contains(e.Detail, "/auth/bindPassword") {
			t.Errorf("the record: %+v", e)
		}
	}
	_, _, s, local, aud, _ := helmSetup(t, hiding(), withReveal)
	local.SetSecrets(false)
	for _, path := range revealPaths(t, s, "/auth/bindPassword") {
		if rec := helmAsk(s, superAdmin, false, path); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "secrets.read") {
			t.Errorf("with secrets.read off, %s: %d %s", path, rec.Code, rec.Body)
		}
		if e := lastReveal(t, aud); e.Outcome != audit.OutcomeDenied || !strings.Contains(e.Detail, "secrets.read is off") || !strings.Contains(e.Detail, "/auth/bindPassword") {
			t.Errorf("with secrets.read off, the record: %+v", e)
		}
	}
	local.SetSecrets(true)
	// Who may write Secrets but not list them is refused by Kubernetes.
	local.accessMu.Lock()
	local.deny = map[string]bool{"list secrets/web": true}
	local.accessMu.Unlock()
	for _, path := range revealPaths(t, s, "/auth/bindPassword") {
		rec := helmAsk(s, nsAdmin, false, path)
		if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "PLANTED") || lastReveal(t, aud).Outcome != audit.OutcomeDenied {
			t.Errorf("who may not list Secrets, %s: %d %s %+v", path, rec.Code, rec.Body, lastReveal(t, aud))
		}
	}
	if strings.Contains(aud.String(), "PLANTED") {
		t.Error("the audit log holds a value")
	}
}

// What is asked for must be one masked value, of what the person saw:
// anything else is refused and recorded, with nothing of the values.
func TestAHelmValueIsShownOnlyWhereItIsMaskedAndUnchanged(t *testing.T) {
	_, _, s, local, aud, k := helmSetup(t, hiding(), withReveal)
	for place, want := range map[string]int{
		"/auth/users/alice": 200, "/db/url": 200, "/auth/ldap/filter": 200,
		"/auth/mode": 404, "/auth/ldap/url": 404, "/auth/ldap/existingSecret": 404, "/auth": 404, "/auth/users": 404, "/nothing": 404,
		"/auth/trustedProxies/0": 404, "/auth/trustedProxies/-1": 404, "/auth/trustedProxies/00": 404, "/auth/bindPassword/0": 404, "/": 404,
		"": 400, "auth.bindPassword": 400, "/auth~2x": 400, "/" + strings.Repeat("a", kube.MaxPlace): 400, strings.Repeat("/a", 65): 400,
	} {
		for _, path := range revealPaths(t, s, place) {
			rec := helmAsk(s, superAdmin, false, path)
			if rec.Code != want || strings.Contains(rec.Body.String(), "PLANTED") != (want == 200) {
				t.Errorf("%.80q, %.60s: %d %.200s", place, path, rec.Code, rec.Body)
			}
			if e := lastReveal(t, aud); (e.Outcome == audit.OutcomeOK) != (want == 200) || len(e.Detail) > 2*kube.MaxPlace {
				t.Errorf("%.80q: the record %.300v", place, e)
			}
		}
	}
	stale := func(path string) {
		t.Helper()
		rec := helmAsk(s, superAdmin, false, path)
		if rec.Code != http.StatusConflict || strings.Contains(rec.Body.String(), "PLANTED") || !strings.Contains(lastReveal(t, aud).Detail, "changed") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	for _, rev := range []string{"", "0", "-1", "x"} {
		if rec := helmAsk(s, superAdmin, false, "/api/v1/helm/web/conf/value?path=/db/url&revision="+rev); rec.Code != http.StatusBadRequest {
			t.Errorf("revision %q: %d", rev, rec.Code)
		}
	}
	// Changed since: a newer revision, also one the cache has not seen,
	// and a newer save.
	was := revealPaths(t, s, "/db/url")
	putRelease(t, k, local, 2, strings.ReplaceAll(helmConf, "PLANTED-url-4", "PLANTED-newer-9"))
	stale(was[0])
	stale("/api/v1/helm/web/conf/value?path=/db/url&revision=3")
	if rec := helmAsk(s, superAdmin, false, strings.Replace(was[0], "revision=1", "revision=2", 1)); rec.Code != 200 || !strings.Contains(rec.Body.String(), "PLANTED-newer-9") {
		t.Errorf("the newest revision: %d %s", rec.Code, rec.Body)
	}
	app, _, err := s.opts.Apps.Get(context.Background(), clusters.LocalID, "web", "conf")
	if err != nil {
		t.Fatal(err)
	}
	app.Updated = app.Updated.Add(time.Second)
	if err := s.opts.Apps.Save(context.Background(), app, nil); err != nil {
		t.Fatal(err)
	}
	stale(was[1])
	stale("/api/v1/apps/web/conf/value?path=/db/url")
	for _, path := range []string{"/api/v1/helm/web/none/value?path=/db/url&revision=1", "/api/v1/apps/web/none/value?path=/db/url&updated=x"} {
		if rec := helmAsk(s, superAdmin, false, path); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	// A record that cannot be read says nothing of what it holds.
	local.accessMu.Lock()
	for _, sec := range local.full {
		sec.Data["release"] = []byte(`{"config":{"password":"PLANTED-broken"`)
	}
	local.accessMu.Unlock()
	if rec := helmAsk(s, superAdmin, false, "/api/v1/helm/web/conf/value?path=/password&revision=2"); rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "PLANTED") {
		t.Errorf("a broken record: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(aud.String(), "PLANTED") {
		t.Error("the audit log holds a value")
	}
}

// The value is read live as the person, not taken from the cache, and is
// in no other answer before or after, nor in what an agent may read.
func TestAnUncoveredHelmValueIsNowhereElse(t *testing.T) {
	hide := hiding()
	hide.Store(0)
	_, _, s, local, aud, _ := helmSetup(t, hide, withReveal)
	local.accessMu.Lock()
	local.readAs = nil
	local.accessMu.Unlock()
	for _, path := range revealPaths(t, s, "/auth/bindPassword") {
		if rec := helmAsk(s, nsAdmin, false, path); rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	local.accessMu.Lock()
	if len(local.readAs) != 1 || local.readAs[0].Nobody() {
		t.Errorf("the release was not read live as the person: %+v", local.readAs)
	}
	local.accessMu.Unlock()
	for _, path := range []string{
		"/api/v1/helm/web/conf", "/api/v1/apps/web/conf", "/api/v1/apps", "/api/v1/snapshot?views=helm,namespaces", "/api/v1/watson/history?lines=200",
		"/api/v1/objects/Secret/web/sh.helm.release.v1.conf.v1", "/api/v1/yaml/Secret/web/sh.helm.release.v1.conf.v1",
	} {
		for _, ai := range []bool{false, true} {
			rec := helmAsk(s, superAdmin, ai, path)
			if strings.Contains(rec.Body.String(), "PLANTED") {
				t.Errorf("%s (an agent: %v) holds a value: %s", path, ai, rec.Body)
			}
			if ai && strings.Contains(rec.Body.String(), "maskedAt") && strings.Contains(path, "/apps") {
				t.Errorf("%s gives an agent the places: %s", path, rec.Body)
			}
		}
	}
	tools := s.newToolbox(clusters.LocalID, s.opts.Cluster, superAdmin, true)
	for name, in := range map[string]string{"get_helm_release": `{"namespace":"web","name":"conf"}`, "list_helm_releases": `{}`, "watson_history": `{"lines":50}`} {
		if r := tools.Run(context.Background(), name, json.RawMessage(in)); strings.Contains(r.Text, "PLANTED") || strings.Contains(r.Text, "maskedAt") || strings.Contains(r.Text, "bindPassword") {
			t.Errorf("%s: %s", name, r.Text)
		}
	}
	if strings.Contains(aud.String(), "PLANTED") {
		t.Error("the audit log holds a value")
	}
	// The places people are given are those that can be uncovered.
	var d struct{ MaskedAt []string }
	if err := json.Unmarshal(helmAsk(s, superAdmin, false, "/api/v1/helm/web/conf").Body.Bytes(), &d); err != nil || strings.Join(d.MaskedAt, " ") != "/auth/bindPassword /auth/ldap/filter /auth/users/alice /db/url" {
		t.Fatalf("the release's places: %v %v", d.MaskedAt, err)
	}
	for _, place := range d.MaskedAt {
		for _, path := range revealPaths(t, s, place) {
			if rec := helmAsk(s, superAdmin, false, path); rec.Code != 200 {
				t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
			}
		}
	}
	var a struct{ MaskedAt []string }
	if err := json.Unmarshal(helmAsk(s, superAdmin, false, "/api/v1/apps/web/conf").Body.Bytes(), &a); err != nil || len(a.MaskedAt) != len(d.MaskedAt) {
		t.Errorf("the application's places: %v %v", a.MaskedAt, err)
	}
	// Uncovering and saving the page's text changes nothing.
	shown, _ := maskRecordValues(helmConf, kube.ShowValues)
	got, err := restoreMasked(shown, helmConf)
	x, _ := apps.Values(helmConf, nil)
	y, _ := apps.Values(got, nil)
	if removed, changed := apps.ValueChanges(x, y); err != nil || len(removed)+len(changed) > 0 {
		t.Errorf("saving changed %v %v (%v)", removed, changed, err)
	}
}

// The answer of a save says when it was saved more exactly than the
// database keeps it: a value is shown by it all the same, and not by the
// answer of the save before.
func TestAValueIsShownRightAfterASave(t *testing.T) {
	srv, c, _, _, _, _ := helmSetup(t, hiding(), withReveal, func(o *Options) {
		at := time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC)
		o.Now = func() time.Time {
			at = at.Add(1001 * time.Nanosecond)
			return at
		}
	})
	save := func(values string) (updated string) {
		t.Helper()
		r, b := send(t, c, http.MethodPut, srv.URL+"/api/v1/apps/web/conf", `{"values":`+quoteJSON(values)+`}`)
		var v struct {
			Updated  string
			MaskedAt []string
		}
		if r.StatusCode != http.StatusOK || json.Unmarshal([]byte(b), &v) != nil || len(v.MaskedAt) != 1 {
			t.Fatalf("%s %s", r.Status, b)
		}
		return v.Updated
	}
	reveal := func(updated string) (int, string) {
		t.Helper()
		r, b := send(t, c, http.MethodGet, srv.URL+"/api/v1/apps/web/conf/value?path=/password&updated="+url.QueryEscape(updated), "")
		return r.StatusCode, b
	}
	first := save("password: PLANTED-first\n")
	if code, b := reveal(first); code != http.StatusOK || !strings.Contains(b, "PLANTED-first") {
		t.Fatalf("right after the save (%s): %d %s", first, code, b)
	}
	second := save("password: PLANTED-second\n")
	if code, b := reveal(first); code != http.StatusConflict || strings.Contains(b, "PLANTED") {
		t.Errorf("by the save before: %d %s", code, b)
	}
	if code, b := reveal(second); code != http.StatusOK || !strings.Contains(b, "PLANTED-second") {
		t.Errorf("by the second save: %d %s", code, b)
	}
}

// paramReveals gives web/conf parameters and a saved command, and the
// addresses of a masked one of each.
func paramReveals(t *testing.T, s *Server) (paths []string, updated string) {
	t.Helper()
	ctx := context.Background()
	rec, v, err := s.opts.Apps.Get(ctx, clusters.LocalID, "web", "conf")
	if err != nil {
		t.Fatal(err)
	}
	rec.Params = []string{"replicaCount=3", "smtp.apiToken=PLANTED-param-1"}
	rec.Commands = []apps.Command{{Name: "Scale up", Params: []string{"smtp.apiToken=PLANTED-param-2"}}, {Name: "Plain", Params: []string{"replicaCount=5"}}}
	if err := s.opts.Apps.Save(ctx, rec, &v); err != nil {
		t.Fatal(err)
	}
	if rec, _, err = s.opts.Apps.Get(ctx, clusters.LocalID, "web", "conf"); err != nil {
		t.Fatal(err)
	}
	updated = url.QueryEscape(rec.Updated.Format(time.RFC3339Nano))
	base := "/api/v1/apps/web/conf/value?updated=" + updated
	return []string{base + "&in=params&path=" + url.QueryEscape("/1/smtp.apiToken"), base + "&in=command&command=Scale+up&path=" + url.QueryEscape("/0/smtp.apiToken")}, updated
}

// A masked parameter, an application's or a saved command's, is shown to
// the same people as a masked value, and to nobody else; each attempt is
// recorded without the value.
func TestAMaskedParameterIsShownToAdminsOnly(t *testing.T) {
	for _, c := range []struct {
		name string
		sess auth.Session
		deny string
		ai   bool
		off  bool
		code int
	}{
		{name: "a SuperAdmin", sess: superAdmin, code: 200},
		{name: "an Admin of the namespace", sess: nsAdmin, code: 200},
		{name: "an Admin of another namespace", sess: nsAdmin, deny: "update secrets/web", code: 403},
		{name: "an Admin who may not list Secrets there", sess: nsAdmin, deny: "list secrets/web", code: 403},
		{name: "a Viewer", sess: viewer, code: 403},
		{name: "an agent of a SuperAdmin", sess: superAdmin, ai: true, code: 403},
		{name: "a SuperAdmin where secrets.reveal is off", sess: superAdmin, off: true, code: 403},
	} {
		t.Run(c.name, func(t *testing.T) {
			hide := hiding()
			hide.Store(0)
			_, _, s, local, aud, _ := helmSetup(t, hide, func(o *Options) { o.SecretsReveal = !c.off })
			paths, _ := paramReveals(t, s)
			if c.deny != "" {
				local.accessMu.Lock()
				local.deny = map[string]bool{c.deny: true}
				local.accessMu.Unlock()
			}
			for i, path := range paths {
				rec := helmAsk(s, c.sess, c.ai, path)
				value := []string{"PLANTED-param-1", "PLANTED-param-2"}[i]
				if rec.Code != c.code || strings.Contains(rec.Body.String(), value) != (c.code == 200) || c.code == 200 && rec.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
				}
				e := lastReveal(t, aud)
				of := []string{"of=parameter", `of=command command="Scale up"`}[i]
				if e.Target != "web/conf" || e.Who.Email != c.sess.User.Email || (e.Outcome == audit.OutcomeOK) != (c.code == 200) || !strings.Contains(e.Detail, of) || !strings.Contains(e.Detail, "smtp.apiToken") {
					t.Errorf("%s: the record %+v", path, e)
				}
			}
			if strings.Contains(aud.String(), "PLANTED") {
				t.Error("the audit log holds a value")
			}
		})
	}
}

// Only what is masked is shown, as it was when the page was read; the
// application says the places to people and never to an agent.
func TestAParametersPlacesAreForPeopleAndForWhatIsMasked(t *testing.T) {
	hide := hiding()
	hide.Store(0)
	_, _, s, _, _, _ := helmSetup(t, hide, withReveal)
	paths, updated := paramReveals(t, s)
	var a struct {
		Params           []string
		ParamsMaskedAt   []string
		CommandsMaskedAt map[string][]string
	}
	rec := helmAsk(s, superAdmin, false, "/api/v1/apps/web/conf")
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil || strings.Join(a.ParamsMaskedAt, " ") != "/1/smtp.apiToken" || len(a.CommandsMaskedAt) != 1 || strings.Join(a.CommandsMaskedAt["Scale up"], " ") != "/0/smtp.apiToken" || strings.Contains(rec.Body.String(), "PLANTED") {
		t.Fatalf("%s (%v)", rec.Body, err)
	}
	if rec := helmAsk(s, superAdmin, true, "/api/v1/apps/web/conf"); rec.Code != 200 || strings.Contains(rec.Body.String(), "MaskedAt") || strings.Contains(rec.Body.String(), "PLANTED") {
		t.Errorf("an agent is given %d %s", rec.Code, rec.Body)
	}
	base := "/api/v1/apps/web/conf/value?updated=" + updated
	for path, code := range map[string]int{
		base + "&in=params&path=/0/replicaCount":                      404,
		base + "&in=params&path=/0/smtp.apiToken":                     404,
		base + "&in=command&command=Plain&path=/0/replicaCount":       404,
		base + "&in=command&command=Gone&path=/0/smtp.apiToken":       404,
		base + "&in=else&path=/1/smtp.apiToken":                       400,
		strings.Replace(paths[0], updated, "2020-01-01T00:00:00Z", 1): 409,
		strings.Replace(paths[1], updated, "2020-01-01T00:00:00Z", 1): 409,
	} {
		if rec := helmAsk(s, superAdmin, false, path); rec.Code != code || strings.Contains(rec.Body.String(), "PLANTED") {
			t.Errorf("%s: %d %s, want %d", path, rec.Code, rec.Body, code)
		}
	}
}
