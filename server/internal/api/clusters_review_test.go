package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/twoperson"
)

// repointed is a connection "prod" re-pointed from cluster A to cluster B
// between two looks at it: the first look finds A's client, every later
// one B's, and its fingerprint is B's already. Nothing else of Clusters
// is asked by the role check.
type repointed struct {
	Clusters
	mu    sync.Mutex
	looks int
	a, b  *source
}

func (r *repointed) next() (*source, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.looks++
	if r.looks == 1 {
		return r.a, "fp-a"
	}
	return r.b, "fp-b"
}

func (r *repointed) Lookup(string) (*live.Store, clusters.Client, bool) {
	c, _ := r.next()
	return nil, c, true
}

// Fingerprint is the connection it runs now: B's.
func (r *repointed) Fingerprint(string) string { return "fp-b" }

func (r *repointed) Conn(string) (clusters.Conn, bool) {
	c, of := r.next()
	return clusters.Conn{Cluster: c, Fingerprint: of}, true
}

func (r *repointed) List() []clusters.Summary {
	return []clusters.Summary{{Spec: clusters.Spec{ID: "prod", Name: "prod", Mode: clusters.ModeWrite}}}
}

// Clusters review, finding 1: under strict, a role check that held the
// client of the connection before a re-point kept that cluster's verdict
// under the new connection's fingerprint, so changes ran on cluster B on
// cluster A's "match" although B's roles were never read.
func TestAVerdictIsKeptWithTheConnectionItWasReadThrough(t *testing.T) {
	a := &source{Source: fake.New("n1"), logs: map[string][]string{}}
	for _, id := range roles.All {
		a.Put(clusterRoleOf(id.ClusterRole(), (roles.Templates{}).For(id, roles.Options{}).Rules))
	}
	a.Put(clusterRoleOf(roles.NodesClusterRole, roles.Nodes().Rules))
	// B: its roles cannot be read (nothing cached), so nothing may pass.
	b := &source{Source: fake.New("n1"), logs: map[string][]string{}}
	cl := &repointed{a: a, b: b}
	s := New(Options{Clusters: cl, Logger: quietLog(), Roles: RolesOptions{Enforce: "strict"}})
	// A check that looked the connection up before the re-point.
	s.checkChangedRoles()
	if d, ok := s.monitor().Get("prod"); !ok || d.State != "match" {
		t.Fatalf("A's verdict: %+v", d)
	}
	if why := s.RoleRefusal("prod"); why == "" {
		t.Fatal("a change on B passed on A's verdict")
	}
}

// Clusters review, finding 2: the audit of a connection test said how it
// went and not where it went, so a test that sent a credential to another
// server left no trace of that server.
func TestTheAuditOfATestNamesTheServerTested(t *testing.T) {
	srv, ops, _, auditOut, _, _ := multiSetupWith(t, "ops@corp.example", nil)
	body := `{"name":"elsewhere","env":"development","server":"http://127.0.0.1:1","ca":"system","auth":"token","mode":"read","token":"` + saToken(time.Now().Add(time.Hour)) + `"}`
	if resp, out := send(t, ops, http.MethodPost, srv.URL+"/api/v1/clusters/test", body); resp.StatusCode != http.StatusOK {
		t.Fatalf("test = %d %s", resp.StatusCode, out)
	}
	if log := auditOut.String(); !strings.Contains(log, "http://127.0.0.1:1") {
		t.Fatalf("the audit does not name the server tested: %s", log)
	}
}

// Clusters review, cut list: an edit taking a cluster off production
// filed its two-person request before the edit was validated, and never
// withdrew it when the edit failed; the environment asked for was not
// validated either.
func TestAnEditThatFailsFilesNoEnvironmentRequest(t *testing.T) {
	srv, ops, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.TwoPerson = twoperson.New(nil, nil) })
	local := func(name, env string) string {
		return `{"name":"` + name + `","env":"` + env + `","description":"","server":"https://10.0.0.1:6443","ca":"system","auth":"incluster","mode":"read"}`
	}
	if resp, b := send(t, ops, http.MethodPut, srv.URL+"/api/v1/clusters/local", local("Here", "production")); resp.StatusCode != http.StatusOK {
		t.Fatalf("onto production: %s %s", resp.Status, b)
	}
	if resp, b := send(t, ops, http.MethodPut, srv.URL+"/api/v1/clusters/local", local("not a name!", "staging")); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("an invalid edit off production: %s %s", resp.Status, b)
	}
	if resp, b := send(t, ops, http.MethodPut, srv.URL+"/api/v1/clusters/local", local("Here", "nowhere")); resp.StatusCode != http.StatusBadRequest || !strings.Contains(b, `"field":"env"`) {
		t.Fatalf("an environment that is none: %s %s", resp.Status, b)
	}
	ops2 := signIn(t, srv, "ops2@corp.example")
	_, b := send(t, ops2, http.MethodGet, srv.URL+"/api/v1/admin/approvals", "")
	var list struct{ Items []approvalRow }
	_ = json.Unmarshal([]byte(b), &list)
	for _, it := range list.Items {
		if it.State == approvalPending {
			t.Fatalf("a failed edit left a request: %s", it.What)
		}
	}
}

// Clusters review, cut list: under strict, a console that lost read
// access to ClusterRoles compared the roles its cache still held, and
// stamped the old verdict as fresh at every check, so the 15-minute age
// limit never tripped.
func TestRolesThatCanNoLongerBeReadAreNotComparedAgain(t *testing.T) {
	local := &source{Source: fake.New("n1"), logs: map[string][]string{}}
	for _, id := range roles.All {
		local.Put(clusterRoleOf(id.ClusterRole(), (roles.Templates{}).For(id, roles.Options{}).Rules))
	}
	local.Put(clusterRoleOf(roles.NodesClusterRole, roles.Nodes().Rules))
	s := New(Options{Cluster: local, Logger: quietLog(), Roles: RolesOptions{Enforce: "strict"}})
	if why := s.RoleRefusal(clusters.LocalID); why != "" {
		t.Fatalf("shipped roles: %q", why)
	}
	// Twenty minutes on, the console may no longer list ClusterRoles: its
	// cache still holds what it read.
	d, _ := s.monitor().Get(clusters.LocalID)
	d.CheckedAt = time.Now().Add(-20 * time.Minute)
	s.monitor().Set(clusters.LocalID, d)
	local.SetInfo(func(i *kube.Info) {
		i.Warnings = []string{"Not allowed to list or watch clusterroles. Check the ClusterRole the chart installs."}
	})
	if why := s.RoleRefusal(clusters.LocalID); why == "" {
		t.Fatal("roles that can no longer be read passed on the cache's old copy")
	}
	s.checkChangedRoles()
	if d, _ := s.monitor().Get(clusters.LocalID); time.Since(d.CheckedAt) < time.Minute {
		t.Error("a check stamped roles it could not read as fresh")
	}
}

// changing is a connection changed after a number of looks at it: first
// cluster A with one mode, then cluster B with the other.
type changing struct {
	Clusters
	mu           sync.Mutex
	looks, after int
	a, b         clusters.Conn
}

func (c *changing) look() clusters.Conn {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.looks++; c.looks <= c.after {
		return c.a
	}
	return c.b
}

func (c *changing) Lookup(string) (*live.Store, clusters.Client, bool) {
	n := c.look()
	return n.Store, n.Cluster, true
}

func (c *changing) Conn(string) (clusters.Conn, bool) { return c.look(), true }

func (c *changing) Summary(string) (clusters.Summary, bool) {
	return clusters.Summary{Spec: c.look().Spec}, true
}

// Creating a namespace, and creating or editing a Secret, took the client
// and the verdict at different times: a connection changed in between
// sent the write to the cluster before, by the rules of the one after
// (owner-35). Whenever it changes, what is written is the cluster that
// takes changes, and a refusal is the other's.
func TestAWriteGoesWhereItsRulesWereRead(t *testing.T) {
	writes := []struct{ method, path, body string }{
		{http.MethodPut, "/api/v1/clusters/prod/secrets/web/db", `{"set":{"password":"fake-new"}}`},
		{http.MethodPost, "/api/v1/clusters/prod/secrets/web", `{"name":"made-here","set":{"a":"1"}}`},
		{http.MethodPost, "/api/v1/clusters/prod/namespaces", `{"name":"made-here"}`},
	}
	// What each kind of connection is like, and whether it takes changes.
	kinds := []struct {
		name         string
		mode         string
		shipped, may bool
	}{
		{"read-only", clusters.ModeRead, true, false},
		{"with unread roles", clusters.ModeWrite, false, false},
		{"that takes changes", clusters.ModeWrite, true, true},
	}
	connect := func(k int, fp string) (clusters.Conn, *source) {
		src := &source{Source: fake.New("n1"), logs: map[string][]string{}}
		seedSecret(src)
		if kinds[k].shipped {
			for _, id := range roles.All {
				src.Put(clusterRoleOf(id.ClusterRole(), (roles.Templates{}).For(id, roles.Options{}).Rules))
			}
			src.Put(clusterRoleOf(roles.NodesClusterRole, roles.Nodes().Rules))
		}
		return clusters.Conn{Spec: clusters.Spec{ID: "prod", Name: fp, Mode: kinds[k].mode}, Store: live.New(src, live.Options{Cluster: "prod"}), Cluster: src, Fingerprint: fp}, src
	}
	written := func(src *source) bool {
		return string(src.full["web/db"].Data["password"]) != plantedValue || src.full["web/made-here"] != nil || src.Object("namespaces", "", "made-here") != nil
	}
	for _, w := range writes {
		for from := range kinds {
			for to := range kinds {
				for after := range 7 {
					connA, a := connect(from, "a")
					connB, b := connect(to, "b")
					s := New(Options{Clusters: &changing{after: after, a: connA, b: connB}, Logger: quietLog(), Roles: RolesOptions{Enforce: "strict"}})
					req := httptest.NewRequest(w.method, "http://localhost"+w.path, strings.NewReader(w.body))
					req.Header.Set("Content-Type", "application/json")
					rec := httptest.NewRecorder()
					s.ServeHTTP(rec, req)
					what := fmt.Sprintf("%s %s, from a connection %s to one %s after %d looks: %d %s", w.method, w.path, kinds[from].name, kinds[to].name, after, rec.Code, strings.TrimSpace(rec.Body.String()))
					wroteA, wroteB := written(a), written(b)
					switch {
					case wroteA && !kinds[from].may || wroteB && !kinds[to].may:
						t.Errorf("wrote to a cluster that takes no change: %s", what)
					case wroteA && wroteB || (wroteA || wroteB) != (rec.Code < 300):
						t.Errorf("wrote to A %v, to B %v: %s", wroteA, wroteB, what)
					case rec.Code >= 300 && rec.Code != http.StatusConflict:
						t.Errorf("not a refusal: %s", what)
					case rec.Code == http.StatusConflict && kinds[from].may && kinds[to].may:
						t.Errorf("refused: %s", what)
					}
				}
			}
		}
	}
}
