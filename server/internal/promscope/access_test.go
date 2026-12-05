package promscope

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/access"
	"github.com/ucesys/221b/server/internal/kube"
)

// rbac answers access reviews as a cluster's RBAC would: the verbs on
// resources a person may list, by namespace ("" is across the cluster).
type rbac struct {
	allow map[string]map[string]bool // user -> "resource/namespace" -> allowed
	fail  bool
}

func (r *rbac) CanI(_ context.Context, p kube.Person, verb, _, resource, namespace string) (bool, error) {
	if r.fail {
		return false, errors.New("the API server did not answer")
	}
	return verb == "list" && r.allow[p.User][resource+"/"+namespace], nil
}

// structural is the metrics client's interface, as package metrics
// defines it; the Scoper must satisfy it without importing it.
type structural interface {
	Scope(ctx context.Context, query string) (string, error)
}

var _ structural = (*Scoper)(nil)

// TestForAccess: the grant is what Kubernetes answers for the person,
// asked through package access; the console itself sees everything; a
// verdict not yet asked denies; a review that fails denies.
func TestForAccess(t *testing.T) {
	namespaces := []string{"billing", "shop", "web"}
	checker := &rbac{allow: map[string]map[string]bool{
		"dev@corp.example":     {"pods/shop": true, "pods/web": true},
		"ops@corp.example":     {"pods/shop": true, "nodes/": true},
		"admin@corp.example":   {"pods/": true, "nodes/": true, "persistentvolumes/": true},
		"221b:agents":          {"pods/web": true},
		"storage@corp.example": {"persistentvolumes/": true, "pods/billing": true},
	}}
	cache := access.NewCache(access.Options{})
	store := Store{Exporters: []string{"monitoring", "kube-system"}}
	scoper := func(user string, prepare bool) *Scoper {
		t.Helper()
		a := cache.For("east", checker, kube.Person{User: user})
		if prepare {
			if _, err := a.Prepare(context.Background(), Pairs(namespaces), 0); err != nil {
				t.Fatal(err)
			}
		}
		s, err := ForAccess(a, namespaces, store)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	scope := func(s *Scoper, q string) string {
		out, err := s.Scope(context.Background(), q)
		if err != nil {
			return "refused"
		}
		return out
	}
	dev := scoper("dev@corp.example", true)
	if got := scope(dev, `up`); got != `up{namespace=~"shop|web"}` {
		t.Errorf("dev: %s", got)
	}
	if got := scope(dev, `node_load1`); got != "refused" {
		t.Errorf("dev, node_load1: %s", got)
	}
	ops := scoper("ops@corp.example", true)
	if got := scope(ops, `node_load1`); got != `node_load1{namespace=~"kube-system|monitoring|shop|"}` {
		t.Errorf("ops, node_load1: %s", got)
	}
	if got := scope(ops, `kube_persistentvolume_capacity_bytes`); got != "refused" {
		t.Errorf("ops, volumes: %s", got)
	}
	storage := scoper("storage@corp.example", true)
	if got := scope(storage, `kube_persistentvolume_capacity_bytes`); !strings.Contains(got, `namespace=~"billing|kube-system|monitoring|"`) {
		t.Errorf("storage, volumes: %s", got)
	}
	admin := scoper("admin@corp.example", true)
	if got := scope(admin, `apiserver_request_total`); got != `apiserver_request_total` {
		t.Errorf("admin: %s", got)
	}
	// Agents on their own read as the reader identity, scoped like anyone.
	reader := scoper("221b:agents", true)
	if got := scope(reader, `sum(up)`); got != `sum(up{namespace=~"web"})` {
		t.Errorf("the reader identity: %s", got)
	}
	// The console itself: nil access, everything; the cluster label holds.
	console, err := ForAccess(nil, namespaces, Store{ClusterLabel: "cluster", Cluster: "east"})
	if err != nil {
		t.Fatal(err)
	}
	if got := scope(console, `apiserver_request_total`); got != `apiserver_request_total{cluster=~"east"}` {
		t.Errorf("the console: %s", got)
	}
	// Not yet asked: nothing.
	unasked := scoper("newcomer@corp.example", false)
	if got := scope(unasked, `up`); got != "refused" {
		t.Errorf("a person not yet asked about: %s", got)
	}
	// Kubernetes did not answer: nothing.
	checker.fail = true
	failed := cache.For("west", checker, kube.Person{User: "dev@corp.example"})
	failed.Prepare(context.Background(), Pairs(namespaces), 0)
	s, _ := ForAccess(failed, namespaces, store)
	if got := scope(s, `up`); got != "refused" {
		t.Errorf("when the reviews fail: %s", got)
	}
	if got := len(Pairs(namespaces)); got != 3+len(namespaces) {
		t.Errorf("%d pairs", got)
	}
}
