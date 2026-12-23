package fakeclaude

import "testing"

// The time a conversation sends after its question is no part of the
// question, with the line of the person's zone too (MX-77): read as the
// question, it hid "show me the logs of …" from the scripts.
func TestTheTimeAfterAQuestionIsNotTheQuestionMX77(t *testing.T) {
	for _, s := range []string{
		"It is Monday 21 December 2026, 18:04 UTC.",
		"It is Monday 21 December 2026, 18:04 UTC.\nThe person reads times in America/Los_Angeles, where it is 10:04 PST: give every time in that zone, with its short name.",
	} {
		if !reTime.MatchString(s) {
			t.Errorf("read as the question: %q", s)
		}
	}
	if reTime.MatchString("It is Monday 21 December 2026, 18:04 UTC.\nshow me the logs of web/api-1") {
		t.Error("a question after the time was taken for the time")
	}
}
