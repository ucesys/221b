package alerthistory

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/views"
)

// What the history keeps (Administration › Observability › History): its
// rows by kind, every kind there even with none, and by cluster, each with
// its oldest, the oldest of all, and since when it is kept; swept rows are
// gone from it.
func TestWhatTheHistoryKeeps(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := open(t)
			k, err := r.(Keeper).Kept(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(k.Kinds) != len(Kinds) || k.Oldest != nil || len(k.Clusters) != 0 || k.Since == nil || k.LastSweep != nil {
				t.Fatalf("empty: %+v", k)
			}
			for i, kk := range k.Kinds {
				if kk.Kind != Kinds[i] || kk.Rows != 0 || kk.Oldest != nil {
					t.Errorf("empty kind %d: %+v", i, kk)
				}
			}
			begin := func(cluster string, at time.Time, alerts ...Alert) {
				t.Helper()
				if err := r.Look(ctx, cluster, at, func([]Alert) Changes { return Changes{Begin: alerts} }); err != nil {
					t.Fatal(err)
				}
			}
			pod := Alert{Kind: views.AlertPod, ObjectKind: "Pod", Namespace: "shop", Name: "web-1", Severity: "failed"}
			node := Alert{Kind: views.AlertNode, ObjectKind: "Node", Name: "worker-1", Severity: "error"}
			claim := Alert{Kind: views.AlertPVC, ObjectKind: "PersistentVolumeClaim", Namespace: "shop", Name: "data", Severity: "warning"}
			begin("c1", t0, pod)
			begin("c1", t0.Add(time.Hour), node)
			begin("c2", t0.Add(2*time.Hour), claim)
			k, err = r.(Keeper).Kept(ctx)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]time.Time{views.AlertPod: t0, views.AlertNode: t0.Add(time.Hour), views.AlertPVC: t0.Add(2 * time.Hour)}
			for _, kk := range k.Kinds {
				if kk.Rows != 1 || kk.Oldest == nil || !kk.Oldest.Equal(want[kk.Kind]) {
					t.Errorf("kind %+v", kk)
				}
			}
			if k.Oldest == nil || !k.Oldest.Equal(t0) || len(k.Clusters) != 2 || k.Clusters[0].Cluster != "c1" || k.Clusters[0].Rows != 2 || !k.Clusters[0].Oldest.Equal(t0) ||
				k.Clusters[1].Rows != 1 || !k.Clusters[1].Oldest.Equal(t0.Add(2*time.Hour)) {
				t.Fatalf("kept %+v", k)
			}
			// c1's alerts were last seen at its last look, an hour in. The
			// sweep is kept: when it ran, what it deleted older than, how many.
			swept := t0.Add(3 * time.Hour)
			if _, err := r.Sweep(ctx, swept, t0.Add(90*time.Minute)); err != nil {
				t.Fatal(err)
			}
			k, _ = r.(Keeper).Kept(ctx)
			if s := k.LastSweep; s == nil || !s.At.Equal(swept) || !s.Before.Equal(t0.Add(90*time.Minute)) || s.Deleted != 2 {
				t.Errorf("the last sweep: %+v", k.LastSweep)
			}
			// The newest sweep is the one said, and one that deletes nothing counts.
			if _, err := r.Sweep(ctx, swept.Add(24*time.Hour), t0.Add(90*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if s := mustKept(t, r).LastSweep; s == nil || !s.At.Equal(swept.Add(24*time.Hour)) || s.Deleted != 0 {
				t.Errorf("the next sweep: %+v", s)
			}
			if k.Kinds[0].Rows != 0 || k.Kinds[1].Rows != 0 || k.Kinds[1].Oldest != nil || k.Kinds[2].Rows != 1 || k.Oldest == nil || !k.Oldest.Equal(t0.Add(2*time.Hour)) ||
				len(k.Clusters) != 1 || k.Clusters[0].Cluster != "c2" {
				t.Errorf("after the sweep: %+v", k)
			}
		})
	}
}

func mustKept(t *testing.T, r Repo) Kept {
	t.Helper()
	k, err := r.(Keeper).Kept(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// Since is the moment from which the history says all that was active: when
// it began to be kept, and after a sweep what the sweep deleted before, where
// that is later (MX-47).
func TestSinceWhenTheHistorySaysAllThatWasActive(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			repo := open(t)
			r := repo.(interface {
				Repo
				Keeper
			})
			began, err := r.Since(ctx)
			if err != nil || began == nil || !began.Equal(*mustKept(t, repo).Since) {
				t.Fatalf("%v %v", began, err)
			}
			// A sweep of before it began changes nothing.
			at := began.Add(time.Hour)
			if _, err := r.Sweep(ctx, at, began.Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			if s, err := r.Since(ctx); err != nil || s == nil || !s.Equal(*began) {
				t.Fatalf("%v %v, want %v", s, err, began)
			}
			before := began.Add(48 * time.Hour)
			if _, err := r.Sweep(ctx, at.Add(90*24*time.Hour), before); err != nil {
				t.Fatal(err)
			}
			if s, err := r.Since(ctx); err != nil || s == nil || !s.Equal(before) {
				t.Fatalf("%v %v, want %v", s, err, before)
			}
		})
	}
}
