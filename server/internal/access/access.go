// Package access decides what a signed-in person may see in a cluster
// (P3-02). The console watches everything with its own account and keeps
// the rows for everyone; before a row reaches a person, Kubernetes is
// asked, through SubjectAccessReviews made by the console, whether that
// person may list the resource in that namespace. The answers are kept
// for a while per person and cluster, so a stream costs one review per
// namespace and resource it shows, not one per row.
package access

import (
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
)

// Checker answers whether a person may do something; *kube.Cluster is one.
type Checker interface {
	CanI(ctx context.Context, p kube.Person, verb, group, resource, namespace string) (bool, error)
}

// Pair is one question: may the person list the resource in the
// namespace ("" for a cluster-scoped resource)?
type Pair struct {
	Group     string
	Resource  string
	Namespace string
}

type verdict struct {
	allowed bool
	at      time.Time
}

// Access is what one person may see in one cluster: the verdicts so far.
// It satisfies live.Filter; unknown pairs are denied until Prepare has
// asked about them, so nothing is shown before Kubernetes has said so.
type Access struct {
	person  kube.Person
	checker Checker
	ttl     time.Duration
	now     func() time.Time

	mu       sync.RWMutex
	verdicts map[Pair]verdict
	// version changes with the verdicts, so a stream knows when to send a
	// fresh snapshot, and what is kept by it is not read again once it has
	// changed. No other Access of this process ever has the same, one made
	// again for the same person after a Sweep included.
	version uint64
	lastUse time.Time
}

// Options tune the cache.
type Options struct {
	// TTL is how long a verdict stands before it is asked again: RBAC
	// changes reach people within it.
	TTL time.Duration
	// Parallel bounds the reviews in flight at once.
	Parallel int
	Now      func() time.Time
}

// Cache keeps an Access per person and cluster.
type Cache struct {
	opts    Options
	mu      sync.Mutex
	entries map[string]*Access
}

// NewCache makes a cache.
func NewCache(o Options) *Cache {
	if o.TTL <= 0 {
		o.TTL = 2 * time.Minute
	}
	if o.Parallel <= 0 {
		o.Parallel = 16
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Cache{opts: o, entries: map[string]*Access{}}
}

// versions gives each Access and each change of one a version of its own.
var versions atomic.Uint64

// For returns the person's access in the cluster, made on first use. The
// console itself (a zero Person) has no filter: nil.
func (c *Cache) For(cluster string, checker Checker, p kube.Person) *Access {
	if p.Nobody() {
		return nil
	}
	key := cluster + "\x00" + p.Key()
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.entries[key]
	if !ok {
		a = &Access{person: p, ttl: c.opts.TTL, now: c.opts.Now, verdicts: map[Pair]verdict{}, version: versions.Add(1)}
		c.entries[key] = a
	}
	a.mu.Lock()
	// The connection may have been replaced since (new credentials, or
	// another server under the same name): the questions go to the one
	// running now, and the old one's verdicts no longer hold.
	if a.checker != nil && a.checker != checker {
		a.verdicts = map[Pair]verdict{}
		a.version = versions.Add(1)
	}
	a.checker = checker
	a.lastUse = c.opts.Now()
	a.mu.Unlock()
	return a
}

// Sweep drops the access of people who have not asked for a while.
func (c *Cache) Sweep(idle time.Duration) {
	now := c.opts.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, a := range c.entries {
		a.mu.RLock()
		last := a.lastUse
		a.mu.RUnlock()
		if now.Sub(last) > idle {
			delete(c.entries, key)
		}
	}
}

// Count is how many people's access is kept.
func (c *Cache) Count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// Person is who the access is for.
func (a *Access) Person() kube.Person { return a.person }

// Version changes whenever a verdict does, and is never one it or another
// Access had before.
func (a *Access) Version() uint64 {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.version
}

// Namespaced says whether the person may list the resource in the
// namespace; unknown pairs are denied until Prepare has asked.
func (a *Access) Namespaced(resource, namespace string) bool {
	return a.allowed(Pair{Group: groupOf(resource), Resource: resource, Namespace: namespace})
}

// Cluster says whether the person may list the cluster-scoped resource.
func (a *Access) Cluster(resource string) bool {
	return a.allowed(Pair{Group: groupOf(resource), Resource: resource})
}

func (a *Access) allowed(p Pair) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	v, ok := a.verdicts[p]
	return ok && v.allowed
}

// Prepare asks about the pairs it has no fresh verdict for, a few at a
// time, and reports whether any verdict changed. A review that fails
// leaves the pair unknown, which denies it: a verdict past its age stops
// allowing, and the error comes back after the others ran.
func (a *Access) Prepare(ctx context.Context, pairs []Pair, parallel int) (changed bool, err error) {
	return a.ask(ctx, pairs, parallel, a.ttl)
}

// Refresh is Prepare for a page that stays open: it also asks again about
// the verdicts past half their age, while they still stand, so that they
// are answered anew before they run out. Those it has to know (unknown,
// or past their age) are asked first. A review that fails, or is not
// reached in time, leaves a verdict within its age as it was, to be asked
// again later, and is no error; one past its age stops allowing, as with
// Prepare. No verdict stands longer than it did before.
func (a *Access) Refresh(ctx context.Context, pairs []Pair, parallel int) (changed bool, err error) {
	return a.ask(ctx, pairs, parallel, a.ttl/2)
}

// ask asks about the pairs whose verdicts are unknown or as old as after,
// those it has to know first.
func (a *Access) ask(ctx context.Context, pairs []Pair, parallel int, after time.Duration) (changed bool, err error) {
	now := a.now()
	a.mu.RLock()
	var ask []Pair
	needed := map[Pair]bool{}
	seen := map[Pair]bool{}
	for _, p := range pairs {
		if seen[p] {
			continue
		}
		seen[p] = true
		v, ok := a.verdicts[p]
		if !ok || now.Sub(v.at) >= after {
			ask = append(ask, p)
			needed[p] = !ok || now.Sub(v.at) >= a.ttl
		}
	}
	a.mu.RUnlock()
	if len(ask) == 0 {
		return false, nil
	}
	sort.Slice(ask, func(i, j int) bool {
		if needed[ask[i]] != needed[ask[j]] {
			return needed[ask[i]]
		}
		if ask[i].Namespace != ask[j].Namespace {
			return ask[i].Namespace < ask[j].Namespace
		}
		return ask[i].Resource < ask[j].Resource
	})
	if parallel <= 0 {
		parallel = 16
	}
	type answer struct {
		pair    Pair
		allowed bool
		err     error
	}
	a.mu.RLock()
	checker := a.checker
	a.mu.RUnlock()
	answers := make([]answer, len(ask))
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for i, p := range ask {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, p Pair) {
			defer wg.Done()
			defer func() { <-sem }()
			ok, e := checker.CanI(ctx, a.person, "list", p.Group, p.Resource, p.Namespace)
			answers[i] = answer{pair: p, allowed: ok, err: e}
		}(i, p)
	}
	wg.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	// Ages are judged as the answers come: another stream of the person may
	// have been answered meanwhile.
	end := a.now()
	for _, ans := range answers {
		old, had := a.verdicts[ans.pair]
		if ans.err != nil {
			if had && end.Sub(old.at) < a.ttl {
				// It stands for the rest of its age, and is asked again.
				continue
			}
			if err == nil {
				err = ans.err
			}
			if had {
				delete(a.verdicts, ans.pair)
				changed = changed || old.allowed
			}
			continue
		}
		// An answer asked before a newer one came does not replace it.
		if had && old.at.After(now) {
			continue
		}
		if !had || old.allowed != ans.allowed {
			changed = true
		}
		a.verdicts[ans.pair] = verdict{allowed: ans.allowed, at: now}
	}
	if changed {
		a.version = versions.Add(1)
	}
	a.lastUse = now
	return changed, err
}

// PrepareViews is Prepare for what a page of the views needs: Pairs, and
// then Others, which follow from the answers.
func (a *Access) PrepareViews(ctx context.Context, views, namespaces []string) (changed bool, err error) {
	return a.views(ctx, views, namespaces, a.Stale, a.Prepare)
}

// RefreshViews is Refresh for the same, and says whether some are still to
// be asked.
func (a *Access) RefreshViews(ctx context.Context, views, namespaces []string) (due bool, err error) {
	_, err = a.views(ctx, views, namespaces, a.Due, a.Refresh)
	return a.Due(Pairs(views, namespaces)) || a.Due(a.Others(views, namespaces)), err
}

func (a *Access) views(ctx context.Context, views, namespaces []string, wanted func([]Pair) bool, ask func(context.Context, []Pair, int) (bool, error)) (changed bool, err error) {
	next := func(pairs []Pair) {
		if err != nil || !wanted(pairs) {
			return
		}
		var c bool
		c, err = ask(ctx, pairs, 0)
		changed = changed || c
	}
	next(Pairs(views, namespaces))
	// Across the cluster, and then by namespace where that was refused.
	next(a.Others(views, namespaces))
	next(a.Others(views, namespaces))
	return changed, err
}

// Stale reports whether any of the pairs needs asking again.
func (a *Access) Stale(pairs []Pair) bool { return a.older(pairs, a.ttl) }

// Due reports whether Refresh would ask about any of the pairs.
func (a *Access) Due(pairs []Pair) bool { return a.older(pairs, a.ttl/2) }

func (a *Access) older(pairs []Pair, age time.Duration) bool {
	now := a.now()
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, p := range pairs {
		if v, ok := a.verdicts[p]; !ok || now.Sub(v.at) >= age {
			return true
		}
	}
	return false
}

// Allow is live.Filter: whether a row of a view may be sent to the person.
func (a *Access) Allow(view, key string) bool {
	resource, namespace, cluster := live.Scope(view, key)
	if cluster {
		return a.Cluster(resource)
	}
	return a.Namespaced(resource, namespace)
}

// AllowNamespace is live.Filter: whether the person may list pods in the
// namespace, which is what makes a namespace theirs.
func (a *Access) AllowNamespace(namespace string) bool {
	return a.Namespaced("pods", namespace)
}

// AllowCluster is live.Filter: whether the person may list the
// cluster-scoped resource.
func (a *Access) AllowCluster(resource string) bool {
	return a.Cluster(resource)
}

// AllowOther is live.Filter: whether the person may list the resource in
// the namespace, or in all of them, as Others asked.
func (a *Access) AllowOther(resource, namespace string) bool {
	return a.Cluster(resource) || a.Namespaced(resource, namespace)
}

// Others lists what the views need verdicts for beyond Pairs, for the
// kinds their rows name (live.Others), as far as is known now: each kind
// across the cluster, and once that is refused, in every namespace where
// the person may list what the row stands for. So most people are asked
// about a few times, and not once for each namespace.
func (a *Access) Others(views []string, namespaces []string) []Pair {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var out []Pair
	seen := map[Pair]bool{}
	add := func(p Pair) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, view := range views {
		for _, o := range live.Others(view) {
			p := Pair{Group: groupOf(o.Resource), Resource: o.Resource}
			add(p)
			if v, ok := a.verdicts[p]; !ok || v.allowed {
				continue
			}
			for _, ns := range namespaces {
				if a.verdicts[Pair{Group: groupOf(o.Base), Resource: o.Base, Namespace: ns}].allowed {
					p.Namespace = ns
					add(p)
				}
			}
		}
	}
	return out
}

// Pairs lists what a stream of the views needs verdicts for, given the
// namespaces that exist: the cluster-scoped resources, and for every
// namespace the resources the views show there.
func Pairs(views []string, namespaces []string) []Pair {
	var out []Pair
	seen := map[Pair]bool{}
	add := func(p Pair) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, view := range views {
		namespaced, cluster := live.Resources(view)
		for _, r := range cluster {
			add(Pair{Group: groupOf(r), Resource: r})
		}
		for _, r := range namespaced {
			p := Pair{Group: groupOf(r), Resource: r}
			if ns, ok := live.NamespaceOf(view); ok {
				p.Namespace = ns
				add(p)
				continue
			}
			for _, ns := range namespaces {
				p.Namespace = ns
				add(p)
			}
		}
	}
	// The settings a browser gets depend on whether nodes may be listed.
	add(Pair{Resource: "nodes"})
	// The namespace rows and the tab counts need pods and Services in
	// every namespace, whatever tab is open.
	for _, ns := range namespaces {
		add(Pair{Resource: "pods", Namespace: ns})
		add(Pair{Resource: "services", Namespace: ns})
	}
	return out
}

// groupOf is the API group of a resource the console shows.
func groupOf(resource string) string {
	for _, k := range kube.Kinds {
		if k.Resource == resource {
			return k.Group
		}
	}
	return ""
}
