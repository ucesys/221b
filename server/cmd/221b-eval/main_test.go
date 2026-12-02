package main

import (
	"strings"
	"testing"
)

// TestEveryAnswerFinishesUnderRequireAnswers: with -require-answers (the
// fake API's run in CI, MIN=0), a case or a UI task whose conversation
// ended in an error, or not done, fails the run; a wrong answer that
// finished does not (workflows#15).
func TestEveryAnswerFinishesUnderRequireAnswers(t *testing.T) {
	done := result{evalCase: evalCase{ID: "crashloop"}, Status: "done"}
	missing := result{evalCase: evalCase{ID: "pending"}, Status: "done", Missing: []string{"Pending"}}
	if got := unanswered([]result{done, missing}, []uiResult{{ID: "ui-nodes", Status: "done"}}); len(got) != 0 {
		t.Fatalf("finished answers, right or wrong, are answers: %v", got)
	}
	failed := result{evalCase: evalCase{ID: "oom"}, Status: "error", Error: "the Claude API answered 400"}
	ask := result{evalCase: evalCase{ID: "image"}, Error: "POST /api/v1/sherlock/ask: 403"}
	ui := uiResult{ID: "ui-alerts", Status: "error", AnswerError: "the Claude API answered 400"}
	timedOut := uiResult{ID: "ui-pods", Error: "timed out"}
	got := unanswered([]result{done, failed, ask}, []uiResult{ui, timedOut})
	if len(got) != 4 {
		t.Fatalf("want the four that did not finish, got %v", got)
	}
	for i, want := range []string{"oom", "image", "ui-alerts", "ui-pods"} {
		if !strings.Contains(got[i], want) {
			t.Errorf("line %d is %q, want it to name %s", i, got[i], want)
		}
	}
	if !strings.Contains(got[0], "400") || !strings.Contains(got[2], "400") {
		t.Errorf("the lines say why: %v", got)
	}
}
