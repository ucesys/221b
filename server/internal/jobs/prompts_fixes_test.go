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

// An alert's diagnosis is told when it began (PT-26): from the event that
// has it, else from the history of alerts, and nothing where neither says.
func TestADiagnosisIsToldWhenTheAlertBegan(t *testing.T) {
	began := time.Date(2026, 12, 30, 6, 33, 10, 0, time.UTC)
	for _, c := range []struct {
		name    string
		own     time.Time
		history func(context.Context, Alert) (time.Time, bool)
		want    string
	}{
		{"its own", began, func(context.Context, Alert) (time.Time, bool) { return began.Add(time.Hour), true }, "\nbegan: 2026-12-30 06:33 UTC\n"},
		{"from the history", time.Time{}, func(_ context.Context, a Alert) (time.Time, bool) { return began, a.Name == "web-0" }, "\nbegan: 2026-12-30 06:33 UTC\n"},
		{"not in the history", time.Time{}, func(context.Context, Alert) (time.Time, bool) { return time.Time{}, false }, ""},
		{"no history", time.Time{}, nil, ""},
	} {
		w := setup(t)
		w.s.o.Alerts = func(context.Context) []Alert {
			return []Alert{{Cluster: "local", Kind: "pod", Severity: SeverityError, Name: "web-0", Namespace: "shop", Status: "CrashLoopBackOff", Began: c.own}}
		}
		w.s.SetAlertBegan(c.history)
		w.s.RegisterBuiltins()
		w.agents.text = "Fine.\n\n```json\n{\"findings\": []}\n```"
		on(t, w.s, KindAlert, Change{Clusters: &[]string{"local"}})
		if _, err := w.s.RunNow(context.Background(), KindAlert, Person{Email: "bob"}); err != nil {
			t.Fatal(err)
		}
		w.s.Wait()
		w.agents.mu.Lock()
		task := w.agents.calls[len(w.agents.calls)-1].Task
		w.agents.mu.Unlock()
		if c.want == "" && strings.Contains(task, "began:") || !strings.Contains(task, c.want) {
			t.Errorf("%s: %s", c.name, task[:500])
		}
	}
}

// The digest is asked for findings alone (PT-31): no proposal, re-check or
// exception, and what it answers is read as every run's block is.
func TestTheDigestIsAskedForFindingsAlone(t *testing.T) {
	for _, gone := range []string{"proposals", "rechecked", "covered", "expectedWhy", "kubectl"} {
		if strings.Contains(FindingsFormat, gone) {
			t.Errorf("the digest is still asked for %q", gone)
		}
	}
	// What the two forms share is said the same way.
	for _, same := range []string{`"check": "a validation rule's id given above, or other.<slug>"`, `"confidence": "confirmed|likely"`, "critical when a service is down, data is at risk or access is open now", "why none of the ids given fits"} {
		if !strings.Contains(FindingsFormat, same) || !strings.Contains(OutputFormat, same) {
			t.Errorf("not in both forms: %q", same)
		}
	}
	w := setup(t)
	w.s.RegisterBuiltins()
	w.agents.text = "A quiet day.\n\n```json\n{\"findings\": [{\"severity\": \"warning\", \"check\": \"other.late-backup\", \"title\": \"The backup is late\", \"detail\": \"Two days.\", \"evidence\": [\"no run\"], \"cluster\": \"local\", \"resource\": \"shop/CronJob/backup\", \"confidence\": \"likely\", \"checkWhy\": \"A backup that did not run; no id says it.\"}]}\n```"
	on(t, w.s, KindDigest, Change{Clusters: &[]string{"local"}})
	run, err := w.s.RunNow(context.Background(), KindDigest, Person{Email: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	w.s.Wait()
	w.agents.mu.Lock()
	task := w.agents.calls[len(w.agents.calls)-1].Task
	w.agents.mu.Unlock()
	if !strings.HasSuffix(task, FindingsFormat) || strings.Contains(task, OutputFormat) {
		t.Errorf("the digest's task ends:\n%s", task[max(0, len(task)-800):])
	}
	got, _ := w.s.GetRun(context.Background(), run.ID)
	if len(got.Findings) != 1 || got.Findings[0].Check != "other.late-backup" || got.Report != "A quiet day." {
		t.Errorf("read back: %+v", got)
	}
}
