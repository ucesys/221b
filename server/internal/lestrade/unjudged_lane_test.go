package lestrade

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
)

// cutting is a store whose range answers leave out a workload's pods and
// say that they were cut, while on; past least, a shorter range is whole.
type cutting struct {
	firetest.Querier
	on    *bool
	pods  string
	least time.Duration
	// query is the one question cut; every one for "".
	query string
}

func (c cutting) QueryRange(ctx context.Context, q string, r metrics.Range) (metrics.Result, error) {
	res, err := c.Querier.QueryRange(ctx, q, r)
	if err != nil || !*c.on || c.query != "" && q != c.query || r.End.Sub(r.Start) <= c.least {
		return res, err
	}
	kept := res.Series[:0:0]
	for _, s := range res.Series {
		if !strings.HasPrefix(s.Labels["pod"], c.pods) {
			kept = append(kept, s)
		}
	}
	res.Series, res.Cut = kept, []string{"only the first 1000 series are kept: the answer was cut to the cap"}
	return res, nil
}

func cutM3(t *testing.T, at time.Time, on *bool) *m3 {
	return newM3(t, at, map[string]time.Time{"leak-after-rollout": t0}, func(o *Options) {
		ask := o.Querier
		o.Querier = func(ctx context.Context, c string) (firetest.Querier, time.Duration, error) {
			q, s, err := ask(ctx, c)
			return cutting{Querier: q, on: on, pods: "query-engine", query: "sum by (namespace, pod) (container_memory_working_set_bytes)"}, s, err
		}
	})
}

// A look that could not judge an anomaly's object does not end it as
// returned: a change under way holds the judgement, and for a while after
// it there is too little to judge by.
func TestAChangeEndsNoAnomaly(t *testing.T) {
	at := t0.Add(time.Hour)
	var changes []profiles.ObjectSpan
	m := newM3(t, at, map[string]time.Time{"leak-after-rollout": t0}, func(o *Options) {
		o.Changes = func(context.Context, firetest.Querier, string, time.Time, time.Time) ([]profiles.ObjectSpan, error) {
			return changes, nil
		}
	})
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	m.tests.set(stats.FindingTrendToLimit, func(in stats.Input) *stats.Finding {
		if in.Object.Name != "query-engine" {
			return nil
		}
		f := trendIn(6*time.Hour, in.Now)
		return &f
	})
	m.steadyAt(at)
	m.slowAt(at)
	m.tests.set(stats.FindingLevelShift, nil)
	m.tests.set(stats.FindingTrendToLimit, nil)
	both := func(what string, ended bool) {
		t.Helper()
		for _, k := range []string{AlertKindAnomaly, AlertKindTrend} {
			if a := m.anomalies(k); len(a) != 1 || (a[0].Ended != nil) != ended || ended && a[0].EndedReason != AnomalyReturned {
				t.Fatalf("%s: %s %+v", what, k, a)
			}
		}
	}
	m.planned.underway[objectText(leakEngine)] = planned.Change{Kind: planned.KindRollout, Words: "the rollout of query-engine", On: leakEngine, Began: at}
	for d := 30 * time.Minute; d <= 90*time.Minute; d += 30 * time.Minute {
		m.steadyAt(at.Add(d))
		m.slowAt(at.Add(d))
		both("a rollout under way", false)
	}
	delete(m.planned.underway, objectText(leakEngine))
	over := at.Add(90 * time.Minute)
	changes = []profiles.ObjectSpan{{Object: leakEngine, Span: stats.Span{From: at, To: over, Reason: stats.SpanChange, Ref: "the rollout"}}}
	m.steadyAt(over.Add(planned.Settle + 10*time.Minute))
	m.slowAt(over.Add(planned.Settle + 10*time.Minute))
	both("just after it", false)
	m.steadyAt(over.Add(planned.Settle + regrow))
	m.slowAt(over.Add(planned.Settle + regrow))
	both("judged again, and not found", true)
}

// Nor does a look whose answer was cut before the object; one whose
// answer is whole again does. A signature's metric is asked as it is
// written, so its answer is not asked again in parts.
func TestACutAnswerEndsNoAnomaly(t *testing.T) {
	at, cut := t0.Add(time.Hour), false
	m := cutM3(t, at, &cut)
	const metric = "container_memory_working_set_bytes"
	if err := m.profiles.Upsert(context.Background(), []stats.Profile{{Object: leakEngine, WatchedFor: stats.WatchedSignature, Metric: metric, Query: metric,
		Kind: stats.ProfileOscillating, HistoryStart: t0.Add(-48 * time.Hour), HistoryEnd: t0, ProfiledAt: t0}}); err != nil {
		t.Fatal(err)
	}
	m.store.Watch(signatures.Signature{ID: "sig", Check: "engine.memory", State: signatures.StateLive},
		signatures.Version{ID: "ver", Detector: firetest.DetectorInvariantBreak, Metric: metric, Severity: "warning", Hold: 30 * time.Minute})
	m.tests.set(stats.FindingLevelShift, on("query-engine", MetricCheck(stats.FindingLevelShift), shift))
	m.steadyAt(at)
	if a := m.anomalies(AlertKindAnomaly); len(a) != 1 {
		t.Fatalf("raised: %+v", a)
	}
	m.tests.set(stats.FindingLevelShift, nil)
	cut = true
	m.steadyAt(at.Add(10 * time.Minute))
	m.steadyAt(at.Add(20 * time.Minute))
	if a := m.anomalies(AlertKindAnomaly); a[0].Ended != nil {
		t.Fatalf("ended by a look that did not read it: %+v", a)
	}
	cut = false
	m.steadyAt(at.Add(30 * time.Minute))
	if a := m.anomalies(AlertKindAnomaly); a[0].Ended == nil || a[0].EndedReason != AnomalyReturned {
		t.Fatalf("not ended once judged: %+v", a[0])
	}
	// Not for ever: one no look can judge ends a day after it was last
	// found, with no data.
	l := &laneLook{now: at.Add(unjudgedFor), unread: map[string]bool{readKey("c", metric): true}, fresh: true, w: m.w, c: Cluster{ID: "c1"}}
	old, _, err := m.store.RaiseAnomaly(context.Background(), Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "c", Object: leakEngine, Began: at, Seen: at, Finding: stats.Finding{Metric: metric}})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []time.Duration{unjudgedFor - time.Minute, unjudgedFor} {
		l.now = at.Add(d)
		m.w.anomalies(context.Background(), l, nil, map[string]bool{"c": true})
		a, _, _ := m.store.Anomaly(context.Background(), old.ID)
		if ended := d >= unjudgedFor; (a.Ended != nil) != ended || ended && a.EndedReason != AnomalyNoData {
			t.Fatalf("after %s: %+v", d, a)
		}
	}
}

// A signature that is a profile test takes the kinds its form takes: a
// pod is judged with its workload, a ReplicaSet with its Deployment; on a
// kind with no profile, or one the metric has nothing of, it says so.
func TestAProfileTestTakesItsKinds(t *testing.T) {
	at := t0.Add(time.Hour)
	for kind, fires := range map[string]bool{"": true, "Deployment": true, "Pod": true, "ReplicaSet": true, "StatefulSet": false, "Job": false, "CronJob": false, "PersistentVolumeClaim": false} {
		m := newM3(t, at, map[string]time.Time{"leak-after-rollout": t0}, nil)
		m.tests.set(stats.FindingRisingFloor, on("query-engine", "engine.memory-leak", stats.Finding{Detail: "floor rising", Value: 4e9}))
		wt := signatures.Watched{Signature: signatures.Signature{ID: "sig", Check: "engine.memory-leak", State: signatures.StateLive},
			Version: signatures.Version{ID: "ver", Detector: firetest.DetectorRisingFloor, Metric: `container_memory_working_set_bytes{pod=~"query-engine.*"}`, AppliesKind: kind}}
		q, scrape, _ := m.w.o.Querier(context.Background(), "c1")
		v, err := m.w.profileSignature(context.Background(), Cluster{ID: "c1"}, q, scrape, wt, at, func(context.Context) ([]stats.Profile, error) { return nil, nil })
		if err != nil {
			t.Fatal(err)
		}
		if fires != (v.State == firetest.VerdictFired) || !fires && (v.NoData != firetest.NoObject || !strings.Contains(v.Reason, kind)) {
			t.Errorf("%q: %+v", kind, v)
		}
		spec := firetest.Spec{Check: "engine.memory-leak", Detector: firetest.DetectorRisingFloor, Metric: "container_memory_working_set_bytes", AppliesKind: kind}
		hits, err := ReplayProfileTests(m.tests.tests(), stats.Classify)(context.Background(), q, spec, t0, at, SteadyEvery, 30*time.Second)
		if (len(hits) > 0) != fires || (err != nil) != neverProfiled(kind) {
			t.Errorf("%q replayed: %d hits, %v", kind, len(hits), err)
		}
	}
}

// A backtest whose answer is cut asks for less at a time: no pod is left
// out of it, and one that cannot be read whole fails.
func TestAReplayReadsACutAnswerWhole(t *testing.T) {
	at := t0.Add(4 * time.Hour)
	yes := true
	q := cutting{Querier: simQuerier(t, &simClock{t: at}, map[string]time.Time{"leak-after-rollout": t0}), on: &yes, pods: "query-engine", least: 3 * time.Hour}
	ft := &fakeTests{}
	ft.set(stats.FindingLevelShift, func(in stats.Input) *stats.Finding { return &stats.Finding{Value: 1} })
	spec := firetest.Spec{Check: "engine.shift", Detector: firetest.DetectorLevelShift, Metric: "container_memory_working_set_bytes", AppliesKind: "Deployment"}
	hits, err := ReplayProfileTests(ft.tests(), nil)(context.Background(), q, spec, t0, at, SteadyEvery, 30*time.Second)
	if err != nil || len(hits) != 49 {
		t.Fatalf("%d hits, want one a step for query-engine: %v", len(hits), err)
	}
	q.least = 0
	if _, err := ReplayProfileTests(ft.tests(), nil)(context.Background(), q, spec, t0, at, SteadyEvery, 30*time.Second); err == nil {
		t.Fatal("a backtest that left pods out says nothing")
	}
}

// constantMinio is a watched constant series of minio's.
func constantMinio(t *testing.T, m *m3) {
	t.Helper()
	v := 0.0
	minio := firetest.Object{Cluster: "c1", Kind: "StatefulSet", Namespace: "storage", Name: "minio"}
	if err := m.profiles.Upsert(context.Background(), []stats.Profile{{Object: minio, WatchedFor: stats.WatchedNamespace, Metric: "minio_heal_objects_errors_total",
		Query: `minio_heal_objects_errors_total{namespace="storage",pod=~"minio-[0-9]+"}`, Kind: stats.ProfileConstant, Constant: &v,
		HistoryStart: t0.Add(-48 * time.Hour), HistoryEnd: t0.Add(-time.Hour), ProfiledAt: t0.Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
}

// A signature covers a metric where it applies, and nowhere else: its
// constant series elsewhere are still watched.
func TestASignatureCoversAConstantWhereItApplies(t *testing.T) {
	const metric = "minio_heal_objects_errors_total"
	for name, c := range map[string]struct {
		v       signatures.Version
		covered bool
	}{
		"everywhere":                    {signatures.Version{Metric: metric}, true},
		"its namespace":                 {signatures.Version{Metric: metric, AppliesNamespace: "storage"}, true},
		"its namespace, in the metric":  {signatures.Version{Metric: metric + `{namespace=~"stor.*"}`}, true},
		"its pods":                      {signatures.Version{Metric: metric, AppliesKind: "Pod"}, true},
		"another namespace":             {signatures.Version{Metric: metric, AppliesNamespace: "web"}, false},
		"another namespace, its metric": {signatures.Version{Metric: metric + `{namespace="web"}`}, false},
		"another kind":                  {signatures.Version{Metric: metric, AppliesKind: "Deployment"}, false},
		"another metric":                {signatures.Version{Metric: "minio_other_total"}, false},
	} {
		m := newM3(t, t0.Add(time.Minute), map[string]time.Time{"constant-break": t0}, nil)
		constantMinio(t, m)
		c.v.Detector, c.v.Severity, c.v.Hold = firetest.DetectorInvariantBreak, "warning", 30*time.Minute
		m.store.Watch(signatures.Signature{ID: "sig-minio", Check: "storage.heal-errors", State: signatures.StateLive}, c.v)
		m.w.Look(context.Background())
		if a := m.anomalies(AlertKindAnomaly); (len(a) == 0) != c.covered {
			t.Errorf("%s: covered %v, want %v", name, len(a) == 0, c.covered)
		}
	}
}

// An open break ends though no constant series is left to watch.
func TestABreakEndsWithNoConstantLeft(t *testing.T) {
	m := newM3(t, t0.Add(time.Minute), map[string]time.Time{"constant-break": t0}, nil)
	constantMinio(t, m)
	m.w.Look(context.Background())
	if a := m.anomalies(AlertKindAnomaly); len(a) != 1 || a[0].Ended != nil {
		t.Fatalf("the break: %+v", a)
	}
	m.w.o.Profiles = profiles.NewMemory()
	m.clock.set(t0.Add(10 * time.Minute))
	m.w.Look(context.Background())
	if a := m.anomalies(AlertKindAnomaly)[0]; a.Ended != nil {
		t.Fatal("ended before its hold")
	}
	m.clock.set(t0.Add(2*time.Minute + breakHold))
	m.w.Look(context.Background())
	if a := m.anomalies(AlertKindAnomaly)[0]; a.Ended == nil || a.EndedReason != AnomalyReturned {
		t.Fatalf("still open: %+v", a)
	}
}
