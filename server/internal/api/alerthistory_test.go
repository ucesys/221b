package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/views"
)

// withAlertHistory gives the server a history of alerts in memory, kept for
// the days given.
func withAlertHistory(repo alerthistory.Repo) func(*Options) {
	return func(o *Options) {
		o.AlertHistory = repo
		o.AlertHistoryDays = func(context.Context) (int, error) { return 90, nil }
	}
}

// keepAlerts makes a cluster's open alerts in the history exactly these, at a
// moment, as the recorder would.
func keepAlerts(t *testing.T, repo alerthistory.Repo, cluster string, at time.Time, alerts ...alerthistory.Alert) {
	t.Helper()
	if err := repo.Look(context.Background(), cluster, at, func(open []alerthistory.Alert) alerthistory.Changes {
		return alerthistory.Compare(open, alerts)
	}); err != nil {
		t.Fatal(err)
	}
}

func histPod(ns, name, severity, reason string) alerthistory.Alert {
	return alerthistory.Alert{Kind: views.AlertPod, ObjectKind: "Pod", Namespace: ns, Name: name, UID: "uid-" + name, Severity: severity, Reason: reason, Message: reason + " of " + name}
}

func histNode(name string) alerthistory.Alert {
	return alerthistory.Alert{Kind: views.AlertNode, ObjectKind: "Node", Name: name, UID: "uid-" + name, Severity: views.SevError, Reason: "Not ready", Message: "The kubelet stopped posting node status."}
}

func histClaim(ns, name, severity, reason string, fromPods bool) alerthistory.Alert {
	message := reason + " of the claim " + name
	if fromPods {
		message = reason + " for pod " + ns + "/user-0"
	}
	return alerthistory.Alert{Kind: views.AlertPVC, ObjectKind: "PersistentVolumeClaim", Namespace: ns, Name: name, UID: "uid-" + name, Severity: severity, Reason: reason, Message: message, FromPods: fromPods}
}

// askAlerts asks the alerts' API, and says what it answered.
func askAlerts(t *testing.T, c *http.Client, u string) (int, alertsAnswer, string) {
	t.Helper()
	resp, b := send(t, c, http.MethodGet, u, "")
	var a alertsAnswer
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal([]byte(b), &a); err != nil {
			t.Fatalf("%s: %v\n%s", u, err, b)
		}
	}
	return resp.StatusCode, a, b
}

// alertKeys lists the answer's alerts as cluster/key.
func alertKeys(a alertsAnswer) []string {
	out := []string{}
	for _, e := range a.Alerts {
		out = append(out, e.Cluster+"/"+e.Key)
	}
	slices.Sort(out)
	return out
}

func asOfQuery(at time.Time) string { return "asOf=" + url.QueryEscape(at.Format(time.RFC3339)) }

// MX-35: As of a past moment, the alerts' API answers from the history
// what was active then, each with when it began and ended, and how many
// are active now; and a person sees only the alerts of what they may see
// elsewhere.
func TestTheAlertsAsOfAMomentAreThoseActiveThen(t *testing.T) {
	repo := alerthistory.NewMemory()
	deny := map[string]bool{"pods/kube-system": true, "persistentvolumeclaims/kube-system": true}
	srv, viewer, _, _, src, _ := multiSetupWith(t, "viewer@corp.example", deny, withAlertHistory(repo))
	now := time.Now().UTC().Truncate(time.Second)
	t1, t2, t3 := now.Add(-3*time.Hour), now.Add(-2*time.Hour), now.Add(-time.Hour)
	keepAlerts(t, repo, "local", t1, histPod("web", "crash", views.SevFailed, "CrashLoopBackOff"), histPod("kube-system", "dns-x", views.SevFailed, "ImagePullBackOff"), histNode("n1"))
	keepAlerts(t, repo, "local", t2, histPod("web", "crash", views.SevFailed, "CrashLoopBackOff"), histNode("n1"))
	keepAlerts(t, repo, "local", t3)
	keepAlerts(t, repo, "local", now.Add(-time.Minute), histPod("web", "new", views.SevPending, "Unschedulable"))

	for _, base := range []string{"/api/v1/alerts", "/api/v1/clusters/local/alerts", "/api/v1/observability/alerts"} {
		code, a, b := askAlerts(t, viewer, srv.URL+base+"?"+asOfQuery(t1.Add(time.Minute)))
		if code != http.StatusOK {
			t.Fatalf("%s: %d %s", base, code, b)
		}
		if got := fmt.Sprint(alertKeys(a)); got != "[local/node:n1 local/pod:web/crash]" {
			t.Errorf("%s as of t1: %s", base, got)
		}
		if a.AsOf == nil || !a.AsOf.Equal(t1.Add(time.Minute)) || a.ActiveNow == nil || *a.ActiveNow != 1 || a.KeptDays != 90 || len(a.Clusters) != 1 || a.Clusters[0].ID != "local" || a.Clusters[0].Name != "Here" {
			t.Errorf("%s: %s", base, b)
		}
		for _, e := range a.Alerts {
			if e.Began == nil || !e.Began.Equal(t1) || e.Ended == nil || !e.Ended.Equal(t3) || e.ID == "" || e.Row != nil || e.Reason == "" || e.Severity == "" || e.ObjectKind == "" {
				t.Errorf("%s: %+v", base, e)
			}
		}
		if strings.Contains(b, "dns-x") {
			t.Errorf("%s: an alert of a namespace the viewer may not see: %s", base, b)
		}
	}
	for at, want := range map[time.Time]string{
		t2.Add(time.Minute):       "[local/node:n1 local/pod:web/crash]",
		t3.Add(time.Minute):       "[]",
		t1.Add(-time.Minute):      "[]",
		now:                       "[local/pod:web/new]",
		now.Add(30 * time.Second): "[local/pod:web/new]",
	} {
		_, a, b := askAlerts(t, viewer, srv.URL+"/api/v1/alerts?"+asOfQuery(at))
		if got := fmt.Sprint(alertKeys(a)); got != want {
			t.Errorf("as of %s: %s, want %s (%s)", at.Format(time.TimeOnly), got, want, b)
		}
	}
	// Once Kubernetes lets the viewer list the pods of kube-system, they
	// see that namespace's alerts too.
	src.allow("pods", "kube-system")
	time.Sleep(500 * time.Millisecond)
	if _, a, _ := askAlerts(t, viewer, srv.URL+"/api/v1/alerts?"+asOfQuery(t1.Add(time.Minute))); fmt.Sprint(alertKeys(a)) != "[local/node:n1 local/pod:kube-system/dns-x local/pod:web/crash]" {
		t.Errorf("allowed kube-system: %v", alertKeys(a))
	}
	// Without the right to list nodes, no node's alert.
	src.accessMu.Lock()
	src.deny["nodes/"] = true
	src.accessMu.Unlock()
	time.Sleep(500 * time.Millisecond)
	if _, a, _ := askAlerts(t, viewer, srv.URL+"/api/v1/alerts?"+asOfQuery(t1.Add(time.Minute))); slices.Contains(alertKeys(a), "local/node:n1") {
		t.Errorf("a node's alert to one who may not list nodes: %v", alertKeys(a))
	}

	// What is refused.
	for q, want := range map[string]int{
		"asOf=yesterday":              http.StatusBadRequest,
		asOfQuery(now.Add(time.Hour)): http.StatusBadRequest,
	} {
		if code, _, b := askAlerts(t, viewer, srv.URL+"/api/v1/alerts?"+q); code != want {
			t.Errorf("?%s: %d %s, want %d", q, code, b, want)
		}
	}
	if code, _, b := askAlerts(t, viewer, srv.URL+"/api/v1/clusters/nope/alerts?"+asOfQuery(t1)); code != http.StatusNotFound {
		t.Errorf("an unknown cluster: %d %s", code, b)
	}
}

// Without asOf the alerts' API answers what the Alerts tab has now, as
// the person sees it, each alert with its row and, where the history has
// it open, when it began. A console that keeps no history answers now as
// well, and refuses asOf.
func TestTheAlertsNowAreTheTabsWithWhenTheyBegan(t *testing.T) {
	repo := alerthistory.NewMemory()
	deny := map[string]bool{"pods/kube-system": true, "persistentvolumeclaims/kube-system": true}
	srv, viewer, _, _, src, st := multiSetupWith(t, "viewer@corp.example", deny, withAlertHistory(repo))
	for _, ns := range []string{"web", "kube-system"} {
		p := samplePod(ns, "loops", "n1")
		p.UID = types.UID("uid-loops-of-" + ns)
		p.Status.ContainerStatuses[0] = corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off 5m0s"}}}
		src.Put(p)
	}
	st.Notify(kube.Change{Views: map[string][]string{live.ViewAlerts: {kube.AllRows}}})
	st.Process()
	began := time.Now().UTC().Add(-20 * time.Minute).Truncate(time.Second)
	open := histPod("web", "loops", views.SevFailed, "CrashLoopBackOff")
	open.UID = "uid-loops-of-web"
	keepAlerts(t, repo, "local", began, open)

	code, a, b := askAlerts(t, viewer, srv.URL+"/api/v1/alerts")
	if code != http.StatusOK || a.AsOf != nil || a.ActiveNow != nil {
		t.Fatalf("%d %s", code, b)
	}
	if got := fmt.Sprint(alertKeys(a)); got != "[local/pod:web/loops]" {
		t.Fatalf("now: %s (%s)", got, b)
	}
	e := a.Alerts[0]
	var row views.AlertRow
	if err := json.Unmarshal(e.Row, &row); err != nil || row.Key != "pod:web/loops" || row.Waiting != "CrashLoopBackOff" || row.UID != "uid-loops-of-web" {
		t.Errorf("its row: %s %v", e.Row, err)
	}
	if e.Began == nil || !e.Began.Equal(began) || e.Ended != nil || e.Severity != views.SevFailed || e.Reason != "CrashLoopBackOff" || e.Message != "back-off 5m0s" || e.ObjectKind != "Pod" {
		t.Errorf("the alert: %+v", e)
	}
	// The same as the stream's rows, for the tab that moves to it.
	if _, b := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/snapshot?views=alerts", ""); strings.Count(b, `"key":"pod:`) != 1 {
		t.Errorf("the snapshot has another set: %s", b)
	}

	// With no history kept.
	srv2, viewer2, _, _, src2, st2 := multiSetupWith(t, "viewer@corp.example", nil)
	p := samplePod("web", "loops", "n1")
	p.Status.ContainerStatuses[0] = corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}
	src2.Put(p)
	st2.Notify(kube.Change{Views: map[string][]string{live.ViewAlerts: {kube.AllRows}}})
	st2.Process()
	if code, a, b := askAlerts(t, viewer2, srv2.URL+"/api/v1/alerts"); code != http.StatusOK || len(a.Alerts) != 1 || a.Alerts[0].Began != nil {
		t.Errorf("now, with no history: %d %s", code, b)
	}
	if code, _, b := askAlerts(t, viewer2, srv2.URL+"/api/v1/alerts?"+asOfQuery(time.Now().Add(-time.Hour))); code != http.StatusNotFound {
		t.Errorf("as of a moment, with no history: %d %s", code, b)
	}
}

// A claim's alert that its pods make is hidden from one who may list the
// claims of a namespace but not its pods, as the Alerts tab hides it
// (check-21); of a lost claim, they see that it was lost, and not what
// its pods said.
func TestAClaimsAlertFromItsPodsIsHiddenWithThem(t *testing.T) {
	repo := alerthistory.NewMemory()
	srv, viewer, _, _, _, _ := multiSetupWith(t, "viewer@corp.example", map[string]bool{"pods/web": true}, withAlertHistory(repo))
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	keepAlerts(t, repo, "local", at,
		histClaim("web", "attach", views.SevWarning, "FailedAttachVolume", true),
		histClaim("web", "lost", views.SevError, "FailedMount", true),
		histClaim("web", "own", views.SevWarning, "ProvisioningFailed", false),
		histPod("web", "user-0", views.SevPending, "ContainerCreating"))
	_, a, b := askAlerts(t, viewer, srv.URL+"/api/v1/alerts?"+asOfQuery(at))
	if got := fmt.Sprint(alertKeys(a)); got != "[local/pvc:web/lost local/pvc:web/own]" {
		t.Fatalf("%s (%s)", got, b)
	}
	for _, e := range a.Alerts {
		if e.Name == "lost" && (e.Reason != "Lost" || e.Message != "") {
			t.Errorf("the lost claim says what its pods said: %+v", e)
		}
	}
	if strings.Contains(b, "user-0") || strings.Contains(b, "FailedMount") {
		t.Errorf("what the pods said: %s", b)
	}
}

// Observability › Alerts lists the alerts of every cluster the person may
// see, with a filter of clusters; a cluster no longer connected is not
// one, and in each cluster the person sees what they may see there.
func TestTheAlertsOfEveryClusterThePersonMaySee(t *testing.T) {
	other := httptest.NewServer(sim.New(sim.Options{Nodes: 3, Pods: 20, Seed: 7}))
	t.Cleanup(other.Close)
	tok := saToken(time.Now().Add(48 * time.Hour))
	for _, p := range [][2]string{
		{"/sim/token", `{"token":"` + tok + `"}`},
		{"/sim/deny", `{"only":{"221b-local:viewer@corp.example":["web"]}}`},
	} {
		resp, err := http.Post(other.URL+p[0], "application/json", strings.NewReader(p[1]))
		if err != nil || resp.StatusCode/100 != 2 {
			t.Fatalf("%s: %v %v", p[0], err, resp)
		}
		resp.Body.Close()
	}
	repo := alerthistory.NewMemory()
	srv, admin, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, withAlertHistory(repo))
	draft, _ := json.Marshal(map[string]any{"name": "analytics-dev", "env": "development", "server": other.URL, "ca": "system", "auth": "token", "mode": "read", "token": tok})
	if resp, b := send(t, admin, http.MethodPost, srv.URL+"/api/v1/clusters", string(draft)); resp.StatusCode != http.StatusCreated {
		t.Fatalf("adding the cluster: %s %s", resp.Status, b)
	}
	for deadline := time.Now().Add(15 * time.Second); ; {
		if _, b := send(t, admin, http.MethodGet, srv.URL+"/api/v1/clusters/analytics-dev/snapshot", ""); strings.Contains(b, `"synced":true`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the cluster did not sync")
		}
		time.Sleep(100 * time.Millisecond)
	}
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	keepAlerts(t, repo, "local", at, histPod("web", "crash", views.SevFailed, "CrashLoopBackOff"))
	keepAlerts(t, repo, "analytics-dev", at.Add(time.Minute), histPod("web", "api-0", views.SevFailed, "OOMKilled"), histPod("kube-system", "dns-1", views.SevPending, "Unschedulable"), histNode("node-1"))
	keepAlerts(t, repo, "gone", at, histPod("web", "old", views.SevFailed, "Error"))
	q := "?" + asOfQuery(at.Add(2*time.Minute))

	_, a, b := askAlerts(t, admin, srv.URL+"/api/v1/observability/alerts"+q)
	if got := fmt.Sprint(alertKeys(a)); got != "[analytics-dev/node:node-1 analytics-dev/pod:kube-system/dns-1 analytics-dev/pod:web/api-0 local/pod:web/crash]" {
		t.Errorf("every cluster: %s (%s)", got, b)
	}
	names := map[string]string{}
	for _, c := range a.Clusters {
		names[c.ID] = c.Name
	}
	if len(names) != 2 || names["analytics-dev"] != "analytics-dev" || names["local"] != "Here" {
		t.Errorf("the clusters: %+v", a.Clusters)
	}
	if a.Alerts[0].Cluster != "analytics-dev" {
		t.Errorf("not the newest first: %v", alertKeys(a))
	}
	_, a, _ = askAlerts(t, admin, srv.URL+"/api/v1/observability/alerts"+q+"&cluster=analytics-dev&cluster=gone")
	if len(a.Clusters) != 1 || len(a.Alerts) != 3 {
		t.Errorf("filtered to one cluster: %+v", a)
	}
	// The viewer may see the web namespace of analytics-dev, and nothing
	// cluster-wide there; everything of the local cluster.
	viewer := signIn(t, srv, "viewer@corp.example")
	_, a, b = askAlerts(t, viewer, srv.URL+"/api/v1/observability/alerts"+q)
	if got := fmt.Sprint(alertKeys(a)); got != "[analytics-dev/pod:web/api-0 local/pod:web/crash]" {
		t.Errorf("the viewer: %s (%s)", got, b)
	}
	if *a.ActiveNow != 2 {
		t.Errorf("active now, for the viewer: %d", *a.ActiveNow)
	}
}
