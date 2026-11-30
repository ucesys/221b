package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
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
	for who, code := range map[*http.Client]int{e.ops: http.StatusForbidden, viewer: http.StatusNotFound} {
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
			if r, b := send(t, e.ops, http.MethodDelete, e.url+"/hosts/backup-1", ""); r.StatusCode != http.StatusOK {
				t.Fatalf("%d %s", r.StatusCode, b)
			}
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
			send(t, e.ops, http.MethodDelete, e.url+"/hosts/backup-1", "")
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

// Reading a host's key, trusting it, adding and removing a host need no
// card, and each attempt is in the audit log, one that fails too (owner-46).
func TestAHostsOtherActionsAreRecorded(t *testing.T) {
	e := hostsSetup(t, "ops@corp.example")
	e.trusted(t, "backup-1")
	for _, c := range []struct{ method, path, body, action string }{
		{http.MethodPost, "/hosts", `{"name":"n1","address":"10.0.0.9"}`, audit.ActionHostAdd},
		{http.MethodPost, "/hosts", `{"name":"` + sentOne + `!","address":"10.0.0.9"}`, audit.ActionHostAdd},
		{http.MethodPost, "/hosts/none/scan", `{}`, audit.ActionHostScan},
		{http.MethodPost, "/hosts/backup-1/trust", `{"fingerprint":"SHA256:x"}`, audit.ActionHostTrust},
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
