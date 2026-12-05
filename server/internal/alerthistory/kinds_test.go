package alerthistory

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Observability › Alerts and its As of keep to Kubernetes' own alerts
// (Phase 14 M2): a firing of a signature is a row of the history of its
// own kind, early-warning, listed under Anomalies only, never as an alert
// active at a moment.
func TestTheAlertsOfAMomentKeepToKubernetesKinds(t *testing.T) {
	for name, mk := range repos() {
		t.Run(name, func(t *testing.T) {
			r := mk(t)
			ctx := context.Background()
			err := r.Look(ctx, "c1", t0, func([]Alert) Changes {
				return Changes{Begin: []Alert{
					{Kind: "pod", ObjectKind: "Pod", Namespace: "analytics", Name: "executor-3", Severity: "failed", Reason: "CrashLoopBackOff"},
					{Kind: "early-warning", ObjectKind: "Pod", Namespace: "analytics", Name: "executor-3", Severity: "error", Reason: "engine.fabric-drop"},
				}}
			})
			if err != nil {
				t.Fatal(err)
			}
			list, err := r.Active(ctx, nil, t0.Add(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			if len(list) != 1 || list[0].Kind != "pod" {
				t.Fatalf("active then: %+v", list)
			}
			list, err = r.Active(ctx, []string{"c1"}, t0.Add(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			if len(list) != 1 || list[0].Kind != "pod" {
				t.Fatalf("active then on c1: %+v", list)
			}
		})
	}
}

// Between lists a cluster's alerts that began in a span, (from, to], of
// Kubernetes' own kinds, the oldest first: the outcomes of the past that
// part B's Finder looks for, never an early warning's row.
func TestTheAlertsBeganBetweenTwoMoments(t *testing.T) {
	for name, mk := range repos() {
		t.Run(name, func(t *testing.T) {
			r := mk(t)
			ctx := context.Background()
			look := func(cluster string, at time.Time, alerts ...Alert) {
				t.Helper()
				if err := r.Look(ctx, cluster, at, func([]Alert) Changes { return Changes{Begin: alerts} }); err != nil {
					t.Fatal(err)
				}
			}
			look("c1", t0, Alert{Kind: "pod", ObjectKind: "Pod", Namespace: "analytics", Name: "executor-1", Severity: "failed", Reason: "OOMKilled"})
			look("c1", t0.Add(5*time.Minute),
				Alert{Kind: "pod", ObjectKind: "Pod", Namespace: "analytics", Name: "executor-3", Severity: "failed", Reason: "CrashLoopBackOff"},
				Alert{Kind: "early-warning", ObjectKind: "Pod", Namespace: "analytics", Name: "executor-3", Severity: "error", Reason: "engine.fabric-drop"})
			look("c1", t0.Add(10*time.Minute), Alert{Kind: "node", ObjectKind: "Node", Name: "w-07", Severity: "error", Reason: "Not ready"})
			look("c2", t0.Add(5*time.Minute), Alert{Kind: "pod", ObjectKind: "Pod", Namespace: "analytics", Name: "executor-9", Severity: "failed", Reason: "Error"})
			list, err := r.Between(ctx, "c1", t0, t0.Add(10*time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, a := range list {
				got = append(got, a.Kind+":"+a.Name)
			}
			if fmt.Sprint(got) != "[pod:executor-3 node:w-07]" {
				t.Fatalf("between: %v", got)
			}
			if list, _ := r.Between(ctx, "c1", t0.Add(-time.Minute), t0); len(list) != 1 || list[0].Name != "executor-1" {
				t.Fatalf("from the minute before: %+v", list)
			}
			if list, err := r.Between(ctx, "c3", t0.Add(-time.Hour), t0.Add(time.Hour)); err != nil || list == nil || len(list) != 0 {
				t.Fatalf("a cluster with none: %v %v", list, err)
			}
		})
	}
}
