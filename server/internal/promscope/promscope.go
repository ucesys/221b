// Package promscope narrows every PromQL query to what the person (or
// the reader identity of agents on their own) may see, before it leaves
// for the store (MX-06; docs/observability.md, "Who may see what").
//
// The console's own account asks the store, which knows nothing of
// Kubernetes roles. So each query is parsed with Prometheus's own parser
// and rewritten on its parsed form: every vector and matrix selector, in
// subqueries, function arguments, aggregation parameters and both sides
// of every binary operation, gets
//
//   - the person's namespaces (namespace=~"a|b"), added beside whatever
//     the query says of namespace, so that the query can only narrow it;
//   - on a store several clusters share, the cluster's label
//     (cluster="east"), for everyone, the console itself included;
//   - for a family whose series describe the cluster as a whole rather
//     than a namespace (node exporter's, the kubelet's figures for the
//     machine, kube-state-metrics' of nodes, volumes and other
//     cluster-wide kinds, the control plane's), the right that family is
//     tied to, checked through package access, or a refusal.
//
// A query that writes the namespace or the cluster label (label_replace,
// label_join, count_values) is refused, so that a label on an answer can
// be trusted to say where its series came from; so is info(), which
// reads series the query does not name. The rewritten query is parsed
// again and every selector checked before it is returned.
//
// It does not use prom-label-proxy's injectproxy: that adds the same
// matchers to every selector, with no family or right, replaces a
// query's own namespace matcher instead of adding beside it, panics on a
// node type it does not know, pulls in Alertmanager's client, and its
// latest release (v0.16.2) does not compile against the Prometheus
// module the server uses.
package promscope

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/access"
)

// ErrRefused is a query the person may not ask; the error says why.
var ErrRefused = errors.New("refused")

// ErrParse is a query that is not PromQL.
var ErrParse = errors.New("not a PromQL query")

// NamespaceLabel is the label the scoping trusts to say where a series
// comes from (see the design's caution on monitors that honour labels).
const NamespaceLabel = "namespace"

// Grant is what one person may see in one cluster.
type Grant struct {
	// All is true for one who sees every namespace: the Super roles, and
	// the console itself. It says nothing of nodes and volumes, which have
	// rights of their own.
	All bool
	// Namespaces are the namespaces the person may see, when not All.
	Namespaces []string
	// Nodes: the person may list nodes.
	Nodes bool
	// Volumes: the person may list persistent volumes.
	Volumes bool
}

// Store is how the source's store is laid out.
type Store struct {
	// ClusterLabel names the label that tells the clusters of a shared
	// store apart, and Cluster is its value for this cluster; both are
	// empty for a cluster's own Prometheus.
	ClusterLabel, Cluster string
	// Exporters are the namespaces of the stack's exporters, whose
	// namespace label a series of nodes or volumes carries (node exporter
	// and kube-state-metrics in the source's namespace, the kubelet's
	// Service in kube-system). A series of those families is read only
	// from them, from the person's own namespaces, or with no namespace
	// at all, never from an application elsewhere that names its metric
	// like them.
	Exporters []string
}

// Scoper rewrites the queries of one person in one cluster. It
// satisfies the metrics client's Scoper interface.
type Scoper struct {
	grant  Grant
	store  Store
	parser parser.Parser
	// The matchers every selector of a family gets, worked out once.
	cluster    *labels.Matcher
	namespaced *labels.Matcher // nil when the person sees no namespace
	exporters  *labels.Matcher // for nodes and volumes
	excluded   *labels.Matcher // families a selector with no name may not reach
	// The namespaces a selector of a namespaced family may name, and
	// those one of nodes or volumes may ("" is no namespace).
	allowed, fromExporters map[string]bool
}

// New makes the Scoper of a grant on a store.
func New(g Grant, st Store) (*Scoper, error) {
	if (st.ClusterLabel == "") != (st.Cluster == "") {
		return nil, errors.New("a shared store needs both the cluster's label and its value")
	}
	if st.ClusterLabel != "" && (!model.LegacyValidation.IsValidLabelName(st.ClusterLabel) || st.ClusterLabel == NamespaceLabel || st.ClusterLabel == labels.MetricName) {
		return nil, fmt.Errorf("%q cannot be the cluster's label", st.ClusterLabel)
	}
	s := &Scoper{grant: g, store: st, parser: parser.NewParser(parser.Options{}), allowed: map[string]bool{}, fromExporters: map[string]bool{"": true}}
	var err error
	if st.ClusterLabel != "" {
		// A regular expression that matches the one value: absent() then
		// takes no label from it, as it takes none from a query that
		// does not name the cluster.
		if s.cluster, err = labels.NewMatcher(labels.MatchRegexp, st.ClusterLabel, regexp.QuoteMeta(st.Cluster)); err != nil {
			return nil, err
		}
	}
	var denied []string
	for _, f := range families {
		if !s.mayRead(f.family) {
			denied = append(denied, regexp.QuoteMeta(f.prefix)+".*")
		}
	}
	if len(denied) > 0 {
		if s.excluded, err = labels.NewMatcher(labels.MatchNotRegexp, labels.MetricName, strings.Join(denied, "|")); err != nil {
			return nil, err
		}
	}
	if g.All {
		return s, nil
	}
	nss := clean(g.Namespaces)
	for _, ns := range nss {
		s.allowed[ns], s.fromExporters[ns] = true, true
	}
	for _, ns := range st.Exporters {
		s.fromExporters[ns] = true
	}
	if len(nss) > 0 {
		if s.namespaced, err = labels.NewMatcher(labels.MatchRegexp, NamespaceLabel, alternatives(nss)); err != nil {
			return nil, err
		}
	}
	// Nodes and volumes: their exporters' namespaces, the person's own,
	// or none (the empty alternative matches a series with no namespace).
	if s.exporters, err = labels.NewMatcher(labels.MatchRegexp, NamespaceLabel, alternatives(clean(append(slices.Clone(st.Exporters), nss...)))+"|"); err != nil {
		return nil, err
	}
	return s, nil
}

// clean drops empty and repeated namespaces, sorted.
func clean(nss []string) []string {
	var out []string
	for _, ns := range nss {
		if ns != "" {
			out = append(out, ns)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func alternatives(vals []string) string {
	q := make([]string, len(vals))
	for i, v := range vals {
		q[i] = regexp.QuoteMeta(v)
	}
	return strings.Join(q, "|")
}

// ForAccess is the Scoper of a person's or an identity's access to one
// cluster, given the cluster's namespaces: nil access is the console
// itself, which sees everything (the cluster label still holds). The
// verdicts must be prepared first (access.Access.Prepare with Pairs);
// an unknown verdict denies.
func ForAccess(a *access.Access, namespaces []string, st Store) (*Scoper, error) {
	if a == nil {
		return New(Grant{All: true, Nodes: true, Volumes: true}, st)
	}
	g := Grant{All: a.Cluster("pods"), Nodes: a.Cluster("nodes"), Volumes: a.Cluster("persistentvolumes")}
	if !g.All {
		for _, ns := range namespaces {
			if a.AllowNamespace(ns) {
				g.Namespaces = append(g.Namespaces, ns)
			}
		}
	}
	return New(g, st)
}

// Pairs are the verdicts ForAccess reads, to prepare before it: pods
// across the cluster (every namespace), nodes, persistent volumes, and
// pods in each namespace.
func Pairs(namespaces []string) []access.Pair {
	out := []access.Pair{{Resource: "pods"}, {Resource: "nodes"}, {Resource: "persistentvolumes"}}
	for _, ns := range namespaces {
		out = append(out, access.Pair{Resource: "pods", Namespace: ns})
	}
	return out
}

// family is what a series is about, by its metric's name.
type family int

const (
	namespaced family = iota // the series carries the namespace it belongs to
	nodes                    // a node's figures: who may list nodes
	volumes                  // persistent volumes and storage classes: who may list volumes
	cluster                  // the cluster as a whole: who sees every namespace
)

func (f family) right() string {
	switch f {
	case nodes:
		return "list nodes"
	case volumes:
		return "list persistent volumes"
	}
	return "see every namespace"
}

// families lists the prefixes of the metrics whose series describe the
// cluster rather than a namespace, the design's list (docs/observability.md,
// "Who may see what"), most specific first. Any other metric is taken to
// carry the namespace it belongs to; one of the cluster's that does not
// is then visible only to those who see every namespace, since no other
// namespace matches it.
var families = []struct {
	prefix string
	family family
}{
	// Node exporter's, and the kubelet's figures for the machine.
	{"node_", nodes},
	{"machine_", nodes},
	{"kubelet_", nodes},
	// kube-state-metrics about nodes.
	{"kube_node_", nodes},
	// kube-state-metrics about volumes and storage classes.
	{"kube_persistentvolume_", volumes},
	{"kube_storageclass_", volumes},
	// The control plane's own.
	{"apiserver_", cluster},
	{"etcd_", cluster},
	{"scheduler_", cluster},
	{"workqueue_", cluster},
	{"rest_client_", cluster},
	{"kubeproxy_", cluster},
	{"aggregator_", cluster},
	{"authentication_", cluster},
	{"authorization_", cluster},
	{"admission_", cluster},
	{"cloudprovider_", cluster},
	{"leader_election_", cluster},
	// kube-state-metrics about the other kinds with no namespace.
	{"kube_volumeattachment_", cluster},
	{"kube_certificatesigningrequest_", cluster},
	{"kube_mutatingwebhookconfiguration_", cluster},
	{"kube_validatingwebhookconfiguration_", cluster},
	{"kube_ingressclass_", cluster},
	{"kube_clusterrole_", cluster},
	{"kube_clusterrolebinding_", cluster},
	{"kube_customresourcedefinition_", cluster},
}

// namespacedExceptions are metrics of a listed prefix that carry the
// namespace of what they describe.
var namespacedExceptions = []string{"kubelet_volume_stats_", "kubelet_container_log_"}

func familyOf(name string) family {
	for _, p := range namespacedExceptions {
		if strings.HasPrefix(name, p) {
			return namespaced
		}
	}
	for _, f := range families {
		if strings.HasPrefix(name, f.prefix) {
			return f.family
		}
	}
	return namespaced
}

// mayRead says whether the person may read a family unscoped by namespace.
func (s *Scoper) mayRead(f family) bool {
	switch {
	case f == nodes:
		return s.grant.Nodes
	case f == volumes:
		return s.grant.Volumes
	case f == cluster:
		return s.grant.All
	}
	return true
}

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

// Scope rewrites a query to what the person may see, or refuses it.
func (s *Scoper) Scope(_ context.Context, query string) (string, error) {
	if strings.TrimSpace(query) == "" {
		return "", fmt.Errorf("%w: the query is empty", ErrParse)
	}
	expr, err := s.parser.ParseExpr(query)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrParse, err)
	}
	if err := s.rewrite(expr); err != nil {
		return "", err
	}
	if len(parser.ExtractSelectors(expr)) == 0 {
		// Nothing reads a series: there is nothing to scope, and the
		// query goes as it was written.
		return query, nil
	}
	out := expr.String()
	if err := s.verify(out); err != nil {
		return "", err
	}
	return out, nil
}

// ScopeMatch scopes a selector for the series, labels and label values
// endpoints (their match[]); anything but a selector is refused.
func (s *Scoper) ScopeMatch(ctx context.Context, selector string) (string, error) {
	expr, err := s.parser.ParseExpr(selector)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrParse, err)
	}
	if _, ok := expr.(*parser.VectorSelector); !ok {
		return "", fmt.Errorf("%w: %q is not a series selector", ErrParse, selector)
	}
	return s.Scope(ctx, selector)
}

// writesLabel are the functions whose argument names a label they write.
var writesLabel = map[string]int{"label_replace": 1, "label_join": 1}

func (s *Scoper) protected(label string) bool {
	return label == NamespaceLabel || (s.store.ClusterLabel != "" && label == s.store.ClusterLabel)
}

func (s *Scoper) rewrite(expr parser.Expr) error {
	var err error
	parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
		switch n := node.(type) {
		case *parser.VectorSelector:
			err = s.scopeSelector(n)
		case *parser.Call:
			if n.Func.Name == "info" {
				err = refuse("info() reads series the query does not name")
			} else if i, ok := writesLabel[n.Func.Name]; ok && i < len(n.Args) {
				if lit, ok := n.Args[i].(*parser.StringLiteral); !ok || s.protected(lit.Val) {
					err = refuse("%s may not write the label %s", n.Func.Name, labelOf(n.Args[i]))
				}
			}
		case *parser.AggregateExpr:
			if n.Op == parser.COUNT_VALUES {
				if lit, ok := n.Param.(*parser.StringLiteral); !ok || s.protected(lit.Val) {
					err = refuse("count_values may not write the label %s", labelOf(n.Param))
				}
			}
		}
		return err
	})
	return err
}

func labelOf(e parser.Node) string {
	if lit, ok := e.(*parser.StringLiteral); ok {
		return lit.Val
	}
	return "it names"
}

// scopeSelector adds to one selector what the person's grant demands. A
// selector that already names a namespace (or the cluster) by equality
// is left as it is when that is one the person may read, and refused
// when not; otherwise the scope's matcher is added beside the query's
// own, which can then only narrow it.
func (s *Scoper) scopeSelector(vs *parser.VectorSelector) error {
	if s.cluster != nil {
		switch named := equalValues(vs, s.store.ClusterLabel); {
		case len(named) == 0:
			vs.LabelMatchers = append(vs.LabelMatchers, s.cluster)
		case !slices.Contains(named, s.store.Cluster):
			return refuse("the store is read for the cluster %s only, not %s", s.store.Cluster, named[0])
		}
	}
	names := exactNames(vs)
	f := namespaced
	for _, n := range names {
		if g := familyOf(n); g > f {
			f = g
		}
	}
	if len(names) > 0 && !s.mayRead(f) {
		return refuse("the series of %s describe the cluster, not a namespace; only people who may %s read them", names[0], f.right())
	}
	if len(names) == 0 && s.excluded != nil {
		// No name: none of the families the person may not read whole.
		vs.LabelMatchers = append(vs.LabelMatchers, s.excluded)
	}
	if s.grant.All {
		return nil
	}
	may, matcher := s.allowed, s.namespaced
	if f != namespaced {
		may, matcher = s.fromExporters, s.exporters
	}
	if named := equalValues(vs, NamespaceLabel); len(named) > 0 {
		if !slices.ContainsFunc(named, func(ns string) bool { return may[ns] }) {
			if named[0] == "" {
				return refuse("series with no namespace describe the cluster; only people who see every namespace read them")
			}
			return refuse("you may not see the namespace %s", named[0])
		}
	} else {
		if matcher == nil {
			return refuse("you may see no namespace of this cluster")
		}
		vs.LabelMatchers = append(vs.LabelMatchers, matcher)
	}
	return nil
}

// equalValues are the values a selector requires a label to equal.
func equalValues(vs *parser.VectorSelector, label string) []string {
	var out []string
	for _, m := range vs.LabelMatchers {
		if m != nil && m.Name == label && m.Type == labels.MatchEqual {
			out = append(out, m.Value)
		}
	}
	return out
}

// exactNames are the metric names a selector requires by equality.
func exactNames(vs *parser.VectorSelector) []string {
	var out []string
	if vs.Name != "" {
		out = append(out, vs.Name)
	}
	for _, m := range vs.LabelMatchers {
		if m != nil && m.Name == labels.MetricName && m.Type == labels.MatchEqual {
			out = append(out, m.Value)
		}
	}
	return out
}

// verify parses the rewritten query again and checks that every
// selector carries the scope: a last guard against a form the rewriting
// or the printer gets wrong.
func (s *Scoper) verify(out string) error {
	expr, err := s.parser.ParseExpr(out)
	if err != nil {
		return refuse("the scoped query does not parse: %v", err)
	}
	var bad error
	parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
		vs, ok := node.(*parser.VectorSelector)
		if !ok {
			return nil
		}
		has := func(m *labels.Matcher) bool {
			for _, x := range vs.LabelMatchers {
				if x.Type == m.Type && x.Name == m.Name && x.Value == m.Value {
					return true
				}
			}
			return false
		}
		names := exactNames(vs)
		f := namespaced
		for _, n := range names {
			if g := familyOf(n); g > f {
				f = g
			}
		}
		may, matcher := s.allowed, s.namespaced
		if f != namespaced {
			may, matcher = s.fromExporters, s.exporters
		}
		confined := slices.ContainsFunc(equalValues(vs, NamespaceLabel), func(ns string) bool { return may[ns] })
		switch {
		case s.cluster != nil && !has(s.cluster) && !slices.Contains(equalValues(vs, s.store.ClusterLabel), s.store.Cluster):
			bad = refuse("a selector lost the cluster's label")
		case !s.mayRead(f):
			bad = refuse("a selector reaches a family it may not")
		case len(names) == 0 && s.excluded != nil && !has(s.excluded):
			bad = refuse("a selector with no name lost the families it may not reach")
		case s.grant.All:
		case !confined && (matcher == nil || !has(matcher)):
			bad = refuse("a selector lost the namespaces")
		}
		return bad
	})
	return bad
}
