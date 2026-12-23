package issues

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// evidenceStores are both stores of the snapshots, each with the cases 7,
// 8 and 9 there; forget drops a case, as deleting it does.
func evidenceStores() map[string]func(t *testing.T) (EvidenceStore, func(number int)) {
	return map[string]func(t *testing.T) (EvidenceStore, func(int)){
		"memory": func(*testing.T) (EvidenceStore, func(int)) {
			m := NewEvidenceMemory()
			gone := map[int]bool{}
			m.Cases = func(n int) bool { return n >= 7 && n <= 9 && !gone[n] }
			return m, func(n int) { gone[n] = true; m.Forget(n) }
		},
		"pg": func(t *testing.T) (EvidenceStore, func(int)) {
			d := dbtest.Open(t)
			ctx := context.Background()
			for _, n := range []int{7, 8, 9} {
				if err := d.Do(ctx, func(q db.Querier) error {
					_, err := q.Exec(ctx, `INSERT INTO cases (case_id, object_name, case_number) VALUES ($1, $2, $3)`, db.NewID(), itoa(n), n)
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			return NewEvidencePG(d), func(n int) {
				if err := d.Do(ctx, func(q db.Querier) error {
					_, err := q.Exec(ctx, `DELETE FROM cases WHERE case_number = $1`, n)
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
		},
	}
}

func itoa(n int) string { return string(rune('0' + n)) }

var ev0 = time.Date(2026, 12, 14, 9, 10, 0, 0, time.UTC)

// points are n points a minute apart from at, rising from v by one.
func points(at time.Time, n int, v float64) []EvidencePoint {
	out := make([]EvidencePoint, n)
	for i := range out {
		out[i] = EvidencePoint{At: at.Add(time.Duration(i) * time.Minute), Value: v + float64(i)}
	}
	return out
}

const leakQuery = `sum by (pod) (container_memory_working_set_bytes{namespace="analytics", pod=~"engine-executor-[0-9]+", container!=""})`

// leakChart is a trend's chart: an executor's working set against its
// limit, as the catalogue writes the query.
func leakChart(alert string) EvidenceChart {
	return EvidenceChart{Cluster: "prod", Title: "Memory", Unit: "bytes", Metric: "container_memory_working_set_bytes",
		Query:      leakQuery,
		ObjectKind: "StatefulSet", ObjectNamespace: "analytics", ObjectName: "engine-executor",
		From: ev0.Add(-2 * time.Hour), To: ev0, Step: time.Minute, Reason: "trend", AlertHistoryID: db.NewID(), TakenAt: ev0, TakenBy: "Lestrade (no AI)",
		Lines: []EvidenceLine{
			{Name: "engine-executor-0", Role: "main", Namespace: "analytics", Query: leakQuery, By: "pod", Points: points(ev0.Add(-2*time.Hour), 120, 2e9)},
			{Name: "engine-executor-1", Role: "main", Namespace: "analytics", Query: leakQuery, By: "pod", Points: points(ev0.Add(-2*time.Hour), 120, 3e9)},
			{Name: "limit", Role: "limit", Namespace: "analytics", Query: `max(kube_pod_container_resource_limits{namespace="analytics", resource="memory"})`, Points: points(ev0.Add(-2*time.Hour), 2, 8e9)},
		}}
}

// A case keeps a chart whole: every field a column, its lines in order
// with their namespaces, their points; the same chart taken again takes
// its place, a fifth is refused, and a case that is not there keeps none.
func TestACaseKeepsItsEvidence(t *testing.T) {
	for name, open := range evidenceStores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st, forget := open(t)
			if got, err := st.Charts(ctx, 7); err != nil || len(got) != 0 {
				t.Fatalf("a case with none: %v %+v", err, got)
			}
			in := leakChart(db.NewID())
			kept, err := st.Put(ctx, 7, in)
			if err != nil || kept.ID == "" || kept.Position != 0 {
				t.Fatalf("put: %v %+v", err, kept)
			}
			got, err := st.Charts(ctx, 7)
			if err != nil || len(got) != 1 {
				t.Fatalf("charts: %v %d", err, len(got))
			}
			want := in
			want.ID, want.Position = kept.ID, 0
			if !reflect.DeepEqual(got[0], want) {
				t.Fatalf("kept:\n%+v\nwant\n%+v", got[0], want)
			}
			// The same chart again: in its place, with its key and when it
			// was first taken.
			again := in
			again.To, again.TakenAt = ev0.Add(10*time.Minute), ev0.Add(10*time.Minute)
			again.Lines = []EvidenceLine{{Name: "engine-executor-0", Role: "main", Namespace: "analytics", Points: points(ev0, 3, 5)}}
			if k, err := st.Put(ctx, 7, again); err != nil || k.ID != kept.ID || k.Position != 0 {
				t.Fatalf("again: %v %+v", err, k)
			}
			got, _ = st.Charts(ctx, 7)
			if len(got) != 1 || len(got[0].Lines) != 1 || !got[0].TakenAt.Equal(ev0) || !got[0].To.Equal(again.To) || got[0].Lines[0].Points[2].Value != 7 {
				t.Fatalf("taken again: %+v", got)
			}
			// Three more take the next places; a fifth is refused.
			for i := 1; i < MaxEvidenceCharts; i++ {
				c := leakChart(db.NewID())
				c.ObjectName = "other-" + itoa(i)
				if k, err := st.Put(ctx, 7, c); err != nil || k.Position != i {
					t.Fatalf("chart %d: %v %+v", i, err, k)
				}
			}
			if _, err := st.Put(ctx, 7, leakChart(db.NewID())); !errors.Is(err, ErrEvidenceFull) {
				t.Fatalf("a fifth: %v", err)
			}
			// Another case's snapshot is its own.
			if got, _ := st.Charts(ctx, 8); len(got) != 0 {
				t.Errorf("case 8: %+v", got)
			}
			if _, err := st.Put(ctx, 41, leakChart("")); !errors.Is(err, ErrNotFound) {
				t.Errorf("no case: %v", err)
			}
			// A chart taken for no row of the history.
			loose := leakChart("")
			loose.AlertHistoryID, loose.Reason = "", "timeline"
			if _, err := st.Put(ctx, 8, loose); err != nil {
				t.Fatal(err)
			}
			if got, _ := st.Charts(ctx, 8); len(got) != 1 || got[0].AlertHistoryID != "" || got[0].Reason != "timeline" {
				t.Errorf("a timeline chart: %+v", got)
			}
			// The snapshot goes with its case.
			forget(7)
			if got, err := st.Charts(ctx, 7); err != nil || len(got) != 0 {
				t.Errorf("a case gone keeps %d charts: %v", len(got), err)
			}
		})
	}
}

// A chart keeps at most ten lines and three hundred points a line, the
// newest; a refresh replaces its window and lines and says when.
func TestEvidenceCapsAndRefresh(t *testing.T) {
	for name, open := range evidenceStores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st, _ := open(t)
			c := leakChart(db.NewID())
			c.Lines = nil
			for i := range 12 {
				c.Lines = append(c.Lines, EvidenceLine{Name: "pod-" + itoa(i%10), Points: points(ev0, 400, float64(i))})
			}
			kept, err := st.Put(ctx, 9, c)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := st.Charts(ctx, 9)
			if len(got[0].Lines) != MaxEvidenceLines || len(got[0].Lines[0].Points) != MaxEvidencePoints || got[0].Lines[0].Points[0].Value != 100 || got[0].Lines[0].Role != "main" {
				t.Fatalf("capped: %d lines, %d points from %v", len(got[0].Lines), len(got[0].Lines[0].Points), got[0].Lines[0].Points[0])
			}
			at := ev0.Add(3 * time.Hour)
			r := got[0]
			r.To, r.Step, r.RefreshedAt = at, 2*time.Minute, &at
			r.Lines = []EvidenceLine{{Name: "pod-0", Role: "main", Namespace: "analytics", Points: points(ev0, 5, 1)}, {Name: "size", Role: "size", Points: points(ev0, 2, 9)}}
			if ok, err := st.Refresh(ctx, kept.ID, r); err != nil || !ok {
				t.Fatalf("refresh: %v %v", ok, err)
			}
			got, _ = st.Charts(ctx, 9)
			if g := got[0]; !g.To.Equal(at) || g.Step != 2*time.Minute || g.RefreshedAt == nil || !g.RefreshedAt.Equal(at) || len(g.Lines) != 2 || g.Lines[1].Role != "size" || g.Reason != c.Reason || !g.TakenAt.Equal(c.TakenAt) {
				t.Fatalf("refreshed: %+v", g)
			}
			if ok, err := st.Refresh(ctx, db.NewID(), r); err != nil || ok {
				t.Errorf("a chart that is none: %v %v", ok, err)
			}
		})
	}
}

// A backup holds every case's snapshot; a restore gives a case the charts
// when it keeps none, and a second restore brings nothing twice.
func TestEvidenceIsRestoredOnce(t *testing.T) {
	for name, open := range evidenceStores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st, _ := open(t)
			a, b := leakChart(db.NewID()), leakChart(db.NewID())
			b.ObjectName = "query-engine"
			for _, c := range []EvidenceChart{a, b} {
				if _, err := st.Put(ctx, 7, c); err != nil {
					t.Fatal(err)
				}
			}
			all, err := st.All(ctx)
			if err != nil || len(all) != 1 || len(all[7]) != 2 {
				t.Fatalf("all: %v %+v", err, all)
			}
			if ok, err := st.Restore(ctx, 7, all[7]); err != nil || ok {
				t.Errorf("a case with its snapshot took another: %v %v", ok, err)
			}
			if ok, err := st.Restore(ctx, 8, all[7]); err != nil || !ok {
				t.Fatalf("restore: %v %v", ok, err)
			}
			if ok, err := st.Restore(ctx, 8, all[7]); err != nil || ok {
				t.Errorf("restored twice: %v %v", ok, err)
			}
			got, _ := st.Charts(ctx, 8)
			if len(got) != 2 || got[0].ID == all[7][0].ID || got[1].ObjectName != "query-engine" || len(got[0].Lines[0].Points) != 120 {
				t.Fatalf("restored: %+v", got)
			}
			if _, err := st.Restore(ctx, 41, all[7]); !errors.Is(err, ErrNotFound) {
				t.Errorf("no case: %v", err)
			}
		})
	}
}
