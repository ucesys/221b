package views

import (
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// ClaimInfo is a volume claim's columns. The pods that use it and the
// space used are in the row's Linked: that is known only while a running
// pod mounts it, so it would say that one does.
type ClaimInfo struct {
	// Capacity is what it has, 0 until it is bound; Requested what it asks
	// for.
	Capacity  int64    `json:"capacity,omitempty"`
	Requested int64    `json:"requested,omitempty"`
	Class     string   `json:"class,omitempty"`
	Modes     []string `json:"modes"`
	Resizing  bool     `json:"resizing,omitempty"`
}

// ClaimUsage is the space used of a claim, without the node that said so.
type ClaimUsage struct {
	Used     int64   `json:"used"`
	Capacity int64   `json:"capacity"`
	Pct      float64 `json:"pct"`
}

// ClaimRelated is the volume of a claim, for someone who may list volumes,
// and the pods that use it with the space used, for someone who may list
// pods.
type ClaimRelated struct {
	Volume *ClaimVolume `json:"volume,omitempty"`
	Usage  *ClaimUsage  `json:"usage,omitempty"`
	Pods   []RelatedPod `json:"pods,omitempty"`
}

// ClaimVolume is what only the volume says.
type ClaimVolume struct {
	Name    string `json:"name"`
	Phase   string `json:"phase"`
	Reclaim string `json:"reclaim"`
}

func claimInfo(c *corev1.PersistentVolumeClaim) *ClaimInfo {
	info := &ClaimInfo{Capacity: quantity(c.Status.Capacity), Requested: quantity(c.Spec.Resources.Requests), Modes: accessModes(c.Spec.AccessModes), Resizing: claimResizing(c)}
	if len(c.Status.AccessModes) > 0 {
		info.Modes = accessModes(c.Status.AccessModes)
	}
	if c.Spec.StorageClassName != nil {
		info.Class = *c.Spec.StorageClassName
	}
	return info
}

// claimSpace is the space used of a claim that these pods use, as the
// Storage page knows it; nil where it is not known. It is only for someone
// who may list the pods.
func claimSpace(src Source, c *corev1.PersistentVolumeClaim, pods []*corev1.Pod) *ClaimUsage {
	stats, _ := src.(volumeStatser)
	u := claimUsage(stats, c, pods)
	if u == nil {
		return nil
	}
	return &ClaimUsage{Used: u.Used, Capacity: u.Capacity, Pct: u.Pct}
}

// line is the one-line Details: "10Gi · longhorn · RWO".
func (i *ClaimInfo) line() string {
	var parts []string
	switch {
	case i.Capacity > 0:
		parts = append(parts, Quantity(i.Capacity))
	case i.Requested > 0:
		parts = append(parts, Quantity(i.Requested)+" requested")
	}
	for _, s := range []string{i.Class, AccessText(i.Modes)} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if i.Resizing {
		parts = append(parts, "resizing")
	}
	return strings.Join(parts, " · ")
}

// claimPods lists the pods of a namespace that use each of its claims:
// those neither finished nor failed, as the Storage page counts them.
func claimPods(src Source, namespace string) map[string][]*corev1.Pod {
	out := map[string][]*corev1.Pod{}
	for _, p := range podsIn(src, namespace) {
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		for _, claim := range ClaimsOf(p) {
			out[claim] = append(out[claim], p)
		}
	}
	return out
}
