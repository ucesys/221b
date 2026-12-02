package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/sessions"
	"github.com/ucesys/221b/server/internal/sim"
	tb "github.com/ucesys/221b/server/internal/toolbox"
	"github.com/ucesys/221b/server/internal/watson"
)

// cardEnv is the test console with Watson, whose local cluster takes
// changes. ops and ops2 are SuperAdmins, viewer has no role to change
// anything.
type cardEnv struct {
	srv    *httptest.Server
	ops    *http.Client
	m      *clusters.Manager
	audit  *lockedBuffer
	log    *lockedBuffer
	src    *source
	watson *watson.Service
	url    string
	sim    string
	opts   *Options
}

func cardSetup(t *testing.T, env string, deny map[string]bool, mods ...func(*Options)) *cardEnv {
	t.Helper()
	simSrv := httptest.NewServer(sim.New(sim.Options{Nodes: 3, Pods: 20, Seed: 7}))
	t.Cleanup(simSrv.Close)
	e := &cardEnv{log: &lockedBuffer{}, sim: simSrv.URL}
	var local *source
	srv, ops, m, aud, src, store := multiSetupWith(t, "ops@corp.example", deny, append([]func(*Options){func(o *Options) {
		o.Logger = slog.New(slog.NewTextHandler(e.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
		e.watson = watson.New(watson.Options{Audit: o.Audit, Logger: o.Logger, CheckEvery: 20 * time.Millisecond,
			TwoPerson: func(c watson.Cluster) bool {
				return c.Env == clusters.EnvProduction && o.Settings.Current().WatsonOrDefault().TwoPerson
			},
			ApproveAllMax: func(c watson.Cluster) time.Duration {
				return time.Duration(o.Settings.Current().WatsonOrDefault().ApproveAllMinutes) * time.Minute
			}})
		o.Watson, o.ProxyToken = e.watson, "s3cret"
		e.opts = o
	}}, mods...)...)
	e.srv, e.ops, e.m, e.audit, e.src, e.url = srv, ops, m, aud, src, srv.URL+"/api/v1"
	local = src
	local.restCfg = &rest.Config{Host: simSrv.URL}
	if err := m.SetLocal(context.Background(), clusters.Spec{Name: "Here", Env: env, Mode: clusters.ModeWrite, Server: simSrv.URL, Auth: clusters.AuthInCluster, CA: clusters.CAPEM}, src, store); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go e.watson.Watch(ctx, func(id string) (watson.Cluster, bool) {
		return watson.Cluster{ID: id, Name: "Here", Config: local.restCfg}, true
	})
	return e
}

// ask sends a change, which must make a card, and returns it worked out.
func (e *cardEnv) ask(t *testing.T, c *http.Client, method, path, body string) watsonItem {
	t.Helper()
	r, b := send(t, c, method, e.url+path, body)
	var it watsonItem
	if r.StatusCode != http.StatusAccepted || json.Unmarshal([]byte(b), &it) != nil || it.ID == "" || it.Action == nil {
		t.Fatalf("%s %s: %d %s", method, path, r.StatusCode, b)
	}
	return e.until(t, c, it.ID, func(it watsonItem) bool {
		return it.Status != watson.StatusPending || it.Plan != nil && it.Plan.Ready
	})
}

// get reads a card as a person, and whether they see it.
func (e *cardEnv) get(t *testing.T, c *http.Client, id string) (watsonItem, bool) {
	t.Helper()
	r, b := send(t, c, http.MethodGet, e.url+"/watson/commands/"+id, "")
	var it watsonItem
	if r.StatusCode != http.StatusOK {
		return it, false
	}
	if err := json.Unmarshal([]byte(b), &it); err != nil {
		t.Fatal(err)
	}
	return it, true
}

func (e *cardEnv) until(t *testing.T, c *http.Client, id string, ok func(watsonItem) bool) watsonItem {
	t.Helper()
	var it watsonItem
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if it, _ = e.get(t, c, id); ok(it) {
			return it
		}
	}
	t.Fatalf("the card never got there: %s %q %+v", it.Status, it.Reason, it.Plan)
	return it
}

// approve approves a card and waits for its end.
func (e *cardEnv) approve(t *testing.T, c *http.Client, id string) watsonItem {
	t.Helper()
	if r, b := send(t, c, http.MethodPost, e.url+"/watson/commands/"+id+"/approve", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("approve: %d %s", r.StatusCode, b)
	}
	return e.until(t, c, id, ended)
}

func ended(it watsonItem) bool {
	return !slices.Contains([]string{watson.StatusPending, watson.StatusQueued, watson.StatusRunning, ""}, it.Status)
}

// recorded waits for an event of the audit log.
func (e *cardEnv) recorded(t *testing.T, what string, ok func(audit.Event) bool) audit.Event {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		for _, ev := range auditEvents(t, e.audit.String()) {
			if ok(ev) {
				return ev
			}
		}
	}
	t.Fatalf("no record of %s in %s", what, e.audit.String())
	return audit.Event{}
}

func lines(it watsonItem) string {
	var b strings.Builder
	for _, l := range it.Lines {
		b.WriteString(l.T + "\n")
	}
	return b.String()
}

// secondPerson turns the two-person rule on, for a production cluster.
func (e *cardEnv) secondPerson(t *testing.T, more string) {
	t.Helper()
	if r, b := send(t, e.ops, http.MethodPut, e.url+"/watson/config", `{"twoPerson":true`+more+`}`); r.StatusCode != http.StatusOK {
		t.Fatalf("two-person rule: %d %s", r.StatusCode, b)
	}
}

// NS-01, owner-45: a namespace is asked for with a card, which shows it and
// Kubernetes' dry run, and is made as the person who approves it.
func TestANamespaceIsACard(t *testing.T) {
	e := cardSetup(t, clusters.EnvProduction, nil)
	it := e.ask(t, e.ops, http.MethodPost, "/namespaces", `{"name":"made-here","labels":{"team":"a"}}`)
	if it.Status != watson.StatusPending || it.Action.Kind != watson.KindNamespaceCreate || it.Action.Holds || it.Command != "create namespace made-here" || !it.CanAct || it.Kind != "change" {
		t.Fatalf("the card: %+v", it)
	}
	if it.Plan.DryRunExit != 0 || len(it.Plan.DryRun) != 1 || !strings.Contains(it.Plan.Object, "team: a") || !slices.Contains(it.Plan.Targets, "namespace/made-here") {
		t.Fatalf("the plan: %+v", it.Plan)
	}
	if len(e.src.writes()) != 0 || e.src.Object("namespaces", "", "made-here") != nil {
		t.Fatal("it was made before its approval")
	}
	if r, _ := send(t, e.ops, http.MethodPut, e.url+"/watson/commands/"+it.ID, `{"command":"kubectl get pods"}`); r.StatusCode != http.StatusConflict {
		t.Errorf("edited: %d", r.StatusCode)
	}
	done := e.approve(t, e.ops, it.ID)
	if done.Status != watson.StatusDone || !strings.Contains(lines(done), "namespace/made-here created") || e.src.Object("namespaces", "", "made-here") == nil {
		t.Fatalf("approved: %+v", done)
	}
	e.recorded(t, "the namespace", func(ev audit.Event) bool {
		return ev.Action == ActionNamespaceCreate && ev.Target == "made-here" && ev.Outcome == audit.OutcomeOK && ev.Cluster == clusters.LocalID && ev.Who.Email == "ops@corp.example" &&
			strings.Contains(ev.Detail, `requested_by="Ops"`) && strings.Contains(ev.Detail, "card="+it.ID)
	})
	for _, action := range []string{watson.ActionCommand, watson.ActionApprove, watson.ActionResult} {
		e.recorded(t, action, func(ev audit.Event) bool { return ev.Action == action && ev.Target == watson.KindNamespaceCreate })
	}
	// One that is there, and what is not one, make no card.
	for body, code := range map[string]int{`{"name":"made-here"}`: http.StatusConflict, `{"name":"Bad_Name"}`: http.StatusBadRequest, `{"name":"ok","labels":{"a b":"c"}}`: http.StatusBadRequest} {
		if r, b := send(t, e.ops, http.MethodPost, e.url+"/namespaces", body); r.StatusCode != code {
			t.Errorf("%s: %d %s", body, r.StatusCode, b)
		}
	}

	// With a second person, it is made as them.
	e.secondPerson(t, "")
	ops2, viewer := signIn(t, e.srv, "ops2@corp.example"), signIn(t, e.srv, "viewer@corp.example")
	it = e.ask(t, viewer, http.MethodPost, "/namespaces", `{"name":"asked-for"}`)
	if it.CanAct || it.Waiting == "" {
		t.Fatalf("its own approval: %+v", it)
	}
	if r, _ := send(t, viewer, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", ""); r.StatusCode != http.StatusForbidden {
		t.Fatalf("approved by who asked: %d", r.StatusCode)
	}
	if done := e.approve(t, ops2, it.ID); done.Status != watson.StatusDone {
		t.Fatalf("by the second person: %+v", done)
	}
	if got := e.src.writes(); len(got) != 2 || !strings.HasSuffix(got[0], "ops@corp.example: namespace made-here") || !strings.HasSuffix(got[1], "ops2@corp.example: namespace asked-for") {
		t.Fatalf("written as %v", got)
	}
	e.recorded(t, "who asked and who approved", func(ev audit.Event) bool {
		return ev.Action == ActionNamespaceCreate && ev.Target == "asked-for" && ev.Who.Email == "ops2@corp.example" && strings.Contains(ev.Detail, `requested_by="Viewer"`)
	})

	// One that appears while its card waits lapses it.
	it = e.ask(t, e.ops, http.MethodPost, "/namespaces", `{"name":"elsewhere"}`)
	if err := e.src.CreateNamespace(context.Background(), kube.Person{}, "elsewhere", nil, false); err != nil {
		t.Fatal(err)
	}
	if got := e.until(t, e.ops, it.ID, ended); got.Status != watson.StatusLapsed || !strings.Contains(got.Reason, "there is a namespace elsewhere now") {
		t.Fatalf("appeared meanwhile: %s %q", got.Status, got.Reason)
	}
}

// Kubernetes decides: what it says to who asks is on the card, and what it
// says to who approves ends it, both in the audit log.
func TestKubernetesDecidesANamespace(t *testing.T) {
	e := cardSetup(t, clusters.EnvOther, map[string]bool{"namespaces/": true})
	it := e.ask(t, e.ops, http.MethodPost, "/namespaces", `{"name":"refused"}`)
	if it.Status != watson.StatusPending || it.Plan.DryRunExit != 1 || !strings.Contains(it.Plan.DryRun[0].T, "forbidden") {
		t.Fatalf("the dry run: %+v", it.Plan)
	}
	if done := e.approve(t, e.ops, it.ID); done.Status != watson.StatusFailed || done.Exit != 1 || !strings.Contains(lines(done), "forbidden") {
		t.Fatalf("approved: %+v", done)
	}
	e.recorded(t, "the refusal", func(ev audit.Event) bool {
		return ev.Action == ActionNamespaceCreate && ev.Target == "refused" && ev.Outcome == audit.OutcomeDenied
	})
	if len(e.src.writes()) != 0 {
		t.Fatalf("written: %v", e.src.writes())
	}
}

// A connection made read-only, pointed elsewhere or removed while a card
// waits, or between its approval and its write, gets no write.
func TestACardHoldsToItsConnection(t *testing.T) {
	for name, c := range map[string]struct {
		change func(e *cardEnv)
		status []string
	}{
		"read-only": {func(e *cardEnv) { e.local(clusters.ModeRead, e.src) }, []string{watson.StatusRefused, watson.StatusPending}},
		"elsewhere": {func(e *cardEnv) {
			e.local(clusters.ModeWrite, &source{Source: fake.New("n1"), restCfg: &rest.Config{Host: "https://10.9.9.9:6443"}})
		}, []string{watson.StatusLapsed}},
	} {
		e := cardSetup(t, clusters.EnvOther, nil)
		it := e.ask(t, e.ops, http.MethodPost, "/namespaces", `{"name":"late"}`)
		c.change(e)
		send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", "")
		got, _ := e.get(t, e.ops, it.ID)
		if !slices.Contains(c.status, got.Status) || len(e.src.writes()) != 0 {
			t.Errorf("%s: %s %q, written %v", name, got.Status, got.Reason, e.src.writes())
		}
	}
}

// local changes the local connection.
func (e *cardEnv) local(mode string, src *source) { e.localIn(clusters.EnvOther, mode, src) }

func (e *cardEnv) localIn(env, mode string, src *source) {
	store, _, _ := e.m.Lookup(clusters.LocalID)
	_ = e.m.SetLocal(context.Background(), clusters.Spec{Name: "Here", Env: env, Mode: mode, Server: e.sim, Auth: clusters.AuthInCluster, CA: clusters.CAPEM}, src, store)
}

// itemID is the ID of the card an answer holds.
func itemID(t *testing.T, body string) string {
	t.Helper()
	var it watsonItem
	if err := json.Unmarshal([]byte(body), &it); err != nil || it.ID == "" {
		t.Fatalf("no card in %s", body)
	}
	return it.ID
}

// What waited for approval before owner-45 still does: pairing a
// Kubernetes node, pairing it again and unpairing it are session cards,
// and deleting a Secret or a namespace is a command's. No endpoint deletes
// one.
func TestNodePairingAndDeletionsStayCards(t *testing.T) {
	cfg := tb.Default()
	cfg.SSH.Enabled = true
	ssh := &pairedSSH{}
	var mgr *sessions.Manager
	var srv *Server
	e := cardSetup(t, clusters.EnvOther, nil, func(o *Options) {
		mgr = sessions.New(sessions.Options{Config: cfg, Audit: o.Audit, Logger: slog.New(slog.DiscardHandler)})
		o.Sessions, o.SSH = mgr, ssh
		srv = New(*o)
	})
	viewer := signIn(t, e.srv, "viewer@corp.example")
	pairing := []string{
		`{"tool":"ssh-pair","node":"worker-001","loginUser":"root","port":22}`,
		`{"tool":"ssh-unpair","node":"worker-001"}`,
	}
	for _, paired := range []bool{false, true} {
		if paired {
			ssh.pair("worker-001")
		}
		for _, body := range pairing {
			r, b := send(t, e.ops, http.MethodPost, e.url+"/watson/sessions", body)
			var it watsonItem
			if r.StatusCode != http.StatusAccepted || json.Unmarshal([]byte(b), &it) != nil || it.Session == nil || it.Status != watson.StatusPending {
				t.Errorf("paired %v, %s: %d %s", paired, body, r.StatusCode, b)
			}
			if r, _ := send(t, viewer, http.MethodPost, e.url+"/watson/sessions", body); r.StatusCode != http.StatusForbidden {
				t.Errorf("a Viewer, %s: %d", body, r.StatusCode)
			}
		}
	}
	if list := mgr.List(clusters.LocalID, sessions.Who{Admin: true}); len(list) != 0 {
		t.Errorf("%d sessions opened with no approval", len(list))
	}
	for _, line := range []string{"kubectl delete secret db -n web", "kubectl delete namespace web"} {
		r, b := send(t, e.ops, http.MethodPost, e.url+"/watson/commands", `{"command":"`+line+`","run":true}`)
		var items []watsonItem
		if r.StatusCode != http.StatusAccepted || json.Unmarshal([]byte(b), &items) != nil || len(items) != 1 || items[0].Kind != "change" || items[0].Status != watson.StatusPending {
			t.Errorf("%s: %d %s", line, r.StatusCode, b)
		}
	}
	for _, p := range srv.Patterns() {
		if strings.HasPrefix(p, "DELETE ") && (strings.Contains(p, "/secrets/") || strings.Contains(p, "/namespaces")) {
			t.Errorf("%s deletes one with no card", p)
		}
	}
}

// A card of Watson's own kinds is in the Inbox of those who may approve
// it; whoever asked sees who decides it.
func TestTheInboxSaysWhoDecidesACard(t *testing.T) {
	e, _, _ := factsSetup(t, clusters.EnvProduction)
	e.secondPerson(t, "")
	seedSecret(e.src)
	ops2 := signIn(t, e.srv, "ops2@corp.example")
	for _, c := range []struct{ method, path, body, what, waits string }{
		{http.MethodPost, "/automation/facts", `{}`, "read the facts of n1, n2", waitsSuperAdmin},
		{http.MethodPut, "/secrets/web/db", `{"set":{"password":"` + sentOne + `"}}`, "edit Secret web/db", waitsSecond},
		{http.MethodPost, "/namespaces", `{"name":"more"}`, "create namespace more", waitsSecond},
	} {
		it := e.ask(t, e.ops, c.method, c.path, c.body)
		for who, waits := range map[*http.Client]string{e.ops: c.waits, ops2: ""} {
			_, b := send(t, who, http.MethodGet, e.url+"/admin/approvals", "")
			var got struct{ Items []approvalRow }
			if err := json.Unmarshal([]byte(b), &got); err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(got.Items, func(r approvalRow) bool { return r.ID == it.ID })
			if i < 0 || got.Items[i].What != c.what || got.Items[i].WaitingFor != waits || got.Items[i].State != approvalPending || strings.Contains(b, sentOne) {
				t.Errorf("%s: %s", c.what, b)
			}
		}
	}
}
