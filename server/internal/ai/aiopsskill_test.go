package ai

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/sherlock"
)

// The guide to AIOps (IB-10) is read on demand (PT-24): Sherlock has
// console_guide wherever the person asks from, no other agent has, and a
// topic there is not is said so.
func TestSherlockReadsTheGuidesOnDemand(t *testing.T) {
	w := setup(t, map[string]string{Sherlock: "Answer in English."})
	skill := AIOpsSkill()
	if !strings.HasPrefix(skill, "AIOps.") || strings.Contains(skill, "<!--") || strings.Contains(skill, "The person is asking from AIOps") {
		t.Fatalf("the guide's text: %q", skill)
	}
	for _, want := range []string{"Proposed changes", "Jobs › Runs", "Exceptions", "You change nothing in AIOps yourself", "who approved it and when", "Validation rules", "Fixes", "Rebuild now"} {
		if !strings.Contains(skill, want) && !strings.Contains(strings.ToLower(skill), strings.ToLower(want)) {
			t.Errorf("the guide does not say %q", want)
		}
	}
	a, err := w.ai.Agent(Sherlock, sherlock.Question{Key: sherlock.Key{Cluster: "local"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(a.Tools, sherlock.ToolConsoleGuide) || a.Guide == nil || !strings.Contains(a.Instructions, "read console_guide first") {
		t.Fatalf("Sherlock has no guides: %v", a.Tools)
	}
	if a.Guide(sherlock.GuideAIOps) != skill || a.Guide("billing") != "" {
		t.Error("the guide by its topic")
	}
	if got := a.Guide(sherlock.GuideSetup); !strings.HasPrefix(got, "You have no setup_status now") || !strings.HasSuffix(got, SetupSkill()) {
		t.Errorf("the setup guide with no step open: %q", got)
	}
	if b, _ := w.ai.Agent(Troubleshooter, sherlock.Question{Key: sherlock.Key{Cluster: "local"}}); b.Guide != nil || slices.Contains(b.Tools, sherlock.ToolConsoleGuide) {
		t.Error("another agent has the guides")
	}
}

// Sherlock's instructions are the same bytes from a cluster's tabs, from
// AIOps and with a step of Getting started open (PT-24), so that a
// conversation that moves between them keeps its cached start.
func TestSherlocksInstructionsStayTheSameWhereverAsked(t *testing.T) {
	w := setup(t, map[string]string{Sherlock: "Answer in English."})
	q := sherlock.Question{Key: sherlock.Key{Cluster: "local"}, SuperAdmin: true}
	first, err := w.ai.Agent(Sherlock, q)
	if err != nil {
		t.Fatal(err)
	}
	g := &guide{}
	g.open.Store(true)
	w.ai.SetSetup(g)
	q.View = `{"cluster":"local","view":"aiops","path":["inbox"]}`
	then, err := w.ai.Agent(Sherlock, q)
	if err != nil {
		t.Fatal(err)
	}
	if then.Setup == nil || first.Setup != nil || then.Instructions != first.Instructions {
		t.Errorf("the instructions changed: %d and %d bytes", len(first.Instructions), len(then.Instructions))
	}
	for _, guide := range []string{AIOpsSkill(), SetupSkill()} {
		if strings.Contains(then.Instructions, guide[:40]) {
			t.Errorf("a guide is in the instructions: %q", guide[:40])
		}
	}
}

// The console's names the AIOps skill quotes are the console's own: each
// name of aiops.labels.txt is in the skill as written and is a label in
// the browser app, so a renamed button fails here until the skill
// follows (P-8, S-2).
func TestTheAIOpsSkillNamesWhatTheConsoleShows(t *testing.T) {
	list, err := os.ReadFile("prompts/aiops.labels.txt")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, line := range strings.Split(string(list), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			names = append(names, line)
		}
	}
	if len(names) < 20 {
		t.Fatalf("only %d names", len(names))
	}
	app := webSource(t)
	skill := AIOpsSkill()
	for _, name := range names {
		if !strings.Contains(skill, name) {
			t.Errorf("the skill does not say %q", name)
		}
		// A label may end in ↗, the mark of a link that opens a new tab.
		label := regexp.MustCompile("(['\"`>]\\s*)" + regexp.QuoteMeta(name) + "(\\s*(↗\\s*)?['\"`<{])")
		if !label.MatchString(app) {
			t.Errorf("%q is not a label in web/src", name)
		}
	}
	// The names the review found wrong (S-2) are gone.
	for _, old := range []string{"Open in Watson", "Refuse…", "New Case", "Analyse", "suggest an exception", "sources, Add"} {
		if strings.Contains(skill, old) {
			t.Errorf("the skill still says %q", old)
		}
	}
}

// webSource is the browser app's source without its tests and comments,
// as one text.
func webSource(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	comment := regexp.MustCompile(`(?s:/\*.*?\*/)|(?m:^[ \t]*//[^\n]*)`)
	err := filepath.WalkDir("../../../web/src", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || strings.Contains(path, ".test.") || !(strings.HasSuffix(path, ".ts") || strings.HasSuffix(path, ".tsx")) {
			return nil
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		b.WriteString(comment.ReplaceAllString(string(text), ""))
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}
