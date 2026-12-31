package main

import (
	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/imagecheck"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/ui"
	"github.com/ucesys/221b/server/internal/version"
)

// The console's HTTP API.

// wireAPI makes the console's HTTP handler of everything opened before.
func (w *wiring) wireAPI() error {
	cfg, authCfg := w.cfg, w.authCfg
	rolePrefixes := authCfg.Prefixes
	if def := roles.DefaultPrefixes(); rolePrefixes.Local == "" || rolePrefixes.LDAP == "" {
		if rolePrefixes.Local == "" {
			rolePrefixes.Local = def.Local
		}
		if rolePrefixes.LDAP == "" {
			rolePrefixes.LDAP = def.LDAP
		}
	}
	proxies, err := auth.ParseProxies(cfg.TrustedProxies)
	if err != nil {
		return err
	}
	// Newer images (HA-21, ADR-154): the leader asks the registries,
	// anonymously, in the background.
	images := imagecheck.New(imagecheck.Options{
		Client: &imagecheck.Client{UserAgent: "221B/" + version.String()},
		Active: w.activity.Active,
		Logger: w.log.With("component", "imagecheck"),
	})
	// The detection's thresholds are in All options, and on their page,
	// with the watch or without (MX-60 to MX-65).
	w.addDetectionOptions()
	handler := api.New(api.Options{
		SSH:                     w.sshSvc,
		KV:                      w.spendBackend,
		Version:                 version.String(),
		Watson:                  w.watsonSvc,
		Apps:                    w.appStore,
		SelfRelease:             apps.ParseSelfRelease(clusters.LocalID, cfg.SelfRelease),
		Repos:                   w.helmRepos, // Helm repositories (Phase 12, wave 5)
		Credentials:             w.creds,     // Administration › Credentials (0.12.1)
		ImageChecks:             images,
		HideHelmSettings:        w.hideHelmSettings(),
		HideAppMetrics:          w.hideAppMetrics(), // Observability (Phase 14, MX-08)
		SecretsReveal:           cfg.SecretsRead && cfg.SecretsReveal,
		Sessions:                w.sessionsMgr,
		SessionRecords:          w.sessionRecords,
		Automation:              w.autoEngine,
		AutomationStore:         w.autoStore,
		TwoPerson:               w.twoPerson,
		Hosts:                   w.sshSvc,
		Backup:                  backup.Default,
		BackupS3:                w.backups,
		Issues:                  w.issueAPI,
		IssueRoles:              issueRoles(cfg),
		Jobs:                    w.jobsW.svc,
		Knowledge:               w.knowledgeSvc,
		Fixes:                   w.fixesSvc,
		Lessons:                 w.lessonsSvc,   // Findings, exceptions and RCAs (Phase 12)
		Cards:                   w.cardStore,    // Watson cards (Phase 12)
		CardRoles:               cardRoles(cfg), // Watson cards (Phase 12)
		Casework:                w.caseSvc,      // Case work (Phase 12)
		Mail:                    w.mailSvc,      // Settings › Email (EM-01)
		Metrics:                 w.metricsSvc,   // Observability (Phase 14)
		EarlyWarnings:           w.earlyWarnings,
		Profiles:                w.profilesAPI(), // what Lestrade watches (Phase 14 M3)
		ProfileLimits:           w.profileLimits(),
		Signatures:              w.signatures, // Observability › Signatures (Phase 14 M2)
		Learning:                w.learning,   // what the completed cases taught (Phase 14 M4)
		Sherlock:                w.sherlockSvc,
		SherlockKeys:            w.keys,
		AI:                      w.aiSvc.Service,
		SherlockDefaultURL:      cfg.SherlockAPIURL,
		SherlockProviderLocked:  cfg.SherlockLockProvider,
		SherlockDefaultProvider: w.chartProvider,
		Store:                   w.store,
		Cluster:                 w.cluster,
		Settings:                w.shared,
		Options:                 w.options(),
		GeneralOptions:          w.generalOptions,
		Clusters:                w.manager,
		AlertHistory:            w.alertHistoryAPI(), // the history of alerts (MX-35)
		AlertHistoryDays:        w.alertHistoryDays,
		Anomalies:               w.anomaliesAPI(), // Observability › Anomalies (Phase 14 M2)
		Timeline:                w.timelineAPI(),  // Observability › Timeline (Phase 14 M3)
		Observations:            w.observationsAPI(),
		Auth:                    w.authSvc,
		Audit:                   w.auditLog,
		Access:                  w.people,
		Impersonation:           api.Impersonation{UserPrefix: cfg.ImpersonateUserPrefix, GroupPrefix: cfg.ImpersonateGroupPrefix},
		Roles:                   api.RolesOptions{Templates: w.authFile.RoleTemplates(), Secrets: cfg.SecretsRead, Exec: w.authFile.Templates.AdminExec, Enforce: w.authFile.RBACEnforce, Prefixes: rolePrefixes, Bindings: w.authFile.Bindings},
		HTTPSRedirect:           cfg.HTTPSRedirect,
		Leader:                  w.elector,
		Active:                  w.activity.Active,
		Standby:                 w.activity.Standby,
		Proxies:                 proxies,
		ProxyToken:              cfg.ProxyToken,
		Ready:                   func() bool { return w.cluster.Ready() && w.store.Built() },
		UI:                      ui.Handler(),
		Logger:                  w.log.With("component", "http"),
		AllowedHosts:            cfg.AllowedHosts,
		Gauges:                  w.gauges,
		Database:                w.databaseState,
		OnNotice:                w.database.Subscribe, // what waits for approval, told at once (IN-13)
	})
	w.handler = handler
	return nil
}
