package views

import (
	"strings"

	networkingv1 "k8s.io/api/networking/v1"

	"github.com/ucesys/221b/server/internal/netpol"
)

// NetPolInfo is a NetworkPolicy's columns. The pods it selects now are in
// the row's Linked.
type NetPolInfo struct {
	// Selector is the pods it applies to, "every pod" for all of them.
	Selector string `json:"selector"`
	Ingress  bool   `json:"ingress,omitempty"`
	Egress   bool   `json:"egress,omitempty"`
	Rules    int    `json:"rules"`
	// BlocksIn and BlocksOut say it restricts that direction with no rule,
	// so it lets nothing through: another policy may.
	BlocksIn  bool `json:"blocksIn,omitempty"`
	BlocksOut bool `json:"blocksOut,omitempty"`
}

// NetPolDetails is its rules in words, and the pods it selects for someone
// who may list them.
type NetPolDetails struct {
	In   []string     `json:"in"`
	Out  []string     `json:"out"`
	Pods []RelatedPod `json:"pods,omitempty"`
}

// RelatedPod is a pod beside an object.
type RelatedPod struct {
	Name   string `json:"name"`
	Node   string `json:"node,omitempty"`
	Status string `json:"status"`
	Tone   string `json:"tone"`
}

func netPolInfo(p *networkingv1.NetworkPolicy) *NetPolInfo {
	in, out := netpol.Types(p)
	info := &NetPolInfo{Selector: netpol.SelectorText(&p.Spec.PodSelector), Ingress: in, Egress: out}
	// A rule of a direction it does not restrict has no effect.
	if in {
		info.Rules += len(p.Spec.Ingress)
		info.BlocksIn = len(p.Spec.Ingress) == 0
	}
	if out {
		info.Rules += len(p.Spec.Egress)
		info.BlocksOut = len(p.Spec.Egress) == 0
	}
	return info
}

// directions is "in", "out" or "in and out".
func (i *NetPolInfo) directions() string {
	var d []string
	if i.Ingress {
		d = append(d, "in")
	}
	if i.Egress {
		d = append(d, "out")
	}
	return strings.Join(d, " and ")
}

// line is the one-line Details: "app=api · in · 2 rules".
func (i *NetPolInfo) line() string {
	parts := []string{i.Selector, i.directions(), plural(i.Rules, "rule", "rules")}
	switch {
	case i.BlocksIn && i.BlocksOut:
		parts = append(parts, "blocks everything in and out")
	case i.BlocksIn:
		parts = append(parts, "blocks everything in")
	case i.BlocksOut:
		parts = append(parts, "blocks everything out")
	}
	return strings.Join(parts, " · ")
}

// netPolDetails gives each rule as the Policies tab words it.
func netPolDetails(p *networkingv1.NetworkPolicy) *NetPolDetails {
	in, out := netpol.Types(p)
	d := &NetPolDetails{In: []string{}, Out: []string{}}
	one := func(ing []networkingv1.NetworkPolicyIngressRule, eg []networkingv1.NetworkPolicyEgressRule) *networkingv1.NetworkPolicy {
		c := *p
		c.Spec.Ingress, c.Spec.Egress = ing, eg
		return &c
	}
	if in {
		for _, r := range p.Spec.Ingress {
			d.In = append(d.In, netpol.AllowsText(one([]networkingv1.NetworkPolicyIngressRule{r}, nil)))
		}
	}
	if out {
		for _, r := range p.Spec.Egress {
			d.Out = append(d.Out, netpol.AllowsOutText(one(nil, []networkingv1.NetworkPolicyEgressRule{r})))
		}
	}
	return d
}
