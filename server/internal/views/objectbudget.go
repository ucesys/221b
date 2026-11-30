package views

import (
	"fmt"
	"strings"

	policyv1 "k8s.io/api/policy/v1"
)

// BudgetInfo is a PodDisruptionBudget's columns, from its own spec and
// status. The pods it selects now are in the row's Linked.
type BudgetInfo struct {
	// Rule is "min available 2" or "max unavailable 25%".
	Rule    string `json:"rule"`
	Allowed int32  `json:"allowed"`
	// Healthy of Wanted healthy pods, of the Expected ones it counts.
	Healthy  int32 `json:"healthy"`
	Wanted   int32 `json:"wanted"`
	Expected int32 `json:"expected"`
	// Stale says Kubernetes has not worked its latest change out yet.
	Stale bool `json:"stale,omitempty"`
}

// BudgetDetails is what it means now, and its pods for someone who may
// list them.
type BudgetDetails struct {
	Selector string `json:"selector"`
	// Drain is what it means for a drain now.
	Drain string       `json:"drain"`
	Pods  []RelatedPod `json:"pods,omitempty"`
	// Overlap are its pods another budget selects too.
	Overlap []string `json:"overlap,omitempty"`
}

func budgetInfo(b *policyv1.PodDisruptionBudget) (info *BudgetInfo, tone string) {
	info = &BudgetInfo{Allowed: b.Status.DisruptionsAllowed, Healthy: b.Status.CurrentHealthy, Wanted: b.Status.DesiredHealthy, Expected: b.Status.ExpectedPods, Stale: b.Status.ObservedGeneration < b.Generation}
	switch {
	case b.Spec.MinAvailable != nil:
		info.Rule = "min available " + intOrPercent(*b.Spec.MinAvailable)
	case b.Spec.MaxUnavailable != nil:
		info.Rule = "max unavailable " + intOrPercent(*b.Spec.MaxUnavailable)
	default:
		info.Rule = "no limit set"
	}
	tone = "ok"
	if info.Allowed <= 0 {
		tone = "warn"
	}
	return info, tone
}

func (i *BudgetInfo) status() string {
	if i.Allowed <= 0 {
		return "none allowed"
	}
	return fmt.Sprintf("%d allowed", i.Allowed)
}

// line is the one-line Details: "min available 2 · 3 healthy of 2 wanted".
func (i *BudgetInfo) line() string {
	return strings.Join([]string{i.Rule, fmt.Sprintf("%d healthy of %d wanted", i.Healthy, i.Wanted)}, " · ")
}

// drainText says what a budget means for a drain now, from its own status
// alone: the eviction API's own checks (evictionError).
func drainText(b *policyv1.PodDisruptionBudget) string {
	s := b.Status
	switch {
	case s.ObservedGeneration < b.Generation:
		return "Kubernetes has not worked out its latest change yet, so it refuses to evict the healthy pods it covers for now: a drain tries again."
	case s.ExpectedPods == 0:
		return "It counts no pods now, so it holds up no drain."
	case s.DisruptionsAllowed <= 0:
		text := fmt.Sprintf("No healthy pod it covers may be evicted now: %d healthy, and %d must stay. A drain of a node that runs one waits until more are healthy", s.CurrentHealthy, s.DesiredHealthy)
		if s.DesiredHealthy >= s.ExpectedPods {
			text += fmt.Sprintf(". As it needs all %d of them, that is until its limit or the number of pods changes", s.ExpectedPods)
		}
		return text + "."
	}
	return fmt.Sprintf("A drain may evict %s now; it evicts any others as their replacements become ready.", plural(int(s.DisruptionsAllowed), "healthy pod it covers", "healthy pods it covers"))
}

func budgetDetails(src Source, b *policyv1.PodDisruptionBudget, pods bool) *BudgetDetails {
	d := &BudgetDetails{Selector: "nothing: no selector", Drain: drainText(b)}
	if b.Spec.Selector != nil {
		d.Selector = selectorWords(b.Spec.Selector)
	}
	if !pods {
		return d
	}
	d.Pods = []RelatedPod{}
	for _, p := range budgetPodsIn(src, b.Namespace)[b.Name] {
		status, tone := "not ready", "warn"
		if podReady(p.pod) {
			status, tone = "ready", "ok"
		}
		d.Pods = append(d.Pods, RelatedPod{Name: p.pod.Name, Node: p.pod.Spec.NodeName, Status: status, Tone: tone})
		if p.shared {
			d.Overlap = append(d.Overlap, p.pod.Name)
		}
	}
	return d
}
