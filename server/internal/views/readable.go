package views

import (
	"strings"
	"unicode"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/ucesys/221b/server/internal/kube"
)

// readable is a Source with only what a person may list (check-21): a
// drawer that reads other objects through it shows nothing of the rest. A
// part must not read it to say that something is not there: hidden and
// missing look the same here. Can tells them apart.
type readable struct {
	Source
	can Can
}

// Readable is src as someone who may list what can says reads it.
func Readable(src Source, can Can) Source { return readable{src, can} }

// may says whether the person may list a kind in a namespace ("" is the
// whole cluster, as it is for a cluster-scoped kind).
func (r readable) may(kind, namespace string) bool {
	k, ok := kube.KindByName(kind)
	if !ok {
		return false
	}
	if !k.Namespaced {
		namespace = ""
	}
	return r.can(k.Resource, namespace)
}

// only keeps the objects the person may list, each asked about in its own
// namespace.
func (r readable) only(kind string, objs []runtime.Object) []runtime.Object {
	out := make([]runtime.Object, 0, len(objs))
	for _, o := range objs {
		if m, ok := o.(metav1.Object); ok && r.may(kind, m.GetNamespace()) {
			out = append(out, o)
		}
	}
	return out
}

func (r readable) Objects(kind, namespace string) []runtime.Object {
	if namespace != "" && !r.may(kind, namespace) {
		return nil
	}
	return r.only(kind, r.Source.Objects(kind, namespace))
}

func (r readable) Object(kind, namespace, name string) runtime.Object {
	if !r.may(kind, namespace) {
		return nil
	}
	return r.Source.Object(kind, namespace, name)
}

func (r readable) ByIndex(kind, index, value string) []runtime.Object {
	return r.only(kind, r.Source.ByIndex(kind, index, value))
}

func (r readable) Count(kind, namespace string) int { return len(r.Objects(kind, namespace)) }

// withNodes is a person's Source with every node: a pod's status says that
// its node stopped reporting, in the Pods tab too.
type withNodes struct {
	Source
	nodes Source
}

func (w withNodes) Object(kind, namespace, name string) runtime.Object {
	if kind == "nodes" {
		return w.nodes.Object(kind, namespace, name)
	}
	return w.Source.Object(kind, namespace, name)
}

// withOwners is a Source whose owner chains end where the person's do.
type withOwners struct {
	Source
	owners Source
}

func (w withOwners) Object(kind, namespace, name string) runtime.Object {
	return w.owners.Object(kind, namespace, name)
}

// ownersFor is the owner chain as far as the person may follow it. The
// first owner is the object's own to name; the next is named by the first,
// which the person must be able to list. hidden names the kind that ended
// it, whether or not there are more.
func ownersFor(src Source, can Can, namespace string, refs []metav1.OwnerReference) (owners []Owner, hidden string) {
	owners = ownerChain(Readable(src, can), namespace, refs, 4)
	if len(owners) == 0 || len(owners) == 4 {
		return owners, ""
	}
	if k, ok := kube.KindOf(owners[len(owners)-1].Kind); ok {
		ns := namespace
		if !k.Namespaced {
			ns = ""
		}
		if !can(k.Resource, ns) {
			return owners, kindsText(k)
		}
	}
	return owners, ""
}

// releaseFor names the Helm release of an object or a pod that does not
// say it, for a drawer: the one whose record creates one of its owners,
// for someone who may list Secrets, else the one the labels or annotation
// of an owner they may list say. hidden says that it may have one that
// only Helm's record names.
func releaseFor(src, seen Source, can Can, namespace string, owners []Owner) (release string, hidden bool) {
	if can("secrets", namespace) {
		return releaseOwning(seen, namespace, owners), false
	}
	for _, o := range owners {
		k, ok := kube.KindOf(o.Kind)
		if !ok {
			continue
		}
		if m, ok := seen.Object(k.Name, namespace, o.Name).(metav1.Object); ok {
			if release := objectRelease(m); release != "" {
				return release, false
			}
		}
	}
	return "", src.SecretsRead()
}

// eventsNamespace is where Kubernetes keeps the events about an object:
// its own namespace, or default for a cluster-scoped one.
func eventsNamespace(namespace string) string {
	if namespace == "" {
		return metav1.NamespaceDefault
	}
	return namespace
}

// kindsText is a kind's plural in words: "replica sets".
func kindsText(k kube.Kind) string {
	var b strings.Builder
	for i, r := range k.Plural {
		if unicode.IsUpper(r) && i > 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}
