package stats

import (
	"math"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// The statistics' own claims (decisions 1 to 5 and 11), tested on made
// series where the answer is known (MX-12, "What was not verified" 1).

// Six of six rising floors pass at p < 0.01: the exact p is 2/720.
func TestSixRisingPassTheTrendTest(t *testing.T) {
	m := MannKendall([]float64{1, 2, 3, 4, 5, 6})
	if !m.Exact || m.S != 15 || !near(m.P, 2.0/720, 1e-12) || !m.Significant() || !m.Rising() {
		t.Fatalf("six rising: %+v", m)
	}
	if got := pWords(m.P); got != "p 0.003" {
		t.Errorf("its p in words: %q", got)
	}
	// One out of order is not enough at n = 6 (p 0.017), and five are too
	// few whatever their order.
	if m := MannKendall([]float64{1, 2, 4, 3, 5, 6}); m.Significant() {
		t.Errorf("five of six rising passed: %+v", m)
	}
	if m := MannKendall([]float64{1, 2, 3, 4, 5}); m.Significant() || !near(m.P, 2.0/120, 1e-12) {
		t.Errorf("five values: %+v", m)
	}
	falling := MannKendall([]float64{6, 5, 4, 3, 2, 1})
	if !falling.Significant() || falling.Rising() {
		t.Errorf("six falling: %+v", falling)
	}
}

// The exact null distribution is Mahonian: its counts for n = 4 are 1, 3,
// 5, 6, 5, 3, 1 orders with 0 to 6 falling pairs.
func TestTheExactDistributionIsMahonian(t *testing.T) {
	// S = 6 − 2·inversions; P(|S| ≥ s), two-sided.
	for _, c := range []struct {
		s    float64
		want float64
	}{{6, 2.0 / 24}, {4, 8.0 / 24}, {2, 18.0 / 24}, {0, 1}} {
		if got := exactP(4, c.s); !near(got, c.want, 1e-12) {
			t.Errorf("n 4, S %v: p %v, want %v", c.s, got, c.want)
		}
	}
	// At n = 10 the exact and the normal approximation agree closely in the
	// middle of the range.
	xs := []float64{1, 3, 2, 5, 4, 7, 6, 9, 10, 8}
	exact := MannKendall(xs)
	normal := mannKendall(append(xs, 11), false) // n 11: the approximation
	if !exact.Exact || normal.Exact {
		t.Fatalf("which form: %+v %+v", exact, normal)
	}
	if exact.P > 0.01 || exact.P < 0.0001 {
		t.Errorf("n 10, S %v: p %v", exact.S, exact.P)
	}
	// With ties, the normal approximation with the ties correction.
	tied := MannKendall([]float64{1, 1, 2, 3, 4, 5, 6})
	if tied.Exact || !near(tied.Var, (7*6*19-2*1*9)/18.0*tied.Factor, 1e-9) {
		t.Errorf("ties: %+v", tied)
	}
}

// White noise gives fewer than 1% false trends over 1,000 runs, at the
// sizes the floors have (6 to 96 periods).
func TestWhiteNoiseGivesFewFalseTrends(t *testing.T) {
	var total, runs int
	for _, n := range []int{6, 8, 10, 12, 24, 48, 96} {
		r := noise(uint64(n))
		found := 0
		for run := 0; run < 1000; run++ {
			if MannKendall(ar1(r, n, 0)).Significant() {
				found++
			}
		}
		t.Logf("n %d: %d of 1000 false trends", n, found)
		// Each size within the chance of a 1% test over 1,000 runs (at most
		// 1.5%); all of them together under 1%.
		if found > 15 {
			t.Errorf("n %d: %d false trends of 1000", n, found)
		}
		total += found
		runs += 1000
	}
	if rate := float64(total) / float64(runs); rate >= 0.01 {
		t.Errorf("white noise: %.2f%% false trends over %d runs", rate*100, runs)
	}
}

// An autocorrelated series (AR(1)) makes the plain test see trends that
// are not there; Hamed and Rao's correction, as decided (the ranks of the
// series less its Theil–Sen line, the significant lags), reports fewer.
// It does not bring them down to the test's 1%: measured here, it takes
// off a third to a half where n ≥ 48 (the report gives the numbers).
func TestTheCorrectionReportsFewerFalseTrendsOnAR1(t *testing.T) {
	for _, c := range []struct {
		n   int
		phi float64
	}{{48, 0.5}, {96, 0.5}, {96, 0.7}, {200, 0.5}} {
		r := noise(uint64(c.n) * 1000)
		plain, corrected := 0, 0
		for run := 0; run < 1000; run++ {
			xs := ar1(r, c.n, c.phi)
			if mannKendall(xs, false).Significant() {
				plain++
			}
			if MannKendall(xs).Significant() {
				corrected++
			}
		}
		t.Logf("n %d, φ %.1f: plain %d, corrected %d of 1000", c.n, c.phi, plain, corrected)
		if plain < 80 {
			t.Errorf("n %d, φ %.1f: the plain test reported only %d of 1000; it should over-report", c.n, c.phi, plain)
		}
		if corrected >= plain {
			t.Errorf("n %d, φ %.1f: corrected %d against plain %d", c.n, c.phi, corrected, plain)
		}
		if c.n >= 96 && corrected*3 > plain*2 {
			t.Errorf("n %d, φ %.1f: corrected %d against plain %d; the correction should take off at least a third", c.n, c.phi, corrected, plain)
		}
	}
	// Hamed and Rao's factor is never below 1, and is about 1 for white
	// noise.
	r := noise(5)
	for run := 0; run < 100; run++ {
		if f := hamedRao(ar1(r, 50, 0)); f < 1 || f > 2 {
			t.Fatalf("white noise's factor %v", f)
		}
	}
	if f := hamedRao(ar1(noise(6), 200, 0.8)); f < 2 {
		t.Errorf("a strongly autocorrelated series' factor %v", f)
	}
}

// A true trend is still found through the correction: a rising line with
// noise of the same size as its whole rise, at n 24.
func TestTheCorrectionKeepsATrueTrend(t *testing.T) {
	r := noise(11)
	found := 0
	for run := 0; run < 200; run++ {
		xs := make([]float64, 24)
		for i := range xs {
			xs[i] = float64(i)/2 + r.NormFloat64()*2
		}
		if MannKendall(xs).Significant() {
			found++
		}
	}
	if found < 180 {
		t.Errorf("a true trend found %d of 200 times", found)
	}
}

// Theil–Sen's slope ignores a spike, and Sen's 90% range holds the true
// slope about 90% of the time.
func TestTheilSenAndItsRange(t *testing.T) {
	pts := made(t0, time.Hour, 12, func(i int) float64 { return 2 * float64(i) })
	pts[5].V = 1000 // a spike
	tr := TrendOf(pts)
	if !near(tr.Slope.PerHour, 2, 1e-9) || tr.Slope.Low > 2 || tr.Slope.High < 2 {
		t.Fatalf("with a spike: %+v", tr.Slope)
	}
	r := noise(3)
	held := 0
	for run := 0; run < 1000; run++ {
		pts := made(t0, 20*time.Minute, 18, func(i int) float64 { return 0.2*float64(i) + r.NormFloat64()*0.3 })
		tr := TrendOf(pts) // 0.2 every 20 minutes: 0.6 an hour
		if tr.Slope.Low <= 0.6 && 0.6 <= tr.Slope.High {
			held++
		}
	}
	t.Logf("the 90%% range held the slope %d of 1000 times", held)
	if held < 850 || held > 960 {
		t.Errorf("the 90%% range held the slope %d of 1000 times", held)
	}
}

// Pettitt finds a step where it is, through noise; on a ramp it finds the
// middle, where the hinge finds the start (decision 3's reason).
func TestPettittAndTheHinge(t *testing.T) {
	r := noise(9)
	xs := make([]float64, 84)
	for i := range xs {
		xs[i] = 50 + r.NormFloat64()*3
		if i >= 72 {
			xs[i] += 100
		}
	}
	first, _, p := Pettitt(xs)
	if first != 72 || p >= TrendAlpha {
		t.Fatalf("a step at 72: found %d, p %v", first, p)
	}
	// Plain Pettitt, the largest |U_t|, draws this change toward the middle.
	if plain := pettittPlain(xs); plain == 72 {
		t.Logf("plain Pettitt found it too, at %d", plain)
	} else {
		t.Logf("plain Pettitt put the step at %d", plain)
	}
	// Steps toward either end and in the middle, through noise.
	for _, at := range []int{16, 42, 70} {
		ys := make([]float64, 84)
		for i := range ys {
			ys[i] = 50 + r.NormFloat64()*3
			if i >= at {
				ys[i] += 30
			}
		}
		if got, _, p := Pettitt(ys); got < at-1 || got > at+1 || p >= TrendAlpha {
			t.Errorf("a step at %d: found %d, p %v", at, got, p)
		}
	}
	// Its power: a step with 8 points after it, of 84, is not significant
	// however large it is (K ≤ 8 × 76).
	end := make([]float64, 84)
	for i := range end {
		end[i] = float64(i % 7)
		if i >= 76 {
			end[i] += 1000
		}
	}
	if _, _, p := Pettitt(end); p < TrendAlpha {
		t.Errorf("8 of 84 points after a step: p %v", p)
	}
	// Spikes do not move it: ranks ignore their size.
	xs[10], xs[30] = 10000, -10000
	if first, _, _ := Pettitt(xs); first != 72 {
		t.Errorf("with spikes: found %d", first)
	}
	if _, _, p := Pettitt(ar1(noise(10), 84, 0)); p < 0.01 {
		t.Errorf("white noise has a change point, p %v", p)
	}
	// Flat for 12 points, then rising.
	ts := make([]float64, 36)
	ys := make([]float64, 36)
	for i := range ts {
		ts[i] = float64(i) / 3
		ys[i] = 2
		if i > 12 {
			ys[i] = 2 + 0.2*float64(i-12)
		}
		ys[i] += r.NormFloat64() * 0.02
	}
	if k := Hinge(ts, ys); k < 11 || k > 13 {
		t.Errorf("the hinge is at %d, want 12", k)
	}
	if first, _, _ := Pettitt(ys); first < 18 {
		t.Errorf("Pettitt put the ramp's change at %d; it puts it near the middle", first)
	}
}

// The cycle of a sawtooth comes out of its autocorrelation, rounded up to
// a bucket; noise, a wandering series and a trend give none of their own.
func TestTheCycle(t *testing.T) {
	step := 30 * time.Second
	n := 2880
	saw := made(t0, step, n, sawtooth(2*gib, 3*gib, 20*time.Minute, step))
	if c, ok := Cycle(saw, step); !ok || c != 20*time.Minute {
		t.Fatalf("a 20-minute sawtooth: %v %v", c, ok)
	}
	// Noise on top, and a rising floor under it (the leak), change nothing.
	r := noise(21)
	leak := made(t0, step, n, func(i int) float64 {
		return sawtooth(2*gib, 3*gib, 20*time.Minute, step)(i) + 0.6*gib*float64(i)/120 + r.NormFloat64()*0.05*gib
	})
	if c, ok := Cycle(leak, step); !ok || c != 20*time.Minute {
		t.Errorf("the leak's cycle: %v %v", c, ok)
	}
	// A 50-minute cycle is rounded up to an hour; a 7-minute one to 10.
	if c, ok := Cycle(made(t0, step, n, sawtooth(0, 10, 50*time.Minute, step)), step); !ok || c != time.Hour {
		t.Errorf("a 50-minute cycle: %v %v", c, ok)
	}
	if c, ok := Cycle(made(t0, step, n, func(i int) float64 { return math.Sin(2 * math.Pi * float64(i) / 14) }), step); !ok || c != 10*time.Minute {
		t.Errorf("a 7-minute sine: %v %v", c, ok)
	}
	// Only the last 24 hours count: two days of points, the first noise.
	two := append(made(t0.Add(-24*time.Hour), step, n, func(int) float64 { return r.NormFloat64() }), saw...)
	if c, ok := Cycle(two, step); !ok || c != 20*time.Minute {
		t.Errorf("the last day's cycle: %v %v", c, ok)
	}
	for name, pts := range map[string][]metrics.Point{
		"white noise": made(t0, step, n, func(int) float64 { return r.NormFloat64() }),
		"a random walk": func() []metrics.Point {
			v := 0.0
			return made(t0, step, n, func(int) float64 { v += r.NormFloat64(); return v })
		}(),
		"a strong AR(1)": func() []metrics.Point {
			xs := ar1(r, n, 0.98)
			return made(t0, step, n, func(i int) float64 { return xs[i] })
		}(),
		"a line":     made(t0, step, n, func(i int) float64 { return float64(i) }),
		"a constant": made(t0, step, n, func(int) float64 { return 7 }),
		"a day's sine, longer than 6 hours": made(t0, step, n, func(i int) float64 {
			return math.Sin(2 * math.Pi * float64(i) / 2880)
		}),
	} {
		if c, ok := Cycle(pts, step); ok {
			t.Errorf("%s has a cycle of %v", name, c)
		}
	}
	// A missing stretch (a gap in the scrape) does not hide it.
	gappy := append(append([]metrics.Point(nil), saw[:1000]...), saw[1200:]...)
	if c, ok := Cycle(gappy, step); !ok || c != 20*time.Minute {
		t.Errorf("with a gap: %v %v", c, ok)
	}
	// Buckets.
	for d, want := range map[time.Duration]time.Duration{2 * time.Minute: 5 * time.Minute, 20 * time.Minute: 20 * time.Minute, 21 * time.Minute: 30 * time.Minute, 4 * time.Hour: 6 * time.Hour} {
		if got, ok := bucketUp(d); !ok || got != want {
			t.Errorf("%v rounds up to %v, want %v", d, got, want)
		}
	}
	if _, ok := bucketUp(7 * time.Hour); ok {
		t.Error("7 hours has a bucket")
	}
}

// The floors of a sawtooth are its lowest values, one a period.
func TestFloorsOf(t *testing.T) {
	step := 30 * time.Second
	pts := made(t0, step, 240, func(i int) float64 {
		return sawtooth(2, 3, 20*time.Minute, step)(i) + 0.2*float64(i/40)
	})
	fl := FloorsOf(pts, 20*time.Minute, false)
	if len(fl) != 6 {
		t.Fatalf("%d floors: %v", len(fl), fl)
	}
	// A window is (t − period, t], as Prometheus's: a tooth's first
	// sample ends the window before, so each floor is the tooth's second.
	for i, p := range fl {
		if want := 2 + 1.0/39 + 0.2*float64(i); !near(p.V, want, 1e-9) {
			t.Errorf("floor %d is %v, want %v", i, p.V, want)
		}
	}
	if top := FloorsOf(pts, 20*time.Minute, true); !near(top[0].V, 3, 1e-9) {
		t.Errorf("the highest of the first period: %v", top[0].V)
	}
}

// The robust median, MAD and quantiles, and the masking of abnormal spans.
func TestRobust(t *testing.T) {
	xs := []float64{1, 2, 3, 4, 100}
	if Median(xs) != 3 || !near(MAD(xs), 1.4826, 1e-12) {
		t.Errorf("median %v MAD %v", Median(xs), MAD(xs))
	}
	if Median([]float64{1, 2, 3, 4}) != 2.5 || !math.IsNaN(Median(nil)) {
		t.Error("an even median, or none")
	}
	if q := Quantile([]float64{0, 10}, 0.99); !near(q, 9.9, 1e-12) {
		t.Errorf("p99 of 0 and 10: %v", q)
	}
	pts := made(t0, time.Minute, 10, func(i int) float64 { return float64(i) })
	kept := Mask(pts, []Span{{From: t0.Add(2 * time.Minute), To: t0.Add(4 * time.Minute), Reason: SpanAlert}, {From: t0.Add(8 * time.Minute), Reason: SpanCase}})
	if len(kept) != 5 || kept[2].V != 5 || kept[4].V != 7 {
		t.Errorf("masked: %v", kept)
	}
	if got := covered([]Span{{From: t0, To: t0.Add(time.Hour)}, {From: t0.Add(30 * time.Minute), To: t0.Add(2 * time.Hour)}}, t0.Add(-time.Hour), t0.Add(90*time.Minute)); got != 90*time.Minute {
		t.Errorf("covered %v", got)
	}
	// What is not a number is left out; order is restored.
	messy := []metrics.Point{{T: t0.Add(time.Minute), V: 1}, {T: t0, V: math.NaN()}, {T: t0.Add(-time.Minute), V: 2}}
	if c := clean(messy); len(c) != 2 || c[0].V != 2 {
		t.Errorf("clean: %v", c)
	}
}
