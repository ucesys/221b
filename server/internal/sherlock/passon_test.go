package sherlock

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// What a mark becomes (PT-30), from the fixture the browser's own test
// reads too, so that an answer does not change when it ends.
func TestAReportIsPassedOnByItsMark(t *testing.T) {
	b, err := os.ReadFile("testdata/pass_on.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Hands []*Hand
		Cases []struct{ Name, Text, Want string }
	}
	if err := json.Unmarshal(b, &f); err != nil || len(f.Cases) == 0 {
		t.Fatal(err, len(f.Cases))
	}
	for _, c := range f.Cases {
		if got := passOn(c.Text, f.Hands); got != c.Want {
			t.Errorf("%s: %q, want %q", c.Name, got, c.Want)
		}
	}
}

// Sherlock is told the mark with the report it was given, and the answer
// kept, shown and read by a test has the report itself (PT-30). An agent
// that asks another is told of no mark: its report goes to its asker.
func TestAnAnswerHoldsTheReportItPassedOn(t *testing.T) {
	const report = "The volume data-0 is full: 98% of 10 GiB.\n\n- Evidence: the pod's events."
	hand := func(to string) scriptedRound {
		return scriptedRound{tools: []string{ToolHandOver}, input: `{"agent":"` + to + `","task":"Why is shop/db-0 failing?"}`}
	}
	agents := func(id string, _ Question) (Agent, error) {
		switch id {
		case "troubleshooter":
			return Agent{ID: id, Name: "Troubleshooter", Model: "claude-opus-5-5", Roster: []RosterEntry{{ID: "auditor"}}}, nil
		case "auditor":
			return Agent{ID: id, Name: "Auditor", Model: "claude-opus-5-5"}, nil
		}
		return Agent{ID: SherlockID, Name: "Sherlock", Model: "claude-opus-5-5", Roster: []RosterEntry{{ID: "troubleshooter"}}}, nil
	}
	const want = "The Troubleshooter found:\n\n" + report + "\n\nWant the commands?"
	const told = "(To give this report as it stands, write {{report 1}} on a line of its own.)"
	service := func(t *testing.T, rounds ...scriptedRound) (*Service, func() []string) {
		srv, sent := scriptedModelSent(t, rounds...)
		t.Cleanup(srv.Close)
		return New(Options{Agent: agents, Client: &Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-test-0123456789" }}}), sent
	}
	answer := scriptedRound{text: "The Troubleshooter found:\n\n{{report 1}}\n\nWant the commands?"}

	t.Run("in a conversation", func(t *testing.T) {
		s, sent := service(t, hand("troubleshooter"), scriptedRound{text: report}, answer)
		k := Key{Session: "s1", Cluster: "local"}
		if _, err := s.Ask(Question{Key: k, Text: "Why is shop/db-0 failing?", Cluster: "local", Tools: stubTools{}}); err != nil {
			t.Fatal(err)
		}
		s.Wait()
		m := s.Conversation(k).View().Messages
		if got := m[len(m)-1]; got.Text != want || got.Status != "done" || len(got.Hands) != 1 || got.Hands[0].Text != report {
			t.Errorf("the answer kept: %q (%s, %d hands)", got.Text, got.Status, len(got.Hands))
		}
		b := sent()
		if len(b) != 3 || !strings.Contains(b[2], told) {
			t.Fatalf("Sherlock is not told the mark in %d requests", len(b))
		}
		// Before the report, which is cut at its end when it is long.
		if strings.Index(b[2], told) > strings.Index(b[2], "The volume data-0 is full") {
			t.Error("the mark stands after the report")
		}
	})
	t.Run("in a run on its own", func(t *testing.T) {
		s, _ := service(t, hand("troubleshooter"), scriptedRound{text: report}, answer)
		a, _ := agents(SherlockID, Question{})
		if res := s.RunAgent(context.Background(), a, Question{Key: Key{Session: "t", Cluster: "local"}, Tools: stubTools{}}, "Why is shop/db-0 failing?"); res.Err != nil || res.Text != want {
			t.Errorf("%q %v", res.Text, res.Err)
		}
	})
	t.Run("not between the agents", func(t *testing.T) {
		s, sent := service(t, hand("troubleshooter"), hand("auditor"), scriptedRound{text: "Nothing to add."}, scriptedRound{text: report}, answer)
		a, _ := agents(SherlockID, Question{})
		if res := s.RunAgent(context.Background(), a, Question{Key: Key{Session: "t", Cluster: "local"}, Tools: stubTools{}}, "Why is shop/db-0 failing?"); res.Err != nil || res.Text != want {
			t.Errorf("%q %v", res.Text, res.Err)
		}
		if b := sent(); len(b) != 5 || strings.Contains(b[3], "To give this report") || !strings.Contains(b[4], told) {
			t.Errorf("%d requests; the Troubleshooter told of a mark: %v", len(b), len(b) > 3 && strings.Contains(b[3], "To give this report"))
		}
	})
}
