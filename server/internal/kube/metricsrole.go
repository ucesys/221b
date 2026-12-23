package kube

import (
	"context"
	"fmt"
	"slices"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ApplyMetricsRole makes, as the person, the Role a metrics source read
// through the service proxy needs and its RoleBinding (Phase 14, MX-02),
// or with dry asks Kubernetes what it would say: where one of the
// same name is there already, the Role's rule and the binding's subject are
// added to its own, which stay; a binding of that name to another role is
// refused. Only an approved card
// makes them (owner-45), with the approver's rights, so the console never
// grants itself anything.
func (c *Cluster) ApplyMetricsRole(ctx context.Context, p Person, role *rbacv1.Role, binding *rbacv1.RoleBinding, dry bool) error {
	cs, err := c.as(p)
	if err != nil {
		return err
	}
	roles := cs.RbacV1().Roles(role.Namespace)
	if _, err := roles.Create(ctx, role, metav1.CreateOptions{FieldManager: "221b", DryRun: dryRun(dry)}); apierrors.IsAlreadyExists(err) {
		cur, err := roles.Get(ctx, role.Name, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("reading the Role there: %w", err)
		}
		if missing := missingRules(cur.Rules, role.Rules); len(missing) > 0 {
			cur.Rules = append(cur.Rules, missing...)
			if _, err := roles.Update(ctx, cur, metav1.UpdateOptions{FieldManager: "221b", DryRun: dryRun(dry)}); err != nil {
				return fmt.Errorf("adding to the Role's rules: %w", err)
			}
		}
	} else if err != nil {
		return fmt.Errorf("creating the Role: %w", err)
	}
	bindings := cs.RbacV1().RoleBindings(binding.Namespace)
	if _, err := bindings.Create(ctx, binding, metav1.CreateOptions{FieldManager: "221b", DryRun: dryRun(dry)}); apierrors.IsAlreadyExists(err) {
		cur, err := bindings.Get(ctx, binding.Name, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("reading the RoleBinding there: %w", err)
		}
		if cur.RoleRef != binding.RoleRef {
			return fmt.Errorf("a RoleBinding %s is there already and binds %s %s: remove it, or bind the Role by hand", binding.Name, cur.RoleRef.Kind, cur.RoleRef.Name)
		}
		if missing := missingSubjects(cur.Subjects, binding.Subjects); len(missing) > 0 {
			cur.Subjects = append(cur.Subjects, missing...)
			if _, err := bindings.Update(ctx, cur, metav1.UpdateOptions{FieldManager: "221b", DryRun: dryRun(dry)}); err != nil {
				return fmt.Errorf("adding to the RoleBinding's subjects: %w", err)
			}
		}
	} else if err != nil {
		return fmt.Errorf("creating the RoleBinding: %w", err)
	}
	return nil
}

// missingRules are the rules of want that have does not hold, each word
// for word: one written otherwise that grants the same is added beside it,
// and grants nothing more.
func missingRules(have, want []rbacv1.PolicyRule) []rbacv1.PolicyRule {
	var out []rbacv1.PolicyRule
	for _, w := range want {
		if !slices.ContainsFunc(have, func(h rbacv1.PolicyRule) bool {
			return slices.Equal(h.APIGroups, w.APIGroups) && slices.Equal(h.Resources, w.Resources) && slices.Equal(h.ResourceNames, w.ResourceNames) &&
				slices.Equal(h.Verbs, w.Verbs) && slices.Equal(h.NonResourceURLs, w.NonResourceURLs)
		}) {
			out = append(out, w)
		}
	}
	return out
}

func missingSubjects(have, want []rbacv1.Subject) []rbacv1.Subject {
	var out []rbacv1.Subject
	for _, w := range want {
		if !slices.Contains(have, w) {
			out = append(out, w)
		}
	}
	return out
}
