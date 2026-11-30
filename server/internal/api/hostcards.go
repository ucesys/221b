package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/hidden"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/watson"
)

// Pairing hosts outside Kubernetes as a Watson card (owner-45), whatever
// their number and whichever way: with a credential given once, or with
// the setup command run on them by hand. Reading a host's key and pinning
// it come before, with no card, for the person to check what they ask for.
// Nothing else reaches a host before the card is approved, and then only
// while the host is as the card shows it, down to the key it presents. A
// SuperAdmin asks for it and approves it. The credential is a
// nodessh.Credential, held beside the card.

// hostsPairRequest asks to pair hosts. With Setup there is no credential.
type hostsPairRequest struct {
	Hosts []string `json:"hosts"`
	Setup bool     `json:"setup"`
	nodessh.Credential
}

// postHostsPair asks Watson to pair several hosts: one card for them all.
func (s *Server) postHostsPair(w http.ResponseWriter, r *http.Request) {
	s.askPairing(w, r, "", false)
}

// postHostPair asks Watson to pair one host with a credential.
func (s *Server) postHostPair(w http.ResponseWriter, r *http.Request) {
	s.askPairing(w, r, r.PathValue("name"), false)
}

// postHostCheck asks Watson to pair a host whose setup command someone
// ran on it: to log in to it with the console's certificate.
func (s *Server) postHostCheck(w http.ResponseWriter, r *http.Request) {
	s.askPairing(w, r, r.PathValue("name"), true)
}

// askPairing reads what is asked for and makes its card. The body is read
// into one buffer, the credential's values are copied out of it once, and
// nothing of it is in a refusal: a value may be in the wrong place.
func (s *Server) askPairing(w http.ResponseWriter, r *http.Request, one string, setup bool) {
	cluster, ok := s.hostsReady(w, r)
	if !ok {
		return
	}
	in := hostsPairRequest{}
	held := false
	defer func() {
		if !held {
			in.Credential.Clear()
		}
	}()
	// The names asked for are of hosts that are there, or not shown.
	about := "(not named)"
	refuse := func(code int, why string) {
		s.recordHost(r, audit.ActionHostPair, cluster, about, audit.OutcomeFailed, "not asked for: "+why)
		jsonError(w, code, why)
	}
	if !setup {
		if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
			jsonError(w, http.StatusUnsupportedMediaType, "send it as application/json")
			return
		}
		names := []string{"user", "password", "privateKey", "passphrase", "sudoPassword"}
		shape := "{user, password or privateKey, passphrase, sudoPassword}"
		if one == "" {
			names = append(names, "hosts", "setup")
			shape = "{hosts, setup} or {hosts, user, password or privateKey, passphrase, sudoPassword}"
		}
		body, err := hidden.Read(r.Body, r.ContentLength, maxCredentialBody)
		if err == nil {
			err = hidden.Decode(body, &in, names...)
		}
		if err != nil {
			refuse(http.StatusBadRequest, "The request is not valid: send "+shape+" as JSON, at most 32 KiB.")
			return
		}
	}
	if one != "" {
		in.Hosts, in.Setup = []string{one}, setup
	}
	list, err := s.opts.Hosts.Hosts(r.Context(), cluster)
	if err != nil {
		hostError(w, err)
		return
	}
	var targets []watson.HostTarget
	for _, name := range in.Hosts {
		i := slices.IndexFunc(list, func(h nodessh.Host) bool { return h.Name == name })
		if i < 0 {
			refuse(http.StatusNotFound, "There is no such host here: add it first.")
			return
		}
		h := list[i]
		if slices.ContainsFunc(targets, func(t watson.HostTarget) bool { return t.Name == name }) {
			continue
		}
		about = name
		switch {
		case h.HostKey == "":
			refuse(http.StatusBadRequest, "Confirm the key of host "+name+" first: nothing is sent to it before.")
			return
		case h.Mismatch != "":
			refuse(http.StatusConflict, "Host "+name+" shows another key than the one pinned: read its key, check it and trust it again first.")
			return
		}
		targets = append(targets, watson.HostTarget{Name: h.Name, Address: h.Address, Port: h.Port, LoginUser: h.LoginUser, Fingerprint: h.Fingerprint})
	}
	var names []string
	for _, t := range targets {
		names = append(names, t.Name)
	}
	about = someOf(names, "hosts")
	if len(targets) == 0 {
		refuse(http.StatusBadRequest, "Name the hosts to pair.")
		return
	}
	req := watson.HostsRequest{Hosts: targets, Method: watson.PairSetup}
	var v watson.Values
	if in.Setup {
		if in.Credential.Size() > 0 || in.User != "" {
			refuse(http.StatusBadRequest, "With the setup command run by hand there is no credential: give one or the other.")
			return
		}
	} else {
		if err := in.Credential.Check(); err != nil {
			// Its own words, which hold nothing of it.
			refuse(http.StatusBadRequest, upperFirst(strings.TrimPrefix(err.Error(), nodessh.ErrInvalid.Error()+": "))+".")
			return
		}
		req.Method, req.User = watson.PairPassword, in.User
		if len(in.PrivateKey) > 0 {
			req.Method = watson.PairKey
		}
		v = &in.Credential
	}
	held = true
	what := "pair host "
	if len(names) > 1 {
		what = fmt.Sprintf("pair %d hosts: ", len(names))
	}
	s.askCard(w, r, watson.ActionCard{Kind: watson.KindHostPair, Summary: what + about, Needs: watson.NeedsSuperAdmin, Request: req}, v, "Nodes")
}

func targetOf(t watson.HostTarget) nodessh.Target {
	return nodessh.Target{Name: t.Name, Address: t.Address, Port: t.Port, LoginUser: t.LoginUser, Fingerprint: t.Fingerprint}
}

// hostsState is each host as it is now, while it is as the card shows it.
func (s *Server) hostsState(ctx context.Context, cl watson.Cluster, it watson.Item) (string, error) {
	req, err := asRequested[watson.HostsRequest](it)
	if err != nil {
		return "", err
	}
	if off := s.automationOff(); off != "" {
		return "", watson.Changed(off)
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return "", err
	}
	list, err := s.opts.Hosts.Hosts(ctx, cl.ID)
	if err != nil {
		return "", errors.New("the hosts could not be read")
	}
	state := []string{connOf(run)}
	for _, t := range req.Hosts {
		i := slices.IndexFunc(list, func(h nodessh.Host) bool { return h.Name == t.Name })
		switch {
		case i < 0:
			return "", watson.Changed("host " + t.Name + " was removed, or named otherwise.")
		case list[i].Mismatch != "":
			return "", watson.Changed("host " + t.Name + " shows another key than the one pinned.")
		case list[i].Target() != targetOf(t):
			return "", watson.Changed("host " + t.Name + " changed: its address, port, login user or pinned key is not what this card shows.")
		}
		h := list[i]
		state = append(state, h.Name, h.HostKey, h.State, h.PairedBy, fmt.Sprint(h.PairedAt))
	}
	return strings.Join(state, "\x00"), nil
}

func (s *Server) planHosts(ctx context.Context, cl watson.Cluster, it watson.Item, _ watson.Values) watson.ActionPlan {
	req, err := asRequested[watson.HostsRequest](it)
	if err != nil {
		return unplanned(err)
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return unplanned(err)
	}
	state, err := s.hostsState(ctx, cl, it)
	var changed watson.Changed
	if errors.As(err, &changed) {
		return watson.ActionPlan{Refused: upperFirst(string(changed))}
	} else if err != nil {
		return unplanned(err)
	}
	p := watson.ActionPlan{What: "these hosts", State: state, Of: connOf(run)}
	for _, t := range req.Hosts {
		p.Targets = append(p.Targets, "host/"+t.Name)
		p.Impact = append(p.Impact, fmt.Sprintf("%s at %s, port %d: host key %s; the console then logs in as %s.", t.Name, t.Address, t.Port, t.Fingerprint, t.LoginUser))
	}
	if req.Method == watson.PairSetup {
		p.Impact = append(p.Impact, "Logs in to each host with the console's certificate and runs uname -n. Its setup command was run there by hand; no credential is sent.")
	} else {
		p.Impact = append(p.Impact, fmt.Sprintf("Signs in to each host once as %s, with a %s, and runs the pairing there as root: it makes the login user if there is none, has sshd trust the console's certificates for it, and reloads sshd.", req.User, req.Method))
	}
	p.Impact = append(p.Impact, "Nothing is sent to a host before this is approved, and nothing to one that shows another key.")
	return p
}

// runHosts pairs each host in turn, as approved: one that fails says why,
// and the others go on.
func (s *Server) runHosts(ctx context.Context, cl watson.Cluster, it watson.Item, by watson.Who, v watson.Values, say func(kind, text string)) error {
	req, err := asRequested[watson.HostsRequest](it)
	if err != nil {
		return err
	}
	cred, _ := v.(*nodessh.Credential)
	if (req.Method == watson.PairSetup) != (cred == nil) {
		return errKind
	}
	how := "by its setup command, run on it by hand"
	if cred != nil {
		how = fmt.Sprintf("with the account %s and its %s", req.User, req.Method)
	}
	failed := 0
	for i, t := range req.Hosts {
		record := func(action, outcome, name, detail string) {
			s.recordCard(it, by, outcome, action, "host "+name, detail)
		}
		err := ctx.Err()
		if err == nil {
			err = s.pairingStands(cl, it)
		}
		if err != nil {
			// None of the rest is contacted.
			for _, rest := range req.Hosts[i:] {
				record(audit.ActionHostPair, cardOutcome(err), rest.Name, fmt.Sprintf("host %s was not paired: %v", rest.Name, err))
				if i > 0 {
					say("err", rest.Name+": not paired: "+err.Error())
				}
			}
			return err
		}
		h, steps, err := s.pairOne(ctx, cl.ID, t, cred, by.Name)
		for _, step := range steps {
			say("info", t.Name+": "+step)
		}
		if err != nil {
			failed++
			msg := err.Error()
			for _, p := range []error{nodessh.ErrInvalid, nodessh.ErrConflict, nodessh.ErrNoHost} {
				msg = strings.TrimPrefix(msg, p.Error()+": ")
			}
			outcome := audit.OutcomeFailed
			if ctx.Err() != nil {
				outcome = audit.OutcomeStopped
			}
			record(audit.ActionHostPair, outcome, t.Name, fmt.Sprintf("pairing host %s %s failed: %s", t.Name, how, msg))
			say("err", t.Name+": "+msg)
			continue
		}
		record(audit.ActionHostPair, audit.OutcomeOK, h.Name, fmt.Sprintf("host %s paired %s; the console logs in as %s with its certificate", t.Name, how, h.LoginUser))
		said := t.Name + ": paired; the console logs in as " + h.LoginUser
		if h.Name != t.Name {
			record(audit.ActionHostRename, audit.OutcomeOK, h.Name, fmt.Sprintf("host %s, added under its address, takes its hostname %s; its pairing and the lists of nodes that named it follow", t.Name, h.Name))
			said += "; it is called " + h.Name + " now, its hostname"
		}
		say("out", said)
	}
	switch {
	case failed == 0:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return fmt.Errorf("%d of %s could not be paired", failed, plural(len(req.Hosts), "host", "hosts"))
}

// pairingStands says why the next host is not to be contacted: SSH is off
// now, or the cluster's connection or its rules changed.
func (s *Server) pairingStands(cl watson.Cluster, it watson.Item) error {
	if off := s.automationOff(); off != "" {
		return watson.Changed(off)
	}
	_, err := s.cardConn(cl, it.Of())
	return err
}

func (s *Server) pairOne(ctx context.Context, cluster string, t watson.HostTarget, cred *nodessh.Credential, by string) (nodessh.Host, []string, error) {
	within := func(d time.Duration) (context.Context, context.CancelFunc) { return context.WithTimeout(ctx, d) }
	if cred == nil {
		cctx, cancel := within(hostCheckTime)
		defer cancel()
		h, err := s.opts.Hosts.CheckHost(cctx, cluster, targetOf(t), by)
		return h, nil, err
	}
	pctx, cancel := within(hostPairTime)
	defer cancel()
	return s.opts.Hosts.PairHost(pctx, cluster, targetOf(t), cred, by)
}
