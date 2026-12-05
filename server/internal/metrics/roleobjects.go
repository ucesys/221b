package metrics

import (
	"errors"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ErrNoSubject is a manifest whose account is not known: the connection's
// test names it.
var ErrNoSubject = errors.New("the account this connection signs in as is not known: test the connection on its page first")

// Subject is the account a connection signs in as, as a RoleBinding names
// it: who is "system:serviceaccount:<ns>:<name>" or a user; nil for none
// known, or a system account that is not a ServiceAccount.
func Subject(who string) *rbacv1.Subject {
	if rest, ok := strings.CutPrefix(who, "system:serviceaccount:"); ok {
		if ns, name, ok := strings.Cut(rest, ":"); ok && ns != "" && name != "" && !strings.Contains(name, ":") {
			return &rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: name, Namespace: ns}
		}
		return nil
	}
	if who == "" || strings.HasPrefix(who, "system:") {
		return nil
	}
	return &rbacv1.Subject{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: who}
}

// RoleObjects are the Role and RoleBinding of Manifest, as objects, for a
// card that applies them (MX-02): get on services/proxy for the one name
// the console asks for, bound to the account the connection uses.
func RoleObjects(s Source, who string) (*rbacv1.Role, *rbacv1.RoleBinding, error) {
	if s.Kind != KindProxy {
		return nil, nil, invalid("only a source read through the API server needs a Role")
	}
	if err := s.Check(); err != nil {
		return nil, nil, err
	}
	sub := Subject(who)
	if sub == nil {
		return nil, nil, ErrNoSubject
	}
	labels := map[string]string{"app.kubernetes.io/managed-by": "221b"}
	role := &rbacv1.Role{TypeMeta: metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "Role"},
		ObjectMeta: metav1.ObjectMeta{Name: RoleName, Namespace: s.Namespace, Labels: labels},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"services/proxy"}, ResourceNames: []string{ProxyResourceName(s.Service, s.Port)}, Verbs: []string{"get"}}}}
	binding := &rbacv1.RoleBinding{TypeMeta: metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
		ObjectMeta: metav1.ObjectMeta{Name: RoleName, Namespace: s.Namespace, Labels: labels},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: RoleName},
		Subjects:   []rbacv1.Subject{*sub}}
	return role, binding, nil
}
