package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/sessions"
	"github.com/ucesys/221b/server/internal/timeline"
	"github.com/ucesys/221b/server/internal/watson"
)

// Every attempt to change a cluster, node or host, or to run something on
// one, is in the audit log, one that is refused or fails too (owner-46).
// Who does it records what came of it, with its reason. An attempt that
// ended before anything did (a role that does not allow it, a request that
// is not valid, a card that is gone) is recorded here, with its status
// alone: what was sent may hold a value, and so may words about it.

// attempts are the audit actions of the endpoints, by their route's name.
// The test of docs/approvals.md holds that each endpoint with an approval,
// and each that contacts a machine, has one.
var attempts = map[string]string{
	"toolbox-request": sessions.ActionRequest,
	"toolbox-action":  watson.ActionCommand,
	"watson-submit":   watson.ActionCommand,
	"watson-edit":     watson.ActionCommand,
	"watson-approve":  watson.ActionApprove,
	"watson-discard":  watson.ActionDiscard,
	"watson-stop":     watson.ActionResult,

	"watson-approve-all":     watson.ActionApproveAll,
	"watson-approve-all-end": watson.ActionApproveAll,

	"cases-standing-delete": audit.ActionCardStanding,

	"session-end":    sessions.ActionEnd,
	"session-keep":   sessions.ActionExtend,
	"session-extend": sessions.ActionExtend,

	"app-upgrade":     watson.ActionCommand,
	"app-command-run": ActionAppCommand,

	"monitoring-install": watson.ActionCommand,

	// Adding a timeline to a case is a change to the case (MX-16).
	"timeline-case": timeline.ActionAddToCase,

	"cases-proposal-approve": audit.ActionCardApprove,
	"cases-proposal-reject":  audit.ActionCardReject,
	"cases-proposal-recheck": audit.ActionCardRecheck,
	"cases-proposal-impact":  audit.ActionCardImpact,
	"cases-standing-add":     audit.ActionCardStanding,
	"cases-standing-save":    audit.ActionCardStanding,

	"namespace-create":   ActionNamespaceCreate,
	"metric-source-role": ActionMetricSourceRole,
	"secret-create":      ActionSecretCreate,
	"secret-update":      ActionSecretUpdate,
	"secret-value":       ActionSecretReveal,
	"helm-value":         ActionHelmReveal,
	"app-value":          ActionHelmReveal,

	"automation-submit":             audit.ActionAutomationApprove,
	"automation-approve":            audit.ActionAutomationApprove,
	"automation-revoke":             audit.ActionAutomationApprove,
	"automation-reject":             audit.ActionAutomationApprove,
	"automation-run-start":          audit.ActionAutomationRun,
	"automation-retry":              audit.ActionAutomationRun,
	"automation-cancel":             audit.ActionAutomationRun,
	"automation-waiting-run-decide": audit.ActionAutomationRun,
	"automation-facts-refresh":      audit.ActionAutomationRun,

	"host-add":    audit.ActionHostAdd,
	"host-remove": audit.ActionHostRemove,
	"host-scan":   audit.ActionHostScan,
	"host-trust":  audit.ActionHostTrust,
	"host-pair":   audit.ActionHostPair,
	"hosts-pair":  audit.ActionHostPair,
	"host-check":  audit.ActionHostPair,

	"job-update":  "job.update",
	"job-run":     "job.run",
	"job-rebuild": "job.run",
	"run-cancel":  "job.cancel",

	// A person's Diagnose of an anomaly starts an Alert diagnosis run (MX-42).
	"anomaly-diagnose": "anomaly.diagnose",
}

// Attempts are the routes whose every attempt is recorded, and the action
// each is recorded as.
func Attempts() map[string]string {
	out := make(map[string]string, len(attempts))
	for k, v := range attempts {
		out[k] = v
	}
	return out
}

type attemptKey struct{}

// watchAttempt has the request remember whether what came of it was
// recorded.
func watchAttempt(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), attemptKey{}, &atomic.Bool{}))
}

// recorded says that what came of the request is in the audit log.
func recorded(r *http.Request) {
	if done, ok := r.Context().Value(attemptKey{}).(*atomic.Bool); ok {
		done.Store(true)
	}
}

// recordAttempt records an attempt that ended with code and was not
// recorded by whoever ended it.
func (s *Server) recordAttempt(r *http.Request, route string, code int) {
	action, watched := attempts[route]
	done, ok := r.Context().Value(attemptKey{}).(*atomic.Bool)
	if !watched || !ok || done.Load() || code < http.StatusBadRequest {
		return
	}
	outcome := audit.OutcomeFailed
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		outcome = audit.OutcomeDenied
	}
	// The endpoint with what its path names, as it was asked for.
	target := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	if rest, ok := strings.CutPrefix(target, "clusters/"+r.PathValue("cluster")+"/"); ok && r.PathValue("cluster") != "" {
		target = rest
	}
	if len(target) > 200 {
		target = target[:200]
	}
	s.recordOn(r, outcome, action, target, fmt.Sprintf("the request ended with status %d, and nothing was done", code))
}
