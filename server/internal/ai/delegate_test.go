package ai

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/sherlock"
	"github.com/ucesys/221b/server/internal/watson"
)

// rosterIDs are the agents an agent can hand work to.
func rosterIDs(a sherlock.Agent) []string {
	var ids []string
	for _, r := range a.Roster {
		ids = append(ids, r.ID)
	}
	return ids
}

// Sherlock hands each kind of work to its owner and keeps none of it
// (SR-20, PM-D1): with the Troubleshooter in its roster its instructions
// send troubleshooting there and hold no way of troubleshooting of their
// own; with the Troubleshooter off, that work is Sherlock's again, with
// the same manual the Troubleshooter has. So its instructions never say
// both "find the cause" and "hand it over".
func TestSherlockHandsTroubleshootingToTheTroubleshooter(t *testing.T) {
	w := setup(t, nil)
	q := sherlock.Question{Key: sherlock.Key{Cluster: "local"}}
	a, err := w.ai.Agent(Sherlock, q)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Hand over with hand_over, whenever the owner is in your list: why something fails to the Troubleshooter;",
		"Do not investigate it yourself first.",
		"Pass their findings on unchanged.",
		"\n- Troubleshooter (troubleshooter): ",
	} {
		if !strings.Contains(a.Instructions, want) {
			t.Errorf("Sherlock's instructions lack %q", want)
		}
	}
	if !slices.Contains(rosterIDs(a), Troubleshooter) {
		t.Fatalf("the roster %v has no Troubleshooter", rosterIDs(a))
	}
	// Every owner can be asked: none of their work is Sherlock's.
	for _, own := range []string{"is your own work", sherlock.TroubleshootingManual, sherlock.TroubleshootingReport, sherlock.DeficiencyReview, "How you troubleshoot"} {
		if strings.Contains(a.Instructions, own) {
			t.Errorf("with every owner in its roster Sherlock is still given %q", own[:min(len(own), 60)])
		}
	}
	// Its compact form hands nothing over and keeps troubleshooting itself.
	if c := CompactCore(); strings.Contains(c, "front desk") || strings.Contains(c, "hand_over") {
		t.Error("the compact core delegates, though it has no hand_over")
	}

	off := false
	if err := w.ai.SaveAgent(context.Background(), Troubleshooter, AgentChange{AgentSettings: AgentSettings{On: &off}}); err != nil {
		t.Fatal(err)
	}
	a, err = w.ai.Agent(Sherlock, q)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(rosterIDs(a), Troubleshooter) || strings.Contains(a.Instructions, "\n- Troubleshooter (troubleshooter): ") {
		t.Fatalf("the Troubleshooter is off but offered: %v", rosterIDs(a))
	}
	for _, want := range []string{
		"Finding the cause of a failure is your own work here, since no Troubleshooter is in your list of agents:",
		sherlock.TroubleshootingManual,
		sherlock.TroubleshootingReport,
	} {
		if !strings.Contains(a.Instructions, want) {
			t.Errorf("without the Troubleshooter Sherlock lost %q", want[:min(len(want), 60)])
		}
	}
	// Only that lane came back: the Auditor, the Host doctor and the
	// Change planner still own theirs.
	for _, other := range []string{"A review against good practice is your own work", "The checks on a node are your own work", "The commands of a change are your own work"} {
		if strings.Contains(a.Instructions, other) {
			t.Errorf("with its owner on, Sherlock was given %q", other)
		}
	}
}

// The work Sherlock does itself is exactly the lanes whose owners are not
// in its roster (PM-D1); with no agents at all it is everything, said
// without a list to point at, as the engine's own built-in is.
func TestSherlocksOwnWorkFollowsItsRoster(t *testing.T) {
	entry := func(ids ...string) []sherlock.RosterEntry {
		var out []sherlock.RosterEntry
		for _, id := range ids {
			out = append(out, sherlock.RosterEntry{ID: id})
		}
		return out
	}
	if got := OwnLanes(entry(Troubleshooter, Auditor, HostDoctor, ChangePlanner, Mycroft)); got.Any() {
		t.Errorf("every owner listed: %+v", got)
	}
	if got := OwnWork(entry(Troubleshooter, Auditor, HostDoctor, ChangePlanner)); got != "" {
		t.Errorf("every owner listed, own work: %q", got)
	}
	if got := OwnLanes(entry(Troubleshooter, Mycroft)); got != (sherlock.Lanes{Reviews: true, Hosts: true, Changes: true}) {
		t.Errorf("only the Troubleshooter listed: %+v", got)
	}
	if got := OwnLanes(nil); got != sherlock.AllLanes {
		t.Errorf("no agents: %+v", got)
	}
	all := OwnWork(nil)
	if strings.Contains(all, "in your list of agents") || !strings.Contains(all, sherlock.TroubleshootingManual) || !strings.Contains(all, sherlock.DeficiencyReview) {
		t.Errorf("no agents, own work:\n%s", all)
	}
	// Without the agents, the engine's built-in is the front desk's part
	// and all of the work.
	if got, want := sherlock.BuiltIn(true, watson.Commands()), sherlock.FrontDesk(true)+"\n\n"+sherlock.OwnWork(sherlock.AllLanes, false, watson.Commands())+"\n\n"+sherlock.ClusterTextRule; got != want {
		t.Error("the engine's built-in is not the front desk's part and every lane")
	}
}

// With the work comes what it is done with (PT-27): where the
// Troubleshooter or the Change planner cannot be asked, Sherlock gets the
// tools its manual names, and no more than the owner's settings leave.
func TestSherlocksOwnWorkBringsItsTools(t *testing.T) {
	explain := []string{"incident_timeline", "find_changes", "compare_peers", "correlate_metrics"}
	off := false
	for _, c := range []struct {
		name string
		set  map[string]AgentSettings
		want []string
	}{
		{"everyone can be asked", nil, nil},
		{"no Troubleshooter", map[string]AgentSettings{Troubleshooter: {On: &off}}, explain},
		{"no Change planner", map[string]AgentSettings{ChangePlanner: {On: &off}}, []string{sherlock.ToolCheckCommand}},
		{"neither", map[string]AgentSettings{Troubleshooter: {On: &off}, ChangePlanner: {On: &off}}, append(slices.Clone(explain), sherlock.ToolCheckCommand)},
		{"the owner had less", map[string]AgentSettings{Troubleshooter: {On: &off, Tools: []string{"get_pod", "find_changes"}}}, []string{"find_changes"}},
		{"Sherlock reads no metrics", map[string]AgentSettings{Troubleshooter: {On: &off}, Sherlock: {Tools: []string{"get_pod"}}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := setup(t, nil)
			for id, set := range c.set {
				if err := w.ai.SaveAgent(context.Background(), id, AgentChange{AgentSettings: set}); err != nil {
					t.Fatal(err)
				}
			}
			a, err := w.ai.Agent(Sherlock, sherlock.Question{Key: sherlock.Key{Cluster: "local"}})
			if err != nil {
				t.Fatal(err)
			}
			for _, tool := range append(slices.Clone(explain), sherlock.ToolCheckCommand) {
				if got, want := slices.Contains(a.Tools, tool), slices.Contains(c.want, tool); got != want {
					t.Errorf("%s: %v, want %v", tool, got, want)
				}
			}
			if slices.Contains(a.Tools, "backtest_signature") {
				t.Error("a signature's trial is no part of finding a cause")
			}
		})
	}
}

// Every kind of work has one owner, said the same way to every agent
// (PM-D2): the rules every agent keeps leave the owners to the list of
// agents (PM-D6: no second list), each agent's own core says where its
// work ends, and no core tells its agent to do another's work.
func TestEveryKindOfWorkHasOneOwner(t *testing.T) {
	common := promptFile("common")
	for _, want := range []string{
		"A task starting \"" + strings.TrimSpace(sherlock.HandedBy) + "\" comes from another agent: do only your part, complete, and hand nothing on.",
		"Otherwise hand the parts that are another agent's work to it with hand_over",
		"If that agent is not in your list, do it yourself and say so.",
		"Keep other agents' findings as they gave them.",
	} {
		if !strings.Contains(common, want) {
			t.Errorf("the rules every agent keeps do not say %q", want)
		}
	}
	// The two rules that used to contradict each other (PM-D2): a
	// hand-over is by owner, never by how small the work looks.
	for _, gone := range []string{"hand over what one or two reads answer", "answer it briefly", "Whose work is whose", "- Troubleshooter: "} {
		if strings.Contains(common, gone) {
			t.Errorf("the rules every agent keeps still say %q", gone)
		}
	}
	// Each agent's core names where its work ends, and holds no
	// instruction to do the neighbour's.
	ends := map[string][]string{
		Troubleshooter:   {"Stop at the cause and what must change, in words.", "Commands are the Change planner's, node checks the Host doctor's"},
		Auditor:          {"Say what must change in words.", "what is failing now is the Troubleshooter's; commands are the Change planner's."},
		ChangePlanner:    {"Plan only what you are given; diagnose nothing."},
		HostDoctor:       {"Take the Kubernetes evidence you are given as it stands.", "suggest a read-only script from the Automation author"},
		AutomationAuthor: {"You never run a script or review your own"},
		ScriptReviewer:   {"Advise; never approve or rewrite."},
		Mycroft:          {"Live state is not yours."},
		Summarizer:       {"Do not diagnose."},
		Wiggins:          {"Do not diagnose.", "You have no tools and read nothing else."},
	}
	for id, wants := range ends {
		core := Core(id, false)
		for _, want := range wants {
			if !strings.Contains(core, want) {
				t.Errorf("%s is not told %q", id, want)
			}
		}
	}
	for id, bad := range map[string][]string{
		Troubleshooter: {"Give the commands of a plain fix yourself", "Hand a cause in the node's operating system to the Host doctor"},
		Auditor:        {"Hand a fix larger than a few plain commands"},
	} {
		for _, b := range bad {
			if strings.Contains(Core(id, false), b) {
				t.Errorf("%s is still told %q", id, b)
			}
		}
	}
	// The manual and the two reports are said once and held by their
	// owners (PM-D3).
	if c := Core(Troubleshooter, false); !strings.Contains(c, sherlock.TroubleshootingManual) || !strings.Contains(c, sherlock.TroubleshootingReport) {
		t.Error("the Troubleshooter does not hold the manual and its report")
	}
	if c := Core(Auditor, false); !strings.Contains(c, sherlock.DeficiencyReview) {
		t.Error("the Auditor does not hold the deficiency review")
	}
	// Sherlock's own core gives it none of that work, and no rule against
	// its own: it stays on the cluster and the console.
	sh := Core(Sherlock, true)
	for _, own := range []string{sherlock.TroubleshootingManual, sherlock.TroubleshootingReport, sherlock.DeficiencyReview, "Find out why something in the cluster is wrong"} {
		if strings.Contains(sh, own) {
			t.Errorf("Sherlock's core still holds %q", own[:min(len(own), 60)])
		}
	}
	if !strings.Contains(sh, "Stay on this cluster and console") {
		t.Error("Sherlock's core does not let it answer about the console")
	}
}

// An agent's instructions stay short (PM-D6, PM-D7): they hold only what
// the agent learns nowhere else. The owners of the work are named by the
// list of agents; no agent with every agent on is told what Watson runs
// (the Troubleshooter and the Change planner check with check_command,
// Sherlock is told only when the commands are its own work). The limits
// are bytes of the assembled instructions with every agent on, before
// the cluster's description; a change that passes one should shorten
// something else rather than raise it.
func TestInstructionsStayShort(t *testing.T) {
	limits := map[string]int{Sherlock: 4000}
	for _, info := range Catalog {
		var roster []sherlock.RosterEntry
		for _, other := range Catalog {
			// An agent that answers its job alone is in no list (roster).
			if other.ID != info.ID && other.ID != Sherlock && !other.Alone && !info.Alone {
				roster = append(roster, sherlock.RosterEntry{ID: other.ID, Name: other.Name, Purpose: other.Purpose})
			}
		}
		text := Assemble(Core(info.ID, true), roster, "")
		limit := limits[info.ID]
		if limit == 0 {
			limit = 4500
		}
		if n := len(text); n > limit {
			t.Errorf("%s's instructions are %d bytes, over %d", info.Name, n, limit)
		}
		told := strings.Contains(text, watson.Commands())
		if want := false; told != want {
			t.Errorf("%s told what Watson runs: %v, want %v", info.Name, told, want)
		}
	}
	if n := len(promptFile("common")); n > 1200 {
		t.Errorf("the rules every agent keeps are %d bytes, over 1200", n)
	}
}
