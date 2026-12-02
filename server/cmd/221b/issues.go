package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/config"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/roles"
)

// issueLimits are what the issue service fits its records to.
func issueLimits() issues.Limits {
	return issues.Limits{IndexBytes: issues.DefaultIndexBytes, KnownBytes: issues.DefaultKnownBytes, ConfigBytes: issues.DefaultConfigBytes}
}

// openIssues builds the issue service (Phase 12, docs/issues.md): its
// records where moved keeps them, the database, and its records of who
// did what in the console's audit log. A caller that gives no moved (a
// test) keeps the records in memory. inv is the investigator (the report
// triage job, Phase 12); nil finds nothing. The manager's clusters are
// the ones a reporter may say a report is about (CF-64).
func openIssues(cfg config.Config, manager *clusters.Manager, auditLog *audit.Log, inv issues.Investigator, moved func() (kv.Backend, kv.Objects), log *slog.Logger) *issues.Service {
	var backend kv.Backend = &kv.Memory{}
	var cases kv.Objects = &kv.MemoryObjects{}
	if moved != nil {
		backend, cases = moved()
	}
	svc := issues.New(issues.Options{
		Backend: backend,
		Cases:   cases,
		Limits:  issueLimits(),
		Audit: func(a issues.AuditRecord) {
			auditLog.Record(audit.Event{Action: a.Action, Who: audit.Who{Subject: a.Who.ID, Email: a.Who.Email, Name: a.Who.Name}, Target: a.Target, Detail: a.Detail, Outcome: a.Outcome, From: a.From})
		},
		Investigator: inv,
		Clusters: func() []issues.Cluster {
			var out []issues.Cluster
			for _, c := range manager.List() {
				out = append(out, issues.Cluster{ID: c.ID, Name: c.Name})
			}
			return out
		},
		ReportURL: cfg.IssuesReportURL,
		Logger:    log.With("component", "issues"),
	})
	return svc
}

// issueRoles are the chart's issues.reportRoles and issues.operatorRoles.
func issueRoles(cfg config.Config) api.IssueRoles {
	var out api.IssueRoles
	for _, r := range cfg.IssuesReportRoles {
		out.Report = append(out.Report, roles.ID(r))
	}
	for _, r := range cfg.IssuesOperatorRoles {
		out.Operate = append(out.Operate, roles.ID(r))
	}
	return out
}

// wireIssues opens the issue service, which keeps the cases.
func (w *wiring) wireIssues(ctx context.Context) error {
	cfg, log := w.cfg, w.log
	// The issue service (Phase 12, docs/issues.md): reports, known issues
	// and services in the database; its timers run on the leader.
	// Cases replace reports (Phase 12, wave 5, ADR-113): the cases are
	// kept there whether or not people report problems (issues.enabled,
	// which offers the report page and the issue API, issueAPI below).
	var issueSvc, issueAPI *issues.Service
	svc := openIssues(cfg, w.manager, w.auditLog, w.jobsW.investigator(), w.casesInDatabase(ctx), log)
	issueSvc = svc
	w.knownSvc = svc
	w.jobsW.setIssues(issueSvc)
	go issueSvc.Run(ctx, 5*time.Minute, w.activity.Active)
	if cfg.Issues {
		issueAPI = issueSvc
	}
	w.issueSvc, w.issueAPI = issueSvc, issueAPI
	return nil
}

// casesInDatabase keeps the issue service's records in the database
// (Phase 13, DB-52 to DB-54): the index, the known issues and the
// settings as one set of documents at one version, and each case as a
// row of cases with the work on it and its conversation with Sherlock,
// which the case work keeps in the same object.
func (w *wiring) casesInDatabase(ctx context.Context) func() (kv.Backend, kv.Objects) {
	return func() (kv.Backend, kv.Objects) {
		w.inDatabase = append(w.inDatabase, "cases")
		cases := issues.NewCasesPG(w.database, casework.CaseParts())
		set := issues.NewSetPG(w.database)
		// A new case's row is written with the index that numbers it, in
		// one transaction (issues#8, #10).
		cases.Set = set
		keys := map[string]kv.Backend{}
		for key := range set.Members {
			keys[key] = set
		}
		w.issueBackend = keptIn(keys)
		w.seedIssues(ctx, w.issueBackend, cases)
		return w.issueBackend, cases
	}
}
