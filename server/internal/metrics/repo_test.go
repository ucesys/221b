package metrics

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// Both repositories keep the same promises; each test runs against each.
func repos() map[string]func(t *testing.T) Repo {
	return map[string]func(t *testing.T) Repo{
		"memory": func(*testing.T) Repo { return NewMemoryRepo() },
		"pg":     func(t *testing.T) Repo { return NewPGRepo(dbtest.Open(t)) },
	}
}

var confirmed = time.Date(2026, 12, 5, 9, 30, 0, 0, time.UTC)

// A source is saved, read back field by field, listed, changed over the
// version read, refused over an older one, and removed.
func TestRepoKeepsSources(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			r, ctx := open(t), context.Background()
			if _, ok, err := r.Get(ctx, "lab"); ok || err != nil {
				t.Fatalf("none yet: %v %v", ok, err)
			}
			in := Source{Cluster: "lab", Kind: KindProxy, Namespace: "monitoring", Service: "prometheus-operated", Port: 9090,
				Stack: "operator", ConfirmedBy: "ops@corp.example", ConfirmedAt: confirmed}
			saved, err := r.Save(ctx, in, 0)
			if err != nil {
				t.Fatal(err)
			}
			if saved.ID == "" || saved.Version != 1 || saved.Created.IsZero() || saved.Test != nil {
				t.Fatalf("saved %+v", saved)
			}
			got, ok, err := r.Get(ctx, "lab")
			in.ID, in.Version, in.Created = saved.ID, 1, saved.Created
			if err != nil || !ok || got != in {
				t.Fatalf("read back\n%+v\nwant\n%+v (%v)", got, in, err)
			}
			if _, err := r.Save(ctx, in, 0); !errors.Is(err, ErrConflict) {
				t.Errorf("a second first save: %v", err)
			}
			direct := Source{Cluster: "edge-01", Kind: KindDirect, Address: "https://metrics.example.com/prometheus", Credential: "cred-mimir",
				ClusterLabel: "cluster", ClusterValue: "edge-01", ConfirmedBy: "ops@corp.example", ConfirmedAt: confirmed}
			if _, err := r.Save(ctx, direct, 0); err != nil {
				t.Fatal(err)
			}
			list, err := r.List(ctx)
			if err != nil || len(list) != 2 || list[0].Cluster != "edge-01" || list[0].Credential != "cred-mimir" || list[0].ClusterValue != "edge-01" || list[1].Cluster != "lab" {
				t.Fatalf("list %+v %v", list, err)
			}
			in.Port = 9091
			if s, err := r.Save(ctx, in, 1); err != nil || s.Version != 2 || s.Port != 9091 || s.ID != saved.ID {
				t.Fatalf("changed: %+v %v", s, err)
			}
			if _, err := r.Save(ctx, in, 1); !errors.Is(err, ErrConflict) {
				t.Errorf("over an older version: %v", err)
			}
			if err := r.Remove(ctx, "lab"); err != nil {
				t.Fatal(err)
			}
			if _, ok, _ := r.Get(ctx, "lab"); ok {
				t.Error("still there")
			}
			if err := r.Remove(ctx, "lab"); err != nil {
				t.Errorf("removing none: %v", err)
			}
			if s, err := r.Save(ctx, Source{Cluster: "lab", Kind: KindNone}, 0); err != nil || s.Version != 1 {
				t.Errorf("saved again after removal: %+v %v", s, err)
			}
		})
	}
}

// A test is kept with the source it tested: not with a source saved
// since, kept through a save that reads from the same place, and dropped
// by one that reads elsewhere.
func TestRepoKeepsTheLastTest(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			r, ctx := open(t), context.Background()
			src := Source{Cluster: "lab", Kind: KindProxy, Namespace: "monitoring", Service: "prometheus-server", Port: 80, ConfirmedBy: "ops@corp.example", ConfirmedAt: confirmed}
			if _, err := r.Save(ctx, src, 0); err != nil {
				t.Fatal(err)
			}
			lt := LastTest{At: confirmed.Add(time.Minute), By: "ops@corp.example", OK: false, FailedStep: StepAccess, Error: "Forbidden: its account may not get services/proxy.", RetentionSeconds: 0}
			if err := r.NoteTest(ctx, "lab", 1, lt); err != nil {
				t.Fatal(err)
			}
			got, _, _ := r.Get(ctx, "lab")
			if got.Test == nil || *got.Test != lt || got.Version != 1 {
				t.Fatalf("kept %+v (version %d)", got.Test, got.Version)
			}
			ok := LastTest{At: confirmed.Add(2 * time.Minute), By: "ops2@corp.example", OK: true, RetentionSeconds: 15 * 86400, ScrapeIntervalSeconds: 30}
			if err := r.NoteTest(ctx, "lab", 1, ok); err != nil {
				t.Fatal(err)
			}
			// Saved again where it reads from the same place: the test stays.
			src.ConfirmedBy = "ops2@corp.example"
			if s, err := r.Save(ctx, src, 1); err != nil || s.Test == nil || *s.Test != ok {
				t.Fatalf("same place: %+v %v", s.Test, err)
			}
			// A test of version 1 lands on nothing now.
			if err := r.NoteTest(ctx, "lab", 1, lt); err != nil {
				t.Fatal(err)
			}
			if got, _, _ := r.Get(ctx, "lab"); got.Test == nil || *got.Test != ok {
				t.Fatalf("an old test replaced the new: %+v", got.Test)
			}
			src.Service = "prometheus"
			if s, err := r.Save(ctx, src, 2); err != nil || s.Test != nil {
				t.Fatalf("elsewhere: %+v %v", s.Test, err)
			}
			if got, _, _ := r.Get(ctx, "lab"); got.Test != nil {
				t.Errorf("read back with a test: %+v", got.Test)
			}
		})
	}
}

// A source keys its cluster and its credential: a cluster's row is made if
// none is there yet, a removed credential empties the source's key, and a
// removed cluster row takes its source with it.
func TestPGSourceKeys(t *testing.T) {
	d := dbtest.Open(t)
	r, ctx := NewPGRepo(d), context.Background()
	if _, err := r.Save(ctx, Source{Cluster: "edge-01", Kind: KindDirect, Address: "https://metrics.example.com", Credential: "cred-mimir"}, 0); err != nil {
		t.Fatal(err)
	}
	var kept bool
	if err := d.Do(ctx, func(q db.Querier) error {
		return q.QueryRow(ctx, "SELECT is_kept FROM clusters WHERE cluster_id = 'edge-01'").Scan(&kept)
	}); err != nil || kept {
		t.Fatalf("the cluster's row: kept %v, %v", kept, err)
	}
	if err := d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM credentials WHERE credential_id = 'cred-mimir'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := r.Get(ctx, "edge-01"); err != nil || !ok || got.Credential != "" || got.Address != "https://metrics.example.com" {
		t.Fatalf("after the credential went: %+v %v", got, err)
	}
	if err := d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM clusters WHERE cluster_id = 'edge-01'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := r.Get(ctx, "edge-01"); ok {
		t.Error("the source outlived its cluster's row")
	}
	// The kind is held by the schema too.
	err := d.Do(ctx, func(q db.Querier) error {
		if _, err := q.Exec(ctx, "INSERT INTO clusters (cluster_id) VALUES ('lab')"); err != nil {
			return err
		}
		_, err := q.Exec(ctx, "INSERT INTO metric_sources (metric_source_id, cluster_id, kind) VALUES ($1, 'lab', 'scrape')", db.NewID())
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "check") {
		t.Errorf("an unknown kind: %v", err)
	}
}

// What a source may hold, by kind.
func TestSourceCheck(t *testing.T) {
	good := []Source{
		{Cluster: "c", Kind: KindProxy, Namespace: "monitoring", Service: "prometheus-operated", Port: 9090},
		{Cluster: "c", Kind: KindProxy, Namespace: "vm", Service: "vmselect-main", Port: 8481, PathPrefix: "/select/0/prometheus"},
		{Cluster: "c", Kind: KindDirect, Address: "https://mimir.example.com/prometheus/", ClusterLabel: "cluster", ClusterValue: "edge-01"},
		{Cluster: "c", Kind: KindNone, Address: "ignored"},
	}
	for i := range good {
		if err := good[i].Check(); err != nil {
			t.Errorf("%+v: %v", good[i], err)
		}
	}
	if s := good[2]; s.Address != "https://mimir.example.com/prometheus" {
		t.Errorf("trailing slash kept: %q", s.Address)
	}
	if s := good[3]; s.Address != "" {
		t.Errorf("none keeps an address: %+v", s)
	}
	bad := []Source{
		{Kind: KindProxy, Namespace: "monitoring", Service: "p", Port: 9090},
		{Cluster: "c", Kind: "scrape"},
		{Cluster: "c", Kind: KindProxy, Namespace: "Monitoring", Service: "p", Port: 9090},
		{Cluster: "c", Kind: KindProxy, Namespace: "monitoring", Service: "p/../x", Port: 9090},
		{Cluster: "c", Kind: KindProxy, Namespace: "monitoring", Service: "p", Port: 0},
		{Cluster: "c", Kind: KindProxy, Namespace: "monitoring", Service: "p", Port: 70000},
		{Cluster: "c", Kind: KindProxy, Namespace: "monitoring", Service: "p", Port: 80, PathPrefix: "select/0"},
		{Cluster: "c", Kind: KindProxy, Namespace: "monitoring", Service: "p", Port: 80, PathPrefix: "/a/../../x"},
		{Cluster: "c", Kind: KindDirect, Address: "ftp://metrics.example.com"},
		{Cluster: "c", Kind: KindDirect, Address: "https://user:pw@metrics.example.com"},
		{Cluster: "c", Kind: KindDirect, Address: "https://metrics.example.com/?token=x"},
		{Cluster: "c", Kind: KindDirect, Address: "https://metrics.example.com", ClusterLabel: "cluster"},
		{Cluster: "c", Kind: KindDirect, Address: "https://metrics.example.com", ClusterLabel: "__name__", ClusterValue: "x"},
		{Cluster: "c", Kind: KindDirect, Address: "https://metrics.example.com", ClusterLabel: "a-b", ClusterValue: "x"},
	}
	for _, s := range bad {
		if err := s.Check(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v passed: %v", s, err)
		}
	}
}

// The manifest grants get on the one Service's proxy, in the form every
// request uses, and binds it to the connection's account.
func TestManifestGrantsOneService(t *testing.T) {
	src := Source{Kind: KindProxy, Namespace: "cattle-monitoring-system", Service: "rancher-monitoring-prometheus", Port: 9090}
	m := Manifest(src, "system:serviceaccount:console:k8s-console")
	for _, want := range []string{"kind: Role\n", "namespace: cattle-monitoring-system\n", `resources: ["services/proxy"]`, `resourceNames: ["rancher-monitoring-prometheus:9090"]`, `verbs: ["get"]`,
		"kind: RoleBinding\n", "- kind: ServiceAccount\n  name: k8s-console\n  namespace: console\n"} {
		if !strings.Contains(m, want) {
			t.Errorf("no %q in\n%s", want, m)
		}
	}
	if strings.Contains(m, "list") || strings.Contains(m, "watch") || strings.Contains(m, "create") || strings.Count(m, "resourceNames") != 1 {
		t.Errorf("more than get on one Service:\n%s", m)
	}
	if m := Manifest(src, "ops@corp.example"); !strings.Contains(m, "kind: User\n  name: \"ops@corp.example\"") {
		t.Errorf("a user:\n%s", m)
	}
	if m := Manifest(src, ""); strings.Contains(m, "RoleBinding\n") || !strings.Contains(m, "# and a RoleBinding of it to the account this connection uses") {
		t.Errorf("no account:\n%s", m)
	}
	if Manifest(Source{Kind: KindDirect}, "x") != "" {
		t.Error("a direct source needs no Role")
	}
}
