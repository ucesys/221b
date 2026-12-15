package lestrade

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
)

// The design's day of a leak (part D's leak-day, ending at the zero):
// release engine goes to revision 41 at -8h50m, changing no generation,
// and every executor's floor rises 0.6 GiB an hour from -8h48m. Read over
// the whole day, the 16 flat hours before it leave the slope's range
// reaching 0 and no trend is raised; with the revision as the change the
// wiring now gives (Helm revisions as well as rollouts), the lane reads
// the data after it and raises the trend at its second slow look.
func TestLeakDaysTrendIsRaisedAfterItsHelmRevision(t *testing.T) {
	executors := firetest.Object{Cluster: "c1", Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}
	for _, withChange := range []bool{false, true} {
		m := newM3(t, t0, map[string]time.Time{"leak-day": t0}, func(o *Options) {
			o.ObservationCases, o.Evidence, o.Verdicts, o.Notifier = nil, nil, nil, nil
			o.Tests, o.Classify, o.Cycle = stats.Tests, stats.Classify, stats.Cycle
			if withChange {
				at := t0.Add(-(8*time.Hour + 50*time.Minute))
				o.Changes = func(context.Context, firetest.Querier, string, time.Time, time.Time) ([]profiles.ObjectSpan, error) {
					return []profiles.ObjectSpan{{Object: firetest.Object{Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"},
						Span: stats.Span{From: at, To: at.Add(planned.Settle), Reason: stats.SpanChange, Ref: "Helm release engine revision 41"}}}, nil
				}
			}
		})
		m.w.RunPass(context.Background(), Cluster{ID: "c1"})
		m.slowAt(t0.Add(10 * time.Second))
		m.slowAt(t0.Add(40 * time.Second))
		list := m.anomalies(AlertKindTrend)
		if !withChange {
			if len(list) != 0 {
				t.Fatalf("with no change, a trend over the whole day: %+v", list)
			}
			continue
		}
		if len(list) != 1 || !sameObject(list[0].Object, executors) || list[0].Check != "workload.memory-floor" {
			t.Fatalf("leak-day's trends: %+v", list)
		}
		if s := list[0].Finding.Slope.PerHour / (1 << 30); s < 0.5 || s > 0.7 {
			t.Fatalf("the slope: %.2f GiB an hour", s)
		}
		t.Logf("%s (%s)", list[0].Sentence, list[0].Finding.Basis)
	}
}
