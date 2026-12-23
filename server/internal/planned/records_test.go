package planned

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"k8s.io/utils/ptr"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/fixes"
	"github.com/ucesys/221b/server/internal/watson"
)

// log is an audit log for a test, oldest first as written; the Tracker
// gets it newest first, as audit.Log.Events gives it.
type log struct{ events []audit.Event }

func (l *log) add(at time.Time, action, who, line, rest string) {
	d := fmt.Sprintf("command=%q", line)
	if rest != "" {
		d += " " + rest
	}
	l.events = append(l.events, audit.Event{Time: at, Action: action, Who: audit.Who{Subject: who, Name: who}, Cluster: "c1", Detail: d, Outcome: audit.OutcomeOK})
}

func (l *log) read(context.Context) ([]audit.Event, error) {
	out := make([]audit.Event, len(l.events))
	for i, e := range l.events {
		out[len(l.events)-1-i] = e
	}
	return out, nil
}

// at is a moment far enough on that the records are read again.
func later(clk *clock, d time.Duration) time.Time {
	clk.t = clk.t.Add(d)
	return clk.t
}

// A Watson command that changes something is in flight from its approval
// to its result, on what it names, and for the settle time after; a
// deletion is the console's (MX-14).
func TestAWatsonCommandIsInFlightFromItsApprovalToItsResult(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	l := &log{}
	tr := tracker(c, clk, Options{Audit: l.read})
	tr.Scan("c1", t0)
	line := "kubectl rollout restart statefulset/engine-executor -n analytics"
	l.add(t0, watson.ActionCommand, "alice", line, `kind=change from="typed"`)
	approved := t0.Add(5 * time.Second)
	l.add(approved, watson.ActionApprove, "alice", line, `requested_by="alice"`)
	now := later(clk, 10*time.Second)
	obj := podObj("engine-executor-0", "")
	ch, ok := tr.UnderWay(ctx, obj, now)
	if !ok || ch.Kind != KindWatsonCommand || ch.On.Kind != "StatefulSet" || ch.On.Name != "engine-executor" || ch.OnNode || !ch.Began.Equal(approved) || !ch.Ended.IsZero() || ch.Words != "Watson: "+line {
		t.Fatalf("in flight: %+v %v", ch, ok)
	}
	if ch, ok := tr.UnderWay(ctx, obj, approved.Add(-time.Second)); ok {
		t.Fatalf("before its approval: %+v", ch)
	}
	if ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), now); ok {
		t.Fatalf("on another workload: %+v", ch)
	}
	// With no end of record, it counts for MaxInFlight.
	if ch, ok := tr.UnderWay(ctx, obj, approved.Add(MaxInFlight)); ok {
		t.Fatalf("an hour on with no result: %+v", ch)
	}
	ended := t0.Add(40 * time.Second)
	l.add(ended, watson.ActionResult, "alice", line, "exit=0 duration=30s")
	later(clk, recordsFor)
	settles(t, tr, obj, ended, KindWatsonCommand)
}

// A command on a node is in flight on everything on the node; a deletion
// is the console's; a type with no name is every one of it in the
// namespace; a release is its workloads'.
func TestWhatAWatsonCommandActsOn(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		line string
		obj  firetest.Object
		kind string
		on   string
		node bool
	}{
		{"kubectl drain w-02 --ignore-daemonsets", podObj("engine-executor-1", ""), KindWatsonCommand, "Node/w-02", true},
		{"kubectl cordon w-02", firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "elsewhere", Name: "x", Node: "w-02"}, KindWatsonCommand, "Node/w-02", true},
		{"kubectl taint nodes w-01 dedicated=engine:NoSchedule", podObj("web-7d9-a", ""), KindWatsonCommand, "Node/w-01", true},
		{"kubectl delete pod engine-executor-1 -n analytics", podObj("engine-executor-1", ""), KindConsoleDelete, "Pod/engine-executor-1", false},
		{"kubectl delete pod engine-executor-1 -n analytics", podObj("engine-executor-0", ""), KindConsoleDelete, "StatefulSet/engine-executor", false},
		{"kubectl scale deployment web --replicas=5 -n analytics", podObj("web-7d9-b", ""), KindWatsonCommand, "Deployment/web", false},
		{"kubectl scale statefulset/engine-executor --replicas=5 -n analytics", firetest.Object{Cluster: "c1", Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}, KindWatsonCommand, "StatefulSet/engine-executor", false},
		{"kubectl rollout restart deployment -l app=web -n analytics", podObj("web-7d9-b", ""), KindWatsonCommand, "Deployment/web", false},
		{"kubectl rollout undo deployment/web -n analytics", podObj("web-7d9-a", ""), KindWatsonCommand, "Deployment/web", false},
		{"kubectl label pod web-7d9-a tier=front -n analytics", podObj("web-7d9-a", ""), KindWatsonCommand, "Pod/web-7d9-a", false},
		{"kubectl delete pods -l app=web -n analytics", podObj("web-7d9-a", ""), KindConsoleDelete, "Pod/web-7d9-a", false},
		{"helm upgrade engine --app -n analytics", podObj("engine-executor-0", ""), KindWatsonCommand, "StatefulSet/engine-executor", false},
		{"helm rollback engine 3 -n analytics", podObj("engine-executor-1", ""), KindWatsonCommand, "StatefulSet/engine-executor", false},
		{"helm uninstall engine -n analytics", podObj("engine-executor-0", ""), KindConsoleDelete, "StatefulSet/engine-executor", false},
	}
	for _, tc := range cases {
		c, clk := cluster(), &clock{t0}
		s := statefulSet()
		s.Labels = map[string]string{"app.kubernetes.io/managed-by": "Helm", "app.kubernetes.io/instance": "engine"}
		c.set("statefulsets", s)
		l := &log{}
		tr := tracker(c, clk, Options{Audit: l.read})
		tr.Scan("c1", t0)
		l.add(t0, watson.ActionApprove, "alice", tc.line, "")
		ch, ok := tr.UnderWay(ctx, tc.obj, t0)
		if !ok || ch.Kind != tc.kind || ch.On.Kind+"/"+ch.On.Name != tc.on || ch.OnNode != tc.node {
			t.Errorf("%s on %s: %+v %v", tc.line, tc.obj.Name, ch, ok)
		}
	}
	// Not one: a read, a dry run, a durable card's command (its card is
	// read instead), one on another cluster, one restored from a backup,
	// one on another namespace.
	c, clk := cluster(), &clock{t0}
	l := &log{}
	tr := tracker(c, clk, Options{Audit: l.read})
	tr.Scan("c1", t0)
	l.add(t0, watson.ActionApprove, "alice", "kubectl get pods -n analytics", "")
	l.add(t0, watson.ActionApprove, "alice", "kubectl delete pod engine-executor-0 -n analytics --dry-run=server", "")
	l.add(t0, watson.ActionApprove, "alice", "kubectl delete pod engine-executor-0 -n analytics", durable)
	l.add(t0, watson.ActionApprove, "alice", "kubectl delete pod engine-executor-0 -n shop", "")
	l.add(t0, watson.ActionCommand, "alice", "kubectl delete pod engine-executor-0 -n analytics", "kind=change")
	l.events = append(l.events, audit.Event{Time: t0, Action: watson.ActionApprove, Cluster: "c2", Detail: `command="kubectl delete pod engine-executor-0 -n analytics"`},
		audit.Event{Time: t0, Action: watson.ActionApprove, Cluster: "c1", Restored: "2026-12-01T00:00:00Z", Detail: `command="kubectl delete pod engine-executor-0 -n analytics"`})
	if ch, ok := tr.UnderWay(ctx, podObj("engine-executor-0", ""), t0); ok {
		t.Fatalf("%+v", ch)
	}
}

// A lapse or a refusal ends the command approved only when it names who
// approved it; a result ends it whoever stopped it. Two approvals of one
// command end in the order they were approved.
func TestTheEndOfAWatsonCommand(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	l := &log{}
	tr := tracker(c, clk, Options{Audit: l.read})
	tr.Scan("c1", t0)
	line := "kubectl cordon w-01"
	l.add(t0, watson.ActionApprove, "alice", line, "")
	l.add(t0.Add(time.Second), watson.ActionLapse, "bob", line, `reason="its objects changed"`)
	obj := podObj("web-7d9-a", "")
	if ch, ok := tr.UnderWay(ctx, obj, t0.Add(Settle+time.Minute)); !ok || !ch.Ended.IsZero() {
		t.Fatalf("bob's lapse ended alice's command: %+v %v", ch, ok)
	}
	l.add(t0.Add(2*time.Second), watson.ActionApprove, "bob", line, "")
	l.add(t0.Add(3*time.Second), watson.ActionResult, "carol", line, "stopped")
	later(clk, recordsFor)
	acts := tr.acts(ctx, "c1", false)
	if len(acts) != 2 || !acts[0].Ended.Equal(t0.Add(3*time.Second)) || !acts[1].Ended.IsZero() {
		t.Fatalf("%+v", acts)
	}
	l.add(t0.Add(4*time.Second), watson.ActionRefuse, "bob", line, `rule="changed"`)
	later(clk, recordsFor)
	acts = tr.acts(ctx, "c1", false)
	if len(acts) != 2 || !acts[1].Ended.Equal(t0.Add(4*time.Second)) {
		t.Fatalf("%+v", acts)
	}
}

func card(id, state string, approved time.Time, targets ...string) cards.Card {
	return cards.Card{ID: id, Proposal: cards.Proposal{Cluster: "c1", Title: "Restart the executors", Actions: []cards.Action{{Kind: cards.KindKubectl, Args: map[string]any{"command": "kubectl rollout restart statefulset/engine-executor -n analytics"}}}},
		State: state, Approvals: []cards.Decision{{By: cards.Person{Key: "alice"}, At: approved}}, Plans: []cards.Plan{{Targets: targets}}}
}

// A proposed change approved is under way on the objects its plans name
// until it is applied, and for the settle time after; one waiting or
// rejected is not.
func TestAnApprovedChangeIsUnderWayUntilAppliedAndSettles(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	list := []cards.Card{
		card("PC-1", cards.Approved, t0, "node w-03"),
		card("PC-2", cards.Queued, time.Time{}, "deployment analytics/web"),
		card("PC-3", cards.Rejected, t0, "deployment analytics/web"),
	}
	list[1].Approvals, list[2].Approvals = nil, nil
	tr := tracker(c, clk, Options{Cards: func(_ context.Context, cluster string) ([]cards.Card, error) {
		if cluster != "c1" {
			return nil, nil
		}
		return list, nil
	}})
	tr.Scan("c1", t0)
	// PC-1's plan names w-03, its command the StatefulSet.
	ch, ok := tr.UnderWay(ctx, podObj("other", "w-03"), t0)
	if !ok || ch.Kind != KindApprovedChange || ch.Ref != "PC-1" || !ch.OnNode || ch.Words != "proposed change PC-1: Restart the executors" {
		t.Fatalf("on the node its plan names: %+v %v", ch, ok)
	}
	if ch, ok := tr.UnderWay(ctx, podObj("engine-executor-1", ""), t0); !ok || ch.Ref != "PC-1" || ch.On.Kind != "StatefulSet" {
		t.Fatalf("on the workload its command names: %+v %v", ch, ok)
	}
	if ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), t0); ok {
		t.Fatalf("a card waiting or rejected: %+v", ch)
	}
	applied := t0.Add(time.Minute)
	list[0].State = cards.Applied
	list[0].History = []cards.Event{{At: applied, What: "applied"}}
	later(clk, recordsFor)
	settles(t, tr, podObj("other", "w-03"), applied, KindApprovedChange)
}

// A script's part on a node is in flight on everything on it, from its
// start to its end; a dry run and a node not started are not.
func TestAnAutomationRunIsInFlightOnTheNodesItRunsOn(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	runs := []automation.Run{
		{ID: 12, Script: "patch-kernel", Cluster: "c1", State: automation.RunRunning, Nodes: []automation.NodeResult{
			{Node: "w-01", State: automation.NodeRunning, Started: ptr.To(t0)}, {Node: "w-02", State: automation.NodeWaiting}}},
		{ID: 13, Script: "patch-kernel", Cluster: "c1", DryRun: true, State: automation.RunRunning, Nodes: []automation.NodeResult{{Node: "w-03", State: automation.NodeRunning, Started: ptr.To(t0)}}},
		{ID: 14, Script: "patch-kernel", Cluster: "c2", State: automation.RunRunning, Nodes: []automation.NodeResult{{Node: "w-03", State: automation.NodeRunning, Started: ptr.To(t0)}}},
	}
	tr := tracker(c, clk, Options{Runs: func(context.Context) ([]automation.Run, error) { return runs, nil }})
	tr.Scan("c1", t0)
	ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), t0)
	if !ok || ch.Kind != KindAutomationRun || !ch.OnNode || ch.On.Name != "w-01" || ch.Ref != "12" || ch.Words != "Automation run #12 of patch-kernel on node w-01" {
		t.Fatalf("on w-01: %+v %v", ch, ok)
	}
	for _, o := range []firetest.Object{podObj("web-7d9-b", ""), podObj("other", "")} {
		if ch, ok := tr.UnderWay(ctx, o, t0); ok {
			t.Fatalf("%s: %+v", o.Name, ch)
		}
	}
	ended := t0.Add(2 * time.Minute)
	runs[0].Nodes[0].State, runs[0].Nodes[0].Ended = automation.NodeChanged, ptr.To(ended)
	later(clk, recordsFor)
	settles(t, tr, podObj("web-7d9-a", ""), ended, KindAutomationRun)
	// A run interrupted with the node's part open ends with the run.
	runs[0].State, runs[0].Nodes[0].Ended, runs[0].Ended = automation.RunInterrupted, nil, ptr.To(ended)
	later(clk, recordsFor)
	settles(t, tr, podObj("web-7d9-a", ""), ended, KindAutomationRun)
}

// ActedOn is what was done through the console to the object, its
// workload or its node in the time: Watson commands, approved changes,
// script runs, fixes recorded on its case. Not what the cache shows, not a
// change on a sibling, not before or after the time.
func TestActedOnIsWhatTheConsoleDidToTheObjectInTheTime(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	l := &log{}
	from, to := t0.Add(time.Minute), t0.Add(31*time.Minute)
	l.add(t0, watson.ActionApprove, "alice", "kubectl cordon w-01", "")                                                  // before
	l.add(t0.Add(2*time.Minute), watson.ActionApprove, "alice", "kubectl delete pod engine-executor-1 -n analytics", "") // a sibling
	l.add(t0.Add(3*time.Minute), watson.ActionApprove, "alice", "kubectl rollout restart statefulset engine-executor -n analytics", "")
	l.add(t0.Add(40*time.Minute), watson.ActionApprove, "alice", "kubectl drain w-01", "") // after
	runs := []automation.Run{{ID: 7, Script: "net-reset", Cluster: "c1", State: automation.RunSucceeded, Nodes: []automation.NodeResult{
		{Node: "w-01", State: automation.NodeChanged, Started: ptr.To(t0.Add(4 * time.Minute)), Ended: ptr.To(t0.Add(5 * time.Minute))}}}}
	fx := []fixes.Fix{
		{ID: "F-3", Cluster: "c1", Resource: "analytics/Pod/engine-executor-0", Cases: []fixes.Seen{{Case: "C-12", At: t0.Add(6 * time.Minute)}}},
		{ID: "F-4", Cluster: "c1", Resource: "the disk of w-01 at 90%", Cases: []fixes.Seen{{Case: "C-13", At: t0.Add(6 * time.Minute)}}},
		{ID: "F-5", Cluster: "c2", Resource: "analytics/Pod/engine-executor-0", Cases: []fixes.Seen{{Case: "C-14", At: t0.Add(6 * time.Minute)}}},
	}
	list := []cards.Card{card("PC-9", cards.Applied, t0.Add(7*time.Minute), "statefulset analytics/engine-executor", "replicaset analytics/web-7d9")}
	tr := tracker(c, clk, Options{Audit: l.read, Runs: func(context.Context) ([]automation.Run, error) { return runs, nil },
		Fixes: func(context.Context) ([]fixes.Fix, error) { return fx, nil },
		Cards: func(context.Context, string) ([]cards.Card, error) { return list, nil }})
	tr.Scan("c1", t0)
	// The cache shows a rollout too: not an act of the console's.
	s := statefulSet()
	s.Status.UpdateRevision = "r2"
	c.set("statefulsets", s)
	clk.t = t0.Add(3 * time.Minute)
	tr.Scan("c1", clk.t)
	got, err := tr.ActedOn(ctx, podObj("engine-executor-0", ""), from, to)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, ch := range got {
		kinds = append(kinds, ch.Kind+":"+ch.On.Kind+"/"+ch.On.Name)
	}
	want := "watson-command:StatefulSet/engine-executor,automation-run:Node/w-01,case-fix:Pod/engine-executor-0,approved-change:StatefulSet/engine-executor"
	if strings.Join(kinds, ",") != want {
		t.Fatalf("got %s\nwant %s", strings.Join(kinds, ","), want)
	}
	if got[2].Ref != "F-3" || got[2].Words != "fix F-3 recorded on case C-12" {
		t.Fatalf("the fix: %+v", got[2])
	}
	// A source that cannot be read is said, and the others still answer.
	tr.o.Fixes = func(context.Context) ([]fixes.Fix, error) { return nil, errors.New("the fixes are away") }
	tr.rec.fixesAt = time.Time{}
	got, err = tr.ActedOn(ctx, podObj("engine-executor-0", ""), from, to)
	if err == nil || len(got) != 3 {
		t.Fatalf("%v %+v", err, got)
	}
}

// What a Watson plan, a case and a command name.
func TestTargetsCaseObjectsAndCommands(t *testing.T) {
	for in, want := range map[string]string{
		"deployment shop/web": "Deployment shop web", "statefulset analytics/engine-executor": "StatefulSet analytics engine-executor",
		"node worker-002": "Node  worker-002", "release shop/web": "Release shop web", "pod shop/web-1": "Pod shop web-1",
		"host db-1": "", "fleet f-1": "", "deployment": "", "node ": "", "service shop/web": "",
	} {
		p, ok := targetPlace(in)
		got := ""
		if ok {
			got = p.kind + " " + p.ns + " " + p.name
		}
		if got != want {
			t.Errorf("target %q: %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"shop/Pod/web-1": "Pod shop web-1", "Node/worker-002": "Node  worker-002", "analytics/StatefulSet/engine": "StatefulSet analytics engine",
		"the disk of db-1 at 90%": "", "shop/Service/web": "", "Pod/x": "", "/Pod/x": "",
	} {
		p, ok := caseObjectPlace(in)
		got := ""
		if ok {
			got = p.kind + " " + p.ns + " " + p.name
		}
		if got != want {
			t.Errorf("case object %q: %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		`command="kubectl cordon w-1" requested_by="a"`: "kubectl cordon w-1|requested_by=\"a\"",
		`command="kubectl get pods -l \"a=b\""`:         `kubectl get pods -l "a=b"|`,
		`kind=change command="x"`:                       "",
		`command=kubectl`:                               "",
	} {
		line, rest, ok := commandOf(in)
		got := ""
		if ok {
			got = line + "|" + strings.TrimSpace(rest)
		}
		if got != want {
			t.Errorf("detail %q: %q, want %q", in, got, want)
		}
	}
}

// Acted is everything done through the console to the cluster in the time,
// each once with what its record names, in time order; one on nothing the
// console knows as an object is there with the record's own words, and is
// still on no object's timeline and under way on none (MX-47).
func TestActedIsWhatTheConsoleDidToTheClusterInTheTime(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	l := &log{}
	from, to := t0.Add(time.Minute), t0.Add(31*time.Minute)
	l.add(t0, watson.ActionApprove, "alice", "kubectl cordon w-01", "") // before
	l.add(t0.Add(2*time.Minute), watson.ActionApprove, "alice", "kubectl rollout restart statefulset engine-executor -n analytics", "")
	l.add(t0.Add(3*time.Minute), watson.ActionApprove, "alice", "helm rollback engine 3 -n analytics", "")
	l.add(t0.Add(4*time.Minute), watson.ActionApprove, "alice", "kubectl annotate storageclass fast tier=1", "")
	l.add(t0.Add(5*time.Minute), watson.ActionApprove, "alice", "kubectl get pods -n analytics", "")
	l.add(t0.Add(40*time.Minute), watson.ActionApprove, "alice", "kubectl drain w-01", "") // after
	runs := []automation.Run{{ID: 7, Script: "net-reset", Cluster: "c1", State: automation.RunSucceeded, Nodes: []automation.NodeResult{
		{Node: "w-01", State: automation.NodeChanged, Started: ptr.To(t0.Add(6 * time.Minute)), Ended: ptr.To(t0.Add(7 * time.Minute))}}}}
	fx := []fixes.Fix{
		{ID: "F-3", Cluster: "c1", Resource: "analytics/Pod/engine-executor-0", Cases: []fixes.Seen{{Case: "C-12", At: t0.Add(8 * time.Minute)}}},
		{ID: "F-4", Cluster: "c1", Resource: "the disk of w-01 at 90%", Cases: []fixes.Seen{{Case: "C-13", At: t0.Add(9 * time.Minute)}}},
		{ID: "F-5", Cluster: "c2", Resource: "analytics/Pod/engine-executor-0", Cases: []fixes.Seen{{Case: "C-14", At: t0.Add(9 * time.Minute)}}},
	}
	list := []cards.Card{card("PC-9", cards.Applied, t0.Add(10*time.Minute), "statefulset analytics/engine-executor", "deployment analytics/web")}
	tr := tracker(c, clk, Options{Audit: l.read, Runs: func(context.Context) ([]automation.Run, error) { return runs, nil },
		Fixes: func(context.Context) ([]fixes.Fix, error) { return fx, nil },
		Cards: func(context.Context, string) ([]cards.Card, error) { return list, nil }})
	tr.Scan("c1", t0)
	acted := func() ([]string, error) {
		got, err := tr.Acted(ctx, "c1", from, to)
		var out []string
		for _, a := range got {
			var on []string
			for _, o := range a.Objects {
				if o.Cluster != "c1" {
					t.Errorf("%s on %+v", a.Words, o)
				}
				on = append(on, o.Kind+" "+o.Namespace+"/"+o.Name)
			}
			out = append(out, a.Words+" -> "+strings.Join(on, ", ")+a.Named)
		}
		return out, err
	}
	got, err := acted()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Watson: kubectl rollout restart statefulset engine-executor -n analytics -> StatefulSet analytics/engine-executor",
		"Watson: helm rollback engine 3 -n analytics -> HelmRelease analytics/engine",
		"Watson: kubectl annotate storageclass fast tier=1 -> ",
		"Automation run #7 of net-reset on node w-01 -> Node /w-01",
		"fix F-3 recorded on case C-12 -> Pod analytics/engine-executor-0",
		"fix F-4 recorded on case C-13 -> the disk of w-01 at 90%",
		"proposed change PC-9: Restart the executors -> StatefulSet analytics/engine-executor, Deployment analytics/web",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// On no object, they are on none's timeline and under way on none.
	on, err := tr.ActedOn(ctx, firetest.Object{Cluster: "c1", Kind: "Node", Name: "w-01"}, from, to)
	if err != nil || len(on) != 1 || on[0].Kind != KindAutomationRun {
		t.Fatalf("%v %+v", err, on)
	}
	if ch, ok := tr.UnderWay(ctx, firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "elsewhere", Name: "x"}, t0.Add(4*time.Minute)); ok {
		t.Fatalf("under way on a pod it does not name: %+v", ch)
	}
	// A source that cannot be read is said, and the others still answer.
	tr.o.Fixes = func(context.Context) ([]fixes.Fix, error) { return nil, errors.New("the fixes are away") }
	tr.rec.fixesAt = time.Time{}
	if got, err := acted(); err == nil || len(got) != 5 {
		t.Fatalf("%v %v", err, got)
	}
}

// A Watson command on any object of a namespace names it (MX-49): a
// ConfigMap, a Secret, a Service, an Ingress, a claim, every Secret of a
// namespace. One on an object of no namespace but a node (a namespace, a
// storage class) or of a custom kind names none. A command on a Secret is
// said with the values it sets hidden, and its record is found by the start
// of its line, before the first of them. The Detector still follows pods,
// workloads and nodes alone: none of these is under way on, or acted on, a
// claim.
func TestAWatsonCommandOnAnyObjectOfANamespaceMX49(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	l := &log{}
	lines := []string{
		"kubectl annotate configmap app-config -n shop note=v2 --overwrite",
		"kubectl delete secret db-creds -n shop",
		"kubectl annotate secret db-creds -n shop --overwrite password=hunter2",
		"kubectl label secrets -l app=pay team=red -n shop --overwrite",
		`kubectl patch pvc data-0 -n shop --type merge -p '{"spec":{"resources":{"requests":{"storage":"150Gi"}}}}'`,
		"kubectl label svc web tier=front -n shop",
		"kubectl annotate ingress.networking.k8s.io/web note=x -n shop --overwrite",
		"kubectl label namespace shop team=red",
		"kubectl annotate storageclass fast tier=1",
		"kubectl label configmap/app-config namespace/shop team=red -n shop",
		"kubectl annotate certificates.cert-manager.io web note=x -n shop",
	}
	for i, line := range lines {
		// As Watson records it (DB-74).
		l.add(t0.Add(time.Duration(i+2)*time.Minute), watson.ActionApprove, "alice", watson.MaskLine(line), "")
	}
	tr := tracker(c, clk, Options{Audit: l.read})
	tr.Scan("c1", t0)
	got, err := tr.Acted(ctx, "c1", t0, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range got {
		var on []string
		for _, o := range a.Objects {
			on = append(on, o.Kind+" "+o.Namespace+"/"+o.Name)
		}
		out = append(out, a.Kind+" "+a.Words+" -> "+strings.Join(on, ", "))
	}
	want := []string{
		"watson-command Watson: kubectl annotate configmap app-config -n shop note=v2 --overwrite -> ConfigMap shop/app-config",
		"console-delete Watson: kubectl delete secret db-creds -n shop -> Secret shop/db-creds",
		"watson-command Watson: kubectl annotate secret db-creds --overwrite password=*** -n shop -> Secret shop/db-creds",
		"watson-command Watson: kubectl label secrets --selector=*** team=*** --overwrite -n shop -> Namespace shop/shop",
		`watson-command Watson: kubectl patch pvc data-0 -n shop --type merge -p '{"spec":{"resources":{"requests":{"storage":"150Gi"}}}}' -> PersistentVolumeClaim shop/data-0`,
		"watson-command Watson: kubectl label svc web tier=front -n shop -> Service shop/web",
		"watson-command Watson: kubectl annotate ingress.networking.k8s.io/web note=x -n shop --overwrite -> Ingress shop/web",
		"watson-command Watson: kubectl label namespace shop team=red -> ",
		"watson-command Watson: kubectl annotate storageclass fast tier=1 -> ",
		"watson-command Watson: kubectl label configmap/app-config namespace/shop team=red -n shop -> ConfigMap shop/app-config",
		"watson-command Watson: kubectl annotate certificates.cert-manager.io web note=x -n shop -> ",
	}
	if strings.Join(out, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(out, "\n"), strings.Join(want, "\n"))
	}
	for _, a := range got {
		if strings.Contains(a.Words, "hunter2") || strings.Contains(a.Words, "pay") || strings.Contains(a.Search, "hunter2") {
			t.Errorf("a Secret's value: %+v", a)
		}
	}
	// What names more than objects of a namespace says so; a Secret's
	// record is found by the start of its line.
	for i, w := range []struct {
		others bool
		search string
	}{{false, ""}, {false, "kubectl delete secret db-creds -n shop"}, {false, "kubectl annotate secret db-creds -n shop --overwrite"}, {false, "kubectl label secrets -l"},
		{false, ""}, {false, ""}, {false, ""}, {true, ""}, {true, ""}, {true, ""}, {true, ""}} {
		if got[i].Others != w.others || got[i].Search != w.search {
			t.Errorf("%s: others %v, search %q", got[i].Words, got[i].Others, got[i].Search)
		}
	}
	// Under way on, and acted on, nothing the Detector follows but the
	// claim, which it follows since MX-53.
	claim := firetest.Object{Cluster: "c1", Kind: "PersistentVolumeClaim", Namespace: "shop", Name: "data-0"}
	if ch, ok := tr.UnderWay(ctx, claim, t0.Add(6*time.Minute)); !ok || ch.On != claim {
		t.Errorf("under way on the claim: %+v %v", ch, ok)
	}
	if on, err := tr.ActedOn(ctx, claim, t0, t0.Add(time.Hour)); err != nil || len(on) != 1 {
		t.Errorf("acted on the claim: %v %+v", err, on)
	}
	if on, err := tr.ActedOn(ctx, firetest.Object{Cluster: "c1", Kind: "ConfigMap", Namespace: "shop", Name: "app-config"}, t0, t0.Add(time.Hour)); err != nil || len(on) != 0 {
		t.Errorf("acted on the ConfigMap: %v %+v", err, on)
	}
}

// The kinds of Kubernetes' own in a namespace that Watson knows each have
// their kind's name.
func TestEveryNamespacedKindHasItsName(t *testing.T) {
	for _, gr := range watson.NamespacedResources() {
		if namespacedKinds[gr.Resource] == "" {
			t.Errorf("no kind for %s", gr)
		}
	}
	for typ, want := range map[string]string{"cm": "ConfigMap", "secret": "Secret", "pvc": "PersistentVolumeClaim", "ing": "Ingress", "deploy": "Deployment",
		"configmaps.v1.": "ConfigMap", "configmaps.example.com": "", "namespace": "", "storageclass": "", "clusterrole": "", "certificates.cert-manager.io": "", "pv": ""} {
		if got := commandKind(typ); got != want {
			t.Errorf("%s: %q, want %q", typ, got, want)
		}
	}
}
