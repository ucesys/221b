package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/watson"
)

// --- Apply through Watson: the Role a metrics source needs (Phase 14, MX-02) ---
//
// Where a connected cluster has a Prometheus and only the permission is
// missing, the source's dialog offers one Watson card that makes the Role
// and RoleBinding of its manifest: get on services/proxy for the one
// Service, bound to the account the connection signs in as. The console
// cannot grant itself a right: the card is made with the rights of the
// person who approves it, and follows the connection's mode and the role
// check like every card. It is not offered where metrics are off in the
// chart, nor on the console's own cluster, where the chart's
// metrics.source grants it, nor where the connection takes no change; the
// manifest is there to copy.

// ActionMetricSourceRole is the audit action of the card's run.
const ActionMetricSourceRole = "metrics.source.role"

// applyRefusal says why the dialog may not apply the Role through Watson
// on a cluster, or "": the chart's values and the connection decide.
func (s *Server) applyRefusal(r *http.Request, c clusters.Summary) string {
	run := s.running(c.ID)
	switch {
	case s.opts.Metrics == nil || !s.opts.Metrics.Enabled():
		return "Metrics are off in the chart (metrics.enabled), so the console grants nothing for them."
	case c.Local:
		return "On its own cluster the console's Role comes from the chart: set metrics.source (namespace, service and port) in its values and upgrade the release."
	case s.opts.Watson == nil:
		return "Watson is not part of this console: apply the manifest by hand."
	case run.cl == nil || run.cfg == nil:
		return "The connection to " + c.Name + " is not running: see its cluster page."
	}
	if why, _ := s.writeRefusal(r, c.ID, run); why != "" {
		return why
	}
	if metrics.Subject(accountOf(c)) == nil {
		return upperFirst(metrics.ErrNoSubject.Error()) + "."
	}
	return ""
}

// accountOf is the account a connection signs in as: as its last test
// found it, else as its credential says.
func accountOf(c clusters.Summary) string {
	if c.LastTest != nil && c.LastTest.Who != "" {
		return c.LastTest.Who
	}
	return c.Cred.Who
}

// postMetricSourceRole asks Watson for the card that applies the Role: of
// the source in the body (the dialog's), or of the cluster's own.
func (s *Server) postMetricSourceRole(w http.ResponseWriter, r *http.Request) {
	if !s.mayEditMetricSources(w, r) {
		return
	}
	cluster := r.PathValue("cluster")
	c, ok := s.metricCluster(cluster)
	if !ok {
		jsonError(w, http.StatusNotFound, fmt.Sprintf("no cluster %q", cluster))
		return
	}
	if why := s.applyRefusal(r, c); why != "" {
		jsonError(w, http.StatusConflict, why)
		return
	}
	in, given, ok := s.readMetricSource(w, r, cluster, true)
	if !ok {
		return
	}
	src := in.Source
	if !given {
		saved, _, err := s.opts.Metrics.Effective(r.Context(), cluster)
		if err != nil {
			jsonError(w, http.StatusBadGateway, err.Error())
			return
		}
		src = saved
	}
	if src.Kind != metrics.KindProxy {
		jsonError(w, http.StatusBadRequest, "only a source read through the API server needs a Role")
		return
	}
	if cl := s.clusterOf(cluster); cl == nil || cl.Object("services", src.Namespace, src.Service) == nil {
		jsonError(w, http.StatusConflict, fmt.Sprintf("there is no Service %s in the namespace %s: the Role is for a Prometheus that is there", src.Service, src.Namespace))
		return
	}
	req := watson.MetricsRoleRequest{Namespace: src.Namespace, Service: src.Service, Port: src.Port, Subject: accountOf(c)}
	s.askCard(w, r, watson.ActionCard{Kind: watson.KindMetricsRole, Needs: watson.NeedsSuperAdmin,
		Summary: fmt.Sprintf("let the console get services/proxy for %s in %s", metrics.ProxyResourceName(src.Service, src.Port), src.Namespace),
		Request: req}, nil, "Administration › Observability")
}

// metricsRoleObjects are the card's Role and RoleBinding.
func metricsRoleObjects(req watson.MetricsRoleRequest) (*rbacv1.Role, *rbacv1.RoleBinding, error) {
	return metrics.RoleObjects(metrics.Source{Cluster: "card", Kind: metrics.KindProxy, Namespace: req.Namespace, Service: req.Service, Port: req.Port}, req.Subject)
}

// metricsRoleState is whether the Service is still there, and the Role and
// RoleBinding as the cache has them, through which connection.
func (s *Server) metricsRoleState(_ context.Context, cl watson.Cluster, it watson.Item) (string, error) {
	req, err := asRequested[watson.MetricsRoleRequest](it)
	if err != nil {
		return "", err
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return "", err
	}
	if run.cl.Object("services", req.Namespace, req.Service) == nil {
		return "", watson.Changed(fmt.Sprintf("there is no Service %s in %s now.", req.Service, req.Namespace))
	}
	version := func(kind string) string {
		if o, ok := run.cl.Object(kind, req.Namespace, metrics.RoleName).(metav1.Object); ok && o != nil {
			return o.GetResourceVersion()
		}
		return "absent"
	}
	return strings.Join([]string{connOf(run), version("roles"), version("rolebindings")}, "\x00"), nil
}

func (s *Server) planMetricsRole(ctx context.Context, cl watson.Cluster, it watson.Item, _ watson.Values) watson.ActionPlan {
	req, err := asRequested[watson.MetricsRoleRequest](it)
	if err != nil {
		return unplanned(err)
	}
	role, binding, err := metricsRoleObjects(req)
	if err != nil {
		return unplanned(err)
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return unplanned(err)
	}
	state, err := s.metricsRoleState(ctx, cl, it)
	if err != nil {
		return unplanned(err)
	}
	name := metrics.ProxyResourceName(req.Service, req.Port)
	p := watson.ActionPlan{Targets: []string{"role/" + req.Namespace + "/" + metrics.RoleName, "rolebinding/" + req.Namespace + "/" + metrics.RoleName},
		What: "the Role and RoleBinding " + metrics.RoleName + " in " + req.Namespace, State: state, Of: connOf(run),
		Impact: []string{
			fmt.Sprintf("Lets the account this connection signs in as (%s) get services/proxy for %s in %s: the one right a metrics source needs.", req.Subject, name, req.Namespace),
			"Made as the person who approves it. Where a Role and RoleBinding " + metrics.RoleName + " are there already, this right and this account are added to them; what they hold stays, and each account of the RoleBinding has every right of the Role.",
		},
		Object: metrics.Manifest(metrics.Source{Kind: metrics.KindProxy, Namespace: req.Namespace, Service: req.Service, Port: req.Port}, req.Subject)}
	if err := run.cl.ApplyMetricsRole(ctx, it.Requester.Person, role, binding, true); err != nil {
		p.DryRun, p.DryRunExit = []watson.Line{{K: "err", T: err.Error()}}, 1
		if apierrors.IsForbidden(err) {
			p.DryRunNote = "This is what Kubernetes says to " + it.Requester.Name + "; it asks again for whoever approves."
		}
		return p
	}
	p.DryRun = []watson.Line{{K: "out", T: "role.rbac.authorization.k8s.io/" + metrics.RoleName + " applied (server dry run)"}, {K: "out", T: "rolebinding.rbac.authorization.k8s.io/" + metrics.RoleName + " applied (server dry run)"}}
	return p
}

func (s *Server) runMetricsRole(ctx context.Context, cl watson.Cluster, it watson.Item, by watson.Who, _ watson.Values, say func(kind, text string)) error {
	req, err := asRequested[watson.MetricsRoleRequest](it)
	if err != nil {
		return err
	}
	target := req.Namespace + "/" + metrics.ProxyResourceName(req.Service, req.Port)
	detail := fmt.Sprintf("subject=%q", req.Subject)
	role, binding, err := metricsRoleObjects(req)
	var run conn
	if err == nil {
		run, err = s.cardConn(cl, it)
	}
	if err == nil {
		err = run.cl.ApplyMetricsRole(ctx, by.Person, role, binding, false)
	}
	if err != nil {
		s.recordCard(it, by, cardOutcome(err), ActionMetricSourceRole, target, detail+fmt.Sprintf(" reason=%q", err.Error()))
		return err
	}
	s.recordCard(it, by, audit.OutcomeOK, ActionMetricSourceRole, target, detail)
	run.expectWrite()
	say("out", "role.rbac.authorization.k8s.io/"+metrics.RoleName+" applied")
	say("out", "rolebinding.rbac.authorization.k8s.io/"+metrics.RoleName+" applied")
	say("info", "Test the source again: its access step should pass now.")
	return nil
}
