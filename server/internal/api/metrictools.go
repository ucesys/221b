package api

import (
	"context"
	"errors"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sherlocktools"
)

// The metric tools' store (MX-15): list_metrics and query_metrics ask the
// cluster's metrics source with the console's own account, through the
// metrics client and its limits, and every query is narrowed by promscope
// to what the person asking may see, or the reader identity of an agent
// on its own, exactly as the other tools read as them. The scoper is
// built here from the person's access, apart from the one a person's own
// requests get (Options.MetricsScoper), so that the tools do not wait on
// it; both start from promscope.ForAccess.

// The refusals of the tools' store.
var (
	errNoMetrics     = errors.New("this console reads no metrics")
	errNoReader      = errors.New("there is nobody to read the metrics as: sign-in is on and the tool was given no session")
	errNoAccessCheck = errors.New("what the person asking may see cannot be asked, so no query is sent")
)

// toolMetrics is a cluster's metrics store as the toolbox's reader may
// read it: the person of sess, or the console itself with sign-in off.
func (s *Server) toolMetrics(ctx context.Context, cluster string, sess auth.Session, hasSess bool) (sherlocktools.Metrics, error) {
	m := s.opts.Metrics
	if m == nil {
		return sherlocktools.Metrics{}, errNoMetrics
	}
	if !m.Enabled() {
		return sherlocktools.Metrics{}, metrics.ErrDisabled
	}
	src, _, err := m.Effective(ctx, cluster)
	if err != nil {
		return sherlocktools.Metrics{}, err
	}
	if src.Kind == metrics.KindNone || src.Kind == "" {
		return sherlocktools.Metrics{}, metrics.ErrNoSource
	}
	conn := s.running(cluster)
	if conn.cl == nil {
		return sherlocktools.Metrics{}, errors.New("the connection to this cluster is not running: see the cluster's page")
	}
	sc, err := s.toolScoper(ctx, cluster, conn.cl, src, sess, hasSess)
	if err != nil {
		return sherlocktools.Metrics{}, err
	}
	client, err := m.ClientFor(ctx, src, conn.cfg)
	if err != nil {
		return sherlocktools.Metrics{}, err
	}
	out := sherlocktools.Metrics{Client: client, Scoper: sc, Now: s.opts.Now}
	if t := src.Test; t != nil {
		out.Scrape = time.Duration(t.ScrapeIntervalSeconds) * time.Second
		out.Retention = time.Duration(t.RetentionSeconds) * time.Second
	}
	return out, nil
}

// metricToolStore is how the source's store is laid out, for the scoping:
// the cluster's label on a shared store, and the namespaces whose series
// of nodes and volumes are the exporters' (the source's own, for a proxy
// source, and kube-system, where the kubelet's Service is). A direct
// source names no namespace: only kube-system's are taken for the
// exporters', the safe side, until it says where its exporters run.
func metricToolStore(src metrics.Source) promscope.Store {
	st := promscope.Store{ClusterLabel: src.ClusterLabel, Cluster: src.ClusterValue, Exporters: []string{"kube-system"}}
	if src.Kind == metrics.KindProxy && src.Namespace != "" && src.Namespace != "kube-system" {
		st.Exporters = append(st.Exporters, src.Namespace)
	}
	return st
}

// toolScoper is the Scoper of the toolbox's reader in a cluster. With
// sign-in off it is the console itself, which sees everything (the
// cluster's label still holds); with sign-in on it is the person's
// access, prepared first, and nothing without one.
func (s *Server) toolScoper(ctx context.Context, cluster string, cl Cluster, src metrics.Source, sess auth.Session, hasSess bool) (*promscope.Scoper, error) {
	st := metricToolStore(src)
	if s.opts.Auth == nil {
		return promscope.ForAccess(nil, nil, st)
	}
	if !hasSess {
		return nil, errNoReader
	}
	p := s.opts.Impersonation.personOf(sess.User)
	if s.opts.Access == nil || p.Nobody() {
		return nil, errNoAccessCheck
	}
	a := s.opts.Access.For(cluster, cl, p)
	names := namespaceNames(cl)
	pairs := promscope.Pairs(names)
	if a.Stale(pairs) {
		pctx, cancel := context.WithTimeout(ctx, prepareTimeout)
		_, err := a.Prepare(pctx, pairs, 0)
		cancel()
		if err != nil {
			return nil, errors.New(accessState(err)["error"])
		}
	}
	return promscope.ForAccess(a, names, st)
}

// hidesAppMetrics says whether the metric tools read only the catalogue's
// metrics: the option as it is now.
func (s *Server) hidesAppMetrics(ctx context.Context) bool {
	return s.opts.HideAppMetrics != nil && s.opts.HideAppMetrics(ctx)
}
