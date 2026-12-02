package live

import (
	"runtime"
	"sync"
	"sync/atomic"
)

const (
	// buildWorkers is how many rows of a view are built at a time, at
	// most: a large cluster's are then there sooner, and most of the
	// machine is left to the rest of the console.
	buildWorkers = 4
	// buildShare is the fewest rows a worker is started for: fewer are
	// built as fast by one.
	buildShare = 500
)

// each calls f with 0 to n-1, and returns once all have: in order, or, for
// many, a few at a time and in no order. f must then be safe to call so.
// A panic in f is the caller's, as without workers: a request's is
// answered, and does not end the console.
func each(n int, f func(i int)) {
	workers := min(buildWorkers, runtime.GOMAXPROCS(0), n/buildShare)
	if workers < 2 {
		for i := range n {
			f(i)
		}
		return
	}
	var (
		wg     sync.WaitGroup
		next   atomic.Int64
		failed atomic.Pointer[any]
	)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if v := recover(); v != nil {
					failed.CompareAndSwap(nil, &v)
				}
			}()
			for failed.Load() == nil {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				f(i)
			}
		}()
	}
	wg.Wait()
	if v := failed.Load(); v != nil {
		panic(*v)
	}
}
