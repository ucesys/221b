package main

import (
	"testing"

	"github.com/ucesys/221b/server/internal/ai/auto"
	"github.com/ucesys/221b/server/internal/jobs"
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
