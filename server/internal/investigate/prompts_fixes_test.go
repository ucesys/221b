package investigate

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/issues"
)

// The report's triage and the check of its fix are given what the reporter
// wrote last, which says whether it still fails, and told how many earlier
// messages were left out (PT-04).
func TestTheReportersLatestMessagesAreGivenPT04(t *testing.T) {
	var r issues.Case
	r.Number, r.Text = 5, "The shop shows an error when I pay."
	for i := 1; i <= 13; i++ {
		r.Messages = append(r.Messages, issues.Message{Kind: issues.FromReporter, Text: fmt.Sprintf("message %d.", i)})
	}
	for _, verify := range []bool{false, true} {
		got := task(request{Report: r, Verify: verify}, "local", nil, nil, TriageTask)
		if strings.Contains(got, "message 3.") || !strings.Contains(got, "message 4.") || !strings.Contains(got, "message 13.") || !strings.Contains(got, "(3 earlier messages left out)") {
			t.Errorf("verify %v: the messages given are not the latest ten:\n%s", verify, got)
		}
	}
}
