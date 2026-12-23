package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/promscope"
)

// --- Who may see what of a cluster's metrics (Phase 14, MX-06) ---
//
// The console's own account asks the store, which knows nothing of
// Kubernetes' roles, so every query a person asks is narrowed first to
// what that person may see in the cluster (promscope): their namespaces,
// the families of series that describe the cluster tied to a right they
// have (list nodes, list persistent volumes, list pods everywhere), and
// the cluster's label on a store several clusters share. Nobody (sign-in
// off) is the console itself, which sees everything; the cluster's label
// still holds for it. What the person may see is asked of Kubernetes
// (SubjectAccessReviews the console makes), as for every other read, and
// a review that cannot be made refuses the query rather than guess.

// MetricsRefusal is why no query of a person's can be narrowed in a
// cluster, and so none is sent: Status is the HTTP status that says it.
type MetricsRefusal struct {
	Status  int
	Message string
}

func (e *MetricsRefusal) Error() string { return e.Message }

// metricsScoper is the Scoper of the request's person in a cluster, for
// the cluster's source in effect: Options.MetricsScoper when a test sets
// it, else MetricsScoperFor.
func (s *Server) metricsScoper(r *http.Request, cluster string) (metrics.Scoper, error) {
	if s.opts.MetricsScoper != nil {
		return s.opts.MetricsScoper(r, cluster)
	}
	if s.opts.Metrics == nil {
		return nil, &MetricsRefusal{Status: http.StatusNotFound, Message: "this console reads no metrics"}
	}
	src, _, err := s.opts.Metrics.Effective(r.Context(), cluster)
	if err != nil {
		return nil, &MetricsRefusal{Status: http.StatusBadGateway, Message: "the cluster's metrics source cannot be read: " + err.Error()}
	}
	return asScoper(s.MetricsScoperFor(r.Context(), cluster, s.person(r), src))
}

// asScoper keeps a nil Scoper nil as the interface.
func asScoper(sc *promscope.Scoper, err error) (metrics.Scoper, error) {
	if err != nil {
		return nil, err
	}
	return sc, nil
}

// metricsScoperOf is the request's person's Scoper for a source that may
// not be saved yet (the source's test): its own cluster label holds.
func (s *Server) metricsScoperOf(r *http.Request, cluster string, src metrics.Source) (metrics.Scoper, error) {
	if s.opts.MetricsScoper != nil {
		return s.opts.MetricsScoper(r, cluster)
	}
	return asScoper(s.MetricsScoperFor(r.Context(), cluster, s.person(r), src))
}

// MetricsScoperFor is the Scoper of a person or an identity in a cluster,
// for the store src reads from: the metric tools of Sherlock and the
// agents build theirs with it, for the person who asks or the reader
// identity (kube.Person{} is the console itself, which sees everything).
// The cluster's connection must be running, for its namespaces and the
// reviews of what the person may see are its own; a review that cannot be
// made refuses (a *MetricsRefusal says how).
func (s *Server) MetricsScoperFor(ctx context.Context, cluster string, p kube.Person, src metrics.Source) (*promscope.Scoper, error) {
	cl := s.clusterOf(cluster)
	if cl == nil {
		return nil, &MetricsRefusal{Status: http.StatusServiceUnavailable,
			Message: "the connection to " + strconv.Quote(cluster) + " is not running, so what you may see of its metrics cannot be asked; see its cluster page"}
	}
	st := metricsStoreOf(cl, src)
	if p.Nobody() || s.opts.Access == nil {
		sc, err := promscope.ForAccess(nil, nil, st)
		return sc, scopeErr(err)
	}
	namespaces := namespaceNames(cl)
	a := s.opts.Access.For(cluster, cl, p)
	pairs := promscope.Pairs(namespaces)
	if a.Stale(pairs) {
		pctx, cancel := context.WithTimeout(ctx, prepareTimeout)
		_, err := a.Prepare(pctx, pairs, 0)
		cancel()
		if err != nil {
			s.opts.Logger.Warn("asking what a person may see of the metrics failed", "cluster", cluster, "user", p.User, "err", err)
			return nil, &MetricsRefusal{Status: http.StatusBadGateway, Message: accessState(err)["error"]}
		}
	}
	sc, err := promscope.ForAccess(a, namespaces, st)
	return sc, scopeErr(err)
}

func scopeErr(err error) error {
	if err == nil {
		return nil
	}
	return &MetricsRefusal{Status: http.StatusBadGateway, Message: "the metrics source cannot be narrowed to you: " + err.Error()}
}

// metricsStoreOf is how the scoping sees a source's store: the cluster's
// label on a shared store, and the namespaces of the exporters whose
// series of nodes and volumes carry them. Those are kube-system, where
// the kubelet's Service is, and the stack's own namespace: a proxy
// source's. A direct source names no namespace, so it is where the
// console finds a Prometheus in the cluster, as detection does; a central
// store reached directly is fed by a Prometheus or an agent of the
// cluster's own, whose exporters run beside it.
func metricsStoreOf(cl Cluster, src metrics.Source) promscope.Store {
	st := promscope.Store{ClusterLabel: src.ClusterLabel, Cluster: src.ClusterValue, Exporters: []string{"kube-system"}}
	switch src.Kind {
	case metrics.KindProxy:
		st.Exporters = append(st.Exporters, src.Namespace)
	case metrics.KindDirect:
		for _, m := range platform.DetectMetrics(cl) {
			st.Exporters = append(st.Exporters, m.Namespace)
		}
	}
	slices.Sort(st.Exporters)
	st.Exporters = slices.Compact(st.Exporters)
	return st
}

// metricsRefusalOf answers a scoper's refusal; false for another error.
func metricsRefusalOf(err error) (*MetricsRefusal, bool) {
	var mr *MetricsRefusal
	return mr, errors.As(err, &mr)
}
