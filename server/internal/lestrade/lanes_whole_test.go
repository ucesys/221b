package lestrade

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
)

// cappedPods is a store of one namespace's pods, a series each, which
// keeps 1,000 series of an answer, as the metrics client does.
type cappedPods struct{ pods []string }

func (c cappedPods) answer(query string, from, to time.Time, step time.Duration) (metrics.Result, error) {
	e, err := parser.NewParser(parser.Options{}).ParseExpr(query)
	if err != nil {
		return metrics.Result{}, err
	}
	var res metrics.Result
	n := 0
	for _, pod := range c.pods {
		ok := true
		parser.Inspect(e, func(node parser.Node, _ []parser.Node) error {
			if vs, is := node.(*parser.VectorSelector); is {
				for _, m := range vs.LabelMatchers {
					ok = ok && (m.Name != "pod" || m.Value == "" || m.Matches(pod))
				}
			}
			return nil
		})
		if !ok {
			continue
		}
		if n++; n > 1000 {
			continue
		}
		s := metrics.Series{Labels: map[string]string{"namespace": "big", "pod": pod}}
		for at := from; !at.After(to); at = at.Add(step) {
			s.Points = append(s.Points, metrics.Point{T: at, V: 1 << 30})
		}
		res.Series = append(res.Series, s)
	}
	if a, is := e.(*parser.AggregateExpr); is && a.Op == parser.COUNT && len(a.Grouping) == 0 {
		return metrics.Result{Series: []metrics.Series{{Labels: labels.EmptyLabels().Map(), Points: []metrics.Point{{T: to, V: float64(n)}}}}}, nil
	}
	if n > 1000 {
		res.Cut = []string{fmt.Sprintf("1,000 of %d series", n)}
	}
	return res, nil
}

func (c cappedPods) Query(_ context.Context, q string, at time.Time) (metrics.Result, error) {
	return c.answer(q, at, at, time.Minute)
}

func (c cappedPods) QueryRange(_ context.Context, q string, r metrics.Range) (metrics.Result, error) {
	return c.answer(q, r.Start, r.End, r.Step)
}

// The steady and slow lanes read every pod of a namespace past one answer
// of the store, and its limits, each series once (MX-48). Before, the
// workloads beyond the cut were not evaluated.
func TestALaneReadsANamespacePastOneAnswerWhole(t *testing.T) {
	var store cappedPods
	for i := 0; i < 2600; i++ {
		store.pods = append(store.pods, fmt.Sprintf("app-%d-7c8b5d6f9-%05x", i%40, i*7919%1048576))
	}
	it, ok := profiles.Item{}, false
	for _, c := range profiles.Catalogue() {
		if c.By == profiles.ByPod && c.LimitQuery != "" {
			it, ok = c, true
			break
		}
	}
	if !ok {
		t.Fatal("no catalogue item of a pod with a limit")
	}
	l := &laneLook{w: &Watch{o: Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}, c: Cluster{ID: "c1"}, q: store, now: t0, lane: LaneSlow}
	s := (&subject{item: &it, by: it.By}).in("big")
	once := func(what string, list []metrics.Series, err error) {
		t.Helper()
		seen := map[string]int{}
		for _, x := range list {
			seen[x.Labels["pod"]]++
		}
		if err != nil || len(seen) != len(store.pods) || len(list) != len(store.pods) {
			t.Fatalf("%s: %d series of %d pods, want %d: %v", what, len(list), len(seen), len(store.pods), err)
		}
	}
	list, err := l.rangeWhole(context.Background(), s, s.query, slowWindow, laneStep)
	once("the window", list, err)
	if n := len(list[0].Points); n != int(slowWindow/laneStep)+1 {
		t.Fatalf("%d points of a series", n)
	}
	list, short, err := profiles.Whole(context.Background(), store, s.limitQuery, s.by, t0)
	once("the limits", list, err)
	if short != "" {
		t.Fatalf("said short: %s", short)
	}
	// What one answer keeps, as the lanes read it before.
	if cut, err := l.rangeOf(context.Background(), s.query, slowWindow, laneStep); err != nil || len(cut) != 1000 {
		t.Fatalf("one answer: %d series, %v", len(cut), err)
	}
}
