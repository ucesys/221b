package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/config"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/leader"
	"github.com/ucesys/221b/server/internal/live"
)

// The clusters: the one the console was started against, and the
// connections to the others.

// wireLocalCluster connects to the cluster the console was started
// against, with its store of what the tabs show.
func (w *wiring) wireLocalCluster() error {
	cfg, log := w.cfg, w.log
	cluster, err := kube.New(w.restCfg, kube.Options{
		Name:           cfg.ClusterName,
		Mode:           w.mode,
		HealthInterval: cfg.HealthInterval,
		KubeletStats:   cfg.KubeletStats,
		SecretsRead:    cfg.SecretsRead,
		// The monitors that honour labels, read while metrics are on
		// (the chart grants their reading with metrics.enabled).
		Monitors: cfg.MetricsEnabled,
		Protobuf: w.mode != kube.ModeURL,
		Logger:   log.With("component", "cluster"),
	})
	if err != nil {
		return err
	}
	// What this replica does with the clusters (ADR-70): the leader reads
	// them; the others keep their watches warm, or none, and poll nothing.
	activity := leader.NewActivity(cfg.WarmStandby)
	store := live.New(cluster, live.Options{Refresh: cfg.Refresh, Logger: log.With("component", "store"), Cluster: clusters.LocalID, Active: activity.Active})
	cluster.OnChange(store.Notify)
	w.cluster, w.activity, w.store = cluster, activity, store
	return nil
}

// wireClusters opens the connections to the clusters, the local one
// among them, and the Helm applications kept beside them.
func (w *wiring) wireClusters(ctx context.Context) error {
	cfg, log := w.cfg, w.log
	// The other clusters (P3-04 to P3-09): each connection is a row of the
	// database, and its credential is a Secret in the console's own
	// namespace (DB-64), named after the release; nothing is kept in
	// memory in their place (DB-97). The cluster the console was started
	// against is the connection "local".
	var connStore clusters.Store
	// The Helm applications (Phase 10) are kept beside the connections.
	var appStore apps.Store
	if cfg.ConnectionsSecrets == "" {
		return errNoRelease
	}
	{
		ns, prefix, ok := strings.Cut(cfg.ConnectionsSecrets, "/")
		if !ok || ns == "" || prefix == "" {
			return fmt.Errorf("the release's Secrets must be namespace/prefix, got %q", cfg.ConnectionsSecrets)
		}
		ss, err := clusters.NewSecretStore(w.restCfg, ns, prefix, map[string]string{"app.kubernetes.io/name": "221b", "app.kubernetes.io/instance": prefix, "app.kubernetes.io/managed-by": "221b"})
		if err != nil {
			return err
		}
		connStore = w.connections(ctx, ss)
		as, err := apps.NewSecretStore(w.restCfg, ns, prefix)
		if err != nil {
			return err
		}
		appStore = w.applications(ctx, as)
	}
	manager := clusters.New(connStore, clusters.Options{Refresh: cfg.Refresh, HealthInterval: cfg.HealthInterval, KubeletStats: cfg.KubeletStats, SecretsRead: cfg.SecretsRead, Monitors: cfg.MetricsEnabled, Logger: log.With("component", "clusters"), Activity: w.activity})
	// SetLocal runs the local cluster's watches, pollers and store as the
	// role says, like every other connection's.
	if err := manager.SetLocal(ctx, localSpec(cfg, w.restCfg, w.mode), w.cluster, w.store); err != nil {
		return fmt.Errorf("local connection: %w", err)
	}
	if _, ok := connStore.(*clusters.PGStore); ok {
		// What another replica saves or removes is here at once; the sync
		// every few seconds stays, so nothing depends on the notice.
		w.database.Subscribe(clusters.Topic, manager.SyncSoon)
	}
	w.appStore, w.manager = appStore, manager
	return nil
}

// connections is where the cluster connections are kept: each is a row
// of clusters (DB-64) and its Secret holds its credential alone.
func (w *wiring) connections(ctx context.Context, secrets *clusters.SecretStore) clusters.Store {
	log := w.dbLog()
	connLog := log
	if w.log != nil {
		connLog = w.log.With("component", "clusters")
	}
	store := clusters.NewPGStore(w.database, secrets, connLog)
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// The two halves that do not go together, said once at the start: a
	// database restored to an earlier time, or a write cut short. Nothing
	// is removed on that guess.
	if noSecret, noRow, err := store.Unmatched(cctx); err != nil {
		log.Warn("the connections in the database and their Secrets could not be compared", "err", err)
	} else if len(noSecret) > 0 || len(noRow) > 0 {
		log.Warn("the connections in the database and their Secrets do not match: a connection without its Secret has nothing to sign in with until it is edited and given a credential, and a Secret without a connection is kept and never read",
			"connections_without_secret", noSecret, "secrets_without_connection", noRow)
	}
	return store
}

// applications is where the applications are kept: their records are
// rows (DB-62) and only their values, parameters and commands' parameters
// stay in their Secrets.
func (w *wiring) applications(ctx context.Context, secrets *apps.SecretStore) apps.Store {
	log := w.dbLog()
	appLog := log
	if w.log != nil {
		appLog = w.log.With("component", "applications")
	}
	store := apps.NewPGStore(w.database, secrets, appLog)
	// The two halves that do not go together, said once at the start: a
	// database restored to an earlier time, or a write cut short. Nothing
	// is removed on that guess.
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// A Secret that holds nothing secret and no token, as a console before
	// step 0051 made for every application, is deleted: that is certain.
	// A Secret that is not there is only said, below.
	if n, err := store.DropEmptySecrets(cctx); err != nil {
		log.Warn("the application Secrets that hold nothing could not all be deleted; the next start tries again", "deleted", n, "err", err)
	} else if n > 0 {
		log.Info("application Secrets that held nothing secret were deleted: their applications have nothing to keep in one", "deleted", n)
	}
	if noSecret, noRow, err := store.Unmatched(cctx); err != nil {
		log.Warn("the applications in the database and their Secrets could not be compared", "err", err)
	} else if len(noSecret) > 0 || len(noRow) > 0 {
		log.Warn("the applications in the database and their Secrets do not match: an application without its Secret reads with no values until it is saved again, and a Secret without an application is kept and never read",
			"applications_without_secret", noSecret, "secrets_without_application", noRow)
	}
	return store
}

// localSpec describes the cluster the console was started against as a
// connection: its address and how the console signs in, for the cluster
// page; it is not editable beyond its name, environment and description.
func localSpec(cfg config.Config, restCfg *rest.Config, mode kube.Mode) clusters.Spec {
	spec := clusters.Spec{Name: cfg.ClusterName, Env: clusters.EnvOther, Server: restCfg.Host, Mode: cfg.LocalMode}
	switch mode {
	case kube.ModeInCluster:
		spec.Auth = clusters.AuthInCluster
		spec.Description = "The cluster the console runs in."
	case kube.ModeKubeconfig:
		spec.Auth = clusters.AuthKubeconfig
		spec.Cred = clusters.CredInfo{Context: cfg.Context}
	default:
		spec.Auth = clusters.AuthNone
	}
	switch {
	case len(restCfg.TLSClientConfig.CAData) > 0, restCfg.TLSClientConfig.CAFile != "":
		spec.CA = clusters.CAPEM
	case restCfg.TLSClientConfig.Insecure:
		spec.CA = clusters.CASkip
	default:
		spec.CA = clusters.CASystem
	}
	return spec
}
