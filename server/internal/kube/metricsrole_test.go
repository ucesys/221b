package kube

import (
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
)

// What a Role and its RoleBinding of the name hold already stays: only
// what is missing is added, and once.
func TestTheMetricsRoleAddsToWhatIsThere(t *testing.T) {
	rule := func(name string) rbacv1.PolicyRule {
		return rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"services/proxy"}, ResourceNames: []string{name}, Verbs: []string{"get"}}
	}
	a, b := rule("prometheus:9090"), rule("thanos:9090")
	if m := missingRules([]rbacv1.PolicyRule{a}, []rbacv1.PolicyRule{b}); len(m) != 1 || m[0].ResourceNames[0] != "thanos:9090" {
		t.Errorf("another rule: %v", m)
	}
	if m := missingRules([]rbacv1.PolicyRule{a, b}, []rbacv1.PolicyRule{b}); len(m) != 0 {
		t.Errorf("a rule there already: %v", m)
	}
	x, y := rbacv1.Subject{Kind: "ServiceAccount", Name: "console", Namespace: "a"}, rbacv1.Subject{Kind: "ServiceAccount", Name: "console", Namespace: "b"}
	if m := missingSubjects([]rbacv1.Subject{x}, []rbacv1.Subject{y}); len(m) != 1 || m[0] != y {
		t.Errorf("another account: %v", m)
	}
	if m := missingSubjects([]rbacv1.Subject{x, y}, []rbacv1.Subject{y}); len(m) != 0 {
		t.Errorf("an account there already: %v", m)
	}
}
