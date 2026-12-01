package automation

import (
	"context"
	"sync"

	"github.com/ucesys/221b/server/internal/options"
)

// How many nodes and hosts have their facts read at the same time
// (owner-51): by the job Node facts, Refresh and Collect facts together.
// It limits reads at the same time, never how many nodes are read. A
// script that declares facts reads them as a part of its run, in the
// run's batches (MaxParallel).
const (
	FactsParallelOption  = "automation.facts_parallel"
	DefaultFactsParallel = 20
	MinFactsParallel     = 1
	MaxFactsParallel     = 100
)

// OptionGroup is Automation's options, in All options.
var OptionGroup = &options.Group{ID: "automation", Name: "Automation", Sets: []options.Set{{
	ID: FactsParallelOption,
	Options: []options.Option{{
		ID: FactsParallelOption, Name: "Node facts read at once", Kind: options.Int, Default: DefaultFactsParallel,
		Bounded: true, Min: MinFactsParallel, Max: MaxFactsParallel, Unit: "nodes",
		Description: "How many nodes and hosts 221B reads the facts of at the same time, for the job Node facts, Refresh and Collect facts together. Every node asked for is read, whatever the number. A change is for reads that start after it. How many nodes a script runs on at once is not set here.",
	}},
}}}

// factsParallel is the option as it is now.
func (e *Engine) factsParallel() int {
	n := DefaultFactsParallel
	if e.opts.FactsParallel != nil {
		n = e.opts.FactsParallel()
	}
	return min(max(n, MinFactsParallel), MaxFactsParallel)
}

// gate lets so many through at the same time, whoever asks. Its zero
// value is ready to use.
type gate struct {
	mu     sync.Mutex
	in     int
	change chan struct{}
}

// enter waits until fewer than limit are in, or ctx ends.
func (g *gate) enter(ctx context.Context, limit int) error {
	for {
		g.mu.Lock()
		if err := ctx.Err(); err != nil {
			g.mu.Unlock()
			return err
		}
		if g.in < limit {
			g.in++
			g.mu.Unlock()
			return nil
		}
		if g.change == nil {
			g.change = make(chan struct{})
		}
		change := g.change
		g.mu.Unlock()
		select {
		case <-change:
		case <-ctx.Done():
		}
	}
}

// leave lets one more through.
func (g *gate) leave() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.in--
	if g.change != nil {
		close(g.change)
		g.change = nil
	}
}
