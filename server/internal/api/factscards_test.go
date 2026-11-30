package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/sessions"
	tb "github.com/ucesys/221b/server/internal/toolbox"
	"github.com/ucesys/221b/server/internal/watson"
)

// factsExec keeps what was run on which node, and answers a fact, or
// fails for the nodes in down.
type factsExec struct {
	mu   sync.Mutex
	ran  []string
	down []string
}

func (f *factsExec) Exec(_ context.Context, _, node, keyID, command string, asNobody bool, stdin io.Reader, out io.Writer) (int, error) {
	script, _ := io.ReadAll(stdin)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ran = append(f.ran, fmt.Sprintf("%s %s %v %v by %s", node, command, asNobody, string(script) == automation.FactsScript, keyID))
	if slices.Contains(f.down, node) {
		return -1, errors.New("connection timed out")
	}
	_, _ = io.WriteString(out, "os.family=debian\n")
	return 0, nil
}

func (f *factsExec) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.ran)
	slices.Sort(out)
	return out
}

// pairedSSH says which nodes are paired.
type pairedSSH struct {
	mu   sync.Mutex
	list []nodessh.Pairing
}

func (*pairedSSH) Principal() string   { return "221b-superadmins" }
func (*pairedSSH) Fingerprint() string { return "SHA256:ca" }
func (p *pairedSSH) List(context.Context, string) ([]nodessh.Pairing, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.list), nil
}
func (p *pairedSSH) pair(nodes ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.list = nil
	for _, n := range nodes {
		p.list = append(p.list, nodessh.Pairing{Cluster: clusters.LocalID, Node: n, LoginUser: "root", Port: 22, PairedAt: time.Now(), CAFinger: "SHA256:ca"})
	}
}

func factsSetup(t *testing.T, env string) (*cardEnv, *factsExec, *pairedSSH) {
	t.Helper()
	exec, ssh := &factsExec{}, &pairedSSH{}
	ssh.pair("n1", "n2")
	e := cardSetup(t, env, nil, func(o *Options) {
		cfg := tb.Default()
		cfg.SSH.Enabled = true
		st := automation.NewStore(&kv.Memory{}, nil)
		o.Automation, o.AutomationStore = automation.NewEngine(automation.Options{Store: st, Exec: exec}), st
		o.Sessions = sessions.New(sessions.Options{Config: cfg, Audit: o.Audit, Logger: slog.New(slog.DiscardHandler)})
		o.SSH = ssh
	})
	return e, exec, ssh
}

// owner-45: Refresh of node facts is a card for the nodes it lists, which
// runs the one fixed script as nobody, named after who approves it, and
// nothing else. A SuperAdmin asks for it and approves it.
func TestReadingFactsIsACard(t *testing.T) {
	e, exec, ssh := factsSetup(t, clusters.EnvProduction)
	viewer, ops2 := signIn(t, e.srv, "viewer@corp.example"), signIn(t, e.srv, "ops2@corp.example")
	if r, _ := send(t, viewer, http.MethodPost, e.url+"/automation/facts", `{}`); r.StatusCode != http.StatusForbidden {
		t.Errorf("a Viewer asked: %d", r.StatusCode)
	}
	it := e.ask(t, e.ops, http.MethodPost, "/automation/facts", `{"nodes":["n1"]}`)
	if it.Status != watson.StatusPending || it.Action.Kind != watson.KindFactsCollect || it.Action.Needs != watson.NeedsSuperAdmin || it.Action.Holds || it.Command != "read the facts of n1" {
		t.Fatalf("the card: %+v %+v", it, it.Action)
	}
	if !slices.Equal(it.Plan.Targets, []string{"node/n1"}) || it.Plan.Object != automation.FactsScript || !strings.Contains(it.Plan.Impact[0], "as nobody") {
		t.Errorf("the plan: %+v", it.Plan)
	}
	if len(exec.all()) != 0 {
		t.Fatalf("it ran before its approval: %v", exec.all())
	}
	if done := e.approve(t, e.ops, it.ID); done.Status != watson.StatusDone || !strings.Contains(lines(done), "n1: 1 fact read") {
		t.Fatalf("approved: %+v", done)
	}
	if got := exec.all(); len(got) != 1 || !strings.HasPrefix(got[0], "n1 sh -s true true by ops") {
		t.Fatalf("ran %v", got)
	}
	if _, b := send(t, e.ops, http.MethodGet, e.url+"/automation/facts", ""); !strings.Contains(b, `"os.family":"debian"`) {
		t.Errorf("the facts kept: %s", b)
	}
	e.recorded(t, "the reading", func(ev audit.Event) bool {
		return ev.Action == audit.ActionAutomationRun && ev.Target == "facts" && ev.Outcome == audit.OutcomeOK && ev.Who.Email == "ops@corp.example" && strings.Contains(ev.Detail, "nodes=n1") && strings.Contains(ev.Detail, `requested_by="Ops"`)
	})

	// With a second person, who is another SuperAdmin, and with a node down.
	e.secondPerson(t, "")
	exec.mu.Lock()
	exec.ran, exec.down = nil, []string{"n2"}
	exec.mu.Unlock()
	it = e.ask(t, e.ops, http.MethodPost, "/automation/facts", `{}`)
	if it.CanAct || !strings.Contains(it.Waiting, "another SuperAdmin") || !slices.Equal(it.Plan.Targets, []string{"node/n1", "node/n2"}) {
		t.Fatalf("for a second person: %+v", it)
	}
	if _, sees := e.get(t, viewer, it.ID); sees {
		t.Error("a Viewer sees the card")
	}
	if r, _ := send(t, viewer, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", ""); r.StatusCode != http.StatusNotFound {
		t.Errorf("a Viewer approved: %d", r.StatusCode)
	}
	if done := e.approve(t, ops2, it.ID); done.Status != watson.StatusDone || !strings.Contains(lines(done), "n2: connection timed out") {
		t.Fatalf("by the second person: %s %s", done.Status, lines(done))
	}
	if got := exec.all(); len(got) != 2 || !strings.Contains(got[0], "by ops2") {
		t.Fatalf("ran %v", got)
	}
	e.recorded(t, "the node that did not answer", func(ev audit.Event) bool {
		return ev.Target == "facts" && ev.Who.Email == "ops2@corp.example" && strings.Contains(ev.Detail, "failed=n2")
	})

	// A node unpaired, or paired again, lapses it; with none there is no card.
	for name, change := range map[string]func(){"unpaired": func() { ssh.pair("n2") }, "paired again": func() { ssh.pair("n1", "n2") }} {
		ssh.pair("n1", "n2")
		it = e.ask(t, e.ops, http.MethodPost, "/automation/facts", `{"nodes":["n1"]}`)
		change()
		if got := e.until(t, e.ops, it.ID, ended); got.Status != watson.StatusLapsed {
			t.Errorf("%s: %s %q", name, got.Status, got.Reason)
		}
	}
	ssh.pair("n2")
	if r, b := send(t, e.ops, http.MethodPost, e.url+"/automation/facts", `{"nodes":["n1"]}`); r.StatusCode != http.StatusBadRequest {
		t.Errorf("no paired node: %d %s", r.StatusCode, b)
	}
	exec.mu.Lock()
	exec.ran, exec.down = nil, []string{"n2"}
	exec.mu.Unlock()
	it = e.ask(t, e.ops, http.MethodPost, "/automation/facts", `{}`)
	if done := e.approve(t, ops2, it.ID); done.Status != watson.StatusFailed || !strings.Contains(lines(done), "no node answered") {
		t.Errorf("none answered: %s %s", done.Status, lines(done))
	}
}

// A standing approval approves a SuperAdmin's facts card, and no one's who
// may not: the rules are the card's.
func TestAStandingApprovalReadsFacts(t *testing.T) {
	e, exec, _ := factsSetup(t, clusters.EnvOther)
	e.secondPerson(t, `,"approveAllMinutes":30`)
	if r, b := send(t, e.ops, http.MethodPost, e.url+"/watson/approvals", `{"minutes":10}`); r.StatusCode != http.StatusOK {
		t.Fatalf("approve all: %d %s", r.StatusCode, b)
	}
	it := e.ask(t, e.ops, http.MethodPost, "/automation/facts", `{"nodes":["n2"]}`)
	if got := e.until(t, e.ops, it.ID, ended); got.Status != watson.StatusDone || got.Approver != "Ops" {
		t.Fatalf("%s by %q", got.Status, got.Approver)
	}
	if got := exec.all(); len(got) != 1 {
		t.Fatalf("ran %v", got)
	}
}
