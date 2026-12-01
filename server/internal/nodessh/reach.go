package nodessh

import (
	"context"
	"net/netip"
)

// WhyNot says why Automation makes no connection to a node, or to a host
// outside Kubernetes (h), as its pairing (p, nil for none) and this
// console's authority's fingerprint stand; "" when it may. The fleets, the
// node's drawer and the job Node facts say the same (owner-44).
func WhyNot(h *Host, p *Pairing, authority string) string {
	switch {
	case h != nil && h.KeyRestored():
		return "its host key came back from a backup and waits for an approval: check it and trust it again from the Nodes tab"
	case h != nil && h.Mismatch != "":
		return "its host key changed: check it and trust it again from the Nodes tab"
	case h != nil && (p == nil || h.State != HostPaired):
		return "a host not paired yet: pair it from the Nodes tab"
	case p == nil:
		return "not paired for SSH: pair it from its Tools menu"
	case p.CAFinger != "" && authority != "" && p.CAFinger != authority:
		return "paired with another authority: pair it again"
	}
	return ""
}

// Reach is a node, or a host outside Kubernetes, paired for SSH. Why says
// why no connection is made to it; "" when one may be.
type Reach struct {
	Name string
	Host bool
	Why  string
}

// Reach lists a cluster's paired nodes and hosts, each with why the
// console connects to it or not: WhyNot, and the chart's network policy
// (networkPolicy.nodeCIDRs), outside which no SSH connection may be
// opened. A host given by a name is not known to be outside it: the
// connection itself says so. Nothing is contacted.
func (s *Service) Reach(ctx context.Context, cluster string) ([]Reach, error) {
	pairings, err := s.List(ctx, cluster)
	if err != nil {
		return nil, err
	}
	list, err := s.Hosts(ctx, cluster)
	if err != nil {
		return nil, err
	}
	hosts := map[string]*Host{}
	for i := range list {
		// A node of the same name comes first, as in the fleets.
		if h := &list[i]; s.opts.IsNode == nil || !s.opts.IsNode(cluster, h.Name) {
			hosts[h.Name] = h
		}
	}
	fp := s.Fingerprint()
	out := make([]Reach, 0, len(pairings))
	for i := range pairings {
		p := &pairings[i]
		h := hosts[p.Node]
		if h != nil && h.State != HostPaired && h.Mismatch == "" {
			continue
		}
		r := Reach{Name: p.Node, Host: h != nil, Why: WhyNot(h, p, fp)}
		if r.Why == "" {
			r.Why = s.outsideWhy(cluster, p.Node, h)
		}
		out = append(out, r)
	}
	return out, nil
}

// outsideWhy says that the network policy keeps the console from a node or
// host, when its address is known to be outside it; else "".
func (s *Service) outsideWhy(cluster, node string, h *Host) string {
	if len(s.opts.NodeCIDRs) == 0 {
		return ""
	}
	addr, what := "", "node"
	if h != nil {
		addr, what = h.Address, "host"
	} else if s.opts.NodeAddr != nil {
		addr, _ = s.opts.NodeAddr(cluster, node)
	}
	a, err := netip.ParseAddr(addr)
	if err != nil || !outside(s.opts.NodeCIDRs, a) {
		return ""
	}
	return outsidePolicy{addr: a.Unmap(), what: what}.Error()
}
