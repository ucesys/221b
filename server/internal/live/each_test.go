package live

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/fake"
)

func TestEachCallsForAll(t *testing.T) {
	for _, n := range []int{0, 1, buildShare, 2*buildShare - 1, 2 * buildShare, 10*buildShare + 7} {
		calls := make([]atomic.Int32, n)
		each(n, func(i int) { calls[i].Add(1) })
		for i := range calls {
			if got := calls[i].Load(); got != 1 {
				t.Fatalf("of %d, %d was called %d times", n, i, got)
			}
		}
	}
}

// What goes wrong with one row is the caller's to recover, as a request's
// handler does: on a goroutine of its own it would end the console.
func TestAPanicInEachIsTheCallers(t *testing.T) {
	for _, n := range []int{10, 10 * buildShare} {
		func() {
			defer func() {
				if got := recover(); got != "row 7" {
					t.Errorf("of %d: recovered %v", n, got)
				}
			}()
			each(n, func(i int) {
				if i == 7 {
					panic("row 7")
				}
			})
		}()
	}
}

// together says when two nodes' pods are read at the same time, for which
// each read waits a moment.
type together struct {
	*fake.Source
	ctx     context.Context
	reading atomic.Int32
	met     chan struct{}
	seen    atomic.Bool
}

func (s *together) PodsOn(string) []*corev1.Pod {
	if s.seen.Load() || s.ctx.Err() != nil {
		return nil
	}
	if s.reading.Add(1) >= 2 && s.seen.CompareAndSwap(false, true) {
		close(s.met)
	}
	select {
	case <-s.met:
	case <-s.ctx.Done():
	}
	s.reading.Add(-1)
	return nil
}

// A large cluster's rows are built a few at a time: one after the other,
// building them all held back every change for 6 to 7 seconds with 15,000
// nodes, twice a minute (check-23). They are the rows there would be.
func TestManyRowsAreBuiltAFewAtATime(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		t.Skip("one vCPU builds one row at a time")
	}
	var names []string
	for i := range 2 * buildShare {
		names = append(names, fmt.Sprintf("n%05d", i))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	src := &together{Source: fake.New(names...), ctx: ctx, met: make(chan struct{})}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s := New(src, Options{Now: func() time.Time { return now }})
	s.Notify(listed())
	s.Process()
	if !src.seen.Load() {
		t.Fatal("the rows were built one after the other")
	}
	if len(s.members) != len(names) {
		t.Errorf("%d nodes are kept for the fleets, not %d", len(s.members), len(names))
	}
	rows := decodeSnapshot(t, s.Snapshot([]string{ViewNodes}, nil)).Views[ViewNodes].Rows
	if len(rows) != len(names) {
		t.Fatalf("%d rows", len(rows))
	}
	for _, at := range []int{0, 499, len(names) - 1} {
		one := New(fake.New(names[at]), Options{Now: func() time.Time { return now }})
		one.Notify(listed())
		one.Process()
		if want, _ := one.Row(ViewNodes, names[at]); len(want) == 0 || !bytes.Equal(rows[at], want) {
			t.Errorf("row %d is %s, not %s", at, rows[at], want)
		}
	}
}
