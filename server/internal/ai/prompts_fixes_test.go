package ai

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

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
