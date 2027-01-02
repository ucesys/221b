package access_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/access"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
)

// checker is a fake authorizer: it allows pods in web, nothing in
// kube-system, nodes to nobody, and counts the questions.
type checker struct {
	asked atomic.Int64
	fail  atomic.Bool
}

func (c *checker) CanI(_ context.Context, p kube.Person, verb, group, resource, namespace string) (bool, error) {
	c.asked.Add(1)
	if c.fail.Load() {
		return false, errors.New("the API server is away")
	}
	if verb != "list" {
		return false, nil
	}
	switch {
	case namespace == "":
		return false, nil
	case namespace == "kube-system":
		return false, nil
	default:
		return true, nil
	}
}

func TestPairsCoverTheViews(t *testing.T) {
	pairs := access.Pairs([]string{live.ViewNodes, live.ViewPods, live.ViewHelm, "ns:web"}, []string{"web", "kube-system"})
	want := map[access.Pair]bool{
		{Resource: "nodes"}:                                                   true,
		{Resource: "pods", Namespace: "web"}:                                  true,
		{Resource: "pods", Namespace: "kube-system"}:                          true,
		{Resource: "services", Namespace: "kube-system"}:                      true,
		{Resource: "secrets", Namespace: "web"}:                               true,
		{Resource: "secrets", Namespace: "kube-system"}:                       true,
		{Group: "apps", Resource: "deployments", Namespace: "web"}:            true,
		{Group: "networking.k8s.io", Resource: "ingresses", Namespace: "web"}: true,
	}
	got := map[access.Pair]bool{}
	for _, p := range pairs {
		got[p] = true
	}
	for p := range want {
		if !got[p] {
			t.Errorf("missing %+v", p)
		}
	}
	if got[access.Pair{Group: "apps", Resource: "deployments", Namespace: "kube-system"}] {
		t.Error("a one-namespace view asked about another namespace")
	}
	// No duplicates.
	if len(got) != len(pairs) {
		t.Errorf("%d pairs, %d distinct", len(pairs), len(got))
	}
}

func TestAccessAsksOnceAndAgainAfterTheTTL(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	c := &checker{}
	cache := access.NewCache(access.Options{TTL: time.Minute, Now: clock, Parallel: 4})
	dev := kube.Person{User: "dev@corp.example", Groups: []string{"developers"}}
	if cache.For("local", c, kube.Person{}) != nil {
		t.Fatal("the console itself got a filter")
	}
	a := cache.For("local", c, dev)
	if a != cache.For("local", c, dev) || a == cache.For("other", c, dev) {
		t.Fatal("access is per person and cluster")
	}
	// Unknown pairs are denied until asked.
	if a.Namespaced("pods", "web") || a.Allow(live.ViewPods, "web/shop") {
		t.Fatal("allowed before asking")
	}
	pairs := access.Pairs([]string{live.ViewNodes, live.ViewPods}, []string{"web", "kube-system"})
	changed, err := a.Prepare(context.Background(), pairs, 0)
	if err != nil || !changed {
		t.Fatalf("prepare: %v %v", changed, err)
	}
	if !a.Allow(live.ViewPods, "web/shop") || a.Allow(live.ViewPods, "kube-system/dns") || a.Allow(live.ViewNodes, "n1") || !a.AllowNamespace("web") || a.AllowCluster("nodes") {
		t.Fatal("verdicts are wrong")
	}
	asked := c.asked.Load()
	if asked != int64(len(pairs)) {
		t.Fatalf("asked %d for %d pairs", asked, len(pairs))
	}
	// Asked again at once: nothing to ask.
	if changed, _ := a.Prepare(context.Background(), pairs, 0); changed || c.asked.Load() != asked || a.Stale(pairs) {
		t.Fatal("asked again before the TTL")
	}
	// After the TTL, everything is asked again; the same answers are no change.
	now = now.Add(2 * time.Minute)
	if !a.Stale(pairs) {
		t.Fatal("not stale after the TTL")
	}
	if changed, _ := a.Prepare(context.Background(), pairs, 0); changed || c.asked.Load() != 2*asked {
		t.Fatalf("after the TTL: changed=%v asked=%d", changed, c.asked.Load())
	}
	v := a.Version()
	// A verdict stands for its age and no longer: when a review fails past
	// it, the verdict stops allowing, the error comes back, and a stream
	// hears of the change.
	c.fail.Store(true)
	if changed, err := a.Prepare(context.Background(), pairs, 0); err != nil || changed || !a.Allow(live.ViewPods, "web/shop") {
		t.Fatalf("a fresh verdict was asked about again: %v %v", changed, err)
	}
	now = now.Add(2 * time.Minute)
	changed, err = a.Prepare(context.Background(), pairs, 0)
	if err == nil {
		t.Fatal("no error from a failing review")
	}
	if !changed || a.Allow(live.ViewPods, "web/shop") || a.Version() == v {
		t.Fatalf("an expired verdict kept allowing: changed=%v", changed)
	}
	// A replaced connection (a new checker) starts over: its namespaces
	// may share names with the old one's and mean something else.
	now = now.Add(2 * time.Minute)
	c.fail.Store(false)
	if _, err := a.Prepare(context.Background(), pairs, 0); err != nil || !a.Allow(live.ViewPods, "web/shop") {
		t.Fatal("not allowed again after the failure ended")
	}
	v = a.Version()
	if b := cache.For("local", &checker{}, dev); b != a || b.Allow(live.ViewPods, "web/shop") || b.Version() == v {
		t.Fatal("verdicts outlived the connection they were asked of")
	}
	// People who have not asked for a while are forgotten.
	if cache.Count() != 2 {
		t.Fatalf("%d people kept", cache.Count())
	}
	now = now.Add(2 * time.Hour)
	cache.Sweep(time.Hour)
	if cache.Count() != 0 {
		t.Fatalf("%d people kept after the sweep", cache.Count())
	}
}

func TestScopeOfEveryView(t *testing.T) {
	for _, tc := range []struct {
		view, key, resource, ns string
		cluster                 bool
	}{
		{live.ViewNodes, "n1", "nodes", "", true},
		{live.ViewNamespaces, "web", "pods", "web", false},
		{live.ViewPods, "web/shop", "pods", "web", false},
		{live.ViewServices, "web/api", "services", "web", false},
		{live.ViewHelm, "web/shop", "secrets", "web", false},
		{"ns:web", "Deployment/api", "deployments", "web", false},
		{"ns:web", "Secret/creds", "secrets", "web", false},
		{"ns:web", "Unknown/x", "pods", "web", false},
	} {
		r, ns, cl := live.Scope(tc.view, tc.key)
		if r != tc.resource || ns != tc.ns || cl != tc.cluster {
			t.Errorf("Scope(%s, %s) = %s %s %v", tc.view, tc.key, r, ns, cl)
		}
	}
}

// rbac is a checker with rights as RBAC gives them: what holds across the
// cluster holds in every namespace.
type rbac struct {
	may   map[string]bool
	mu    sync.Mutex
	asked map[string]int
}

func (c *rbac) CanI(_ context.Context, _ kube.Person, _, _, resource, namespace string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked[resource+"/"+namespace]++
	return c.may[resource+"/"] || c.may[resource+"/"+namespace], nil
}

// check-30: what rows say of other kinds is asked across the cluster, and
// by namespace only of someone who may not list the kind there, and only
// where the rows themselves are theirs.
func TestOtherKindsAreAskedByNamespaceOnlyWhereItMatters(t *testing.T) {
	ctx, namespaces := context.Background(), []string{"web", "shop", "infra"}
	for _, c := range []struct {
		name      string
		may       map[string]bool
		web, shop bool
		asked     map[string]int
	}{
		{"of every namespace", map[string]bool{"pods/": true, "secrets/": true}, true, true, map[string]int{"secrets/": 1, "secrets/web": 0, "replicasets/": 1, "replicasets/web": 1}},
		{"of one", map[string]bool{"pods/web": true, "secrets/web": true}, true, false, map[string]int{"secrets/": 1, "secrets/web": 1, "secrets/shop": 0, "replicasets/web": 1, "replicasets/shop": 0}},
		{"without Secrets", map[string]bool{"pods/": true}, false, false, map[string]int{"secrets/": 1, "secrets/web": 1, "secrets/shop": 1}},
	} {
		ch := &rbac{may: c.may, asked: map[string]int{}}
		a := access.NewCache(access.Options{TTL: time.Minute}).For("prod", ch, kube.Person{User: "dev@corp.example"})
		for range 2 {
			if _, err := a.PrepareViews(ctx, []string{live.ViewPods}, namespaces); err != nil {
				t.Fatal(err)
			}
		}
		if a.AllowOther("secrets", "web") != c.web || a.AllowOther("secrets", "shop") != c.shop {
			t.Errorf("someone %s: web %v, shop %v", c.name, a.AllowOther("secrets", "web"), a.AllowOther("secrets", "shop"))
		}
		for what, n := range c.asked {
			if ch.asked[what] != n {
				t.Errorf("someone %s was asked %d times about %s, not %d", c.name, ch.asked[what], what, n)
			}
		}
		if due, err := a.RefreshViews(ctx, []string{live.ViewPods}, namespaces); due || err != nil {
			t.Errorf("someone %s: still due %v, %v", c.name, due, err)
		}
	}
}

// What is kept by a version (Home's windows of changes) must not be read
// with the rights of another time: an access made again after a Sweep, for
// a person whose rights were taken away meanwhile, has none it had before.
func TestAVersionIsNeverHadAgain(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	c := &checker{}
	cache := access.NewCache(access.Options{TTL: time.Minute, Now: func() time.Time { return now }})
	dev := kube.Person{User: "dev@corp.example"}
	pairs := []access.Pair{{Resource: "pods", Namespace: "web"}}
	seen := map[uint64]bool{}
	for range 3 {
		a := cache.For("local", c, dev)
		if seen[a.Version()] {
			t.Fatalf("version %d again", a.Version())
		}
		seen[a.Version()] = true
		if _, err := a.Prepare(context.Background(), pairs, 0); err != nil {
			t.Fatal(err)
		}
		if seen[a.Version()] {
			t.Fatalf("version %d again, after other answers", a.Version())
		}
		seen[a.Version()] = true
		now = now.Add(2 * time.Hour)
		cache.Sweep(time.Hour)
	}
}
