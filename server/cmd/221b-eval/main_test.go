package main

import (
	"slices"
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

// Each metric tool has a question (MX-15), graded by the facts the answer
// names and by the tool it called: a right answer that did not read the
// metrics does not pass, nor one that read them and missed a fact.
func TestEachMetricToolHasAQuestionGradedByFacts(t *testing.T) {
	asked := map[string]bool{}
	for _, k := range metricCases() {
		if len(k.Must) == 0 || len(k.Tools) != 1 || k.Question == "" {
			t.Errorf("%s is not graded by facts and a tool: %+v", k.ID, k)
		}
		asked[k.Tools[0]] = true
	}
	if !asked["list_metrics"] || !asked["query_metrics"] || len(asked) != 2 {
		t.Errorf("the tools asked of: %v", asked)
	}
	k := metricCases()[1]
	for _, c := range []struct {
		answer string
		tools  []string
		pass   bool
	}{
		{"executor-3 dropped one fabric connection at 14:30.", []string{"query_metrics"}, true},
		{"executor-3 dropped 1 connection.", []string{"list_metrics", "query_metrics"}, true},
		{"executor-3 dropped one fabric connection at 14:30.", []string{"list_pods"}, false},
		{"No executor dropped a connection.", []string{"query_metrics"}, false},
		{"executor-3 dropped connections.", []string{"query_metrics"}, false},
	} {
		r := result{evalCase: k, Tools: c.tools}
		grade(&r, c.answer)
		if got := len(r.Missing) == 0; got != c.pass {
			t.Errorf("%q with %v: missing %v", c.answer, c.tools, r.Missing)
		}
	}
	r := result{evalCase: k, Tools: []string{"list_pods"}}
	grade(&r, "")
	if !slices.Contains(r.Missing, "a call of query_metrics") {
		t.Errorf("the missing tool is not said: %v", r.Missing)
	}
}
