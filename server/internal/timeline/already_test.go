package timeline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/clusteralerts"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/views"
)

// --- The whole cluster's changes, the Kubernetes filter, and what was
// already wrong (MX-47) ---

// canned is a store that answers the queries that contain a text, each with
// its series, over the points it has; any other with nothing.
type canned map[string][]metrics.Series

func (c canned) Query(context.Context, string, time.Time) (metrics.Result, error) {
	return metrics.Result{}, nil
}

func (c canned) QueryRange(_ context.Context, query string, _ metrics.Range) (metrics.Result, error) {
	for part, ss := range c {
		if strings.Contains(query, part) {
			return metrics.Result{Series: ss}, nil
		}
	}
	return metrics.Result{}, nil
}

// TestARolloutAPodDeletedAndACordonAreChanges: what the store shows was
// done to an object is under Changes, as the console's own records are,
// and not under Kubernetes.
func TestARolloutAPodDeletedAndACordonAreChanges(t *testing.T) {
	at := zero.Add(-30 * time.Minute)
	series := func(l map[string]string) metrics.Series {
		return metrics.Series{Labels: l, Points: []metrics.Point{{T: at, V: 1}, {T: at.Add(30 * time.Second), V: 1}}}
	}
	q := canned{"kube_node_spec_unschedulable": {
		series(map[string]string{"namespace": "analytics", "statefulset": "engine-executor"}),
		series(map[string]string{"namespace": "analytics", "pod": "engine-executor-2"}),
		series(map[string]string{"node": "w-07"}),
	}}
	svc := New(Options{Store: func(context.Context, string) (time.Duration, clusteralerts.Store) {
		return 30 * time.Second, clusteralerts.Store{}
	}})
	for show, want := range map[string]int{ShowEverything: 3, ShowChanges: 3, ShowKubernetes: 0} {
		a, err := svc.Build(context.Background(), Viewer{Querier: q, May: everyone}, Request{Cluster: cluster, From: zero.Add(-time.Hour), To: zero, Show: show})
		if err != nil {
			t.Fatal(err)
		}
		if len(a.Events) != want || slices.ContainsFunc(a.Events, func(e Event) bool { return e.Kind != KindChange || e.Source != SourceKubeStateMetrics }) {
			t.Errorf("%s: %+v, cut %v", show, a.Events, a.Cut)
		}
	}
}

// acts are what the console did to the cluster, for a whole cluster's
// timeline: one of each kind, on objects of two namespaces and a node, on
// one object of each of them, and on none the console knows.
func acts() []planned.Act {
	act := func(min int, kind, words, ref, named string, on ...firetest.Object) planned.Act {
		return planned.Act{Change: planned.Change{Kind: kind, Words: words, Ref: ref, Began: zero.Add(time.Duration(min-60) * time.Minute)}, Objects: on, Named: named}
	}
	obj := func(kind, ns, name string) firetest.Object {
		return firetest.Object{Cluster: cluster, Kind: kind, Namespace: ns, Name: name}
	}
	return []planned.Act{
		act(1, planned.KindWatsonCommand, "Watson: kubectl scale deployment shop --replicas=3 -n web", "", "", obj("Deployment", "web", "shop")),
		act(2, planned.KindApprovedChange, "proposed change PC-4: More memory", "PC-4", "", obj("StatefulSet", "analytics", "engine-executor"), obj("Deployment", "web", "shop"), obj("Deployment", "web", "cart"), obj("Deployment", "web", "pay")),
		act(3, planned.KindAutomationRun, "Automation run #7 of net-reset on node w-07", "7", "", obj("Node", "", "w-07")),
		act(4, planned.KindCaseFix, "fix F-3 recorded on case C-12", "F-3", "", obj("Pod", "analytics", "engine-executor-2")),
		act(5, planned.KindCaseFix, "fix F-4 recorded on case C-13", "F-4", "the disk of w-07 at 90%"),
		act(6, planned.KindWatsonCommand, `Watson: kubectl annotate storageclass fast note="tier 1"`, "", ""),
	}
}

// TestTheWholeClustersTimelineHasWhatTheConsoleDid: each change made
// through the console is a line, once, naming the objects the viewer may
// see; one on an object of another namespace is not theirs; one on no
// object the console knows is shown only to who may see its record; a link
// to the record only to them too. An object's timeline is of its own.
func TestTheWholeClustersTimelineHasWhatTheConsoleDid(t *testing.T) {
	svc := New(Options{Acted: func(_ context.Context, c string, from, to time.Time) ([]planned.Act, error) {
		if c != cluster || !from.Equal(zero.Add(-time.Hour)) || !to.Equal(zero) {
			t.Errorf("asked of %s from %s to %s", c, from, to)
		}
		return acts(), nil
	}})
	req := Request{Cluster: cluster, From: zero.Add(-time.Hour), To: zero, Show: ShowChanges}
	lines := func(v Viewer) []string {
		t.Helper()
		a, err := svc.Build(context.Background(), v, req)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range a.Events {
			if e.Kind != KindChange || e.Source != SourceRecord {
				t.Errorf("%s", line(e))
			}
			out = append(out, e.Text+" | "+e.Object.Kind+" "+e.Object.Namespace+"/"+e.Object.Name+" | "+e.Link)
		}
		return out
	}
	any := func(string) bool { return true }
	want := []string{
		"Watson: kubectl scale deployment shop --replicas=3 -n web | Deployment web/shop | #/observability/activity/audit?action=watson.approve&cluster=lakehouse-prod&q=kubectl+scale+deployment+shop+--replicas%3D3+-n+web",
		"Proposed change PC-4: More memory, on StatefulSet analytics/engine-executor, Deployment web/shop and 2 more | StatefulSet analytics/engine-executor | #/aiops/inbox/proposal/PC-4",
		"Automation run #7 of net-reset on node w-07 | Node /w-07 | #/c/lakehouse-prod/run-history",
		"Fix F-3 recorded on case C-12, on Pod analytics/engine-executor-2 | Pod analytics/engine-executor-2 | #/aiops/library/fixes/F-3",
		"Fix F-4 recorded on case C-13, on the disk of w-07 at 90% |  / | #/aiops/library/fixes/F-4",
		`Watson: kubectl annotate storageclass fast note="tier 1" |  / | #/observability/activity/audit?action=watson.approve&cluster=lakehouse-prod&q=kubectl+annotate+storageclass+fast+note%3D`,
	}
	if got := lines(Viewer{May: everyone, MayRecord: any}); !slices.Equal(got, want) {
		t.Errorf("who sees all:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Who may see every object but no record: not the two on no object, and
	// no link.
	if got := lines(Viewer{May: everyone}); len(got) != 4 || slices.ContainsFunc(got, func(l string) bool { return !strings.HasSuffix(l, " | ") }) {
		t.Errorf("no record:\n%s", strings.Join(got, "\n"))
	}
	// Who sees the namespace web alone, and the fixes: what was done there,
	// nothing of analytics or the node, and the fix on no object.
	web := Viewer{May: func(o firetest.Object) bool { return o.Namespace == "web" }, MayRecord: func(k string) bool { return k == planned.KindCaseFix }}
	want = []string{
		"Watson: kubectl scale deployment shop --replicas=3 -n web | Deployment web/shop | ",
		"Proposed change PC-4: More memory, on Deployment web/shop, Deployment web/cart and 1 more | Deployment web/shop | ",
		"Fix F-4 recorded on case C-13, on the disk of w-07 at 90% |  / | #/aiops/library/fixes/F-4",
	}
	if got := lines(web); !slices.Equal(got, want) {
		t.Errorf("a viewer of web:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestTheWholeClustersChangesAreBounded: the first 200 are taken and the
// rest counted; a record that cannot be read is said, with what could.
func TestTheWholeClustersChangesAreBounded(t *testing.T) {
	var many []planned.Act
	for i := range maxActs + 3 {
		many = append(many, planned.Act{Change: planned.Change{Kind: planned.KindWatsonCommand, Words: fmt.Sprintf("Watson: kubectl cordon w-%03d", i), Began: zero.Add(-time.Hour + time.Duration(i)*time.Second)},
			Objects: []firetest.Object{{Cluster: cluster, Kind: "Node", Name: fmt.Sprintf("w-%03d", i)}}})
	}
	svc := New(Options{Acted: func(context.Context, string, time.Time, time.Time) ([]planned.Act, error) {
		return many, errors.New("the fixes are away")
	}})
	a, err := svc.Build(context.Background(), Viewer{May: everyone}, Request{Cluster: cluster, From: zero.Add(-time.Hour), To: zero})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Events) != maxActs || a.Events[0].Text != "Watson: kubectl cordon w-000" ||
		!slices.Contains(a.Cut, "3 more changes made through the console in the window are not shown: a timeline takes the first 200; narrow the window") ||
		!slices.Contains(a.Cut, "what was done through the console: the fixes are away") {
		t.Fatalf("%d lines, cut %v", len(a.Events), a.Cut)
	}
}

// opened is a day whose timeline reads the history's active alerts too,
// with an alert of another namespace that began before the window.
func opened(t *testing.T) *day {
	d := newDay(t)
	if err := d.history.Look(context.Background(), cluster, zero.Add(-3*time.Hour), func([]alerthistory.Alert) alerthistory.Changes {
		return alerthistory.Changes{Begin: []alerthistory.Alert{{Kind: views.AlertPod, ObjectKind: "Pod", Namespace: "web", Name: "shop-1", Severity: views.SevFailed, Reason: "CrashLoopBackOff"}}}
	}); err != nil {
		t.Fatal(err)
	}
	d.svc.o.Active, d.svc.o.HistorySince = d.history.Active, d.history.Since
	return d
}

// TestWhatWasAlreadyWrongWhenTheWindowStarts: the alerts active at the
// window's start are counted, from the history and from ALERTS, those of
// the object and what relates to it, of what the viewer may see; the link
// is Alerts as of that moment, narrowed to the object where the search
// there shows exactly these.
func TestWhatWasAlreadyWrongWhenTheWindowStarts(t *testing.T) {
	d := opened(t)
	from := oom2.Add(3 * time.Minute) // 16:28: the pod's alert and the rule's since 16:27
	asOf := "#/observability/alerts?asOf=2026-12-04T16%3A28%3A00Z&cluster=lakehouse-prod"
	build := func(v Viewer, o firetest.Object, from time.Time) *Already {
		t.Helper()
		a, err := d.svc.Build(context.Background(), v, Request{Cluster: cluster, Object: o, From: from, To: zero})
		if err != nil {
			t.Fatal(err)
		}
		return a.Already
	}
	all := Viewer{Querier: d.as(t, consoleGrant), May: everyone}
	if a := build(all, engine, from); a == nil || a.Count != 2 || len(a.Unread) != 0 || a.Link != asOf+"&q=engine-executor" ||
		a.Words() != "2 alerts were already active when this window starts" {
		t.Errorf("the executors: %+v", a)
	}
	// The whole cluster has the other namespace's too, and no search.
	if a := build(all, firetest.Object{}, from); a == nil || a.Count != 3 || a.Link != asOf {
		t.Errorf("the whole cluster: %+v", a)
	}
	// What the viewer may see: one is singular.
	web := Viewer{Querier: d.as(t, promscope.Grant{Namespaces: []string{"web"}}), May: func(o firetest.Object) bool { return o.Kind != "" && o.Namespace == "web" }}
	if a := build(web, firetest.Object{}, from); a == nil || a.Count != 1 || a.Words() != "1 alert was already active when this window starts" {
		t.Errorf("a viewer of web: %+v", a)
	}
	// The search of another object's name would show these as well: the
	// link is of the moment alone.
	if a := build(all, firetest.Object{Cluster: cluster, Kind: "Pod", Namespace: "web", Name: "shop-1"}, from); a == nil || a.Count != 1 || a.Link != asOf+"&q=shop-1" {
		t.Errorf("a pod: %+v", a)
	}
	// Nothing wrong then: nothing to say.
	if a := build(all, engine, zero.Add(-9*time.Hour)); a != nil {
		t.Errorf("09:00: %+v", a)
	}
	// Before the history began, and before the store's data.
	if a := build(all, engine, zero.Add(-50*time.Hour)); a == nil || a.Count != 0 || a.Link != "" || a.Words() != "" ||
		!strings.HasPrefix(a.UnreadWords(), "The Kubernetes alerts already active when this window starts are not known: the history of alerts goes back to 2026-12-02T18:00:00Z.") {
		t.Errorf("before the history: %+v %s", a, a.UnreadWords())
	}
}

// TestASourceOfAlertsThatCannotBeReadIsNotNone: the history away, no
// store, a store that does not answer, and one whose data starts later are
// each said; what the other source counted stays.
func TestASourceOfAlertsThatCannotBeReadIsNotNone(t *testing.T) {
	one := func(context.Context, []string, time.Time) ([]alerthistory.Alert, error) {
		return []alerthistory.Alert{{Cluster: cluster, Kind: views.AlertNode, ObjectKind: "Node", Name: "w-07", Severity: views.SevFailed}}, nil
	}
	req := Request{Cluster: cluster, From: zero.Add(-time.Hour), To: zero}
	store := func(context.Context, string) (time.Duration, clusteralerts.Store) {
		return 30 * time.Second, clusteralerts.Store{}
	}
	firing := canned{"ALERTS": {{Labels: map[string]string{"alertname": "DiskFull", "severity": "critical", "node": "w-07"}, Points: []metrics.Point{{T: req.From, V: 1}}}}}
	for name, tc := range map[string]struct {
		o     Options
		v     Viewer
		count int
		want  string
	}{
		"both read": {Options{Active: one, Store: store}, Viewer{Querier: firing, May: everyone}, 2, ""},
		"no store":  {Options{Active: one}, Viewer{May: everyone}, 1, "The Prometheus alerts already active when this window starts are not known: " + CutNoStore + "."},
		"the history away": {Options{Active: func(context.Context, []string, time.Time) ([]alerthistory.Alert, error) {
			return nil, errors.New("the database is away")
		}, Store: store}, Viewer{Querier: firing, May: everyone}, 1, "The Kubernetes alerts already active when this window starts are not known: the database is away."},
		"no history": {Options{Store: store}, Viewer{Querier: firing, May: everyone}, 1, "The Kubernetes alerts already active when this window starts are not known: this console keeps no history of alerts."},
		"a young store": {Options{Active: one, Store: store, Reach: func(context.Context, string) *metrics.Reach { return &metrics.Reach{From: zero.Add(-30 * time.Minute)} }}, Viewer{Querier: firing, May: everyone}, 1,
			"The Prometheus alerts already active when this window starts are not known: the cluster's store holds data from 2026-12-04T17:30:00Z on."},
	} {
		a, err := New(tc.o).Build(context.Background(), tc.v, req)
		if err != nil {
			t.Fatal(err)
		}
		if a.Already == nil || a.Already.Count != tc.count || a.Already.UnreadWords() != tc.want {
			t.Errorf("%s: %+v %q", name, a.Already, a.Already.UnreadWords())
		}
	}
}

// TestAWatsonCommandOnAnyObjectOfANamespaceMX49: a Watson command on a
// ConfigMap, a Secret or a claim is shown to whoever may see its namespace,
// and to no viewer of another; its link to the record only to who may see
// the record, a Secret's found by the start of its line. One that names a
// namespace or a storage class too, or alone, is the record's viewers'
// only. A claim's own timeline and a ConfigMap's have their commands.
func TestAWatsonCommandOnAnyObjectOfANamespaceMX49(t *testing.T) {
	obj := func(kind, ns, name string) firetest.Object {
		return firetest.Object{Cluster: cluster, Kind: kind, Namespace: ns, Name: name}
	}
	act := func(min int, words, search string, others bool, on ...firetest.Object) planned.Act {
		return planned.Act{Change: planned.Change{Kind: planned.KindWatsonCommand, Words: "Watson: " + words, Search: search, Began: zero.Add(time.Duration(min-60) * time.Minute)}, Objects: on, Others: others}
	}
	list := []planned.Act{
		act(1, "kubectl annotate configmap app-config -n web note=v2 --overwrite", "", false, obj("ConfigMap", "web", "app-config")),
		act(2, "kubectl annotate secret db-creds --overwrite password=*** -n web", "kubectl annotate secret db-creds -n web --overwrite", false, obj("Secret", "web", "db-creds")),
		act(3, "kubectl patch pvc data-0 -n web --type merge", "", false, obj("PersistentVolumeClaim", "web", "data-0")),
		act(4, "kubectl label configmap engine-config -n analytics team=red", "", false, obj("ConfigMap", "analytics", "engine-config")),
		act(5, "kubectl label configmap/app-config namespace/web team=red -n web", "", true, obj("ConfigMap", "web", "app-config")),
		act(6, "kubectl label namespace web team=red", "", true),
	}
	svc := New(Options{Acted: func(context.Context, string, time.Time, time.Time) ([]planned.Act, error) { return list, nil }})
	lines := func(v Viewer, o firetest.Object) []string {
		t.Helper()
		a, err := svc.Build(context.Background(), v, Request{Cluster: cluster, Object: o, From: zero.Add(-time.Hour), To: zero, Show: ShowChanges})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range a.Events {
			out = append(out, e.Text+" | "+e.Object.Kind+" "+e.Object.Namespace+"/"+e.Object.Name+" | "+e.Link)
		}
		return out
	}
	audit := "#/observability/activity/audit?action=watson.approve&cluster=lakehouse-prod&q="
	admin := Viewer{May: everyone, MayRecord: func(string) bool { return true }}
	want := []string{
		"Watson: kubectl annotate configmap app-config -n web note=v2 --overwrite | ConfigMap web/app-config | " + audit + "kubectl+annotate+configmap+app-config+-n+web+note%3Dv2+--overwrite",
		"Watson: kubectl annotate secret db-creds --overwrite password=*** -n web | Secret web/db-creds | " + audit + "kubectl+annotate+secret+db-creds+-n+web+--overwrite",
		"Watson: kubectl patch pvc data-0 -n web --type merge | PersistentVolumeClaim web/data-0 | " + audit + "kubectl+patch+pvc+data-0+-n+web+--type+merge",
		"Watson: kubectl label configmap engine-config -n analytics team=red | ConfigMap analytics/engine-config | " + audit + "kubectl+label+configmap+engine-config+-n+analytics+team%3Dred",
		"Watson: kubectl label configmap/app-config namespace/web team=red -n web | ConfigMap web/app-config | " + audit + "kubectl+label+configmap%2Fapp-config+namespace%2Fweb+team%3Dred+-n+web",
		"Watson: kubectl label namespace web team=red |  / | " + audit + "kubectl+label+namespace+web+team%3Dred",
	}
	if got := lines(admin, firetest.Object{}); !slices.Equal(got, want) {
		t.Errorf("who sees all:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	web := Viewer{May: func(o firetest.Object) bool { return o.Namespace == "web" }}
	want = []string{
		"Watson: kubectl annotate configmap app-config -n web note=v2 --overwrite | ConfigMap web/app-config | ",
		"Watson: kubectl annotate secret db-creds --overwrite password=*** -n web | Secret web/db-creds | ",
		"Watson: kubectl patch pvc data-0 -n web --type merge | PersistentVolumeClaim web/data-0 | ",
	}
	if got := lines(web, firetest.Object{}); !slices.Equal(got, want) {
		t.Errorf("a viewer of web:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	other := Viewer{May: func(o firetest.Object) bool { return o.Namespace == "shop" }}
	if got := lines(other, firetest.Object{}); len(got) != 0 {
		t.Errorf("a viewer of shop:\n%s", strings.Join(got, "\n"))
	}
	// An object's own timeline: the claim's, the ConfigMap's (without the
	// line that names a namespace too, for a viewer of web).
	if got := lines(web, obj("PersistentVolumeClaim", "web", "data-0")); !slices.Equal(got, want[2:]) {
		t.Errorf("the claim's:\n%s", strings.Join(got, "\n"))
	}
	if got := lines(web, obj("ConfigMap", "web", "app-config")); !slices.Equal(got, want[:1]) {
		t.Errorf("the ConfigMap's:\n%s", strings.Join(got, "\n"))
	}
	if got := lines(admin, obj("ConfigMap", "web", "app-config")); len(got) != 2 || !strings.Contains(got[1], "namespace/web") {
		t.Errorf("the ConfigMap's, who sees all:\n%s", strings.Join(got, "\n"))
	}
}
