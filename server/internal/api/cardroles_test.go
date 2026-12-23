package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/watson"
)

// roleAuth is a sign-in whose sessions are the ones it is given.
type roleAuth struct{ sessions map[string]auth.Session }

func (a roleAuth) Gate(_ http.ResponseWriter, r *http.Request) *http.Request {
	return r.WithContext(auth.WithSession(r.Context(), a.sessions[r.Header.Get("X-Test-Role")]))
}
func (roleAuth) Routes() []auth.Route                       { return nil }
func (roleAuth) Reread(s auth.Session) (auth.Session, bool) { return s, true }
func (a roleAuth) Current(s auth.Session) (auth.Session, bool) {
	now, ok := a.sessions[s.ID]
	return now, ok
}

// owner-45: through the API, each role asks for and approves what it may,
// and nothing else; each endpoint makes a card or refuses, and none makes
// the change.
func TestEachRoleAsksForAndApprovesWhatItMay(t *testing.T) {
	e := hostsSetup(t, "ops@corp.example", clusters.EnvProduction)
	e.trusted(t, "backup-1")
	seedSecret(e.src)
	if err := nodessh.NewPairings(e.kv).Set(context.Background(), nodessh.Pairing{Cluster: clusters.LocalID, Node: "n1", LoginUser: "root", Port: 22, HostKeys: []string{hostKeyLine(t)}, PairedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	e.secondPerson(t, "")
	a := roleAuth{sessions: map[string]auth.Session{}}
	for _, id := range roles.All {
		for _, n := range []string{"1", "2"} {
			name := string(id) + n
			a.sessions[name] = auth.Session{ID: name, Method: "local", User: auth.User{Subject: name, Username: name, Name: name, Email: name + "@corp.example"}, Roles: []roles.ID{id}, Admin: id == roles.SuperAdmin}
		}
	}
	opts := *e.opts
	opts.Auth = a
	s := New(opts)
	do := func(who, method, path, body string) (int, string) {
		req := httptest.NewRequest(method, "http://localhost/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("X-Test-Role", who)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	// A Viewer and a SuperViewer change nothing, whatever Kubernetes would
	// let them do (it refuses nobody here).
	admins := map[roles.ID]bool{roles.Admin: true, roles.SuperAdmin: true}
	supers := map[roles.ID]bool{roles.SuperAdmin: true}
	if len(roles.All) != 4 {
		t.Fatalf("the roles are %v", roles.All)
	}
	n := 0
	for _, c := range []struct {
		method, path, body string
		may                map[roles.ID]bool
	}{
		{http.MethodPost, "/namespaces", `{"name":"made-%d"}`, admins},
		{http.MethodPost, "/secrets/web", `{"name":"made-%d","set":{"a":"` + sentOne + `"}}`, admins},
		{http.MethodPut, "/secrets/web/db", `{"set":{"key-%d":"` + sentOne + `"}}`, admins},
		{http.MethodPut, "/secrets/web/db", `{"remove":["blob"]}`, admins},
		{http.MethodPost, "/hosts/pair", `{"hosts":["backup-1"],` + credential + `}`, supers},
		{http.MethodPost, "/hosts/backup-1/pair", `{` + credential + `}`, supers},
		{http.MethodPost, "/hosts/backup-1/check", `{}`, supers},
	} {
		for _, asks := range roles.All {
			before := len(e.src.writes()) + len(e.spy.all())
			n++
			body := c.body
			if strings.Contains(body, "%d") {
				body = fmt.Sprintf(body, n)
			}
			what := fmt.Sprintf("%s %s %s as %s", c.method, c.path, body, asks)
			code, out := do(string(asks)+"1", c.method, c.path, body)
			if !c.may[asks] {
				if code != http.StatusForbidden {
					t.Errorf("%s: %d %s", what, code, out)
				}
				continue
			}
			if code != http.StatusAccepted {
				t.Errorf("%s: %d %s", what, code, out)
				continue
			}
			id := itemID(t, out)
			var it watsonItem
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				_, out = do(string(asks)+"1", http.MethodGet, "/watson/commands/"+id, "")
				if err := json.Unmarshal([]byte(out), &it); err == nil && it.Plan != nil && it.Plan.Ready || time.Now().After(deadline) {
					break
				}
			}
			if it.Status != watson.StatusPending {
				t.Errorf("%s: the card is %s %q", what, it.Status, it.Reason)
				continue
			}
			// Nobody approves their own, and who may not approve it is not
			// shown it.
			if code, out := do(string(asks)+"1", http.MethodPost, "/watson/commands/"+id+"/approve", ""); code != http.StatusForbidden {
				t.Errorf("%s, approved by who asked: %d %s", what, code, out)
			}
			for _, sees := range roles.All {
				code, _ := do(string(sees)+"2", http.MethodGet, "/watson/commands/"+id, "")
				if (code == http.StatusOK) != c.may[sees] {
					t.Errorf("%s, shown to %s: %d", what, sees, code)
				}
				if !c.may[sees] {
					// A role that only reads is refused whatever the card, an
					// Admin as if there were none.
					want := http.StatusForbidden
					if admins[sees] {
						want = http.StatusNotFound
					}
					if code, _ := do(string(sees)+"2", http.MethodPost, "/watson/commands/"+id+"/approve", ""); code != want {
						t.Errorf("%s, approved by %s: %d", what, sees, code)
					}
				}
			}
			if after := len(e.src.writes()) + len(e.spy.all()); after != before {
				t.Fatalf("%s was done with no approval: %v %v", what, e.src.writes(), e.spy.all())
			}
			do(string(asks)+"1", http.MethodPost, "/watson/commands/"+id+"/discard", "")
		}
	}

	// Each role that may approve one does, and it is done as them.
	for who := range admins {
		n++
		_, out := do("superAdmin1", http.MethodPost, "/namespaces", fmt.Sprintf(`{"name":"by-%d"}`, n))
		id := itemID(t, out)
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if code, _ := do(string(who)+"2", http.MethodPost, "/watson/commands/"+id+"/approve", ""); code == http.StatusOK {
				break
			}
		}
		want := fmt.Sprintf("%s2: namespace by-%d", who, n)
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if w := e.src.writes(); len(w) > 0 && strings.HasSuffix(w[len(w)-1], want) {
				break
			} else if time.Now().After(deadline) {
				t.Fatalf("%s: written %v", want, w)
			}
		}
	}
	if len(e.spy.all()) != 0 || e.watson.Held() != 0 {
		t.Errorf("contacted %v, %d held", e.spy.all(), e.watson.Held())
	}
}
