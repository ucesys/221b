package views

import (
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The Policies page shows most of its names only when a row is opened. At
// 15,000 nodes they made its rows over 100 MB (check-29), so the page gets
// brief rows, with counts in their place, and reads the one that is open
// whole (GET policies/…), under the same rights. Sherlock's tools search
// the whole rows, by the names too.

// NetPolBrief is a NetPolRow with the number of its pods.
type NetPolBrief struct {
	NetPolRow
	Pods int `json:"pods"`
	// Names changes when the names left out do, also when their number does
	// not, so that an open drawer knows to read them again.
	Names string `json:"names,omitempty"`
}

// CutPods takes out what it says of its pods.
func (r *NetPolBrief) CutPods() {
	r.NetPolRow.CutPods()
	r.Pods, r.Names = 0, ""
}

// overlapNamed is how many pods of more than one budget the page names.
const overlapNamed = 5

// PDBBrief is a PDBRow with the number of its pods, and of those another
// budget selects too, the first of which Overlap names.
type PDBBrief struct {
	PDBRow
	Pods     int    `json:"pods"`
	Overlaps int    `json:"overlaps"`
	Names    string `json:"names,omitempty"`
}

// CutPods takes out what it says of its pods.
func (r *PDBBrief) CutPods() {
	r.PDBRow.CutPods()
	r.Pods, r.Overlaps, r.Names = 0, 0, ""
}

// DrainBrief is a DrainRow with the numbers of the pods that are evicted
// and that stay, and what blocks it: Why names the pods.
type DrainBrief struct {
	DrainRow
	Evict     int `json:"evict"`
	DaemonSet int `json:"daemonSet"`
	// Blockers are the budgets that refuse, as ns/name, each once.
	Blockers []string `json:"blockers"`
}

// PSABrief is a PSAResult with the number of pods that fail, and why they
// do, each reason once.
type PSABrief struct {
	Fail    int      `json:"fail"`
	Reasons []string `json:"reasons"`
}

// PolicyNSBrief is a PolicyNSRow with what the Pod Security levels say of
// its pods in numbers.
type PolicyNSBrief struct {
	PolicyNSRow
	Baseline   PSABrief `json:"baseline"`
	Restricted PSABrief `json:"restricted"`
	Names      string   `json:"names,omitempty"`
}

// BuildPolicyBrief builds one brief row of the Policies page.
func BuildPolicyBrief(src Source, key string, now time.Time) (any, bool) {
	row, ok := BuildPolicy(src, key, now)
	if !ok {
		return nil, false
	}
	return briefPolicy(row), true
}

// CutBudgets is DrainRow's; the brief row names the budgets that block.
func (r *DrainBrief) CutBudgets(may func(namespace string) bool) bool {
	r.Blockers = slices.DeleteFunc(r.Blockers, func(b string) bool {
		ns, _, _ := strings.Cut(b, "/")
		return !may(ns)
	})
	return r.DrainRow.CutBudgets(may)
}

func briefPolicy(row any) any {
	var n names
	switch r := row.(type) {
	case NetPolRow:
		for _, p := range r.Pods {
			n.add(p)
		}
		out := NetPolBrief{NetPolRow: r, Pods: len(r.Pods), Names: n.text()}
		out.NetPolRow.Pods = nil
		return out
	case PDBRow:
		for _, p := range r.Pods {
			n.add(p.Name, p.Node, strconv.FormatBool(p.Ready))
		}
		for _, p := range r.Overlap {
			n.add(p)
		}
		out := PDBBrief{PDBRow: r, Pods: len(r.Pods), Overlaps: len(r.Overlap), Names: n.text()}
		out.PDBRow.Pods, out.Overlap = nil, r.Overlap[:min(len(r.Overlap), overlapNamed)]
		return out
	case DrainRow:
		out := DrainBrief{DrainRow: r, Evict: len(r.Evict), DaemonSet: len(r.DaemonSet), Blockers: []string{}}
		seen := map[string]bool{}
		for _, b := range r.Blockers {
			if k := b.Namespace + "/" + b.Budget; b.Budget != "" && !seen[k] {
				seen[k] = true
				out.Blockers = append(out.Blockers, k)
			}
		}
		out.DrainRow.Evict, out.DrainRow.DaemonSet, out.DrainRow.Blockers = nil, nil, nil
		return out
	case PolicyNSRow:
		out := PolicyNSBrief{PolicyNSRow: r, Baseline: psaBrief(r.Baseline, &n), Restricted: psaBrief(r.Restricted, &n)}
		out.Names = n.text()
		out.PolicyNSRow.Baseline, out.PolicyNSRow.Restricted = PSAResult{}, PSAResult{}
		// Only review_cluster reads these; no part of the page shows them.
		out.NoProbes, out.LooseTags = nil, nil
		return out
	}
	return row
}

// psaBrief counts a result. Its warnings follow from the pods that fail.
func psaBrief(r PSAResult, n *names) PSABrief {
	out := PSABrief{Fail: len(r.Fail), Reasons: []string{}}
	seen := map[string]bool{}
	n.add(r.Level, r.Version)
	for _, p := range r.Fail {
		n.add(p.Name, p.Detail)
		for _, reason := range p.Reasons {
			if !seen[reason] {
				seen[reason] = true
				out.Reasons = append(out.Reasons, reason)
			}
		}
	}
	return out
}

// names hashes what a brief row leaves out.
type names struct {
	sum  uint64
	some bool
}

func (n *names) add(parts ...string) {
	h := fnv.New64a()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	// Their order counts, as it is how the drawer lists them.
	n.sum, n.some = n.sum*1099511628211+h.Sum64(), true
}

func (n *names) text() string {
	if !n.some {
		return ""
	}
	return strconv.FormatUint(n.sum, 36)
}
