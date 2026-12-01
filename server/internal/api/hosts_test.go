package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/sessions"
	tb "github.com/ucesys/221b/server/internal/toolbox"
	"github.com/ucesys/221b/server/internal/watson"
)

const (
	apiBootPassword = "Bootstrap-Pw-4711-hosts"
	apiSudoPassword = "Sudo-Pw-0815-hosts"
)

// pairSpy is the console's SSH service, but for what contacts a host: it
// keeps each call, and answers it as fail says, or as paired.
type pairSpy struct {
	*nodessh.Service
	mu    sync.Mutex
	calls []string
	// got is the last credential's values as they came, and held the
	// credential itself, to see it cleared.
	got  []string
	held *nodessh.Credential
	fail func(ctx context.Context, name string, cred *nodessh.Credential) error
}

func (p *pairSpy) called(what string, cred *nodessh.Credential) func(context.Context, string, *nodessh.Credential) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, what)
	if cred != nil {
		p.got, p.held = []string{cred.User, string([]byte(cred.Password)), string([]byte(cred.SudoPassword)), string([]byte(cred.PrivateKey))}, cred
	}
	return p.fail
}

func (p *pairSpy) all() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

func (p *pairSpy) failing(f func(ctx context.Context, name string, cred *nodessh.Credential) error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fail, p.calls = f, nil
}

func (p *pairSpy) PairHost(ctx context.Context, _ string, t nodessh.Target, cred *nodessh.Credential, by string) (nodessh.Host, []string, error) {
	if fail := p.called(fmt.Sprintf("pair %s %s:%d %s %s by %s", t.Name, t.Address, t.Port, t.LoginUser, t.Fingerprint, by), cred); fail != nil {
		if err := fail(ctx, t.Name, cred); err != nil {
			return nodessh.Host{}, []string{"read ••••••"}, err
		}
	}
	return nodessh.Host{Name: t.Name, LoginUser: t.LoginUser, State: nodessh.HostPaired}, []string{"paired"}, nil
}

func (p *pairSpy) CheckHost(ctx context.Context, _ string, t nodessh.Target, by string) (nodessh.Host, error) {
	if fail := p.called(fmt.Sprintf("check %s %s:%d by %s", t.Name, t.Address, t.Port, by), nil); fail != nil {
		if err := fail(ctx, t.Name, nil); err != nil {
			return nodessh.Host{}, err
		}
	}
	return nodessh.Host{Name: t.Name + "-own-name", LoginUser: t.LoginUser, State: nodessh.HostPaired}, nil
}

type hostsEnv struct {
	*cardEnv
	c   *http.Client
	spy *pairSpy
	kv  *kv.Memory
}

func hostsSetup(t *testing.T, who string, env ...string) hostsEnv {
	t.Helper()
	cfg := tb.Default()
	cfg.SSH.Enabled = true
	b := &kv.Memory{}
	svc := nodessh.New(nodessh.Options{CA: nodessh.NewCA(nil), Pairings: nodessh.NewPairings(b), Hosts: nodessh.NewHosts(b), IsNode: func(_, name string) bool { return name == "n1" || name == "n2" }})
	spy := &pairSpy{Service: svc}
	st := automation.NewStore(&kv.Memory{}, nil)
	in := clusters.EnvOther
	if len(env) > 0 {
		in = env[0]
	}
	e := cardSetup(t, in, nil, func(o *Options) {
		o.Automation, o.AutomationStore = automation.NewEngine(automation.Options{Store: st, Exec: noExec{}}), st
		o.Sessions = sessions.New(sessions.Options{Config: cfg, Audit: o.Audit, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
		o.SSH, o.Hosts = svc, spy
		// The hosts' storage, for a backup.
		o.KV = b
	})
	c := e.ops
	if who != "ops@corp.example" {
		c = signIn(t, e.srv, who)
	}
	return hostsEnv{cardEnv: e, c: c, spy: spy, kv: b}
}

// trusted keeps hosts whose key is pinned, as ones whose trust was
// approved.
func (e hostsEnv) trusted(t *testing.T, names ...string) string {
	t.Helper()
	key := hostKeyLine(t)
	fp := ""
	for i, name := range names {
		h, err := e.spy.RestoreHost(context.Background(), nodessh.Host{Cluster: clusters.LocalID, Name: name, Address: fmt.Sprintf("10.0.0.%d", 9+i), Port: 22, LoginUser: "root", HostKey: key})
		if err != nil {
			t.Fatal(err)
		}
		fp = h.Fingerprint
		e.edit(t, name, func(h *nodessh.Host) { h.Mismatch = "" })
	}
	return fp
}

// edit changes a host where it is kept.
func (e hostsEnv) edit(t *testing.T, name string, change func(*nodessh.Host)) {
	t.Helper()
	ctx := context.Background()
	b, version, err := e.kv.LoadKey(ctx, nodessh.HostsKey)
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]nodessh.Host{}
	if err := json.Unmarshal(b, &all); err != nil {
		t.Fatal(err)
	}
	h := all[clusters.LocalID+"/"+name]
	change(&h)
	all[clusters.LocalID+"/"+name] = h
	b, _ = json.Marshal(all)
	if _, err := e.kv.SaveKey(ctx, nodessh.HostsKey, b, version); err != nil {
		t.Fatal(err)
	}
}

// host is a host as it is kept, and whether it is.
func (e hostsEnv) host(t *testing.T, name string) (nodessh.Host, bool) {
	t.Helper()
	list, err := e.spy.Hosts(context.Background(), clusters.LocalID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(h nodessh.Host) bool { return h.Name == name })
	if i < 0 {
		return nodessh.Host{}, false
	}
	return list[i], true
}

// keyHost is a machine that shows an SSH host key, and lets nobody in: it
// counts who tries to sign in.
type keyHost struct {
	port  int
	mu    sync.Mutex
	key   ssh.Signer
	shown int
	tried int
}

func newKeyHost(t *testing.T) *keyHost {
	t.Helper()
	h := &keyHost{}
	h.change(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	h.port = ln.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go h.serve(c)
		}
	}()
	return h
}

func (h *keyHost) serve(c net.Conn) {
	defer c.Close()
	cfg := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.tried++
		return nil, errors.New("no")
	}}
	h.mu.Lock()
	h.shown++
	cfg.AddHostKey(h.key)
	h.mu.Unlock()
	_, _, _, _ = ssh.NewServerConn(c, cfg)
}

// change gives it a new key, and returns its fingerprint.
func (h *keyHost) change(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.key = k
	return ssh.FingerprintSHA256(k.PublicKey())
}

// contacts are how often it was connected to, and signed in to.
func (h *keyHost) contacts() (shown, tried int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.shown, h.tried
}

// add adds it under a name, and reads its key.
func (h *keyHost) add(t *testing.T, e hostsEnv, name string) (fingerprint string) {
	t.Helper()
	if code, body := e.do(t, http.MethodPost, "/api/v1/hosts", fmt.Sprintf(`{"name":%q,"address":"127.0.0.1","port":%d}`, name, h.port)); code != http.StatusCreated {
		t.Fatalf("adding %s: %d %s", name, code, body)
	}
	return h.scan(t, e, name)
}

func (h *keyHost) scan(t *testing.T, e hostsEnv, name string) string {
	t.Helper()
	code, body := e.do(t, http.MethodPost, "/api/v1/hosts/"+name+"/scan", "{}")
	var offer nodessh.KeyOffer
	if code != http.StatusOK || json.Unmarshal([]byte(body), &offer) != nil || offer.Fingerprint == "" {
		t.Fatalf("reading the key of %s: %d %s", name, code, body)
	}
	return offer.Fingerprint
}

func (e hostsEnv) do(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	r, b := send(t, e.c, method, e.srv.URL+path, body)
	return r.StatusCode, b
}

// Hosts are a SuperAdmin's, like Automation.
func TestHostsAreASuperAdminsAlone(t *testing.T) {
	e := hostsSetup(t, "viewer@corp.example")
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/v1/hosts", ""},
		{"POST", "/api/v1/hosts", `{"name":"backup-1","address":"10.0.0.9"}`},
		{"POST", "/api/v1/hosts/backup-1/scan", "{}"},
		{"POST", "/api/v1/hosts/backup-1/trust", `{"fingerprint":"SHA256:x"}`},
		{"POST", "/api/v1/hosts/backup-1/pair", `{"user":"admin","password":"` + apiBootPassword + `"}`},
		{"POST", "/api/v1/hosts/pair", `{"hosts":["backup-1"],"user":"admin","password":"` + apiBootPassword + `"}`},
		{"POST", "/api/v1/hosts/backup-1/check", "{}"},
		{"GET", "/api/v1/hosts/backup-1/setup", ""},
		{"GET", "/api/v1/hosts/backup-1/cleanup", ""},
		{"DELETE", "/api/v1/hosts/backup-1", ""},
	} {
		if code, _ := e.do(t, c.method, c.path, c.body); code != http.StatusForbidden {
			t.Errorf("%s %s answered %d for someone who is not a SuperAdmin", c.method, c.path, code)
		}
	}
	if len(e.spy.all()) != 0 || e.watson.Held() != 0 {
		t.Fatal("a credential went further")
	}
}

// A host is added under a name no node has, listed without its key, and is
// a node of every fleet's list for Automation, not runnable until paired.
func TestAHostIsAddedAndAutomationSeesIt(t *testing.T) {
	e := hostsSetup(t, "ops@corp.example")
	if code, body := e.do(t, "POST", "/api/v1/hosts", `{"name":"n1","address":"10.0.0.9"}`); code != http.StatusConflict || !strings.Contains(body, "Kubernetes node") {
		t.Fatalf("a node's name: %d %s", code, body)
	}
	// A host has no labels (owner-17): labels are refused, an empty map
	// (pages before 0.14.0 send one) is let through.
	code, body := e.do(t, "POST", "/api/v1/hosts", `{"name":"backup-1","address":"10.0.0.9","labels":{"role":"backup"}}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "Hosts have no labels") {
		t.Fatalf("labels: %d %s", code, body)
	}
	code, body = e.do(t, "POST", "/api/v1/hosts", `{"name":"backup-1","address":"10.0.0.9","labels":{}}`)
	if code != http.StatusCreated || strings.Contains(body, `"labels"`) || !strings.Contains(body, `"state":"pending"`) || !strings.Contains(body, `"loginUser":"root"`) {
		t.Fatalf("added: %d %s", code, body)
	}
	code, body = e.do(t, "GET", "/api/v1/hosts", "")
	if code != 200 || !strings.Contains(body, `"name":"backup-1"`) || !strings.Contains(body, `"port":22`) {
		t.Fatalf("listed: %d %s", code, body)
	}
	code, body = e.do(t, "GET", "/api/v1/automation/fleets", "")
	var fl automationFleets
	if code != 200 || json.Unmarshal([]byte(body), &fl) != nil {
		t.Fatalf("fleets: %d %s", code, body)
	}
	all := fl.Fleets[len(fl.Fleets)-1]
	found := false
	for _, n := range all.Nodes {
		if n.Name == "backup-1" {
			found = n.Host && !n.Paired && strings.Contains(n.Why, "not paired yet")
		}
	}
	if !found {
		t.Fatalf("All nodes: %+v", all.Nodes)
	}
	if !strings.Contains(e.audit.String(), `"action":"host.add"`) {
		t.Fatalf("the audit: %s", e.audit.String())
	}
	// The cleanup command is there before it is removed, and with it.
	if code, body = e.do(t, "GET", "/api/v1/hosts/backup-1/cleanup", ""); code != 200 || !strings.Contains(body, "221B-CLEANUP") {
		t.Fatalf("the cleanup: %d %s", code, body)
	}
	it := e.approve(t, e.ops, e.ask(t, e.ops, http.MethodDelete, "/hosts/backup-1", "").ID)
	if it.Status != watson.StatusDone || !strings.Contains(lines(it), "221B-CLEANUP") {
		t.Fatalf("removed: %s %s", it.Status, lines(it))
	}
	if code, body = e.do(t, "GET", "/api/v1/hosts", ""); !strings.Contains(body, `"hosts":[]`) {
		t.Fatalf("still listed: %d %s", code, body)
	}
}

// A backup holds the hosts outside Kubernetes, and a restore brings back
// those missing, each checked as one added by hand: a pinned key comes
// with its fingerprint worked out again, and waits for its approval
// (owner-50); a name taken by a host or a node here, or a key that is not
// one, is left out and named.
func TestABackupHoldsTheHostsAndARestoreBringsBackThoseMissing(t *testing.T) {
	e := hostsSetup(t, "ops@corp.example")
	if code, body := e.do(t, "POST", "/api/v1/hosts", `{"name":"db1","address":"10.0.0.21"}`); code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("adding db1: %d %s", code, body)
	}
	_, body := e.do(t, "GET", "/api/v1/admin/backup", "")
	var f backupFile
	if err := json.Unmarshal([]byte(unzip(t, body)), &f); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(f.SSHHosts), `"local/db1"`) {
		t.Fatalf("the hosts in the backup: %s", f.SSHHosts)
	}
	key := hostKeyLine(t)
	f.SSHHosts = json.RawMessage(`{"local/db1":{"cluster":"local","name":"db1","address":"10.0.0.99","port":22,"loginUser":"root","state":"pending"},` +
		`"local/db2":{"cluster":"local","name":"db2","address":"10.0.0.22","port":2222,"loginUser":"ops","state":"paired","hostKey":"` + key + `","fingerprint":"SHA256:wrong","offered":"x"},` +
		`"local/n1":{"cluster":"local","name":"n1","address":"10.0.0.23","port":22,"loginUser":"root","state":"pending"},` +
		`"local/odd":{"cluster":"local","name":"odd","address":"10.0.0.24","port":22,"loginUser":"root","state":"paired","hostKey":"not a key"}}`)
	in, _ := json.Marshal(restoreInput{Backup: f, Parts: map[string]bool{"sshHosts": true}})
	code, out := e.do(t, "POST", "/api/v1/admin/restore", string(in))
	var rep restoreReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil || code != http.StatusOK {
		t.Fatalf("the restore: %d %s", code, out)
	}
	notes := strings.Join(rep.Notes, "\n")
	if rep.Restored["sshHosts"] != 1 || !strings.Contains(notes, "local/db1 is not restored") || !strings.Contains(notes, "local/n1 is not restored") || !strings.Contains(notes, "local/odd is not restored") || !strings.Contains(notes, "nothing connects to db2 until you trust its key again") {
		t.Fatalf("restored %+v, notes:\n%s", rep.Restored, notes)
	}
	_, list := e.do(t, "GET", "/api/v1/hosts", "")
	var got struct{ Hosts []nodessh.Host }
	_ = json.Unmarshal([]byte(list), &got)
	for _, h := range got.Hosts {
		switch h.Name {
		case "db1":
			if h.Address != "10.0.0.21" {
				t.Fatalf("db1 here was replaced: %+v", h)
			}
		case "db2":
			if h.State != nodessh.HostPaired || h.Port != 2222 || h.Fingerprint == "SHA256:wrong" || !strings.HasPrefix(h.Fingerprint, "SHA256:") {
				t.Fatalf("db2 after the restore: %+v", h)
			}
			if kept, _ := e.host(t, "db2"); !kept.KeyRestored() {
				t.Fatalf("db2's key needs no approval: %+v", kept)
			}
			if code, body := e.do(t, http.MethodPost, "/api/v1/hosts/db2/check", ""); code != http.StatusConflict || !strings.Contains(body, "waits for an approval") {
				t.Fatalf("db2 is paired before its key is approved: %d %s", code, body)
			}
		}
	}
	if !strings.Contains(list, `"db2"`) {
		t.Fatalf("db2 is not listed: %s", list)
	}
}
