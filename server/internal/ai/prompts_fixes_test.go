package ai

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/sherlock"
	"github.com/ucesys/221b/server/internal/watson"
)

// The compact form names no tool it does not have: it told a small model
// to start from two that were not in its list, and the call was refused
// (PT-11; AS-07).
func TestTheCompactFormNamesOnlyItsToolsPT11(t *testing.T) {
	named := 0
	for _, word := range regexp.MustCompile(`\b[a-z]+(?:_[a-z]+)+\b`).FindAllString(CompactCore(), -1) {
		if !slices.Contains(readTools, word) {
			continue
		}
		named++
		if !slices.Contains(CompactTools, word) {
			t.Errorf("the compact form is told to use %s, which it does not have", word)
		}
	}
	if named == 0 {
		t.Error("the compact form names no tool: the test proves nothing")
	}
}

// texts are the texts of what the fake API was sent, a request each.
func (w *world) texts(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, r := range w.fake.Requests() {
		var req sherlock.Request
		if err := json.Unmarshal(r, &req); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, m := range req.Messages {
			for _, c := range m.Content {
				b.WriteString(c.Text + "\n")
			}
		}
		out = append(out, b.String())
	}
	return out
}

// A task handed over in a job's run says that nobody is there to answer a
// question; one handed over in a conversation does not (PT-25).
func TestATaskHandedOverInARunSaysNobodyIsTherePT25(t *testing.T) {
	handed := func(w *world) string {
		for _, text := range w.texts(t) {
			if strings.HasPrefix(text, sherlock.HandedBy) {
				return text
			}
		}
		t.Fatal("nothing was handed over")
		return ""
	}
	run := setup(t, nil)
	if res := run.run(t, Auditor, "[[chain changePlanner]]"); res.Err != nil || len(res.Hands) != 1 {
		t.Fatalf("%+v", res)
	}
	if got := handed(run); !strings.Contains(got, sherlock.NobodyThere) {
		t.Errorf("a run's hand-over: %q", got)
	}
	chat := setup(t, nil)
	if _, err := chat.engine.Ask(sherlock.Question{Key: sherlock.Key{Session: "s", Cluster: "local"}, Text: "[[chain changePlanner]]", Cluster: "local"}); err != nil {
		t.Fatal(err)
	}
	chat.engine.Wait()
	if got := handed(chat); strings.Contains(got, sherlock.NobodyThere) {
		t.Errorf("a conversation's hand-over: %q", got)
	}
}

// Every agent that can check a command reads in that tool's description
// what Watson runs, so its instructions need not hold it (PT-28; PM-D6).
func TestCheckCommandIsToldWhatWatsonRunsPT28(t *testing.T) {
	w := setup(t, nil)
	seen := 0
	for _, info := range Catalog {
		a, err := w.ai.Agent(info.ID, sherlock.Question{Key: sherlock.Key{Cluster: "local"}})
		if err != nil || !slices.Contains(a.Tools, sherlock.ToolCheckCommand) {
			continue
		}
		seen++
		if a.Commands != watson.Commands() {
			t.Errorf("%s is not told what Watson runs: %q", info.ID, a.Commands)
		}
	}
	if seen == 0 {
		t.Error("no agent has check_command")
	}
}

// A point missed says why, in the grader's words, so that a failed case can
// be understood without asking again.
func TestAMissedPointSaysWhy(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	if _, err := w.ai.SaveTest(ctx, TestCase{Agent: Wiggins, Name: "two points", Question: "Say alpha.", Expect: Expect{Points: []string{"omega omega"}}}, "ann"); err != nil {
		t.Fatal(err)
	}
	run, err := w.ai.RunTests(ctx, Wiggins, TestOptions{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range run.Results {
		if r.Name == "two points" {
			if got := strings.Join(r.Why, "; "); got != "it missed: omega omega (the answer does not have its words)" {
				t.Fatalf("why: %q", got)
			}
			return
		}
	}
	t.Fatal("the case did not run")
}

// Whoever tests the instructions in force to the end has checked the
// agent's baseline: the console does not ask, and pay for, the same cases
// again when it starts. A test of a draft, or at another effort, checks
// something else.
func TestARunOfTheInstructionsInForceChecksTheBaseline(t *testing.T) {
	baselines := map[string]string{}
	for _, a := range Catalog {
		baselines[a.ID] = "Be brief."
	}
	w := setup(t, baselines)
	ctx := context.Background()
	asked := func() int {
		w.fake.Reset()
		w.ai.CheckBaselines(ctx)
		return len(w.fake.Requests())
	}
	for _, a := range Catalog {
		if a.ID == Wiggins || a.ID == Summarizer { // the Summarizer is off as it ships
			continue
		}
		if run, err := w.ai.RunTests(ctx, a.ID, TestOptions{By: "ann"}); err != nil || !run.Complete() {
			t.Fatalf("%s: %+v, %v", a.ID, run.Error, err)
		}
	}
	if _, err := w.ai.RunTests(ctx, Wiggins, TestOptions{By: "ann", Effort: "low"}); err != nil {
		t.Fatal(err)
	}
	// Only Wiggins', which ran at another effort, is still to be checked: an
	// answer and a grading for each case.
	cases := 0
	for _, c := range BaseTests() {
		if c.Agent == Wiggins {
			cases++
		}
	}
	if n := asked(); n == 0 || n > 2*cases {
		t.Fatalf("the start asked %d times", n)
	}
	if n := asked(); n != 0 {
		t.Fatalf("a second start asked %d times", n)
	}
	v, err := w.ai.Instructions(ctx, Auditor)
	if err != nil || v.BaselineCheck == nil || v.BaselineCheck.By != "ann" || v.BaselineCheck.Cases == 0 {
		t.Fatalf("the Auditor's check: %+v, %v", v.BaselineCheck, err)
	}
}

// The scripts of the cases that ship for the Script reviewer have a header
// the console reads, so that what is wrong with them is what the case is
// about (PT-17).
func TestTheReviewersCasesHaveAHeaderTheConsoleReadsPT17(t *testing.T) {
	n := 0
	for _, c := range BaseTests() {
		if c.Agent != ScriptReviewer {
			continue
		}
		n++
		_, script, _ := strings.Cut(c.Question, "Review this script:\n")
		h, found := automation.ParseHeader(script)
		if script == "" || h.Privilege != automation.PrivilegeElevated || len(found) != 0 {
			t.Errorf("%s: %+v %+v", c.ID, h, found)
		}
	}
	if n == 0 {
		t.Error("no case for the Script reviewer")
	}
}
