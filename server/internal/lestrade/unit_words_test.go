package lestrade

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// A level shift in a workload's vCPU is told in vCPU, the catalogue's unit,
// and not in milliseconds read off the counter's _seconds_total (the
// browser tests showed "moved from 302 ms to 269 ms" for a scheduler).
func TestAWorkloadsVCPUIsToldInVCPU(t *testing.T) {
	at := t0.Add(3 * time.Hour)
	shift := at.Add(-2 * time.Hour)
	m := newM3(t, at, nil, func(o *Options) {
		o.ObservationCases, o.Evidence, o.Verdicts, o.Notifier = nil, nil, nil, nil
		o.Tests, o.Classify, o.Cycle = stats.Tests, stats.Classify, stats.Cycle
		p, q := simStore(t, o.Now, nil)
		from := at.Add(-30 * time.Hour)
		rate := func(t time.Time) float64 {
			if t.Before(shift) {
				return 0.30
			}
			return 0.15
		}
		p.AddGenerated("cpu", []promsim.Generated{{Labels: map[string]string{"__name__": "container_cpu_usage_seconds_total", "namespace": "web",
			"pod": "scheduler-0", "container": "scheduler", "job": "kubelet"}, From: from, Step: 30 * time.Second,
			Value: func(t time.Time) (float64, bool) {
				// The counter is the integral of its rate, with a little wobble.
				s := t.Sub(from).Seconds()
				if t.Before(shift) {
					return 0.30*s + 0.3*math.Sin(s/400), true
				}
				return 0.30*shift.Sub(from).Seconds() + rate(t)*t.Sub(shift).Seconds() + 0.3*math.Sin(s/400), true
			}},
			{Labels: map[string]string{"__name__": "kube_pod_info", "namespace": "web", "pod": "scheduler-0", "created_by_kind": "StatefulSet",
				"created_by_name": "scheduler", "node": "worker-001", "job": "kube-state-metrics"}, From: from, Step: 30 * time.Second,
				Value: func(time.Time) (float64, bool) { return 1, true }},
		}, nil)
		o.Querier = func(context.Context, string) (firetest.Querier, time.Duration, error) {
			return q, 30 * time.Second, nil
		}
	})
	// The nightly pass ran before the shift: one run after it would hold
	// the new level in the profile's usual range, where no shift is raised.
	m.clock.set(shift.Add(-5 * time.Minute))
	m.w.RunPass(context.Background(), Cluster{ID: "c1"})
	m.steadyAt(at)
	var seen bool
	for _, a := range m.anomalies(AlertKindAnomaly) {
		if a.Check != "workload.cpu" {
			continue
		}
		seen = true
		if !strings.Contains(a.Finding.Detail, "vCPU") || strings.Contains(a.Finding.Detail, " ms") {
			t.Errorf("the shift in words: %q", a.Finding.Detail)
		}
	}
	if !seen {
		t.Fatalf("no shift found on the vCPU: %+v", m.anomalies(AlertKindAnomaly))
	}
}
