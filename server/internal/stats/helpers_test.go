package stats

import (
	"math"
	"math/rand/v2"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
)

// t0 is the moment the made series of the tests start.
var t0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// made is n points from start, one each step, of f(i).
func made(start time.Time, step time.Duration, n int, f func(i int) float64) []metrics.Point {
	out := make([]metrics.Point, n)
	for i := range out {
		out[i] = metrics.Point{T: start.Add(time.Duration(i) * step), V: f(i)}
	}
	return out
}

// noise is a source of the tests' own noise, the same at every run.
func noise(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)) }

// sawtooth rises from low to high over each period, then falls back at
// once: a process that frees memory in bursts.
func sawtooth(low, high float64, period, step time.Duration) func(i int) float64 {
	per := int(period / step)
	return func(i int) float64 {
		return low + (high-low)*float64(i%per)/float64(per-1)
	}
}

// ar1 is n values of an autocorrelated series: x_t = φ·x_{t−1} + e_t.
func ar1(r *rand.Rand, n int, phi float64) []float64 {
	xs := make([]float64, n)
	prev := 0.0
	for i := range xs {
		prev = phi*prev + r.NormFloat64()
		xs[i] = prev
	}
	return xs
}

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

// executor is the design's object.
var executor = firetest.Object{Cluster: "lakehouse", Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}

const gib = float64(1 << 30)
