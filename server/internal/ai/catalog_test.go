package ai

import (
	"slices"
	"testing"
)

// The tools that explain (Phase 14 M3, MX-15) are given as the design's
// table says (docs/observability.md, "The tools"): describe_metric to
// Sherlock and every agent that reads a cluster; the Troubleshooter all
// six; the Auditor the trend and comparison tools; the Host doctor the
// comparison of nodes; nothing to the Script reviewer and Mycroft, which
// read no cluster.
func TestTheExplainingToolsAreGivenAsTheDesignSays(t *testing.T) {
	explaining := []string{"describe_metric", "find_changes", "compare_peers", "correlate_metrics", "backtest_signature", "incident_timeline"}
	want := map[string][]string{
		Sherlock:         {"describe_metric"},
		Troubleshooter:   explaining,
		Auditor:          {"describe_metric", "find_changes", "compare_peers"},
		HostDoctor:       {"describe_metric", "compare_peers"},
		ChangePlanner:    {"describe_metric"},
		AutomationAuthor: {"describe_metric"},
		Summarizer:       {"describe_metric"},
		ScriptReviewer:   nil,
		Mycroft:          nil,
	}
	for _, a := range Catalog {
		var got []string
		for _, tool := range a.Tools {
			if slices.Contains(explaining, tool) {
				got = append(got, tool)
			}
		}
		w, ok := want[a.ID]
		if !ok {
			t.Errorf("%s: a new agent; say which explaining tools it takes", a.ID)
			continue
		}
		slices.Sort(got)
		w = slices.Sorted(slices.Values(w))
		if !slices.Equal(got, w) {
			t.Errorf("%s takes %v of the explaining tools, want %v", a.ID, got, w)
		}
		// Every agent that reads a cluster's metrics reads both of M1's.
		if slices.Contains(a.Tools, "describe_metric") && (!slices.Contains(a.Tools, "list_metrics") || !slices.Contains(a.Tools, "query_metrics")) {
			t.Errorf("%s describes a metric it cannot list or query", a.ID)
		}
		seen := map[string]bool{}
		for _, tool := range a.Tools {
			if seen[tool] {
				t.Errorf("%s takes %s twice", a.ID, tool)
			}
			seen[tool] = true
		}
	}
}
