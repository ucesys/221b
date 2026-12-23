package lestrade

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- An object whose series stopped (MX-55; the owner, December 18, 2026) ---
//
// A Deployment scaled to zero sends no samples, but the lanes' windows (6
// hours, a day) still held its old ones: Lestrade went on finding its
// rising floor in them, raised the anomaly hours after the pods were gone,
// opened a case on it, and ended it as back within its profile only when
// the points left the window. A series with no point in the last
// StaleAfter is now judged on nothing, and an anomaly on it ends as
// no-data, unless nothing at all was current, when the store is behind.

// stopsScript is query-engine's memory in analytics, which stops after a
// number of minutes from the first sample, and the gateway's in ingest,
// which goes on; one sample a minute from three hours before the zero.
func stopsScript(engineMinutes, gatewayMinutes int) string {
	pod := func(ns, name string) string {
		return fmt.Sprintf(`namespace=%q, pod=%q, container="main", job="kubelet", node="w-02"`, ns, name)
	}
	info := func(ns, name, rs string) string {
		return fmt.Sprintf(`kube_pod_info{namespace=%q, pod=%q, node="w-02", created_by_kind="ReplicaSet", created_by_name=%q, job="kube-state-metrics"}`, ns, name, rs)
	}
	return fmt.Sprintf(`# An object whose series stop, and one whose series go on.
history 3h
meta container_memory_working_set_bytes gauge Current working set of the container in bytes.
load 1m
  container_memory_working_set_bytes{%s} 2147483648x%d stale
  container_memory_working_set_bytes{%s} 1073741824x%d
  %s 1x%d stale
  %s 1x%d
`, pod("analytics", "query-engine-7c8b5-m9q4z"), engineMinutes, pod("ingest", "gateway-5f7d8-qw3rt"), gatewayMinutes,
		info("analytics", "query-engine-7c8b5-m9q4z", "query-engine-7c8b5"), engineMinutes, info("ingest", "gateway-5f7d8-qw3rt", "gateway-5f7d8"), gatewayMinutes)
}

// withScript has the watch read a store that holds the script, from the
// zero t0.
func withScript(t *testing.T, script string) func(*Options) {
	return func(o *Options) {
		p, err := promsim.New(promsim.Options{Now: o.Now})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Load("stops", script, t0); err != nil {
			t.Fatal(err)
		}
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
		q := firetest.Bind(metrics.NewClient(tr, metrics.Limits{}, nil, nil, o.Now), sc)
		o.Querier = func(_ context.Context, _ string) (firetest.Querier, time.Duration, error) { return q, time.Minute, nil }
	}
}

// engineAnomalies are the anomalies (or trends) on query-engine.
func (m *m3) engineAnomalies(kind string) []Anomaly {
	var out []Anomaly
	for _, a := range m.anomalies(kind) {
		if a.Object.Name == "query-engine" {
			out = append(out, a)
		}
	}
	return out
}

func TestAnAnomalyIsNotRaisedOnASeriesThatStoppedMX55(t *testing.T) {
	// query-engine's last sample is 20 minutes after the zero; the look is
	// 40 minutes after that, the gateway's samples going on.
	at := t0.Add(time.Hour)
	m := newM3(t, at, nil, withScript(t, stopsScript(200, 300)))
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	m.steadyAt(at)
	if list := m.engineAnomalies(AlertKindAnomaly); len(list) != 0 {
		t.Fatalf("an anomaly was raised on a series that stopped 40 minutes before the look: %+v", list)
	}
	if in := m.tests.inputs("workload.memory-floor"); len(in) == 0 {
		t.Fatal("the gateway, whose series go on, was not judged")
	} else {
		for _, x := range in {
			if x.Object.Name == "query-engine" {
				t.Fatalf("query-engine was judged on its old points: %+v", x.Object)
			}
		}
	}
}

func TestAnAnomalyWhoseSeriesStopsEndsWithNoDataMX55(t *testing.T) {
	// query-engine sends until an hour after the zero, the gateway on.
	m := newM3(t, t0.Add(55*time.Minute), nil, withScript(t, stopsScript(240, 400)))
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	m.steadyAt(t0.Add(55 * time.Minute))
	m.steadyAt(t0.Add(time.Hour))
	list := m.engineAnomalies(AlertKindAnomaly)
	if len(list) != 1 || list[0].Ended != nil {
		t.Fatalf("the anomaly, while its series are current: %+v", list)
	}
	// Ten minutes after its last sample it is still current; at twenty, stopped.
	m.steadyAt(t0.Add(70 * time.Minute))
	if a := m.engineAnomalies(AlertKindAnomaly)[0]; a.Ended != nil {
		t.Fatalf("ended within %v of its last sample: %+v", StaleAfter, a)
	}
	m.steadyAt(t0.Add(80 * time.Minute))
	m.steadyAt(t0.Add(85 * time.Minute))
	a := m.engineAnomalies(AlertKindAnomaly)[0]
	if a.Ended == nil || a.EndedReason != AnomalyNoData {
		t.Fatalf("not ended as no-data once its series stopped: ended %v, reason %q", a.Ended, a.EndedReason)
	}
}

func TestNothingEndsInALookWithNoSeriesCurrentMX55(t *testing.T) {
	// Both stop an hour after the zero: the store is behind, which says
	// nothing of the objects, so the anomaly holds, whatever the tests say.
	m := newM3(t, t0.Add(55*time.Minute), nil, withScript(t, stopsScript(240, 240)))
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	m.steadyAt(t0.Add(55 * time.Minute))
	m.tests.set(stats.FindingLevelShift, nil)
	m.steadyAt(t0.Add(80 * time.Minute))
	m.steadyAt(t0.Add(85 * time.Minute))
	if a := m.engineAnomalies(AlertKindAnomaly); len(a) != 1 || a[0].Ended != nil {
		t.Fatalf("an anomaly ended in looks where no series was current: %+v", a)
	}
}

func TestATrendWhoseSeriesStopsEndsWithNoDataMX55(t *testing.T) {
	m := newM3(t, t0.Add(50*time.Minute), nil, withScript(t, stopsScript(240, 400)))
	m.tests.set(stats.FindingTrendToLimit, func(in stats.Input) *stats.Finding {
		if in.Object.Name != "query-engine" {
			return nil
		}
		f := trendIn(6*time.Hour, in.Now)
		return &f
	})
	m.slowAt(t0.Add(50 * time.Minute))
	if list := m.engineAnomalies(AlertKindTrend); len(list) != 1 {
		t.Fatalf("the trend, while its series are current: %+v", list)
	}
	m.slowAt(t0.Add(80 * time.Minute))
	m.slowAt(t0.Add(110 * time.Minute))
	tr := m.engineAnomalies(AlertKindTrend)[0]
	if tr.Ended == nil || tr.EndedReason != AnomalyNoData {
		t.Fatalf("a trend whose series stopped did not end as no-data: ended %v, reason %q", tr.Ended, tr.EndedReason)
	}
}

// Both stores keep an end for no data, and read it back (step 0082).
func TestAnAnomalyEndedForNoDataIsKeptMX55(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			ctx := context.Background()
			got, created, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning",
				Sentence: "engine-executor: memory floor rising.", Object: engine(), Finding: floorFinding(t0), Began: t0, Seen: t0, Looks: 1})
			if err != nil || !created {
				t.Fatalf("raised: %v %v", created, err)
			}
			if ended, err := s.EndAnomaly(ctx, got.ID, t0.Add(time.Hour), AnomalyNoData); err != nil || !ended {
				t.Fatalf("ended for no data: %v %v", ended, err)
			}
			a, ok, err := s.Anomaly(ctx, got.ID)
			if err != nil || !ok || a.Ended == nil || a.EndedReason != AnomalyNoData {
				t.Fatalf("read back: %+v %v %v", a, ok, err)
			}
		})
	}
}
