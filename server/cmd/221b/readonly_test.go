package main

import (
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// readOnlyOwn are the endpoints open to a role that only reads although
// they are neither a read nor the sign-in, each with why. One more in
// api's list needs its reason here.
var readOnlyOwn = map[string]string{
	"POST /api/v1/sherlock/ask":                           "asks Sherlock, who acts with their rights",
	"POST /api/v1/sherlock/new":                           "their own conversation",
	"POST /api/v1/sherlock/stop":                          "their own conversation",
	"POST /api/v1/sherlock/ui/{id}":                       "their own window's answer",
	"POST /api/v1/aiops/cases/{id}/sherlock/ask":          "asks Sherlock about a case they see",
	"POST /api/v1/aiops/cases/{id}/sherlock/stop":         "their own question",
	"POST /api/v1/aiops/cases/{id}/sherlock/ui/{uid}":     "their own window's answer",
	"POST /api/v1/aiops/proposals/{id}/sherlock/ask":      "asks Sherlock about a proposal they see",
	"POST /api/v1/aiops/proposals/{id}/sherlock/stop":     "their own question",
	"POST /api/v1/aiops/proposals/{id}/sherlock/ui/{uid}": "their own window's answer",
	"POST /api/v1/watson/commands":                        "commands that read; Watson refuses one that changes",
	"POST /api/v1/watson/commands/{id}/discard":           "their own command",
	"POST /api/v1/watson/commands/{id}/stop":              "their own command",
	"POST /api/v1/watson/clear":                           "their own list",
	"POST /api/v1/sessions/{id}/end":                      "gives up a session",
	"DELETE /api/v1/watson/approvals":                     "gives up a standing approval",
	"POST /api/issues/v1/reports":                         "reports a problem",
	"POST /api/issues/v1/reports/{n}/confirm":             "their own report",
	"POST /api/issues/v1/reports/{n}/messages":            "their own report",
	"POST /api/issues/v1/reports/{n}/reopen":              "their own report",
	"PUT /api/issues/v1/reports/{n}/watch":                "follows a report",
	"DELETE /api/issues/v1/reports/{n}/watch":             "follows a report",
	"PUT /api/issues/v1/known/{id}/follow":                "follows a known issue",
	"DELETE /api/issues/v1/known/{id}/follow":             "follows a known issue",
}

// tokened are the endpoints that take a token of their own and no
// person's session.
var tokened = []string{"POST /api/v1/knowledge/hook/{target}", "GET /api/v1/sessions/{id}/tunnel"}

// A role that only reads changes nothing, period (December 23, 2026):
// every endpoint of a whole console that may change something refuses a
// SuperViewer and someone with no role that changes anything, but for the
// few that read, sign in or are their own. A new endpoint is refused to
// them without a word here.
func TestARoleThatOnlyReadsChangesNothing(t *testing.T) {
	cfg := dbtest.Config(t)
	dir := t.TempDir()
	toolbox := filepath.Join(dir, "toolbox.json")
	if err := os.WriteFile(toolbox, []byte(`{"enabled":true,"ssh":{"enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The tests' account, and two beside it with the same password.
	b, err := os.ReadFile(localUsers(t))
	if err != nil {
		t.Fatal(err)
	}
	one := strings.TrimSuffix(strings.TrimPrefix(string(b), "["), "]")
	readers := []string{"sue@corp.example", "vera@corp.example"}
	users := "[" + one + "," + strings.NewReplacer(adminLogin, readers[0], "superAdmin", "superViewer").Replace(one) + "," +
		strings.NewReplacer(adminLogin, readers[1], `"roles":["superAdmin"],`, "").Replace(one) + "]"
	file := filepath.Join(dir, "users.json")
	if err := os.WriteFile(file, []byte(users), 0o600); err != nil {
		t.Fatal(err)
	}
	con := newSimCluster(t).start(t, consoleOptions{database: &cfg, args: []string{"-toolbox-config", toolbox, "-local-users", file}})
	if con.url == "" {
		t.Fatalf("the console did not start:\n%s", con.logs.String())
	}

	list := listed(t, "endpoints.txt")
	may := api.ReadOnlyMay()
	for _, what := range may {
		switch kind := list[what]; {
		case kind == "":
			t.Errorf("%s is open to a role that only reads, and is no endpoint", what)
		case kind != "reads" && kind != "signin" && readOnlyOwn[what] == "":
			t.Errorf("%s (%s) is open to a role that only reads: say why in readOnlyOwn", what, kind)
		}
	}
	for what := range readOnlyOwn {
		if !slices.Contains(may, what) {
			t.Errorf("%s is in readOnlyOwn, and refused", what)
		}
	}

	param := regexp.MustCompile(`\{[^}]+\}`)
	for _, who := range readers {
		jar, _ := cookiejar.New(nil)
		browser := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		if con.signInAs(browser, who) == "" {
			t.Fatalf("%s is not signed in", who)
		}
		refused := 0
		for what := range list {
			if slices.Contains(tokened, what) {
				continue
			}
			method, path, _ := strings.Cut(what, " ")
			own := path
			path = param.ReplaceAllString(path, "1")
			paths := []string{path}
			if rest, ok := strings.CutPrefix(path, "/api/v1/"); ok && !strings.HasPrefix(own, "/api/v1/clusters") {
				// The same of a connection, where there is one: 404 where
				// there is not.
				paths = append(paths, "/api/v1/clusters/local/"+rest)
			}
			open := slices.Contains(may, what)
			for i, p := range paths {
				if open && (list[what] == "signin" || strings.HasSuffix(what, "/sherlock/ask")) {
					// Not sent: a sign-out would end this one.
					continue
				}
				code, body := con.do(browser, method, p, "{}")
				told := code == http.StatusForbidden && strings.Contains(body, "Your role only reads")
				switch {
				case open && told:
					t.Errorf("%s: %s %s is refused", who, method, p)
				case !open && !told && !(i == 1 && (code == http.StatusNotFound || code == http.StatusMethodNotAllowed)):
					t.Errorf("%s: %s %s: %d %.200s", who, method, p, code, body)
				case told:
					refused++
				}
			}
		}
		if refused < 200 {
			t.Errorf("%s: only %d refused", who, refused)
		}
		// Watson runs what reads and refuses what changes, by the rule and
		// not by the cluster's.
		code, body := con.do(browser, http.MethodPost, "/api/v1/watson/commands", `{"command":"kubectl delete pod web-1 -n default"}`)
		if !strings.Contains(body, `"status":"refused"`) {
			t.Errorf("%s: a change through Watson: %d %s", who, code, body)
		}
	}
}
