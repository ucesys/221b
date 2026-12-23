package api

import (
	"context"
	"encoding/json"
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
	"github.com/ucesys/221b/server/internal/roles"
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

func factsSetup(t *testing.T, env string, mods ...func(*Options)) (*cardEnv, *factsExec, *pairedSSH) {
	t.Helper()
	exec, ssh := &factsExec{}, &pairedSSH{}
	ssh.pair("n1", "n2")
	e := cardSetup(t, env, nil, append([]func(*Options){func(o *Options) {
		cfg := tb.Default()
		cfg.SSH.Enabled = true
		st := automation.NewStore(&kv.Memory{}, nil)
		o.Automation, o.AutomationStore = automation.NewEngine(automation.Options{Store: st, Exec: exec}), st
		o.Sessions = sessions.New(sessions.Options{Config: cfg, Audit: o.Audit, Logger: slog.New(slog.DiscardHandler)})
		o.SSH = ssh
	}}, mods...)...)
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
	if r, _ := send(t, viewer, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", ""); r.StatusCode != http.StatusForbidden {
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

// owner-51, owner-50: on a read-only connection facts are read and a host
// is removed, each once its card is approved, and nothing else is taken:
// not another kind of card, pairing (a node's too) and trusting a host's
// key among them, nor a command. A connection made read-only while they
// wait is the same. rbac.enforce strict still refuses all of them.
func TestOnAReadOnlyConnectionFactsAreReadAndNoOtherCardIsTaken(t *testing.T) {
	key := hostKeyLine(t)
	setup := func(mods ...func(*Options)) (*cardEnv, *factsExec, string) {
		t.Helper()
		b := &kv.Memory{}
		h := nodessh.Host{Cluster: clusters.LocalID, Name: "box", Address: "10.0.0.9", Port: 22, LoginUser: "root", State: nodessh.HostPending, HostKey: key, Offered: key}
		h.Fingerprint = h.OfferedFingerprint()
		raw, _ := json.Marshal(map[string]nodessh.Host{clusters.LocalID + "/box": h})
		if _, err := b.SaveKey(context.Background(), nodessh.HostsKey, raw, ""); err != nil {
			t.Fatal(err)
		}
		e, exec, _ := factsSetup(t, clusters.EnvOther, append([]func(*Options){func(o *Options) {
			o.Hosts = nodessh.New(nodessh.Options{CA: nodessh.NewCA(nil), Pairings: nodessh.NewPairings(b), Hosts: nodessh.NewHosts(b)})
		}}, mods...)...)
		return e, exec, h.Fingerprint
	}
	type asked struct{ method, path, body string }
	others := func(fp string) []asked {
		return []asked{
			{http.MethodPost, "/namespaces", `{"name":"made-here"}`},
			{http.MethodPost, "/secrets/default", `{"name":"made-here","set":{"a":"1"}}`},
			{http.MethodPost, "/hosts/box/trust", `{"fingerprint":"` + fp + `"}`},
			{http.MethodPost, "/hosts/pair", `{"hosts":["box"],"setup":true}`},
			{http.MethodPost, "/hosts/pair", `{"hosts":["box"],"keys":{"box":"` + fp + `"},` + credential + `}`},
			{http.MethodPost, "/hosts/box/pair", `{` + credential + `}`},
			{http.MethodPost, "/hosts/box/check", ""},
		}
	}
	facts := asked{http.MethodPost, "/automation/facts", `{"nodes":["n1"]}`}
	remove := asked{http.MethodDelete, "/hosts/box", ""}

	e, exec, fp := setup()
	e.local(clusters.ModeRead, e.src)
	for _, o := range others(fp) {
		if r, b := send(t, e.ops, o.method, e.url+o.path, o.body); r.StatusCode != http.StatusConflict || !strings.Contains(b, "read-only") {
			t.Errorf("%s %s %.40s: %d %s", o.method, o.path, o.body, r.StatusCode, b)
		}
	}
	if r, b := send(t, e.ops, http.MethodPost, e.url+"/watson/commands", `{"command":"kubectl delete pod -n default db-0"}`); r.StatusCode >= 500 || !strings.Contains(b, "read-only") {
		t.Errorf("a command: %d %s", r.StatusCode, b)
	}
	if r, b := send(t, e.ops, http.MethodPost, e.url+"/watson/sessions", `{"tool":"ssh-pair","node":"n1","loginUser":"root"}`); !strings.Contains(b, `"status":"refused"`) || !strings.Contains(b, `"rule":"read-only cluster"`) {
		t.Errorf("pairing a node: %d %s", r.StatusCode, b)
	}
	if r, _ := send(t, signIn(t, e.srv, "viewer@corp.example"), facts.method, e.url+facts.path, facts.body); r.StatusCode != http.StatusForbidden {
		t.Errorf("a Viewer asked for facts: %d", r.StatusCode)
	}
	it := e.ask(t, e.ops, facts.method, facts.path, facts.body)
	if it.Status != watson.StatusPending || len(exec.all()) != 0 {
		t.Fatalf("facts: %s %q, ran %v", it.Status, it.Reason, exec.all())
	}
	if done := e.approve(t, e.ops, it.ID); done.Status != watson.StatusDone || len(exec.all()) != 1 {
		t.Fatalf("facts approved: %s %q, ran %v", done.Status, done.Reason, exec.all())
	}
	if done := e.approve(t, e.ops, e.ask(t, e.ops, remove.method, remove.path, "").ID); done.Status != watson.StatusDone {
		t.Fatalf("the host removed: %s %q", done.Status, done.Reason)
	}

	// Made read-only between the asking and the approval.
	for _, o := range append(others(fp), facts, remove) {
		e, exec, _ := setup()
		taken := o == facts || o == remove
		it := e.ask(t, e.ops, o.method, o.path, o.body)
		e.local(clusters.ModeRead, e.src)
		send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", "")
		if taken {
			e.until(t, e.ops, it.ID, ended)
		}
		got, _ := e.get(t, e.ops, it.ID)
		if (got.Status == watson.StatusDone) != taken || len(e.src.writes()) != 0 || len(exec.all()) > 0 != (o == facts) {
			t.Errorf("%s %s, read-only since: %s %q, ran %v", o.method, o.path, got.Status, got.Reason, exec.all())
		}
	}

	// Strict, with a role that allows more than the shipped one, on a
	// connection that takes changes and on a read-only one.
	for _, mode := range []string{clusters.ModeWrite, clusters.ModeRead} {
		e, exec, fp := setup(func(o *Options) { o.Roles.Enforce = "strict" })
		for _, id := range roles.All {
			rules := (roles.Templates{}).For(id, roles.Options{}).Rules
			if id == roles.Admin {
				rules = append(rules, roles.Rule{APIGroups: []string{""}, Resources: []string{"nodes"}, Verbs: []string{"delete"}})
			}
			e.src.Put(clusterRoleOf(id.ClusterRole(), rules))
		}
		e.src.Put(clusterRoleOf(roles.NodesClusterRole, roles.Nodes().Rules))
		e.local(mode, e.src)
		for _, o := range append(others(fp), facts, remove) {
			if r, b := send(t, e.ops, o.method, e.url+o.path, o.body); r.StatusCode != http.StatusConflict || !strings.Contains(b, "rbac.enforce is strict") {
				t.Errorf("strict, %s: %s %s: %d %s", mode, o.method, o.path, r.StatusCode, b)
			}
		}
		if len(exec.all()) != 0 {
			t.Errorf("strict, %s: ran %v", mode, exec.all())
		}
	}
}
