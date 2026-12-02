package nodessh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/hidden"
	"github.com/ucesys/221b/server/internal/kv"
)

// The bootstrap credential of the tests: each value is one no record,
// answer, error or log may hold.
const (
	bootUser     = "admin"
	bootPassword = "Tr0ub4dor-&3-bootstrap"
	sudoPassword = "sudo-pw-Correct-Horse-9"
	passphrase   = "passphrase-Battery-Staple-7"
)

// fakeSudo stands for sudo: -S reads the password from stdin, -n refuses
// when one is needed, and the environment says how the host is set up.
const fakeSudo = `#!/bin/sh
stdin=; nonint=
while [ $# -gt 0 ]; do
  case "$1" in
    -S) stdin=1 ;;
    -k) ;;
    -n) nonint=1 ;;
    -p) shift ;;
    --) shift; break ;;
    *) break ;;
  esac
  shift
done
if [ -n "$SUDO_TTY" ]; then echo "sudo: sorry, you must have a tty to run sudo" >&2; exit 1; fi
if [ -n "$SUDO_NOPASSWD" ]; then exec "$@"; fi
if [ -n "$nonint" ]; then echo "sudo: a password is required" >&2; exit 1; fi
IFS= read -r pw || pw=
if [ "$pw" != "$SUDO_PASSWORD" ]; then echo "Sorry, try again." >&2; echo "sudo: 1 incorrect password attempt" >&2; exit 1; fi
exec "$@"
`

// sshHost is a machine outside Kubernetes: an SSH server whose commands
// run for real over a fakeHost's files, sudo included, and which admits a
// certificate as sshd would from what the pairing script left there.
type sshHost struct {
	*fakeHost
	t        *testing.T
	ln       net.Listener
	mu       sync.Mutex
	key      ssh.Signer
	password bool
	bootKey  ssh.PublicKey
	env      []string
	// attempts counts sign-ins with a password or a key that is no
	// certificate; commands and stdin are what the host was given.
	attempts int
	commands []string
	stdin    []string
}

func newSSHHost(t *testing.T) *sshHost {
	t.Helper()
	h := &sshHost{fakeHost: newHost(t), t: t, password: true}
	if err := os.WriteFile(filepath.Join(h.bin, "sudo"), []byte(fakeSudo), 0o755); err != nil {
		t.Fatal(err)
	}
	h.setKey()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h.ln = ln
	// sshd listens on the port the host is registered with.
	h.fakeHost.env = append(h.fakeHost.env, fmt.Sprintf("SSHD_PORT=%d", h.port()))
	t.Cleanup(func() { ln.Close() })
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

// setKey gives the host a new host key, in its key file too.
func (h *sshHost) setKey() {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	h.mu.Lock()
	h.key = signer
	h.mu.Unlock()
	h.write("etc/ssh/ssh_host_ed25519_key.pub", strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))+" root@host\n")
}

// signer is the host's key, and useKey gives it one it had.
func (h *sshHost) signer() ssh.Signer {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.key
}

func (h *sshHost) useKey(k ssh.Signer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.key = k
}

func (h *sshHost) port() int { return h.ln.Addr().(*net.TCPAddr).Port }

// set changes how the host answers, under its lock: it serves from
// other goroutines, which read these fields while a test changes them.
func (h *sshHost) set(f func(h *sshHost)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f(h)
}

func (h *sshHost) fingerprint() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return ssh.FingerprintSHA256(h.key.PublicKey())
}

func (h *sshHost) config() *ssh.ServerConfig {
	h.mu.Lock()
	defer h.mu.Unlock()
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		cert, ok := key.(*ssh.Certificate)
		if !ok {
			h.mu.Lock()
			h.attempts++
			boot := h.bootKey
			h.mu.Unlock()
			if boot != nil && c.User() == bootUser && bytes.Equal(key.Marshal(), boot.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("no")
		}
		checker := ssh.CertChecker{IsUserAuthority: func(ssh.PublicKey) bool { return true }}
		if len(cert.ValidPrincipals) == 0 || checker.CheckCert(cert.ValidPrincipals[0], cert) != nil || !h.admits(cert, c.User()) {
			return nil, errors.New("not admitted")
		}
		return &ssh.Permissions{}, nil
	}}
	if h.password {
		cfg.PasswordCallback = func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			h.mu.Lock()
			h.attempts++
			h.mu.Unlock()
			if c.User() == bootUser && string(pw) == bootPassword {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("no")
		}
	}
	cfg.AddHostKey(h.key)
	return cfg
}

func (h *sshHost) serve(c net.Conn) {
	conn, chans, reqs, err := ssh.NewServerConn(c, h.config())
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, creqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for r := range creqs {
				if r.Type != "exec" {
					r.Reply(false, nil)
					continue
				}
				var p struct{ Command string }
				_ = ssh.Unmarshal(r.Payload, &p)
				r.Reply(true, nil)
				status := h.run(p.Command, ch)
				ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(status)}))
				return
			}
		}()
	}
}

// run runs a command as the host's shell would, with its paths under the
// fake root, and keeps what it was given.
func (h *sshHost) run(command string, ch ssh.Channel) int {
	h.mu.Lock()
	h.commands = append(h.commands, command)
	env := append(append([]string{}, h.fakeHost.env...), h.env...)
	h.mu.Unlock()
	command = strings.ReplaceAll(command, "/etc/ssh", h.root+"/etc/ssh")
	command = strings.ReplaceAll(command, "/run/sshd", h.root+"/run/sshd")
	cmd := exec.Command("sh", "-c", command)
	cmd.Env = env
	var in bytes.Buffer
	cmd.Stdin = io.TeeReader(ch, &in)
	cmd.Stdout, cmd.Stderr = ch, ch.Stderr()
	err := cmd.Run()
	h.mu.Lock()
	h.stdin = append(h.stdin, in.String())
	h.mu.Unlock()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	if err != nil {
		return 127
	}
	return 0
}

// hostEnv is a console with a host registered, its storage and its log.
type hostEnv struct {
	svc  *Service
	host *sshHost
	// hosts and pairings are where the two records are kept: one
	// ConfigMap's keys, or the database's rows (testStores).
	hosts, pairings kv.Backend
	log             *safeBuffer
	login           string
}

// target is a host as a card shows it now.
func (e hostEnv) target(name string) Target {
	h, _, _ := e.svc.opts.Hosts.Get(context.Background(), "local", name)
	h.Name = name
	return h.Target()
}

// showing is the host as it is now, with the key to be trusted.
func (e hostEnv) showing(name, fingerprint string) Target {
	t := e.target(name)
	t.Fingerprint = fingerprint
	return t
}

// testStores are where a test keeps the hosts and the pairings: in
// memory, as the settings ConfigMap's keys, or, when TEST_STORE is
// "database", in the database's rows (TEST_DATABASE).
func testStores(t *testing.T) (hosts, pairings kv.Backend) {
	t.Helper()
	if os.Getenv("TEST_STORE") == "database" {
		d := dbtest.Open(t)
		return NewHostsPG(d), NewPairingsPG(d)
	}
	b := &kv.Memory{}
	return b, b
}

func newHostEnv(t *testing.T) hostEnv {
	t.Helper()
	hb, pb := testStores(t)
	return newHostEnvIn(t, hb, pb)
}

func newHostEnvIn(t *testing.T, hb, pb kv.Backend) hostEnv {
	t.Helper()
	ca := NewCA(nil)
	if err := ca.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	var log safeBuffer
	svc := New(Options{CA: ca, Pairings: NewPairings(pb), Hosts: NewHosts(hb), Console: testConsole, CertTTL: time.Minute, Handshake: 5 * time.Second,
		Logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Mask:   func(w io.Writer, secrets []string) io.Writer { return automation.NewMask(w, secrets) },
		IsNode: func(_, name string) bool { return name == "worker-1" },
		// A host is reached at its own address: a node's would be wrong.
		NodeAddr: func(string, string) (string, error) { return "", errors.New("not a node") },
	})
	h := newSSHHost(t)
	env := hostEnv{svc: svc, host: h, hosts: hb, pairings: pb, log: &log, login: user(t)}
	if _, err := svc.AddHost(context.Background(), Host{Cluster: "local", Name: "backup-1", Address: "127.0.0.1", Port: h.port(), LoginUser: env.login}, "Pat"); err != nil {
		t.Fatal(err)
	}
	return env
}

// trust reads the host's key and confirms it, as the dialog does.
func (e hostEnv) trust(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	offer, err := e.svc.ScanHost(ctx, "local", "backup-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.TrustHost(ctx, "local", e.showing("backup-1", offer.Fingerprint), "Pat"); err != nil {
		t.Fatal(err)
	}
}

// leaks fails the test if a value of the bootstrap credential is anywhere
// the console keeps or says something: the storage, the log, an answer.
func (e hostEnv) leaks(t *testing.T, where string, texts ...string) {
	t.Helper()
	stored := ""
	for k, backend := range map[string]kv.Backend{HostsKey: e.hosts, PairingsKey: e.pairings} {
		b, _, _ := backend.LoadKey(context.Background(), k)
		stored += string(b)
	}
	all := append([]string{stored, e.log.String()}, texts...)
	for _, s := range all {
		for _, v := range []string{bootPassword, sudoPassword, passphrase, "PRIVATE KEY"} {
			if strings.Contains(s, v) {
				t.Fatalf("%s: %q holds a credential:\n%s", where, v, s)
			}
		}
	}
}

// A host is registered by name, address, port and login user; its name is
// a node name, and not one a node of the cluster or another host has.
func TestAHostIsRegisteredUnderANameOfItsOwn(t *testing.T) {
	ctx := context.Background()
	svc := New(Options{CA: NewCA(nil), Pairings: NewPairings(&kv.Memory{}), Hosts: NewHosts(&kv.Memory{}), IsNode: func(_, name string) bool { return name == "worker-1" }})
	h, err := svc.AddHost(ctx, Host{Cluster: "local", Name: " backup-1 ", Address: "10.0.0.9", LoginUser: "root"}, "Pat")
	if err != nil || h.Name != "backup-1" || h.Port != 22 || h.State != HostPending || h.AddedBy != "Pat" || h.HostKey != "" {
		t.Fatalf("added %+v, %v", h, err)
	}
	for name, x := range map[string]Host{
		"a node's name":       {Name: "worker-1", Address: "10.0.0.1", LoginUser: "root"},
		"another host's name": {Name: "backup-1", Address: "10.0.0.2", LoginUser: "root"},
	} {
		x.Cluster = "local"
		if _, err := svc.AddHost(ctx, x, "Pat"); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A pending host added again at its address is taken up again, with
	// what is given now (asked November 5, 2026).
	again, err := svc.AddHost(ctx, Host{Cluster: "local", Name: "backup-1", Address: "10.0.0.9", Port: 2222, LoginUser: "root"}, "Sam")
	if err != nil || again.Port != 2222 || again.AddedBy != "Sam" || again.State != HostPending {
		t.Fatalf("added again: %+v %v", again, err)
	}
	for name, x := range map[string]Host{
		"no name":            {Address: "10.0.0.1", LoginUser: "root"},
		"an upper-case name": {Name: "Backup", Address: "10.0.0.1", LoginUser: "root"},
		"a URL":              {Name: "b", Address: "ssh://10.0.0.1", LoginUser: "root"},
		"an address:port":    {Name: "b", Address: "10.0.0.1:22", LoginUser: "root"},
		"a port too high":    {Name: "b", Address: "10.0.0.1", Port: 70000, LoginUser: "root"},
		"a login user":       {Name: "b", Address: "10.0.0.1", LoginUser: "root; rm -rf /"},
	} {
		x.Cluster = "local"
		if _, err := svc.AddHost(ctx, x, "Pat"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The same name in another cluster is another host.
	if _, err := svc.AddHost(ctx, Host{Cluster: "other", Name: "backup-1", Address: "backup-1.example.com", LoginUser: "root"}, "Pat"); err != nil {
		t.Fatal(err)
	}
	if list, _ := svc.Hosts(ctx, "local"); len(list) != 1 || list[0].Name != "backup-1" {
		t.Fatalf("listed %+v", list)
	}
}

// The host's key is read with no credential, and only the fingerprint
// comes back; no credential goes to the host before a SuperAdmin confirmed
// it, and only the key the host showed can be pinned.
func TestAHostsKeyIsConfirmedBeforeAnyCredentialIsSent(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	cred := Credential{User: bootUser, Password: hidden.Bytes(bootPassword)}
	if _, _, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "confirm the host's key first") {
		t.Fatalf("paired before the key was confirmed: %v", err)
	}
	if _, err := e.svc.CheckHost(ctx, "local", e.target("backup-1"), "Pat"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("checked before the key was confirmed: %v", err)
	}
	offer, err := e.svc.ScanHost(ctx, "local", "backup-1")
	if err != nil {
		t.Fatal(err)
	}
	if offer.Fingerprint != e.host.fingerprint() || offer.KeyType != ssh.KeyAlgoED25519 || offer.Command != "ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub" {
		t.Fatalf("the offer: %+v", offer)
	}
	if b, _ := json.Marshal(offer); strings.Contains(string(b), "AAAA") {
		t.Fatalf("the answer holds the key: %s", b)
	}
	if e.host.attempts != 0 {
		t.Fatalf("the host was offered %d credentials before its key was trusted", e.host.attempts)
	}
	if _, _, err := e.svc.TrustHost(ctx, "local", e.showing("backup-1", "SHA256:something-else"), "Pat"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("another fingerprint was trusted: %v", err)
	}
	h, again, err := e.svc.TrustHost(ctx, "local", e.showing("backup-1", offer.Fingerprint), "Pat")
	if err != nil || again || h.Fingerprint != offer.Fingerprint || h.HostKey == "" || h.Offered != "" || h.TrustedBy != "Pat" {
		t.Fatalf("trusted %+v %v %v", h, again, err)
	}
	// Trusting needs a key read just before.
	if _, _, err := e.svc.TrustHost(ctx, "local", e.showing("backup-1", offer.Fingerprint), "Pat"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("trusted twice from one reading: %v", err)
	}
}

// A password pairs a host: one session, the pinned key checked, the
// setup script through sudo with its password on stdin and never on the
// command line; then the console logs in with a certificate at the host's
// own address. The credential is nowhere afterwards: not in the storage,
// the log, the answer or an error.
func TestAPasswordPairsAHostAndIsKeptNowhere(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	e.host.set(func(h *sshHost) { h.env = []string{"SUDO_PASSWORD=" + sudoPassword} })
	cred := Credential{User: bootUser, Password: hidden.Bytes(bootPassword), SudoPassword: hidden.Bytes(sudoPassword)}
	h, steps, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat")
	if err != nil {
		t.Fatalf("pairing: %v\n%s", err, e.log.String())
	}
	if h.State != HostPaired || h.PairedBy != "Pat" || h.PairedAt == nil {
		t.Fatalf("the host: %+v", h)
	}
	// The credential may pair other hosts: its caller clears it.
	was := []hidden.Bytes{cred.Password, cred.SudoPassword}
	cred.Clear()
	if len(cred.Password)+len(cred.SudoPassword) != 0 || cred.User != bootUser || cred.Size() != 0 {
		t.Fatalf("the credential was not cleared: %d bytes of %s", cred.Size(), cred.User)
	}
	for _, v := range was {
		if bytes.ContainsFunc(v, func(r rune) bool { return r != 0 }) {
			t.Fatal("the credential's buffers were not cleared")
		}
	}
	first := e.host.commands[0]
	if !strings.HasPrefix(first, "sudo -S -k -p '' -- sh -c ") || strings.Contains(first, sudoPassword) || strings.Contains(first, bootPassword) {
		t.Fatalf("the command: %.80s", first)
	}
	if !strings.HasPrefix(e.host.stdin[0], sudoPassword+"\n") {
		t.Fatal("sudo did not get its password on stdin")
	}
	p, ok, _ := e.svc.opts.Pairings.Get(ctx, "local", "backup-1")
	if !ok || p.LoginUser != e.login || p.Port != e.host.port() || len(p.HostKeys) != 1 || fingerprintOf(p.HostKeys[0]) != e.host.fingerprint() || p.Principal != PrincipalOf(testConsole) {
		t.Fatalf("the pairing: %+v", p)
	}
	for _, s := range steps {
		if strings.Contains(s, "AAAA") || strings.Contains(s, markHostKey) {
			t.Fatalf("a step shows a host key: %s", s)
		}
	}
	// Automation reaches it as a node.
	var out safeBuffer
	code, err := e.svc.Exec(ctx, "local", "backup-1", "pat via 221B automation run 1", "echo hello from the host", false, strings.NewReader(""), &out)
	if err != nil || code != 0 || !strings.Contains(out.String(), "hello from the host") {
		t.Fatalf("exec: %d %v %q", code, err, out.String())
	}
	b, _ := json.Marshal(h)
	e.leaks(t, "after pairing", strings.Join(steps, "\n"), string(b), fmt.Sprintf("%v %+v %#v %s", cred, cred, cred, cred))
}

// The credential prints as its user alone, whatever prints it.
func TestACredentialPrintsAsItsUserAlone(t *testing.T) {
	c := Credential{User: bootUser, Password: hidden.Bytes(bootPassword), PrivateKey: hidden.Bytes("-----BEGIN OPENSSH PRIVATE KEY-----"), Passphrase: hidden.Bytes(passphrase), SudoPassword: hidden.Bytes(sudoPassword)}
	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("pairing", "cred", c, "ptr", &c)
	b, _ := json.Marshal(map[string]any{"c": c, "p": &c})
	for _, s := range []string{fmt.Sprintf("%v %+v %#v %s %q", c, c, c, c, c), fmt.Sprint(&c), log.String(), string(b)} {
		for _, v := range []string{bootPassword, passphrase, sudoPassword, "PRIVATE KEY"} {
			if strings.Contains(s, v) {
				t.Fatalf("%q shows %q", s, v)
			}
		}
		if !strings.Contains(s, bootUser) {
			t.Fatalf("%q does not name the user", s)
		}
	}
}

// A private key pairs a host too, with its passphrase; an account whose
// sudo needs no password gets sudo -n, and nothing on stdin.
func TestAPrivateKeyPairsAHost(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	block, _ := ssh.MarshalPrivateKeyWithPassphrase(priv, "boot", []byte(passphrase))
	pemKey := string(pem.EncodeToMemory(block))
	sshPub, _ := ssh.NewPublicKey(pub)
	e.host.set(func(h *sshHost) { h.bootKey, h.env = sshPub, []string{"SUDO_NOPASSWD=1"} })
	for _, c := range []struct {
		cred Credential
		want string
	}{
		{Credential{User: bootUser, PrivateKey: hidden.Bytes(pemKey)}, "has a passphrase"},
		{Credential{User: bootUser, PrivateKey: hidden.Bytes(pemKey), Passphrase: hidden.Bytes("wrong")}, "does not open"},
		{Credential{User: bootUser, PrivateKey: hidden.Bytes("not a key " + bootPassword)}, "not readable"},
		{Credential{User: bootUser, PrivateKey: hidden.Bytes(pemKey), Password: hidden.Bytes(bootPassword)}, "not both"},
		{Credential{User: "Not A User"}, "not a Unix user name"},
	} {
		cred := c.cred
		_, _, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat")
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.want, err)
		}
		if err != nil {
			e.leaks(t, c.want, err.Error())
		}
	}
	cred := Credential{User: bootUser, PrivateKey: hidden.Bytes(pemKey), Passphrase: hidden.Bytes(passphrase)}
	h, _, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat")
	if err != nil || h.State != HostPaired {
		t.Fatalf("pairing with a key: %+v %v", h, err)
	}
	last := e.host.commands[0]
	if !strings.HasPrefix(last, "sudo -n -- sh -c ") || e.host.stdin[0] != "" {
		t.Fatalf("the command: %.40s, stdin %q", last, e.host.stdin[0])
	}
	e.leaks(t, "after pairing with a key")
}

// What stops a pairing is said in words that tell what to do, and none of
// them, nor the steps, nor the log, holds the credential: password sign-in
// off, sudo that refuses the password, needs a terminal or a password not
// given, and the script's own step.
func TestAFailedPairingSaysWhyAndLeaksNothing(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name     string
		setup    func(h *sshHost)
		cred     Credential
		want     string
		noRecord bool
	}{
		{name: "passwords off", setup: func(h *sshHost) { h.password = false }, cred: Credential{User: bootUser, Password: hidden.Bytes(bootPassword)}, want: "takes no password to sign in"},
		{name: "a wrong password", cred: Credential{User: bootUser, Password: hidden.Bytes("wrong-" + bootPassword)}, want: "refused admin's password"},
		{name: "a wrong sudo password", setup: func(h *sshHost) { h.env = []string{"SUDO_PASSWORD=" + sudoPassword} }, cred: Credential{User: bootUser, Password: hidden.Bytes(bootPassword), SudoPassword: hidden.Bytes("x" + sudoPassword)}, want: "sudo refused the password"},
		{name: "requiretty", setup: func(h *sshHost) { h.env = []string{"SUDO_TTY=1"} }, cred: Credential{User: bootUser, Password: hidden.Bytes(bootPassword)}, want: "needs a terminal"},
		{name: "a host that echoes the password", setup: func(h *sshHost) {
			h.env = []string{"SUDO_PASSWORD=" + sudoPassword}
		}, cred: Credential{User: bootUser, Password: hidden.Bytes(bootPassword), SudoPassword: hidden.Bytes(sudoPassword)}, want: ""},
		{name: "the script's step", setup: func(h *sshHost) {
			h.env = []string{"SUDO_PASSWORD=" + sudoPassword, "OTHER_CA=/etc/ssh/other_ca.pub"}
		}, cred: Credential{User: bootUser, Password: hidden.Bytes(bootPassword), SudoPassword: hidden.Bytes(sudoPassword)}, want: "already trusts another SSH authority"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newHostEnv(t)
			e.trust(t)
			if c.setup != nil {
				e.host.set(c.setup)
			}
			if c.name == "a host that echoes the password" {
				// A host whose sudo prints what it read, on both streams.
				os.WriteFile(filepath.Join(e.host.bin, "sudo"), []byte("#!/bin/sh\nIFS= read -r pw\necho \"read $pw\"\necho \"sh: 1: $pw: not found\" >&2\nexit 1\n"), 0o755)
			}
			cred := c.cred
			_, steps, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat")
			if err == nil || (c.want != "" && !strings.Contains(err.Error(), c.want)) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			if h, _, _ := e.svc.opts.Hosts.Get(ctx, "local", "backup-1"); h.State != HostPending {
				t.Fatalf("the host is %s", h.State)
			}
			if _, ok, _ := e.svc.opts.Pairings.Get(ctx, "local", "backup-1"); ok {
				t.Fatal("a pairing was recorded")
			}
			e.leaks(t, c.name, err.Error(), strings.Join(steps, "\n"))
		})
	}
}

// Without a credential: the SuperAdmin runs the setup command on the host,
// and the check logs in with a certificate; before, it says what to do.
func TestTheSetupCommandAndTheCheck(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	if _, err := e.svc.CheckHost(ctx, "local", e.target("backup-1"), "Pat"); err == nil || !strings.Contains(err.Error(), "run the setup command on it as root") {
		t.Fatalf("checked before the setup: %v", err)
	}
	if _, ok, _ := e.svc.opts.Pairings.Get(ctx, "local", "backup-1"); ok {
		t.Fatal("a failed check left a pairing")
	}
	cmd, err := e.svc.SetupCommand(ctx, "local", "backup-1")
	if err != nil || !strings.HasPrefix(cmd, "sudo sh <<'221B-SETUP'\n") || !strings.HasSuffix(cmd, "\n221B-SETUP\n") || !strings.Contains(cmd, "TrustedUserCAKeys /etc/ssh/221b/ca.pub") || !strings.Contains(cmd, strings.Fields(e.svc.opts.CA.PublicKey())[1]) {
		t.Fatalf("the command: %v\n%s", err, cmd)
	}
	// Run as root on the host: the script between the markers.
	script := strings.TrimSuffix(strings.TrimPrefix(cmd, "sudo sh <<'221B-SETUP'\n"), "\n221B-SETUP\n")
	e.host.mustRun(script)
	h, err := e.svc.CheckHost(ctx, "local", e.target("backup-1"), "Pat")
	if err != nil || h.State != HostPaired {
		t.Fatalf("the check: %+v %v", h, err)
	}
	// Removed, it is forgotten with its key and pairing; the cleanup
	// command takes this console's lines off it.
	gone, cleanup, err := e.svc.RemoveHost(ctx, "local", "backup-1")
	if err != nil || gone.Name != "backup-1" || !strings.HasPrefix(cleanup, "sudo sh <<'221B-CLEANUP'\n") || !strings.Contains(cleanup, markUnpaired) {
		t.Fatalf("removing: %v\n%s", err, cleanup)
	}
	if list, _ := e.svc.Hosts(ctx, "local"); len(list) != 0 {
		t.Fatalf("still listed: %+v", list)
	}
	if _, ok, _ := e.svc.opts.Pairings.Get(ctx, "local", "backup-1"); ok {
		t.Fatal("the pairing stayed")
	}
	e.host.mustRun(strings.TrimSuffix(strings.TrimPrefix(cleanup, "sudo sh <<'221B-CLEANUP'\n"), "\n221B-CLEANUP\n"))
	if e.host.exists("etc/ssh/221b") {
		t.Fatal("the cleanup left the console's files")
	}
}

// A host that shows another key is refused, and stays refused, even with
// its old key back, until a SuperAdmin reads the key and trusts it again;
// then it is reached with its pairing as it was.
func TestAChangedHostKeyRefusesEveryConnectionUntilTrustedAgain(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	e.host.set(func(h *sshHost) { h.env = []string{"SUDO_PASSWORD=" + sudoPassword} })
	cred := Credential{User: bootUser, Password: hidden.Bytes(bootPassword), SudoPassword: hidden.Bytes(sudoPassword)}
	if _, _, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat"); err != nil {
		t.Fatal(err)
	}
	e.host.setKey()
	_, err := e.svc.Exec(ctx, "local", "backup-1", "k", "true", false, strings.NewReader(""), io.Discard)
	if !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "trusts it again") || strings.Contains(err.Error(), "SHA256:") {
		t.Fatalf("a changed key: %v", err)
	}
	for i := 0; i < 100; i++ {
		if h, _, _ := e.svc.opts.Hosts.Get(ctx, "local", "backup-1"); h.Mismatch != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if h, _, _ := e.svc.opts.Hosts.Get(ctx, "local", "backup-1"); h.Mismatch != e.host.fingerprint() {
		t.Fatalf("the host is not marked: %+v", h)
	}
	attempts := e.host.attempts
	cred = Credential{User: bootUser, Password: hidden.Bytes(bootPassword)}
	if _, _, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat"); err == nil || !strings.Contains(err.Error(), "trusts it again") {
		t.Fatalf("pairing a changed host: %v", err)
	}
	if e.host.attempts != attempts {
		t.Fatal("a credential went to a host whose key changed")
	}
	if _, err := e.svc.CheckHost(ctx, "local", e.target("backup-1"), "Pat"); err == nil {
		t.Fatal("checked a changed host")
	}
	offer, err := e.svc.ScanHost(ctx, "local", "backup-1")
	if err != nil {
		t.Fatal(err)
	}
	h, again, err := e.svc.TrustHost(ctx, "local", e.showing("backup-1", offer.Fingerprint), "Sam")
	if err != nil || !again || h.Mismatch != "" || h.Fingerprint != e.host.fingerprint() {
		t.Fatalf("trusted again: %+v %v %v", h, again, err)
	}
	// Another key may be another machine: it waits for its pairing, which
	// needs an approval, and nothing connects to it before (owner-45).
	if h.State != HostPending || h.PairedBy != "" || h.PairedAt != nil {
		t.Fatalf("trusted again, it is still paired: %+v", h)
	}
	if _, err := e.svc.Exec(ctx, "local", "backup-1", "k", "true", false, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), "pair it from the Nodes tab") || !errors.Is(err, ErrUnreachable) {
		t.Fatalf("it is connected to before it is paired again: %v", err)
	}
	if h, err = e.svc.CheckHost(ctx, "local", e.target("backup-1"), "Sam"); err != nil || h.State != HostPaired || h.PairedBy != "Sam" {
		t.Fatalf("paired again: %+v %v", h, err)
	}
	if code, err := e.svc.Exec(ctx, "local", "backup-1", "k", "true", false, strings.NewReader(""), io.Discard); err != nil || code != 0 {
		t.Fatalf("after pairing again: %d %v", code, err)
	}
	// The key it was paired with, read and trusted once more, changes nothing.
	if offer, err = e.svc.ScanHost(ctx, "local", "backup-1"); err != nil {
		t.Fatal(err)
	}
	if h, again, err = e.svc.TrustHost(ctx, "local", e.showing("backup-1", offer.Fingerprint), "Pat"); err != nil || !again || h.State != HostPaired || h.PairedBy != "Sam" {
		t.Fatalf("the same key trusted again: %+v %v %v", h, again, err)
	}
}

// owner-50: a key is trusted only while the host is as it was approved and
// still shows that key, which is read again, with no credential.
func TestAKeyIsTrustedOnlyWhileTheHostShowsIt(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	offer, err := e.svc.ScanHost(ctx, "local", "backup-1")
	if err != nil {
		t.Fatal(err)
	}
	asked := e.showing("backup-1", offer.Fingerprint)
	for what, change := range map[string]func(*Target){
		"address":    func(x *Target) { x.Address = "127.0.0.2" },
		"port":       func(x *Target) { x.Port++ },
		"login user": func(x *Target) { x.LoginUser = "other" },
	} {
		x := asked
		change(&x)
		if _, _, err := e.svc.TrustHost(ctx, "local", x, "Pat"); !errors.Is(err, ErrConflict) {
			t.Errorf("another %s: %v", what, err)
		}
	}
	none := asked
	none.Fingerprint = ""
	if _, _, err := e.svc.TrustHost(ctx, "local", none, "Pat"); !errors.Is(err, ErrInvalid) {
		t.Errorf("no key: %v", err)
	}
	if err := e.svc.CheckKey(ctx, "local", asked); err != nil {
		t.Errorf("the key it shows: %v", err)
	}
	was := e.host.signer()
	e.host.setKey()
	if err := e.svc.CheckKey(ctx, "local", asked); !errors.Is(err, ErrOtherKey) {
		t.Errorf("checked another key: %v", err)
	}
	if _, _, err := e.svc.TrustHost(ctx, "local", asked, "Pat"); !errors.Is(err, ErrOtherKey) || !strings.Contains(err.Error(), "shows another key now") {
		t.Errorf("trusted while it shows another key: %v", err)
	}
	if h, _, _ := e.svc.opts.Hosts.Get(ctx, "local", "backup-1"); h.HostKey != "" || h.TrustedBy != "" || h.Offered == "" {
		t.Fatalf("a key was pinned: %+v", h)
	}
	e.host.useKey(was)
	if h, _, err := e.svc.TrustHost(ctx, "local", asked, "Pat"); err != nil || h.Fingerprint != offer.Fingerprint || fingerprintOf(h.HostKey) != offer.Fingerprint {
		t.Fatalf("the key it shows again: %+v %v", h, err)
	}
	if e.host.attempts != 0 {
		t.Fatalf("the host was offered %d credentials", e.host.attempts)
	}
}

// owner-50: a host whose changed key waits for an approval is connected to
// by nothing, even when it shows its old key again, until a key is trusted.
func TestNothingConnectsWhileAChangedKeyWaits(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	exec := func() error {
		_, err := e.svc.Exec(ctx, "local", "backup-1", "k", "true", false, strings.NewReader(""), io.Discard)
		return err
	}
	scan := func() string {
		t.Helper()
		offer, err := e.svc.ScanHost(ctx, "local", "backup-1")
		if err != nil {
			t.Fatal(err)
		}
		return offer.Fingerprint
	}
	// A new host has no key to hold.
	if err := e.svc.HoldHost(ctx, "local", e.showing("backup-1", scan())); err != nil {
		t.Fatal(err)
	}
	e.trust(t)
	e.host.set(func(h *sshHost) { h.env = []string{"SUDO_PASSWORD=" + sudoPassword} })
	cred := Credential{User: bootUser, Password: hidden.Bytes(bootPassword), SudoPassword: hidden.Bytes(sudoPassword)}
	if _, _, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat"); err != nil {
		t.Fatal(err)
	}
	// Its own key, asked about again, holds nothing.
	if err := e.svc.HoldHost(ctx, "local", e.showing("backup-1", scan())); err != nil {
		t.Fatal(err)
	}
	if err := exec(); err != nil {
		t.Fatalf("held by its own key: %v", err)
	}
	was := e.host.signer()
	e.host.setKey()
	changed := scan()
	// Only a key it showed holds it.
	if err := e.svc.HoldHost(ctx, "local", e.showing("backup-1", "SHA256:made-up")); !errors.Is(err, ErrInvalid) {
		t.Errorf("held by a key it never showed: %v", err)
	}
	if err := e.svc.HoldHost(ctx, "local", e.showing("backup-1", changed)); err != nil {
		t.Fatal(err)
	}
	e.host.useKey(was)
	attempts := e.host.attempts
	if err := exec(); err == nil || !strings.Contains(err.Error(), "nothing connects to it") || !errors.Is(err, ErrUnreachable) {
		t.Fatalf("while its changed key waits: %v", err)
	}
	if _, err := e.svc.CheckHost(ctx, "local", e.target("backup-1"), "Pat"); err == nil {
		t.Error("checked while its changed key waits")
	}
	if _, _, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat"); err == nil {
		t.Error("paired while its changed key waits")
	}
	if e.host.attempts != attempts {
		t.Error("it was signed in to")
	}
	// The old key, approved again, gives it back as it was.
	if h, again, err := e.svc.TrustHost(ctx, "local", e.showing("backup-1", scan()), "Sam"); err != nil || !again || h.Mismatch != "" || h.State != HostPaired || h.PairedBy != "Pat" {
		t.Fatalf("its old key trusted again: %+v %v %v", h, again, err)
	}
	if err := exec(); err != nil {
		t.Fatalf("after its approval: %v", err)
	}
}

// owner-50: a backup brings back a host's pinned key and its pairing, and
// not the key's approval: nothing connects to the host until its key is
// trusted here, which then needs no pairing again.
func TestARestoredKeyWaitsForItsApproval(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	e.host.set(func(h *sshHost) { h.env = []string{"SUDO_PASSWORD=" + sudoPassword} })
	cred := Credential{User: bootUser, Password: hidden.Bytes(bootPassword), SudoPassword: hidden.Bytes(sudoPassword)}
	if _, _, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat"); err != nil {
		t.Fatal(err)
	}
	kept, _, _ := e.svc.opts.Hosts.Get(ctx, "local", "backup-1")
	pairing, _, _ := e.svc.opts.Pairings.Get(ctx, "local", "backup-1")
	if _, _, err := e.svc.RemoveHost(ctx, "local", "backup-1"); err != nil {
		t.Fatal(err)
	}
	// A file that says it needs none is no approval either.
	kept.Mismatch = ""
	h, err := e.svc.RestoreHost(ctx, kept)
	if err != nil || h.HostKey != kept.HostKey || h.State != HostPaired || !h.KeyRestored() {
		t.Fatalf("restored: %+v %v", h, err)
	}
	if err := e.svc.opts.Pairings.Set(ctx, pairing); err != nil {
		t.Fatal(err)
	}
	attempts := e.host.attempts
	_, err = e.svc.Exec(ctx, "local", "backup-1", "k", "true", false, strings.NewReader(""), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "came back from a backup") || !errors.Is(err, ErrUnreachable) {
		t.Fatalf("a restored host is connected to: %v", err)
	}
	if _, err := e.svc.CheckHost(ctx, "local", e.target("backup-1"), "Pat"); err == nil {
		t.Error("a restored host is checked")
	}
	if _, _, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat"); err == nil {
		t.Error("a restored host is paired again with no trust")
	}
	if e.host.attempts != attempts {
		t.Error("it was signed in to")
	}
	if why := WhyNot(&h, &pairing, ""); !strings.Contains(why, "waits for an approval") {
		t.Errorf("why not: %q", why)
	}
	if rows := HostRows([]Host{h}); rows[0].Status != "Key not approved" || rows[0].Errors != 1 {
		t.Errorf("its row: %+v", rows[0])
	}
	offer, err := e.svc.ScanHost(ctx, "local", "backup-1")
	if err != nil {
		t.Fatal(err)
	}
	if h, again, err := e.svc.TrustHost(ctx, "local", e.showing("backup-1", offer.Fingerprint), "Sam"); err != nil || !again || h.State != HostPaired || h.KeyRestored() || h.TrustedBy != "Sam" {
		t.Fatalf("trusted: %+v %v %v", h, again, err)
	}
	if code, err := e.svc.Exec(ctx, "local", "backup-1", "k", "true", false, strings.NewReader(""), io.Discard); err != nil || code != 0 {
		t.Fatalf("after its approval: %d %v", code, err)
	}
}

// A pairing is for the host as it was approved: with another address,
// port, login user or pinned key it is refused, and nothing is sent.
func TestAPairingIsForTheHostThatWasApproved(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	cred := Credential{User: bootUser, Password: hidden.Bytes(bootPassword)}
	was := e.target("backup-1")
	for what, change := range map[string]func(*Target){
		"address":    func(x *Target) { x.Address = "127.0.0.2" },
		"port":       func(x *Target) { x.Port++ },
		"login user": func(x *Target) { x.LoginUser = "other" },
		"key":        func(x *Target) { x.Fingerprint = "SHA256:another" },
	} {
		x := was
		change(&x)
		if _, _, err := e.svc.PairHost(ctx, "local", x, &cred, "Pat"); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "nothing was sent to it") {
			t.Errorf("another %s: %v", what, err)
		}
		if _, err := e.svc.CheckHost(ctx, "local", x, "Pat"); !errors.Is(err, ErrConflict) {
			t.Errorf("another %s, checked: %v", what, err)
		}
	}
	none := was
	none.Fingerprint = ""
	if _, _, err := e.svc.PairHost(ctx, "local", none, &cred, "Pat"); !errors.Is(err, ErrInvalid) {
		t.Errorf("approved with no key: %v", err)
	}
	// Another key trusted after the approval.
	e.host.setKey()
	e.trust(t)
	if _, _, err := e.svc.PairHost(ctx, "local", was, &cred, "Pat"); !errors.Is(err, ErrConflict) {
		t.Errorf("another key trusted since: %v", err)
	}
	if e.host.attempts != 0 {
		t.Fatalf("the host was offered %d credentials", e.host.attempts)
	}
	// And the pinned key is checked as it signs in, before the credential.
	now := e.target("backup-1")
	e.host.setKey()
	if _, _, err := e.svc.PairHost(ctx, "local", now, &cred, "Pat"); err == nil || !strings.Contains(err.Error(), "host key other than the one pinned") {
		t.Errorf("it shows another key: %v", err)
	}
	if e.host.attempts != 0 {
		t.Fatalf("the host was offered %d credentials", e.host.attempts)
	}
}

// What a host says back of its credential is nowhere: a name that holds
// it is not taken, and an error that holds it has it blanked, and is
// still the error it was.
func TestWhatAHostSaysOfItsCredentialIsNowhere(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	if _, err := e.svc.AddHost(ctx, Host{Cluster: "local", Name: "127.0.0.1", Address: "127.0.0.1", Port: e.host.port(), LoginUser: e.login}, "Pat"); err != nil {
		t.Fatal(err)
	}
	offer, err := e.svc.ScanHost(ctx, "local", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.TrustHost(ctx, "local", e.showing("127.0.0.1", offer.Fingerprint), "Pat"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.host.bin, "uname"), []byte("#!/bin/sh\necho host-"+strings.ToLower(sudoPassword)+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.host.set(func(h *sshHost) { h.env = []string{"SUDO_PASSWORD=" + sudoPassword} })
	cred := Credential{User: bootUser, Password: hidden.Bytes(bootPassword), SudoPassword: hidden.Bytes(sudoPassword)}
	h, steps, err := e.svc.PairHost(ctx, "local", e.target("127.0.0.1"), &cred, "Pat")
	if err != nil || h.State != HostPaired || h.Name != "127.0.0.1" {
		t.Fatalf("paired: %+v %v %v", h, steps, err)
	}
	if strings.Contains(strings.ToLower(e.log.String()), strings.ToLower(sudoPassword)) {
		t.Fatalf("the log holds it: %s", e.log.String())
	}
	e.leaks(t, "a name that holds it", fmt.Sprint(h, steps))

	secrets := cred.Secrets()
	said := maskedError(fmt.Errorf("%w: ssh: disconnect, reason 2: %s: %w", ErrConflict, bootPassword, context.DeadlineExceeded), secrets)
	if strings.Contains(fmt.Sprintf("%v %+v %#v", said, said, said), bootPassword) || !errors.Is(said, ErrConflict) || !errors.Is(said, context.DeadlineExceeded) || errors.Is(said, ErrNoHost) {
		t.Fatalf("masked: %#v", said)
	}
	plain := errors.New("no route to host")
	if maskedError(plain, secrets) != plain || maskedError(nil, secrets) != nil {
		t.Fatal("an error that holds nothing is another one")
	}
}

// The view of the Nodes tab shows a host by its state, never its key.
func TestAHostsRowShowsItsStateAndNoKey(t *testing.T) {
	now := time.Now()
	rows := HostRows([]Host{
		{Name: "a", Address: "10.0.0.1", Port: 22, LoginUser: "root", State: HostPending, AddedAt: now},
		{Name: "b", Address: "10.0.0.2", Port: 2222, LoginUser: "ops", State: HostPaired, HostKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEx1aAoMmc6V6I0/3qbG4sYjDBDMpkK1mwEu+Ztu5tUe", Fingerprint: "SHA256:x", PairedBy: "Pat", PairedAt: &now, AddedAt: now},
		{Name: "c", Address: "10.0.0.3", Port: 22, LoginUser: "root", State: HostPaired, Fingerprint: "SHA256:y", Mismatch: "SHA256:z", AddedAt: now},
	})
	b, _ := json.Marshal(rows)
	if strings.Contains(string(b), "AAAA") || strings.Contains(string(b), "SHA256:z") {
		t.Fatalf("a row shows a key: %s", b)
	}
	for i, want := range []struct{ status, tone string }{{"Pending", "warn"}, {"Paired", "ok"}, {"Key changed", "err"}} {
		r := rows[i]
		if r.Role != "host" || r.Host == nil || r.Status != want.status || r.Tone != want.tone || r.Labels == nil || r.Kubelet != "" {
			t.Errorf("row %s: %+v", r.Name, r)
		}
	}
	if rows[2].Errors != 1 || rows[0].Warnings != 1 || rows[1].Errors+rows[1].Warnings != 0 {
		t.Fatalf("problems: %d %d %d", rows[2].Errors, rows[0].Warnings, rows[1].Errors+rows[1].Warnings)
	}
}

// A host added under its address takes its hostname once the console
// logs in to it (asked November 5, 2026): lower-cased, its pairing and
// the lists that named it following; a hostname a node has, or one that
// is not a node name, leaves it as it was, and it stops trying.
func TestAHostAddedUnderItsAddressTakesItsHostname(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	var renamed []string
	e.svc.opts.OnRename = func(_ context.Context, cluster, from, to string) { renamed = append(renamed, cluster+"/"+from+">"+to) }
	uname := func(name string) {
		if err := os.WriteFile(filepath.Join(e.host.bin, "uname"), []byte("#!/bin/sh\necho "+name+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	add := func(addr string) {
		h, err := e.svc.AddHost(ctx, Host{Cluster: "local", Name: addr, Address: addr, Port: e.host.port(), LoginUser: e.login}, "Pat")
		if err != nil || !h.AutoName {
			t.Fatalf("adding %s: %+v %v", addr, h, err)
		}
		offer, err := e.svc.ScanHost(ctx, "local", addr)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.svc.TrustHost(ctx, "local", e.showing(addr, offer.Fingerprint), "Pat"); err != nil {
			t.Fatal(err)
		}
	}
	add("127.0.0.1")
	cmd, err := e.svc.SetupCommand(ctx, "local", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	e.host.mustRun(strings.TrimSuffix(strings.TrimPrefix(cmd, "sudo sh <<'221B-SETUP'\n"), "\n221B-SETUP\n"))
	uname("DB-Primary")
	h, err := e.svc.CheckHost(ctx, "local", e.target("127.0.0.1"), "Pat")
	if err != nil || h.Name != "db-primary" || h.Address != "127.0.0.1" || h.AutoName || h.State != HostPaired {
		t.Fatalf("after the check: %+v %v", h, err)
	}
	if _, ok, _ := e.svc.opts.Pairings.Get(ctx, "local", "127.0.0.1"); ok {
		t.Fatal("the pairing stayed under the address")
	}
	if p, ok, _ := e.svc.opts.Pairings.Get(ctx, "local", "db-primary"); !ok || p.Node != "db-primary" {
		t.Fatalf("the pairing under the hostname: %+v %v", p, ok)
	}
	if strings.Join(renamed, ",") != "local/127.0.0.1>db-primary" {
		t.Fatalf("the lists were told: %v", renamed)
	}
	// It is reached under its new name.
	if code, err := e.svc.Exec(ctx, "local", "db-primary", "k", "true", false, strings.NewReader(""), io.Discard); err != nil || code != 0 {
		t.Fatalf("a run on db-primary: %d %v", code, err)
	}
	// A node's name, or one that is not a node name: kept as it was.
	for _, c := range []struct{ addr, hostname string }{{"localhost", "worker-1"}, {"127.0.0.1", "under_score"}} {
		add(c.addr)
		uname(c.hostname)
		h, err := e.svc.CheckHost(ctx, "local", e.target(c.addr), "Pat")
		if err != nil || h.Name != c.addr || h.AutoName {
			t.Fatalf("%s with the hostname %s: %+v %v", c.addr, c.hostname, h, err)
		}
	}
	// A host named by hand keeps its name.
	e.trust(t)
	uname("other")
	if h, err := e.svc.CheckHost(ctx, "local", e.target("backup-1"), "Pat"); err != nil || h.Name != "backup-1" {
		t.Fatalf("backup-1: %+v %v", h, err)
	}
	if len(renamed) != 1 {
		t.Fatalf("renamed: %v", renamed)
	}
}

// A host whose SSH port does not answer is named with why and where to
// look, the console's network policy among them.
func TestAHostThatDoesNotAnswerSaysWhereToLook(t *testing.T) {
	ctx := context.Background()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	svc := New(Options{CA: NewCA(nil), Pairings: NewPairings(&kv.Memory{}), Hosts: NewHosts(&kv.Memory{}), Handshake: time.Second})
	if _, err := svc.AddHost(ctx, Host{Cluster: "local", Name: "gone", Address: "127.0.0.1", Port: port, LoginUser: "root"}, "Pat"); err != nil {
		t.Fatal(err)
	}
	_, err = svc.ScanHost(ctx, "local", "gone")
	want := fmt.Sprintf("could not reach 127.0.0.1:%d: it refused the connection. Check that sshd runs there", port)
	if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.Contains(err.Error(), "networkPolicy.nodeCIDRs") {
		t.Fatalf("the reason: %v", err)
	}
	// Paired or elsewhere, the name stays taken, saying why.
	if _, err := svc.AddHost(ctx, Host{Cluster: "local", Name: "gone", Address: "10.0.0.5", LoginUser: "root"}, "Pat"); err == nil || !strings.Contains(err.Error(), "at 127.0.0.1: remove it from its row on the Nodes tab") {
		t.Fatalf("another address: %v", err)
	}
}

// A host behind a NAT or a port forward pairs: the console reached its
// sshd at the registered port, which sshd itself knows as another
// (finding 5 of the review of November 24, 2026: the setup stopped with
// "listens on port 22 and not on 2222").
func TestAHostBehindAPortForwardPairs(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	e.host.set(func(h *sshHost) { h.env = []string{"SUDO_PASSWORD=" + sudoPassword, "SSHD_PORT=22"} })
	cred := Credential{User: bootUser, Password: hidden.Bytes(bootPassword), SudoPassword: hidden.Bytes(sudoPassword)}
	h, steps, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat")
	if err != nil || h.State != HostPaired {
		t.Fatalf("pairing behind a port forward: %+v %v %v", h, steps, err)
	}
	if p, ok, _ := e.svc.opts.Pairings.Get(ctx, "local", "backup-1"); !ok || p.Port != e.host.port() {
		t.Fatalf("the pairing: %+v", p)
	}
}

// A first check that fails, before the setup ran, leaves the host as it
// was: pending, and not "Paired <time> by <who>" (finding 8 of the review
// of November 24, 2026: with the database the check's pairing wrote the
// host's own paired_by and paired_at, and its rollback left them).
func TestAFailedFirstCheckLeavesNoPairedBy(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	if _, err := e.svc.CheckHost(ctx, "local", e.target("backup-1"), "Pat"); err == nil {
		t.Fatal("the check passed before the setup")
	}
	h, _, err := NewHosts(e.hosts).Get(ctx, "local", "backup-1")
	if err != nil || h.State != HostPending || h.PairedBy != "" || h.PairedAt != nil || h.HostKey == "" || h.TrustedBy != "Pat" {
		t.Fatalf("after a failed check the host reads %+v (%v)", h, err)
	}
}

// A pairing written for a host, such as one a backup brings, changes none
// of the host's own: its port, its login user, its pinned key (finding 14
// of the review of November 24, 2026: with the database it re-pinned the
// key and changed the port and the login, with no trust event).
func TestAPairingChangesNoneOfAHostsOwn(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	was, _, _ := NewHosts(e.hosts).Get(ctx, "local", "backup-1")
	if err := e.svc.opts.Pairings.Set(ctx, Pairing{Cluster: "local", Node: "backup-1", LoginUser: "someone", Port: 2222, HostKeys: []string{testCA}, CAFinger: "SHA256:old", Principal: "221b-superadmins-old"}); err != nil {
		t.Fatal(err)
	}
	h, _, err := NewHosts(e.hosts).Get(ctx, "local", "backup-1")
	if err != nil || h.Port != was.Port || h.LoginUser != was.LoginUser || h.HostKey != was.HostKey || h.Fingerprint != was.Fingerprint {
		t.Fatalf("the host was %+v\nand reads %+v (%v)", was, h, err)
	}
}

// A host may not take the name of a node paired for SSH, even before the
// node list of its cluster has loaded and IsNode knows the node (finding
// 15 of the review of November 24, 2026: with the database the host took
// the node's row and blanked its pinned keys and its login).
func TestAHostMayNotTakeAPairedNodesName(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	node := Pairing{Cluster: "local", Node: "worker-3", LoginUser: "core", Port: 22, HostKeys: []string{testCA}, CAFinger: "SHA256:ca", Principal: PrincipalOf(testConsole)}
	if err := e.svc.opts.Pairings.Set(ctx, node); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddHost(ctx, Host{Cluster: "local", Name: "worker-3", Address: "10.0.0.30", LoginUser: "root"}, "Pat"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a host took a paired node's name: %v", err)
	}
	if _, err := e.svc.RestoreHost(ctx, Host{Cluster: "local", Name: "worker-3", Address: "10.0.0.30", LoginUser: "root", State: HostPending}); !errors.Is(err, ErrConflict) {
		t.Fatalf("a restored host took a paired node's name: %v", err)
	}
	p, ok, err := e.svc.opts.Pairings.Get(ctx, "local", "worker-3")
	if err != nil || !ok || p.LoginUser != "core" || len(p.HostKeys) != 1 || p.HostKeys[0] != testCA {
		t.Fatalf("the node's pairing reads %+v (%v, %v)", p, ok, err)
	}
}

// blinking is a store that fails every read while it is told to.
type blinking struct {
	kv.Backend
	down atomic.Bool
}

func (b *blinking) LoadKey(ctx context.Context, key string) ([]byte, string, error) {
	if b.down.Load() {
		return nil, "", errors.New("the database blinked")
	}
	return b.Backend.LoadKey(ctx, key)
}

// A changed key trusted again takes effect and says so even when the
// pairing cannot be read just then, and the host is reached with the key
// now pinned (finding 13 of the review of November 24, 2026: the new pin
// was saved, the answer was an error, so no audit record was written, and
// trusting again said "read the host's key first").
func TestTrustingAgainHoldsWhenThePairingCannotBeRead(t *testing.T) {
	ctx := context.Background()
	pairings := &blinking{Backend: &kv.Memory{}}
	e := newHostEnvIn(t, &kv.Memory{}, pairings)
	e.trust(t)
	e.host.set(func(h *sshHost) { h.env = []string{"SUDO_PASSWORD=" + sudoPassword} })
	cred := Credential{User: bootUser, Password: hidden.Bytes(bootPassword), SudoPassword: hidden.Bytes(sudoPassword)}
	if _, _, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat"); err != nil {
		t.Fatal(err)
	}
	e.host.setKey()
	offer, err := e.svc.ScanHost(ctx, "local", "backup-1")
	if err != nil {
		t.Fatal(err)
	}
	pairings.down.Store(true)
	h, again, err := e.svc.TrustHost(ctx, "local", e.showing("backup-1", offer.Fingerprint), "Sam")
	pairings.down.Store(false)
	if err != nil || !again || h.Fingerprint != e.host.fingerprint() {
		t.Fatalf("trusted again with the pairing out of reach: %+v %v %v", h, again, err)
	}
	if _, err := e.svc.CheckHost(ctx, "local", e.target("backup-1"), "Sam"); err != nil {
		t.Fatal(err)
	}
	if code, err := e.svc.Exec(ctx, "local", "backup-1", "k", "true", false, strings.NewReader(""), io.Discard); err != nil || code != 0 {
		t.Fatalf("after trusting again: %d %v", code, err)
	}
}

// refusing is a store that refuses to save a record holding a text.
type refusing struct {
	kv.Backend
	text string
}

func (r *refusing) SaveKey(ctx context.Context, key string, b []byte, version string) (string, error) {
	if bytes.Contains(b, []byte(r.text)) {
		return "", errors.New("the store refused it")
	}
	return r.Backend.SaveKey(ctx, key, b, version)
}

// checkedAs adds a host under its address, trusts it, runs the setup on
// it and checks it with uname -n answering by the script given.
func checkedAs(t *testing.T, e hostEnv, uname string) (Host, error) {
	t.Helper()
	ctx := context.Background()
	if _, err := e.svc.AddHost(ctx, Host{Cluster: "local", Name: "127.0.0.1", Address: "127.0.0.1", Port: e.host.port(), LoginUser: e.login}, "Pat"); err != nil {
		t.Fatal(err)
	}
	offer, err := e.svc.ScanHost(ctx, "local", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.TrustHost(ctx, "local", e.showing("127.0.0.1", offer.Fingerprint), "Pat"); err != nil {
		t.Fatal(err)
	}
	cmd, err := e.svc.SetupCommand(ctx, "local", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	e.host.mustRun(strings.TrimSuffix(strings.TrimPrefix(cmd, "sudo sh <<'221B-SETUP'\n"), "\n221B-SETUP\n"))
	if err := os.WriteFile(filepath.Join(e.host.bin, "uname"), []byte("#!/bin/sh\n"+uname+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return e.svc.CheckHost(ctx, "local", e.target("127.0.0.1"), "Pat")
}

// A host whose pairing cannot follow it to its hostname goes back to its
// address with its pairing, saying why (the review of November 24, 2026:
// the error it meant to give was a nil one, and the check panicked).
func TestAHostWhosePairingCannotFollowKeepsItsAddress(t *testing.T) {
	ctx := context.Background()
	e := newHostEnvIn(t, &kv.Memory{}, &refusing{Backend: &kv.Memory{}, text: "db-primary"})
	h, err := checkedAs(t, e, "echo db-primary")
	if err != nil || h.Name != "127.0.0.1" || h.AutoName || h.State != HostPaired {
		t.Fatalf("after the check: %+v %v", h, err)
	}
	if !strings.Contains(e.log.String(), "its pairing could not be moved: the store refused it") {
		t.Fatalf("the log does not say why:\n%s", e.log.String())
	}
	if code, err := e.svc.Exec(ctx, "local", "127.0.0.1", "k", "true", false, strings.NewReader(""), io.Discard); err != nil || code != 0 {
		t.Fatalf("a run on the host: %d %v", code, err)
	}
}

// The host's name is read from what uname -n prints, not from what the
// login prints on its errors (the review of November 24, 2026: a stray
// line on standard error came first, read as the name, and the host kept
// its address for good).
func TestAHostsNameIsReadFromItsOutputAlone(t *testing.T) {
	e := newHostEnv(t)
	h, err := checkedAs(t, e, "echo 'bash: warning: setlocale: LC_ALL: cannot change locale' >&2; sleep 0.2; echo DB-Primary")
	if err != nil || h.Name != "db-primary" {
		t.Fatalf("after the check: %+v %v", h, err)
	}
}

// A passphrase given with a key that has none is no reason to refuse the
// key (the review of November 24, 2026: it was "not readable").
func TestAPassphraseForAKeyWithNoneIsLeftAside(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	block, err := ssh.MarshalPrivateKey(priv, "boot")
	if err != nil {
		t.Fatal(err)
	}
	cred := Credential{User: bootUser, PrivateKey: hidden.Bytes(string(pem.EncodeToMemory(block))), Passphrase: hidden.Bytes(passphrase)}
	if methods, _, err := cred.auth(); err != nil || len(methods) != 1 {
		t.Fatalf("a key with no passphrase, given one: %v", err)
	}
}

// A sign-in that fails before the host could ask for a password says what
// failed, not that the host takes no password (the review of November 24,
// 2026: every failure before the prompt read "PasswordAuthentication no").
func TestASignInThatFailsBeforeThePasswordSaysWhy(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// An sshd that greets and then drops the connection.
			io.WriteString(c, "SSH-2.0-OpenSSH_9.7\r\n")
			c.Close()
		}
	}()
	if _, err := e.svc.opts.Hosts.update(ctx, "local", "backup-1", func(x *Host) error {
		x.Port = ln.Addr().(*net.TCPAddr).Port
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cred := Credential{User: bootUser, Password: hidden.Bytes(bootPassword)}
	_, _, err = e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat")
	if err == nil || strings.Contains(err.Error(), "takes no password") || !strings.Contains(err.Error(), "SSH to ") {
		t.Fatalf("a dropped connection: %v", err)
	}
	e.leaks(t, "a dropped connection", err.Error())
}

// A check that runs out of time says so to its caller, which answers 504
// (the review of November 24, 2026: the error was rewritten as text, and
// the API answered 502).
func TestACheckOutOfTimeIsADeadline(t *testing.T) {
	e := newHostEnv(t)
	e.trust(t)
	// The host now takes the connection and says nothing: the deadline
	// ends the login's handshake.
	silent := silentNode(t)
	if _, err := e.svc.opts.Hosts.update(context.Background(), "local", "backup-1", func(x *Host) error {
		x.Port = silent.Port
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := e.svc.CheckHost(ctx, "local", e.target("backup-1"), "Pat")
	if !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), "the console could not log in to backup-1 with its certificate: ") || strings.Contains(err.Error(), "unreachable: ") {
		t.Fatalf("a check out of time: %v", err)
	}
}

// A sudo password that happens to be part of a host key's text still
// pairs: the keys are read from what the setup printed, and only the
// lines shown are masked (the review of November 24, 2026: masking ran
// first and broke the key lines).
func TestAPasswordInsideAHostKeyStillPairs(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	pw := strings.Fields(e.host.read("etc/ssh/ssh_host_ed25519_key.pub"))[1][24:34]
	e.host.set(func(h *sshHost) { h.env = []string{"SUDO_PASSWORD=" + pw} })
	cred := Credential{User: bootUser, Password: hidden.Bytes(bootPassword), SudoPassword: hidden.Bytes(pw)}
	h, steps, err := e.svc.PairHost(ctx, "local", e.target("backup-1"), &cred, "Pat")
	if err != nil || h.State != HostPaired {
		t.Fatalf("pairing: %+v %v %v", h, steps, err)
	}
	for _, s := range steps {
		if strings.Contains(s, pw) {
			t.Fatalf("a step shows the password: %s", s)
		}
	}
}

// A host's key marked changed late, after the key was trusted again, is
// no mark (the review of November 24, 2026: the mark is saved in the
// background, and one that landed after the new trust refused the host
// again with the key it had just been trusted with).
func TestALateKeyChangedMarkIsDropped(t *testing.T) {
	ctx := context.Background()
	e := newHostEnv(t)
	e.trust(t)
	was, _, _ := e.svc.opts.Hosts.Get(ctx, "local", "backup-1")
	e.host.setKey()
	e.trust(t)
	now, _, _ := e.svc.opts.Hosts.Get(ctx, "local", "backup-1")
	presented, _, _, _, err := ssh.ParseAuthorizedKey([]byte(now.HostKey))
	if err != nil {
		t.Fatal(err)
	}
	// The connection that saw the new key against the old pin marks it
	// only now.
	e.svc.hostKeyMismatch("local", "backup-1", presented, was.HostKey)
	time.Sleep(300 * time.Millisecond)
	if h, _, _ := e.svc.opts.Hosts.Get(ctx, "local", "backup-1"); h.Mismatch != "" {
		t.Fatalf("a late mark refuses the key just trusted: %+v", h)
	}
	// A mark against the key pinned now still lands.
	e.host.setKey()
	other, _, _, _, _ := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(e.host.read("etc/ssh/ssh_host_ed25519_key.pub"))))
	e.svc.hostKeyMismatch("local", "backup-1", other, now.HostKey)
	for i := 0; i < 100; i++ {
		if h, _, _ := e.svc.opts.Hosts.Get(ctx, "local", "backup-1"); h.Mismatch != "" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("a mark against the key pinned now did not land")
}

// slowRead is a store whose first read is held, with what it read, until
// it is let go.
type slowRead struct {
	kv.Backend
	once    sync.Once
	reading chan struct{}
	release chan struct{}
}

func (s *slowRead) LoadKey(ctx context.Context, key string) ([]byte, string, error) {
	b, v, err := s.Backend.LoadKey(ctx, key)
	first := false
	s.once.Do(func() { first = true })
	if first {
		close(s.reading)
		<-s.release
	}
	return b, v, err
}

// A read that ends after a newer one, or after a write, leaves the list
// at hand as the newer one has it (the review of November 24, 2026: the
// older list was kept, and a host just added was unknown until the next
// refresh).
func TestAnOlderReadDoesNotOverwriteTheListAtHand(t *testing.T) {
	ctx := context.Background()
	store := &slowRead{Backend: &kv.Memory{}, reading: make(chan struct{}), release: make(chan struct{})}
	hosts := NewHosts(store)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = hosts.Load(ctx) }()
	<-store.reading
	if _, err := hosts.Add(ctx, Host{Cluster: "local", Name: "backup-1", Address: "10.0.0.9", LoginUser: "root"}, nil); err != nil {
		t.Fatal(err)
	}
	close(store.release)
	<-done
	if _, ok, read := hosts.Known("local", "backup-1"); !ok || !read {
		t.Fatal("the older read put back a list without the host just added")
	}
}

// removedMeanwhile is a store where another writer removes a host just
// before the first save, which then meets a conflict.
type removedMeanwhile struct {
	kv.Backend
	once sync.Once
	gone func()
}

func (r *removedMeanwhile) SaveKey(ctx context.Context, key string, b []byte, version string) (string, error) {
	conflict := false
	r.once.Do(func() { r.gone(); conflict = true })
	if conflict {
		return "", kv.ErrConflict
	}
	return r.Backend.SaveKey(ctx, key, b, version)
}

// A host added again whose first try met another writer is added from
// what the second try reads (the review of November 24, 2026: the trusted
// key taken from a pending host on the first try stayed, though that host
// had been removed meanwhile).
func TestAnAddTriedAgainKeepsNothingOfTheFirstTry(t *testing.T) {
	ctx := context.Background()
	inner := &kv.Memory{}
	direct := NewHosts(inner)
	if _, err := direct.Add(ctx, Host{Cluster: "local", Name: "backup-1", Address: "10.0.0.9", LoginUser: "root"}, nil); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	if _, err := direct.update(ctx, "local", "backup-1", func(x *Host) error {
		x.HostKey, x.Fingerprint, x.TrustedBy, x.TrustedAt = testCA, fingerprintOf(testCA), "Pat", &at
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	store := &removedMeanwhile{Backend: inner, gone: func() { _ = direct.Delete(ctx, "local", "backup-1") }}
	h, err := NewHosts(store).Add(ctx, Host{Cluster: "local", Name: "backup-1", Address: "10.0.0.9", LoginUser: "root"}, nil)
	if err != nil || h.HostKey != "" || h.TrustedBy != "" || h.TrustedAt != nil {
		t.Fatalf("added on the second try: %+v %v", h, err)
	}
	if got, _, _ := direct.Get(ctx, "local", "backup-1"); got.HostKey != "" {
		t.Fatalf("saved with the removed host's key: %+v", got)
	}
}
