package nodessh

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ucesys/221b/server/internal/hidden"
	"github.com/ucesys/221b/server/internal/toolbox"
)

// Hosts outside Kubernetes (Phase 12). A SuperAdmin registers a host, the
// console reads its host key with no credential at all and shows the
// fingerprint. Trusting it waits for an approval in Watson, alone or with
// the host's pairing, for the host as the card shows it (Target, owner-45,
// owner-50). Once approved, the key is read again, and pinned only if it
// is the card's; then, to pair it, the credential opens one session,
// which runs the pairing script nodes run, through sudo; the console then
// logs in with a certificate as it does to a node, and the credential is
// cleared.

// hostKeyAlgorithms are the host key types read from a host, preferred
// first, as pinnedKeys orders them.
var hostKeyAlgorithms = []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}

// host is the registered host of that name, from the list at hand, which
// every write here and a read every refresh keep; from the storage only
// before the first read, so a node's connection costs no read.
func (s *Service) host(ctx context.Context, cluster, name string) (Host, bool, error) {
	if s.opts.Hosts == nil {
		return Host{}, false, nil
	}
	if h, ok, read := s.opts.Hosts.Known(cluster, name); ok || read {
		return h, ok, nil
	}
	h, ok, err := s.opts.Hosts.Get(ctx, cluster, name)
	if err != nil {
		return Host{}, false, fmt.Errorf("reading the hosts: %w", err)
	}
	return h, ok, nil
}

func hostKeyChanged(name string) error {
	return fmt.Errorf("host %s presented a host key other than the one pinned for it: it was reinstalled, or something sits between; nothing connects to it until a SuperAdmin checks the key and trusts it again from the Nodes tab", name)
}

// hostKeyMismatch marks a host whose key changed, so every connection is
// refused until it is trusted again, and the page says so.
//
// The mark is saved in the background, against the key pinned when the
// connection compared (pinned): one that lands after the key was trusted
// again, or for the key pinned since, is dropped.
func (s *Service) hostKeyMismatch(cluster, name string, key ssh.PublicKey, pinned string) {
	fp := ssh.FingerprintSHA256(key)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := s.opts.Hosts.update(ctx, cluster, name, func(h *Host) error {
			if h.HostKey != pinned || h.Fingerprint == fp {
				return errStale
			}
			h.Mismatch = fp
			return nil
		}); err != nil && !errors.Is(err, errStale) {
			s.opts.Logger.Warn("marking a host's changed key failed", "host", name, "err", err)
		}
	}()
}

// errStale ends an edit that no longer applies, saving nothing.
var errStale = errors.New("no longer applies")

// AddHost registers a host, pending until it is paired.
func (s *Service) AddHost(ctx context.Context, h Host, by string) (Host, error) {
	if s.opts.Hosts == nil {
		return Host{}, errors.New("this console keeps no hosts")
	}
	h.AddedBy, h.AddedAt = by, time.Now().UTC()
	if err := s.notAPairedNode(ctx, h.Cluster, h.Name); err != nil {
		return Host{}, err
	}
	return s.opts.Hosts.Add(ctx, h, s.opts.IsNode)
}

// RestoreHost brings a host back from a backup (Hosts.Restore).
func (s *Service) RestoreHost(ctx context.Context, h Host) (Host, error) {
	if s.opts.Hosts == nil {
		return Host{}, errors.New("this console keeps no hosts")
	}
	if err := s.notAPairedNode(ctx, h.Cluster, h.Name); err != nil {
		return Host{}, err
	}
	return s.opts.Hosts.Restore(ctx, h, s.opts.IsNode)
}

// notAPairedNode refuses a host the name of a node paired for SSH: a
// pairing with no host of that name is a node's. IsNode alone does not
// know a node until its cluster's node list has loaded, after a restart,
// and a host of that name would take the node's row and break its
// pairing.
func (s *Service) notAPairedNode(ctx context.Context, cluster, name string) error {
	name = strings.TrimSpace(name)
	if _, ok, err := s.opts.Pairings.Get(ctx, cluster, name); err != nil {
		return fmt.Errorf("reading the pairings: %w", err)
	} else if !ok {
		return nil
	}
	if _, ok, err := s.opts.Hosts.Get(ctx, cluster, name); err != nil {
		return fmt.Errorf("reading the hosts: %w", err)
	} else if ok {
		return nil
	}
	return fmt.Errorf("%w: %s is the name of a Kubernetes node of this cluster paired for SSH", ErrConflict, name)
}

// Hosts lists a cluster's hosts.
func (s *Service) Hosts(ctx context.Context, cluster string) ([]Host, error) {
	if s.opts.Hosts == nil {
		return []Host{}, nil
	}
	return s.opts.Hosts.List(ctx, cluster)
}

// registered is a host that must exist.
func (s *Service) registered(ctx context.Context, cluster, name string) (Host, error) {
	if s.opts.Hosts == nil {
		return Host{}, fmt.Errorf("%w: %s", errNoHost, name)
	}
	h, ok, err := s.opts.Hosts.Get(ctx, cluster, name)
	if err != nil {
		return Host{}, fmt.Errorf("reading the hosts: %w", err)
	}
	if !ok {
		return Host{}, fmt.Errorf("%w: %s", errNoHost, name)
	}
	return h, nil
}

// KeyOffer is what a host showed of its key: the fingerprint, never the
// key, and the command that prints it on the host, to compare.
type KeyOffer struct {
	Fingerprint string `json:"fingerprint"`
	KeyType     string `json:"keyType"`
	Command     string `json:"command"`
}

// errScanned ends a handshake once the host has shown its key.
var errScanned = errors.New("host key read")

// ScanHost connects to a host with no credential, reads the key it
// presents and keeps it as offered: only that key can be trusted.
func (s *Service) ScanHost(ctx context.Context, cluster, name string) (KeyOffer, error) {
	h, err := s.registered(ctx, cluster, name)
	if err != nil {
		return KeyOffer{}, err
	}
	got, err := s.readKey(ctx, h)
	if err != nil {
		return KeyOffer{}, err
	}
	line := keyLine(got)
	if _, err := s.opts.Hosts.update(ctx, cluster, name, func(x *Host) error {
		x.Offered = line
		return nil
	}); err != nil {
		return KeyOffer{}, err
	}
	return KeyOffer{Fingerprint: ssh.FingerprintSHA256(got), KeyType: got.Type(), Command: keygenCommand(got.Type())}, nil
}

// keyLine is a key as it is kept, type and base64.
func keyLine(k ssh.PublicKey) string { return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))) }

// readKey connects to a host with no credential, and breaks off once it
// has shown its key.
func (s *Service) readKey(ctx context.Context, h Host) (ssh.PublicKey, error) {
	var got ssh.PublicKey
	cfg := &ssh.ClientConfig{
		User:              "221b-host-key",
		HostKeyAlgorithms: hostKeyAlgorithms,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			got = key
			return errScanned
		},
	}
	hostPort := net.JoinHostPort(h.Address, strconv.Itoa(h.Port))
	c, err := s.dial(ctx, hostPort, "host", cfg)
	if c != nil {
		c.Close()
	}
	if got == nil {
		if err == nil || ctx.Err() != nil {
			err = errors.Join(err, ctx.Err())
		}
		var ce connectError
		if errors.As(err, &ce) {
			return nil, connectError{unreachableHost(hostPort, err)}
		}
		return nil, fmt.Errorf("%s did not show an SSH host key: %w", hostPort, err)
	}
	s.opts.Logger.Info("host key read", "host", h.Name, "addr", hostPort, "hostKey", got.Type()+" "+ssh.FingerprintSHA256(got))
	return got, nil
}

// unreachableHost says why a host's SSH port did not answer, and where to
// look: its sshd, a firewall, and the console's network policy, which lets
// it open SSH connections only inside networkPolicy.nodeCIDRs. A host
// whose address is outside them is told so alone (owner-1).
func unreachableHost(hostPort string, err error) error {
	var op outsidePolicy
	if errors.As(err, &op) {
		return fmt.Errorf("could not reach %s: %w", hostPort, op)
	}
	why := "it did not answer"
	var ne net.Error
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		why = "it refused the connection"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		why = "there is no route to it"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		why = "it did not answer in time"
	}
	return fmt.Errorf("could not reach %s: %s. Check that sshd runs there on that port, that no firewall drops the console's connection, and that the address is inside networkPolicy.nodeCIDRs, outside which the console opens no SSH connection", hostPort, why)
}

// keygenCommand prints a host key's fingerprint on the host.
func keygenCommand(keyType string) string {
	file := "ed25519"
	switch {
	case strings.HasPrefix(keyType, "ecdsa-"):
		file = "ecdsa"
	case keyType == ssh.KeyAlgoRSA:
		file = "rsa"
	}
	return "ssh-keygen -lf /etc/ssh/ssh_host_" + file + "_key.pub"
}

// ErrOtherKey is a host that shows another key than the one to be trusted.
var ErrOtherKey = errors.New("another key")

// offers says why the key to be trusted, t's, is not the one the host
// showed when its key was last read, or the host is not as t has it.
func (x Host) offers(t Target) error {
	switch {
	case x.Offered == "":
		return fmt.Errorf("%w: read the host's key first", ErrInvalid)
	case t.Fingerprint == "" || x.OfferedFingerprint() != t.Fingerprint:
		return fmt.Errorf("%w: the fingerprint is not the one the host showed; read its key again", ErrInvalid)
	case x.Address != t.Address || x.Port != t.Port || x.LoginUser != t.LoginUser:
		return fmt.Errorf("%w: host %s is not as it was approved (its address, port or login user changed), so its key was not trusted: ask for it again", ErrConflict, t.Name)
	}
	return nil
}

// HoldHost stops every connection to a host while another key than its
// pinned one, t's, waits for an approval: it is marked as a host that
// presented that key is. The mark stays when the key is not approved; a
// key trusted takes it off. A host with no pinned key, or with that one,
// is left as it is.
func (s *Service) HoldHost(ctx context.Context, cluster string, t Target) error {
	_, err := s.opts.Hosts.update(ctx, cluster, t.Name, func(x *Host) error {
		if err := x.offers(t); err != nil {
			return err
		}
		if x.HostKey == "" || x.Mismatch != "" || fingerprintOf(x.HostKey) == t.Fingerprint {
			return errStale
		}
		x.Mismatch = t.Fingerprint
		return nil
	})
	if errors.Is(err, errStale) {
		return nil
	}
	return err
}

// CheckKey reads a host's key, with no credential, and says why it is not
// the one to be trusted, t's: ErrOtherKey when the host shows another.
// Nothing is kept.
func (s *Service) CheckKey(ctx context.Context, cluster string, t Target) error {
	_, err := s.shownKey(ctx, cluster, t)
	return err
}

func (s *Service) shownKey(ctx context.Context, cluster string, t Target) (ssh.PublicKey, error) {
	h, err := s.registered(ctx, cluster, t.Name)
	if err != nil {
		return nil, err
	}
	if err := h.offers(t); err != nil {
		return nil, err
	}
	got, err := s.readKey(ctx, h)
	if err != nil {
		return nil, err
	}
	if ssh.FingerprintSHA256(got) != t.Fingerprint {
		return nil, cause{text: fmt.Sprintf("host %s shows another key now than the one to be trusted, so it was not trusted: read its key again, and check it", t.Name), errs: []error{ErrOtherKey}}
	}
	return got, nil
}

// TrustHost pins a host's key as its trust was approved (owner-50): the
// host must be as t has it, t's key the one it showed when its key was
// last read, and the one it shows now, read again here with no
// credential. It says whether a key was pinned before. A paired host that
// shows the key it was paired with stays paired. One that shows another
// key may be another machine, and its pairing was approved for the key it
// had: it waits to be paired again, with that approval, and nothing
// connects to it before (owner-45). Only an approved card's run calls it.
func (s *Service) TrustHost(ctx context.Context, cluster string, t Target, by string) (Host, bool, error) {
	got, err := s.shownKey(ctx, cluster, t)
	if err != nil {
		return Host{}, false, err
	}
	again := false
	now := time.Now().UTC()
	h, err := s.opts.Hosts.update(ctx, cluster, t.Name, func(x *Host) error {
		if err := x.offers(t); err != nil {
			return err
		}
		again = x.HostKey != ""
		if fingerprintOf(x.HostKey) != t.Fingerprint {
			x.State, x.PairedBy, x.PairedAt = HostPending, "", nil
		}
		x.HostKey, x.Fingerprint, x.Offered, x.Mismatch = keyLine(got), t.Fingerprint, "", ""
		x.TrustedBy, x.TrustedAt = by, &now
		return nil
	})
	if err != nil {
		return Host{}, false, err
	}
	// The pin is saved: from here the host is trusted, and the answer says
	// so, for the audit record. A pairing's record keeps the key it was
	// made with, but a host is reached with the key pinned on the host
	// itself, and only while it is paired (connect).
	return h, again, nil
}

// Credential is what a SuperAdmin gives once to pair a host: a password or
// a private key for an account that may use sudo, and sudo's password when
// it is another. It is never kept, logged, audited or answered: it
// prints as its user name alone, whatever prints it. Its values are
// buffers, which Clear overwrites; the SSH library takes a password as a
// string, made as it signs in, which Go cannot clear.
type Credential struct {
	User         string       `json:"user"`
	Password     hidden.Bytes `json:"password"`
	PrivateKey   hidden.Bytes `json:"privateKey"`
	Passphrase   hidden.Bytes `json:"passphrase"`
	SudoPassword hidden.Bytes `json:"sudoPassword"`
}

// Size is how many bytes the values hold, for what may wait in memory.
func (c *Credential) Size() int {
	return len(c.Password) + len(c.PrivateKey) + len(c.Passphrase) + len(c.SudoPassword)
}

// Check says what is wrong with the credential, in words that hold none of
// it: its user name is one, and there is a password, or a private key that
// opens.
func (c *Credential) Check() error {
	_, _, err := c.auth()
	return err
}

func (c Credential) String() string               { return "credential of " + c.User }
func (c Credential) GoString() string             { return c.String() }
func (c Credential) LogValue() slog.Value         { return slog.StringValue(c.String()) }
func (c Credential) MarshalJSON() ([]byte, error) { return []byte(strconv.Quote(c.String())), nil }

// Secrets are the values to blank in anything the session prints.
func (c Credential) Secrets() []string {
	var out []string
	for _, v := range []hidden.Bytes{c.Password, c.Passphrase, c.SudoPassword} {
		if len(v) > 0 {
			out = append(out, string(v))
		}
	}
	return out
}

// Clear overwrites the values; the user name stays, for the record.
func (c *Credential) Clear() {
	for _, v := range []*hidden.Bytes{&c.Password, &c.PrivateKey, &c.Passphrase, &c.SudoPassword} {
		v.Clear()
	}
}

// auth makes the SSH sign-in of a credential. called says whether the
// host asked for a password at all: one that never did takes none.
func (c Credential) auth() ([]ssh.AuthMethod, *bool, error) {
	asked := false
	switch {
	case !toolbox.LoginUserRE.MatchString(c.User):
		return nil, nil, fmt.Errorf("%w: the user is not a Unix user name", ErrInvalid)
	case len(c.Password) > 0 && len(c.PrivateKey) > 0:
		return nil, nil, fmt.Errorf("%w: give a password or a private key, not both", ErrInvalid)
	case len(c.PrivateKey) > 0:
		key := []byte(c.PrivateKey)
		var signer ssh.Signer
		var err error
		if len(c.Passphrase) > 0 {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(key, c.Passphrase)
			if err != nil && !errors.Is(err, x509.IncorrectPasswordError) {
				// A key with no passphrase, given one: it opens without.
				if plain, perr := ssh.ParsePrivateKey(key); perr == nil {
					signer, err = plain, nil
				}
			}
		} else {
			signer, err = ssh.ParsePrivateKey(key)
		}
		var missing *ssh.PassphraseMissingError
		switch {
		case errors.As(err, &missing):
			return nil, nil, fmt.Errorf("%w: the private key has a passphrase: give it", ErrInvalid)
		case errors.Is(err, x509.IncorrectPasswordError):
			return nil, nil, fmt.Errorf("%w: the passphrase does not open the private key", ErrInvalid)
		case err != nil:
			// Not the parser's words: they could quote the key.
			return nil, nil, fmt.Errorf("%w: the private key is not readable: give it as the file holds it, from -----BEGIN to -----END", ErrInvalid)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, &asked, nil
	case len(c.Password) > 0:
		pw := c.Password
		return []ssh.AuthMethod{
			ssh.PasswordCallback(func() (string, error) {
				asked = true
				return string(pw), nil
			}),
			// Hosts that take passwords through PAM ask this way: every
			// question that hides its answer gets the password.
			ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
				asked = true
				answers := make([]string, len(questions))
				for i := range questions {
					if !echos[i] {
						answers[i] = string(pw)
					}
				}
				return answers, nil
			}),
		}, &asked, nil
	}
	return nil, nil, fmt.Errorf("%w: give the account's password or private key", ErrInvalid)
}

// HostSetupScript is what pairs a host: the login user made when missing,
// then the pairing script nodes run (PairScript), as root, with no port
// check: the console has just reached sshd at the host's address and port,
// which a NAT or a port forward may map to another port on the host.
func HostSetupScript(caPublicKey, console, loginUser string) string {
	return strings.Join([]string{
		"set -e",
		"u=" + shellQuote(loginUser),
		`if ! id -u "$u" >/dev/null 2>&1; then`,
		`  if command -v useradd >/dev/null 2>&1; then useradd -m -s /bin/sh "$u"; else adduser -D -s /bin/sh "$u"; fi`,
		// Both leave the account locked (a password of !), and an sshd
		// without PAM (Alpine's, or UsePAM no) refuses a locked account
		// every login, certificates too: * is no password and no lock.
		`  if command -v usermod >/dev/null 2>&1; then usermod -p '*' "$u"; else echo "$u:*" | chpasswd -e 2>/dev/null; fi || { echo "221B: the login user $u was made, but its account could not be unlocked"; exit 3; }`,
		`  echo "221B: created the login user $u"`,
		`fi`,
		PairScript(caPublicKey, console, loginUser, 0),
	}, "\n")
}

// asRoot is a script as a command to paste into a shell on the host.
func asRoot(script, end string) string {
	return "sudo sh <<'" + end + "'\n" + script + "\n" + end + "\n"
}

// SetupCommand is the command a SuperAdmin runs on the host themselves,
// instead of giving a credential: it does what pairing does.
func (s *Service) SetupCommand(ctx context.Context, cluster, name string) (string, error) {
	h, err := s.registered(ctx, cluster, name)
	if err != nil {
		return "", err
	}
	if err := s.opts.CA.Load(ctx); err != nil {
		return "", err
	}
	return asRoot(HostSetupScript(s.opts.CA.PublicKey(), s.opts.Console, h.LoginUser), "221B-SETUP"), nil
}

// approved is the host a pairing was approved for, while it is all that
// was approved, with its key pinned and not another one shown since.
func (s *Service) approved(ctx context.Context, cluster string, t Target) (Host, error) {
	h, err := s.registered(ctx, cluster, t.Name)
	switch {
	case err != nil:
		return Host{}, err
	case h.HostKey == "" || t.Fingerprint == "":
		return Host{}, fmt.Errorf("%w: confirm the host's key first; nothing is sent before", ErrInvalid)
	case h.Mismatch != "":
		return Host{}, h.keyWaits()
	case h.Target() != t || fingerprintOf(h.HostKey) != t.Fingerprint:
		return Host{}, fmt.Errorf("%w: host %s is not as its pairing was approved (its address, port, login user or key changed), so nothing was sent to it: ask for it again", ErrConflict, t.Name)
	}
	return h, nil
}

// PairHost pairs a host, as its pairing was approved, with a credential
// given once: one session, the pinned key checked, runs the setup script
// through sudo, with sudo's password on its standard input and never on a
// command line; then the console logs in with a certificate, and the host
// is paired. The caller clears the credential, which may pair several
// hosts. The answer is the script's own lines, with no host key, and both
// they and the error have the credential's values blanked: what a host
// says is not the console's.
func (s *Service) PairHost(ctx context.Context, cluster string, t Target, cred *Credential, by string) (Host, []string, error) {
	secrets := cred.Secrets()
	h, said, err := s.pairHost(ctx, cluster, t, cred, by, secrets)
	return h, said, maskedError(err, secrets)
}

// maskedError is an error with the values blanked in its words. It still
// is the errors of this package and the context's, and nothing else of
// what it was is kept.
func maskedError(err error, secrets []string) error {
	if err == nil {
		return nil
	}
	text := masked(err.Error(), secrets)
	if text == err.Error() {
		return err
	}
	out := cause{text: text}
	for _, is := range []error{ErrInvalid, ErrConflict, ErrNoHost, ErrUnreachable, context.DeadlineExceeded, context.Canceled} {
		if errors.Is(err, is) {
			out.errs = append(out.errs, is)
		}
	}
	return out
}

func (s *Service) pairHost(ctx context.Context, cluster string, t Target, cred *Credential, by string, secrets []string) (Host, []string, error) {
	name := t.Name
	h, err := s.approved(ctx, cluster, t)
	if err != nil {
		return Host{}, nil, err
	}
	methods, asked, err := cred.auth()
	if err != nil {
		return Host{}, nil, err
	}
	if err := s.opts.CA.Load(ctx); err != nil {
		return Host{}, nil, err
	}
	pinned, _, _, _, err := ssh.ParseAuthorizedKey([]byte(h.HostKey))
	if err != nil {
		return Host{}, nil, fmt.Errorf("the pinned key of host %s is not readable: read and trust it again", name)
	}
	var mismatch error
	cfg := &ssh.ClientConfig{
		User:              cred.User,
		Auth:              methods,
		HostKeyAlgorithms: algorithmsOf(pinned.Type()),
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if key.Type() == pinned.Type() && bytes.Equal(key.Marshal(), pinned.Marshal()) {
				return nil
			}
			s.opts.Logger.Warn("SSH host key mismatch", "host", name, "presented", key.Type()+" "+ssh.FingerprintSHA256(key), "pinned", h.Fingerprint)
			s.hostKeyMismatch(cluster, name, key, h.HostKey)
			mismatch = hostKeyChanged(name)
			return mismatch
		},
	}
	hostPort := net.JoinHostPort(h.Address, strconv.Itoa(h.Port))
	c, err := s.dial(ctx, hostPort, "host", cfg)
	if err != nil {
		var ce connectError
		switch {
		case mismatch != nil:
			return Host{}, nil, mismatch
		case errors.As(err, &ce):
			return Host{}, nil, err
		case ctx.Err() != nil:
			return Host{}, nil, ctx.Err()
		case len(cred.Password) > 0 && !*asked && strings.Contains(err.Error(), "unable to authenticate"):
			// The sign-in was refused and no password was asked for: only
			// then does the host take none.
			return Host{}, nil, fmt.Errorf("%s takes no password to sign in (PasswordAuthentication no): give a private key instead, or run the setup command yourself", hostPort)
		case strings.Contains(err.Error(), "unable to authenticate"):
			what := "password"
			if len(cred.PrivateKey) > 0 {
				what = "key"
			}
			return Host{}, nil, fmt.Errorf("%s refused %s's %s", hostPort, cred.User, what)
		}
		return Host{}, nil, fmt.Errorf("SSH to %s as %s: %w", hostPort, cred.User, err)
	}
	defer c.Close()
	// Until the setup has started, the context closes the connection: the
	// channel's replies are waited for with no deadline.
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	sess, err := c.NewSession()
	if err != nil {
		if ctx.Err() != nil {
			return Host{}, nil, fmt.Errorf("the setup on %s did not start in time: %w", hostPort, ctx.Err())
		}
		return Host{}, nil, fmt.Errorf("SSH to %s as %s: %w", hostPort, cred.User, err)
	}
	defer sess.Close()
	script := HostSetupScript(s.opts.CA.PublicKey(), s.opts.Console, h.LoginUser)
	command := "sh -c " + shellQuote(script)
	var stdin []byte
	defer func() { clear(stdin) }()
	if cred.User != "root" {
		sudoPW := cred.SudoPassword
		if len(sudoPW) == 0 {
			sudoPW = cred.Password
		}
		if len(sudoPW) == 0 {
			command = "sudo -n -- " + command
		} else {
			// -k: sudo asks even when it remembers the account, so the
			// password is read, never left to the script's shell.
			command = "sudo -S -k -p '' -- " + command
			stdin = append(append(make([]byte, 0, len(sudoPW)+1), sudoPW...), '\n')
		}
	}
	// buf is what the page may see, masked; raw is what the setup
	// printed, read for its host keys alone: a short secret masked inside
	// a key's text would make the key unreadable.
	var buf, raw syncBuffer
	var out io.Writer = &buf
	if s.opts.Mask != nil {
		out = s.opts.Mask(&buf, secrets)
	}
	sess.Stdin = bytes.NewReader(stdin)
	stdout, stderr := Streams(out)
	sess.Stdout, sess.Stderr = io.MultiWriter(&raw, stdout), io.MultiWriter(&raw, stderr)
	exit := 0
	done := make(chan error, 1)
	if err := sess.Start(command); err != nil {
		if ctx.Err() != nil {
			return Host{}, nil, fmt.Errorf("the setup on %s did not start in time: %w", hostPort, ctx.Err())
		}
		return Host{}, nil, fmt.Errorf("the setup did not start on %s: %w", hostPort, err)
	}
	stop()
	go func() { done <- sess.Wait() }()
	select {
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGTERM)
		c.Close()
		<-done
		return Host{}, nil, fmt.Errorf("the setup on %s did not finish in time: %w", hostPort, ctx.Err())
	case err = <-done:
	}
	if f, ok := out.(interface{ Flush() }); ok {
		f.Flush()
	}
	output := masked(buf.String(), secrets)
	var exitErr *ssh.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		exit = exitErr.ExitStatus()
	default:
		return Host{}, steps(output), fmt.Errorf("the connection to %s was lost during the setup: %w", hostPort, err)
	}
	if exit != 0 {
		return Host{}, steps(output), setupFailed(output, exit, cred.User)
	}
	keys, _, err := ParsePairOutput(raw.String())
	if err != nil {
		return Host{}, steps(output), errors.New(masked(err.Error(), secrets))
	}
	found := false
	for _, k := range keys {
		found = found || fingerprintOf(k) == h.Fingerprint
	}
	if !found {
		return Host{}, steps(output), fmt.Errorf("the host's key files do not hold the key you confirmed: something sits between, or sshd uses keys of its own; nothing was recorded")
	}
	paired, err := s.verifyHost(ctx, h, by, secrets)
	return paired, steps(output), err
}

// masked blanks the values in text, once more, whatever the stream masks
// did.
func masked(text string, secrets []string) string {
	for _, v := range secrets {
		if v != "" {
			text = strings.ReplaceAll(text, v, "••••••")
		}
	}
	return text
}

// steps are the setup's own lines, for the page: never a host key.
func steps(output string) []string {
	out := []string{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "221B: ") {
			out = append(out, hostWords(strings.TrimPrefix(line, "221B: ")))
		}
	}
	return out
}

// hostWords says host where the pairing script, written for nodes, says
// node.
func hostWords(s string) string {
	return strings.NewReplacer("this node", "this host", "the node's", "the host's", "on the node", "on the host").Replace(s)
}

// setupFailed says why the setup failed, in the words that tell what to
// do: sudo that needs a terminal or a second factor, sudo that refused,
// or the step of the script that stopped it.
func setupFailed(output string, exit int, user string) error {
	low := strings.ToLower(output)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(low, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("a terminal is required", "must have a tty", "no tty present"):
		return errors.New("sudo on this host needs a terminal (requiretty), which the console does not give: run the setup command yourself")
	case has("verification code", "one-time", "otp", "duo"):
		return errors.New("sudo on this host asks for a second factor, which the console cannot give: run the setup command yourself")
	case has("a password is required"):
		return errors.New("sudo on this host asks for a password: give the sudo password")
	case has("incorrect password", "sorry, try again", "no password was provided"):
		return errors.New("sudo refused the password: check the sudo password, or run the setup command yourself")
	case has("not in the sudoers", "not allowed to run sudo", "may not run sudo", "is not allowed to execute"):
		return fmt.Errorf("sudo refused: %s may not run commands as root on this host; use an account that may, or run the setup command yourself", user)
	case has("sudo: not found", "sudo: command not found"):
		return errors.New("this host has no sudo: sign in as root, or run the setup command yourself")
	}
	var why []string
	for _, l := range steps(output) {
		if !strings.HasPrefix(l, "created the login user") && !strings.HasPrefix(l, "the pairing did not finish") {
			why = append(why, l)
		}
	}
	if len(why) > 0 {
		return fmt.Errorf("the setup stopped on the host (exit %d): %s; the host's SSH configuration is as it was", exit, strings.Join(why, "; "))
	}
	last := ""
	for _, l := range strings.Split(strings.TrimSpace(output), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, markHostKey) {
			last = l
		}
	}
	if last != "" {
		return fmt.Errorf("the setup stopped on the host (exit %d) after: %s", exit, hostWords(strings.TrimPrefix(last, "221B: ")))
	}
	return fmt.Errorf("the setup stopped on the host (exit %d)", exit)
}

// CheckHost checks that the console logs in to a host with a certificate,
// once someone ran the setup command there, and then marks it paired, as
// its pairing was approved.
func (s *Service) CheckHost(ctx context.Context, cluster string, t Target, by string) (Host, error) {
	h, err := s.approved(ctx, cluster, t)
	if err != nil {
		return Host{}, err
	}
	if err := s.opts.CA.Load(ctx); err != nil {
		return Host{}, err
	}
	return s.verifyHost(ctx, h, by, nil)
}

// verifyHost records the host's pairing with its pinned key, logs in with
// a certificate and runs nothing but uname -n; then the host is paired,
// when its key is still the one pinned. A login that fails puts back the
// pairing there was. secrets are what the host was given to sign in: what
// it says back is never its name.
func (s *Service) verifyHost(ctx context.Context, h Host, by string, secrets []string) (Host, error) {
	before, had, err := s.opts.Pairings.Get(ctx, h.Cluster, h.Name)
	if err != nil {
		return Host{}, err
	}
	now := time.Now().UTC()
	p := Pairing{Cluster: h.Cluster, Node: h.Name, LoginUser: h.LoginUser, Port: h.Port, HostKeys: []string{h.HostKey}, PairedAt: now, PairedBy: by, CAFinger: s.opts.CA.Fingerprint(), Principal: s.Principal()}
	if err := s.opts.Pairings.Set(ctx, p); err != nil {
		return Host{}, err
	}
	// The host's own name comes back with the login, for a host named
	// after its address.
	var named stdoutOnly
	code, err := s.exec(ctx, h.Cluster, h.Name, by+" via 221B host check", "uname -n", false, strings.NewReader(""), &named, true)
	if err == nil && code != 0 {
		err = fmt.Errorf("uname -n exited with %d", code)
	}
	if err != nil {
		bctx := context.WithoutCancel(ctx)
		if had {
			_ = s.opts.Pairings.Set(bctx, before)
		} else {
			_ = s.opts.Pairings.Delete(bctx, h.Cluster, h.Name)
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return Host{}, fmt.Errorf("%s did not take the console's certificate for %s: run the setup command on it as root, then check again", h.Name, h.LoginUser)
		}
		why := cause{text: strings.TrimPrefix(err.Error(), ErrUnreachable.Error()+": "), errs: []error{err}}
		if ctx.Err() != nil {
			// A dial cut short says "i/o timeout"; the caller asks for
			// the context's own error (504 for a deadline).
			why.errs = append(why.errs, ctx.Err())
		}
		return Host{}, fmt.Errorf("the console could not log in to %s with its certificate: %w", h.Name, why)
	}
	x, err := s.opts.Hosts.update(ctx, h.Cluster, h.Name, func(x *Host) error {
		if x.HostKey != h.HostKey {
			// Another key was trusted while the host was logged in to.
			return fmt.Errorf("%w: another key was trusted for host %s while it was paired: ask for it again", ErrConflict, h.Name)
		}
		x.State, x.PairedBy, x.PairedAt = HostPaired, by, &now
		return nil
	})
	if err != nil || !x.AutoName {
		return x, err
	}
	hostname, _, _ := strings.Cut(named.String(), "\n")
	for _, v := range secrets {
		if v != "" && strings.Contains(strings.ToLower(hostname), strings.ToLower(v)) {
			hostname = ""
		}
	}
	return s.takeHostname(ctx, x, hostname), nil
}

// takeHostname names a host that was added under its address after the
// host's own name, read as the console first logged in: lower-cased, as a
// node name, and only when no node or host has it. Its pairing goes with
// it, and the lists of nodes that named it (OnRename). Otherwise it keeps
// the name it has, and stops trying.
func (s *Service) takeHostname(ctx context.Context, h Host, hostname string) Host {
	name := strings.ToLower(strings.TrimSpace(hostname))
	keep := func(why string) Host {
		s.opts.Logger.Info("a host keeps the name of its address", "cluster", h.Cluster, "host", h.Name, "hostname", name, "why", why)
		x, err := s.opts.Hosts.update(ctx, h.Cluster, h.Name, func(x *Host) error {
			x.AutoName = false
			return nil
		})
		if err != nil {
			return h
		}
		return x
	}
	switch {
	case name == h.Name:
		return keep("it is its hostname")
	case name == "" || len(name) > 253 || !hostNameRE.MatchString(name):
		return keep("its hostname is not a node name")
	case s.opts.IsNode != nil && s.opts.IsNode(h.Cluster, name):
		return keep("a node has its hostname")
	}
	// The pairing is read before the rename and set under the new name
	// after it: in the database a row may have the new name already (a
	// fleet's list names it), and the host takes that row over while its
	// old one goes, with the pairing it held.
	before, had, err := s.opts.Pairings.Get(ctx, h.Cluster, h.Name)
	if err != nil {
		return keep("its pairing could not be read: " + err.Error())
	}
	x, err := s.opts.Hosts.rename(ctx, h.Cluster, h.Name, name)
	if err != nil {
		return keep(err.Error())
	}
	if had {
		p := before
		p.Node = name
		if err := s.opts.Pairings.Set(ctx, p); err != nil {
			// Its pairing could not follow: back to its address, with it.
			if _, back := s.opts.Hosts.rename(ctx, h.Cluster, name, h.Name); back == nil {
				_ = s.opts.Pairings.Set(ctx, before)
				return keep("its pairing could not be moved: " + err.Error())
			}
			return x
		}
		_ = s.opts.Pairings.Delete(ctx, h.Cluster, h.Name)
	}
	s.opts.Logger.Info("a host takes its hostname", "cluster", h.Cluster, "from", h.Name, "to", name)
	if s.opts.OnRename != nil {
		s.opts.OnRename(ctx, h.Cluster, h.Name, name)
	}
	return x
}

// CleanupCommand is the command that takes this console's lines off a
// host, to run there as root when it is removed; it makes no authority.
func (s *Service) CleanupCommand(ctx context.Context, cluster, name string) (string, error) {
	if _, err := s.registered(ctx, cluster, name); err != nil {
		return "", err
	}
	return s.cleanup(ctx), nil
}

func (s *Service) cleanup(ctx context.Context) string {
	_ = s.opts.CA.Peek(ctx)
	return asRoot(UnpairScript(s.opts.CA.PublicKey(), s.opts.Console), "221B-CLEANUP")
}

// RemoveHost forgets a host, its pinned key and its pairing, and gives
// the command that takes this console's lines off it.
func (s *Service) RemoveHost(ctx context.Context, cluster, name string) (Host, string, error) {
	h, err := s.registered(ctx, cluster, name)
	if err != nil {
		return Host{}, "", err
	}
	if err := s.opts.Pairings.Delete(ctx, cluster, name); err != nil {
		return Host{}, "", err
	}
	if err := s.opts.Hosts.Delete(ctx, cluster, name); err != nil {
		return Host{}, "", err
	}
	return h, s.cleanup(ctx), nil
}

// stdoutOnly keeps a command's standard output and drops its errors
// (Streams): what a login prints there is no part of the answer.
type stdoutOnly struct{ syncBuffer }

func (*stdoutOnly) Stderr() io.Writer { return io.Discard }

// cause is an error said in other words that still wraps what is behind
// it, for errors.Is.
type cause struct {
	text string
	errs []error
}

func (c cause) Error() string   { return c.text }
func (c cause) Unwrap() []error { return c.errs }

// syncBuffer takes the two streams of a session at once.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
