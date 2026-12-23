package profiles

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/stats"
)

var t0 = time.Date(2026, 12, 4, 14, 2, 0, 0, time.UTC)

// stores are both stores; each test runs against each (database.md,
// *Writing a domain's repository*).
func stores() map[string]func(t *testing.T) Store {
	return map[string]func(t *testing.T) Store{
		"memory": func(*testing.T) Store { return NewMemory() },
		"pg":     func(t *testing.T) Store { return NewPG(dbtest.Open(t)) },
	}
}

func executor() firetest.Object {
	return firetest.Object{Cluster: "c1", Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}
}

func sample(pass string, at time.Time) stats.Profile {
	v := 8.0 * (1 << 30)
	return stats.Profile{PassID: pass, Object: executor(), WatchedFor: stats.WatchedCatalogue, CatalogueKey: "workload.memory-floor",
		Metric: "container_memory_working_set_bytes", Query: `sum by (namespace, pod) (container_memory_working_set_bytes{namespace="analytics",pod=~"engine-executor-[0-9]+"})`,
		Kind: stats.ProfileOscillating, Median: 2.5 * (1 << 30), MAD: 0.2 * (1 << 30), Low: 2e9, High: 3.2e9, Min: 1.9e9, Max: 3.3e9,
		Cycle: 20 * time.Minute, LongestMedianGap: 40 * time.Minute, Limit: &stats.Limit{Value: v, Text: "the memory limit"},
		HistoryStart: at.Add(-14 * 24 * time.Hour), HistoryEnd: at, Samples: 4032, Series: 6, Excluded: 30 * time.Minute, ProfiledAt: at,
		Exclusions: []stats.Span{{From: at.Add(-50 * time.Hour), To: at.Add(-49*time.Hour - 30*time.Minute), Reason: stats.SpanEarlyWarning, Ref: "00000000-0000-4000-8000-0000000000aa"}}}
}

// A profile is kept in place by what it is of, with its exclusions; read
// by the object, the item and the metric; a pass is recorded, ended and
// read back as the last one (MX-11).
func TestTheProfilesAreKeptAndReadBack(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			s := mk(t)
			ctx := context.Background()
			pass := Pass{ID: db.NewID(), Cluster: "c1", Started: t0}
			if err := s.StartPass(ctx, pass); err != nil {
				t.Fatal(err)
			}
			if n, last, err := s.Watched(ctx, "c1"); err != nil || n != 0 || last == nil || last.State != PassRunning {
				t.Fatalf("watched while running: %d %+v %v", n, last, err)
			}
			p := sample(pass.ID, t0.Add(time.Minute))
			if err := s.Upsert(ctx, []stats.Profile{p}); err != nil {
				t.Fatal(err)
			}
			got, ok, err := s.Profile(ctx, "c1", "workload.memory-floor", "container_memory_working_set_bytes", executor())
			if err != nil || !ok {
				t.Fatalf("profile: %v %v", ok, err)
			}
			if got.ID == "" || got.PassID != pass.ID || got.Kind != stats.ProfileOscillating || got.Cycle != 20*time.Minute || got.Limit == nil ||
				got.Limit.Value != p.Limit.Value || got.Limit.Text != "the memory limit" || got.Series != 6 || got.Excluded != 30*time.Minute {
				t.Fatalf("read back: %+v", got)
			}
			if len(got.Exclusions) != 1 || got.Exclusions[0].Reason != stats.SpanEarlyWarning || !got.Exclusions[0].From.Equal(p.Exclusions[0].From) {
				t.Fatalf("its exclusions: %+v", got.Exclusions)
			}
			// Upserted in place: the same row, the new figures, the exclusions
			// replaced.
			p2 := p
			p2.Median, p2.Exclusions, p2.ProfiledAt = 3e9, nil, t0.Add(2*time.Minute)
			if err := s.Upsert(ctx, []stats.Profile{p2}); err != nil {
				t.Fatal(err)
			}
			again, _, _ := s.Profile(ctx, "c1", "workload.memory-floor", "container_memory_working_set_bytes", executor())
			if again.ID != got.ID || again.Median != 3e9 || len(again.Exclusions) != 0 {
				t.Fatalf("upserted: %+v", again)
			}
			if list, err := s.Of(ctx, "c1", executor()); err != nil || len(list) != 1 {
				t.Fatalf("of the object: %+v %v", list, err)
			}
			if list, err := s.Of(ctx, "c2", executor()); err != nil || len(list) != 0 {
				t.Fatalf("another cluster's: %+v %v", list, err)
			}
			e := t0.Add(3 * time.Minute)
			pass.Ended, pass.State, pass.Profiled, pass.Capped, pass.Queries = &e, PassDone, 1, 4, 12
			if err := s.EndPass(ctx, pass); err != nil {
				t.Fatal(err)
			}
			n, last, err := s.Watched(ctx, "c1")
			if err != nil || n != 1 || last == nil || last.State != PassDone || last.Profiled != 1 || last.Capped != 4 || last.Queries != 12 || last.Ended == nil {
				t.Fatalf("watched: %d %+v %v", n, last, err)
			}
			if at, err := s.Newest(ctx, "c1"); err != nil || !at.Equal(t0.Add(2*time.Minute)) {
				t.Fatalf("newest: %s %v", at, err)
			}
			if at, err := s.Newest(ctx, "c2"); err != nil || !at.IsZero() {
				t.Fatalf("newest of a cluster with none: %s %v", at, err)
			}
		})
	}
}

// A pass left running by a replica that stopped ends failed; a cluster
// keeps its newest KeepPasses, however they went; PassOver deletes the
// profiles that Renewed passes in a row did not renew, and no other.
func TestThePassesAndTheRemoval(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			s := mk(t)
			ctx := context.Background()
			stale := Pass{ID: db.NewID(), Cluster: "c1", Started: t0.Add(-10 * time.Hour)}
			if err := s.StartPass(ctx, stale); err != nil {
				t.Fatal(err)
			}
			if err := s.FailStale(ctx, "c1", t0.Add(-StaleAfter), t0); err != nil {
				t.Fatal(err)
			}
			if _, last, _ := s.Watched(ctx, "c1"); last == nil || last.State != PassFailed || last.Error != StaleError {
				t.Fatalf("the stale pass: %+v", last)
			}
			for i := range KeepPasses + 2 {
				p := Pass{ID: db.NewID(), Cluster: "c1", Started: t0.Add(time.Duration(i) * time.Hour)}
				if err := s.StartPass(ctx, p); err != nil {
					t.Fatal(err)
				}
				e := p.Started.Add(time.Minute)
				p.Ended, p.State = &e, PassDone
				if i == 1 {
					p.State, p.Error = PassFailed, "the store did not answer"
				}
				if err := s.EndPass(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
			list, err := s.Passes(ctx, "c1", 100)
			if err != nil || len(list) != KeepPasses {
				t.Fatalf("the passes kept: %d %v", len(list), err)
			}
			if !list[0].Started.After(list[1].Started) {
				t.Fatalf("not the newest first: %+v", list[:2])
			}
			if p := list[KeepPasses-1]; !p.Started.Equal(t0.Add(2*time.Hour)) || p.State != PassDone {
				t.Fatalf("the oldest kept: %+v", p)
			}
			old, young := sample("", t0), sample("", t0.Add(5*time.Hour))
			young.Object.Name = "query-engine"
			young.Object.Kind = "Deployment"
			if err := s.Upsert(ctx, []stats.Profile{old, young}); err != nil {
				t.Fatal(err)
			}
			kept, err := s.Kept(ctx, "c1")
			if err != nil || len(kept) != 2 {
				t.Fatalf("kept: %+v %v", kept, err)
			}
			over := ""
			for _, k := range kept {
				if k.Name == old.Object.Name {
					over = k.ID
					if k.WatchedFor != old.WatchedFor || k.CatalogueKey != old.CatalogueKey || k.Metric != old.Metric || k.ObjectKind != "StatefulSet" || k.Namespace != "analytics" {
						t.Fatalf("what it is of: %+v", k)
					}
				}
			}
			passOver := func(want int) {
				t.Helper()
				if n, err := s.PassOver(ctx, "c1", []string{over}); err != nil || n != want {
					t.Fatalf("passed over: removed %d, want %d: %v", n, want, err)
				}
			}
			// Renewed between, it starts again.
			passOver(0)
			passOver(0)
			if err := s.Upsert(ctx, []stats.Profile{old}); err != nil {
				t.Fatal(err)
			}
			passOver(0)
			passOver(0)
			if n, err := s.PassOver(ctx, "c2", []string{over}); err != nil || n != 0 {
				t.Fatalf("another cluster's pass: %d %v", n, err)
			}
			passOver(1)
			if all, _ := s.List(ctx, "c1"); len(all) != 1 || all[0].Object.Name != "query-engine" {
				t.Fatalf("left: %+v", all)
			}
		})
	}
}

// The catalogue is decision 16's, its keys the drawn check names, in the
// pass's order: nodes, claims, then workloads.
func TestTheCatalogue(t *testing.T) {
	want := []string{"node.memory-available", "node.filesystem", "node.conntrack", "node.network-errors", "volume.space",
		"workload.memory-floor", "workload.threads", "workload.cpu-throttling", "workload.cpu", "workload.restarts", "workload.sockets", "workload.open-files"}
	list := Catalogue()
	if len(list) != len(want) {
		t.Fatalf("%d items", len(list))
	}
	for i, it := range list {
		if it.Key != want[i] {
			t.Errorf("item %d is %s, want %s", i, it.Key, want[i])
		}
		if it.Title == "" || it.Metric == "" || it.Query == "" || len(it.Tests) == 0 || len(it.Checks) == 0 || it.By == "" || it.Unit == "" {
			t.Errorf("%s is not whole: %+v", it.Key, it)
		}
		if _, err := promParser.ParseExpr(Fill(it.Query, "analytics")); err != nil {
			t.Errorf("%s's query is not PromQL: %v", it.Key, err)
		}
		if it.LimitQuery != "" {
			if _, err := promParser.ParseExpr(Fill(it.LimitQuery, "analytics")); err != nil {
				t.Errorf("%s's limit is not PromQL: %v", it.Key, err)
			}
		}
		if (it.ObjectKind == ObjectNode) == it.Namespaced() {
			t.Errorf("%s: a node's item is asked of the cluster, a workload's or claim's a namespace at a time", it.Key)
		}
		for _, test := range it.Tests {
			// The leak test is the catalogue's own, not a signature's
			// detector (MX-63).
			found := test == stats.FindingLeak
			for _, d := range firetest.ProfileTestDetectors {
				found = found || d == test
			}
			if !found {
				t.Errorf("%s runs %q, no profile test", it.Key, test)
			}
		}
	}
	// What falls toward its limit says so: free memory, free disk.
	for _, k := range []string{"node.memory-available", "node.filesystem"} {
		if it, _ := ItemOf(k); !it.LimitBelow || it.LimitQuery != "" {
			t.Errorf("%s does not fall toward 0", k)
		}
	}
	// Each call is a copy: a caller's change is its own.
	list[0].Tests[0] = "changed"
	if Catalogue()[0].Tests[0] == "changed" {
		t.Fatal("the catalogue was changed through a copy")
	}
}

// A query is read over the step: each raw series as fn over it, a rate's
// left as it is; a workload's own query names its pods by its kind's
// pattern.
func TestTheQueriesOfTheCatalogue(t *testing.T) {
	got, err := Over(`sum by (namespace, pod) (container_memory_working_set_bytes{namespace="a"}) / sum by (namespace, pod) (rate(x_total{namespace="a"}[5m]))`, "avg_over_time", Step)
	if err != nil {
		t.Fatal(err)
	}
	want := `sum by (namespace, pod) (avg_over_time(container_memory_working_set_bytes{namespace="a"}[5m])) / sum by (namespace, pod) (rate(x_total{namespace="a"}[5m]))`
	if got != want {
		t.Fatalf("over:\n%s\nwant\n%s", got, want)
	}
	it, _ := ItemOf("workload.memory-floor")
	q := ObjectQuery(it, executor(), "")
	if q != `sum by (namespace, pod) (container_memory_working_set_bytes{namespace="analytics",pod=~"engine-executor-[0-9]+",container!="",container!="POD"})` {
		t.Fatalf("a workload's query: %s", q)
	}
	node, _ := ItemOf("node.conntrack")
	if q := ObjectQuery(node, firetest.Object{Kind: "Node", Name: "w-07"}, "192.0.2.17"); q != `node_nf_conntrack_entries{instance=~"192\\.0\\.2\\.17:[0-9]+"}` {
		t.Fatalf("a node's query: %s", q)
	}
	for _, c := range []struct {
		kind, name, pod string
		ok              bool
	}{
		{"StatefulSet", "engine-executor", "engine-executor-3", true},
		{"StatefulSet", "engine-executor", "engine-executor-x", false},
		{"Deployment", "query-engine", "query-engine-6d4f9-k2x7p", true},
		{"Deployment", "query", "query-engine-6d4f9-k2x7p", false},
		{"DaemonSet", "node-agent", "node-agent-x7k2p", true},
	} {
		if got := podOf(firetest.Object{Kind: c.kind, Name: c.name}, c.pod); got != c.ok {
			t.Errorf("%s %s has pod %s: %v, want %v", c.kind, c.name, c.pod, got, c.ok)
		}
	}
}
