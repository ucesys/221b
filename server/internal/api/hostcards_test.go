package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/watson"
)

const credential = `"user":"admin","password":"` + apiBootPassword + `","sudoPassword":"` + apiSudoPassword + `"`

// owner-45: pairing hosts outside Kubernetes always waits for approval,
// whatever their number and whichever way: one card lists them all, with
// each one's address and pinned key. Nothing is sent to a host before, and
// each one's result is on the card.
func TestPairingHostsIsACard(t *testing.T) {
	e := hostsSetup(t, "ops@corp.example", clusters.EnvProduction)
	fp := e.trusted(t, "backup-1", "backup-2", "backup-3")

	// Several, with a credential.
	it := e.ask(t, e.ops, http.MethodPost, "/hosts/pair", `{"hosts":["backup-1","backup-2","backup-1"],`+credential+`}`)
	if it.Status != watson.StatusPending || it.Action.Kind != watson.KindHostPair || it.Action.Needs != watson.NeedsSuperAdmin || !it.Action.Holds || it.Expires.Sub(it.Created) != 30*time.Minute || it.Command != "pair 2 hosts: backup-1, backup-2" {
		t.Fatalf("the card: %+v %+v", it, it.Action)
	}
	if !slices.Equal(it.Plan.Targets, []string{"host/backup-1", "host/backup-2"}) {
		t.Errorf("targets: %v", it.Plan.Targets)
	}
	impact := strings.Join(it.Plan.Impact, "\n")
	for _, want := range []string{"backup-1 at 10.0.0.9, port 22: host key " + fp, "backup-2 at 10.0.0.10, port 22: host key " + fp, "once as admin, with a password", "Nothing is sent to a host before this is approved"} {
		if !strings.Contains(impact, want) {
			t.Errorf("the card does not say %q: %s", want, impact)
		}
	}
	if len(e.spy.all()) != 0 {
		t.Fatalf("a host was contacted before its approval: %v", e.spy.all())
	}
	e.spy.failing(func(_ context.Context, name string, _ *nodessh.Credential) error {
		if name == "backup-1" {
			return errors.New("sudo refused the password: check the sudo password, or run the setup command yourself")
		}
		return nil
	})
	done := e.approve(t, e.ops, it.ID)
	out := lines(done)
	if done.Status != watson.StatusFailed || !strings.Contains(out, "backup-1: sudo refused the password") || !strings.Contains(out, "backup-1: read ••••••") || !strings.Contains(out, "backup-2: paired; the console logs in as root") || !strings.Contains(out, "1 of 2 hosts could not be paired") {
		t.Fatalf("approved: %s\n%s", done.Status, out)
	}
	if got := e.spy.all(); len(got) != 2 || got[0] != "pair backup-1 10.0.0.9:22 root "+fp+" by Ops" || !strings.HasPrefix(got[1], "pair backup-2 10.0.0.10:22") {
		t.Fatalf("contacted: %v", got)
	}
	if e.spy.got[0] != "admin" || e.spy.got[1] != apiBootPassword || e.spy.got[2] != apiSudoPassword {
		t.Fatalf("the pairing got %q", e.spy.got[0])
	}
	if e.spy.held.Size() != 0 || e.watson.Held() != 0 {
		t.Fatal("the credential was not cleared")
	}
	e.recorded(t, "the host that failed", func(ev audit.Event) bool {
		return ev.Action == audit.ActionHostPair && ev.Target == "host backup-1" && ev.Outcome == audit.OutcomeFailed && strings.Contains(ev.Detail, "with the account admin and its password") && strings.Contains(ev.Detail, `requested_by="Ops"`)
	})
	e.recorded(t, "the host that was paired", func(ev audit.Event) bool {
		return ev.Action == audit.ActionHostPair && ev.Target == "host backup-2" && ev.Outcome == audit.OutcomeOK && ev.Who.Email == "ops@corp.example"
	})

	// One, by each endpoint there was, and with its setup command run by
	// hand, which holds nothing.
	e.spy.failing(nil)
	it = e.ask(t, e.ops, http.MethodPost, "/hosts/backup-3/pair", `{`+credential+`}`)
	if it.Command != "pair host backup-3" || !it.Action.Holds {
		t.Errorf("one host: %q %+v", it.Command, it.Action)
	}
	if r, _ := send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/discard", ""); r.StatusCode != http.StatusOK || e.watson.Held() != 0 {
		t.Errorf("discarded: %d, %d held", r.StatusCode, e.watson.Held())
	}
	for _, setup := range []struct{ path, body string }{{"/hosts/backup-3/check", `{}`}, {"/hosts/pair", `{"hosts":["backup-3"],"setup":true}`}} {
		e.spy.failing(nil)
		it = e.ask(t, e.ops, http.MethodPost, setup.path, setup.body)
		if it.Action.Holds || it.Expires.Sub(it.Created) != 10*time.Minute || len(e.spy.all()) != 0 || !strings.Contains(strings.Join(it.Plan.Impact, " "), "no credential is sent") {
			t.Fatalf("%s: %+v, contacted %v", setup.path, it, e.spy.all())
		}
		done = e.approve(t, e.ops, it.ID)
		if got := e.spy.all(); done.Status != watson.StatusDone || !slices.Equal(got, []string{"check backup-3 10.0.0.11:22 by Ops"}) || !strings.Contains(lines(done), "it is called backup-3-own-name now") {
			t.Fatalf("%s: %s %v %s", setup.path, done.Status, got, lines(done))
		}
	}
	e.recorded(t, "the new name", func(ev audit.Event) bool {
		return ev.Action == audit.ActionHostRename && ev.Target == "host backup-3-own-name"
	})

	// A second person is another SuperAdmin, and it is done in their name.
	e.secondPerson(t, "")
	ops2, viewer := signIn(t, e.srv, "ops2@corp.example"), signIn(t, e.srv, "viewer@corp.example")
	e.spy.failing(nil)
	it = e.ask(t, e.ops, http.MethodPost, "/hosts/backup-1/pair", `{`+credential+`}`)
	if it.CanAct || !strings.Contains(it.Waiting, "another SuperAdmin") || it.Expires.Sub(it.Created) != 30*time.Minute {
		t.Errorf("for a second person: %+v", it)
	}
	if _, sees := e.get(t, viewer, it.ID); sees {
		t.Error("a Viewer sees the card")
	}
	for who, code := range map[*http.Client]int{e.ops: http.StatusForbidden, viewer: http.StatusForbidden} {
		if r, _ := send(t, who, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", ""); r.StatusCode != code {
			t.Errorf("approved by the wrong person: %d, want %d", r.StatusCode, code)
		}
	}
	if done = e.approve(t, ops2, it.ID); done.Status != watson.StatusDone || !strings.HasSuffix(e.spy.all()[0], " by Ops Two") {
		t.Fatalf("by the second person: %s %v", done.Status, e.spy.all())
	}
}

// A card for hosts lapses when one of them is not as it shows it any more:
// removed, at another address, another key pinned or shown, paired.
func TestAPairingLapsesWhenAHostChanges(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(t *testing.T, e hostsEnv){
		"removed": func(t *testing.T, e hostsEnv) {
			if it := e.approve(t, e.ops, e.ask(t, e.ops, http.MethodDelete, "/hosts/backup-1", "").ID); it.Status != watson.StatusDone {
				t.Fatalf("%s %q", it.Status, it.Reason)
			}
		},
		"another key waits": func(t *testing.T, e hostsEnv) {
			e.edit(t, "backup-1", func(h *nodessh.Host) { h.Mismatch = "SHA256:another" })
		},
		"another key and address": func(t *testing.T, e hostsEnv) {
			if _, _, err := e.spy.RemoveHost(ctx, clusters.LocalID, "backup-1"); err != nil {
				t.Fatal(err)
			}
			e.trusted(t, "other", "backup-1")
		},
	} {
		e := hostsSetup(t, "ops@corp.example")
		e.trusted(t, "backup-1")
		it := e.ask(t, e.ops, http.MethodPost, "/hosts/pair", `{"hosts":["backup-1"],`+credential+`}`)
		change(t, e)
		got := e.until(t, e.ops, it.ID, ended)
		if got.Status != watson.StatusLapsed || !strings.Contains(got.Reason, "host backup-1") || e.watson.Held() != 0 || len(e.spy.all()) != 0 {
			t.Errorf("%s: %s %q, %d held, contacted %v", name, got.Status, got.Reason, e.watson.Held(), e.spy.all())
		}
	}
}

// Stopped between two hosts, a card contacts none of the rest, and each is
// in the audit log.
func TestAStoppedPairingContactsNoMoreHosts(t *testing.T) {
	for name, stop := range map[string]func(e hostsEnv, id string){
		"stopped": func(e hostsEnv, id string) {
			r, _ := http.NewRequest(http.MethodPost, e.url+"/watson/commands/"+id+"/stop", nil)
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			if resp, err := e.ops.Do(r); err == nil {
				resp.Body.Close()
			}
		},
		"leadership lost": func(e hostsEnv, _ string) { e.watson.StandDown("This replica stopped leading.") },
		"read-only now":   func(e hostsEnv, _ string) { e.local(clusters.ModeRead, e.src) },
	} {
		e := hostsSetup(t, "ops@corp.example")
		e.trusted(t, "backup-1", "backup-2")
		it := e.ask(t, e.ops, http.MethodPost, "/hosts/pair", `{"hosts":["backup-1","backup-2"],`+credential+`}`)
		e.spy.failing(func(context.Context, string, *nodessh.Credential) error {
			stop(e, it.ID)
			return nil
		})
		send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", "")
		got := e.until(t, e.ops, it.ID, ended)
		if calls := e.spy.all(); len(calls) != 1 || e.spy.held.Size() != 0 || got.Status == watson.StatusDone {
			t.Errorf("%s: %s %q, contacted %v", name, got.Status, got.Reason, calls)
		}
		e.recorded(t, name+": the host left out", func(ev audit.Event) bool {
			return ev.Action == audit.ActionHostPair && ev.Target == "host backup-2" && strings.Contains(ev.Detail, "was not paired")
		})
	}
}

// What is not asked for as it must be makes no card, reaches no host, is
// in the audit log, and is never said back.
func TestAPairingNotAskedForRightIsRefused(t *testing.T) {
	e := hostsSetup(t, "ops@corp.example")
	e.trusted(t, "backup-1")
	if code, body := e.do(t, http.MethodPost, "/api/v1/hosts", `{"name":"new-1","address":"10.0.0.50"}`); code != http.StatusCreated {
		t.Fatalf("added: %d %s", code, body)
	}
	for _, c := range []struct {
		path, body string
		code       int
	}{
		{"/hosts/backup-1/pair", `{` + credential, http.StatusBadRequest},
		{"/hosts/backup-1/pair", `{"user":"admin","pasword":"` + apiBootPassword + `"}`, http.StatusBadRequest},
		{"/hosts/backup-1/pair", `{"user":"admin","password":` + apiBootPassword + `}`, http.StatusBadRequest},
		{"/hosts/backup-1/pair", `["` + apiBootPassword + `"]`, http.StatusBadRequest},
		{"/hosts/backup-1/pair", `{"user":"` + apiBootPassword + ` ","password":"x"}`, http.StatusBadRequest},
		{"/hosts/backup-1/pair", `{"user":"admin","privateKey":"` + apiBootPassword + `"}`, http.StatusBadRequest},
		{"/hosts/backup-1/pair", `{"user":"admin"}`, http.StatusBadRequest},
		{"/hosts/backup-1/pair", `{"hosts":["backup-1"],` + credential + `}`, http.StatusBadRequest},
		{"/hosts/pair", `{` + credential + `}`, http.StatusBadRequest},
		{"/hosts/pair", `{"hosts":["backup-1"],"setup":true,` + credential + `}`, http.StatusBadRequest},
		{"/hosts/pair", `{"hosts":["` + apiBootPassword + `"],` + credential + `}`, http.StatusNotFound},
		{"/hosts/pair", `{"hosts":["backup-1","new-1"],` + credential + `}`, http.StatusBadRequest},
		{"/hosts/new-1/pair", `{` + credential + `}`, http.StatusBadRequest},
		{"/hosts/new-1/check", `{}`, http.StatusBadRequest},
		{"/hosts/pair", `{"hosts":["backup-1"],"user":"admin","password":"` + strings.Repeat("x", maxCredentialBody) + `"}`, http.StatusBadRequest},
	} {
		before := strings.Count(e.audit.String(), `"action":"host.pair"`)
		r, b := send(t, e.ops, http.MethodPost, e.url+c.path, c.body)
		if r.StatusCode != c.code || strings.Contains(b, apiBootPassword) || strings.Contains(b, apiSudoPassword) {
			t.Errorf("%s %.80s: %d %s", c.path, c.body, r.StatusCode, b)
		}
		if after := strings.Count(e.audit.String(), `"action":"host.pair"`); after != before+1 {
			t.Errorf("%s %.80s: %d records", c.path, c.body, after-before)
		}
	}
	if len(e.spy.all()) != 0 || e.watson.Held() != 0 {
		t.Fatalf("contacted %v, %d held", e.spy.all(), e.watson.Held())
	}
	for _, out := range []string{e.audit.String(), e.log.String()} {
		if strings.Contains(out, apiBootPassword) || strings.Contains(out, apiSudoPassword) {
			t.Fatalf("a log holds the credential: %s", out)
		}
	}
}

// A host's credential goes to the pairing alone: not to an answer, a
// stream, the history, the Inbox, a backup, the hosts' storage, the audit
// log or the server's log, however the card ends, and through a replica
// that forwards the request.
func TestAHostsCredentialIsNowhere(t *testing.T) {
	approve := func(e hostsEnv, id string) {
		send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+id+"/approve", "")
	}
	for _, c := range []struct {
		name   string
		fail   func(context.Context, string, *nodessh.Credential) error
		end    func(e hostsEnv, id string)
		status string
	}{
		{name: "approved", end: approve, status: watson.StatusDone},
		{name: "failed", fail: func(context.Context, string, *nodessh.Credential) error {
			return errors.New("sudo refused the password")
		}, end: approve, status: watson.StatusFailed},
		{name: "a panic", fail: func(_ context.Context, _ string, cred *nodessh.Credential) error {
			panic(string([]byte(cred.Password)))
		}, end: approve, status: watson.StatusFailed},
		{name: "discarded", end: func(e hostsEnv, id string) {
			send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+id+"/discard", "")
		}, status: watson.StatusDiscarded},
		{name: "the host removed", end: func(e hostsEnv, _ string) {
			_, _, _ = e.spy.RemoveHost(context.Background(), clusters.LocalID, "backup-1")
		}, status: watson.StatusLapsed},
		{name: "signed out", end: func(e hostsEnv, _ string) {
			send(t, e.ops, http.MethodPost, e.srv.URL+"/signout", "")
		}, status: watson.StatusLapsed},
		{name: "leadership lost", end: func(e hostsEnv, _ string) { e.watson.StandDown("This replica stopped leading.") }, status: watson.StatusLapsed},
		{name: "console stopped", end: func(e hostsEnv, _ string) { e.watson.Drain(context.Background(), time.Second) }, status: watson.StatusLapsed},
	} {
		for _, forwarded := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, forwarded %v", c.name, forwarded), func(t *testing.T) {
				t.Parallel()
				e := hostsSetup(t, "ops@corp.example")
				e.trusted(t, "backup-1")
				direct := e.url
				if forwarded {
					follower := *e.opts
					follower.Leader = &testLeader{addr: strings.TrimPrefix(e.srv.URL, "http://")}
					follower.ProxyToken = e.opts.ProxyToken
					fsrv := httptest.NewServer(New(follower))
					defer fsrv.Close()
					e.opts.Watson.SetActionHooks(New(*e.opts).actionHooks())
					e.url = fsrv.URL + "/api/v1"
				}
				e.spy.failing(c.fail)
				window := e.ops
				if c.name == "signed out" {
					window = signIn(t, e.srv, "ops@corp.example")
				}
				stream := e.watchAll(t, window, direct)
				r, answer := send(t, e.ops, http.MethodPost, e.url+"/hosts/pair", `{"hosts":["backup-1"],`+credential+`}`)
				if r.StatusCode != http.StatusAccepted {
					t.Fatalf("asked: %d %s", r.StatusCode, answer)
				}
				id := itemID(t, answer)
				e.until(t, window, id, func(it watsonItem) bool { return it.Plan != nil && it.Plan.Ready })
				outs := []string{answer}
				look := func() {
					for _, path := range []string{"/watson/commands/" + id, "/watson/history?lines=200", "/admin/approvals", "/admin/backup", "/hosts", "/watson", "/automation/fleets"} {
						r, b := send(t, window, http.MethodGet, direct+path, "")
						if r.StatusCode == http.StatusOK && path == "/admin/backup" {
							b = unzip(t, b)
						}
						outs = append(outs, b)
					}
					for _, key := range []string{nodessh.HostsKey, nodessh.PairingsKey} {
						b, _, _ := e.kv.LoadKey(context.Background(), key)
						outs = append(outs, string(b))
					}
				}
				look()
				if e.watson.Held() != 1 {
					t.Fatalf("%d held", e.watson.Held())
				}
				c.end(e, id)
				got := e.until(t, window, id, ended)
				if got.Status != c.status || e.watson.Held() != 0 {
					t.Fatalf("%s %q, want %s; %d held", got.Status, got.Reason, c.status, e.watson.Held())
				}
				look()
				outs = append(outs, stream(), e.audit.String(), e.log.String(), fmt.Sprintf("%+v %#v", e.watson.Get(id), e.watson.Get(id).Action))
				for _, v := range []string{apiBootPassword, apiSudoPassword} {
					for _, bad := range []string{v, strings.TrimRight(base64.StdEncoding.EncodeToString([]byte(v)), "="), fmt.Sprintf("%x", v), strings.Trim(fmt.Sprint([]byte(v)), "[]")} {
						for _, out := range outs {
							if strings.Contains(out, bad) {
								t.Fatalf("the credential (%s) shows: %s", bad, out)
							}
						}
					}
				}
			})
		}
	}
}

// Each attempt to read a host's key, to trust it, to add a host and to
// remove one is in the audit log, one that fails too (owner-46).
func TestAHostsOtherActionsAreRecorded(t *testing.T) {
	e := hostsSetup(t, "ops@corp.example")
	e.trusted(t, "backup-1")
	for _, c := range []struct{ method, path, body, action string }{
		{http.MethodPost, "/hosts", `{"name":"n1","address":"10.0.0.9"}`, audit.ActionHostAdd},
		{http.MethodPost, "/hosts", `{"name":"` + sentOne + `!","address":"10.0.0.9"}`, audit.ActionHostAdd},
		{http.MethodPost, "/hosts/none/scan", `{}`, audit.ActionHostScan},
		{http.MethodPost, "/hosts/backup-1/trust", `{"fingerprint":"SHA256:x"}`, audit.ActionHostTrust},
		{http.MethodPost, "/hosts/none/trust", `{"fingerprint":"SHA256:x"}`, audit.ActionHostTrust},
		{http.MethodDelete, "/hosts/none", "", audit.ActionHostRemove},
	} {
		before := strings.Count(e.audit.String(), `"action":"`+c.action+`"`)
		if code, body := e.do(t, c.method, "/api/v1"+c.path, c.body); code < 400 {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
		if strings.Count(e.audit.String(), `"action":"`+c.action+`"`) != before+1 {
			t.Errorf("%s %s left no record", c.method, c.path)
		}
	}
	if strings.Contains(e.audit.String(), sentOne) {
		t.Error("a name that is not one is in the audit log")
	}
}

// owner-50: trusting a host's key is a card, a new host's and a changed
// one's: nothing is trusted before its approval, the key is read again
// then with no sign-in, and while a changed key waits nothing connects to
// its host, also once the card is discarded.
func TestTrustingAHostsKeyIsACard(t *testing.T) {
	ctx := context.Background()
	e := hostsSetup(t, "ops@corp.example", clusters.EnvProduction)
	k := newKeyHost(t)
	first := k.add(t, e, "backup-1")
	trust := func(fp string) (path, body string) {
		return "/hosts/backup-1/trust", `{"fingerprint":"` + fp + `"}`
	}
	path, body := trust(first)
	it := e.ask(t, e.ops, http.MethodPost, path, body)
	impact := strings.Join(it.Plan.Impact, "\n")
	if it.Status != watson.StatusPending || it.Action.Kind != watson.KindHostTrust || it.Action.Needs != watson.NeedsSuperAdmin || it.Action.Holds || it.Command != "trust the key of host backup-1" || !slices.Equal(it.Plan.Targets, []string{"host/backup-1"}) {
		t.Fatalf("the card: %+v %+v", it, it.Action)
	}
	if want := fmt.Sprintf("backup-1 at 127.0.0.1, port %d: host key %s, trusted once this is approved.", k.port, first); !strings.Contains(impact, want) || !strings.Contains(impact, "It is not signed in to") {
		t.Errorf("the card does not say %q: %s", want, impact)
	}
	if h, _ := e.host(t, "backup-1"); h.HostKey != "" || h.TrustedBy != "" {
		t.Fatalf("trusted before its approval: %+v", h)
	}
	if n, _ := k.contacts(); n != 1 {
		t.Errorf("contacted %d times, and read once", n)
	}
	if strings.Contains(e.audit.String(), `"action":"host.trust"`) {
		t.Error("the audit log says it was trusted")
	}
	done := e.approve(t, e.ops, it.ID)
	if h, _ := e.host(t, "backup-1"); done.Status != watson.StatusDone || h.Fingerprint != first || h.TrustedBy != "Ops" || h.State != nodessh.HostPending || !strings.Contains(lines(done), "pair it from its row") {
		t.Fatalf("approved: %s %s, %+v", done.Status, lines(done), h)
	}
	if n, tried := k.contacts(); n != 2 || tried != 0 {
		t.Errorf("contacted %d times, signed in to %d times", n, tried)
	}
	e.recorded(t, "the key trusted", func(ev audit.Event) bool {
		return ev.Action == audit.ActionHostTrust && ev.Target == "host backup-1" && ev.Outcome == audit.OutcomeOK && ev.Who.Email == "ops@corp.example" &&
			strings.Contains(ev.Detail, "host key "+first+" pinned") && strings.Contains(ev.Detail, `requested_by="Ops"`)
	})

	// A changed key, of a paired host, which is held as the card appears.
	e.edit(t, "backup-1", func(h *nodessh.Host) { h.State = nodessh.HostPaired })
	changed := k.change(t)
	if got := k.scan(t, e, "backup-1"); got != changed {
		t.Fatalf("read %s, not %s", got, changed)
	}
	path, body = trust(changed)
	it = e.ask(t, e.ops, http.MethodPost, path, body)
	if impact = strings.Join(it.Plan.Impact, "\n"); !strings.Contains(impact, "in place of "+first+"; until then nothing connects to it, and after it only once it is paired again") {
		t.Errorf("a changed key's card: %s", impact)
	}
	held := func(when string) {
		t.Helper()
		h, _ := e.host(t, "backup-1")
		if h.Fingerprint != first || h.Mismatch != changed {
			t.Errorf("%s: %+v", when, h)
		}
		if code, err := e.spy.Exec(ctx, clusters.LocalID, "backup-1", "k", "true", false, strings.NewReader(""), io.Discard); err == nil {
			t.Errorf("%s, it is connected to: %d", when, code)
		}
		if code, b := e.do(t, http.MethodPost, "/api/v1/hosts/backup-1/check", ""); code != http.StatusConflict {
			t.Errorf("%s, its pairing is asked for: %d %s", when, code, b)
		}
	}
	held("while it waits")
	if r, _ := send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/discard", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("discarded: %d", r.StatusCode)
	}
	held("once its card is discarded")

	// With another key by the approval, nothing is trusted, and the card
	// ends: read in between, or only as it is approved.
	it = e.ask(t, e.ops, http.MethodPost, path, body)
	third := k.change(t)
	n, _ := k.contacts()
	r, _ := send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", "")
	got := e.until(t, e.ops, it.ID, ended)
	if after, tried := k.contacts(); r.StatusCode != http.StatusOK || got.Status != watson.StatusLapsed || !strings.Contains(got.Reason, "shows another key now") || after != n+1 || tried != 0 {
		t.Fatalf("approved with another key there: %d %s %q, contacted %d times", r.StatusCode, got.Status, got.Reason, after-n)
	}
	held("after another key")
	e.recorded(t, "the key not trusted", func(ev audit.Event) bool {
		return ev.Action == audit.ActionHostTrust && ev.Outcome == audit.OutcomeDenied && strings.Contains(ev.Detail, "shows another key now")
	})
	it = e.ask(t, e.ops, http.MethodPost, path, body)
	if k.scan(t, e, "backup-1") != third {
		t.Fatal("not the third key")
	}
	if got = e.until(t, e.ops, it.ID, ended); got.Status != watson.StatusLapsed || !strings.Contains(got.Reason, "showed another key since") {
		t.Fatalf("another key read meanwhile: %s %q", got.Status, got.Reason)
	}
	held("after another key was read")

	// Only the key it showed can be asked for, and by a SuperAdmin.
	for _, bad := range []string{changed, "", "SHA256:x"} {
		path, body = trust(bad)
		if r, b := send(t, e.ops, http.MethodPost, e.url+path, body); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: %d %s", bad, r.StatusCode, b)
		}
	}

	// The rule of two, and another SuperAdmin's approval, in their name.
	e.secondPerson(t, "")
	ops2, viewer := signIn(t, e.srv, "ops2@corp.example"), signIn(t, e.srv, "viewer@corp.example")
	path, body = trust(third)
	it = e.ask(t, e.ops, http.MethodPost, path, body)
	for who, code := range map[*http.Client]int{e.ops: http.StatusForbidden, viewer: http.StatusForbidden} {
		if r, _ := send(t, who, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", ""); r.StatusCode != code {
			t.Errorf("approved by the wrong person: %d, want %d", r.StatusCode, code)
		}
	}
	if h, _ := e.host(t, "backup-1"); h.Fingerprint != first {
		t.Fatalf("trusted by the wrong person: %+v", h)
	}
	done = e.approve(t, ops2, it.ID)
	if h, _ := e.host(t, "backup-1"); done.Status != watson.StatusDone || h.Fingerprint != third || h.TrustedBy != "Ops Two" || h.State != nodessh.HostPending || h.Mismatch != "" {
		t.Fatalf("by the second person: %s, %+v", done.Status, h)
	}
}

// owner-50: the keys and the pairing of hosts are one card. Its keys are
// trusted as it is approved, before the hosts are signed in to; with one
// host that shows another key, none is trusted or signed in to.
func TestKeysAndPairingAreOneCard(t *testing.T) {
	e := hostsSetup(t, "ops@corp.example")
	a, b := newKeyHost(t), newKeyHost(t)
	keyA, keyB := a.add(t, e, "backup-1"), b.add(t, e, "backup-2")
	trusted := e.trusted(t, "backup-3")
	body := func(how string) string {
		return fmt.Sprintf(`{"hosts":["backup-1","backup-2","backup-3"],"keys":{"backup-1":%q,"backup-2":%q},%s}`, keyA, keyB, how)
	}
	untrusted := func(when string) {
		t.Helper()
		for _, name := range []string{"backup-1", "backup-2"} {
			if h, _ := e.host(t, name); h.HostKey != "" {
				t.Errorf("%s: %s is trusted: %+v", when, name, h)
			}
		}
		if calls := e.spy.all(); len(calls) != 0 {
			t.Errorf("%s: contacted %v", when, calls)
		}
	}
	it := e.ask(t, e.ops, http.MethodPost, "/hosts/pair", body(credential))
	impact := strings.Join(it.Plan.Impact, "\n")
	for _, want := range []string{
		fmt.Sprintf("backup-1 at 127.0.0.1, port %d: host key %s, trusted once this is approved; the console then logs in as root.", a.port, keyA),
		"backup-3 at 10.0.0.9, port 22: host key " + trusted + "; the console then logs in as root.",
		"if a host shows another key then, this card changes nothing",
	} {
		if !strings.Contains(impact, want) {
			t.Errorf("the card does not say %q: %s", want, impact)
		}
	}
	untrusted("before its approval")
	b.change(t)
	send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", "")
	got := e.until(t, e.ops, it.ID, ended)
	if got.Status != watson.StatusLapsed || !strings.Contains(got.Reason, "host backup-2 shows another key now") || e.watson.Held() != 0 {
		t.Fatalf("with another key there: %s %q, %d held", got.Status, got.Reason, e.watson.Held())
	}
	untrusted("with another key there")
	e.recorded(t, "a host of it", func(ev audit.Event) bool {
		return ev.Action == audit.ActionHostPair && ev.Target == "host backup-1" && ev.Outcome == audit.OutcomeDenied && strings.Contains(ev.Detail, "host backup-2 shows another key")
	})

	// By the setup command too, each trusted before it is logged in to.
	keyB = b.scan(t, e, "backup-2")
	for _, how := range []string{credential, `"setup":true`} {
		e.spy.failing(func(_ context.Context, name string, _ *nodessh.Credential) error {
			if h, _ := e.host(t, name); h.HostKey == "" || h.Mismatch != "" {
				return fmt.Errorf("%s is not trusted", name)
			}
			return nil
		})
		done := e.approve(t, e.ops, e.ask(t, e.ops, http.MethodPost, "/hosts/pair", body(how)).ID)
		if done.Status != watson.StatusDone || len(e.spy.all()) != 3 || !strings.Contains(lines(done), "backup-1: its key is trusted") {
			t.Fatalf("%.20s: %s %s, contacted %v", how, done.Status, lines(done), e.spy.all())
		}
		for name, fp := range map[string]string{"backup-1": keyA, "backup-2": keyB} {
			if h, _ := e.host(t, name); h.Fingerprint != fp || h.TrustedBy != "Ops" {
				t.Errorf("%s: %+v", name, h)
			}
		}
		// Again, as for a host that is trusted already.
		keyA, keyB = a.scan(t, e, "backup-1"), b.scan(t, e, "backup-2")
	}
	for _, h := range []*keyHost{a, b} {
		if _, tried := h.contacts(); tried != 0 {
			t.Errorf("a host was signed in to %d times as its key was read", tried)
		}
	}

	// A key that cannot be read again is not trusted, and its host not
	// signed in to; the others go on.
	e.edit(t, "backup-1", func(h *nodessh.Host) { h.HostKey, h.Fingerprint, h.Port = "", "", 1 })
	e.spy.failing(nil)
	done := e.approve(t, e.ops, e.ask(t, e.ops, http.MethodPost, "/hosts/pair", body(credential)).ID)
	if h, _ := e.host(t, "backup-1"); done.Status != watson.StatusFailed || h.HostKey != "" || len(e.spy.all()) != 2 || !strings.Contains(lines(done), "backup-1: not paired, and its key is not trusted: could not reach") {
		t.Fatalf("not reached: %s %s, contacted %v, %+v", done.Status, lines(done), e.spy.all(), h)
	}

	// Only the keys they showed, and those of hosts it pairs.
	e.spy.failing(nil)
	for _, bad := range []string{
		`{"hosts":["backup-2"],"keys":{"backup-2":"SHA256:x"},` + credential + `}`,
		`{"hosts":["backup-2"],"keys":{"backup-2":""},` + credential + `}`,
		`{"hosts":["backup-3"],"keys":{"backup-3":"` + trusted + `"},` + credential + `}`,
		`{"hosts":["backup-3"],"keys":{"backup-2":"` + keyB + `"},` + credential + `}`,
		`{"hosts":["backup-2"],"keys":["` + apiBootPassword + `"],` + credential + `}`,
		`{"hosts":["backup-2"],"keys":{"` + apiBootPassword + `":"` + apiBootPassword + `"},` + credential + `}`,
	} {
		if r, out := send(t, e.ops, http.MethodPost, e.url+"/hosts/pair", bad); r.StatusCode != http.StatusBadRequest || strings.Contains(out, apiBootPassword) {
			t.Errorf("%.60s: %d %s", bad, r.StatusCode, out)
		}
	}
	if len(e.spy.all()) != 0 || e.watson.Held() != 0 {
		t.Fatalf("contacted %v, %d held", e.spy.all(), e.watson.Held())
	}
}

// owner-50: removing a host is a card, which contacts nothing, and gives
// the cleanup command once it is removed. It lapses when the host is not
// as it shows it. A read-only connection takes it; one whose roles are
// refused does not.
func TestRemovingAHostIsACard(t *testing.T) {
	e := hostsSetup(t, "ops@corp.example", clusters.EnvProduction)
	fp := e.trusted(t, "backup-1", "backup-2")
	it := e.ask(t, e.ops, http.MethodDelete, "/hosts/backup-1", "")
	impact := strings.Join(it.Plan.Impact, "\n")
	if it.Status != watson.StatusPending || it.Action.Kind != watson.KindHostRemove || it.Action.Needs != watson.NeedsSuperAdmin || it.Action.Holds || it.Command != "remove host backup-1" ||
		!strings.Contains(impact, "host backup-1 at 10.0.0.9, port 22 (pending, host key "+fp+")") || !strings.Contains(impact, "Contacts nothing") {
		t.Fatalf("the card: %+v %+v %s", it, it.Action, impact)
	}
	if _, there := e.host(t, "backup-1"); !there || strings.Contains(e.audit.String(), `"action":"host.remove"`) {
		t.Fatal("it was removed before its approval")
	}
	// Reading its key meanwhile, or a mark on it, changes nothing of it.
	e.edit(t, "backup-1", func(h *nodessh.Host) { h.Offered, h.Mismatch = "x", "SHA256:another" })
	done := e.approve(t, e.ops, it.ID)
	if _, there := e.host(t, "backup-1"); there || done.Status != watson.StatusDone || !strings.Contains(lines(done), "221B-CLEANUP") {
		t.Fatalf("approved: %s %s", done.Status, lines(done))
	}
	e.recorded(t, "the host removed", func(ev audit.Event) bool {
		return ev.Action == audit.ActionHostRemove && ev.Target == "host backup-1" && ev.Outcome == audit.OutcomeOK && ev.Who.Email == "ops@corp.example" && strings.Contains(ev.Detail, `requested_by="Ops"`)
	})

	// Another host of that name is not the one on the card.
	it = e.ask(t, e.ops, http.MethodDelete, "/hosts/backup-2", "")
	e.edit(t, "backup-2", func(h *nodessh.Host) { h.Address = "10.0.0.99" })
	if got := e.until(t, e.ops, it.ID, ended); got.Status != watson.StatusLapsed || !strings.Contains(got.Reason, "host backup-2 changed") {
		t.Errorf("at another address: %s %q", got.Status, got.Reason)
	}
	it = e.ask(t, e.ops, http.MethodDelete, "/hosts/backup-2", "")
	e.edit(t, "backup-2", func(h *nodessh.Host) { h.State = nodessh.HostPaired })
	if got := e.until(t, e.ops, it.ID, ended); got.Status != watson.StatusLapsed {
		t.Errorf("paired since: %s %q", got.Status, got.Reason)
	}

	// On a read-only connection it needs its approval all the same, by the
	// second person where there is one, and contacts nothing.
	e.secondPerson(t, "")
	ops2 := signIn(t, e.srv, "ops2@corp.example")
	e.localIn(clusters.EnvProduction, clusters.ModeRead, e.src)
	it = e.ask(t, e.ops, http.MethodDelete, "/hosts/backup-2", "")
	if r, _ := send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", ""); r.StatusCode != http.StatusForbidden {
		t.Errorf("approved by who asked: %d", r.StatusCode)
	}
	if _, there := e.host(t, "backup-2"); !there {
		t.Fatal("removed with no approval")
	}
	if done = e.approve(t, ops2, it.ID); done.Status != watson.StatusDone {
		t.Fatalf("on a read-only connection: %s %q", done.Status, done.Reason)
	}
	if _, there := e.host(t, "backup-2"); there || len(e.spy.all()) != 0 {
		t.Fatalf("it is there: %v, contacted %v", there, e.spy.all())
	}
}
