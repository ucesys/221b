package kube

import (
	"context"
	"fmt"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ApplyMetricsRole makes, as the person, the Role a metrics source read
// through the service proxy needs and its RoleBinding (Phase 14, MX-02),
// or with dry asks Kubernetes what it would say: the Role's rules and the
// binding's subjects replace those of one of the same name already there;
// a binding of that name to another role is refused. Only an approved card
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
		cur.Rules = role.Rules
		if _, err := roles.Update(ctx, cur, metav1.UpdateOptions{FieldManager: "221b", DryRun: dryRun(dry)}); err != nil {
			return fmt.Errorf("replacing the Role's rules: %w", err)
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
		cur.Subjects = binding.Subjects
		if _, err := bindings.Update(ctx, cur, metav1.UpdateOptions{FieldManager: "221b", DryRun: dryRun(dry)}); err != nil {
			return fmt.Errorf("replacing the RoleBinding's subjects: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("creating the RoleBinding: %w", err)
	}
	return nil
}
