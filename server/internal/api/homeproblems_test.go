package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ucesys/221b/server/internal/metrics"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/home"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/timeline"
	"github.com/ucesys/221b/server/internal/views"
)

// --- Home's rows (HM-06 to HM-11) ---

// askHome reads Home's rows, and the body.
func askHome(t *testing.T, c *http.Client, base string) (homeAnswer, string) {
	t.Helper()
	r, b := send(t, c, http.MethodGet, base+"/api/v1/home?attention=1", "")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("home %d %s", r.StatusCode, b)
	}
	var out struct {
		Attention *homeAnswer `json:"attention"`
	}
	if err := json.Unmarshal([]byte(b), &out); err != nil || out.Attention == nil {
		t.Fatalf("home %v %s", err, b)
	}
	return *out.Attention, b
}

func rowTitles(a homeAnswer) []string {
	out := []string{}
	for _, p := range a.Problems {
		out = append(out, p.Title)
	}
	return out
}

func homeRow(t *testing.T, a homeAnswer, title string) home.Problem {
	t.Helper()
	for _, p := range a.Problems {
		if p.Title == title {
			return p
		}
	}
	t.Fatalf("no row %q: %q", title, rowTitles(a))
	return home.Problem{}
}

func unreadOf(a homeAnswer) []string {
	out := []string{}
	for _, u := range a.Unread {
		out = append(out, strings.TrimSpace(u.What+" "+u.Cluster))
	}
	return out
}

// homeWorld is a console with cases and four people: Sam a SuperAdmin, Sue
// a SuperViewer, Adam an Admin of web and Vera a Viewer of it. The fake
// Kubernetes refuses everyone what deny says.
type homeWorld struct {
	srv   *httptest.Server
	local *source
	store *live.Store
	cases *casework.Service
	jobs  *jobs.Service
}

func newHomeWorld(t *testing.T, deny map[string]bool, mods ...func(*Options)) homeWorld {
	t.Helper()
	hash := testHash()
	log := audit.New(audit.Options{Out: io.Discard})
	svc, err := auth.New(auth.Config{
		Mode: auth.ModeLocal,
		Local: []auth.LocalUser{
			{Username: "vera", Name: "Vera", Groups: []string{"web-readers"}, PasswordHash: hash},
			{Username: "adam", Name: "Adam", Groups: []string{"web-ops"}, PasswordHash: hash},
			{Username: "sue", Name: "Sue", Roles: []string{"superViewer"}, PasswordHash: hash},
			{Username: "sam", Name: "Sam", Roles: []string{"superAdmin"}, PasswordHash: hash},
		},
		LocalGroups: []auth.LocalGroup{{Name: "web-readers", Role: roles.Viewer, Namespaces: []string{"web"}}, {Name: "web-ops", Role: roles.Admin, Namespaces: []string{"web"}}},
		SessionIdle: 30 * time.Minute,
		SessionMax:  2 * time.Hour,
	}, quietLog(), log, nil)
	if err != nil {
		t.Fatal(err)
	}
	kinds := jobs.NewRegistry()
	js := jobs.New(jobs.Options{Kinds: kinds, Logger: quietLog()})
	t.Cleanup(js.Stop)
	cw := casework.New(casework.Options{Jobs: js, Logger: quietLog(), Audit: log})
	t.Cleanup(cw.Stop)
	kinds.Register(cw.Kind())
	all := append([]func(*Options){func(o *Options) {
		o.Auth, o.Jobs, o.Casework, o.CardRoles = svc, js, cw, []roles.ID{roles.Admin}
	}}, mods...)
	srv, _, _, _, local, store := multiSetupWith(t, "sam", deny, all...)
	return homeWorld{srv, local, store, cw, js}
}

// seen has the console look at the cluster again.
func (w homeWorld) seen() {
	ch := everything()
	ch.Mark(live.ViewAlerts, kube.AllRows)
	w.store.Notify(ch)
	w.store.Process()
}

func (w homeWorld) nodeDown(name string) {
	w.local.Update("nodes", "", name, func(o runtime.Object) {
		o.(*corev1.Node).Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionUnknown, LastTransitionTime: metav1.Now()}}
	})
	w.seen()
}

// crash has a pod crash-loop.
func (w homeWorld) crash(ns, name string) {
	w.local.Update("pods", ns, name, func(o runtime.Object) {
		p := o.(*corev1.Pod)
		p.Status.Phase = corev1.PodRunning
		p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "app", RestartCount: 9, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off restarting failed container"}}}}
	})
	w.seen()
}

func (w homeWorld) newCase(t *testing.T, c *http.Client, body string) {
	t.Helper()
	if resp, b := send(t, c, "POST", w.srv.URL+casework.Prefix, body); resp.StatusCode != http.StatusCreated {
		t.Fatalf("a case: %d %s", resp.StatusCode, b)
	}
}

// webOnly is what Kubernetes refuses a person of web alone.
var webOnly = map[string]bool{"pods/": true, "pods/kube-system": true, "pods/default": true}

// A node that stopped reporting is one row with the pods on it, and its
// step is to take it. Each person sees what is theirs: who only reads is
// never offered more than Open.
func TestHomeANodeDownIsOneRowForWhoSeesIt(t *testing.T) {
	w := newHomeWorld(t, nil)
	w.nodeDown("n2")
	sam, sue := signIn(t, w.srv, "sam"), signIn(t, w.srv, "sue")
	a, body := askHome(t, sam, w.srv.URL)
	if len(a.Problems) != 1 || a.View != homeOfNamespaces || a.Urgent != 1 {
		t.Fatalf("one row: %s", body)
	}
	p := a.Problems[0]
	if p.Title != "n2 stopped reporting" || p.Severity != home.High || p.Name != "Here" || p.Counts.Alerts != 2 || p.Step.Do != "take" || p.Step.Why != "No case yet" || len(p.Step.Alerts) != 1 || p.Pods != 1 {
		t.Errorf("the node's row: %+v", p)
	}
	if !strings.Contains(body, `"alerts":[{"cluster":"local","key":"node:n2","name":"Node not ready`) || !strings.Contains(body, `"object":"Node/n2"`) {
		t.Errorf("what New Case sends: %s", body)
	}
	if a, _ := askHome(t, sue, w.srv.URL); !a.Reads || len(a.Problems) != 1 || a.Problems[0].Step.Do != "open" {
		t.Errorf("the SuperViewer: %+v", a.Problems)
	}
	// For a person of web the node is a row only while a pod of theirs is on
	// it (docs/home.md, Who sees what).
	w = newHomeWorld(t, webOnly)
	w.nodeDown("n2")
	adam, vera := signIn(t, w.srv, "adam"), signIn(t, w.srv, "vera")
	for _, c := range []*http.Client{adam, vera} {
		if a, body := askHome(t, c, w.srv.URL); len(a.Problems) != 0 || a.View != homeOfApps || strings.Contains(attentionOf(body), "n2") || strings.Contains(attentionOf(body), "dns") {
			t.Errorf("a node with no pod of web: %s", body)
		}
	}
	w.nodeDown("n1")
	a, body = askHome(t, adam, w.srv.URL)
	if len(a.Problems) != 1 || a.Problems[0].Title != "n1 stopped reporting" || a.Problems[0].Step.Do != "take" || a.Problems[0].Pods != 0 || strings.Contains(attentionOf(body), "n2") {
		t.Errorf("the node of web's pod: %s", body)
	}
	if a, _ := askHome(t, vera, w.srv.URL); len(a.Problems) != 1 || a.Problems[0].Step.Do != "open" {
		t.Errorf("the Viewer: %+v", a.Problems)
	}
}

// attentionOf is the part of the body that has the rows: the clusters are
// everyone's.
func attentionOf(body string) string {
	i, j := strings.Index(body, `"attention":`), strings.Index(body, `"clusters":`)
	if i < 0 {
		return ""
	}
	if j > i {
		return body[i:j]
	}
	return body[i:]
}

// What was last seen of a cluster that cannot be reached is not listed
// (HM-08): nothing of its alerts is in the answer, the answer says that it
// was not read, and on production it is a row.
func TestHomeForgetsAClusterItCannotReach(t *testing.T) {
	w := newHomeWorld(t, nil)
	w.nodeDown("n2")
	sam := signIn(t, w.srv, "sam")
	_, body := send(t, sam, http.MethodGet, w.srv.URL+"/api/v1/home?attention=1", "")
	if !strings.Contains(attentionOf(body), "n2") {
		t.Fatalf("while it is connected: %s", body)
	}
	w.local.SetInfo(func(i *kube.Info) {
		i.State, i.Message, i.Since = kube.StateDisconnected, "connection refused", time.Now().UTC()
	})
	_, body = send(t, sam, http.MethodGet, w.srv.URL+"/api/v1/home?attention=1", "")
	for _, old := range []string{`"n2"`, "node:n2", "stopped reporting", "dns"} {
		if strings.Contains(attentionOf(body), old) {
			t.Errorf("after the connection was lost the answer still has %s: %s", old, attentionOf(body))
		}
	}
	a, _ := askHome(t, sam, w.srv.URL)
	if fmt.Sprint(unreadOf(a)) != "[cluster local]" || len(a.Problems) != 0 {
		t.Errorf("not read: %+v %+v", a.Unread, a.Problems)
	}
}

func TestHomeAProductionClusterLostIsARow(t *testing.T) {
	for env, want := range map[string]string{"production": home.High, "staging": home.Medium, "development": ""} {
		w := newHomeWorld(t, nil, func(o *Options) { o.Clusters = envOf{o.Clusters, env} })
		w.local.SetInfo(func(i *kube.Info) {
			i.State, i.Message, i.Since = kube.StateDisconnected, "connection refused", time.Now().UTC()
		})
		a, _ := askHome(t, signIn(t, w.srv, "sam"), w.srv.URL)
		got, do := "", ""
		if len(a.Problems) == 1 {
			got, do = a.Problems[0].Severity, a.Problems[0].Step.Do
		}
		if got != want || want != "" && do != "check" {
			t.Errorf("%s: %q %q, want %q", env, got, do, want)
		}
		if a, _ := askHome(t, signIn(t, w.srv, "sue"), w.srv.URL); want != "" && a.Problems[0].Step.Do != "open" {
			t.Errorf("%s, for who reads: %+v", env, a.Problems[0].Step)
		}
	}
}

// envOf is the connections with one environment for all.
type envOf struct {
	Clusters
	env string
}

func (e envOf) List() []clusters.Summary {
	list := e.Clusters.List()
	for i := range list {
		list[i].Env = e.env
	}
	return list
}

// The cases: a P2 nobody has is a row to take, the person's own is said to
// be theirs, a P3 is counted; a late one is late as in the Inbox (HM-07);
// and an Admin of web has those about web and their own, the others counted
// (CU-11, HM-10).
func TestHomeCasesAsEachPersonHasThem(t *testing.T) {
	w := newHomeWorld(t, webOnly)
	adam, vera := signIn(t, w.srv, "adam"), signIn(t, w.srv, "vera")
	w.newCase(t, adam, `{"title": "The shop is slow", "cluster": "local", "priority": 2, "resource": "web/Pod/shop"}`)
	w.newCase(t, adam, `{"title": "The names do not resolve", "cluster": "local", "priority": 1, "resource": "kube-system/Pod/dns"}`)
	w.newCase(t, adam, `{"title": "Small thing", "cluster": "local", "priority": 3, "resource": "web/Pod/shop"}`)
	list, err := w.cases.List(context.Background(), casework.Caller{ID: "adam", Read: true, Approver: true}, casework.Filter{Pending: true})
	if err != nil || len(list) != 3 {
		t.Fatalf("the cases: %+v %v", list, err)
	}
	a, _ := askHome(t, adam, w.srv.URL)
	p := homeRow(t, a, "The shop is slow")
	if p.Step.Do != "take" || p.Step.Why != "Nobody has it" || fmt.Sprint(p.Step.Cases) != "[C-1]" || p.Severity != home.Medium {
		t.Errorf("nobody's case: %+v", p)
	}
	// Adam opened all three, and is involved in them, so none is elsewhere.
	if a.Elsewhere != 0 || len(a.Less) != 1 || a.Less[0] != (home.Less{What: "cases", Count: 1}) {
		t.Errorf("counted: %+v, elsewhere %d", a.Less, a.Elsewhere)
	}
	if a, body := askHome(t, vera, w.srv.URL); len(a.Problems) != 0 || a.Elsewhere != 0 || strings.Contains(body, "The shop is slow") {
		t.Errorf("a Viewer who reads no cases: %s", body)
	}
	if resp, body := send(t, adam, "PUT", w.srv.URL+casework.Prefix+"/C-1", `{"assignee": {"id": "adam", "name": "Adam"}}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("assign: %d %s", resp.StatusCode, body)
	}
	a, _ = askHome(t, adam, w.srv.URL)
	if p := homeRow(t, a, "The shop is slow"); p.Step.Do != "open" || p.Step.Why != "It is yours" || !p.Cases[0].Mine {
		t.Errorf("their own: %+v", p)
	}
}

// Somebody else's cases about other namespaces are counted, not named.
func TestHomeCountsTheCasesElsewhere(t *testing.T) {
	w := newHomeWorld(t, webOnly)
	sam, adam := signIn(t, w.srv, "sam"), signIn(t, w.srv, "adam")
	w.newCase(t, sam, `{"title": "The names do not resolve", "cluster": "local", "priority": 1, "resource": "kube-system/Pod/dns"}`)
	w.newCase(t, sam, `{"title": "The shop is slow", "cluster": "local", "priority": 1, "resource": "web/Pod/shop"}`)
	a, body := askHome(t, adam, w.srv.URL)
	if fmt.Sprint(rowTitles(a)) != "[The shop is slow]" || a.Elsewhere != 1 {
		t.Errorf("an Admin of web: %q, %d elsewhere", rowTitles(a), a.Elsewhere)
	}
	for _, leak := range []string{"The names do not resolve", "kube-system", "dns"} {
		if strings.Contains(attentionOf(body), leak) {
			t.Errorf("%s is in the answer: %s", leak, attentionOf(body))
		}
	}
}

// A late case is late on Home as in the Inbox, and one with a target ahead
// says when (HM-07).
func TestHomeSaysWhenACaseIsDue(t *testing.T) {
	now := time.Now().UTC()
	late, ahead := now.Add(-time.Hour), now.Add(time.Hour)
	g := &homeGathered{me: "adam", scopes: map[string]alertsScope{}}
	s := &Server{}
	for _, c := range []struct {
		b    casework.Brief
		due  time.Time
		what string
	}{
		{casework.Brief{ID: "C-1", ReplyDue: &late, FixDue: &ahead, Late: &casework.Late{Response: true}}, late, "reply"},
		{casework.Brief{ID: "C-1", FixDue: &late, Replied: true, Late: &casework.Late{Resolve: true}}, late, "fix"},
		{casework.Brief{ID: "C-1", ReplyDue: &ahead, FixDue: &ahead}, ahead, "reply"},
		{casework.Brief{ID: "C-1"}, time.Time{}, ""},
	} {
		x := s.caseThing(g, c.b, false, "")
		if !x.Due.Equal(c.due) || x.DueWhat != c.what {
			t.Errorf("%+v: due %v %q", c.b, x.Due, x.DueWhat)
		}
		if (c.b.Late != nil) != (!x.Due.IsZero() && x.Due.Before(now)) {
			t.Errorf("late in the Inbox is late on Home: %+v", x)
		}
	}
}

// Everything that waits for the person is a row, and what they asked for
// themselves is counted (HM-06): each kind as the Inbox has it.
func TestHomeEveryKindOfApproval(t *testing.T) {
	g := &homeGathered{scopes: map[string]alertsScope{}}
	s := &Server{}
	at := time.Now().Add(-time.Hour)
	for _, c := range []struct {
		row      approvalRow
		does, id string
	}{
		{approvalRow{Kind: approvalScript, What: "mirror v3", Script: "mirror", Version: 3}, "script", "approval/script-mirror-v3"},
		{approvalRow{Kind: approvalChange, What: "workers: A", ID: "4", Cluster: "local"}, "change", "approval/4"},
		{approvalRow{Kind: approvalRun, What: "mirror v3 on 12 nodes", ID: "7", Cluster: "local"}, "run", "approval/run-local-7"},
		{approvalRow{Kind: approvalCommand, What: "kubectl rollout restart deployment web -n shop", ID: "w1", Cluster: "local", targets: []string{"deployment shop/web"}}, "command", "approval/w1"},
		{approvalRow{Kind: approvalAdmin, What: "Make Kim a SuperAdmin", ID: "2"}, "change", "approval/2"},
	} {
		c.row.RequestedAt, c.row.RequestedBy = &at, "Dana Reyes"
		r := home.Rows([]home.Thing{s.requestThing(g, c.row, "production")}, nil, home.Person{Writes: true}, time.Now(), time.Time{})
		if len(r.Problems) != 1 || r.Problems[0].Step.Do != "review" || r.Problems[0].Step.What != c.does || r.Problems[0].Step.ID != c.id || r.Problems[0].By != "Dana Reyes" || r.Problems[0].Severity != home.Medium {
			t.Errorf("%s for who may decide it: %+v", c.row.Kind, r)
		}
		c.row.Own = true
		if r := home.Rows([]home.Thing{s.requestThing(g, c.row, "production")}, nil, home.Person{Writes: true}, time.Now(), time.Time{}); len(r.Problems) != 0 || len(r.Less) != 1 || r.Less[0].What != "requests" {
			t.Errorf("%s for who asked: %+v", c.row.Kind, r)
		}
	}
	if x := s.requestThing(g, approvalRow{Kind: approvalCommand, ID: "w1", Cluster: "local", targets: []string{"deployment shop/web", "node n1"}}, ""); len(x.Workloads) != 1 || x.Workloads[0] != (home.Object{Kind: "Deployment", Namespace: "shop", Name: "web"}) {
		t.Errorf("what a command changes: %+v", x)
	}
}

// The approvals a SuperAdmin has in the Inbox are rows of Home, through the
// whole console: a script's version and a variable's change.
func TestHomeHasTheApprovals(t *testing.T) {
	e := autoSetup(t, "ops@corp.example", clusters.EnvOther)
	ann := automation.Who{Name: "Ann", User: "ann"}
	ctx := context.Background()
	if _, err := e.store.Save(ctx, "s", "", autoKube, ann, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Submit(ctx, "s", 1, ann); err != nil {
		t.Fatal(err)
	}
	a, _ := askHome(t, e.c, e.srv.URL)
	p := homeRow(t, a, "Script s v1")
	if p.Step.Do != "review" || p.Step.What != "script" || p.Step.Why != "Waits for your approval" || p.By != "Ann" {
		t.Errorf("the script: %+v", p)
	}
}

// hungHistory is a source that never answers.
type hungHistory struct {
	AlertHistory
	done chan struct{}
}

func (h hungHistory) Active(context.Context, []string, time.Time) ([]alerthistory.Alert, error) {
	<-h.done
	return nil, errors.New("late")
}

type hungAnomalies struct {
	Anomalies
	done chan struct{}
}

func (h hungAnomalies) Warnings(context.Context, lestrade.Query) ([]lestrade.Warning, error) {
	<-h.done
	return nil, errors.New("late")
}

// No source holds the page up: those that never answer are named, and the
// rest is there (HM-11).
func TestHomeWaitsForNoSource(t *testing.T) {
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	w := newHomeWorld(t, nil, func(o *Options) {
		o.HomeWait, o.AlertHistory, o.Anomalies = time.Second, hungHistory{done: done}, hungAnomalies{done: done}
	})
	w.nodeDown("n2")
	sam := signIn(t, w.srv, "sam")
	began := time.Now()
	r, body := send(t, sam, http.MethodGet, w.srv.URL+"/api/v1/home?attention=1", "")
	took := time.Since(began)
	if r.StatusCode != http.StatusOK || took > 10*time.Second {
		t.Fatalf("%s in %v: %s", r.Status, took, body)
	}
	var out struct{ Attention homeAnswer }
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	got := unreadOf(out.Attention)
	if !slices.Contains(got, "history") || !slices.Contains(got, "anomalies local") || out.Attention.Unread[0].Why != errSlow.Error() {
		t.Errorf("what was not read: %+v", out.Attention.Unread)
	}
	if fmt.Sprint(rowTitles(out.Attention)) != "[n2 stopped reporting]" {
		t.Errorf("the rest: %q", rowTitles(out.Attention))
	}
}

// What stands beside the rows has time of its own: with a source of the
// rows that hangs, who has some namespaces still has their apps.
func TestHomesAppsDoNotWaitForTheRows(t *testing.T) {
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	w := newHomeWorld(t, webOnly, func(o *Options) {
		o.HomeWait, o.AlertHistory = time.Second, hungHistory{done: done}
	})
	a, body := askHome(t, signIn(t, w.srv, "adam"), w.srv.URL)
	if a.View != homeOfApps || a.Apps == nil || a.Apps.Total == 0 || slices.Contains(unreadOf(a), "apps") {
		t.Errorf("Adam's apps: %+v, not read %+v\n%s", a.Apps, a.Unread, body)
	}
}

// With no cluster reached, nobody is taken for who has some apps only,
// but for a role that only reads; and what is for who sees a whole cluster
// is for nobody.
func TestHomeOfNoClusterReached(t *testing.T) {
	w := newHomeWorld(t, webOnly)
	w.local.SetInfo(func(i *kube.Info) {
		i.State, i.Message, i.Since = kube.StateDisconnected, "connection refused", time.Now().UTC()
	})
	for who, want := range map[string]string{"sam": homeOfNamespaces, "sue": homeOfNamespaces, "adam": homeOfNamespaces, "vera": homeOfApps} {
		a, _ := askHome(t, signIn(t, w.srv, who), w.srv.URL)
		if a.View != want {
			t.Errorf("%s has %s, want %s", who, a.View, want)
		}
		if who == "adam" && (len(a.Agents) != 0 || a.SpentUSD != nil) {
			t.Errorf("what the agents did is told to Adam: %+v %v", a.Agents, a.SpentUSD)
		}
	}
}

// A pod counts as its workload for who may follow it there: a Deployment is
// known by its ReplicaSet, and who may not list those has the pod itself.
func TestHomeNamesNoOwnerThatThePodsTabWouldNot(t *testing.T) {
	row := func(deny map[string]bool, who string) home.Problem {
		t.Helper()
		w := newHomeWorld(t, deny)
		w.local.Put(&appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "shop-7d9f8c6b5", Namespace: "web", OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "shop", Controller: ptrBool(true)}}}})
		p := samplePod("web", "shop-7d9f8c6b5-abcde", "n1")
		p.OwnerReferences = []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "shop-7d9f8c6b5", Controller: ptrBool(true)}}
		w.local.Put(p)
		// The pods' rows are kept while somebody shows them.
		sub, _, _ := w.store.Subscribe([]string{live.ViewPods}, nil)
		defer w.store.Unsubscribe(sub)
		w.crash("web", "shop-7d9f8c6b5-abcde")
		a, body := askHome(t, signIn(t, w.srv, who), w.srv.URL)
		for _, x := range a.Problems {
			if strings.Contains(x.Key+x.LeadKey, "shop-7d9f8c6b5-abcde") {
				return x
			}
		}
		t.Fatalf("no row: %s", body)
		return home.Problem{}
	}
	deny := map[string]bool{"replicasets/": true, "replicasets/web": true}
	for k := range webOnly {
		deny[k] = true
	}
	if b, _ := json.Marshal(row(deny, "adam")); strings.Contains(string(b), `"Deployment"`) {
		t.Errorf("who may not list ReplicaSets is told the Deployment: %s", b)
	}
	if b, _ := json.Marshal(row(nil, "sam")); !strings.Contains(string(b), `"Deployment"`) {
		t.Errorf("a SuperAdmin is not: %s", b)
	}
	if b, _ := json.Marshal(row(webOnly, "adam")); !strings.Contains(string(b), `"Deployment"`) {
		t.Errorf("who may is not: %s", b)
	}
}

// brokenSources is a console whose metrics sources cannot be read now.
type brokenSources struct {
	metrics.Repo
	down *atomic.Bool
}

func (b brokenSources) Get(ctx context.Context, cluster string) (metrics.Source, bool, error) {
	if b.down.Load() {
		return metrics.Source{}, false, errors.New("the database is restarting")
	}
	return b.Repo.Get(ctx, cluster)
}

// A day read while the cluster's store could not be is said to be partly
// read, and read again: it is no day with no such changes.
func TestHomesDayIsReadAgainAfterItsStoreFailed(t *testing.T) {
	var local *source
	var clk *ownClock
	var down atomic.Bool
	down.Store(true)
	srv, c, l := ownSetup(t, nil, 0, func(o *Options) {
		o.Timeline = actsTimeline(o.Now, func() *source { return local }, func() time.Time { return clk.now() }, func(time.Time) {})
		o.Metrics = metrics.New(metrics.Options{Enabled: true, Repo: brokenSources{metrics.NewMemoryRepo(), &down}})
	})
	local, clk = l, c
	clk.set(leakDayZero.Add(30 * time.Minute))
	admin := signIn(t, srv, "ops@corp.example")
	if a := askDay(t, admin, srv.URL, ""); !slices.ContainsFunc(a.Cut, func(s string) bool { return strings.Contains(s, "the database is restarting") }) {
		t.Errorf("it is not said: %+v", a.Cut)
	}
	down.Store(false)
	clk.set(leakDayZero.Add(40 * time.Minute))
	if a := askDay(t, admin, srv.URL, ""); slices.ContainsFunc(a.Cut, func(s string) bool { return strings.Contains(s, "store") }) {
		t.Errorf("once it is back: %+v", a.Cut)
	}
}

func TestAChangeInAFewWords(t *testing.T) {
	for text, want := range map[string]string{
		"Watson: kubectl rollout restart statefulset engine -n analytics":   "engine restarted through Watson",
		"Watson: kubectl rollout restart deployment/web -n shop":            "web restarted through Watson",
		"Watson: kubectl delete pod reports-0 -n web":                       "reports-0 deleted through Watson",
		"Watson: kubectl scale deployment gateway -n web --replicas=5":      "gateway scaled to 5 through Watson",
		"Watson: kubectl cordon worker-7":                                   "worker-7 cordoned through Watson",
		"Watson: kubectl annotate deployment web a=b -n shop":               "Watson: kubectl annotate deployment web a=b -n shop",
		"Watson: kubectl delete pod a b -n web":                             "Watson: kubectl delete pod a b -n web",
		"Proposed change PC-12: raise the limit":                            "Proposed change PC-12: raise the limit",
		"Automation run #4 of mirror on node worker-7":                      "Automation run #4 of mirror on node worker-7",
		"Deployment shop/web: rolling out or changing its replicas (about)": "Deployment shop/web: rolling out or changing its replicas (about)",
	} {
		if got := shortChange(text); got != want {
			t.Errorf("%s:\n got %s\nwant %s", text, got, want)
		}
	}
}

// actsTimeline is a Timeline of what was done through Watson: a pod of web
// deleted an hour ago, a StatefulSet of analytics scaled nine hours ago.
func actsTimeline(now func() time.Time, local func() *source, clk func() time.Time, asked func(from time.Time)) *TimelineOptions {
	act := func(ago time.Duration, words string, on ...firetest.Object) planned.Act {
		return planned.Act{Change: planned.Change{Kind: planned.KindWatsonCommand, Words: "Watson: " + words, Began: clk().Add(-ago)}, Objects: on}
	}
	return &TimelineOptions{Anomalies: trendStore{}, Builder: timeline.New(timeline.Options{
		Cache: func(string) (platform.Source, bool) { return local(), true },
		Acted: func(_ context.Context, _ string, from, to time.Time) ([]planned.Act, error) {
			asked(from)
			all := []planned.Act{
				act(time.Hour, "kubectl delete pod shop -n web", firetest.Object{Cluster: clusters.LocalID, Kind: "Pod", Namespace: "web", Name: "shop"}),
				act(9*time.Hour, "kubectl scale statefulset engine-executor -n analytics --replicas=0", firetest.Object{Cluster: clusters.LocalID, Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}),
			}
			return slices.DeleteFunc(all, func(a planned.Act) bool { return a.Began.Before(from) || a.Began.After(to) }), nil
		},
		Now: now,
	})}
}

// The day's changes are read in windows of six hours, each once while it
// is over, and the one that runs again after two minutes (HM-20); a change
// joins the row of the workload it changed, as the person may see it.
func TestHomeReadsEachWindowOfTheDayOnce(t *testing.T) {
	var local *source
	var clk *ownClock
	var mu sync.Mutex
	asked := map[string]int{}
	timelined := func(o *Options) {
		o.Timeline = actsTimeline(o.Now, func() *source { return local }, func() time.Time { return clk.now() }, func(from time.Time) {
			mu.Lock()
			defer mu.Unlock()
			asked[from.UTC().Format(time.RFC3339)]++
		})
	}
	count := func() (n int) {
		mu.Lock()
		defer mu.Unlock()
		for _, x := range asked {
			n += x
		}
		return n
	}
	srv, c, l := ownSetup(t, nil, 0, timelined)
	local, clk = l, c
	clk.set(leakDayZero.Add(30 * time.Minute))
	admin := signIn(t, srv, "ops@corp.example")
	if a, _ := askHome(t, admin, srv.URL); slices.Contains(unreadOf(a), "changes local") {
		t.Fatalf("the changes were not read: %+v", a.Unread)
	}
	first := count()
	if first < 4 || first > 6 {
		t.Errorf("windows of a day: %d %v", first, asked)
	}
	askHome(t, admin, srv.URL)
	if n := count(); n != first {
		t.Errorf("asked again at once: %d, then %d", first, n)
	}
	clk.set(leakDayZero.Add(33 * time.Minute))
	askHome(t, admin, srv.URL)
	if n := count(); n != first+1 {
		t.Errorf("after three minutes the window that runs alone is read: %d, then %d", first, n)
	}
}

// HM-14, HM-15: a row keeps its key when a case is opened from its alert
// within the 30 seconds before the history has it, and after: keyed by the
// case, the row would close under the person who took it.
func TestHomeARowKeepsItsKeyWhenTaken(t *testing.T) {
	hist := alerthistory.NewMemory()
	w := newHomeWorld(t, nil, withAlertHistory(hist))
	sam := signIn(t, w.srv, "sam")
	w.crash("web", "shop")
	key := "alert/local/pod:web/shop"
	row := func() home.Problem {
		t.Helper()
		a, body := askHome(t, sam, w.srv.URL)
		for _, p := range a.Problems {
			if p.Counts.Alerts == 1 && len(p.Objects) == 1 && p.Objects[0].Namespace == "web" {
				return p
			}
		}
		t.Fatalf("no row: %s", body)
		return home.Problem{}
	}
	if p := row(); p.Key != key || p.Step.Do != "take" {
		t.Fatalf("before: %q %+v", p.Key, p.Step)
	}
	w.newCase(t, sam, `{"fromAlert":{"cluster":"local","key":"pod:web/shop","name":"CrashLoopBackOff","severity":"critical","object":"web/Pod/shop"}}`)
	if p := row(); p.Key != key || len(p.Cases) != 1 {
		t.Errorf("taken before the history has it: %q %+v", p.Key, p.Cases)
	}
	if err := hist.Look(context.Background(), "local", time.Now(), func([]alerthistory.Alert) alerthistory.Changes {
		return alerthistory.Changes{Begin: []alerthistory.Alert{{Kind: views.AlertPod, ObjectKind: "Pod", Namespace: "web", Name: "shop", Severity: views.SevFailed}}}
	}); err != nil {
		t.Fatal(err)
	}
	if p := row(); p.Key != key {
		t.Errorf("once the history has it: %q", p.Key)
	}
}
