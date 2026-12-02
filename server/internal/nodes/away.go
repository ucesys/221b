package nodes

import corev1 "k8s.io/api/core/v1"

// powerAnnotation is how a power manager says a node is asleep, and
// asleep the one value that says so.
const (
	powerAnnotation = "nodepower/status"
	asleep          = "asleep"
)

// taintShutdown is put on a node whose machine its cloud says is shut down.
const taintShutdown = "node.cloudprovider.kubernetes.io/shutdown"

// Asleep says how a node is asleep or shut down on purpose, with its mark,
// or "" (owner-51, owner-55): nodepower/status is asleep, or it has one of
// the two taints Kubernetes has for a node that is shut down or out of
// service. A mark counts only on a node that is not Ready. A node that is
// down with no mark is down, and not "asleep" for any other value or
// label: nothing is guessed. The job Node facts and the Networks tab ask
// the same.
func Asleep(n *corev1.Node) string {
	if n == nil || Ready(n) {
		return ""
	}
	if n.Annotations[powerAnnotation] == asleep {
		return "asleep (" + powerAnnotation + ": " + asleep + ")"
	}
	for _, t := range n.Spec.Taints {
		if t.Key == taintShutdown || t.Key == corev1.TaintNodeOutOfService {
			return "shut down (taint " + t.Key + ")"
		}
	}
	return ""
}

// Ready says whether a node's kubelet reports it Ready.
func Ready(n *corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}
