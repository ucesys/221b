package casework

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// --- What an RCA says for the next time (Phase 14 M4, MX-29) ---
//
// An RCA says when the problem really began and what kind of cause it had.
// The first is where the console looks back from, for what moved before
// it; the second says whether anything could have: a deployment gone
// wrong has no precursor, and nothing is learned from the hours before
// one.

// RCACategory is one of the twelve root-cause categories.
type RCACategory struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Precursor says a problem of this kind may show in the metrics
	// before it begins.
	Precursor bool `json:"precursor"`
	says      string
}

// RCACategories are the twelve (docs/observability.md, decision 27).
var RCACategories = []RCACategory{
	{"deployment", "Deployment", false, "a rollout or a new version went wrong"},
	{"configuration", "Configuration", false, "a setting or a manifest was wrong"},
	{"capacity", "Capacity", true, "memory, vCPU or space ran out"},
	{"software-defect", "Software defect", true, "a bug in the application, a leak among them"},
	{"node-or-hardware", "Node or hardware", true, "a node, a disk or other hardware failed"},
	{"network", "Network", true, "connections were lost, slow or refused by the network"},
	{"storage", "Storage", true, "a volume or its storage system failed"},
	{"dependency", "Dependency", true, "a service it depends on failed"},
	{"access-or-certificate", "Access or certificate", false, "a right, a password or a certificate was missing or expired"},
	{"platform", "Platform", true, "Kubernetes itself or an add-on failed"},
	{"operator-action", "Operator action", false, "a person's action caused it"},
	{"not-determined", "Not determined", false, "the record does not show it"},
}

// rcaCategoryList names them for the agent that drafts an RCA.
var rcaCategoryList = func() string {
	var out []string
	for _, c := range RCACategories {
		out = append(out, fmt.Sprintf("%s (%s)", c.ID, c.says))
	}
	return strings.Join(out, ", ")
}()

// RCACategoryOf is a category by its id; false for none.
func RCACategoryOf(id string) (RCACategory, bool) {
	i := slices.IndexFunc(RCACategories, func(c RCACategory) bool { return c.ID == id })
	if i < 0 {
		return RCACategory{}, false
	}
	return RCACategories[i], true
}

// checkRCA refuses a category that is none of the twelve and a beginning
// still to come.
func checkRCA(c Completion, now time.Time) error {
	if _, ok := RCACategoryOf(c.Category); c.Category != "" && !ok {
		return fmt.Errorf("%w: %q is not a root-cause category", ErrInvalid, clip(c.Category, 60))
	}
	if c.Began != nil && c.Began.After(now) {
		return fmt.Errorf("%w: the problem began in the past: give when it really began", ErrInvalid)
	}
	return nil
}

// beganOf is when an agent says a problem began: nil for what is no
// moment, or one still to come.
func beganOf(s string, now time.Time) *time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00", "2006-01-02 15:04 UTC", "2006-01-02 15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			if t.After(now) || t.Year() < 2000 {
				return nil
			}
			return utcOf(&t)
		}
	}
	return nil
}

// categoryOf is the category an agent names, by its id or its label; ""
// for none of the twelve.
func categoryOf(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, c := range RCACategories {
		if s == c.ID || s == strings.ToLower(c.Label) {
			return c.ID
		}
	}
	return ""
}

func utcOf(t *time.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	u := t.UTC().Truncate(time.Second)
	return &u
}
