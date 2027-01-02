package learning

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// madeUp is a store of the series given, each with a sample every two
// minutes of the week before t0.
func madeUp(t *testing.T, gens []promsim.Generated) firetest.Querier {
	t.Helper()
	clock := func() time.Time { return t0 }
	p, err := promsim.New(promsim.Options{Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	p.AddGenerated("made", gens, nil)
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{})
	if err != nil {
		t.Fatal(err)
	}
	return firetest.Bind(metrics.NewClient(tr, metrics.Limits{}, nil, nil, clock), sc)
}

func madeSeries(value func(t time.Time) (float64, bool), labels ...string) promsim.Generated {
	m := map[string]string{}
	for i := 0; i < len(labels); i += 2 {
		m[labels[i]] = labels[i+1]
	}
	return promsim.Generated{Labels: m, From: t0.Add(-8 * 24 * time.Hour), Step: 2 * time.Minute, Value: value}
}

// madePod is a pod of a StatefulSet that asks for vCPU and uses some, from
// one day of the week before t0 to another.
func madePod(set string, n int, from, to, asks, uses float64) []promsim.Generated {
	pod := fmt.Sprintf("%s-%d", set, n)
	while := func(f func(t time.Time) float64) func(t time.Time) (float64, bool) {
		return func(t time.Time) (float64, bool) {
			d := t.Sub(t0).Hours() / 24
			return f(t), d >= from && d <= to
		}
	}
	return []promsim.Generated{
		madeSeries(while(func(time.Time) float64 { return 1 }), "__name__", "kube_pod_info", "namespace", "shop", "pod", pod, "created_by_kind", "StatefulSet", "created_by_name", set, "node", "n1"),
		madeSeries(while(func(time.Time) float64 { return asks }), "__name__", "kube_pod_container_resource_requests", "namespace", "shop", "pod", pod, "container", "app", "resource", "cpu"),
		madeSeries(while(func(t time.Time) float64 { return uses * t.Sub(t0.Add(-30*24*time.Hour)).Seconds() }), "__name__", "container_cpu_usage_seconds_total", "namespace", "shop", "pod", pod, "container", "app", "image", "app:1"),
	}
}

// A workload that had ten pods until yesterday, and has two now, each
// using half of what it asks for, neither asks for too little nor too much.
func TestAWorkloadWithFewerPodsNowIsNotUnderAsked(t *testing.T) {
	var gens []promsim.Generated
	for i := range 10 {
		to := -1.0
		if i < 2 {
			to = 0
		}
		gens = append(gens, madePod("web", i, -8, to, 1, 0.6)...)
	}
	// One that does ask for too little is still found.
	gens = append(gens, madePod("batch", 0, -8, 0, 1, 3)...)
	r, err := MeasureCapacity(context.Background(), madeUp(t, gens), nil, "c1", t0)
	if err != nil {
		t.Fatal(err)
	}
	if f, ok := findingOf(r, "web", checkVCPU); ok {
		t.Errorf("its pods use 0.6 of 1 vCPU each: %s", lineOf(f))
	}
	if f, ok := findingOf(r, "batch", checkVCPU); !ok || math.Abs(f.Now-3) > 0.05 || f.Against != 1 {
		t.Errorf("3 of 1 vCPU: %+v", f)
	}
}

// What is cut to the most that are kept is what weighs the least, not what
// comes last in the alphabet.
func TestTheReviewKeepsWhatWeighsMost(t *testing.T) {
	var gens []promsim.Generated
	for i := range mostKept + 5 {
		gens = append(gens, madePod(fmt.Sprintf("a%03d", i), 0, -8, 0, 2, 0.1)...)
	}
	gens = append(gens, madePod("zoo", 0, -8, 0, 64, 1)...)
	r, err := MeasureCapacity(context.Background(), madeUp(t, gens), nil, "c1", t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := findingOf(r, "zoo", checkVCPU); !ok || len(r.Findings) != mostKept || len(r.Notes) != 1 {
		t.Errorf("zoo asks for 64 vCPU and uses one: kept %v of %d, notes %q", ok, len(r.Findings), r.Notes)
	}
}

// asking keeps what it is asked, and refuses every range when it is down.
type asking struct {
	firetest.Querier
	mu   sync.Mutex
	down error
	over []string
	step []time.Duration
}

func (a *asking) QueryRange(ctx context.Context, q string, r metrics.Range) (metrics.Result, error) {
	a.mu.Lock()
	a.over, a.step = append(a.over, q), append(a.step, r.Step)
	a.mu.Unlock()
	if a.down != nil {
		return metrics.Result{}, a.down
	}
	return a.Querier.QueryRange(ctx, q, r)
}

// An hour's vCPU is that of the whole hour: a rate over its last five
// minutes missed what a job does at the top of each hour.
func TestAnHoursRateIsOfTheWholeHour(t *testing.T) {
	q := &asking{Querier: madeUp(t, madePod("batch", 0, -8, 0, 1, 3))}
	if _, err := MeasureCapacity(context.Background(), q, nil, "c1", t0); err != nil {
		t.Fatal(err)
	}
	rate, n := regexp.MustCompile(`rate\([^\[]*\[([^\]:]*)\]`), 0
	for i, text := range q.over {
		for _, m := range rate.FindAllStringSubmatch(text, -1) {
			n++
			if d, err := time.ParseDuration(m[1]); err != nil || d < q.step[i] {
				t.Errorf("a rate over %s in steps of %s: %s", m[1], q.step[i], text)
			}
		}
	}
	if n == 0 {
		t.Error("no rate was asked for")
	}
}

// A store that refuses every read is not one that is too young.
func TestAStoreThatCannotBeReadIsNotYoung(t *testing.T) {
	q := &asking{Querier: madeUp(t, madePod("batch", 0, -8, 0, 1, 3)), down: errors.New("the store is overloaded")}
	_, err := MeasureCapacity(context.Background(), q, nil, "c1", t0)
	if err == nil || errors.Is(err, ErrTooYoung) || !strings.Contains(err.Error(), "the store is overloaded") {
		t.Errorf("it says %v", err)
	}
}

// What may arrive within the day at the earliest, and at its own pace
// arrives later, is raised by nobody else: Lestrade judges by the pace.
func TestWhatArrivesSoonAtTheEarliestIsReviewed(t *testing.T) {
	it, _ := itemOf("volume.space")
	v := &reviewer{now: t0}
	const gib = 1 << 30
	for spread := 1.0; spread < 40; spread++ {
		var pts []metrics.Point
		for i := range 28 {
			noise := spread * gib * []float64{0, 1, -1, 0.5, -0.5, 1, -1, 0.5, -0.5}[i%9]
			pts = append(pts, metrics.Point{T: t0.Add(-time.Duration(27-i) * floorEvery), V: float64(100+i)*gib + noise})
		}
		tr := stats.TrendOf(pts)
		lim := stats.Limit{Value: tr.At(t0) + tr.Slope.PerHour*28, Text: it.LimitText}
		at, ok := stats.Arrival(tr, lim, t0)
		if !ok || !tr.Significant() || at.From.Sub(t0) >= arrivesAfter {
			continue
		}
		if f, ok := v.trend(it, pts, lim); !ok {
			t.Errorf("it arrives in 28 hours, %s at the earliest, and is not reviewed", at.From.Sub(t0))
		} else if f.From.Before(t0) {
			t.Errorf("it arrives at %s", f.From)
		}
		return
	}
	t.Fatal("no points made an arrival that is uncertain")
}

// A query's ranges are widened to a step, and those wider than it stay.
func TestWidened(t *testing.T) {
	for q, want := range map[string]string{
		`sum(rate(a{b="c"}[5m]))`: `sum(rate(a{b="c"}[1h]))`,
		`rate(a[2h])`:             `rate(a[2h])`,
		`a`:                       `a`,
	} {
		if got, err := profiles.Widened(q, time.Hour); err != nil || got != want {
			t.Errorf("%s: %s (%v)", q, got, err)
		}
	}
}
