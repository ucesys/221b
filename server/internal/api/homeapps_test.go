package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/home"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/views"
)

// --- Your apps (HM-27) ---

func appAt(conn homeConn, kind, name, chart, version string, makes ...string) homeAppAt {
	a := homeAppAt{conn: conn, namespace: "web", kind: kind, name: name, chart: chart, version: version, makes: map[string]bool{}, pods: map[string]bool{}}
	for _, m := range makes {
		a.makes[m] = true
	}
	return a
}

var (
	appDev     = homeConn{id: "dev", name: "edge-dev", env: "development", up: true}
	appStaging = homeConn{id: "staging", name: "edge-staging", env: "staging", up: true}
	appProd    = homeConn{id: "prod", name: "edge-prod", env: "production", up: true}
)

func appWords(list []homeApp) []string {
	out := []string{}
	for _, a := range list {
		var at []string
		for _, c := range a.Cells {
			at = append(at, strings.TrimSpace(c.Env+" "+c.Version+" "+c.Tone+" "+c.Why))
		}
		out = append(out, a.Kind+" "+a.Name+": "+strings.Join(at, ", "))
	}
	return out
}

// The same release on three clusters is one line; two charts with one name
// are two; a workload is told from a release of its name.
func TestAnAppIsOneLineOnItsClusters(t *testing.T) {
	now := asideNow
	from := alerthistory.BarsFrom(now)
	ended := now.Add(-2 * time.Hour)
	row, _ := json.Marshal(views.AlertRow{Status: "Pending"})
	watched := []alerthistory.Watch{{Began: from.Add(-time.Hour), Seen: now}}
	day := func(c homeConn) homeClusterDay {
		return homeClusterDay{conn: c, bars: true, watches: watched, since: from.Add(-time.Hour)}
	}
	staging := day(appStaging)
	staging.now = []alertEntry{{Cluster: "staging", Kind: views.AlertPod, Namespace: "web", Name: "reports-0", Severity: views.SevPending, Row: row}}
	// A pod that is gone since, and one of another app.
	staging.alerts = []alerthistory.Alert{
		{Kind: views.AlertPod, ObjectKind: "Pod", Namespace: "web", Name: "reports-1", Severity: views.SevFailed, Began: now.Add(-3 * time.Hour), Ended: &ended},
		{Kind: views.AlertPod, ObjectKind: "Pod", Namespace: "other", Name: "reports-1", Severity: views.SevFailed, Began: now.Add(-9 * time.Hour), Ended: &ended},
	}
	staging.changes = []home.Change{{At: now.Add(-4 * time.Hour), Text: "reports upgraded", Objects: []home.Object{{Kind: kindRelease, Namespace: "web", Name: "reports"}}}}
	days := map[string]homeClusterDay{"dev": day(appDev), "staging": staging, "prod": day(appProd)}
	set := "StatefulSet/reports"
	list := []homeAppAt{
		appAt(appDev, kindRelease, "cart", "cart", "3.8.1"),
		appAt(appDev, kindRelease, "reports", "reports", "4.3.0", set),
		appAt(appStaging, kindRelease, "reports", "reports", "4.3.0", set),
		appAt(appProd, kindRelease, "reports", "reports", "4.2.1", set),
		appAt(appProd, kindRelease, "cart", "old-cart", "1.0.0"),
		appAt(appProd, "Deployment", "cart", "", "9"),
	}
	got := appLines(list, days, map[string]bool{"prod/web/reports": true}, from, now)
	sameLines(t, "the apps", appWords(got), []string{
		"HelmRelease reports: development 4.3.0 ok, staging 4.3.0 warn 1 pod is pending, production 4.2.1 ok",
		"Deployment cart: production 9 ok",
		"HelmRelease cart: development 3.8.1 ok",
		"HelmRelease cart: production 1.0.0 ok",
	})
	if r := got[0]; len(r.Changes) != 1 || strings.Count(r.Bars, "e") < 2 || strings.Count(r.Bars, "e") > 3 || r.Cells[0].Drift || !r.Cells[2].Drift {
		t.Errorf("reports: %+v", r)
	}
	if strings.Contains(got[1].Bars, "e") || len(got[1].Bars) != 48 {
		t.Errorf("cart has bars of another app: %s", got[1].Bars)
	}

	// What the heading counts: the apps that have a row, and who is well.
	rows := []home.Problem{{Cluster: "staging", Objects: []home.Object{{Kind: "Pod", Namespace: "web", Name: "reports-0"}}}, {Cluster: "prod", Objects: []home.Object{{Kind: "Node", Name: "n1"}}}}
	on := func(c string) []alertEntry { return days[c].now }
	if own := ownApps(list, rows, on); own.Total != 4 || own.Attention != 1 || own.Well != nil || strings.Join(own.Namespaces, " ") != "web" {
		t.Errorf("counted %+v", own)
	}
	if own := ownApps(list[:4], rows, on); own.Total != 2 || own.Attention != 1 || strings.Join(own.Well, " ") != "cart" {
		t.Errorf("counted %+v", own)
	}
}

// A half hour is as bad as on the worse cluster, and not healthy when one
// of the two was not watched.
func TestTheWorseBars(t *testing.T) {
	if got := worstBars("oooo--we", "o-weo-ow"); got != "o-we--we" {
		t.Error(got)
	}
	if got := worstBars("", "oe"); got != "oe" {
		t.Error(got)
	}
}

func TestWhatBecameOfTheirCasesAndApps(t *testing.T) {
	since := asideNow.Add(-10 * time.Hour)
	brief := func(id string, ago time.Duration, outcome issues.Outcome, involved bool) casework.Brief {
		return casework.Brief{ID: id, Status: issues.StatusClosed, Since: asideNow.Add(-ago), Outcome: outcome, Involved: involved}
	}
	cases := []casework.Brief{brief("C-31", time.Hour, issues.OutcomeFix, true), brief("C-30", 11*time.Hour, issues.OutcomeFix, true), brief("C-29", time.Hour, issues.OutcomeFix, false), brief("C-28", 2*time.Hour, issues.OutcomeNoAction, true)}
	at := func(c homeConn, version string, revision int, ago time.Duration) homeAppAt {
		a := appAt(c, kindRelease, "cart", "cart", version)
		a.revision, a.updated = revision, asideNow.Add(-ago)
		return a
	}
	failed := at(appProd, "3.8.1", 4, time.Minute)
	failed.tone = "err"
	pod := at(appDev, "2", 0, time.Minute)
	pod.kind = "Deployment"
	list := []homeAppAt{at(appStaging, "3.8.1", 3, 3*time.Hour), at(appProd, "3.8.0", 3, 30*time.Hour), at(homeConn{id: "lab", name: "lab", env: "other"}, "3.8.1", 1, 4*time.Hour), failed, pod}
	var got []string
	for _, n := range becameOf(cases, list, since) {
		got = append(got, strings.TrimSpace(n.Case+" "+n.Text))
	}
	sameLines(t, "since they were last here", got, []string{"C-31 is fixed", "C-28 was closed: no action needed", "cart 3.8.1 reached staging", "cart 3.8.1 was installed on lab"})
}

func TestTheNextRunOfACronJob(t *testing.T) {
	cj := func(expr string, zone string, off bool) *batchv1.CronJob {
		c := &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "import", Namespace: "web"}, Spec: batchv1.CronJobSpec{Schedule: expr, Suspend: &off}}
		if zone != "" {
			c.Spec.TimeZone = &zone
		}
		return c
	}
	for _, c := range []struct {
		cj   *batchv1.CronJob
		want string
	}{
		{cj("0 2 * * *", "", false), "2026-03-11T02:00:00Z"},
		{cj("0 2 * * *", "Europe/Berlin", false), "2026-03-11T01:00:00Z"},
		{cj("0 2 * * *", "", true), ""},
		{cj("0 */6 * * *", "", false), ""},
		{cj("not one", "", false), ""},
	} {
		d, ok := cronDue(c.cj, asideNow)
		if got := d.At.UTC().Format(time.RFC3339); ok != (c.want != "") || ok && got != c.want {
			t.Errorf("%s: %v %s", c.cj.Spec.Schedule, ok, got)
		}
	}
	// One that runs on Sundays is not within a day of a Tuesday.
	d, _ := cronDue(cj("0 2 * * 0", "", false), asideNow)
	if len(comingUp([]homeDue{d}, asideNow)) != 0 {
		t.Error("a run after five days is listed")
	}
}

// Who may list pods in web alone has the apps of web: its releases, for who
// may read their Secrets, and else its workloads.
func TestHomesAppsAsEachPersonMaySeeThem(t *testing.T) {
	put := func(w homeWorld) {
		for _, ns := range []string{"web", "kube-system"} {
			rec := helmRecord("reports", ns, 2, "deployed", nil)
			rec.Manifest = "---\nkind: StatefulSet\nmetadata:\n  name: reports\n"
			w.local.Put(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.reports.v2", Namespace: ns, Labels: map[string]string{"owner": "helm", "name": "reports", "version": "2", "status": "deployed"}}, Type: kube.HelmSecretType, Data: map[string][]byte{"release": kube.EncodeHelmRelease(rec)}})
		}
		p := samplePod("web", "reports-0", "n1")
		p.OwnerReferences = []metav1.OwnerReference{{Kind: "StatefulSet", Name: "reports", Controller: ptrBool(true)}}
		p.Spec.Containers = []corev1.Container{{Name: "app", Image: "registry.example/reports:4.5.7"}}
		w.local.Put(p)
		w.seen()
	}
	day := func(t *testing.T, c *http.Client, w homeWorld) homeDayAnswer {
		t.Helper()
		return askDay(t, c, w.srv.URL, "?by=apps")
	}
	find := func(a homeDayAnswer, kind string) *homeApp {
		for i := range a.Apps {
			if a.Apps[i].Name == "reports" && a.Apps[i].Kind == kind {
				return &a.Apps[i]
			}
		}
		return nil
	}
	w := newHomeWorld(t, webOnly)
	put(w)
	adam := signIn(t, w.srv, "adam")
	a := day(t, adam, w)
	if r := find(a, kindRelease); r == nil || len(r.Cells) != 1 || r.Cells[0].Version != "4.5.6" || r.Cells[0].Namespace != "web" || find(a, "StatefulSet") != nil {
		t.Errorf("the release: %+v", a.Apps)
	}
	h, _ := askHome(t, adam, w.srv.URL)
	if h.Apps == nil || h.Apps.Total != len(a.Apps) || strings.Join(h.Apps.Namespaces, " ") != "web" {
		t.Errorf("Home counts %+v of %d", h.Apps, len(a.Apps))
	}

	deny := map[string]bool{"secrets/": true, "secrets/web": true}
	for k := range webOnly {
		deny[k] = true
	}
	w = newHomeWorld(t, deny)
	put(w)
	a = day(t, signIn(t, w.srv, "adam"), w)
	if r := find(a, "StatefulSet"); r == nil || r.Cells[0].Version != "4.5.7" || find(a, kindRelease) != nil {
		t.Errorf("with no right to the Secrets: %+v", a.Apps)
	}
	if b, _ := json.Marshal(a); strings.Contains(string(b), "kube-system") {
		t.Errorf("kube-system is in %s", b)
	}
}
