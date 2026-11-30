package views

import (
	"fmt"
	"sort"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"

	"github.com/ucesys/221b/server/internal/kube"
)

// RoleInfo is a Role's columns. How many bindings grant it is in the row's
// Linked.
type RoleInfo struct {
	Rules   int    `json:"rules"`
	Summary string `json:"summary"`
}

// BindingInfo is a RoleBinding's columns. Whether its role exists is in
// the row's Linked.
type BindingInfo struct {
	RoleKind string        `json:"roleKind"`
	RoleName string        `json:"roleName"`
	Subjects []RBACSubject `json:"subjects"`
	// More is how many subjects there are past those listed.
	More int `json:"more,omitempty"`
}

// RBACDetails is a Role's or RoleBinding's drawer: the rules of the role,
// who it is granted to, and for a Role the bindings that do.
type RBACDetails struct {
	// Rules are the Role's own, or those of the binding's role for someone
	// who may list such roles.
	Rules    []RBACRule       `json:"rules,omitempty"`
	Subjects []RelatedSubject `json:"subjects,omitempty"`
	Bindings []RelatedBinding `json:"bindings,omitempty"`
	// RoleExists says whether the binding's role is there; nil when that
	// is not known, or not the person's to know.
	RoleExists *bool `json:"roleExists,omitempty"`
	// RoleOpen says the person may open the binding's role here.
	RoleOpen bool `json:"roleOpen,omitempty"`
}

// RelatedSubject is a subject of a binding; Open says the person may open
// its ServiceAccount.
type RelatedSubject struct {
	RBACSubject
	Open bool `json:"open,omitempty"`
}

// RelatedBinding is a binding that grants a role, and to whom.
type RelatedBinding struct {
	Name     string           `json:"name"`
	Subjects []RelatedSubject `json:"subjects"`
}

func rbacRules(rules []rbacv1.PolicyRule) []RBACRule {
	out := make([]RBACRule, len(rules))
	for i, r := range rules {
		out[i] = RBACRule{Verbs: r.Verbs, APIGroups: r.APIGroups, Resources: r.Resources, ResourceNames: r.ResourceNames, NonResourceURLs: r.NonResourceURLs}
	}
	return out
}

func few(items []string) string {
	if len(items) > listed {
		return strings.Join(items[:listed], ", ") + fmt.Sprintf(" +%d", len(items)-listed)
	}
	return strings.Join(items, ", ")
}

// roleInfo sums a Role up by its first two rules: "get, list configmaps;
// all verbs on pods; 2 more".
func roleInfo(r *rbacv1.Role) *RoleInfo {
	info := &RoleInfo{Rules: len(r.Rules)}
	var parts []string
	for i, rule := range r.Rules {
		if i == 2 {
			parts = append(parts, fmt.Sprintf("%d more", len(r.Rules)-i))
			break
		}
		verbs, what := few(rule.Verbs), few(rule.Resources)
		if contains(rule.Verbs, rbacv1.VerbAll) {
			verbs = "all verbs"
		}
		if contains(rule.Resources, rbacv1.ResourceAll) {
			what = "all resources"
		}
		if len(rule.ResourceNames) > 0 {
			what += " named " + few(rule.ResourceNames)
		}
		parts = append(parts, verbs+" on "+what)
	}
	if info.Summary = strings.Join(parts, "; "); info.Summary == "" {
		info.Summary = "no rules: it grants nothing"
	}
	return info
}

func subjectsOf(b *rbacv1.RoleBinding) []RBACSubject {
	out := []RBACSubject{}
	for _, s := range b.Subjects {
		sub := RBACSubject{Kind: s.Kind, Name: s.Name, Namespace: s.Namespace}
		if s.Kind == rbacv1.ServiceAccountKind && sub.Namespace == "" {
			// Without a namespace it is in the binding's, as the API server
			// reads it.
			sub.Namespace = b.Namespace
		}
		out = append(out, sub)
	}
	return out
}

func bindingInfo(b *rbacv1.RoleBinding) *BindingInfo {
	info := &BindingInfo{RoleKind: b.RoleRef.Kind, RoleName: b.RoleRef.Name, Subjects: subjectsOf(b)}
	if n := len(info.Subjects); n > listed {
		info.Subjects, info.More = info.Subjects[:listed], n-listed
	}
	return info
}

// line is the one-line Details: "ClusterRole view · Group ops +2".
func (i *BindingInfo) line() string {
	var names []string
	for _, s := range i.Subjects {
		names = append(names, SubjectText(s))
	}
	who := strings.Join(names, ", ")
	if i.More > 0 {
		who += fmt.Sprintf(" +%d", i.More)
	}
	if who == "" {
		who = "no subjects"
	}
	return i.RoleKind + " " + i.RoleName + " · " + who
}

// roleResource is the resource a binding's role is of, cluster-scoped for
// a ClusterRole.
func roleResource(kind string) (resource string, cluster bool) {
	if kind == "ClusterRole" {
		return "clusterroles", true
	}
	return "roles", false
}

// roleExists says whether a binding's role is there. With no role of its
// kind at all, the console may not be able to read them: that says
// nothing, so it is nil.
func roleExists(src Source, b *rbacv1.RoleBinding) *bool {
	resource, _ := roleResource(b.RoleRef.Kind)
	if src.Count(resource, "") == 0 {
		return nil
	}
	_, ok := roleRules(src, b.Namespace, b.RoleRef)
	return &ok
}

// bindingsOf lists the RoleBindings that grant a Role, by name.
func bindingsOf(src Source, r *rbacv1.Role) []*rbacv1.RoleBinding {
	var out []*rbacv1.RoleBinding
	for _, o := range src.ByIndex("rolebindings", kube.IndexBindingRole, "Role/"+r.Namespace+"/"+r.Name) {
		if b, ok := o.(*rbacv1.RoleBinding); ok {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func saNeeds(b *rbacv1.RoleBinding) []Need {
	var out []Need
	for _, s := range subjectsOf(b) {
		if s.Kind == rbacv1.ServiceAccountKind {
			out = append(out, Need{Resource: "serviceaccounts", Namespace: s.Namespace})
		}
	}
	return out
}

func roleNeeds(src Source, r *rbacv1.Role) []Need {
	needs := []Need{{Resource: "rolebindings", Namespace: r.Namespace}}
	for _, b := range bindingsOf(src, r) {
		needs = append(needs, saNeeds(b)...)
	}
	return needs
}

func bindingNeeds(b *rbacv1.RoleBinding) []Need {
	resource, cluster := roleResource(b.RoleRef.Kind)
	role := Need{Resource: resource, Namespace: b.Namespace}
	if cluster {
		role.Namespace = ""
	}
	return append([]Need{role}, saNeeds(b)...)
}

func relatedSubjects(b *rbacv1.RoleBinding, can Can) []RelatedSubject {
	out := []RelatedSubject{}
	for _, s := range subjectsOf(b) {
		out = append(out, RelatedSubject{RBACSubject: s, Open: s.Kind == rbacv1.ServiceAccountKind && can("serviceaccounts", s.Namespace)})
	}
	return out
}

func roleDetails(src Source, r *rbacv1.Role, can Can) (d *RBACDetails, hidden []string) {
	d = &RBACDetails{Rules: rbacRules(r.Rules)}
	if !can("rolebindings", r.Namespace) {
		return d, []string{"role bindings"}
	}
	d.Bindings = []RelatedBinding{}
	for _, b := range bindingsOf(src, r) {
		d.Bindings = append(d.Bindings, RelatedBinding{Name: b.Name, Subjects: relatedSubjects(b, can)})
	}
	return d, nil
}

func bindingDetails(src Source, b *rbacv1.RoleBinding, can Can) (d *RBACDetails, hidden []string) {
	d = &RBACDetails{Subjects: relatedSubjects(b, can)}
	resource, cluster := roleResource(b.RoleRef.Kind)
	ns := b.Namespace
	if cluster {
		ns = ""
	}
	if !can(resource, ns) {
		if cluster {
			return d, []string{"cluster roles"}
		}
		return d, []string{"roles"}
	}
	d.RoleExists = roleExists(src, b)
	if rules, ok := roleRules(src, b.Namespace, b.RoleRef); ok {
		d.Rules, d.RoleOpen = rbacRules(rules), !cluster
	}
	return d, nil
}
