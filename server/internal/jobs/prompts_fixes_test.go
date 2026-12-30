package jobs

import (
	"context"
	"strings"
	"testing"
)

// The task a job's agent is asked again with holds the rules of the first:
// asked for the block alone, it had nothing to say what its fields mean
// (PT-08; PM-C6).
func TestTheSecondTryKeepsTheRulesPT08(t *testing.T) {
	a := &seqAgents{texts: []string{"I looked, and then I was cut", sampleBlock}}
	w := setup(t)
	w.s.SetAgents(a)
	e := &RunEnv{s: w.s, Kind: Kind{ID: KindAudit, Label: "Nightly audit", Agent: agentAuditor}, Job: Job{ID: KindAudit}}
	task := "Rules: pod.no-limits means no limits.\n\n" + OutputFormat
	if p, err := e.AskParsed(context.Background(), "local", task, "local"); err != nil || len(p.Findings) != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	if len(a.tasks) != 2 || !strings.HasPrefix(a.tasks[1], task+"\n\n"+RepairTask) || strings.Count(a.tasks[1], OutputFormat) != 1 {
		t.Errorf("the second task: %q", a.tasks[1])
	}
}
