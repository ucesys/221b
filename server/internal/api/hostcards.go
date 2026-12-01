package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/hidden"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/watson"
)

// Trusting the key of a host outside Kubernetes, pairing hosts and
// removing one as Watson cards (owner-45, owner-50). Reading a host's key
// comes before, with no card, for the person to check what they ask for.
//
// Pairing is one card whatever the number of hosts and whichever way: with
// a credential given once, or with the setup command run on them by hand.
// It can trust their keys too. A key is trusted only when its card is
// approved, and only if the host still shows it: it is read again then,
// with no sign-in. While another key than the pinned one waits, nothing
// connects to its host. Nothing else reaches a host before its card is
// approved, and then only while it is as the card shows it, down to the
// key it presents. Removing a host contacts nothing. A SuperAdmin asks for
// each card and approves it. The credential is a nodessh.Credential, held
// beside the card.

// hostsPairRequest asks to pair hosts. With Setup there is no credential.
// Keys are the keys to trust with the same card: by host, the fingerprint
// the person checked of the key it showed.
type hostsPairRequest struct {
	Hosts []string          `json:"hosts"`
	Setup bool              `json:"setup"`
	Keys  map[string]string `json:"keys"`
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
			names = append(names, "hosts", "setup", "keys")
			shape = "{hosts, setup} or {hosts, user, password or privateKey, passphrase, sudoPassword}, and keys ({host: fingerprint}) to trust"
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
		t := hostTarget(h)
		fp, trust := in.Keys[name]
		switch {
		case trust && !showed(h, fp):
			refuse(http.StatusBadRequest, "The fingerprint given for host "+name+" is not of the key it showed last: read its key again, and check it.")
			return
		case trust:
			t.Fingerprint, t.Trust = h.OfferedFingerprint(), true
		case h.HostKey == "":
			refuse(http.StatusBadRequest, "Confirm the key of host "+name+" first, or with the pairing (keys): nothing is sent to it before.")
			return
		case h.Mismatch != "":
			refuse(http.StatusConflict, "The key of host "+name+" waits for an approval: read it, check it and trust it again first, or with the pairing (keys).")
			return
		}
		targets = append(targets, t)
	}
	for name := range in.Keys {
		if !slices.ContainsFunc(targets, func(t watson.HostTarget) bool { return t.Name == name }) {
			refuse(http.StatusBadRequest, "The keys to trust are those of the hosts to pair: one is of another host.")
			return
		}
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

// postHostTrust asks Watson to trust the key a host showed, whose
// fingerprint the person checked.
func (s *Server) postHostTrust(w http.ResponseWriter, r *http.Request) {
	cluster, ok := s.hostsReady(w, r)
	if !ok {
		return
	}
	var in struct {
		Fingerprint string `json:"fingerprint"`
	}
	if !decodeAutomation(w, r, &in) {
		return
	}
	h, ok := s.askedHost(w, r, audit.ActionHostTrust, cluster)
	if !ok {
		return
	}
	why := ""
	switch {
	case h.Offered == "":
		why = "Read the host's key first."
	case !showed(h, in.Fingerprint):
		why = "The fingerprint is not the one the host showed; read its key again."
	}
	if why != "" {
		s.recordHost(r, audit.ActionHostTrust, cluster, h.Name, audit.OutcomeFailed, "not asked for: "+why)
		jsonError(w, http.StatusBadRequest, why)
		return
	}
	t := hostTarget(h)
	t.Fingerprint, t.Trust = h.OfferedFingerprint(), true
	s.askCard(w, r, watson.ActionCard{Kind: watson.KindHostTrust, Summary: "trust the key of host " + h.Name, Needs: watson.NeedsSuperAdmin,
		Request: watson.HostsRequest{Hosts: []watson.HostTarget{t}}}, nil, "Nodes")
}

// deleteHost asks Watson to remove a host.
func (s *Server) deleteHost(w http.ResponseWriter, r *http.Request) {
	cluster, ok := s.hostsReady(w, r)
	if !ok {
		return
	}
	h, ok := s.askedHost(w, r, audit.ActionHostRemove, cluster)
	if !ok {
		return
	}
	s.askCard(w, r, watson.ActionCard{Kind: watson.KindHostRemove, Summary: "remove host " + h.Name, Needs: watson.NeedsSuperAdmin,
		Request: watson.HostsRequest{Hosts: []watson.HostTarget{hostTarget(h)}}}, nil, "Nodes")
}

// askedHost is the host a request names, which must be here.
func (s *Server) askedHost(w http.ResponseWriter, r *http.Request, action, cluster string) (nodessh.Host, bool) {
	name := r.PathValue("name")
	list, err := s.opts.Hosts.Hosts(r.Context(), cluster)
	if err == nil {
		if h := hostOf(list, name); h != nil {
			return *h, true
		}
		err = fmt.Errorf("%w: %s", nodessh.ErrNoHost, name)
	}
	s.hostFailed(w, r, action, cluster, name, "asking about", err)
	return nodessh.Host{}, false
}

func hostOf(list []nodessh.Host, name string) *nodessh.Host {
	if i := slices.IndexFunc(list, func(h nodessh.Host) bool { return h.Name == name }); i >= 0 {
		return &list[i]
	}
	return nil
}

// showed says whether a fingerprint is of the key the host showed when its
// key was last read.
func showed(h nodessh.Host, fingerprint string) bool {
	fp := h.OfferedFingerprint()
	return fp != "" && fp == strings.TrimSpace(fingerprint)
}

// hostTarget is a host as a card shows it, with its pinned key.
func hostTarget(h nodessh.Host) watson.HostTarget {
	return watson.HostTarget{Name: h.Name, Address: h.Address, Port: h.Port, LoginUser: h.LoginUser, Fingerprint: h.Fingerprint}
}

func targetOf(t watson.HostTarget) nodessh.Target {
	return nodessh.Target{Name: t.Name, Address: t.Address, Port: t.Port, LoginUser: t.LoginUser, Fingerprint: t.Fingerprint}
}

// hostChanged says why a host is not as its card shows it any more, or "".
func hostChanged(h *nodessh.Host, t watson.HostTarget) string {
	switch {
	case h == nil:
		return "host " + t.Name + " was removed, or named otherwise."
	case t.Trust && !showed(*h, t.Fingerprint):
		return "host " + t.Name + " showed another key since, or its key has to be read again."
	case h.Address != t.Address || h.Port != t.Port || h.LoginUser != t.LoginUser || !t.Trust && h.Fingerprint != t.Fingerprint:
		return "host " + t.Name + " changed: its address, port, login user or pinned key is not what this card shows."
	}
	return ""
}

// hostState is all of a host that a card depends on.
func hostState(h nodessh.Host) []string {
	return []string{h.Name, h.HostKey, h.Offered, h.Mismatch, h.State, h.PairedBy, fmt.Sprint(h.PairedAt), fmt.Sprint(h.AddedAt.UTC())}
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
		h := hostOf(list, t.Name)
		if why := hostChanged(h, t); why != "" {
			return "", watson.Changed(why)
		}
		if h.Mismatch != "" && !t.Trust {
			return "", watson.Changed("the key of host " + t.Name + " waits for an approval.")
		}
		state = append(state, hostState(*h)...)
	}
	return strings.Join(state, "\x00"), nil
}

// planHosts works out a card that pairs hosts, or trusts a host's key. A
// host whose changed key it is to trust is held first, so nothing connects
// to it while the card waits; only then is the card ready to be approved.
func (s *Server) planHosts(ctx context.Context, cl watson.Cluster, it watson.Item, _ watson.Values) watson.ActionPlan {
	req, err := asRequested[watson.HostsRequest](it)
	if err != nil {
		return unplanned(err)
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return unplanned(err)
	}
	before, err := s.opts.Hosts.Hosts(ctx, cl.ID)
	if err != nil {
		return unplanned(errors.New("the hosts could not be read"))
	}
	for _, t := range req.Hosts {
		if t.Trust {
			if err := s.opts.Hosts.HoldHost(ctx, cl.ID, targetOf(t)); err != nil {
				return unplanned(errors.New(hostWhy(err)))
			}
		}
	}
	state, err := s.hostsState(ctx, cl, it)
	var changed watson.Changed
	if errors.As(err, &changed) {
		return watson.ActionPlan{Refused: upperFirst(string(changed))}
	} else if err != nil {
		return unplanned(err)
	}
	pairs, trusts := it.Action.Kind == watson.KindHostPair, false
	p := watson.ActionPlan{What: "these hosts", State: state, Of: connOf(run)}
	if !pairs {
		p.What = "this host"
	}
	for _, t := range req.Hosts {
		line := fmt.Sprintf("%s at %s, port %d: host key %s", t.Name, t.Address, t.Port, t.Fingerprint)
		if t.Trust {
			trusts = true
			line += ", trusted once this is approved"
			if h := hostOf(before, t.Name); h != nil && h.HostKey != "" && h.Fingerprint != t.Fingerprint {
				line += ", in place of " + h.Fingerprint + "; until then nothing connects to it"
				if !pairs && h.State == nodessh.HostPaired {
					line += ", and after it only once it is paired again"
				}
			}
		}
		if pairs {
			line += "; the console then logs in as " + t.LoginUser
		}
		p.Targets = append(p.Targets, "host/"+t.Name)
		p.Impact = append(p.Impact, line+".")
	}
	if trusts {
		p.Impact = append(p.Impact, "Reads the key again first, with no sign-in: if a host shows another key then, this card changes nothing.")
	}
	switch {
	case !pairs:
		p.Impact = append(p.Impact, "From then on, the host is refused whenever it shows another key. It is not signed in to.")
		return p
	case req.Method == watson.PairSetup:
		p.Impact = append(p.Impact, "Logs in to each host with the console's certificate and runs uname -n. Its setup command was run there by hand; no credential is sent.")
	default:
		p.Impact = append(p.Impact, fmt.Sprintf("Signs in to each host once as %s, with a %s, and runs the pairing there as root: it makes the login user if there is none, has sshd trust the console's certificates for it, and reloads sshd.", req.User, req.Method))
	}
	p.Impact = append(p.Impact, "Nothing is sent to a host before this is approved, and nothing to one that shows another key.")
	return p
}

// hostWhy is an error of the hosts' service in the words it has, without
// the kind of error it is.
func hostWhy(err error) string {
	msg := err.Error()
	for _, p := range []error{nodessh.ErrInvalid, nodessh.ErrConflict, nodessh.ErrNoHost} {
		msg = strings.TrimPrefix(msg, p.Error()+": ")
	}
	return msg
}

// keyReads is how many hosts' keys are read at once.
const keyReads = 8

// keysShown reads again the key of each host a card is to trust, before
// any host is touched: it returns the first that shows another key, and
// that error. A host that does not answer is left to its own turn.
func (s *Server) keysShown(ctx context.Context, cluster string, hosts []watson.HostTarget) (string, error) {
	errs := make([]error, len(hosts))
	sem := make(chan struct{}, keyReads)
	var wg sync.WaitGroup
	for i, t := range hosts {
		if !t.Trust {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			kctx, cancel := context.WithTimeout(ctx, hostScanTime)
			defer cancel()
			errs[i] = s.opts.Hosts.CheckKey(kctx, cluster, targetOf(t))
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if errors.Is(err, nodessh.ErrOtherKey) {
			return hosts[i].Name, watson.Changed(hostWhy(err) + ".")
		}
	}
	return "", nil
}

// trustOne trusts a host's key as its card was approved, and records it.
func (s *Server) trustOne(ctx context.Context, cl watson.Cluster, it watson.Item, t watson.HostTarget, by watson.Who) (nodessh.Host, error) {
	tctx, cancel := context.WithTimeout(ctx, hostScanTime)
	defer cancel()
	h, again, err := s.opts.Hosts.TrustHost(tctx, cl.ID, targetOf(t), by.Name)
	if err != nil {
		outcome := audit.OutcomeFailed
		switch {
		case errors.Is(err, nodessh.ErrOtherKey):
			outcome = audit.OutcomeDenied
		case ctx.Err() != nil:
			outcome = audit.OutcomeStopped
		}
		s.recordCard(it, by, outcome, audit.ActionHostTrust, "host "+t.Name, fmt.Sprintf("trusting the key of host %s failed: %s", t.Name, hostWhy(err)))
		return h, err
	}
	what := "trusted"
	if again {
		what = "trusted again"
	}
	if h.State != nodessh.HostPaired {
		what += ", to be paired"
	}
	s.recordCard(it, by, audit.OutcomeOK, audit.ActionHostTrust, "host "+h.Name, fmt.Sprintf("host %s %s: host key %s pinned", h.Name, what, h.Fingerprint))
	return h, nil
}

// runHostTrust trusts a host's key, as approved.
func (s *Server) runHostTrust(ctx context.Context, cl watson.Cluster, it watson.Item, by watson.Who, _ watson.Values, say func(kind, text string)) error {
	req, err := asRequested[watson.HostsRequest](it)
	if err != nil {
		return err
	}
	if len(req.Hosts) != 1 || !req.Hosts[0].Trust {
		return errKind
	}
	t := req.Hosts[0]
	if err := s.pairingStands(cl, it); err != nil {
		s.recordCard(it, by, cardOutcome(err), audit.ActionHostTrust, "host "+t.Name, fmt.Sprintf("the key of host %s was not trusted: %v", t.Name, err))
		return err
	}
	h, err := s.trustOne(ctx, cl, it, t, by)
	switch {
	case errors.Is(err, nodessh.ErrOtherKey):
		return watson.Changed(upperFirst(hostWhy(err)) + ".")
	case ctx.Err() != nil && err != nil:
		return ctx.Err()
	case err != nil:
		return errors.New(hostWhy(err))
	}
	if h.State == nodessh.HostPaired {
		say("out", t.Name+": its key is trusted, the one it was paired with, so it stays paired")
	} else {
		say("out", t.Name+": its key is trusted; pair it from its row on the Nodes tab")
	}
	return nil
}

// hostRemoveState is the host as it is now, while it is as the card shows
// it. Its key may wait for an approval, or have changed: it is not
// contacted.
func (s *Server) hostRemoveState(ctx context.Context, cl watson.Cluster, it watson.Item) (string, error) {
	_, state, err := s.hostToRemove(ctx, cl, it)
	return state, err
}

func (s *Server) hostToRemove(ctx context.Context, cl watson.Cluster, it watson.Item) (h nodessh.Host, state string, err error) {
	req, err := asRequested[watson.HostsRequest](it)
	if err != nil {
		return h, "", err
	}
	if len(req.Hosts) != 1 {
		return h, "", errKind
	}
	if off := s.automationOff(); off != "" {
		return h, "", watson.Changed(off)
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return h, "", err
	}
	list, err := s.opts.Hosts.Hosts(ctx, cl.ID)
	if err != nil {
		return h, "", errors.New("the hosts could not be read")
	}
	t := req.Hosts[0]
	found := hostOf(list, t.Name)
	if why := hostChanged(found, t); why != "" {
		return h, "", watson.Changed(why)
	}
	// Not the key it offered or the mark on it: reading its key, or a
	// connection that sees another, changes nothing of what is removed.
	return *found, strings.Join([]string{connOf(run), found.Name, found.HostKey, found.State, found.PairedBy, fmt.Sprint(found.PairedAt), fmt.Sprint(found.AddedAt.UTC())}, "\x00"), nil
}

func (s *Server) planHostRemove(ctx context.Context, cl watson.Cluster, it watson.Item, _ watson.Values) watson.ActionPlan {
	run, err := s.waitingConn(cl)
	if err != nil {
		return unplanned(err)
	}
	h, state, err := s.hostToRemove(ctx, cl, it)
	var changed watson.Changed
	if errors.As(err, &changed) {
		return watson.ActionPlan{Refused: upperFirst(string(changed))}
	} else if err != nil {
		return unplanned(err)
	}
	key := "no key trusted"
	if h.Fingerprint != "" {
		key = "host key " + h.Fingerprint
	}
	return watson.ActionPlan{What: "this host", State: state, Of: connOf(run), Targets: []string{"host/" + h.Name}, Impact: []string{
		fmt.Sprintf("Removes host %s at %s, port %d (%s, %s), with its pinned key and its pairing: Automation stops reaching it.", h.Name, h.Address, h.Port, h.State, key),
		"Contacts nothing. The console's lines stay on the host until the cleanup command is run there by hand: this card gives it once the host is removed.",
	}}
}

// runHostRemove removes a host, as approved, and gives the command that
// takes the console's lines off it.
func (s *Server) runHostRemove(ctx context.Context, cl watson.Cluster, it watson.Item, by watson.Who, _ watson.Values, say func(kind, text string)) error {
	_, err := s.cardConn(cl, it)
	var h nodessh.Host
	if err == nil {
		h, _, err = s.hostToRemove(ctx, cl, it)
	}
	name := h.Name
	if err != nil {
		if req, rerr := asRequested[watson.HostsRequest](it); rerr == nil && len(req.Hosts) == 1 {
			name = req.Hosts[0].Name
		}
		s.recordCard(it, by, cardOutcome(err), audit.ActionHostRemove, "host "+name, fmt.Sprintf("host %s was not removed: %v", name, err))
		return err
	}
	h, cleanup, err := s.opts.Hosts.RemoveHost(ctx, cl.ID, name)
	if err != nil {
		s.recordCard(it, by, audit.OutcomeFailed, audit.ActionHostRemove, "host "+name, fmt.Sprintf("removing host %s failed: %s", name, hostWhy(err)))
		return errors.New(hostWhy(err))
	}
	s.recordCard(it, by, audit.OutcomeOK, audit.ActionHostRemove, "host "+h.Name, fmt.Sprintf("host %s removed, with its pinned key and pairing (was %s)", h.Name, h.State))
	say("out", h.Name+": removed. To take the console's lines off the host too, run this there as root:")
	for _, line := range strings.Split(strings.TrimRight(cleanup, "\n"), "\n") {
		say("out", line)
	}
	return nil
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
	record := func(action, outcome, name, detail string) {
		s.recordCard(it, by, outcome, action, "host "+name, detail)
	}
	if err := s.pairingStands(cl, it); err == nil {
		// Before any host is touched: one that shows another key ends the
		// card, with none trusted or paired.
		other, err := s.keysShown(ctx, cl.ID, req.Hosts)
		if err != nil {
			for _, t := range req.Hosts {
				why := "host " + other + " shows another key"
				record(audit.ActionHostPair, audit.OutcomeDenied, t.Name, fmt.Sprintf("host %s was not paired, nor its key trusted: %s", t.Name, why))
			}
			return err
		}
	}
	failed := 0
	for i, t := range req.Hosts {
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
		if t.Trust {
			if _, err := s.trustOne(ctx, cl, it, t, by); err != nil {
				failed++
				msg := hostWhy(err)
				record(audit.ActionHostPair, audit.OutcomeFailed, t.Name, fmt.Sprintf("host %s was not paired: its key was not trusted", t.Name))
				say("err", t.Name+": not paired, and its key is not trusted: "+msg)
				continue
			}
			say("info", t.Name+": its key is trusted")
		}
		h, steps, err := s.pairOne(ctx, cl.ID, t, cred, by.Name)
		for _, step := range steps {
			say("info", t.Name+": "+step)
		}
		if err != nil {
			failed++
			msg := hostWhy(err)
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

// pairingStands says why the next host, or the one whose key is to be
// trusted, is not to be contacted: SSH is off
// now, or the cluster's connection or its rules changed.
func (s *Server) pairingStands(cl watson.Cluster, it watson.Item) error {
	if off := s.automationOff(); off != "" {
		return watson.Changed(off)
	}
	_, err := s.cardConn(cl, it)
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
