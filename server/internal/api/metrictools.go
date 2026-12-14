package api

import (
	"context"
	"errors"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sherlocktools"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/timeline"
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

// --- The tools that explain (Phase 14 M3, MX-15) ---
//
// describe_metric, find_changes, compare_peers, correlate_metrics,
// backtest_signature and incident_timeline ask the store through the
// same Scoper (toolMetrics). What they need beyond it is given here, for
// the same reader: who may see which object, from the same review of
// their access the Scoper is built from (a node needs list nodes, the
// cluster as a whole list pods everywhere, anything else its namespace),
// the profiles, the statistics, the timeline and the signatures.

// Observations are what Phase 14 M3 explains with: the anomalies and
// trends Lestrade raises, the series' profiles, the statistics, the
// timeline and the backtest. Each nil part leaves what needs it out: the
// Anomalies tab lists no anomaly or trend, and a tool says the part is
// not wired.
type Observations struct {
	// Anomalies are the anomalies and trends (lestrade's store).
	Anomalies lestrade.AnomalyStore
	// Profiles are the series' profiles, and Catalogue the curated
	// catalogue (profiles).
	Profiles  profiles.Reader
	Catalogue profiles.CatalogueFunc
	// The statistics (stats).
	Classify     stats.ClassifyFunc
	Tests        map[string]stats.TestFunc
	RankChanges  stats.RankChangesFunc
	ComparePeers stats.ComparePeersFunc
	Correlate    stats.CorrelateFunc
	// Timeline builds the incident timeline (timeline).
	Timeline timeline.Builder
	// Backtest replays a signature for backtest_signature, which saves
	// nothing; nil is firetest.Backtest.
	Backtest firetest.BacktestFunc
	// ReachFrom is the oldest moment a cluster's store holds data of, and
	// whether that is known; nil goes by the source's last test.
	ReachFrom func(ctx context.Context, cluster string) (time.Time, bool)
}

// toolObserve is what the explaining tools need beyond the store, for the
// toolbox's reader in a cluster.
func (s *Server) toolObserve(ctx context.Context, cluster string, sess auth.Session, hasSess bool) (*sherlocktools.Observe, error) {
	may, err := s.toolMay(ctx, cluster, sess, hasSess)
	if err != nil {
		return nil, err
	}
	ob := s.opts.Observations
	o := &sherlocktools.Observe{May: may, Profiles: ob.Profiles, Catalogue: ob.Catalogue, Classify: ob.Classify, Tests: ob.Tests,
		RankChanges: ob.RankChanges, ComparePeers: ob.ComparePeers, Correlate: ob.Correlate, Timeline: ob.Timeline, Backtest: ob.Backtest}
	if o.Backtest == nil {
		o.Backtest = firetest.Backtest
	}
	if s.opts.Signatures != nil {
		o.Signature = s.toolSignature
	}
	if ob.ReachFrom != nil {
		o.ReachFrom = func(ctx context.Context) (time.Time, bool) { return ob.ReachFrom(ctx, cluster) }
	}
	return o, nil
}

// toolMay says which objects the toolbox's reader may see in a cluster:
// with sign-in off the console itself sees all; otherwise their access,
// prepared as MetricsScoperFor prepares it (pods across the cluster,
// nodes, persistent volumes and pods in each namespace).
func (s *Server) toolMay(ctx context.Context, cluster string, sess auth.Session, hasSess bool) (func(firetest.Object) bool, error) {
	if s.signInOff() {
		return func(firetest.Object) bool { return true }, nil
	}
	if !hasSess {
		return nil, errNoReader
	}
	p := s.opts.Impersonation.personOf(sess.User)
	if s.opts.Access == nil || p.Nobody() {
		return nil, errNoAccessCheck
	}
	cl := s.clusterOf(cluster)
	if cl == nil {
		return nil, errors.New("the connection to this cluster is not running: see the cluster's page")
	}
	a := s.opts.Access.For(cluster, cl, p)
	pairs := promscope.Pairs(namespaceNames(cl))
	if a.Stale(pairs) {
		pctx, cancel := context.WithTimeout(ctx, prepareTimeout)
		_, err := a.Prepare(pctx, pairs, 0)
		cancel()
		if err != nil {
			return nil, errors.New(accessState(err)["error"])
		}
	}
	return func(o firetest.Object) bool { return mayObject(a, o) }, nil
}

// mayObject says whether an access sees an object, as the scoping of the
// store reads its families: a node is list nodes, the cluster as a whole
// list pods everywhere, anything else pods in its namespace.
func mayObject(a interface {
	Cluster(resource string) bool
	AllowNamespace(namespace string) bool
}, o firetest.Object) bool {
	switch {
	case o.Kind == "Node":
		return a.Cluster("nodes")
	case o.Kind == "Cluster" || o.Namespace == "":
		return a.Cluster("pods")
	}
	return a.Cluster("pods") || a.AllowNamespace(o.Namespace)
}

// toolSignature is a signature by its check name, for backtest_signature:
// everyone signed in reads the signatures (M2).
func (s *Server) toolSignature(ctx context.Context, check string) (sherlocktools.Signature, bool, error) {
	list, err := s.opts.Signatures.Store().List(ctx)
	if err != nil {
		return sherlocktools.Signature{}, false, err
	}
	for _, e := range list {
		if e.Signature.Check != check {
			continue
		}
		v := e.Newest()
		live := e.Signature.State == signatures.StateLive
		if inEffect, ok := e.InEffect(); live && ok && inEffect.Metric != v.Metric {
			// Only the version in effect is live.
			live = false
		}
		return sherlocktools.Signature{Check: e.Signature.Check, Title: v.Title, State: e.Signature.State, Version: v.Number, Spec: v.Spec(), Within: v.Within, Live: live}, true, nil
	}
	return sherlocktools.Signature{}, false, nil
}
