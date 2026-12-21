package casework

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// --- A case's evidence snapshot (Phase 14 M3, MX-28) ---

// leakZero is the moment leak-after-rollout is anchored at: the rollout.
var leakZero = time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC)

// simStore is the simulated store running leak-after-rollout, on a clock
// the test moves, asked as the console asks it.
type simStore struct {
	p     *promsim.Prometheus
	mu    sync.Mutex
	t     time.Time
	q     firetest.Querier
	asked []string
}

func (s *simStore) now() time.Time  { s.mu.Lock(); defer s.mu.Unlock(); return s.t }
func (s *simStore) set(t time.Time) { s.mu.Lock(); s.t = t; s.mu.Unlock() }

func (s *simStore) Query(ctx context.Context, q string, at time.Time) (metrics.Result, error) {
	return s.q.Query(ctx, q, at)
}

func (s *simStore) QueryRange(ctx context.Context, q string, r metrics.Range) (metrics.Result, error) {
	s.mu.Lock()
	s.asked = append(s.asked, q)
	s.mu.Unlock()
	return s.q.QueryRange(ctx, q, r)
}

func newSimStore(t *testing.T) *simStore {
	t.Helper()
	s := &simStore{t: leakZero.Add(3 * time.Hour)}
	p, err := promsim.New(promsim.Options{Now: s.now})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start("leak-after-rollout", leakZero); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Cluster: "prod", Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	client := metrics.NewClient(tr, metrics.Limits{CacheFor: -1}, nil, nil, s.now)
	sc, err := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{Exporters: []string{"monitoring", "kube-system"}})
	if err != nil {
		t.Fatal(err)
	}
	s.p, s.q = p, firetest.Bind(client, sc)
	return s
}

// evidenceOn wires a world's snapshot: in the database's tables when the
// cases are, else in memory.
func evidenceOn(w *world, console func(ctx context.Context, cluster string) (firetest.Querier, time.Duration, error)) issues.EvidenceStore {
	var st issues.EvidenceStore = issues.NewEvidenceMemory()
	if pg, ok := w.objects.(*issues.CasesPG); ok {
		st = issues.NewEvidencePG(pg.DB)
	}
	w.svc.SetEvidence(EvidenceOptions{Store: st, Console: console})
	return st
}

// queryEngineMemory is the drawers' chart of the query-engine's memory: a
// line for each pod's working set, and the pods' request and limit, as
// the catalogue writes them.
func queryEngineMemory(t *testing.T, w metrics.Window) metrics.Chart {
	t.Helper()
	charts, err := metrics.Catalogue(metrics.Target{Kind: metrics.ChartWorkload, Namespace: "analytics", Name: "query-engine", WorkloadKind: "deployments"}, w)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range charts {
		if c.Key == "memory" {
			return c
		}
	}
	t.Fatal("no memory chart")
	return metrics.Chart{}
}

var queryEngine = firetest.Object{Cluster: "prod", Kind: "Deployment", Namespace: "analytics", Name: "query-engine"}

// readerScoper is one who sees the namespaces given.
func readerScoper(t *testing.T, g promscope.Grant) metrics.Scoper {
	t.Helper()
	sc, err := promscope.New(g, promscope.Store{Exporters: []string{"monitoring", "kube-system"}})
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

// MX-28 in this part's tree, on the Memory stores (the cases' tables in
// the database mode): the leak raises its trend, which opens its case; the
// case is given its chart, taken as the console from two hours before the
// onset; the store then drops the scenario's data, and the case still
// draws the chart, its lines and points as they were. A reader of another
// namespace is given the chart without the lines, and told so.
func TestACaseKeepsItsChartAfterTheStoreDroppedItMX28(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	s := newSimStore(t)
	st := evidenceOn(w, nil)

	// The trend, raised: its case.
	id, n, _, err := w.svc.OpenForObservation(ctx, leakTrend("trend:prod/0d1", "warning", queryEngine))
	if err != nil {
		t.Fatal(err)
	}
	// Its chart, as Lestrade takes it (decision 25).
	taken := s.now()
	from, to := EvidenceWindow(EvidenceTrend, leakZero, taken)
	if !from.Equal(leakZero.Add(-2*time.Hour)) || !to.Equal(taken) {
		t.Fatalf("the window: %s to %s", from, to)
	}
	win := metrics.Window{Start: from, End: to, Step: EvidenceStep(from, to, 30*time.Second), Rate: 2 * time.Minute, Scrape: 30 * time.Second}
	chart := queryEngineMemory(t, win)
	alert := db.NewID()
	if err := w.svc.Snapshot(ctx, s, id, []EvidenceChartInput{{Cluster: "prod", Chart: chart, Object: queryEngine, From: from, To: to, Step: 30 * time.Second,
		Reason: EvidenceTrend, AlertHistoryID: alert, By: "Lestrade (no AI)"}}); err != nil {
		t.Fatal(err)
	}
	kept, err := st.Charts(ctx, n)
	if err != nil || len(kept) != 1 {
		t.Fatalf("kept: %v %d", err, len(kept))
	}
	c := kept[0]
	if c.Query != chart.Lines[0].Query || !strings.Contains(c.Query, `namespace="analytics"`) || c.Reason != EvidenceTrend || c.AlertHistoryID != alert ||
		c.ObjectKind != "Deployment" || c.ObjectName != "query-engine" || c.Unit != metrics.UnitBytes || c.Metric != "container_memory_working_set_bytes" {
		t.Errorf("the chart: %+v", c)
	}
	if c.Step != 61*time.Second || !c.From.Equal(from) || !c.To.Equal(to) {
		t.Errorf("its window: %s to %s by %s", c.From, c.To, c.Step)
	}
	var mains, limits int
	for _, l := range c.Lines {
		switch l.Role {
		case EvidenceLineMain:
			mains++
		case EvidenceLineLimit:
			limits++
		}
		if l.Namespace != "analytics" || l.Query == "" || len(l.Points) == 0 || len(l.Points) > issues.MaxEvidencePoints {
			t.Errorf("a line: %s %s %q %d points", l.Name, l.Role, l.Namespace, len(l.Points))
		}
	}
	if mains != 2 || limits != 1 {
		t.Fatalf("lines: %d of the pods, %d limits: %+v", mains, limits, c.Lines)
	}
	// The query kept as written, never narrowed: no scoping matcher.
	for _, l := range c.Lines {
		if strings.Contains(l.Query, "namespace=~") {
			t.Errorf("a narrowed query was kept: %s", l.Query)
		}
	}

	// The store drops the scenario's data: the same query matches nothing.
	if !s.p.Stop("leak-after-rollout") {
		t.Fatal("the scenario did not stop")
	}
	res, err := s.QueryRange(ctx, c.Query, metrics.Range{Start: from, End: to, Step: c.Step})
	if err != nil || len(res.Series) != 0 {
		t.Fatalf("the store still has %d series: %v", len(res.Series), err)
	}
	// The case still draws its chart, as the API reads it.
	cluster, charts, err := w.svc.EvidenceOf(ctx, olivia, id)
	if err != nil || cluster != "prod" || len(charts) != 1 {
		t.Fatalf("read: %s %v %d", cluster, err, len(charts))
	}
	all := FilterEvidence(ctx, readerScoper(t, promscope.Grant{All: true, Nodes: true, Volumes: true}), "", charts)
	if len(all) != 1 || len(all[0].Series) != 3 || len(all[0].Cut) != 0 || len(all[0].Series[0].Points) != len(c.Lines[0].Points) {
		t.Fatalf("after the drop: %+v", all)
	}
	b, _ := json.Marshal(map[string]any{"charts": all})
	for _, want := range []string{`"reason":"trend"`, `"stepSeconds":61`, `"role":"main"`, `"role":"limit"`, `"object":{"kind":"Deployment","namespace":"analytics","name":"query-engine"}`, `"points":[[`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the answer lacks %s: %.400s", want, b)
		}
	}
	// One who sees analytics sees it all; one who sees only batch sees
	// the chart without its lines, and is told why.
	if v := FilterEvidence(ctx, readerScoper(t, promscope.Grant{Namespaces: []string{"analytics"}}), "", charts); len(v[0].Series) != 3 || len(v[0].Cut) != 0 {
		t.Errorf("a reader of analytics: %+v", v[0])
	}
	v := FilterEvidence(ctx, readerScoper(t, promscope.Grant{Namespaces: []string{"batch"}}), "", charts)
	if len(v) != 1 || len(v[0].Series) != 0 || len(v[0].Cut) == 0 || !strings.Contains(strings.Join(v[0].Cut, " "), "you may not") {
		t.Errorf("a reader of batch: %+v", v)
	}
	// One whose rights cannot be asked is given no line.
	if v := FilterEvidence(ctx, nil, "The connection is not running", charts); len(v[0].Series) != 0 || !strings.Contains(v[0].Cut[0], "The connection is not running") {
		t.Errorf("no scoper: %+v", v)
	}
}

// A node's chart keeps its lines of no namespace: one who may list nodes
// sees node exporter's lines, but not what the pods of every namespace
// request on it, which the console took across them all; one who sees
// every namespace sees both, and one who may not list nodes neither.
func TestANodesLinesAreForWhoMayReadThem(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	pts := []issues.EvidencePoint{{At: at, Value: 1}, {At: at.Add(time.Minute), Value: 2}}
	chart := issues.EvidenceChart{ID: db.NewID(), Cluster: "prod", Title: "Memory", Unit: "bytes", ObjectKind: "Node", ObjectName: "w-07",
		Query: `node_memory_MemTotal_bytes{instance=~"192\\.0\\.2\\.17:[0-9]+"} - node_memory_MemAvailable_bytes{instance=~"192\\.0\\.2\\.17:[0-9]+"}`,
		From:  at, To: at.Add(time.Minute), Step: time.Minute, Reason: EvidenceAnomaly, TakenAt: at,
		Lines: []issues.EvidenceLine{
			{Name: "in use", Role: EvidenceLineMain, Query: `node_memory_MemTotal_bytes{instance=~"192\\.0\\.2\\.17:[0-9]+"} - node_memory_MemAvailable_bytes{instance=~"192\\.0\\.2\\.17:[0-9]+"}`, Points: pts},
			{Name: "requested by pods", Role: "requested", Query: `sum(kube_pod_container_resource_requests{node="w-07", resource="memory"})`, Points: pts},
			{Name: "allocatable", Role: "allocatable", Query: `kube_node_status_allocatable{node="w-07", resource="memory"}`, Points: pts},
		}}
	roles := func(v EvidenceView) string {
		var out []string
		for _, s := range v.Series {
			out = append(out, s.Role)
		}
		return strings.Join(out, ",")
	}
	nodes := FilterEvidence(ctx, readerScoper(t, promscope.Grant{Namespaces: []string{"analytics"}, Nodes: true}), "", []issues.EvidenceChart{chart})
	if got := roles(nodes[0]); got != "main,allocatable" || len(nodes[0].Cut) != 1 {
		t.Errorf("one who may list nodes: %s %v", got, nodes[0].Cut)
	}
	if got := roles(FilterEvidence(ctx, readerScoper(t, promscope.Grant{All: true, Nodes: true}), "", []issues.EvidenceChart{chart})[0]); got != "main,requested,allocatable" {
		t.Errorf("one who sees everything: %s", got)
	}
	none := FilterEvidence(ctx, readerScoper(t, promscope.Grant{Namespaces: []string{"analytics"}}), "", []issues.EvidenceChart{chart})
	if got := roles(none[0]); got != "" || len(none[0].Cut) != 1 || !strings.Contains(none[0].Cut[0], "3 lines are left out") {
		t.Errorf("one who may not list nodes: %q %v", got, none[0].Cut)
	}
}

// At the case's completion its charts are extended to the close, asked
// again as the console, when the store still reaches their start; a
// chart whose start the store has forgotten keeps what it was.
func TestTheSnapshotIsExtendedToTheCompletion(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	s := newSimStore(t)
	console := func(context.Context, string) (firetest.Querier, time.Duration, error) {
		return s, 30 * time.Second, nil
	}
	st := evidenceOn(w, console)
	id, n, _, err := w.svc.OpenForObservation(ctx, leakTrend("trend:prod/0e1", "warning", queryEngine))
	if err != nil {
		t.Fatal(err)
	}
	from, to := leakZero.Add(-time.Hour), leakZero.Add(time.Hour)
	win := metrics.Window{Start: from, End: to, Step: time.Minute, Rate: 2 * time.Minute, Scrape: 30 * time.Second}
	if err := w.svc.Snapshot(ctx, s, id, []EvidenceChartInput{{Cluster: "prod", Chart: queryEngineMemory(t, win), Object: queryEngine, From: from, To: to, Step: 30 * time.Second, Reason: EvidenceTrend}}); err != nil {
		t.Fatal(err)
	}
	before, _ := st.Charts(ctx, n)
	// Closed two hours later: the chart reaches the close.
	w.now = leakZero.Add(3 * time.Hour)
	s.set(w.now)
	if _, err := w.svc.Close(ctx, id, CloseInput{Outcome: issues.OutcomeNoAction, Explanation: "The leak was fixed in 4.2.1."}, olivia); err != nil {
		t.Fatal(err)
	}
	w.svc.wg.Wait()
	after, _ := st.Charts(ctx, n)
	if len(after) != 1 || after[0].RefreshedAt == nil || !after[0].To.Equal(w.now) || !after[0].From.Equal(from) || after[0].ID != before[0].ID || len(after[0].Lines) != len(before[0].Lines) {
		t.Fatalf("extended: %+v", after)
	}
	var last time.Time
	for _, l := range after[0].Lines {
		if at := l.Points[len(l.Points)-1].At; at.After(last) {
			last = at
		}
	}
	if last.Before(w.now.Add(-2 * after[0].Step)) {
		t.Errorf("the extended chart ends at %s, the close at %s", last, w.now)
	}
	// Another case whose store has forgotten its start keeps its chart.
	id2, n2, _, err := w.svc.OpenForObservation(ctx, leakTrend("trend:prod/0e2", "warning", firetest.Object{Cluster: "prod", Kind: "Deployment", Namespace: "analytics", Name: "query-engine-two"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put(ctx, n2, before[0]); err != nil {
		t.Fatal(err)
	}
	s.p.Stop("leak-after-rollout")
	w.now = w.now.Add(time.Hour)
	if _, err := w.svc.Close(ctx, id2, CloseInput{Outcome: issues.OutcomeNoAction, Explanation: "Gone."}, olivia); err != nil {
		t.Fatal(err)
	}
	w.svc.wg.Wait()
	kept, _ := st.Charts(ctx, n2)
	if len(kept) != 1 || kept[0].RefreshedAt != nil || !kept[0].To.Equal(to) || len(kept[0].Lines[0].Points) != len(before[0].Lines[0].Points) {
		t.Errorf("a chart the store forgot was changed: %+v", kept)
	}
}

// A chart copied from the Timeline names its lines "pod …" (MX-76): asked
// again at the close, they are named so still; a line named by the pod
// alone stays so.
func TestAChartFromTheTimelineKeepsItsLinesNamesMX76(t *testing.T) {
	ch := chartOf(issues.EvidenceChart{Title: "Memory of Deployment query-engine", Lines: []issues.EvidenceLine{
		{Name: "pod query-engine-7c8b5-x2x2x", Role: EvidenceLineMain, By: "pod", Query: "sum by (pod) (x)"},
		{Name: "query-engine-7c8b5-y3y3y", Role: EvidenceLineMain, By: "pod", Query: "sum by (pod) (y)"},
	}})
	if len(ch.Lines) != 2 || !ch.Lines[0].Labelled || ch.Lines[1].Labelled {
		t.Errorf("%+v", ch.Lines)
	}
}

// The snapshot travels with its case in a backup: a restore on a console
// without the case brings its chart back once, and a second restore of
// the same file doubles nothing.
func TestTheSnapshotIsInTheBackupOnce(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	s := newSimStore(t)
	evidenceOn(w, nil)
	id, _, _, err := w.svc.OpenForObservation(ctx, leakTrend("trend:prod/0f1", "warning", queryEngine))
	if err != nil {
		t.Fatal(err)
	}
	from, to := leakZero.Add(-time.Hour), leakZero.Add(time.Hour)
	win := metrics.Window{Start: from, End: to, Step: time.Minute, Rate: 2 * time.Minute, Scrape: 30 * time.Second}
	if err := w.svc.Snapshot(ctx, s, id, []EvidenceChartInput{{Cluster: "prod", Chart: queryEngineMemory(t, win), Object: queryEngine, From: from, To: to, Step: 30 * time.Second, Reason: EvidenceTrend}}); err != nil {
		t.Fatal(err)
	}
	x, err := w.svc.Export(ctx)
	if err != nil || x == nil || len(x.Evidence[id]) != 1 {
		t.Fatalf("exported: %v %+v", err, x)
	}
	raw, err := json.Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	other := setup(t)
	st := evidenceOn(other, nil)
	for i := range 2 {
		if _, _, err := other.svc.Import(ctx, raw, "ada"); err != nil {
			t.Fatalf("restore %d: %v", i+1, err)
		}
		n, _ := number(id)
		got, err := st.Charts(ctx, n)
		if err != nil || len(got) != 1 || len(got[0].Lines) != len(x.Evidence[id][0].Lines) || got[0].Query != x.Evidence[id][0].Query {
			t.Fatalf("after restore %d: %v %+v", i+1, err, got)
		}
		if p, q := got[0].Lines[0].Points, x.Evidence[id][0].Lines[0].Points; len(p) != len(q) || !p[0].At.Equal(q[0].At) || p[0].Value != q[0].Value {
			t.Fatalf("the points came back otherwise")
		}
	}
}
