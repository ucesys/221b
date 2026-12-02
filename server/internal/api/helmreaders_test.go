package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/watson"
)

// What keeps the masking of before hides the settings from everyone,
// whatever the option of owner-52 says: the rows, the release's Secret as
// an object and as YAML, the agents' tools of them, the diff of manifests,
// and Helm's output where no panel takes it; nor is a credential in any.
func TestOtherReadersOfHelmDataHideTheSettingsWhateverTheOptionSays(t *testing.T) {
	const record = "sh.helm.release.v1.conf.v1"
	hidden := append([]string{"PLANTED"}, helmSettings...)
	for _, value := range []int64{1, 0} {
		var hide atomic.Int64
		hide.Store(value)
		_, _, s, local, _, _ := helmSetup(t, &hide)
		root := auth.Session{ID: "root", User: auth.User{Subject: "root", Username: "root", Email: "root@corp.example"}, Admin: true, Roles: []roles.ID{roles.SuperAdmin}}
		check := func(what, text string) {
			t.Helper()
			for _, v := range hidden {
				if strings.Contains(unescaped(text), v) {
					t.Errorf("option %d: %s has %q: %s", value, what, v, text)
				}
			}
		}
		for _, path := range []string{"/api/v1/snapshot?views=helm,namespaces", "/api/v1/objects/Secret/web/" + record, "/api/v1/yaml/Secret/web/" + record} {
			for _, ai := range []bool{false, true} {
				var h http.Handler = s.mux
				if ai {
					h = asAI(h)
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil).WithContext(auth.WithSession(context.Background(), root)))
				if rec.Code >= http.StatusInternalServerError {
					t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
				}
				check(path, rec.Body.String())
			}
		}
		tools := s.newToolbox(clusters.LocalID, s.opts.Cluster, root, true)
		for name, in := range map[string]string{
			"list_helm_releases": `{}`, "get_helm_release": `{"namespace":"web","name":"conf"}`, "audit_log": `{}`,
			"get_object": `{"kind":"Secret","namespace":"web","name":"` + record + `"}`, "get_yaml": `{"kind":"Secret","namespace":"web","name":"` + record + `"}`,
		} {
			check(name, tools.Run(context.Background(), name, json.RawMessage(in)).Text)
		}
		var vals map[string]any
		if err := yaml.Unmarshal([]byte(helmConf), &vals); err != nil {
			t.Fatal(err)
		}
		cm := func(v string) string {
			return "kind: ConfigMap\napiVersion: v1\nmetadata: {name: conf}\ndata:\n  a: \"ldaps://ldap.corp.example " + v + "\"\n  b: \"cn=svc,dc=corp,dc=example PLANTED-bind-1\"\n"
		}
		d, _ := json.Marshal(apps.Compare(cm("one"), cm("two"), "a", "b", vals))
		check("a diff", string(d))
		if !strings.Contains(string(d), "two") {
			t.Fatalf("there is no diff: %s", d)
		}
		// Output that is no panel's has only what agents may see.
		var out strings.Builder
		cfg := rest.CopyConfig(local.restCfg)
		for _, line := range []string{"helm get values conf -n web -a", "helm status conf -n web"} {
			out.Reset()
			if code := runWatsonLine(t, line, cfg, &out); code != 0 {
				t.Fatalf("%s: %d %s", line, code, out.String())
			}
			check(line, out.String())
		}
	}
}

// runWatsonLine runs a line with plain output.
func runWatsonLine(t *testing.T, line string, cfg *rest.Config, out *strings.Builder) int {
	t.Helper()
	c, err := watson.Parse(line)
	if err != nil {
		t.Fatal(err)
	}
	var d watson.Discovery
	disc, err := d.For(clusters.LocalID, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return watson.Exec(context.Background(), c, watson.Target{Config: cfg, Discovery: disc}, out, out)
}
