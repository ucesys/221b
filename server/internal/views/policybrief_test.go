package views_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/views"
)

// check-29: a brief row has the numbers of what the whole one names, its
// key first, and says when the names change though their number does not.
func TestABriefPolicyCountsWhatTheWholeNames(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	db := map[string]string{"app": "db"}
	put := func(names ...string) *fake.Source {
		src := fake.New("n1")
		src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop"}})
		src.Put(&networkingv1.NetworkPolicy{ObjectMeta: named("np"), Spec: networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{MatchLabels: db}}})
		for _, b := range []string{"b1", "b2"} {
			src.Put(&policyv1.PodDisruptionBudget{ObjectMeta: named(b), Spec: policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{MatchLabels: db}}})
		}
		yes := true
		for _, n := range names {
			m := named(n)
			m.Labels, m.OwnerReferences = db, []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "rs", Controller: &yes}}
			src.Put(&corev1.Pod{ObjectMeta: m, Spec: corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Name: "c", SecurityContext: &corev1.SecurityContext{Privileged: &yes}}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}})
		}
		return src
	}
	var pods []string
	for i := range 7 {
		pods = append(pods, fmt.Sprintf("hush-%d", i))
	}
	brief := func(src *fake.Source, key string) string {
		row, ok := views.BuildPolicyBrief(src, key, now)
		if !ok {
			t.Fatalf("no %s", key)
		}
		b, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(b), `{"key":"`+key+`"`) {
			t.Errorf("its key is not first: %s", b)
		}
		return string(b)
	}
	src, swapped := put(pods...), put(append([]string{"other"}, pods[1:]...)...)
	for key, want := range map[string][]string{
		"np:shop/np":  {`"pods":7`},
		"pdb:shop/b1": {`"pods":7`, `"overlaps":7`, `"overlap":["hush-0","hush-1","hush-2","hush-3","hush-4"]`},
		"drain:n1":    {`"evict":7`, `"daemonSet":0`, `"blockers":[]`, `"verdict":"blocked"`},
		"ns:shop":     {`"pods":7`, `"baseline":{"fail":7,"reasons":["privileged"]}`, `"restricted":{"fail":7`},
	} {
		got := brief(src, key)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s has no %s: %s", key, w, got)
			}
		}
		if key != "drain:n1" && (strings.Contains(got, "hush-6") || !strings.Contains(got, `"names":"`)) {
			t.Errorf("%s: %s", key, got)
		}
		if again := brief(put(pods...), key); again != got {
			t.Errorf("%s differs with nothing changed:\n%s\n%s", key, got, again)
		}
		if other := brief(swapped, key); other == got {
			t.Errorf("%s is the same with another pod in place of one: %s", key, got)
		}
	}
	// The rest is as it is.
	whole, _ := views.BuildPolicy(src, "cni:cluster", now)
	if b, _ := json.Marshal(whole); string(b) != brief(src, "cni:cluster") {
		t.Errorf("%s", b)
	}
}
