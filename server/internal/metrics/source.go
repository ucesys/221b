// Package metrics reads a cluster's metrics from the store that keeps them:
// Prometheus, or Thanos, Mimir or VictoriaMetrics, which answer the same
// HTTP API (Phase 14, docs/observability.md). 221B asks, it does not
// collect: nothing here keeps a sample.
//
// A cluster's metrics source is reached through its API server's service
// proxy, or at a direct address with a credential from Administration ›
// Credentials, or not at all (MX-01). Every query passes a Scoper before it
// is sent (MX-06), every request is bounded (MX-07), and with the chart's
// metrics.enabled off no request is made at all (MX-04).
package metrics

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/platform"
)

// The kinds of source.
const (
	// KindProxy reaches a Service through the API server's service proxy,
	// with the console's own account for the cluster (get on
	// services/proxy, for that one Service).
	KindProxy = "proxy"
	// KindDirect is an address the console reaches itself, with a
	// credential: a central Thanos, Mimir or VictoriaMetrics, or a managed
	// service.
	KindDirect = "direct"
	// KindNone says the cluster has no store: charts and early warnings
	// are off for it.
	KindNone = "none"
)

// Source is a cluster's metrics source: a row of metric_sources.
type Source struct {
	// ID is metric_source_id, made at the first save.
	ID      string `json:"metricSourceId,omitempty"`
	Cluster string `json:"cluster"`
	Kind    string `json:"kind"`
	// Namespace, Service, Port and PathPrefix are a proxy source's: the
	// Service and where the API is under it ("" for Prometheus).
	Namespace  string `json:"namespace,omitempty"`
	Service    string `json:"service,omitempty"`
	Port       int    `json:"port,omitempty"`
	PathPrefix string `json:"pathPrefix,omitempty"`
	// Address and Credential are a direct source's: the store's address,
	// its path included, and the credential of Administration ›
	// Credentials sent with every request ("" for none).
	Address    string `json:"address,omitempty"`
	Credential string `json:"credentialId,omitempty"`
	// ClusterLabel and ClusterValue tell this cluster's series apart on a
	// store several clusters share: the label (commonly "cluster") and its
	// value here. The scoping forces it on every query (MX-06).
	ClusterLabel string `json:"clusterLabel,omitempty"`
	ClusterValue string `json:"clusterLabelValue,omitempty"`
	// Stack is how it was found (platform.Stack…), "" when set by hand.
	Stack string `json:"detectedStack,omitempty"`
	// ConfirmedBy and ConfirmedAt are the SuperAdmin who saved it, and
	// when: a source is used only once someone has.
	ConfirmedBy string    `json:"confirmedBy,omitempty"`
	ConfirmedAt time.Time `json:"confirmedAt"`
	Created     time.Time `json:"createdAt"`
	// Version counts the row's saves: an edit is saved only over the
	// version it read.
	Version int `json:"version"`
	// Test is the last test's outcome; nil for none since the source was
	// last changed in where it reads from.
	Test *LastTest `json:"lastTest,omitempty"`
}

// LastTest is what the last test of a source found and recorded.
type LastTest struct {
	At time.Time `json:"testedAt"`
	By string    `json:"testedBy,omitempty"`
	OK bool      `json:"ok"`
	// FailedStep is the first step that failed (StepService…), "" when
	// every step passed; Error is its text.
	FailedStep string `json:"failedStep,omitempty"`
	Error      string `json:"error,omitempty"`
	// Retention is how far back the store keeps data, ScrapeInterval how
	// often it scrapes most of its targets; 0 when not found.
	RetentionSeconds      int64 `json:"retentionSeconds"`
	ScrapeIntervalSeconds int   `json:"scrapeIntervalSeconds"`
}

// ErrInvalid is a source that cannot be saved as it is.
var ErrInvalid = errors.New("the metrics source is not valid")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// dnsLabel is a namespace's or Service's name.
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// labelName is a Prometheus label's name.
var labelName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// Check says whether a source can be saved, and trims what it may: only
// the fields of its kind are kept.
func (s *Source) Check() error {
	s.Namespace, s.Service, s.Address = strings.TrimSpace(s.Namespace), strings.TrimSpace(s.Service), strings.TrimSpace(s.Address)
	s.PathPrefix, s.ClusterLabel, s.ClusterValue = strings.TrimSpace(s.PathPrefix), strings.TrimSpace(s.ClusterLabel), strings.TrimSpace(s.ClusterValue)
	if s.Cluster == "" {
		return invalid("it names no cluster")
	}
	switch s.Kind {
	case KindProxy:
		s.Address, s.Credential = "", ""
		if !dnsLabel.MatchString(s.Namespace) {
			return invalid("give the namespace of the Service")
		}
		if !dnsLabel.MatchString(s.Service) {
			return invalid("give the name of the Service")
		}
		if s.Port < 1 || s.Port > 65535 {
			return invalid("give the Service's port, a number from 1 to 65535")
		}
		if err := checkPrefix(s.PathPrefix); err != nil {
			return err
		}
	case KindDirect:
		s.Namespace, s.Service, s.Port, s.PathPrefix = "", "", 0, ""
		u, err := url.Parse(s.Address)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return invalid("give the store's address as https://host[:port][/path], with no query, and no user or password in it (choose a credential)")
		}
		s.Address = strings.TrimRight(u.String(), "/")
	case KindNone:
		*s = Source{ID: s.ID, Cluster: s.Cluster, Kind: KindNone, Stack: s.Stack, ConfirmedBy: s.ConfirmedBy, ConfirmedAt: s.ConfirmedAt, Created: s.Created, Version: s.Version}
		return nil
	default:
		return invalid("read it through the API server (proxy), at a direct address (direct), or not at all (none)")
	}
	if (s.ClusterLabel == "") != (s.ClusterValue == "") {
		return invalid("a shared store's cluster label needs both its name and this cluster's value")
	}
	if s.ClusterLabel != "" && (!labelName.MatchString(s.ClusterLabel) || strings.HasPrefix(s.ClusterLabel, "__")) {
		return invalid("%q is not a label's name", s.ClusterLabel)
	}
	return nil
}

func checkPrefix(p string) error {
	if p == "" {
		return nil
	}
	if !strings.HasPrefix(p, "/") || strings.Contains(p, "..") || strings.ContainsAny(p, "?#% \t") {
		return invalid("the path under the Service starts with / and holds no query: /select/0/prometheus")
	}
	return nil
}

// SameReach says whether two sources read from the same place, the same
// way: a test of one is a test of the other.
func SameReach(a, b Source) bool {
	return a.Kind == b.Kind && a.Namespace == b.Namespace && a.Service == b.Service && a.Port == b.Port && a.PathPrefix == b.PathPrefix &&
		a.Address == b.Address && a.Credential == b.Credential && a.ClusterLabel == b.ClusterLabel && a.ClusterValue == b.ClusterValue
}

// FromStore is the source a detected store would be.
func FromStore(cluster string, m platform.MetricsStore) Source {
	return Source{Cluster: cluster, Kind: KindProxy, Namespace: m.Namespace, Service: m.Service, Port: m.Port, PathPrefix: m.PathPrefix, Stack: m.Stack}
}

// --- The service proxy's form ---
//
// The API server proxies GET /api/v1/namespaces/<ns>/services/<name>/proxy/…
// to the Service, and its authorizer checks get on services/proxy with the
// resource name as it is written in the path. The chart's Role, the manifest
// the source's dialog shows and every request use the one form below, so
// that what is granted is what is asked (the hand-over leaves the form to be
// confirmed on a real API server: change it here alone).

// ProxyResourceName is the resource name of a Service's proxy for one
// port: "<service>:<port>", with no scheme (plain HTTP).
func ProxyResourceName(service string, port int) string {
	return service + ":" + strconv.Itoa(port)
}

// proxyPath is the API server's path of a request to the Service: path is
// the store's own, such as /api/v1/query.
func proxyPath(namespace, service string, port int, prefix, path string) string {
	return "/api/v1/namespaces/" + namespace + "/services/" + ProxyResourceName(service, port) + "/proxy" + prefix + path
}

// RoleName is the name of the Role the manifest grants.
const RoleName = "221b-metrics"

// Manifest is the Role a proxy source needs, and its RoleBinding to the
// account the connection uses, for a person to apply (MX-02): who is that
// account as the API server names it ("system:serviceaccount:<ns>:<name>",
// or a user); "" leaves the binding as a comment to fill in.
func Manifest(s Source, who string) string {
	if s.Kind != KindProxy {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  name: %s\n  namespace: %s\nrules:\n- apiGroups: [\"\"]\n  resources: [\"services/proxy\"]\n  resourceNames: [%q]\n  verbs: [\"get\"]\n",
		RoleName, s.Namespace, ProxyResourceName(s.Service, s.Port))
	subject := ""
	if rest, ok := strings.CutPrefix(who, "system:serviceaccount:"); ok {
		if ns, name, ok := strings.Cut(rest, ":"); ok && ns != "" && name != "" {
			subject = fmt.Sprintf("- kind: ServiceAccount\n  name: %s\n  namespace: %s\n", name, ns)
		}
	} else if who != "" && !strings.HasPrefix(who, "system:") {
		subject = fmt.Sprintf("- apiGroup: rbac.authorization.k8s.io\n  kind: User\n  name: %q\n", who)
	}
	if subject == "" {
		b.WriteString("# and a RoleBinding of it to the account this connection uses\n")
		return b.String()
	}
	fmt.Fprintf(&b, "---\napiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\nmetadata:\n  name: %s\n  namespace: %s\nroleRef:\n  apiGroup: rbac.authorization.k8s.io\n  kind: Role\n  name: %s\nsubjects:\n%s",
		RoleName, s.Namespace, RoleName, subject)
	return b.String()
}
