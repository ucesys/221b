package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/timeline"
)

// --- The home page's dashboard (MX-59) ---

// askAttention reads the home page with its sections, and the body.
func askAttention(t *testing.T, c *http.Client, base string) (homeAttention, string) {
	t.Helper()
	r, b := send(t, c, http.MethodGet, base+"/api/v1/home?attention=1", "")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("home %d %s", r.StatusCode, b)
	}
	var out struct {
		Attention *homeAttention `json:"attention"`
	}
	if err := json.Unmarshal([]byte(b), &out); err != nil || out.Attention == nil {
		t.Fatalf("home %v %s", err, b)
	}
	return *out.Attention, b
}

func itemTexts(items []homeItem) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.Text)
	}
	return out
}

// The sections are what the person may see, counted: the alerts firing
// (errors first), the anomalies needing attention by risk; a viewer of one
// namespace counts only theirs, and sees no section of what their role
// does not open. A source that is not part of the console says so. The
// clusters alone are answered without the sections.
func TestHomeAttentionAsThePersonMaySee(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	srv, ops, _, _, local, store := multiSetupWith(t, "ops@corp.example", nil, withObservations(observations(now)))
	// A node that stopped reporting: its alert, and its pod's in kube-system.
	local.Update("nodes", "", "n2", func(o runtime.Object) {
		o.(*corev1.Node).Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionUnknown, LastTransitionTime: metav1.Now()}}
	})
	ch := everything()
	ch.Mark(live.ViewAlerts, kube.AllRows)
	store.Notify(ch)
	store.Process()

	a, body := askAttention(t, ops, srv.URL)
	if a.Alerts.State != homeReady || a.Alerts.Count < 2 || a.Alerts.By["err"] < 1 || len(a.Alerts.Items) == 0 || a.Alerts.Items[0].Tone != "err" {
		t.Fatalf("the alerts: %+v", a.Alerts)
	}
	for i := 1; i < len(a.Alerts.Items); i++ {
		if a.Alerts.Items[i-1].Tone == "warn" && a.Alerts.Items[i].Tone == "err" {
			t.Errorf("a warning before an error: %+v", a.Alerts.Items)
		}
	}
	var node *homeItem
	for i, it := range a.Alerts.Items {
		if it.Object != nil && it.Object.Kind == "Node" && it.Object.Name == "n2" {
			node = &a.Alerts.Items[i]
		}
	}
	if node == nil || node.Cluster != clusters.LocalID || node.ClusterName != "Here" || node.Type != "kubernetes" {
		t.Errorf("the node's alert: %+v", a.Alerts.Items)
	}
	// a1, a2, a5, a6 and a7 need attention; a3 is not confirmed, a4 waits
	// for its verdict, a8 has returned.
	if a.Anomalies.State != homeReady || a.Anomalies.Count != 5 || len(a.Anomalies.Items) != 5 {
		t.Fatalf("the anomalies: %+v", a.Anomalies)
	}
	for i := 1; i < len(a.Anomalies.Items); i++ {
		if riskOrder(a.Anomalies.Items[i-1].Level) < riskOrder(a.Anomalies.Items[i].Level) {
			t.Errorf("not by risk: %+v", a.Anomalies.Items)
		}
	}
	total := 0
	for _, n := range a.Anomalies.By {
		total += n
	}
	if total != 5 {
		t.Errorf("by risk: %v", a.Anomalies.By)
	}
	for _, it := range a.Anomalies.Items {
		if it.Text == "the cluster" && it.Object != nil {
			t.Errorf("the whole cluster is no object: %+v", it)
		}
		if it.Text == "Flat at its highest for 25 minutes" && (it.Object == nil || it.Object.Kind != "Deployment" || it.Object.Name != "shop" || it.ID != "a2" || it.Type != "anomaly") {
			t.Errorf("a2: %+v", it)
		}
	}
	if a.Warnings.State != homeReady || a.Warnings.Count != 0 {
		t.Errorf("no early warnings: %+v", a.Warnings)
	}
	// What is not part of this console: no cases, no proposed changes, no
	// timeline, no AI.
	if a.Cases == nil || a.Cases.State != homeOff || a.Cases.Message != "Cases are not part of this console." {
		t.Errorf("the cases: %+v", a.Cases)
	}
	if a.Proposals == nil || a.Proposals.State != homeOff {
		t.Errorf("the proposed changes: %+v", a.Proposals)
	}
	if a.Changes.State != homeOff || a.Changes.Message != "This console builds no timeline." {
		t.Errorf("the changes: %+v", a.Changes)
	}
	if a.Spend == nil || a.Spend.State != homeOff {
		t.Errorf("the spend: %+v", a.Spend)
	}
	if !strings.Contains(body, `"clusters":[`) {
		t.Errorf("the clusters too: %s", body)
	}

	// A viewer of web: no node, nothing of kube-system, none of the
	// sections their role does not open.
	deny := map[string]bool{"pods/": true, "pods/kube-system": true, "nodes/": true}
	limited, viewer, _, _, vlocal, vstore := multiSetupWith(t, "viewer@corp.example", deny, withObservations(observations(now)))
	vlocal.Update("nodes", "", "n2", func(o runtime.Object) {
		o.(*corev1.Node).Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionUnknown, LastTransitionTime: metav1.Now()}}
	})
	vch := everything()
	vch.Mark(live.ViewAlerts, kube.AllRows)
	vstore.Notify(vch)
	vstore.Process()
	v, vbody := askAttention(t, viewer, limited.URL)
	if v.Alerts.Count != 0 || v.Anomalies.Count != 2 || fmt.Sprint(itemTexts(v.Anomalies.Items)) != "[Memory floor rising 0.6 GiB an hour Flat at its highest for 25 minutes]" &&
		fmt.Sprint(itemTexts(v.Anomalies.Items)) != "[Flat at its highest for 25 minutes Memory floor rising 0.6 GiB an hour]" {
		t.Fatalf("the viewer: alerts %+v anomalies %+v", v.Alerts, v.Anomalies)
	}
	// Nothing found is an empty list, which the page reads, not null.
	if !strings.Contains(vbody, `"alerts":{"state":"ready","count":0,"items":[]`) {
		t.Errorf("no alerts for the viewer, as a list: %s", vbody)
	}
	for _, leak := range []string{"coredns", `"dns"`, `"n2"`, "the cluster", `"cases"`, `"proposals"`, `"spend"`} {
		if strings.Contains(vbody, leak) {
			t.Errorf("the viewer sees %s: %s", leak, vbody)
		}
	}

	// Without ?attention=1, the clusters alone.
	if _, b := send(t, ops, http.MethodGet, srv.URL+"/api/v1/home", ""); strings.Contains(b, `"attention":{`) {
		t.Errorf("the sections unasked: %s", b)
	}
}

// A section whose source is not set up says so, rather than "nothing":
// no anomalies kept, no metrics read, metrics off; with metrics and
// nothing found, nothing needs attention.
func TestHomeAttentionSaysWhatIsNotSetUp(t *testing.T) {
	srv, ops, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil)
	if a, _ := askAttention(t, ops, srv.URL); a.Anomalies.State != homeOff || a.Anomalies.Message != "This console keeps no anomalies." || a.Warnings.State != homeOff {
		t.Errorf("no anomalies kept: %+v %+v", a.Anomalies, a.Warnings)
	}
	srv, ops, _, _, _, _ = multiSetupWith(t, "ops@corp.example", nil, withObservations(&obsStore{}))
	if a, _ := askAttention(t, ops, srv.URL); a.Anomalies.State != homeOff || a.Anomalies.Message != "This console reads no metrics, so nothing watches for anomalies." {
		t.Errorf("no metrics: %+v", a.Anomalies)
	}
	srv, ops, _, _, _, _ = multiSetupWith(t, "ops@corp.example", nil, withObservations(&obsStore{}), func(o *Options) { o.Metrics = metrics.New(metrics.Options{Enabled: false}) })
	if a, _ := askAttention(t, ops, srv.URL); a.Anomalies.State != homeOff || !strings.HasPrefix(a.Anomalies.Message, "Metrics are off, so nothing watches for anomalies") {
		t.Errorf("metrics off: %+v", a.Anomalies)
	}
	srv, ops, _, _, _, _ = multiSetupWith(t, "ops@corp.example", nil, withObservations(&obsStore{}), func(o *Options) {
		o.Metrics = metrics.New(metrics.Options{Enabled: true, Repo: metrics.NewMemoryRepo()})
	})
	if a, _ := askAttention(t, ops, srv.URL); a.Anomalies.State != homeOff || !strings.HasPrefix(a.Anomalies.Message, "No cluster has a metrics source yet") {
		t.Errorf("no source: %+v", a.Anomalies)
	}
	repo := metrics.NewMemoryRepo()
	if _, err := repo.Save(context.Background(), metrics.Source{Cluster: clusters.LocalID, Kind: metrics.KindDirect, Address: "http://127.0.0.1:1"}, 0); err != nil {
		t.Fatal(err)
	}
	srv, ops, _, _, _, _ = multiSetupWith(t, "ops@corp.example", nil, withObservations(&obsStore{}), func(o *Options) {
		o.Metrics = metrics.New(metrics.Options{Enabled: true, Repo: repo})
	})
	if a, _ := askAttention(t, ops, srv.URL); a.Anomalies.State != homeReady || a.Anomalies.Count != 0 || len(a.Anomalies.Items) != 0 || a.Warnings.State != homeReady {
		t.Errorf("a source, nothing found: %+v", a.Anomalies)
	}
}

// The cases pending, the person's own counted; a Viewer who does not read
// the cases has no such section, nor the jobs' spend; a SuperViewer reads
// the cases and approves nothing; a SuperAdmin sees what the jobs spent.
func TestHomeAttentionCasesAndSpend(t *testing.T) {
	hash, _ := auth.HashPassword("correct horse battery staple")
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
	// The home page is of a console with its clusters.
	srv, sam, _, _, _, _ := multiSetupWith(t, "sam", nil, func(o *Options) {
		o.Auth, o.Jobs, o.Casework, o.CardRoles = svc, js, cw, []roles.ID{roles.Admin}
	})
	vera, adam, sue := signIn(t, srv, "vera"), signIn(t, srv, "adam"), signIn(t, srv, "sue")
	url := srv.URL + casework.Prefix
	for _, c := range []string{`{"title": "The shop is slow", "cluster": "local", "priority": 3}`, `{"title": "The disk fills", "cluster": "local", "priority": 1}`, `{"title": "Closed one", "cluster": "local", "priority": 2}`} {
		if resp, body := send(t, adam, "POST", url, c); resp.StatusCode != http.StatusCreated {
			t.Fatalf("a case: %d %s", resp.StatusCode, body)
		}
	}
	if resp, body := send(t, adam, "PUT", url+"/C-1", `{"assignee": {"id": "adam", "name": "Adam"}}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("assign: %d %s", resp.StatusCode, body)
	}
	if resp, body := send(t, adam, "POST", url+"/C-3/close", `{"outcome": "noAction", "explanation": "As designed."}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("close: %d %s", resp.StatusCode, body)
	}

	a, _ := askAttention(t, adam, srv.URL)
	if a.Cases == nil || a.Cases.State != homeReady || a.Cases.Count != 2 || a.Cases.By["mine"] != 1 || len(a.Cases.Items) != 2 {
		t.Fatalf("the approver's cases: %+v", a.Cases)
	}
	// The highest priority first, as the Inbox orders them.
	if it := a.Cases.Items[0]; it.Number != 2 || it.Ref != "C-2" || it.Level != "P1" || it.Text != "The disk fills" || it.Mine || it.At == nil || it.ClusterName != "Here" {
		t.Errorf("first: %+v", it)
	}
	if it := a.Cases.Items[1]; it.Number != 1 || !it.Mine || it.Level != "P3" {
		t.Errorf("second: %+v", it)
	}
	if a.Proposals == nil || a.Proposals.State != homeOff {
		t.Errorf("an approver with no proposed changes kept: %+v", a.Proposals)
	}
	if s, _ := askAttention(t, sue, srv.URL); s.Cases == nil || s.Cases.Count != 2 || s.Cases.By["mine"] != 0 || s.Proposals != nil {
		t.Errorf("the SuperViewer: %+v %+v", s.Cases, s.Proposals)
	}
	if v, body := askAttention(t, vera, srv.URL); v.Cases != nil || v.Proposals != nil || v.Spend != nil || strings.Contains(body, "The disk fills") {
		t.Errorf("the Viewer: %s", body)
	}
	if s, _ := askAttention(t, sam, srv.URL); s.Spend == nil || s.Spend.State != homeReady || s.Spend.JobsUSD == nil || *s.Spend.JobsUSD != 0 || s.Spend.AIUSD != nil || s.Spend.Day != time.Now().UTC().Format(time.DateOnly) {
		t.Errorf("the SuperAdmin's spend: %+v", s.Spend)
	}
}

// The changes are each cluster's Timeline with Show changes over its own
// window, newest first, as the person sees it: a Viewer of web sees the
// change to web's pod and nothing of analytics or of what is no object.
func TestHomeAttentionChanges(t *testing.T) {
	var local *source
	var clk *ownClock
	timelined := func(o *Options) {
		act := func(ago time.Duration, words string, on ...firetest.Object) planned.Act {
			return planned.Act{Change: planned.Change{Kind: planned.KindWatsonCommand, Words: "Watson: " + words, Began: clk.now().Add(-ago)}, Objects: on}
		}
		o.Timeline = &TimelineOptions{Anomalies: trendStore{}, Builder: timeline.New(timeline.Options{
			Cache: func(string) (platform.Source, bool) { return local, true },
			Acted: func(_ context.Context, _ string, from, to time.Time) ([]planned.Act, error) {
				all := []planned.Act{
					act(time.Hour, "kubectl delete pod shop -n web", firetest.Object{Cluster: clusters.LocalID, Kind: "Pod", Namespace: "web", Name: "shop"}),
					act(2*time.Hour, "kubectl scale statefulset engine-executor -n analytics --replicas=0", firetest.Object{Cluster: clusters.LocalID, Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}),
					act(3*time.Hour, "kubectl annotate storageclass fast tier=1"),
					act(9*time.Hour, "kubectl delete pod old -n web", firetest.Object{Cluster: clusters.LocalID, Kind: "Pod", Namespace: "web", Name: "old"}),
				}
				return slices.DeleteFunc(all, func(a planned.Act) bool { return a.Began.Before(from) || a.Began.After(to) }), nil
			},
			Now: o.Now,
		})}
	}
	srv, c, l := ownSetup(t, nil, 0, timelined)
	local, clk = l, c
	clk.set(leakDayZero.Add(30 * time.Minute))
	admin := signIn(t, srv, "ops@corp.example")
	a, _ := askAttention(t, admin, srv.URL)
	texts := itemTexts(a.Changes.Items)
	if a.Changes.State != homeReady || len(texts) < 3 {
		t.Fatalf("the changes: %+v", a.Changes)
	}
	want := []string{"Watson: kubectl delete pod shop -n web", "Watson: kubectl scale statefulset engine-executor -n analytics --replicas=0", "Watson: kubectl annotate storageclass fast tier=1"}
	var ours []string
	for _, x := range texts {
		if strings.HasPrefix(x, "Watson: ") {
			ours = append(ours, x)
		}
	}
	if fmt.Sprint(ours) != fmt.Sprint(want) {
		t.Errorf("newest first, in the window: %q", texts)
	}
	for i := 1; i < len(a.Changes.Items); i++ {
		if a.Changes.Items[i].At.After(*a.Changes.Items[i-1].At) {
			t.Errorf("not newest first: %+v", a.Changes.Items)
		}
	}
	for _, it := range a.Changes.Items {
		if it.Text == want[0] && (it.Object == nil || it.Object.Kind != "Pod" || it.Object.Name != "shop" || it.Link == "" || it.Detail != timeline.SourceRecord) {
			t.Errorf("the pod's change: %+v", it)
		}
	}
	srv, c, l = ownSetup(t, map[string]bool{"pods/": true, "pods/default": true, "pods/kube-system": true, "pods/analytics": true}, 0, timelined)
	local, clk = l, c
	clk.set(leakDayZero.Add(30 * time.Minute))
	viewer := signIn(t, srv, "viewer@corp.example")
	v, body := askAttention(t, viewer, srv.URL)
	if !slices.Contains(itemTexts(v.Changes.Items), want[0]) || strings.Contains(body, "engine-executor") || strings.Contains(body, "storageclass") {
		t.Errorf("a Viewer of web: %s", body)
	}
	for _, it := range v.Changes.Items {
		if it.Link != "" {
			t.Errorf("a record the viewer may not see is linked: %+v", it)
		}
	}
}
