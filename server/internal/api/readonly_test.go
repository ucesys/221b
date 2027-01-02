package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/roles"
)

// An Admin and a SuperAdmin may change something; every other role, and no
// role, only reads.
func TestWhoOnlyReads(t *testing.T) {
	for _, c := range []struct {
		sess auth.Session
		may  bool
	}{
		{auth.Session{}, false},
		{auth.Session{Roles: []roles.ID{roles.Viewer}}, false},
		{auth.Session{Roles: []roles.ID{roles.SuperViewer}}, false},
		{auth.Session{Roles: []roles.ID{roles.SuperViewer, roles.Viewer, roles.Reporter}}, false},
		{auth.Session{Roles: []roles.ID{roles.SuperViewer, roles.Admin}}, true},
		{auth.Session{Roles: []roles.ID{roles.SuperAdmin}}, true},
		{auth.Session{Admin: true}, true},
	} {
		if got := mayChange(c.sess); got != c.may {
			t.Errorf("%+v may change something: %v", c.sess, got)
		}
	}
}

// The list is matched as routes are: the method and every segment, for the
// local cluster and any connection, and nothing beside it.
func TestWhatAReadOnlyRoleMaySend(t *testing.T) {
	for _, c := range []struct {
		method, path string
		may          bool
	}{
		{"POST", "/api/v1/watson/commands", true},
		{"POST", "/api/v1/clusters/dev/watson/commands", true},
		{"POST", "/api/v1/clusters/dev/watson/commands/abc/discard", true},
		{"POST", "/api/v1/watson/commands/abc/approve", false},
		{"POST", "/api/v1/clusters/dev/watson/commands/abc/approve", false},
		{"PUT", "/api/v1/watson/commands/abc", false},
		{"DELETE", "/api/v1/watson/commands", false},
		{"POST", "/api/v1/watson/commands/", false},
		{"POST", "/api/v1/watson/commands/a%2Fdiscard", false},
		{"POST", "/api/v1/sessions//end", false},
		{"POST", "/api/issues/v1/reports", true},
		{"PATCH", "/api/issues/v1/reports/7", false},
		{"PUT", "/api/issues/v1/settings", false},
		{"POST", "/api/v1/knowledge/requests", false},
	} {
		if got := matchesAny(readOnlyMay, httptest.NewRequest(c.method, "http://x"+c.path, nil)); got != c.may {
			t.Errorf("%s %s: %v", c.method, c.path, got)
		}
	}
	// However its path is written, as the routes read it.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/clusters/{cluster}/sessions/{id}/attach", func(http.ResponseWriter, *http.Request) {})
	for _, last := range []string{"attach", "att%61ch", "%61%74%74%61%63%68"} {
		r := httptest.NewRequest(http.MethodGet, "http://x/api/v1/clusters/dev/sessions/s1/"+last, nil)
		if _, route := mux.Handler(r); route == "" || !matchesAny(readOnlyNever, r) {
			t.Errorf("a session's WebSocket is open to a role that only reads, as %s (route %q)", last, route)
		}
	}
}
