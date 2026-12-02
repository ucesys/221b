package nodes

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Asleep or shut down is only what is marked so, by the exact mark, on a
// node that is not Ready (owner-51, owner-55). Nothing is guessed.
func TestOnlyAMarkedNodeThatIsNotReadyIsAsleep(t *testing.T) {
	power := func(v string) func(*corev1.Node) {
		return func(n *corev1.Node) { n.Annotations = map[string]string{"nodepower/status": v} }
	}
	taint := func(key string) func(*corev1.Node) {
		return func(n *corev1.Node) {
			n.Spec.Taints = []corev1.Taint{{Key: "other"}, {Key: key, Effect: corev1.TaintEffectNoExecute}}
		}
	}
	for name, c := range map[string]struct {
		mark func(*corev1.Node)
		want string
	}{
		"no mark":           {func(*corev1.Node) {}, ""},
		"asleep":            {power("asleep"), "asleep (nodepower/status: asleep)"},
		"shut down":         {taint("node.cloudprovider.kubernetes.io/shutdown"), "shut down (taint node.cloudprovider.kubernetes.io/shutdown)"},
		"out of service":    {taint("node.kubernetes.io/out-of-service"), "shut down (taint node.kubernetes.io/out-of-service)"},
		"awake":             {power("awake"), ""},
		"Asleep":            {power("Asleep"), ""},
		"off":               {power("off"), ""},
		"poweredoff":        {power("poweredoff"), ""},
		"powered-off":       {power("powered-off"), ""},
		"a label":           {func(n *corev1.Node) { n.Labels = map[string]string{"nodepower/status": "asleep"} }, ""},
		"unreachable taint": {taint("node.kubernetes.io/unreachable"), ""},
		"cordoned":          {func(n *corev1.Node) { n.Spec.Unschedulable = true }, ""},
	} {
		for status, down := range map[corev1.ConditionStatus]bool{corev1.ConditionTrue: false, corev1.ConditionFalse: true, corev1.ConditionUnknown: true, "": true} {
			n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}}
			if status != "" {
				n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionTrue}, {Type: corev1.NodeReady, Status: status}}
			}
			c.mark(n)
			want := c.want
			if !down {
				want = ""
			}
			if got := Asleep(n); got != want {
				t.Errorf("%s, Ready %q: %q, want %q", name, status, got, want)
			}
		}
	}
	if Asleep(nil) != "" {
		t.Error("no node is asleep")
	}
}
