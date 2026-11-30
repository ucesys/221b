package views

import (
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"

	"github.com/ucesys/221b/server/internal/kube"
)

// listed is how many addresses, ports or names a row lists; the rest are
// counted.
const listed = 3

// EndpointsInfo is the columns of Endpoints and EndpointSlices.
type EndpointsInfo struct {
	// IPs are the first few addresses, More how many others there are.
	IPs   []string `json:"ips"`
	More  int      `json:"more,omitempty"`
	Ports []string `json:"ports"`
	Ready int      `json:"ready"`
	Total int      `json:"total"`
	// Service is the one an EndpointSlice's own label names. Endpoints
	// name none: the Service of the same name is in the row's Linked.
	Service string `json:"service,omitempty"`
}

// EndpointsDetails is every address of one, for its drawer.
type EndpointsDetails struct {
	Addresses []EndpointRow `json:"addresses"`
	// Truncated says Kubernetes left out addresses past 1,000.
	Truncated bool `json:"truncated,omitempty"`
	// Service is the Service behind it, if the person may list Services.
	Service string `json:"service,omitempty"`
}

// EndpointRow is one address with its ports and what is behind it, as its
// object says. Open and NodeOpen say the person may open the pod and the
// node.
type EndpointRow struct {
	IP    string   `json:"ip"`
	Ports []string `json:"ports"`
	// State is ready, not ready or terminating.
	State     string `json:"state"`
	Kind      string `json:"kind,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"`
	Node      string `json:"node,omitempty"`
	Open      bool   `json:"open,omitempty"`
	NodeOpen  bool   `json:"nodeOpen,omitempty"`
}

// endpointPort is "http 8080/TCP", or "any port" when port is nil, which
// an EndpointSlice reads as every port.
func endpointPort(name string, port *int32, protocol string) string {
	if protocol == "" {
		protocol = string(corev1.ProtocolTCP)
	}
	text := "any port/" + protocol
	if port != nil {
		text = fmt.Sprintf("%d/%s", *port, protocol)
	}
	if name != "" {
		text = name + " " + text
	}
	return text
}

// endpointRows lists the addresses of Endpoints or an EndpointSlice;
// ok is false for anything else.
func endpointRows(o any) (rows []EndpointRow, ok bool) {
	rows = []EndpointRow{}
	switch e := o.(type) {
	case *kube.EndpointsSummary:
		for _, s := range e.Subsets {
			ports := []string{}
			for _, p := range s.Ports {
				ports = append(ports, endpointPort(p.Name, &p.Port, p.Protocol))
			}
			for _, a := range s.Addresses {
				r := EndpointRow{IP: a.IP, Ports: ports, State: "not ready", Kind: a.Kind, Namespace: a.Namespace, Name: a.Name, Node: a.Node}
				if a.Ready {
					r.State = "ready"
				}
				if r.Name != "" && r.Namespace == "" {
					r.Namespace = e.Namespace
				}
				rows = append(rows, r)
			}
		}
		return rows, true
	case *discoveryv1.EndpointSlice:
		ports := []string{}
		for _, p := range e.Ports {
			name, protocol := "", ""
			if p.Name != nil {
				name = *p.Name
			}
			if p.Protocol != nil {
				protocol = string(*p.Protocol)
			}
			ports = append(ports, endpointPort(name, p.Port, protocol))
		}
		for _, a := range e.Endpoints {
			r := EndpointRow{IP: strings.Join(a.Addresses, ", "), Ports: ports, State: "ready"}
			switch c := a.Conditions; {
			case c.Terminating != nil && *c.Terminating:
				r.State = "terminating"
			case c.Ready != nil && !*c.Ready:
				r.State = "not ready"
			}
			if t := a.TargetRef; t != nil {
				r.Kind, r.Namespace, r.Name = t.Kind, t.Namespace, t.Name
				if r.Namespace == "" {
					r.Namespace = e.Namespace
				}
			}
			if a.NodeName != nil {
				r.Node = *a.NodeName
			}
			rows = append(rows, r)
		}
		return rows, true
	}
	return nil, false
}

func endpointsInfo(o any) *EndpointsInfo {
	rows, _ := endpointRows(o)
	info := &EndpointsInfo{IPs: []string{}, Ports: []string{}, Total: len(rows)}
	if s, ok := o.(*discoveryv1.EndpointSlice); ok {
		info.Service = s.Labels[discoveryv1.LabelServiceName]
		for _, p := range s.Ports {
			name, protocol := "", ""
			if p.Name != nil {
				name = *p.Name
			}
			if p.Protocol != nil {
				protocol = string(*p.Protocol)
			}
			info.Ports = append(info.Ports, endpointPort(name, p.Port, protocol))
		}
	}
	for _, r := range rows {
		// A terminating address takes no new connections.
		if r.State == "ready" {
			info.Ready++
		}
		if len(info.IPs) < listed {
			info.IPs = append(info.IPs, r.IP)
		} else {
			info.More++
		}
		for _, p := range r.Ports {
			if !slices.Contains(info.Ports, p) {
				info.Ports = append(info.Ports, p)
			}
		}
	}
	return info
}

// line is the one-line Details: "10.0.0.1, 10.0.0.2 +3 · http 8080/TCP".
func (i *EndpointsInfo) line() string {
	ips := strings.Join(i.IPs, ", ")
	if i.More > 0 {
		ips += fmt.Sprintf(" +%d", i.More)
	}
	parts := []string{}
	for _, s := range []string{ips, strings.Join(i.Ports, ", ")} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if i.Service != "" {
		parts = append([]string{"Service " + i.Service}, parts...)
	}
	return strings.Join(parts, " · ")
}

// endpointsNeeds asks for the pods of each namespace its targets are in,
// for nodes, and for the Services of its own.
func endpointsNeeds(o any, namespace string) []Need {
	rows, _ := endpointRows(o)
	needs := []Need{{Resource: "services", Namespace: namespace}, {Resource: "nodes"}}
	seen := map[string]bool{}
	for _, r := range rows {
		if r.Kind == "Pod" && !seen[r.Namespace] {
			seen[r.Namespace] = true
			needs = append(needs, Need{Resource: "pods", Namespace: r.Namespace})
		}
	}
	return needs
}

func endpointsDetails(src Source, o any, namespace, name string, can Can) *EndpointsDetails {
	rows, _ := endpointRows(o)
	nodes := can("nodes", "")
	for i := range rows {
		rows[i].Open = rows[i].Kind == "Pod" && rows[i].Name != "" && can("pods", rows[i].Namespace)
		rows[i].NodeOpen = nodes && rows[i].Node != ""
	}
	d := &EndpointsDetails{Addresses: rows}
	switch e := o.(type) {
	case *kube.EndpointsSummary:
		d.Truncated = e.Truncated
		if can("services", namespace) {
			d.Service = serviceNamed(src, namespace, name)
		}
	case *discoveryv1.EndpointSlice:
		// The slice's own label names it; it is a link only for someone
		// who may list Services.
		if can("services", namespace) {
			d.Service = e.Labels[discoveryv1.LabelServiceName]
		}
	}
	return d
}

// serviceNamed is name when there is a Service of it: Endpoints are named
// after theirs, but may be made by hand for none.
func serviceNamed(src Source, namespace, name string) string {
	if src.Object("services", namespace, name) == nil {
		return ""
	}
	return name
}
