package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/settings"
)

// Star 221B on GitHub (CU-21; a banner since 0.14.0, the owner, November
// 27, 2026): every SuperAdmin is asked, each until they say never for
// themselves; 0.13.2's console-wide switch is ignored and kept as stored.

// starWorld is a console with sign-in for the star banner's tests: Sam
// and Tom are SuperAdmins the values name, Sue a SuperAdmin made in the
// console, Vic a SuperViewer and Adam an Admin of one namespace.
type starWorld struct {
	srv     *httptest.Server
	shared  *settings.Service
	storage settings.Storage
	keep    kv.Backend
	audit   lockedBuffer
	logs    lockedBuffer
}

// starKey is where the server keeps who said never (StarKey): written out,
// so that these tests build, and fail, on 0.13.2's code too.
const starKey = "star-prompt.json"

// newStarWorld starts the console over settings stored as stored ("" for
// none): in memory, or, with TEST_STORE=database, in a database as a
// console keeps them, the general settings and the star banner's scope.
func newStarWorld(t *testing.T, stored string) *starWorld {
	t.Helper()
	ctx := context.Background()
	w := &starWorld{storage: &settings.Memory{}, keep: &kv.Memory{}}
	if os.Getenv("TEST_STORE") == "database" {
		d := dbtest.Open(t)
		w.storage = kube.KeyStorage{Backend: settings.NewPG(d), Key: settings.SettingsKey}
		w.keep = db.NewScopeKV(d, map[string]string{starKey: "star-prompt"})
	}
	if stored != "" {
		if _, err := w.storage.Save(ctx, []byte(stored), ""); err != nil {
			t.Fatal(err)
		}
	}
	hash, _ := auth.HashPassword("correct horse battery staple")
	log := audit.New(audit.Options{Out: &w.audit})
	svc, err := auth.New(auth.Config{
		Mode: auth.ModeLocal,
		Local: []auth.LocalUser{
			{Username: "adam", Name: "Adam", Groups: []string{"web-ops"}, PasswordHash: hash},
			{Username: "sam", Name: "Sam", Roles: []string{"superAdmin"}, PasswordHash: hash},
			{Username: "tom", Name: "Tom", Roles: []string{"superAdmin"}, PasswordHash: hash},
			{Username: "vic", Name: "Vic", Roles: []string{"superViewer"}, PasswordHash: hash},
		},
		LocalGroups: []auth.LocalGroup{{Name: "web-ops", Role: roles.Admin, Namespaces: []string{"web"}}},
		SessionIdle: 30 * time.Minute,
		SessionMax:  2 * time.Hour,
	}, quietLog(), log, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Sue is made in the console and made a SuperAdmin there: no value
	// names her.
	if _, err := svc.Accounts().Create(ctx, auth.NewAccount{Username: "sue", Name: "Sue", Password: "correct horse battery staple"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Accounts().SetSuper(ctx, "sue", []roles.ID{roles.SuperAdmin}); err != nil {
		t.Fatal(err)
	}
	w.shared = settings.NewService(ctx, w.storage, settings.Default, quietLog(), nil)
	src := &source{Source: fake.New("n1"), logs: map[string][]string{}}
	w.srv = httptest.NewServer(New(Options{Store: live.New(src, live.Options{}), Cluster: src, Settings: w.shared, Auth: svc, Audit: log, KV: w.keep,
		Logger: slog.New(slog.NewTextHandler(&w.logs, nil)),
		UI:     http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") })}))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *starWorld) signIn(t *testing.T, who string) *http.Client {
	t.Helper()
	return signIn(t, w.srv, who)
}

func (w *starWorld) prompt(t *testing.T, c *http.Client) starPrompt {
	t.Helper()
	r, b := send(t, c, "GET", w.srv.URL+"/api/v1/star-prompt", "")
	var p starPrompt
	if r.StatusCode != http.StatusOK || json.Unmarshal([]byte(b), &p) != nil {
		t.Fatalf("the prompt: %d %s", r.StatusCode, b)
	}
	return p
}

func (w *starWorld) never(t *testing.T, c *http.Client) int {
	t.Helper()
	r, _ := send(t, c, "POST", w.srv.URL+"/api/v1/star-prompt/never", "{}")
	return r.StatusCode
}

// Every SuperAdmin is asked, one no value names too, once a session; a
// SuperViewer, an Admin and anyone with sign-in off never are.
func TestEverySuperAdminIsAskedToStarCU21(t *testing.T) {
	w := newStarWorld(t, "")
	sam, sue := w.signIn(t, "sam"), w.signIn(t, "sue")
	first := w.prompt(t, sam)
	if !first.Show || len(first.Session) != 16 {
		t.Fatalf("a SuperAdmin the values name is not asked: %+v", first)
	}
	if again := w.prompt(t, w.signIn(t, "sam")); !again.Show || again.Session == first.Session {
		t.Fatalf("another sign-in is another session: %+v, was %+v", again, first)
	}
	if p := w.prompt(t, sue); !p.Show || p.Session == "" {
		t.Fatalf("a SuperAdmin made in the console is not asked: %+v", p)
	}
	for _, who := range []string{"vic", "adam"} {
		c := w.signIn(t, who)
		if p := w.prompt(t, c); p.Show || p.Session != "" {
			t.Fatalf("%s is asked: %+v", who, p)
		}
		if code := w.never(t, c); code != http.StatusForbidden {
			t.Fatalf("%s said never: %d", who, code)
		}
	}
	// Sign-in off: no person to remember a choice for.
	src := &source{Source: fake.New("n1"), logs: map[string][]string{}}
	off := httptest.NewServer(New(Options{Store: live.New(src, live.Options{}), Cluster: src, Settings: w.shared, Logger: quietLog(), KV: &kv.Memory{},
		UI: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") })}))
	t.Cleanup(off.Close)
	if r, b := send(t, off.Client(), "GET", off.URL+"/api/v1/star-prompt", ""); r.StatusCode != http.StatusOK || strings.Contains(b, `"show":true`) {
		t.Fatalf("asked with sign-in off: %d %s", r.StatusCode, b)
	}
	if r, _ := send(t, off.Client(), "POST", off.URL+"/api/v1/star-prompt/never", "{}"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("never with sign-in off: %d", r.StatusCode)
	}
}

// Never show again is the person's own: Sam is not asked again, in a new
// sign-in either; Tom and Sue still are. The server keeps who and when,
// and nothing else; no settings change is audited.
func TestNeverShowAgainIsEachSuperAdminsOwnCU21(t *testing.T) {
	w := newStarWorld(t, "")
	sam, tom, sue := w.signIn(t, "sam"), w.signIn(t, "tom"), w.signIn(t, "sue")
	if !w.prompt(t, sam).Show || !w.prompt(t, tom).Show {
		t.Fatal("not asked before anyone said never")
	}
	if code := w.never(t, sam); code != http.StatusOK {
		t.Fatalf("Never show again: %d", code)
	}
	if code := w.never(t, sam); code != http.StatusOK {
		t.Fatalf("Never show again, twice: %d", code)
	}
	if p := w.prompt(t, sam); p.Show {
		t.Fatalf("Sam is asked after Never show again: %+v", p)
	}
	if p := w.prompt(t, w.signIn(t, "sam")); p.Show {
		t.Fatalf("Sam is asked again after a new sign-in: %+v", p)
	}
	if !w.prompt(t, tom).Show || !w.prompt(t, sue).Show || !w.prompt(t, w.signIn(t, "tom")).Show {
		t.Fatal("Sam's Never show again stopped the others being asked")
	}
	if code := w.never(t, sue); code != http.StatusOK || w.prompt(t, w.signIn(t, "sue")).Show || !w.prompt(t, tom).Show {
		t.Fatalf("Sue's Never show again: %d", code)
	}
	b, _, err := w.keep.LoadKey(context.Background(), starKey)
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Never map[string]time.Time `json:"never"`
	}
	if err := json.Unmarshal(b, &rec); err != nil || len(rec.Never) != 2 || rec.Never["local:sam"].IsZero() || rec.Never["local:sue"].IsZero() {
		t.Fatalf("the record: %s %v", b, err)
	}
	if strings.Contains(w.audit.String(), "star 221B") {
		t.Fatalf("audited as a setting: %s", w.audit.String())
	}
	if !strings.Contains(w.logs.String(), "chose never to be asked to star 221B again") || !strings.Contains(w.logs.String(), "user=sam") {
		t.Fatalf("the log: %s", w.logs.String())
	}
	// The settings did not change.
	if st := w.shared.Current().Settings; st.StarPrompt != nil {
		t.Fatalf("written into the settings: %+v", st)
	}
}

// 0.13.2's switch, turned off there, no longer stops the banner, and stays
// stored as it was for a rollback to 0.13.2, whatever is saved: the
// settings API and the browsers no longer see it.
func TestThe0132StarSwitchNoLongerStopsTheBannerCU21(t *testing.T) {
	w := newStarWorld(t, `{"version":1,"refreshSeconds":10,"starPrompt":false}`)
	sam := w.signIn(t, "sam")
	if p := w.prompt(t, sam); !p.Show {
		t.Fatalf("the old switch off stops the banner: %+v", p)
	}
	if r, b := send(t, sam, "GET", w.srv.URL+"/api/v1/settings", ""); r.StatusCode != http.StatusOK || strings.Contains(b, "starPrompt") || !strings.Contains(b, `"refreshSeconds":10`) {
		t.Fatalf("the settings show the switch: %d %s", r.StatusCode, b)
	}
	if r, b := send(t, sam, "PUT", w.srv.URL+"/api/v1/settings", `{"refreshSeconds": 20}`); r.StatusCode != http.StatusOK || strings.Contains(b, "starPrompt") {
		t.Fatalf("a save: %d %s", r.StatusCode, b)
	}
	if code := w.never(t, sam); code != http.StatusOK {
		t.Fatalf("Never show again: %d", code)
	}
	stored, _, err := w.storage.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stored), `"starPrompt":false`) || !strings.Contains(string(stored), `"refreshSeconds":20`) {
		t.Fatalf("the stored settings: %s", stored)
	}
	if st := w.shared.Current().Settings; st.StarPrompt == nil || *st.StarPrompt || st.RefreshSeconds != 20 {
		t.Fatalf("the settings in force: %+v", st)
	}
}

// The settings API no longer takes the switch: a save with it is refused
// and changes nothing.
func TestTheSettingsAPINoLongerTakesTheStarSwitchCU21(t *testing.T) {
	w := newStarWorld(t, "")
	sam := w.signIn(t, "sam")
	for _, body := range []string{`{"refreshSeconds": 20, "starPrompt": false}`, `{"refreshSeconds": 20, "starPrompt": true}`} {
		if r, b := send(t, sam, "PUT", w.srv.URL+"/api/v1/settings", body); r.StatusCode != http.StatusBadRequest || !strings.Contains(b, "starPrompt is no longer a setting") {
			t.Fatalf("%s: %d %s", body, r.StatusCode, b)
		}
	}
	if st := w.shared.Current().Settings; st.StarPrompt != nil || st.RefreshSeconds == 20 {
		t.Fatalf("a refused save changed the settings: %+v", st)
	}
	if !w.prompt(t, sam).Show {
		t.Fatal("not asked")
	}
}
