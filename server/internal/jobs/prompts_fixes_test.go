package jobs

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
)

// The digest of a busy day says what it was not given: how many records
// there were and what the older ones did, so that it does not call the
// last hours the day (PT-09).
func TestTheDigestSaysWhatItWasNotGivenPT09(t *testing.T) {
	at := day1.Add(12 * time.Hour)
	digest := func(n int) []string {
		log := audit.New(audit.Options{Out: io.Discard, Store: &audit.MemoryStore{Keep: 1000}, Now: func() time.Time { return at }})
		for i := range n {
			action := "resource.edit"
			if i < 7 {
				// The day's first: what a digest of its last hours misses.
				action = "resource.delete"
			}
			log.Record(audit.Event{Time: at.Add(-time.Duration(n-i) * time.Minute), Action: action, Target: fmt.Sprintf("shop/Deployment/web-%d", i), Who: audit.Who{Email: "ann@corp.example"}})
		}
		w := setup(t)
		s := New(Options{Backend: w.kv, Kinds: w.kinds, Agents: w.agents, Audit: log, Now: func() time.Time { return at }})
		t.Cleanup(s.Stop)
		events, _ := s.digestLines(context.Background(), at.Add(-24*time.Hour))
		return events
	}
	got := digest(320)
	if want := "(the newest 300 of the day's 320 records; the 20 older ones, by action: resource.delete 7, resource.edit 13)"; len(got) != 301 || got[300] != want {
		t.Errorf("%d lines, the last: %q, want %q", len(got), got[len(got)-1], want)
	}
	if got := digest(5); len(got) != 5 || strings.Contains(strings.Join(got, "\n"), "older ones") {
		t.Errorf("a quiet day: %q", got)
	}
}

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
