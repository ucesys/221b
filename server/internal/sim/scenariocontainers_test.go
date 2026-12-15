package sim

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// A scenario's pods are as its series say (leak-day, running at the
// start): the executor container with its image and its 8 GiB limit, and
// engine-executor-2 and -4 restarted once, OOMKilled; the others never
// restarted. Before, every pod ran a container "main" with a limit and an
// image of the simulator's own, which contradicted the store.
func TestAScenariosPodsAreAsItsSeriesSay(t *testing.T) {
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
	p, err := promsim.New(promsim.Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start("leak-day", now); err != nil {
		t.Fatal(err)
	}
	s, _ := newServer(t, Options{Nodes: 4, Pods: 20, Prometheus: p, Now: func() time.Time { return now }})
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, restarted := range []bool{false, false, true, false, true, false} {
		name := "engine-executor-" + string(rune('0'+i))
		pod := s.pods["analytics/"+name]
		if pod == nil {
			t.Fatalf("no pod %s", name)
		}
		if len(pod.Spec.Containers) != 1 || pod.Spec.Containers[0].Name != "executor" || pod.Spec.Containers[0].Image != "registry.example.com/engine-executor:4.1.0" {
			t.Fatalf("%s's containers: %+v", name, pod.Spec.Containers)
		}
		if lim := pod.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory]; lim.Value() != 8<<30 {
			t.Errorf("%s's memory limit: %s", name, lim.String())
		}
		if len(pod.Status.ContainerStatuses) != 1 || pod.Status.ContainerStatuses[0].Name != "executor" {
			t.Fatalf("%s's statuses: %+v", name, pod.Status.ContainerStatuses)
		}
		st := pod.Status.ContainerStatuses[0]
		if !restarted {
			if st.RestartCount != 0 || st.LastTerminationState.Terminated != nil {
				t.Errorf("%s restarted: %+v", name, st)
			}
			continue
		}
		if st.RestartCount != 1 || st.LastTerminationState.Terminated == nil || st.LastTerminationState.Terminated.Reason != "OOMKilled" || st.LastTerminationState.Terminated.ExitCode != 137 {
			t.Errorf("%s's restart: %+v", name, st)
		}
		if at := st.State.Running.StartedAt.Time; at.Before(now.Add(-2*time.Hour)) || at.After(now.Add(-50*time.Minute)) {
			t.Errorf("%s started again at %s", name, at)
		}
	}
}

// A scenario's pods are placed on the cluster's Ready workers only, as a
// scheduler places them: on a node the simulator plants as down, a pod's
// series kept arriving from a node that reports nothing (the M3 grading
// of MX-15, with the evaluation's planted problems).
func TestAScenariosPodsRunOnReadyWorkers(t *testing.T) {
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
	p, err := promsim.New(promsim.Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	// The evaluation's scenarios and cluster (hack/sherlock-eval.sh).
	for _, sc := range []string{"fabric-drop", "switch-failure", "leak-day"} {
		if err := p.Start(sc, now); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := newServer(t, Options{Nodes: 10, Pods: 200, Problems: true, Planted: true, Prometheus: p, Now: func() time.Time { return now }})
	s.mu.Lock()
	defer s.mu.Unlock()
	down := 0
	for _, n := range s.nodes {
		if !isReady(n) {
			down++
		}
	}
	if down == 0 {
		t.Fatal("no node is planted down: the test proves nothing")
	}
	for i := 0; i < 6; i++ {
		pod := s.pods["analytics/engine-executor-"+string(rune('0'+i))]
		if pod == nil {
			t.Fatalf("no engine-executor-%d", i)
		}
		if !isReady(s.nodes[pod.Spec.NodeName]) {
			t.Errorf("engine-executor-%d runs on %s, which is not Ready", i, pod.Spec.NodeName)
		}
	}
}
