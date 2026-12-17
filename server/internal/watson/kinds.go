package watson

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// builtinKind is one of Kubernetes' own kinds that are in a namespace.
type builtinKind struct {
	resource schema.GroupResource
	// names are the plural, the singular and the short names.
	names    []string
	versions []string
}

// builtinKinds are the kinds that every cluster has and that are in a
// namespace (check-3). kubectl prefers them to a custom kind of the same
// plural or singular name. Roles and bindings are left out: Watson does
// not change them.
var builtinKinds = func() []builtinKind {
	var out []builtinKind
	for _, g := range []struct {
		group    string
		versions string
		kinds    []string // plural, singular, short names
	}{
		{"", "v1", []string{"pods pod po", "services service svc", "configmaps configmap cm", "secrets secret", "serviceaccounts serviceaccount sa",
			"persistentvolumeclaims persistentvolumeclaim pvc", "replicationcontrollers replicationcontroller rc", "endpoints ep", "events event ev",
			"limitranges limitrange limits", "resourcequotas resourcequota quota", "podtemplates podtemplate"}},
		{"apps", "v1", []string{"deployments deployment deploy", "statefulsets statefulset sts", "daemonsets daemonset ds", "replicasets replicaset rs",
			"controllerrevisions controllerrevision"}},
		{"batch", "v1", []string{"jobs job", "cronjobs cronjob cj"}},
		{"autoscaling", "v1 v2", []string{"horizontalpodautoscalers horizontalpodautoscaler hpa"}},
		{"networking.k8s.io", "v1", []string{"ingresses ingress ing", "networkpolicies networkpolicy netpol"}},
		{"policy", "v1", []string{"poddisruptionbudgets poddisruptionbudget pdb"}},
		{"events.k8s.io", "v1", []string{"events event ev"}},
		{"coordination.k8s.io", "v1", []string{"leases lease"}},
		{"discovery.k8s.io", "v1", []string{"endpointslices endpointslice"}},
		{"storage.k8s.io", "v1", []string{"csistoragecapacities csistoragecapacity"}},
	} {
		for _, k := range g.kinds {
			names := strings.Fields(k)
			out = append(out, builtinKind{schema.GroupResource{Group: g.group, Resource: names[0]}, names, strings.Fields(g.versions)})
		}
	}
	return out
}()

// builtinsNamed are the built-in kinds in a namespace that a TYPE
// argument may name, however it is spelled: by a name alone, or with its
// group, or with a version it has and its group (the core group being
// empty). A name under another group, or a version no built-in kind has,
// is none: pods.example.com and pods.v1alpha1. are custom kinds.
func builtinsNamed(typ string) []schema.GroupResource {
	name, rest, _ := strings.Cut(strings.ToLower(typ), ".")
	var out []schema.GroupResource
	for _, k := range builtinKinds {
		named := false
		for _, n := range k.names {
			named = named || n == name
		}
		if !named {
			continue
		}
		spelled := rest == "" || rest == k.resource.Group
		for _, v := range k.versions {
			spelled = spelled || rest == v+"."+k.resource.Group
		}
		if spelled {
			out = append(out, k.resource)
		}
	}
	return out
}

// NamespacedResource is the built-in kind in a namespace that a TYPE
// argument names, spelled as kubectl takes it (builtinsNamed): false for
// any other, a custom kind or a kind of no namespace (a node, a namespace,
// a storage class). What the console's records say of a command reads its
// TYPE with it (planned, MX-49).
func NamespacedResource(typ string) (schema.GroupResource, bool) {
	if rs := builtinsNamed(typ); len(rs) > 0 {
		return rs[0], true
	}
	return schema.GroupResource{}, false
}

// NamespacedResources are the built-in kinds in a namespace, each once.
func NamespacedResources() []schema.GroupResource {
	var out []schema.GroupResource
	for _, k := range builtinKinds {
		out = append(out, k.resource)
	}
	return out
}

// checkBuiltin says why a TYPE argument that names a built-in kind is not
// it on this cluster: a custom kind whose full name is a short name (po)
// comes first. What Watson takes it for is then not what kubectl changes.
func checkBuiltin(typ string, got schema.GroupResource) error {
	want := builtinsNamed(typ)
	if len(want) == 0 {
		return nil
	}
	for _, w := range want {
		if w == got {
			return nil
		}
	}
	return fmt.Errorf("%q is %s on this cluster, not %s: name the one you mean in full", typ, got, want[0])
}

// objects are the arguments that name what a kubectl command acts on:
// without the labels or annotations it changes.
func (c *Command) objects() []string {
	if c.Tool != "kubectl" || c.Verb[0] != "label" && c.Verb[0] != "annotate" {
		return c.Positionals
	}
	var out []string
	for _, p := range c.Positionals {
		if !isChange(p) {
			out = append(out, p)
		}
	}
	return out
}

// InNamespace says whether everything a kubectl command names is known to
// be in a namespace, that of its -n (check-3): each of its TYPE/NAME
// words, or of its comma-separated types, is a built-in kind that is in
// one. A custom kind is not known to be, nor is a command that names no
// type, and kubectl refuses TYPE/NAME words mixed with others.
func (c *Command) InNamespace() bool {
	if c.Tool != "kubectl" {
		return false
	}
	switch c.Verb[0] {
	case "cordon", "uncordon", "drain", "taint":
		// Their names are nodes'.
		return false
	}
	types, names := typedTargets(c.objects())
	for _, t := range types {
		if len(builtinsNamed(t)) == 0 {
			return false
		}
	}
	for _, n := range names {
		if strings.Contains(n, "/") {
			return false
		}
	}
	return len(types) > 0
}
