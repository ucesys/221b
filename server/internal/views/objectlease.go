package views

import (
	"time"

	"github.com/ucesys/221b/server/internal/kube"
)

// nodeLeases is the namespace of the kubelets' leases, one per node.
const nodeLeases = "kube-node-lease"

// LeaseInfo is a lease's own columns. Its renewal is not among them: it
// changes every few seconds (owner-47).
type LeaseInfo struct {
	Holder string `json:"holder,omitempty"`
	// State is held, expired, "not held", or unknown when it has a holder
	// and no renewal.
	State string `json:"state"`
}

// LeaseDetails is what a lease's drawer says beyond them.
type LeaseDetails struct {
	Holder string `json:"holder,omitempty"`
	// HolderNode says the holder is a node the person may open.
	HolderNode  bool       `json:"holderNode,omitempty"`
	Seconds     int32      `json:"seconds,omitempty"`
	Acquired    *time.Time `json:"acquired,omitempty"`
	Renewed     *time.Time `json:"renewed,omitempty"`
	Transitions int32      `json:"transitions"`
}

// leaseRenewer is a source that knows when leases were renewed. The
// cluster cache is one.
type leaseRenewer interface {
	LeaseRenewed(namespace, name string) (time.Time, bool)
}

func leaseRenewed(src Source, l *kube.LeaseSummary) (time.Time, bool) {
	if pass, ok := src.(*Pass); ok {
		src = pass.Source
	}
	if r, ok := src.(leaseRenewer); ok {
		return r.LeaseRenewed(l.Namespace, l.Name)
	}
	return time.Time{}, false
}

func leaseInfo(src Source, l *kube.LeaseSummary, now time.Time) (info LeaseInfo, tone string) {
	info.Holder = l.Holder
	renewed, known := leaseRenewed(src, l)
	switch {
	case l.Holder == "":
		info.State, tone = "not held", "muted"
	case !known:
		info.State, tone = "unknown", "muted"
	case l.Seconds > 0 && now.After(renewed.Add(time.Duration(l.Seconds)*time.Second)):
		info.State, tone = "expired", "warn"
	default:
		info.State, tone = "held", "ok"
	}
	return info, tone
}

func nodeLease(l *kube.LeaseSummary) bool {
	return l.Namespace == nodeLeases && l.Holder != "" && l.Holder == l.Name
}

func leaseNeeds(l *kube.LeaseSummary) []Need {
	if nodeLease(l) {
		return []Need{{Resource: "nodes"}}
	}
	return nil
}

func leaseDetails(src Source, l *kube.LeaseSummary, can Can) *LeaseDetails {
	d := &LeaseDetails{Holder: l.Holder, Seconds: l.Seconds, Transitions: l.Transitions, HolderNode: nodeLease(l) && can("nodes", "")}
	if !l.Acquired.IsZero() {
		at := l.Acquired
		d.Acquired = &at
	}
	if at, ok := leaseRenewed(src, l); ok {
		d.Renewed = &at
	}
	return d
}
