package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/sessions"
	"github.com/ucesys/221b/server/internal/watson"
)

// owner-46: an attempt that is refused or fails is in the audit log, once,
// with who, what, where and how it ended, and nothing of what was sent.
func TestAnAttemptThatEndsEarlyIsRecorded(t *testing.T) {
	e := hostsSetup(t, "ops@corp.example")
	e.trusted(t, "backup-1")
	seedSecret(e.src)
	viewer := signIn(t, e.srv, "viewer@corp.example")
	sent := `{"user":"admin","password":"` + sentOne + `","set":{"a":"` + sentOne + `"},"command":"` + sentOne + `"}`
	for _, c := range []struct {
		who                  *http.Client
		email                string
		method, path, body   string
		code                 int
		action, target, kind string
	}{
		// A role that does not allow it.
		{viewer, "viewer@", http.MethodPost, "/automation/runs", sent, 403, audit.ActionAutomationRun, "automation/runs", audit.OutcomeDenied},
		{viewer, "viewer@", http.MethodPost, "/automation/facts", sent, 403, audit.ActionAutomationRun, "automation/facts", audit.OutcomeDenied},
		{viewer, "viewer@", http.MethodPost, "/automation/scripts/x/versions/1/approve", sent, 403, audit.ActionAutomationApprove, "automation/scripts/x/versions/1/approve", audit.OutcomeDenied},
		{viewer, "viewer@", http.MethodPost, "/hosts/backup-1/pair", sent, 403, audit.ActionHostPair, "hosts/backup-1/pair", audit.OutcomeDenied},
		{viewer, "viewer@", http.MethodPost, "/hosts/pair", sent, 403, audit.ActionHostPair, "hosts/pair", audit.OutcomeDenied},
		{viewer, "viewer@", http.MethodPost, "/hosts/backup-1/scan", sent, 403, audit.ActionHostScan, "hosts/backup-1/scan", audit.OutcomeDenied},
		{viewer, "viewer@", http.MethodDelete, "/hosts/backup-1", "", 403, audit.ActionHostRemove, "hosts/backup-1", audit.OutcomeDenied},
		{viewer, "viewer@", http.MethodPut, "/secrets/web/db", sent, 403, ActionSecretUpdate, "secrets/web/db", audit.OutcomeDenied},
		{viewer, "viewer@", http.MethodPost, "/watson/sessions", `{"tool":"node-shell","node":"` + sentOne + `"}`, 403, sessions.ActionRequest, "watson/sessions", audit.OutcomeDenied},
		// Through a connection's own address, which is not the target.
		{viewer, "viewer@", http.MethodPost, "/clusters/local/hosts/backup-1/check", `{}`, 403, audit.ActionHostPair, "hosts/backup-1/check", audit.OutcomeDenied},
		// Not valid, or not there.
		{e.ops, "ops@", http.MethodPost, "/watson/commands/none/approve", "", 404, watson.ActionApprove, "watson/commands/none/approve", audit.OutcomeFailed},
		{e.ops, "ops@", http.MethodPost, "/watson/actions", `{"action":"` + sentOne + `"}`, 400, watson.ActionCommand, "watson/actions", audit.OutcomeFailed},
		{e.ops, "ops@", http.MethodPost, "/namespaces", `{"name":"` + sentOne + `!"}`, 400, ActionNamespaceCreate, "namespaces", audit.OutcomeFailed},
		{e.ops, "ops@", http.MethodPut, "/secrets/web/db", `{"set":{"a":["` + sentOne + `"]}}`, 400, ActionSecretUpdate, "secrets/web/db", audit.OutcomeFailed},
	} {
		before := auditEvents(t, e.audit.String())
		if r, b := send(t, c.who, c.method, e.url+c.path, c.body); r.StatusCode != c.code {
			t.Errorf("%s %s: %d %s, want %d", c.method, c.path, r.StatusCode, b, c.code)
		}
		after := auditEvents(t, e.audit.String())[len(before):]
		if len(after) != 1 {
			t.Errorf("%s %s: %d records: %+v", c.method, c.path, len(after), after)
			continue
		}
		if ev := after[0]; ev.Action != c.action || ev.Target != c.target || ev.Outcome != c.kind || ev.Cluster != clusters.LocalID || !strings.HasPrefix(ev.Who.Email, c.email) {
			t.Errorf("%s %s: %+v", c.method, c.path, ev)
		}
	}
	for _, out := range []string{e.audit.String(), e.log.String()} {
		if strings.Contains(out, sentOne) {
			t.Fatalf("what was sent is in a log: %s", out)
		}
	}

	// Watson's own refusal has its rule, and is there once.
	e.local(clusters.ModeRead, e.src)
	if r, _ := send(t, e.ops, http.MethodPost, e.url+"/namespaces", `{"name":"late"}`); r.StatusCode != http.StatusConflict {
		t.Errorf("read-only: %d", r.StatusCode)
	}
	n := 0
	for _, ev := range auditEvents(t, e.audit.String()) {
		if ev.Outcome != audit.OutcomeOK && strings.Contains(ev.Detail, "create namespace late") {
			n++
			if ev.Action != watson.ActionRefuse || !strings.Contains(ev.Detail, "read-only cluster") {
				t.Errorf("the refusal: %+v", ev)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d records of it", n)
	}
}
