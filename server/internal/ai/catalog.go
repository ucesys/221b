// Package ai keeps the console's AI agents (Phase 12): the providers their
// models come from, the agents themselves (Sherlock at the front desk, and
// one agent for each other purpose), their instructions in layers, the
// versions of those instructions with their tests and pilots, and the
// spend each may make. Package sherlock remains the conversation engine;
// this package tells it, for each question and hand-over, who answers and
// how.
package ai

import (
	"github.com/ucesys/221b/server/internal/ai/auto"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// Info is an agent of the catalog: what it is for and the tools that
// purpose takes. An administrator may give it fewer, never more.
type Info struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	// Tools are its purpose's tools.
	Tools []string `json:"tools"`
	// On says whether it is on in a new installation.
	On bool `json:"on"`
	// ViewControl says it may change the person's view: Sherlock only.
	ViewControl bool `json:"viewControl,omitempty"`
	// Tier and Effort are its model's tier and its effort in a new
	// installation, until a SuperAdmin sets them (after M3: Wiggins on
	// the light tier at low effort); "" is the provider's default model
	// and the model's own effort, as for every other agent.
	Tier   string `json:"tier,omitempty"`
	Effort string `json:"effort,omitempty"`
	// Alone says it answers its job's one question and nothing else: no
	// agent hands it work, and it hands none (Wiggins).
	Alone bool `json:"alone,omitempty"`
}

// The agents' ids, which are also their keys under agents. in the chart's
// values.
const (
	Sherlock         = sherlock.SherlockID
	Troubleshooter   = "troubleshooter"
	ChangePlanner    = "changePlanner"
	Auditor          = "auditor"
	HostDoctor       = "hostDoctor"
	AutomationAuthor = "automationAuthor"
	ScriptReviewer   = "scriptReviewer"
	Mycroft          = "mycroft"
	Summarizer       = "summarizer"
	// Wiggins triages anomalies (after M3, the owner, December 16, 2026),
	// after the leader of the Baker Street Irregulars, the scout who
	// decides what is worth Sherlock's time.
	Wiggins = "wiggins"
)

// readTools are the toolbox's tools that read the cluster, Sherlock's own.
var readTools = []string{
	"cluster_overview", "list_alerts", "list_nodes", "get_node", "list_pods", "get_pod", "pod_logs", "list_events",
	"list_objects", "get_object", "get_yaml", "list_services", "get_service", "list_helm_releases", "get_helm_release",
	"top", "list_fleets", "list_storage_classes", "list_volumes", "trace_ingress", "check_connection", "list_policies",
	"who_can", "list_access", "review_cluster", "node_facts", "automation_runs",
	// Phase 12.1 (SR-01 to SR-08): the console's own records.
	"get_automation_run", "list_scripts", "get_script", "automation_variables", "watson_history", "audit_log",
	"list_cases", "get_case", "list_job_runs", "get_job_run",
	// Phase 14 (MX-15): the cluster's metrics, as the person asking, and
	// a series' profile (M3).
	"list_metrics", "query_metrics", "describe_metric",
	// PT-23: what the watch found, from the console's list: no metric tool.
	"list_anomalies",
}

// metricTools are the metric tools every agent that reads a cluster gets
// (docs/observability.md, "The tools": Sherlock and all agents), the
// profile of a series among them (M3). The Script reviewer and Mycroft
// read no cluster.
var metricTools = []string{"list_metrics", "query_metrics", "describe_metric"}

// The tools that explain (Phase 14 M3, MX-15), as the design's table gives
// them: the Troubleshooter all of them, the Auditor the trend and
// comparison tools, the Host doctor the comparison of nodes.
var (
	troubleshooterExplains = []string{"find_changes", "compare_peers", "correlate_metrics", "incident_timeline", "backtest_signature"}
	auditorExplains        = []string{"find_changes", "compare_peers"}
	hostDoctorExplains     = []string{"compare_peers"}
)

// with is a list of tools with more after it.
func with(list []string, more ...[]string) []string {
	out := append([]string(nil), list...)
	for _, m := range more {
		out = append(out, m...)
	}
	return out
}

// Catalog is every agent, in the order the settings list them. Every
// agent may ask Mycroft's wiki (ask_knowledge, Phase 12); the ones that
// troubleshoot (Sherlock, the Troubleshooter and the Host doctor) look up
// the live sources too (lookup_live_sources, 0.12.1); every one that reads
// a cluster reads its metrics and a series' profile (metricTools, Phase
// 14), and the tools that explain them go as the design's table says (M3).
var Catalog = []Info{
	{ID: Sherlock, Name: "Sherlock", Purpose: "Front desk: answers, routes to the other agents, writes the answer", Tools: append(append([]string(nil), readTools...), sherlock.ToolAskKnowledge, sherlock.ToolLookupLive), On: true, ViewControl: true},
	{ID: Troubleshooter, Name: "Troubleshooter", Purpose: "Root cause of a failing pod, node, ingress, volume or alert", On: true, Tools: with([]string{
		"cluster_overview", "list_alerts", "list_nodes", "get_node", "list_pods", "get_pod", "pod_logs", "list_events",
		"list_objects", "get_object", "get_yaml", "list_services", "get_service", "trace_ingress", "check_connection",
		"top", "list_volumes", "list_storage_classes", "list_policies", "list_helm_releases", "get_helm_release", "automation_runs",
		"get_automation_run", "watson_history", "audit_log", "list_cases", "get_case", "list_anomalies"}, metricTools, troubleshooterExplains, []string{
		sherlock.ToolCheckCommand, sherlock.ToolAskKnowledge, sherlock.ToolLookupLive})},
	{ID: ChangePlanner, Name: "Change planner", Purpose: "Turns an intent into exact Watson actions, with their impact and risk", On: true, Tools: with([]string{
		"cluster_overview", "list_nodes", "get_node", "list_pods", "get_pod", "list_objects", "get_object", "get_yaml",
		"list_services", "get_service", "list_helm_releases", "get_helm_release", "list_policies", "list_fleets"}, metricTools, []string{sherlock.ToolCheckCommand, sherlock.ToolAskKnowledge})},
	{ID: Auditor, Name: "Auditor", Purpose: "Finds problems against best practices: RBAC, network policies, Pod Security, quotas", On: true, Tools: with([]string{
		"review_cluster", "list_access", "who_can", "list_policies", "cluster_overview", "list_nodes", "get_node", "list_pods",
		"list_objects", "get_object", "get_yaml", "list_helm_releases", "get_helm_release", "list_storage_classes", "list_volumes", "trace_ingress"},
		metricTools, auditorExplains, []string{sherlock.ToolAskKnowledge})},
	{ID: HostDoctor, Name: "Host doctor", Purpose: "Operating system checks on nodes and hosts", On: true, Tools: with([]string{
		"list_nodes", "get_node", "list_events", "top", "list_fleets", "node_facts", "automation_runs", "get_automation_run"}, metricTools, hostDoctorExplains, []string{sherlock.ToolAskKnowledge, sherlock.ToolLookupLive})},
	{ID: AutomationAuthor, Name: "Automation author", Purpose: "Drafts Automation scripts and their parameters", On: true, Tools: with([]string{
		"node_facts", "list_nodes", "get_node", "list_fleets", "automation_runs", "get_automation_run", "list_scripts", "get_script",
		"automation_variables"}, metricTools, []string{sherlock.ToolAskKnowledge})},
	{ID: ScriptReviewer, Name: "Script reviewer", Purpose: "An independent second opinion on a script version", On: true, Tools: []string{"node_facts", sherlock.ToolAskKnowledge}},
	{ID: Mycroft, Name: "Mycroft", Purpose: "Keeps the infrastructure's knowledge: wiki, runbooks, best practices", On: true, Tools: []string{sherlock.ToolAskKnowledge}},
	{ID: Summarizer, Name: "Summarizer", Purpose: "Digests of changes, alerts and runs, on the cheapest model", On: false, Tools: with([]string{"cluster_overview", "list_alerts", "list_events", "automation_runs",
		"list_job_runs", "get_job_run", "list_cases"}, metricTools, []string{sherlock.ToolAskKnowledge})},
	// Wiggins answers one question with one call and no tools: what it is
	// given is quoted in its task (after M3).
	{ID: Wiggins, Name: "Wiggins", Purpose: "Triage: whether an anomaly or a metric's break is worth a case, on a light model, with no tools", On: true, Tools: []string{},
		Tier: auto.Light, Effort: auto.Low, Alone: true},
}

// InfoOf finds an agent of the catalog.
func InfoOf(id string) (Info, bool) {
	for _, a := range Catalog {
		if a.ID == id {
			return a, true
		}
	}
	return Info{}, false
}

// ValuesKey is where the chart takes an agent's baseline instructions.
func ValuesKey(id string) string { return "agents." + id + ".instructions" }
