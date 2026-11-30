package main

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/nodessh"
)

// The job Node facts (owner-44): package automation's kind, with this
// console's SSH, sessions' settings and clusters.

// wireFactsJob registers the job's kind, with Automation on or off: a job
// left on says why it reads nothing. It comes after Automation and the
// sessions, whose settings say whether SSH is on.
func (w *wiring) wireFactsJob() {
	jobs.Register(automation.FactsJob{
		Engine: w.autoEngine,
		Off: func() string {
			switch {
			case w.autoEngine == nil:
				return "Automation is off on this console (automation.enabled)."
			case w.sshSvc == nil || w.sessionsMgr == nil || !w.sessionsMgr.Config().SSH.Enabled:
				return "Automation runs over SSH, which is off on this console (toolbox.ssh.enabled)."
			}
			return ""
		},
		Targets: factsSource{reach: w.sshSvc.Reach, cluster: func(id string) (factsCluster, bool) { return factsClusterOf(w.manager, id) }}.targets,
		Audit:   w.auditLog,
	}.Kind())
}

// factsCluster is what the job needs to know of a cluster.
type factsCluster struct {
	// ReadOnly is a connection that takes no changes: Automation runs
	// nothing on its nodes.
	ReadOnly bool
	// Listed says the cluster is connected and its nodes are listed, and
	// Node finds one.
	Listed bool
	Node   func(name string) *corev1.Node
}

// factsClusterOf is a connection as the job sees it.
func factsClusterOf(m *clusters.Manager, id string) (factsCluster, bool) {
	conn, ok := m.Conn(id)
	sum, known := m.Summary(id)
	if !ok || !known {
		return factsCluster{}, false
	}
	c := factsCluster{ReadOnly: conn.Spec.Mode != clusters.ModeWrite}
	if nodes, ok := conn.Cluster.(interface{ Node(string) *corev1.Node }); ok && conn.Cluster != nil {
		c.Node, c.Listed = nodes.Node, sum.State == "connected" && sum.Synced
	}
	return c, true
}

// factsSource finds what the job reads.
type factsSource struct {
	reach   func(ctx context.Context, cluster string) ([]nodessh.Reach, error)
	cluster func(id string) (factsCluster, bool)
}

// targets are a cluster's paired nodes and hosts, each with why it is not
// read now: what keeps Automation from it (its pairing, its host key, the
// network policy, a read-only connection), and for a Kubernetes node that
// it is asleep, powered off, not ready or gone. Nothing is contacted.
func (f factsSource) targets(ctx context.Context, id string) ([]automation.FactsTarget, error) {
	c, ok := f.cluster(id)
	if !ok {
		return nil, errors.New("there is no such connection now")
	}
	list, err := f.reach(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("its pairings could not be read: %w", err)
	}
	out := make([]automation.FactsTarget, 0, len(list))
	for _, r := range list {
		t := automation.FactsTarget{Name: r.Name, Skip: r.Why}
		switch {
		case t.Skip != "":
		case c.ReadOnly:
			t.Skip = "this connection is read-only, so Automation runs nothing on its nodes"
		case r.Host:
		case !c.Listed:
			t.Skip = "its cluster is not connected, so whether it is ready is not known"
		default:
			t.Skip = nodeAway(c.Node(r.Name))
		}
		out = append(out, t)
	}
	return out, nil
}

// powerAnnotation is how a power manager says a node is asleep or off.
const powerAnnotation = "nodepower/status"

// nodeAway says why a Kubernetes node is not asked over SSH: gone from
// its cluster, asleep, powered off, or not ready; "" for one that is
// there. A node put to sleep is asleep, not failing, so it is looked at
// before what the kubelet last said.
func nodeAway(n *corev1.Node) string {
	if n == nil {
		return "no longer a node of its cluster"
	}
	switch v := n.Annotations[powerAnnotation]; v {
	case "asleep":
		return "asleep (" + powerAnnotation + ": " + v + ")"
	case "off", "poweredoff", "powered-off":
		return "powered off (" + powerAnnotation + ": " + v + ")"
	}
	for _, t := range n.Spec.Taints {
		if t.Key == "node.cloudprovider.kubernetes.io/shutdown" || t.Key == corev1.TaintNodeOutOfService {
			return "powered off (taint " + t.Key + ")"
		}
	}
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
			return ""
		}
	}
	return "not ready"
}
