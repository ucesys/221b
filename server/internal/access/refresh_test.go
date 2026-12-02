package access_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/access"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
)

// A page left open asks again before its answers run out, and a question
// that fails then takes nothing away while the answer still stands: many
// people's answers running out together could not all be asked again in
// time, and their rows went until the next try.
func TestARefreshAsksBeforeTheAnswersRunOut(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	c := &checker{}
	cache := access.NewCache(access.Options{TTL: time.Minute, Now: func() time.Time { return now }, Parallel: 4})
	a := cache.For("local", c, kube.Person{User: "dev@corp.example"})
	ctx := context.Background()
	pairs := access.Pairs([]string{live.ViewPods}, []string{"web", "kube-system"})
	if _, err := a.Prepare(ctx, pairs, 0); err != nil {
		t.Fatal(err)
	}
	asked, v := c.asked.Load(), a.Version()

	// Before half their age, nothing is asked.
	now = now.Add(29 * time.Second)
	if a.Due(pairs) {
		t.Fatal("due before half the age")
	}
	if changed, err := a.Refresh(ctx, pairs, 0); changed || err != nil || c.asked.Load() != asked {
		t.Fatalf("asked before half the age: %v %v %d", changed, err, c.asked.Load())
	}

	// Past half their age they are asked again, while they stand. A
	// question that fails then is no error and takes nothing away.
	now = now.Add(2 * time.Second)
	if !a.Due(pairs) || a.Stale(pairs) {
		t.Fatal("past half the age: due, and not stale")
	}
	c.fail.Store(true)
	changed, err := a.Refresh(ctx, pairs, 0)
	if err != nil || changed || !a.Allow(live.ViewPods, "web/shop") || a.Version() != v || c.asked.Load() != 2*asked {
		t.Fatalf("a failed early question took an answer that stands: changed=%v err=%v asked=%d", changed, err, c.asked.Load())
	}
	if a.Allow(live.ViewPods, "kube-system/dns") {
		t.Fatal("a refusal turned into an answer that allows")
	}

	// Answered anew, they stand a whole age from then.
	c.fail.Store(false)
	if _, err := a.Refresh(ctx, pairs, 0); err != nil || a.Due(pairs) || c.asked.Load() != 3*asked {
		t.Fatalf("answered anew: %v due=%v asked=%d", err, a.Due(pairs), c.asked.Load())
	}
	now = now.Add(50 * time.Second)
	if a.Stale(pairs) || !a.Allow(live.ViewPods, "web/shop") {
		t.Fatal("the new answers did not stand their age")
	}

	// Past its age, an answer that cannot be asked again stops allowing,
	// as with Prepare, and the stream hears that it failed.
	c.fail.Store(true)
	now = now.Add(time.Minute)
	changed, err = a.Refresh(ctx, pairs, 0)
	if err == nil || !changed || a.Allow(live.ViewPods, "web/shop") || a.Version() == v {
		t.Fatalf("an answer past its age kept allowing: changed=%v err=%v", changed, err)
	}
}

// order is a checker that keeps the namespaces it was asked about, in order.
type order struct {
	mu  sync.Mutex
	got []string
}

func (o *order) CanI(_ context.Context, _ kube.Person, _, _, _, namespace string) (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.got = append(o.got, namespace)
	return true, nil
}

// What a page has to know is asked before what is asked early, so a
// refresh cut short leaves out what still stands.
func TestARefreshAsksFirstWhatThePageHasToKnow(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	o := &order{}
	cache := access.NewCache(access.Options{TTL: time.Minute, Now: func() time.Time { return now }})
	a := cache.For("local", o, kube.Person{User: "dev@corp.example"})
	ctx := context.Background()
	if _, err := a.Prepare(ctx, access.Pairs([]string{live.ViewPods}, []string{"a-old"}), 1); err != nil {
		t.Fatal(err)
	}
	now = now.Add(31 * time.Second)
	o.got = nil
	if _, err := a.Refresh(ctx, access.Pairs([]string{live.ViewPods}, []string{"a-old", "z-new"}), 1); err != nil {
		t.Fatal(err)
	}
	last := -1
	for i, ns := range o.got {
		if ns == "z-new" {
			last = i
		}
	}
	for i, ns := range o.got {
		if ns == "a-old" && i < last {
			t.Fatalf("an early question came before one the page has to know: %v", o.got)
		}
	}
	if last < 0 {
		t.Fatalf("the new namespace was not asked: %v", o.got)
	}
}

// slow answers at once what it is asked, and holds the answer back while
// hold is set.
type slow struct {
	deny    atomic.Bool
	hold    atomic.Bool
	held    chan struct{}
	release chan struct{}
}

func (s *slow) CanI(_ context.Context, _ kube.Person, _, _, _, _ string) (bool, error) {
	allowed := !s.deny.Load()
	if s.hold.Load() {
		s.held <- struct{}{}
		<-s.release
	}
	return allowed, nil
}

// An answer asked before a newer one came does not replace it: a right
// taken away would come back, for a whole age, from a question that was
// slow to be answered.
func TestAnOlderAnswerDoesNotReplaceANewerOne(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	later := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	k := &slow{held: make(chan struct{}), release: make(chan struct{})}
	cache := access.NewCache(access.Options{TTL: time.Minute, Now: clock})
	a := cache.For("local", k, kube.Person{User: "dev@corp.example"})
	ctx := context.Background()
	pairs := []access.Pair{{Resource: "pods", Namespace: "web"}}
	if _, err := a.Prepare(ctx, pairs, 1); err != nil || !a.Namespaced("pods", "web") {
		t.Fatal("not allowed at first")
	}
	// The answer runs out; one question is asked and is slow to come back.
	later(2 * time.Minute)
	k.hold.Store(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = a.Prepare(ctx, pairs, 1)
	}()
	<-k.held
	k.hold.Store(false)
	// Meanwhile the right is taken away, and another question hears it.
	k.deny.Store(true)
	later(time.Second)
	if _, err := a.Prepare(ctx, pairs, 1); err != nil || a.Namespaced("pods", "web") {
		t.Fatal("the newer answer did not take the right away")
	}
	close(k.release)
	<-done
	if a.Namespaced("pods", "web") {
		t.Fatal("the older answer gave the right back")
	}
}
