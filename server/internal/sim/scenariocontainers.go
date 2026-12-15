package sim

import (
	"context"
	"sort"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/tsdb/chunkenc"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// sampled is a series of a scenario's pod as the store holds it over the
// last day: its labels, its newest sample and when it last rose.
type sampled struct {
	lbl    labels.Labels
	last   float64
	lastAt time.Time
	rose   time.Time
}

// containerMetrics are the series that name a pod's containers: what
// kube-state-metrics says of them, and the kubelet's cAdvisor series,
// whose image label is the container's image.
var containerMetrics = []string{"kube_pod_container_info", "kube_pod_container_resource_requests", "kube_pod_container_resource_limits",
	"kube_pod_container_status_restarts_total", "kube_pod_container_status_last_terminated_reason", "container_memory_working_set_bytes"}

// scenarioContainers gives a scenario's pod what the scenario's series say
// of it now: its containers by name and image, their requests and limits,
// how often each restarted and why it last ended, so that the cluster and
// the store agree on it. The pods newPod makes run one container "main"
// with an image and limits of their own, which made the cluster contradict
// the store: in the M3 grading of MX-15, Sherlock read leak-day's
// executors with a 1 GiB limit and no restart in the cluster, and 8 GiB
// and two OOM kills in the store, and doubted the store. A pod the series
// name no container of keeps what newPod gave it.
func scenarioContainers(p *promsim.Prometheus, pod *corev1.Pod, now time.Time) {
	q, err := p.Querier(now.Add(-24*time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil {
		return
	}
	defer q.Close()
	byContainer := map[string][]sampled{}
	var names []string
	for _, metric := range containerMetrics {
		ss := q.Select(context.Background(), false, nil, labels.MustNewMatcher(labels.MatchEqual, labels.MetricName, metric),
			labels.MustNewMatcher(labels.MatchEqual, "namespace", pod.Namespace), labels.MustNewMatcher(labels.MatchEqual, "pod", pod.Name))
		for ss.Next() {
			s := ss.At()
			c := s.Labels().Get("container")
			if c == "" || c == "POD" {
				continue
			}
			v := sampled{lbl: s.Labels()}
			seen := false
			it := s.Iterator(nil)
			for it.Next() == chunkenc.ValFloat {
				t, x := it.At()
				if seen && x > v.last {
					v.rose = time.UnixMilli(t).UTC()
				}
				v.last, v.lastAt, seen = x, time.UnixMilli(t).UTC(), true
			}
			// A series that ended before now says nothing of the pod now.
			if !seen || now.Sub(v.lastAt) > 5*time.Minute {
				continue
			}
			if byContainer[c] == nil {
				names = append(names, c)
			}
			byContainer[c] = append(byContainer[c], v)
		}
	}
	if len(names) == 0 || len(pod.Spec.Containers) == 0 {
		return
	}
	sort.Strings(names)
	base := pod.Spec.Containers[0]
	var started metav1.Time
	if len(pod.Status.ContainerStatuses) > 0 && pod.Status.ContainerStatuses[0].State.Running != nil {
		started = pod.Status.ContainerStatuses[0].State.Running.StartedAt
	} else if pod.Status.StartTime != nil {
		started = *pod.Status.StartTime
	}
	var specs []corev1.Container
	var statuses []corev1.ContainerStatus
	for _, name := range names {
		c := corev1.Container{Name: name, Image: base.Image, Resources: *base.Resources.DeepCopy()}
		st := corev1.ContainerStatus{Name: name, Ready: true, Started: ptrBool(true), State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: started}}}
		image := ""
		for _, s := range byContainer[name] {
			switch s.lbl.Get(labels.MetricName) {
			case "kube_pod_container_info":
				image = s.lbl.Get("image")
			case "container_memory_working_set_bytes":
				if image == "" {
					image = s.lbl.Get("image")
				}
			case "kube_pod_container_resource_requests":
				setResource(c.Resources.Requests, s.lbl.Get("resource"), s.last)
			case "kube_pod_container_resource_limits":
				if c.Resources.Limits == nil {
					c.Resources.Limits = corev1.ResourceList{}
				}
				setResource(c.Resources.Limits, s.lbl.Get("resource"), s.last)
			case "kube_pod_container_status_restarts_total":
				st.RestartCount = int32(s.last)
				if !s.rose.IsZero() {
					st.State.Running.StartedAt = metav1.NewTime(s.rose)
				}
			}
		}
		if image != "" {
			c.Image = image
		}
		st.Image = c.Image
		for _, s := range byContainer[name] {
			if s.lbl.Get(labels.MetricName) == "kube_pod_container_status_last_terminated_reason" && s.last == 1 && st.RestartCount > 0 {
				st.LastTerminationState.Terminated = &corev1.ContainerStateTerminated{Reason: s.lbl.Get("reason"), ExitCode: exitCodeOf(s.lbl.Get("reason")),
					FinishedAt: st.State.Running.StartedAt}
			}
		}
		specs = append(specs, c)
		statuses = append(statuses, st)
	}
	pod.Spec.Containers = specs
	if len(pod.Status.ContainerStatuses) > 0 {
		pod.Status.ContainerStatuses = statuses
	}
}

// setResource sets a request or a limit as kube-state-metrics gives it:
// memory in bytes, cpu in cores.
func setResource(list corev1.ResourceList, name string, v float64) {
	if list == nil {
		return
	}
	switch name {
	case "memory":
		list[corev1.ResourceMemory] = *resource.NewQuantity(int64(v), resource.BinarySI)
	case "cpu":
		list[corev1.ResourceCPU] = *resource.NewMilliQuantity(int64(v*1000), resource.DecimalSI)
	}
}

// exitCodeOf is the exit code a container's last end gives, by its reason.
func exitCodeOf(reason string) int32 {
	switch reason {
	case "OOMKilled":
		return 137
	case "Completed":
		return 0
	}
	return 1
}
