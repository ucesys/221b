package sherlock

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// A report passed on by a mark (PT-30): Sherlock gives another agent's
// report unchanged, so it writes {{report 1}} where the report goes
// instead of writing the whole of it again. The engine puts the report
// there when the answer ends, so what is kept, audited and shown to
// others is the whole answer; the browser shows the same while the answer
// is written (web/src/lib/passOn.ts keeps these rules).

// reportMark is the mark, wherever the model put it.
var reportMark = regexp.MustCompile(`\{\{ *report +(\d{1,4}) *\}\}`)

// passOnHelp begins what hand_over answers with, for the hand of this id.
func passOnHelp(id int) string {
	return fmt.Sprintf("\n(To give this report as it stands, write {{report %d}} on a line of its own.)\n", id)
}

// passOn is an answer with each mark replaced by the report of that hand,
// a paragraph of its own. A number that is no finished hand of this
// answer, and a report given a second time, leave nothing.
func passOn(text string, hands []*Hand) string {
	at := reportMark.FindAllStringSubmatchIndex(text, -1)
	if at == nil {
		return text
	}
	var parts []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			parts = append(parts, s)
		}
	}
	given := map[int]bool{}
	from := 0
	for _, m := range at {
		add(text[from:m[0]])
		from = m[1]
		n, _ := strconv.Atoi(text[m[2]:m[3]])
		for _, h := range hands {
			if h.ID == n && h.Status == "done" && !given[n] {
				given[n] = true
				add(h.Text)
			}
		}
	}
	add(text[from:])
	return strings.Join(parts, "\n\n")
}
