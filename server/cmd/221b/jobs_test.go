package main

import (
	"errors"
	"testing"

	"github.com/ucesys/221b/server/internal/ai/auto"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// The jobs' keys (Phase 12) are bounded in their ConfigMap of before. The
// runs no longer trim themselves to it (DB-80).
func TestTheJobsKeysHaveRoom(t *testing.T) {
	l := limits(objRuns)
	if l[jobs.JobsKey].Bytes == 0 || l[jobs.RunsKey].Bytes == 0 {
		t.Fatalf("the jobs' keys have no limit: %+v", l)
	}
	if jobs.DefaultRunsBytes > l[jobs.RunsKey].Bytes {
		t.Fatalf("the runs' default is %d bytes of their %d", jobs.DefaultRunsBytes, l[jobs.RunsKey].Bytes)
	}
}

// ai#6: the limits a step's rules weighed reach the tasks it hands over:
// an open P0 or P1 case, and the share of the job's day budget spent.
func TestAStepsLimitsReachItsHandOvers(t *testing.T) {
	if runLimits(nil) != nil {
		t.Fatal("limits for no step")
	}
	for p, urgent := range map[int]bool{-1: false, 0: true, 1: true, 2: false} {
		l := runLimits(&jobs.AutoStep{Input: auto.RunInput{CasePriority: p, DayShare: 0.85}})
		if l.Urgent != urgent || l.DayShare != 0.85 {
			t.Fatalf("P%d: %+v", p, l)
		}
	}
}

// cmd-221b#11: a step refused before its first call (its agent's cap)
// reports no move up, nor a model it never ran on.
func TestAStepRefusedBeforeItsCallReportsNoMoveUp(t *testing.T) {
	agent := sherlock.Agent{ProviderName: "Anthropic"}
	r := stepResult(agent, sherlock.RunResult{Model: auto.Sonnet, Err: errors.New("the Auditor's daily cap is reached")}, auto.Haiku)
	if r.MovedUpFrom != "" || r.Err == nil {
		t.Fatalf("refused: %+v", r)
	}
	r = stepResult(agent, sherlock.RunResult{Model: auto.Sonnet, PickBy: auto.ByRules, Effort: auto.Medium}, auto.Haiku)
	if r.MovedUpFrom != auto.Haiku || r.Provider != "Anthropic" || r.Effort != auto.Medium {
		t.Fatalf("ran: %+v", r)
	}
}
