package firetest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// halving answers a range with a cut answer when it is longer than a limit,
// as the client does when an answer has too many points.
type halving struct {
	limit  time.Duration
	asked  []metrics.Range
	points int
}

func (h *halving) Query(context.Context, string, time.Time) (metrics.Result, error) {
	return metrics.Result{}, nil
}

func (h *halving) QueryRange(_ context.Context, _ string, r metrics.Range) (metrics.Result, error) {
	h.asked = append(h.asked, r)
	if r.End.Sub(r.Start) > h.limit {
		return metrics.Result{Cut: []string{"only the first 250000 points are kept"}}, nil
	}
	var pts []metrics.Point
	for t := r.Start; !t.After(r.End); t = t.Add(r.Step) {
		pts = append(pts, metrics.Point{T: t, V: 1})
	}
	h.points += len(pts)
	return metrics.Result{Series: []metrics.Series{{Labels: map[string]string{"pod": "p"}, Points: pts}}}, nil
}

// A chunk whose answer the client cut is asked again in halves, and the
// series are whole at the end; one that cannot be halved enough fails.
func TestACutChunkIsAskedInHalves(t *testing.T) {
	h := &halving{limit: 20 * time.Hour}
	from := zero.Add(-72 * time.Hour)
	ss, err := rangeSeries(context.Background(), h, "x", from, zero, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if want := int(72*time.Hour/(30*time.Second)) + 1; len(ss) != 1 || len(ss[0].Points) != want || h.points != want {
		t.Fatalf("%d series, points %d, want %d", len(ss), h.points, want)
	}
	for i, p := range ss[0].Points[1:] {
		if p.T.Sub(ss[0].Points[i].T) != 30*time.Second {
			t.Fatalf("a gap or a repeat at %s", p.T)
		}
	}
	never := &halving{limit: 0}
	if _, err := rangeSeries(context.Background(), never, "x", from, zero, 30*time.Second); err == nil || !strings.Contains(err.Error(), "too many series") {
		t.Fatalf("never whole: %v", err)
	}
}
