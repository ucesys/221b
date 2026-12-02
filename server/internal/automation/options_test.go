package automation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/options"
)

// How many nodes' facts are read at once is an option of its own, 20 by
// default and 1 to 100, for every reading together, whatever Automation's
// MaxParallel is. It never limits how many nodes are read (owner-51).
func TestHowManyFactsAreReadAtOnce(t *testing.T) {
	if o := OptionGroup.Sets[0].Options[0]; OptionGroup.Sets[0].ID != "automation.facts_parallel" || o.ID != "automation.facts_parallel" || o.Kind != options.Int || o.Default != 20 || !o.Bounded || o.Min != 1 || o.Max != 100 {
		t.Errorf("the option: %+v", OptionGroup.Sets[0])
	}
	var nodes []string
	for i := range 130 {
		nodes = append(nodes, fmt.Sprintf("n%03d", i))
	}
	set := func(n int) func() int { return func() int { return n } }
	for name, c := range map[string]struct {
		option func() int
		want   int
	}{"none": {nil, 20}, "its default": {set(20), 20}, "one": {set(1), 1}, "7": {set(7), 7}, "100": {set(100), 100}, "0": {set(0), 1}, "over": {set(500), 100}} {
		exec := &factsExec{down: map[string]string{}, slow: 2 * time.Millisecond}
		if c.want > 20 {
			exec.slow = 50 * time.Millisecond
		}
		e, st := stubEngine(exec, nil, nil)
		e.opts.MaxParallel, e.opts.FactsParallel = 2, c.option
		got, err := e.CollectFacts(context.Background(), "local", nodes, Who{Name: "Ann"})
		if err != nil || len(got) != len(nodes) || len(exec.asked) != len(nodes) {
			t.Fatalf("%s: %d read of %d, %v", name, len(exec.asked), len(nodes), err)
		}
		if exec.peak != c.want {
			t.Errorf("%s: %d at once, want %d", name, exec.peak, c.want)
		}
		if kept, _ := st.Facts(context.Background(), "local"); len(kept) != len(nodes) {
			t.Errorf("%s: %d kept", name, len(kept))
		}
	}

	// Two readings at once share it, and both read every node.
	exec := &factsExec{down: map[string]string{}, slow: 2 * time.Millisecond}
	e, _ := stubEngine(exec, nil, nil)
	e.opts.FactsParallel = set(4)
	var wg sync.WaitGroup
	for _, cluster := range []string{"local", "edge"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.CollectFacts(context.Background(), cluster, nodes[:30], Who{Name: "Ann"}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(exec.asked) != 60 || exec.peak > 4 || e.reads.in != 0 {
		t.Errorf("two readings: %d asked, %d at once, %d still in", len(exec.asked), exec.peak, e.reads.in)
	}

	// A reading cancelled while it waits asks no more nodes, and gives
	// nothing back that it did not take.
	exec = &factsExec{down: map[string]string{}, slow: 30 * time.Millisecond}
	e, _ = stubEngine(exec, nil, nil)
	e.opts.FactsParallel = set(1)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(10*time.Millisecond, cancel)
	got, err := e.CollectFacts(ctx, "local", nodes[:5], Who{Name: "Ann"})
	if !errors.Is(err, context.Canceled) && err != nil || len(exec.asked) != 1 || len(got) != 5 || !strings.Contains(got[4].Error, "canceled") || e.reads.in != 0 {
		t.Errorf("cancelled: asked %v, %+v, %v, %d still in", exec.asked, got[4], err, e.reads.in)
	}
}
