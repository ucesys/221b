package api

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/roles"
)

// A Viewer and a SuperViewer change nothing, nor does someone with no role,
// whatever a route's own rules
// say (the owner's rule, December 23, 2026): every request that may change
// something is refused to them here, before its handler, but for the few of
// readOnlyMay. A new route is refused to them until it is added there.

// readOnlyMay are the endpoints that are not a GET and that a person whose
// roles only read may use, each with its own checks after this one.
var readOnlyMay = []string{
	// Signing in and out, and their own password.
	"POST /setup",
	"POST /signin",
	"POST /signin/password",
	"POST /signin/start",
	"POST /signout",

	// Asking Sherlock, who acts with their rights and no others.
	"POST /api/v1/sherlock/ask",
	"POST /api/v1/sherlock/new",
	"POST /api/v1/sherlock/stop",
	"POST /api/v1/sherlock/ui/{id}",
	"POST /api/v1/aiops/cases/{id}/sherlock/ask",
	"POST /api/v1/aiops/cases/{id}/sherlock/stop",
	"POST /api/v1/aiops/cases/{id}/sherlock/ui/{uid}",
	"POST /api/v1/aiops/proposals/{id}/sherlock/ask",
	"POST /api/v1/aiops/proposals/{id}/sherlock/stop",
	"POST /api/v1/aiops/proposals/{id}/sherlock/ui/{uid}",

	// Watson's commands that read. One that changes something is refused
	// by Watson's own rules (Who.ViewOnly), whoever would approve it.
	"POST /api/v1/watson/commands",
	"POST /api/v1/watson/commands/{id}/discard",
	"POST /api/v1/watson/commands/{id}/stop",
	"POST /api/v1/watson/clear",

	// Giving up what they hold: a session of theirs, opened before their
	// roles changed, and a standing approval.
	"POST /api/v1/sessions/{id}/end",
	"DELETE /api/v1/watson/approvals",

	// Reporting a problem, and following reports and known issues.
	"POST /api/issues/v1/match",
	"POST /api/issues/v1/reports",
	"POST /api/issues/v1/reports/{n}/confirm",
	"POST /api/issues/v1/reports/{n}/messages",
	"POST /api/issues/v1/reports/{n}/reopen",
	"PUT /api/issues/v1/reports/{n}/watch",
	"DELETE /api/issues/v1/reports/{n}/watch",
	"PUT /api/issues/v1/known/{id}/follow",
	"DELETE /api/issues/v1/known/{id}/follow",

	// What changes nothing: it reads, previews or checks what it is sent.
	"POST /api/v1/admin/backup/open",
	"POST /api/v1/admin/backup/s3/schedule",
	"POST /api/v1/admin/metrics/sources/{cluster}/test",
	"POST /api/v1/aiops/similar",
	"POST /api/v1/apps/inspect",
	"POST /api/v1/apps/refs",
	"POST /api/v1/automation/check",
	"POST /api/v1/automation/runs/weigh",
	"POST /api/v1/clusters/test",
	"POST /api/v1/clusters/{cluster}/test",
	"POST /api/v1/helm-repositories/versions",
	"POST /api/v1/jobs/schedule",
	"POST /api/v1/knowledge/evaluate",
}

// readOnlyNever is the GET endpoint that takes a person's input, a
// session's WebSocket: one opened before its owner's roles changed takes
// no more. (A tunnel's takes the CLI's token, and no session.)
var readOnlyNever = []string{
	"GET /api/v1/sessions/{id}/attach",
}

// ReadOnlyMay lists readOnlyMay, for the test that calls every other
// endpoint as a Viewer and as a SuperViewer.
func ReadOnlyMay() []string { return slices.Clone(readOnlyMay) }

// readOnlyRefusal is what a person whose roles only read is told.
const readOnlyRefusal = "Your role only reads: only an Admin or a SuperAdmin changes anything in the console or on a cluster."

// mayChange says whether a person's roles may change anything at all: an
// Admin's or a SuperAdmin's. What each may change is for each route.
func mayChange(sess auth.Session) bool {
	return sess.Admin || slices.Contains(sess.Roles, roles.Admin) || slices.Contains(sess.Roles, roles.SuperAdmin)
}

// onlyReads says whether a request is from someone whose roles only read.
// One with no session is not: its route asks for a sign-in, or takes none
// (the knowledge sources' webhook).
func (s *Server) onlyReads(r *http.Request) bool {
	if s.opts.Auth == nil {
		return false
	}
	sess, ok := auth.SessionFrom(r.Context())
	return ok && !mayChange(sess)
}

// refusesReadOnly answers a request that would change something and is
// from someone whose roles only read; false when it may go on.
func (s *Server) refusesReadOnly(w http.ResponseWriter, r *http.Request) bool {
	may := s.readOnlyMay
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		may = func(r *http.Request) bool { return !matchesAny(readOnlyNever, r) }
	}
	if may(r) || !s.onlyReads(r) {
		return false
	}
	jsonError(w, http.StatusForbidden, readOnlyRefusal)
	return true
}

func (s *Server) readOnlyMay(r *http.Request) bool { return matchesAny(readOnlyMay, r) }

// matchesAny matches a request with a list as the routes themselves are
// matched. An endpoint of any connection is the local cluster's.
func matchesAny(list []string, r *http.Request) bool {
	return slices.ContainsFunc(list, func(pattern string) bool {
		method, path, _ := strings.Cut(pattern, " ")
		if method != r.Method {
			return false
		}
		if matchesPath(path, r.URL.EscapedPath()) {
			return true
		}
		rest, ok := strings.CutPrefix(path, "/api/v1/")
		return ok && matchesPath("/api/v1/clusters/{cluster}/"+rest, r.URL.EscapedPath())
	})
}

// matchesPath says whether a path is a pattern's: the same segments, any
// one but an empty one where the pattern has {name}.
func matchesPath(pattern, path string) bool {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return false
	}
	for i, seg := range want {
		if strings.HasPrefix(seg, "{") && got[i] != "" {
			continue
		}
		// The routes are matched by what a segment says, however it is
		// written (ServeMux unescapes each): att%61ch is attach.
		if s, err := url.PathUnescape(got[i]); err != nil || seg != s {
			return false
		}
	}
	return true
}
