package learning

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/firetest"
)

// Both stores keep the same promises: a case's fingerprint in place of the
// one it had, what an anomaly resembles in order, and only the last
// review's findings of each cluster.
func TestBothStores(t *testing.T) {
	t.Run("memory", func(t *testing.T) { keeps(t, NewMemory(), "a-1") })
	t.Run("pg", func(t *testing.T) {
		d := dbtest.Open(t)
		ctx := context.Background()
		run := func(sql string, args ...any) {
			t.Helper()
			if _, err := d.Pool().Exec(ctx, sql, args...); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		for _, n := range []string{"41", "42"} {
			run(`INSERT INTO cases (case_id, object_name, case_number) VALUES ($1, $2::text, $2::text::integer)`, db.NewID(), n)
		}
		a := db.NewID()
		run(`INSERT INTO alert_history (alert_history_id, cluster_id, alert_kind, object_kind, object_namespace, object_name, severity, reason, began_at, seen_at)
			VALUES ($1, 'c1', 'anomaly', 'StatefulSet', 'analytics', 'engine', 'warning', 'workload.memory-floor', $2, $2)`, a, t0)
		run(`INSERT INTO metric_anomalies (alert_history_id, check_name, finding_kind, onset_at, window_start_at, window_end_at)
			VALUES ($1, 'workload.memory-floor', 'level-shift', $2, $2, $2)`, a, t0)
		st := NewPG(d)
		keeps(t, st, a)
		// A fingerprint, and what an anomaly resembles, go with the case.
		run(`DELETE FROM cases WHERE case_number = 41`)
		if f, err := st.Fingerprints(ctx, "StatefulSet"); err != nil || len(f) != 1 || f[0].Number != 42 {
			t.Errorf("after its case went: %+v (%v)", f, err)
		}
		if s, err := st.SimilarOf(ctx, a); err != nil || len(s) != 1 || s[0].Number != 42 {
			t.Errorf("after its case went: %+v (%v)", s, err)
		}
	})
}

func keeps(t *testing.T, st Store, anomaly string) {
	t.Helper()
	ctx := context.Background()
	print := func(n int, kind string, measured time.Time, shifts ...Shift) Fingerprint {
		return Fingerprint{Number: n, Cluster: "c1", Object: firetest.Object{Cluster: "c1", Kind: kind, Namespace: "analytics", Name: "engine"},
			ProblemBegan: t0, From: t0.Add(-24 * time.Hour), To: t0.Add(30 * time.Minute), Measured: measured, Shifts: shifts}
	}
	memory := Shift{Check: "workload.memory-floor", Metric: "container_memory_working_set_bytes", Direction: Up, Began: t0.Add(-7 * time.Hour), Size: 9.5, Before: 3.5e9, After: 7.6e9}
	restarts := Shift{Check: "workload.restarts", Metric: "kube_pod_container_status_restarts_total", Direction: Up, Began: t0, Size: 1}
	first, second := print(41, "StatefulSet", t0.Add(time.Hour), restarts), print(42, "Deployment", t0.Add(2*time.Hour), memory)
	again := print(41, "StatefulSet", t0.Add(3*time.Hour), memory, restarts)
	for _, f := range []Fingerprint{first, second, again} {
		if err := st.PutFingerprint(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.Fingerprints(ctx, "StatefulSet", "Deployment")
	if err != nil || !reflect.DeepEqual(got, []Fingerprint{second, again}) {
		t.Errorf("kept\n%+v (%v)\nwant\n%+v", got, err, []Fingerprint{second, again})
	}
	if got, err := st.Fingerprints(ctx, "Node"); err != nil || len(got) != 0 {
		t.Errorf("of nodes: %+v (%v)", got, err)
	}

	two := []Similar{{Number: 42, Score: 0.9, Shared: []string{"workload.memory-floor", "workload.restarts"}, Compared: t0}, {Number: 41, Score: 0.7, Shared: []string{"workload.memory-floor"}, Compared: t0}}
	one := []Similar{{Number: 41, Score: 0.8, Shared: []string{"workload.memory-floor"}, Compared: t0}, two[0]}
	for _, l := range [][]Similar{two, one} {
		if err := st.SetSimilar(ctx, anomaly, l); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := st.SimilarOf(ctx, anomaly); err != nil || !reflect.DeepEqual(got, one) {
		t.Errorf("it resembles %+v (%v), want %+v", got, err, one)
	}

	disk := CapacityFinding{Cluster: "c1", Kind: CapacityTrend, Object: firetest.Object{Cluster: "c1", Kind: "PersistentVolumeClaim", Namespace: "storage", Name: "data-0"}, Check: "volume.space",
		Now: 77, Against: 100, Unit: "bytes", PerHour: 0.3, From: t0.Add(70 * time.Hour), To: t0.Add(80 * time.Hour), Detail: "It grows.", WindowFrom: t0.Add(-168 * time.Hour), WindowTo: t0, RunKey: "R-1", Found: t0}
	request := CapacityFinding{Cluster: "c1", Kind: CapacityRequest, Object: firetest.Object{Cluster: "c1", Kind: "Deployment", Namespace: "shop", Name: "web"}, Check: "vcpu",
		Now: 0.2, Against: 8, Unit: "vcpu", Detail: "It asks for more.", WindowFrom: t0.Add(-168 * time.Hour), WindowTo: t0, RunKey: "R-1", Found: t0}
	node := request
	node.Cluster, node.Object, node.Kind = "c2", firetest.Object{Cluster: "c2", Kind: "Node", Name: "w-1"}, CapacityNode
	for c, l := range map[string][]CapacityFinding{"c1": {request, disk}, "c2": {node}} {
		if err := st.ReplaceCapacity(ctx, c, l); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := st.Capacity(ctx, []string{"c1", "c2"}); err != nil || !reflect.DeepEqual(got, []CapacityFinding{disk, request, node}) {
		t.Errorf("found\n%+v (%v)\nwant\n%+v", got, err, []CapacityFinding{disk, request, node})
	}
	if err := st.ReplaceCapacity(ctx, "c1", nil); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Capacity(ctx, []string{"c1", "c2"}); err != nil || len(got) != 1 || got[0].Cluster != "c2" {
		t.Errorf("after a review that found nothing: %+v (%v)", got, err)
	}
	if _, pg := st.(*PG); pg {
		if err := st.PutFingerprint(ctx, print(99, "StatefulSet", t0, memory)); !errors.Is(err, ErrNoCase) {
			t.Errorf("a case there is not: %v", err)
		}
	}
	// One with no shifts only takes the one before away, and is put back
	// for the caller's last check.
	if err := st.PutFingerprint(ctx, print(41, "StatefulSet", t0)); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Fingerprints(ctx, "StatefulSet"); err != nil || len(got) != 0 {
		t.Errorf("a fingerprint of nothing: %+v (%v)", got, err)
	}
	for _, f := range []Fingerprint{again, func() Fingerprint { f := second; f.Object.Kind = "StatefulSet"; return f }()} {
		if err := st.PutFingerprint(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
}
