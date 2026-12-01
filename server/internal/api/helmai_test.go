package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/apps/appstest"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/watson"
)

// What a release of the tests below holds: a setting of each kind that
// people see, and credentials that nobody does.
const (
	helmConf = `
auth:
  mode: ldap
  trustedProxies: ["10.42.0.0/16"]
  bindPassword: PLANTED-bind-1
  users: {alice: PLANTED-alice-2}
  ldap:
    url: ldaps://ldap.corp.example
    bindDN: cn=svc,dc=corp,dc=example
    existingSecret: conf-ldap
    filter: "(&(uid={0})(userPassword=PLANTED-filter-3))"
db: {url: "postgres://app:PLANTED-url-4@db/x"}
`
	helmNotes = "Sign in through ldaps://ldap.corp.example with PLANTED-bind-1. It is read again every 2m. See the docs."
)

var (
	helmSettings = []string{"ldaps://ldap.corp.example", "cn=svc,dc=corp,dc=example", "conf-ldap", "10.42.0.0/16"}
	helmDefaults = map[string]any{"auth": map[string]any{"kubernetes": map[string]any{"accessTTL": "2m"}}, "adminPassword": "PLANTED-default-5"}
)

// helmSetup is a console on the simulator with the release web/conf, live
// and in the cache, and an application of the same values. hide is what
// the option answers: 1 hides, 0 shows; -1 has no option to ask.
func helmSetup(t *testing.T, hide *atomic.Int64, mods ...func(*Options)) (srv *httptest.Server, c *http.Client, s *Server, local *source, aud *lockedBuffer, k kubernetes.Interface) {
	t.Helper()
	simSrv := httptest.NewServer(sim.New(sim.Options{Nodes: 3, Pods: 12, Seed: 7}))
	t.Cleanup(simSrv.Close)
	var opts *Options
	all := append([]func(*Options){func(o *Options) {
		o.Apps = appstest.Store(t)
		o.Watson = watson.New(watson.Options{Audit: o.Audit, Logger: quietLog(), CheckEvery: 50 * time.Millisecond})
		if hide.Load() >= 0 {
			o.HideHelmSettings = func(context.Context) bool { return hide.Load() == 1 }
		}
		opts = o
	}}, mods...)
	srv, c, m, aud, local, liveStore := multiSetupWith(t, "ops@corp.example", nil, all...)
	cfg := &rest.Config{Host: simSrv.URL, ContentConfig: rest.ContentConfig{ContentType: "application/json"}}
	local.restCfg = cfg
	if err := m.SetLocal(context.Background(), clusters.Spec{Name: "Here", Env: clusters.EnvOther, Mode: clusters.ModeWrite, Server: simSrv.URL, Auth: clusters.AuthInCluster, CA: clusters.CAPEM}, local, liveStore); err != nil {
		t.Fatal(err)
	}
	k = kubernetes.NewForConfigOrDie(cfg)
	putRelease(t, k, local, 1, helmConf)
	if err := opts.Apps.Save(context.Background(), apps.Record{Cluster: clusters.LocalID, Namespace: "web", Name: "conf", Values: helmConf + "# PLANTED-comment-6\n",
		Source: apps.Source{Repo: "https://git.invalid/conf", Ref: "main", RefKind: apps.RefBranch}}, nil); err != nil {
		t.Fatal(err)
	}
	return srv, c, New(*opts), local, aud, k
}

// putRelease keeps a revision of web/conf, live and in the cache.
func putRelease(t *testing.T, k kubernetes.Interface, local *source, revision int, values string) *corev1.Secret {
	t.Helper()
	var config map[string]any
	if err := yaml.Unmarshal([]byte(values), &config); err != nil {
		t.Fatal(err)
	}
	rec := helmRecord("conf", "web", revision, "deployed", config)
	rec.Info.Notes, rec.Chart.Values = helmNotes, helmDefaults
	v := string(rune('0' + revision))
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.conf.v" + v, Namespace: "web", Labels: map[string]string{"owner": "helm", "name": "conf", "version": v, "status": "deployed"}},
		Type: kube.HelmSecretType, Data: map[string][]byte{"release": kube.EncodeHelmRelease(rec)}}
	if _, err := k.CoreV1().Secrets("web").Create(context.Background(), sec, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	local.putSecret(sec)
	return sec
}

// Every way to read a release's or an application's values, notes or
// Watson's output: people see the settings, whatever the option says.
// Agents do only while it is off, at once and also for what is kept
// already, and no one ever sees a credential (owner-52).
func TestHelmSettingsAreForPeopleAndForAgentsOnlyWhenTheOptionSaysSo(t *testing.T) {
	var hide atomic.Int64
	hide.Store(1)
	srv, c, s, _, _, _ := helmSetup(t, &hide)
	lines := []string{"helm get values conf -n web", "helm get values conf -n web -a -o json", "helm status conf -n web", "helm status conf -n web -o yaml"}
	var ids []string
	for _, line := range lines {
		it := submit(t, srv, c, line, true)
		ids = append(ids, it.ID)
		watsonStream(t, srv, c, func(m map[string]watsonItem) bool { return m[it.ID].Status == watson.StatusDone })
	}
	ops := auth.Session{ID: "ops", User: auth.User{Subject: "ops@corp.example", Username: "ops@corp.example", Email: "ops@corp.example"}, Admin: true, Roles: []roles.ID{roles.SuperAdmin}}
	person := func(path string) string {
		t.Helper()
		r, b := send(t, c, http.MethodGet, srv.URL+path, "")
		if r.StatusCode != http.StatusOK {
			t.Fatalf("%s: %s %s", path, r.Status, b)
		}
		return unescaped(b)
	}
	// What a tool of an agent's is given for the same path.
	agent := func(path string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(auth.WithSession(context.Background(), ops))
		rec := httptest.NewRecorder()
		asAI(s.mux).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s as an agent: %d %s", path, rec.Code, rec.Body)
		}
		return unescaped(rec.Body.String())
	}
	shows := func(who, what, text string, want bool) {
		t.Helper()
		if strings.Contains(text, "PLANTED") {
			t.Errorf("%s see a credential in %s:\n%s", who, what, text)
		}
		for _, v := range helmSettings {
			if !strings.Contains(text, v) == want {
				t.Errorf("%s, %s: %q shows, want %v:\n%s", who, what, v, want, text)
			}
		}
	}
	// On, off, and on again.
	for _, value := range []int64{1, 0, 1} {
		hide.Store(value)
		for _, path := range []string{"/api/v1/helm/web/conf", "/api/v1/apps/web/conf", "/api/v1/apps"} {
			shows("people", path, person(path), true)
			shows("agents", path, agent(path), value == 0)
		}
		notes := "every 2m. See the docs."
		if p, a := person("/api/v1/helm/web/conf"), agent("/api/v1/helm/web/conf"); !strings.Contains(p, notes) || strings.Contains(a, notes) != (value == 0) || strings.Contains(a, kube.NotesHidden) != (value == 1) {
			t.Errorf("%d: the notes\npeople %s\nagents %s", value, p, a)
		}
		for i, id := range ids {
			if i == 2 {
				// The table of helm status has the notes alone.
				p, a := person("/api/v1/watson/commands/"+id), agent("/api/v1/watson/commands/"+id)
				if !strings.Contains(p, notes) || strings.Contains(a, notes) != (value == 0) || strings.Contains(p+a, "PLANTED") {
					t.Errorf("%d: helm status\npeople %s\nagents %s", value, p, a)
				}
				continue
			}
			shows("people", lines[i], person("/api/v1/watson/commands/"+id), true)
			shows("agents", lines[i], agent("/api/v1/watson/commands/"+id), value == 0)
		}
		// The history is Sherlock's: it follows the option whoever asks.
		shows("people", "the history", person("/api/v1/watson/history?lines=200"), value == 0)
		// The tools themselves.
		tools := s.newToolbox(clusters.LocalID, s.opts.Cluster, ops, true)
		run := func(name, in string) string {
			r := tools.Run(context.Background(), name, json.RawMessage(in))
			if r.Error {
				t.Fatalf("%s: %s", name, r.Text)
			}
			return unescaped(r.Text)
		}
		release := run("get_helm_release", `{"namespace":"web","name":"conf"}`)
		shows("agents", "get_helm_release", release, false)
		if strings.Contains(release, "See the docs") {
			t.Errorf("get_helm_release has the notes: %s", release)
		}
		// Its result is scrubbed besides, so a Secret's name never shows.
		history := run("watson_history", `{"lines":50}`)
		if strings.Contains(history, "PLANTED") || !strings.Contains(history, "helm get values") {
			t.Errorf("%d: watson_history: %s", value, history)
		}
		for _, v := range []string{"ldaps://ldap.corp.example", "cn=svc,dc=corp,dc=example", "10.42.0.0/16", "every 2m"} {
			if strings.Contains(history, v) != (value == 0) {
				t.Errorf("%d: watson_history and %q: %s", value, v, history)
			}
		}
	}
	// The stream of the person's panel has what they see.
	items := watsonStream(t, srv, c, func(m map[string]watsonItem) bool { return len(m) >= len(ids) })
	b, _ := json.Marshal(items[ids[0]])
	shows("people", "the stream", unescaped(string(b)), true)
}

// unescaped is JSON text with the escapes of what it holds taken out.
func unescaped(s string) string {
	return strings.NewReplacer(`\u0026`, "&", `\"`, `"`, `\n`, "\n").Replace(s)
}

// A tool's request is marked, whichever agent's it is: every toolbox is
// made by newToolbox, and a console with no option to ask hides.
func TestEveryToolReadsAsAnAgent(t *testing.T) {
	var hide atomic.Int64
	hide.Store(-1)
	_, _, s, _, _, _ := helmSetup(t, &hide)
	seen := false
	asAI(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = forAI(r.Context()) && !s.showsHelm(r.Context()) })).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if !seen {
		t.Fatal("a tool's request is not marked, or the settings show where no option says so")
	}
	// Both ways an agent is given its tools reach the API marked.
	marked := 0
	s.handle("GET /api/v1/admin/audit-mark-test", "mark-test", func(w http.ResponseWriter, r *http.Request) {})
	old := s.mux
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if forAI(r.Context()) {
			marked++
		}
		old.ServeHTTP(w, r)
	})
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	s.toolboxFor(r, clusters.LocalID, s.opts.Cluster).Run(context.Background(), "list_helm_releases", json.RawMessage(`{}`))
	reader, err := s.ReaderFor(context.Background(), clusters.LocalID, nil)
	if err != nil {
		t.Fatal(err)
	}
	reader.Tools.Run(context.Background(), "list_helm_releases", json.RawMessage(`{}`))
	if marked != 2 {
		t.Fatalf("%d of 2 requests were marked", marked)
	}
}

// A values file in which everything masked before is a setting still goes
// without its comments, where a password may be; one with nothing that
// was masked goes as it was typed.
func TestACommentNeverShowsWithThePeoplesRule(t *testing.T) {
	text := "auth:\n  mode: ldap # the bind password is PLANTED-comment\n"
	shown, masked := maskRecordValues(text, kube.ShowValues)
	if strings.Contains(shown, "PLANTED") || !strings.Contains(shown, "mode: ldap") || len(masked) != 0 {
		t.Errorf("%v %s", masked, shown)
	}
	if was, masked := maskRecordValues(text, kube.MaskValues); strings.Contains(was, "PLANTED") || strings.Contains(was, "ldap") || len(masked) != 1 {
		t.Errorf("as before: %v %s", masked, was)
	}
}

// Saving keeps what either rule hid, also values a page opened before the
// upgrade still has masked and people now see.
func TestSavingKeepsWhatEitherRuleHid(t *testing.T) {
	for name, mask := range map[string]func(any, string, *[]string) any{"people's": kube.ShowValues, "before's": kube.MaskValues} {
		shown, masked := maskRecordValues(helmConf, mask)
		if len(masked) == 0 {
			t.Fatalf("%s rule masks nothing", name)
		}
		got, err := restoreMasked(shown, helmConf)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		a, _ := apps.Values(helmConf, nil)
		b, _ := apps.Values(got, nil)
		if removed, changed := apps.ValueChanges(a, b); len(removed)+len(changed) > 0 {
			t.Errorf("%s rule: saving changed %v %v", name, removed, changed)
		}
	}
	// A setting changed beside credentials left masked.
	shown, _ := maskRecordValues(helmConf, kube.ShowValues)
	got, err := restoreMasked(strings.Replace(shown, "cn=svc,", "cn=other,", 1), helmConf)
	if err != nil || !strings.Contains(got, "cn=other,dc=corp") || !strings.Contains(got, "PLANTED-bind-1") || strings.Contains(got, kube.MaskedValue) {
		t.Errorf("%v %s", err, got)
	}
}
