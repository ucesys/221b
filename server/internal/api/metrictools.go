package api

import (
	"context"
	"errors"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sherlocktools"
)

// The metric tools' store (MX-15): list_metrics and query_metrics ask the
// cluster's metrics source with the console's own account, through the
// metrics client and its limits, and every query is narrowed by promscope
// to what the person asking may see, or the reader identity of an agent
// on its own, exactly as the other tools read as them, with the Scoper a
// person's own requests get (MetricsScoperFor).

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
	sc, err := s.toolScoper(ctx, cluster, src, sess, hasSess)
	if err != nil {
		return sherlocktools.Metrics{}, err
	}
	client, err := m.ClientFor(ctx, src, conn.cfg)
	if err != nil {
		return sherlocktools.Metrics{}, err
	}
	out := sherlocktools.Metrics{Client: client, Scoper: sc, Now: s.opts.Now, Reach: client.Reach(ctx, src.Test)}
	if t := src.Test; t != nil {
		out.Scrape = time.Duration(t.ScrapeIntervalSeconds) * time.Second
		out.Retention = time.Duration(t.RetentionSeconds) * time.Second
	}
	return out, nil
}

// toolScoper is the Scoper of the toolbox's reader in a cluster. With
// sign-in off it is the console itself, which sees everything (the
// cluster's label still holds); with sign-in on it is the person's
// access, and nothing without a session or a person to read as. The
// Scoper is MetricsScoperFor's, the one a person's own requests get, so
// that the store is seen the same way (the exporters' namespaces among
// it) whoever asks.
func (s *Server) toolScoper(ctx context.Context, cluster string, src metrics.Source, sess auth.Session, hasSess bool) (*promscope.Scoper, error) {
	// Sign-in off: the console itself, as the drawers read. The console
	// still has its sign-in service then, which gives everyone the
	// anonymous session, and keeps no cache of what each person may see.
	if s.signInOff() {
		return s.MetricsScoperFor(ctx, cluster, kube.Person{}, src)
	}
	if !hasSess {
		return nil, errNoReader
	}
	p := s.opts.Impersonation.personOf(sess.User)
	if s.opts.Access == nil || p.Nobody() {
		return nil, errNoAccessCheck
	}
	return s.MetricsScoperFor(ctx, cluster, p, src)
}

// signInOff says whether sign-in is off: no sign-in service, or one in
// mode none, which gives every request the anonymous session.
func (s *Server) signInOff() bool {
	if s.opts.Auth == nil {
		return true
	}
	m, ok := s.opts.Auth.(interface{ Mode() auth.Mode })
	return ok && m.Mode() == auth.ModeNone
}

// hidesAppMetrics says whether the metric tools read only the catalogue's
// metrics: the option as it is now.
func (s *Server) hidesAppMetrics(ctx context.Context) bool {
	return s.opts.HideAppMetrics != nil && s.opts.HideAppMetrics(ctx)
}
