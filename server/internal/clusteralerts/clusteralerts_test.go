package clusteralerts

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// zero is when the tests' scenarios end or begin.
var zero = time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// store is a simulated Prometheus running scenarios at the zero, and the
// console's client of it.
func store(t *testing.T, label string, scenarios ...string) (*metrics.Client, *clock) {
	t.Helper()
	c := &clock{t: zero}
	p, err := promsim.New(promsim.Options{Now: c.now, ClusterLabel: label})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range scenarios {
		if err := p.Start(s, zero); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Past the cache: the tests move the clock back and forth.
	return metrics.NewClient(tr, metrics.Limits{}, nil, nil, c.now).Fresh(), c
}

// as is the client bound to a grant's scoper.
func as(t *testing.T, c *metrics.Client, g promscope.Grant, st promscope.Store) firetest.Querier {
	t.Helper()
	sc, err := promscope.New(g, st)
	if err != nil {
		t.Fatal(err)
	}
	return firetest.Bind(c, sc)
}

var console = promscope.Grant{All: true, Nodes: true, Volumes: true}

func names(list []Alert) []string {
	var out []string
	for _, a := range list {
		out = append(out, a.Name+" "+a.Object.Kind+" "+a.Object.Namespace+"/"+a.Object.Name+" "+a.Severity)
	}
	return out
}

// TestTheClustersOwnAlertsNowAndAsOf (MX-27): leak-day's rule fires on
// engine-executor-2 and then -4; read from ALERTS now and at a past
// moment, joined to what the store's alerts say of it now, its object
// from its labels and when it began from ALERTS_FOR_STATE.
func TestTheClustersOwnAlertsNowAndAsOf(t *testing.T) {
	c, clk := store(t, "", "leak-day")
	ctx := context.Background()
	q := as(t, c, console, promscope.Store{})
	oom2 := zero.Add(-(time.Hour + 35*time.Minute))
	// As of three minutes after the first restart, from the clock at the
	// zero: nothing fires now, so nothing is said of it.
	at := oom2.Add(3 * time.Minute)
	got, cut, err := Read(ctx, q, ReadOptions{Cluster: "prod", At: at, Alerts: c.Alerts})
	if err != nil || len(cut) != 0 {
		t.Fatal(err, cut)
	}
	if want := []string{"ExecutorRestarting Pod analytics/engine-executor-2 warning"}; !slices.Equal(names(got), want) {
		t.Fatalf("as of %s: %v", at, names(got))
	}
	a := got[0]
	if a.Since == nil || !a.Since.Equal(oom2) || a.Summary != "" || a.Labels["alertname"] != "ExecutorRestarting" || a.Labels["alertstate"] != "" || a.StoreSeverity != "warning" || !strings.HasPrefix(a.Key, "prometheus:ExecutorRestarting:") {
		t.Fatalf("%+v", a)
	}
	// Now, at that moment: the store's alerts give its words.
	clk.set(at)
	got, cut, err = Read(ctx, q, ReadOptions{Cluster: "prod", Alerts: c.Alerts})
	if err != nil || len(cut) != 0 || len(got) != 1 || got[0].Summary != "An engine executor is restarting." || got[0].Description == "" || got[0].Value == "" || !got[0].Since.Equal(oom2) || got[0].Key != a.Key {
		t.Fatalf("now: %+v %v %v", got, err, cut)
	}
	// Pending is not firing.
	clk.set(oom2.Add(time.Minute))
	if got, _, _ := Read(ctx, q, ReadOptions{Cluster: "prod"}); len(got) != 0 {
		t.Fatalf("pending: %v", names(got))
	}
	// A viewer of another namespace sees none of it; one of analytics does.
	clk.set(at)
	other := as(t, c, promscope.Grant{Namespaces: []string{"web"}}, promscope.Store{})
	if got, _, err := Read(ctx, other, ReadOptions{Cluster: "prod", Alerts: c.Alerts}); err != nil || len(got) != 0 {
		t.Fatalf("a viewer of web: %v %v", names(got), err)
	}
	mine := as(t, c, promscope.Grant{Namespaces: []string{"analytics"}}, promscope.Store{})
	if got, _, err := Read(ctx, mine, ReadOptions{Cluster: "prod", Alerts: c.Alerts}); err != nil || len(got) != 1 || got[0].Summary == "" {
		t.Fatalf("a viewer of analytics: %v %v", names(got), err)
	}
}

// fixed is a Querier that answers the same series to every query.
type fixed struct {
	firing, since []metrics.Series
	asked         []string
}

func (f *fixed) Query(_ context.Context, q string, _ time.Time) (metrics.Result, error) {
	f.asked = append(f.asked, q)
	if q == sinceQuery {
		return metrics.Result{Type: "vector", Series: f.since}, nil
	}
	return metrics.Result{Type: "vector", Series: f.firing}, nil
}

func (f *fixed) QueryRange(_ context.Context, q string, _ metrics.Range) (metrics.Result, error) {
	f.asked = append(f.asked, q)
	return metrics.Result{Type: "matrix", Series: f.firing}, nil
}

func series(kv ...string) metrics.Series {
	l := map[string]string{"__name__": "ALERTS", "alertstate": "firing"}
	for i := 0; i+1 < len(kv); i += 2 {
		l[kv[i]] = kv[i+1]
	}
	return metrics.Series{Labels: l, Points: []metrics.Point{{T: zero, V: 1}}}
}

// TestWhatIsLeftOutAndWhatEachIsAbout: the severities as the console says
// them, what says nothing is wrong left out, and the object of each from
// its labels as kube-prometheus-stack's rules label them (read on a real
// one: kube-state-metrics' alerts of a workload carry its own pod).
func TestWhatIsLeftOutAndWhatEachIsAbout(t *testing.T) {
	q := &fixed{firing: []metrics.Series{
		series("alertname", "Watchdog", "severity", "none"),
		series("alertname", "InfoInhibitor", "severity", "none", "namespace", "shop"),
		series("alertname", "CPUThrottlingHigh", "severity", "info", "namespace", "shop", "pod", "web-1"),
		series("alertname", "KubeStatefulSetReplicasMismatch", "severity", "warning", "namespace", "shop", "statefulset", "db",
			"job", "kube-state-metrics", "pod", "kube-state-metrics-5d8f6b7c9-x4k2m", "container", "kube-state-metrics"),
		series("alertname", "KubePodCrashLooping", "severity", "warning", "namespace", "shop", "pod", "web-1", "container", "web", "job", "kube-state-metrics"),
		series("alertname", "KubeNodeNotReady", "severity", "warning", "node", "w-07", "namespace", "monitoring", "job", "kube-state-metrics", "pod", "kube-state-metrics-5d8f6b7c9-x4k2m"),
		series("alertname", "KubePersistentVolumeFillingUp", "severity", "critical", "namespace", "shop", "persistentvolumeclaim", "data-db-0", "job", "kubelet"),
		series("alertname", "NodeFilesystemSpaceFillingUp", "severity", "critical", "namespace", "monitoring", "job", "node-exporter", "instance", "192.0.2.17:9100", "pod", "node-exporter-abc12"),
		series("alertname", "ShopQueueStuck", "severity", "page", "namespace", "shop"),
		series("alertname", "EtcdNoLeader"),
	}}
	got, _, err := Read(context.Background(), q, ReadOptions{Cluster: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"EtcdNoLeader Cluster / warning",
		"KubeNodeNotReady Node /w-07 warning",
		"KubePersistentVolumeFillingUp PersistentVolumeClaim shop/data-db-0 error",
		"KubePodCrashLooping Pod shop/web-1 warning",
		"KubeStatefulSetReplicasMismatch StatefulSet shop/db warning",
		"NodeFilesystemSpaceFillingUp Cluster / error",
		"ShopQueueStuck Namespace shop/shop warning",
	}
	g := names(got)
	slices.Sort(g)
	if !slices.Equal(g, want) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(g, "\n"), strings.Join(want, "\n"))
	}
	// With the cluster's cache, node exporter's instance names its node.
	resolve := func(l map[string]string) metrics.Object {
		if l["instance"] == "192.0.2.17:9100" {
			return metrics.Object{Kind: metrics.ObjectNode, Name: "w-07"}
		}
		return byLabels(l)
	}
	got, _, _ = Read(context.Background(), q, ReadOptions{Cluster: "prod", Resolve: resolve})
	for _, a := range got {
		if a.Name == "NodeFilesystemSpaceFillingUp" && (a.Object.Kind != "Node" || a.Object.Name != "w-07" || a.Object.Node != "w-07" || a.Object.Namespace != "") {
			t.Errorf("through the cache: %+v", a.Object)
		}
	}
	if !slices.Equal(q.asked, []string{firingQuery, sinceQuery, firingQuery, sinceQuery}) {
		t.Errorf("asked %v", q.asked)
	}
}

// TestASharedStoresAlertsAreThisClustersOnly: on a store several clusters
// share, the store's alerts are joined only where they carry this
// cluster's label; the key is the same whether the label is on or not.
func TestASharedStoresAlertsAreThisClustersOnly(t *testing.T) {
	c, clk := store(t, "cluster=prod", "leak-day")
	oom2 := zero.Add(-(time.Hour + 35*time.Minute))
	clk.set(oom2.Add(3 * time.Minute))
	st := Store{ClusterLabel: "cluster", ClusterValue: "prod"}
	ctx := context.Background()
	q := as(t, c, console, promscope.Store{ClusterLabel: "cluster", Cluster: "prod"})
	got, _, err := Read(ctx, q, ReadOptions{Cluster: "prod", Alerts: c.Alerts, Store: st})
	if err != nil || len(got) != 1 || got[0].Summary == "" || got[0].Labels["cluster"] != "prod" {
		t.Fatalf("%+v %v", got, err)
	}
	// Another cluster's label: the store's alerts are not this cluster's.
	got2, _, _ := Read(ctx, q, ReadOptions{Cluster: "prod", Alerts: c.Alerts, Store: Store{ClusterLabel: "cluster", ClusterValue: "dev"}})
	if len(got2) != 1 || got2[0].Summary != "" {
		t.Fatalf("joined to another cluster's: %+v", got2)
	}
	// The key leaves the cluster's label out.
	own, _ := store(t, "", "leak-day")
	own2, _, _ := Read(ctx, as(t, own, console, promscope.Store{}), ReadOptions{Cluster: "prod", At: oom2.Add(3 * time.Minute)})
	if len(own2) != 1 || own2[0].Key != got[0].Key {
		t.Fatalf("keys %v and %v", own2, got[0].Key)
	}
}

// TestFiringsOverAWindow: the Timeline's runs of the cluster's own alerts
// over leak-day's afternoon, each from its first firing evaluation.
func TestFiringsOverAWindow(t *testing.T) {
	c, _ := store(t, "", "leak-day")
	q := as(t, c, console, promscope.Store{})
	from, to := zero.Add(-6*time.Hour), zero
	got, _, err := Firings(context.Background(), q, "prod", from, to, 30*time.Second, Store{}, nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	oom2, oom4 := zero.Add(-(time.Hour + 35*time.Minute)), zero.Add(-time.Hour)
	if f := got[0]; f.Object.Name != "engine-executor-2" || !f.From.Equal(oom2.Add(2*time.Minute)) || !f.To.Equal(oom2.Add(4*time.Minute)) || !f.Began {
		t.Errorf("first: %s from %s to %s", f.Object.Name, f.From.Sub(zero), f.To.Sub(zero))
	}
	if f := got[1]; f.Object.Name != "engine-executor-4" || !f.From.Equal(oom4.Add(2*time.Minute)) {
		t.Errorf("second: %s from %s", f.Object.Name, f.From.Sub(zero))
	}
	// A window that starts while it fires says it may have begun before.
	got, _, _ = Firings(context.Background(), q, "prod", oom2.Add(3*time.Minute), to, 30*time.Second, Store{}, nil)
	if len(got) != 2 || got[0].Began {
		t.Fatalf("%+v", got)
	}
}

// TestTheWatcherDiagnosesWhatFiresAfterItsFirstLook (MX-27): the leader
// diagnoses an alert it sees firing for the first time, once, by its
// severity; what fires at its first look counts as seen; a standby
// diagnoses nothing.
func TestTheWatcherDiagnosesWhatFiresAfterItsFirstLook(t *testing.T) {
	c, clk := store(t, "", "leak-day")
	oom2, oom4 := zero.Add(-(time.Hour + 35*time.Minute)), zero.Add(-time.Hour)
	var fired []jobs.Event
	leads := true
	w := NewWatcher(Options{
		Clusters: func() []Cluster { return []Cluster{{ID: "prod", Name: "Production"}} },
		Source: func(ctx context.Context, cluster string) (Source, error) {
			return Source{Querier: as(t, c, console, promscope.Store{}), Alerts: c.Alerts}, nil
		},
		Diagnose: func(ev jobs.Event) int { fired = append(fired, ev); return 1 },
		Leads:    func() bool { return leads },
		Now:      clk.now,
	})
	ctx := context.Background()
	// The first look, while executor-2's fires: seen, not diagnosed.
	clk.set(oom2.Add(3 * time.Minute))
	if n := w.Look(ctx); n != 0 {
		t.Fatalf("the first look diagnosed %d", n)
	}
	clk.set(oom2.Add(3*time.Minute + 30*time.Second))
	if n := w.Look(ctx); n != 0 {
		t.Fatal("diagnosed again")
	}
	// executor-4's fires later: diagnosed once.
	clk.set(oom4.Add(2 * time.Minute))
	if n := w.Look(ctx); n != 1 || len(fired) != 1 {
		t.Fatalf("%d diagnoses", len(fired))
	}
	ev := fired[0]
	a, ok := ev.Data.(jobs.Alert)
	if !ok || ev.Kind != jobs.EventAlert || ev.Severity != jobs.SeverityWarning || !strings.HasPrefix(ev.Key, "prometheus:prod/prometheus:ExecutorRestarting:") ||
		a.Kind != Kind || a.ObjectKind != "Pod" || a.Name != "engine-executor-4" || a.Namespace != "analytics" || a.Reason != "ExecutorRestarting" || a.Fingerprint != "" || !a.Began.Equal(oom4) ||
		!strings.Contains(a.Message, "An engine executor is restarting.") || !strings.Contains(ev.Label, "Production") {
		t.Fatalf("%+v %+v", ev, a)
	}
	clk.set(oom4.Add(150 * time.Second))
	if n := w.Look(ctx); n != 0 {
		t.Fatal("diagnosed again")
	}
	// A standby diagnoses nothing, and forgets: when it leads, what fires
	// is seen.
	leads = false
	clk.set(oom4.Add(3 * time.Minute))
	if n := w.Look(ctx); n != 0 {
		t.Fatal("a standby diagnosed")
	}
	leads = true
	if n := w.Look(ctx); n != 0 || len(fired) != 1 {
		t.Fatal("the new leader diagnosed what fired before it led")
	}
	// Once it stops firing it is forgotten; a cluster that cannot be
	// asked is skipped.
	clk.set(zero)
	if n := w.Look(ctx); n != 0 {
		t.Fatal("diagnosed at the end")
	}
	w.o.Source = func(context.Context, string) (Source, error) { return Source{}, metrics.ErrNoSource }
	if n := w.Look(ctx); n != 0 {
		t.Fatal("a cluster with no source")
	}
}

// TestTheWatcherForgetsAnAlertOnlyOnceItIsKnownToHaveStopped: an empty
// answer after a restart of Prometheus, or one that was cut, makes nothing
// that fired before new; an alert gone for ForgetAfter is.
func TestTheWatcherForgetsAnAlertOnlyOnceItIsKnownToHaveStopped(t *testing.T) {
	at := zero
	firing, cut := []string{"A", "B"}, false
	n := 0
	w := NewWatcher(Options{
		Clusters: func() []Cluster { return []Cluster{{ID: "prod"}} },
		Source: func(context.Context, string) (Source, error) {
			return Source{Querier: answering(func() metrics.Result {
				var r metrics.Result
				for _, a := range firing {
					r.Series = append(r.Series, metrics.Series{Labels: map[string]string{"alertname": a, "alertstate": "firing", "severity": "warning"}, Points: []metrics.Point{{T: at, V: 1}}})
				}
				if cut {
					r.Cut = []string{"only the first 1000 series are kept"}
				}
				return r
			})}, nil
		},
		Diagnose: func(jobs.Event) int { n++; return 1 },
		Now:      func() time.Time { return at },
	})
	look := func(what string, after time.Duration, isCut bool, want int, names ...string) {
		t.Helper()
		at, firing, cut = at.Add(after), names, isCut
		if got := w.Look(context.Background()); got != want {
			t.Fatalf("%s: %d diagnosed, want %d", what, got, want)
		}
	}
	look("the first look", 0, false, 0, "A", "B")
	look("Prometheus restarted", 30*time.Second, false, 0)
	look("and holds them back", 10*time.Minute, false, 0)
	look("the same fire again", time.Minute, false, 0, "A", "B")
	look("a cut answer", time.Minute, true, 0, "A")
	look("a cut answer much later", 2*ForgetAfter, true, 0, "A")
	look("whole again", time.Minute, false, 0, "A", "B")
	look("B stops", time.Minute, false, 0, "A")
	look("for long enough", ForgetAfter, false, 0, "A")
	look("and fires again", time.Minute, false, 1, "A", "B")
}

// answering answers every question the same way.
type answering func() metrics.Result

func (a answering) Query(context.Context, string, time.Time) (metrics.Result, error) { return a(), nil }
func (a answering) QueryRange(context.Context, string, metrics.Range) (metrics.Result, error) {
	return a(), nil
}

// TestTheEventOfAnError: a critical alert is diagnosed as an error, so a
// job that takes only errors takes it.
func TestTheEventOfAnError(t *testing.T) {
	ev := Event(Alert{Cluster: "prod", Key: "prometheus:X:1", Name: "X", Severity: SeverityError, Object: firetest.Object{Kind: "Node", Name: "w-07", Node: "w-07"}}, "")
	a := ev.Data.(jobs.Alert)
	if ev.Severity != jobs.SeverityError || a.Severity != jobs.SeverityError || a.Name != "w-07" || ev.Key != "prometheus:prod/prometheus:X:1" || a.Message != "The cluster's Prometheus rule X is firing." || !strings.Contains(ev.Label, "node w-07 in prod") {
		t.Fatalf("%+v %+v", ev, a)
	}
	ev = Event(Alert{Cluster: "prod", Key: "k", Name: "Y", Severity: SeverityWarning, Object: firetest.Object{Kind: "Cluster"}}, "Production")
	if a := ev.Data.(jobs.Alert); a.Name != "Production" || !strings.Contains(ev.Label, "the cluster") {
		t.Fatalf("%+v", ev)
	}
}
