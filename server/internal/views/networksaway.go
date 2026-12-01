package views

import (
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/nodes"
)

// --- Nodes that are asleep or shut down on purpose (owner-55) ---
//
// A pod or an endpoint that is not ready on such a node (nodes.Asleep) is
// not missing from a route: its step says how many there are and names
// them, and stays green. It is missing when its node is down with no mark,
// or is up, and when nothing of the step is ready, which fails the route.
// Each step that names such a node or its mark carries what someone who
// may not see nodes reads instead (Hop.Plain, PlainTrace).

// HopPlain is a step as someone who may not see nodes reads it: its
// verdict is the same, and it names no node and no mark.
type HopPlain struct {
	T string `json:"t"`
	D string `json:"d"`
	S string `json:"s"`
}

// PlainTrace makes a route's row what someone who may not see nodes reads,
// and says whether that changes it.
func PlainTrace(r *TraceRow) bool {
	changed := false
	for i := range r.Hops {
		h := &r.Hops[i]
		if h.Plain == nil {
			continue
		}
		h.T, h.D, h.S, h.Plain = h.Plain.T, h.Plain.D, h.Plain.S, nil
		changed = true
	}
	if changed {
		r.conclude()
	}
	return changed
}

// asleepNodes are the nodes that are asleep or shut down on purpose, with
// their marks, and which of them an address is.
type asleepNodes struct {
	marks     map[string]string
	addresses map[string]string
}

// asleepIn reads them once a pass.
func asleepIn(src Source) asleepNodes {
	pass, _ := src.(*Pass)
	if pass != nil && pass.asleep != nil {
		return *pass.asleep
	}
	out := asleepNodes{marks: map[string]string{}, addresses: map[string]string{}}
	awake := map[string]bool{}
	for _, o := range src.Objects("nodes", "") {
		n, ok := o.(*corev1.Node)
		if !ok {
			continue
		}
		mark := nodes.Asleep(n)
		if mark != "" {
			out.marks[n.Name] = mark
		}
		for _, a := range n.Status.Addresses {
			switch {
			case mark == "":
				awake[a.Address] = true
			case out.addresses[a.Address] == "" || n.Name < out.addresses[a.Address]:
				out.addresses[a.Address] = n.Name
			}
		}
	}
	// An address another node has too may be answered there.
	for a := range awake {
		delete(out.addresses, a)
	}
	if pass != nil {
		pass.asleep = &out
	}
	return out
}

// notCounted is a pod, an endpoint or an address on such a node.
type notCounted struct{ what, node, mark string }

// onAsleep says how many there are and what their nodes are: "3 on
// sleeping nodes".
func onAsleep(list []notCounted) string {
	sleeping, shut := false, false
	var names []string
	for _, x := range list {
		if strings.HasPrefix(x.mark, "asleep") {
			sleeping = true
		} else {
			shut = true
		}
		if !slices.Contains(names, x.node) {
			names = append(names, x.node)
		}
	}
	what := "sleeping"
	switch {
	case sleeping && shut:
		what = "sleeping or shut down"
	case shut:
		what = "shut down"
	}
	if len(names) == 1 {
		return fmt.Sprintf("%d on a %s node", len(list), what)
	}
	return fmt.Sprintf("%d on %s nodes", len(list), what)
}

// namesOf names each with its node and the node's mark.
func namesOf(list []notCounted) string {
	out := make([]string, len(list))
	for i, x := range list {
		out[i] = x.what + " on " + x.node + ", " + x.mark
	}
	return strings.Join(out, "; ")
}

// withAsleep is a step's details with those on such nodes named below.
func withAsleep(d string, list []notCounted, counted bool) string {
	if counted {
		return d + "\nTheir nodes are asleep or shut down: " + namesOf(list) + "."
	}
	return d + "\nNot counted, as their nodes are asleep or shut down: " + namesOf(list) + "."
}
