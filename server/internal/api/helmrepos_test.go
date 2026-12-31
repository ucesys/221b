package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/apps/appstest"
	"github.com/ucesys/221b/server/internal/apps/repotest"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/credentials"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/watson"
)

// --- Helm repositories (Phase 12, wave 5) ---

// HR-02 to HR-09: a SuperAdmin keeps the chart repositories with Test;
// the password is written and never read back, nor audited; those who
// manage applications read the charts and versions; a new application
// from a repository's chart becomes a Watson card naming repo/chart and
// its version.
func TestHelmRepositoriesAndAnApplicationFromOne(t *testing.T) {
	apps.AllowLocalRepos.Store(true)
	t.Cleanup(func() { apps.AllowLocalRepos.Store(false) })
	f := repotest.New()
	t.Cleanup(f.Close)
	f.User, f.Password = "reader", "hunter2-secret"
	f.Add("shop", "1.0.0", map[string]string{"values.yaml": "color: blue\n", "templates/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-cm\ndata:\n  color: {{ .Values.color | quote }}\n"})
	f.Add("shop", "1.1.0", map[string]string{"values.yaml": "color: green\n", "templates/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-cm\n"})
	creds := credentials.New(credentials.Options{})
	repos := apps.NewRepos(apps.RepoOptions{Client: f.Client(), Credentials: creds})
	store := appstest.Store(t)
	simSrv := httptest.NewServer(sim.New(sim.Options{Nodes: 3, Pods: 12, Seed: 7}))
	t.Cleanup(simSrv.Close)
	srv, c, m, auditOut, local, liveStore := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Apps, o.Repos, o.Credentials = store, repos, creds
		o.Watson = watson.New(watson.Options{Audit: o.Audit, Logger: quietLog(), CheckEvery: 50 * time.Millisecond, Apps: store, Repos: repos, Credentials: creds})
	})
	ctx := context.Background()
	local.restCfg = &rest.Config{Host: simSrv.URL}
	if err := m.SetLocal(ctx, clusters.Spec{Name: "Here", Env: clusters.EnvOther, Mode: clusters.ModeWrite, Server: simSrv.URL, Auth: clusters.AuthInCluster, CA: clusters.CAPEM}, local, liveStore); err != nil {
		t.Fatal(err)
	}
	base := srv.URL + "/api/v1/helm-repositories"
	// The credentials (CR-11): the right password and a wrong one.
	cred := func(name, pass string) string {
		resp, body := send(t, c, http.MethodPost, srv.URL+"/api/v1/credentials", `{"name":"`+name+`","kind":"userpass","endpoint":"`+f.URL+`/charts","username":"reader","secret":{"password":"`+pass+`"}}`)
		if resp.StatusCode != http.StatusCreated || strings.Contains(body, pass) {
			t.Fatalf("a credential: %s %s", resp.Status, body)
		}
		return between(body, `"id":"`, `"`)
	}
	good, wrong := cred("charts", "hunter2-secret"), cred("charts wrong", "nope")
	repo := `{"kind":"helm","url":"` + f.URL + `/charts","credential":"` + good + `"}`

	// Test before saving: the wrong password, then the right one.
	if resp, body := send(t, c, http.MethodPost, base+"/test", `{"kind":"helm","url":"`+f.URL+`/charts","credential":"`+wrong+`"}`); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"ok":false`) || !strings.Contains(body, "refused the credentials") {
		t.Fatalf("a test with the wrong password: %s %s", resp.Status, body)
	}
	if resp, body := send(t, c, http.MethodPost, base+"/test", repo); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"charts":1`) {
		t.Fatalf("a test: %s %s", resp.Status, body)
	}
	resp, body := send(t, c, http.MethodPut, base+"/shop-charts", repo)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"credential":"`+good+`"`) || strings.Contains(body, "hunter2") {
		t.Fatalf("save: %s %s", resp.Status, body)
	}
	if resp, body := send(t, c, http.MethodPut, base+"/Bad%20Name", repo); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a bad name: %s %s", resp.Status, body)
	}
	if resp, body := send(t, c, http.MethodPost, base+"/shop-charts/test", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("retest: %s %s", resp.Status, body)
	}
	resp, body = send(t, c, http.MethodGet, base, "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"name":"shop-charts"`) || !strings.Contains(body, `"testOk":true`) || !strings.Contains(body, `"mayEdit":true`) || strings.Contains(body, "hunter2") {
		t.Fatalf("list: %s %s", resp.Status, body)
	}
	if resp, body := send(t, c, http.MethodGet, base+"/shop-charts/charts", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"name":"shop"`) || !strings.Contains(body, `"latest":"1.1.0"`) {
		t.Fatalf("charts: %s %s", resp.Status, body)
	}
	if resp, body := send(t, c, http.MethodPost, base+"/versions", `{"kind":"helm","repository":"shop-charts","chart":"shop"}`); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"versions":["1.1.0","1.0.0"]`) || !strings.Contains(body, `"newest":"1.1.0"`) {
		t.Fatalf("versions: %s %s", resp.Status, body)
	}
	if resp, body := send(t, c, http.MethodPost, srv.URL+"/api/v1/apps/inspect", `{"kind":"helm","repository":"shop-charts","chart":"shop","ref":"1.0.0"}`); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"ref":"1.0.0"`) || !strings.Contains(body, `"commit":"sha256:`) {
		t.Fatalf("inspect: %s %s", resp.Status, body)
	}

	// A new application from the chart: a Watson card, and the record.
	resp, body = send(t, c, http.MethodPost, srv.URL+"/api/v1/apps", `{"namespace":"web","name":"storefront","source":{"kind":"helm","repository":"shop-charts","chart":"shop","ref":"1.0.0"},"values":"color: red\n"}`)
	if resp.StatusCode != http.StatusAccepted || !strings.Contains(body, "helm install storefront shop-charts/shop --version 1.0.0 -n web --app") {
		t.Fatalf("a new application: %s %s", resp.Status, body)
	}
	rec, _, err := store.Get(ctx, clusters.LocalID, "web", "storefront")
	if err != nil || rec.Source.Kind != apps.KindHelm || rec.Source.Repo != f.URL+"/charts" || rec.HasToken {
		t.Fatalf("record: %+v %v", rec, err)
	}
	if resp, body := send(t, c, http.MethodPost, srv.URL+"/api/v1/apps", `{"namespace":"web","name":"x","source":{"kind":"helm","repository":"shop-charts","chart":"shop","ref":"1.0.0"},"credential":"`+good+`"}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a credential with a repository chart: %s %s", resp.Status, body)
	}
	if resp, body := send(t, c, http.MethodPost, srv.URL+"/api/v1/apps", `{"namespace":"web","name":"x","source":{"kind":"helm","repository":"nowhere","chart":"shop"}}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("an unknown repository: %s %s", resp.Status, body)
	}
	if resp, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/apps/web/storefront/refs", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"tags":["1.1.0","1.0.0"]`) || !strings.Contains(body, `"newerTags":["1.1.0"]`) {
		t.Fatalf("refs: %s %s", resp.Status, body)
	}

	// A viewer reads none of it; an Admin who is not a SuperAdmin changes none.
	v := signIn(t, srv, "viewer@corp.example")
	if resp, _ := send(t, v, http.MethodGet, base, ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer lists the repositories: %s", resp.Status)
	}
	if resp, _ := send(t, v, http.MethodPut, base+"/x", repo); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer saves a repository: %s", resp.Status)
	}
	// The credential the repository names is not removed while it does.
	if resp, body := send(t, c, http.MethodDelete, srv.URL+"/api/v1/credentials/"+good, ""); resp.StatusCode != http.StatusConflict || !strings.Contains(body, "Helm repository shop-charts") {
		t.Fatalf("a credential in use removed: %s %s", resp.Status, body)
	}
	if resp, _ := send(t, c, http.MethodDelete, base+"/shop-charts", ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove: %s", resp.Status)
	}
	if resp, _ := send(t, c, http.MethodDelete, base+"/shop-charts", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("remove again: %s", resp.Status)
	}
	got := auditOut.String()
	for _, want := range []string{`"action":"helmrepo.save"`, `"action":"helmrepo.test"`, `"action":"helmrepo.remove"`, `credential \"charts\"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("the audit log lacks %s: %s", want, got)
		}
	}
	if strings.Contains(got, "hunter2") {
		t.Fatal("the audit log holds the password")
	}
}

// between is the text of s after the first from, up to to.
func between(s, from, to string) string {
	_, rest, ok := strings.Cut(s, from)
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(rest, to)
	return v
}
