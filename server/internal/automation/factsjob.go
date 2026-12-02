package automation

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/schedule"
)

// --- The job Node facts (owner-44) ---
//
// Facts were read only by Refresh and by a script that declares them, so
// a node paired since had none, and others' were weeks old. This job
// reads every paired node and host of the clusters it covers, with the
// same one fixed script, over SSH, as nobody. It is a job like the others
// (package jobs): off at first, on the leader, once for each time, each
// run kept. It has no agent, and makes no finding, proposal or change, so
// nothing of it waits for approval; what starts it is a SuperAdmin's
// (jobs.Kind.SuperAdmin), as Automation is. Nothing is read right after a
// pairing.

// KindFacts is the job's kind, and its id.
const KindFacts = "node-facts"

// FactsTarget is a node or host paired for SSH; Skip says why it is not
// read now (asleep, not ready, its host key changed), "" when it is.
type FactsTarget struct {
	Name string
	Skip string
}

// FactsJob is what the job Node facts works with.
type FactsJob struct {
	// Engine reads the nodes, over SSH as nobody, so many at once
	// (FactsParallelOption); nil while Automation is off.
	Engine *Engine
	// Off says why this console reads nothing over SSH now (Automation
	// off, toolbox.ssh.enabled off); "" when it may.
	Off func() string
	// Targets are a cluster's paired nodes and hosts.
	Targets func(ctx context.Context, cluster string) ([]FactsTarget, error)
	// Audit records what each run read on each cluster; nil records none.
	Audit *audit.Log
}

// Kind is the job's kind.
func (f FactsJob) Kind() jobs.Kind {
	return jobs.Kind{ID: KindFacts, Label: "Node facts", Order: 55,
		Does:        "The facts of every paired node and host (operating system, kernel, hardware, disks, services), read over SSH and shown in its drawer",
		Reads:       "Each paired node and host of the clusters it covers, over SSH as nobody, with 221B's one fixed, read-only facts script, 20 at a time by default (automation.facts_parallel in All options), on a read-only connection too. It skips those asleep, shut down or not ready, and what Automation may not reach. No agent, no AI and no AI budget.",
		Proposes:    "A report of which nodes were read, skipped or did not answer. It makes no findings, proposals or changes. A node that does not answer keeps the facts read before.",
		Default:     jobs.When{Schedule: &schedule.Spec{Kind: schedule.Daily, At: "04:00"}},
		Schedulable: true,
		Single:      true,
		NoFindings:  true,
		SuperAdmin:  true,
		Run:         f.run,
	}
}

// factsWhy is a node with why it was skipped or did not answer.
type factsWhy struct{ node, why string }

// factsRead is what a run read on one cluster.
type factsRead struct {
	name            string
	read            []string
	failed, skipped []factsWhy
	// err says why none of it, or not all, could be read or kept.
	err string
}

func (f FactsJob) run(ctx context.Context, env *jobs.RunEnv) (jobs.Outcome, error) {
	off := ""
	if f.Off != nil {
		off = f.Off()
	}
	if off == "" && f.Engine == nil {
		off = "Automation is off on this console"
	}
	if off != "" {
		return jobs.Outcome{Report: "## Node facts\n\nNothing was read: " + off + "\n"}, errors.New("nothing was read: " + off)
	}
	var out jobs.Outcome
	var all []factsRead
	var errs []string
	asked, read := 0, 0
	for _, cluster := range env.Clusters {
		if ctx.Err() != nil {
			break
		}
		c := f.readCluster(ctx, env, cluster)
		all = append(all, c)
		asked += len(c.read) + len(c.failed)
		read += len(c.read)
		if c.err != "" && ctx.Err() == nil {
			out.Failed = append(out.Failed, cluster)
			errs = append(errs, c.name+": "+c.err)
			env.Note("%s: %s", c.name, c.err)
		}
	}
	out.Report, out.Facts = factsReport(all)
	switch {
	case ctx.Err() != nil:
		return out, ctx.Err()
	case len(errs) > 0 && len(errs) == len(all):
		return out, errors.New("no cluster's nodes could be read")
	case asked > 0 && read == 0:
		// Some not answering is in the report; none answering is a run
		// that failed.
		return out, fmt.Errorf("none of the %d nodes and hosts asked answered", asked)
	}
	return out, nil
}

// readCluster reads a cluster's paired nodes and hosts, and audits it.
func (f FactsJob) readCluster(ctx context.Context, env *jobs.RunEnv, cluster string) factsRead {
	c := factsRead{name: env.ClusterName(cluster)}
	targets, err := f.Targets(ctx, cluster)
	if err != nil {
		c.err = oneLine(err.Error())
		return c
	}
	var nodes []string
	for _, t := range targets {
		if t.Skip != "" {
			c.skipped = append(c.skipped, factsWhy{t.Name, oneLine(t.Skip)})
		} else {
			nodes = append(nodes, t.Name)
		}
	}
	if len(nodes) == 0 {
		return c
	}
	// The job and its run are the SSH key ID's, which each node's own log
	// keeps.
	got, err := f.Engine.CollectFacts(ctx, cluster, nodes, Who{Name: fmt.Sprintf("job %s %s", env.Job.ID, env.RunID)})
	for _, n := range got {
		switch {
		case n.Error == "":
			c.read = append(c.read, n.Node)
		case ctx.Err() == nil:
			// A run cut short says nothing of the nodes it was asking.
			c.failed = append(c.failed, factsWhy{n.Node, oneLine(n.Error)})
		}
	}
	if err != nil && ctx.Err() == nil {
		c.err = oneLine(err.Error())
	}
	f.record(ctx, env, cluster, nodes, c)
	return c
}

// record audits what a run read on a cluster: the job, its run and what
// started it, and each node asked.
func (f FactsJob) record(ctx context.Context, env *jobs.RunEnv, cluster string, nodes []string, c factsRead) {
	if f.Audit == nil {
		return
	}
	outcome := audit.OutcomeOK
	switch {
	case ctx.Err() != nil:
		outcome = audit.OutcomeStopped
	case c.err != "" || len(c.read) == 0:
		outcome = audit.OutcomeFailed
	}
	d := fmt.Sprintf("Watson via the facts script, as nobody, for the job %s, %s (%s): %s asked, %s answered", env.Kind.Label, env.RunID, env.Trigger.What, count(len(nodes)), listOf(c.read))
	if len(c.failed) > 0 {
		names := make([]string, len(c.failed))
		for i, x := range c.failed {
			names[i] = x.node
		}
		d += ", " + listOf(names) + " did not"
	}
	if outcome == audit.OutcomeStopped {
		d += "; stopped before the others answered (" + strings.Join(nodes, ", ") + ")"
	}
	if c.err != "" {
		d += "; " + c.err
	}
	f.Audit.Record(audit.Event{Action: audit.ActionAutomationRun, Who: audit.Who{Subject: "221b", Name: "job " + env.Job.ID}, Cluster: cluster, Target: "facts", Outcome: outcome, Detail: d})
}

// factsReport is the run's report, in Markdown, and its counts for the
// run's drawer.
func factsReport(all []factsRead) (string, []jobs.Fact) {
	var b strings.Builder
	read, failed, skipped := 0, 0, 0
	for _, c := range all {
		read, failed, skipped = read+len(c.read), failed+len(c.failed), skipped+len(c.skipped)
	}
	fmt.Fprintf(&b, "## Node facts\n\n%d read, %d skipped, %d did not answer.\n", read, skipped, failed)
	if read+failed+skipped == 0 {
		b.WriteString("\nNo node or host of these clusters is paired for SSH.\n")
	}
	for _, c := range all {
		if len(c.read)+len(c.failed)+len(c.skipped) == 0 && c.err == "" {
			continue
		}
		fmt.Fprintf(&b, "\n### %s\n\n", c.name)
		if c.err != "" {
			fmt.Fprintf(&b, "Not all of it could be read or kept: %s\n\n", c.err)
		}
		if len(c.read) > 0 {
			fmt.Fprintf(&b, "**Read:** %s\n\n", strings.Join(c.read, ", "))
		}
		whys(&b, "Did not answer (the facts read before are kept)", c.failed)
		whys(&b, "Skipped", c.skipped)
	}
	facts := []jobs.Fact{{Label: "Read", Text: count(read)}}
	if skipped > 0 {
		facts = append(facts, jobs.Fact{Label: "Skipped", Text: count(skipped)})
	}
	if failed > 0 {
		facts = append(facts, jobs.Fact{Label: "Did not answer", Text: count(failed), Tone: "warn"})
	}
	return b.String(), facts
}

func whys(b *strings.Builder, head string, list []factsWhy) {
	if len(list) == 0 {
		return
	}
	fmt.Fprintf(b, "**%s:**\n\n", head)
	for _, x := range list {
		fmt.Fprintf(b, "- %s: %s\n", x.node, x.why)
	}
	b.WriteString("\n")
}

// count says how many nodes and hosts.
func count(n int) string {
	if n == 1 {
		return "1 node or host"
	}
	return fmt.Sprintf("%d nodes and hosts", n)
}

// listOf is the names, or "none".
func listOf(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// oneLine keeps a reason to one line of a report, not a page of one.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = strings.ToValidUTF8(s[:300], "") + "…"
	}
	return s
}
