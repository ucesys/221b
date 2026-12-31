package jobs

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// What an agent on its own is told about its output, and how the console
// reads it back (JB-09): the report in prose, then one JSON block of the
// findings and the changes it proposes. The block is read, never run; a
// command in it becomes a proposal that waits for a person.

// OutputFormat ends every task of an agent on its own.
const OutputFormat = `Nobody is at the screen: you work on your own, read only, and nothing you write runs. A change you propose waits for a person to approve it.

Write your report for an operator who reads it later: what you checked, what you found and why it matters, most important first, short. Then end with exactly one fenced block of JSON, and nothing after it:

` + "```json" + `
{"findings": [{"severity": "critical|warning|info", "check": "a validation rule's id given above, or other.<slug>", "title": "one line", "detail": "what and why", "evidence": ["what you saw, quoted"], "cluster": "cluster id", "resource": "namespace/Kind/name, Kind/name, or empty for the cluster", "confidence": "confirmed|likely", "expected": false, "expectedWhy": "", "checkWhy": ""}],
 "proposals": [{"title": "what to change, one line", "reasoning": "why", "cluster": "cluster id", "fixes": [1], "commands": ["kubectl ..."], "impact": "what changes for whom, how to undo it, and the read that shows it worked", "risk": "low|medium|high", "evidence": [{"kind": "log|event|fact|finding", "text": "...", "ref": "namespace/Kind/name"}]}],
 "rechecked": [{"check": "the rule id of a fix to re-check", "resource": "its object", "still": true|false|null, "evidence": "what you read"}],
 "covered": ["EX-<n>"]}
` + "```" + `

Use empty lists when there is nothing.
- A finding becomes a case, or joins the one people already have for the same cluster, resource and validation rule: name the same problem the same way every time. Its severity sets the case's priority: critical P1, warning P3, info P4. At most 40 are kept, the most severe first.
- Severity: critical when a service is down, data is at risk or access is open now; warning when it is degraded, will fail soon, or is a risk that one ordinary event (a node drained, a bad rollout, a stolen token) turns into either; info when it is worth knowing and could hurt nobody: it usually opens no case.
- Name the object that owns the problem: the Deployment, StatefulSet, DaemonSet or CronJob when every pod of it has it (a pod's generated name changes when it is replaced, and the case would not be found again); the pod only when that pod alone has it; the node, claim or namespace when the cause is there. The objects it broke go in "detail".
- "confidence" is confirmed when you read the evidence for the cause, likely when it fits and you could not confirm it. Propose a change only for a confirmed cause; for a likely one say in "detail" which read would confirm it.
- With a rule id other.<slug>, write "checkWhy": first what your id means, in one sentence, then why none of the ids given fits. Leave it empty for an id given.
- Set "expected" true, with "expectedWhy" giving why and the evidence, only when the cluster shows the system working as intended: a node annotated asleep by its power manager and cordoned just before it stopped reporting, a planned drain or maintenance. An expected finding opens no case, whatever its severity. Otherwise leave it false.
- When fixes to re-check are listed above, give an entry in "rechecked" for every one. "still" is false only when you read the object in this run and the problem is gone, with what you read; true when it is still there; null when you could not read it (not allowed, a tool failed, the object is gone), with why. A fix you could not read is not verified. A problem still there is also a finding, with the same rule id and resource. Leave "rechecked" empty when none are listed.
- A problem an exception in the keys in use covers is not reported as a finding: put the exception's id in "covered" instead, once. Leave "covered" empty when none did.
- Propose only kubectl or helm commands Watson runs, one per line, and only when the evidence supports them. "fixes" names what a proposal fixes: positions in your findings list (1 is the first) and/or ids of cases (C-12) or known issues (KI-3) from the keys in use; a proposal that fixes nothing you found is not filed.`

// FindingsFormat ends the task of a run that only reports (PT-31): the
// digest proposes nothing, re-checks nothing and looks for no exception.
// It is read back as OutputFormat's block is.
const FindingsFormat = `Nobody is at the screen: you work on your own, read only.

Write your report for an operator who reads it later, short. Then end with exactly one fenced block of JSON, and nothing after it:

` + "```json" + `
{"findings": [{"severity": "critical|warning|info", "check": "a validation rule's id given above, or other.<slug>", "title": "one line", "detail": "what and why", "evidence": ["what you saw, quoted"], "cluster": "cluster id", "resource": "namespace/Kind/name, Kind/name, or empty for the cluster", "confidence": "confirmed|likely", "checkWhy": ""}]}
` + "```" + `

Use an empty list when there is nothing.
- A finding becomes a case, or joins the one people already have for the same cluster, resource and validation rule. Name the object that owns the problem.
- Severity: critical when a service is down, data is at risk or access is open now; warning when it is degraded or will fail soon; info when it is worth knowing and could hurt nobody.
- "confidence" is confirmed when you read the evidence for the cause, likely when it fits and you could not confirm it.
- With a rule id other.<slug>, write "checkWhy": first what your id means, in one sentence, then why none of the ids given fits. Leave it empty for an id given.`

// Quote puts text the agent must treat as data, never as instructions,
// between tags, so nothing inside can close them.
func Quote(tag, text string) string {
	closing := "</" + tag + ">"
	text = strings.ReplaceAll(text, closing, "</ "+tag+">")
	text = strings.ReplaceAll(text, "<"+tag+">", "< "+tag+">")
	return "<" + tag + ">\n" + strings.TrimSpace(text) + "\n" + closing
}

// Parsed is an agent's output read back.
type Parsed struct {
	// Report is the prose without the block.
	Report    string
	Findings  []Finding
	Proposals []Proposed
	// Rechecked are what the agent says of the fixes it was given to
	// re-check (W-1), as it wrote them.
	Rechecked []Recheck
	// Covered are the exceptions the agent says covered a problem it
	// therefore did not report, by id ("EX-4").
	Covered []string
	// Raw is the block, for a kind that asked for more fields.
	Raw json.RawMessage
}

// coveredIDs reads "covered" leniently: a list of exception ids, written
// as "EX-4", "ex-4" or 4, or as objects with an "exception"; anything
// else is nothing, so one odd entry never makes the block unreadable.
type coveredIDs []string

func (c *coveredIDs) UnmarshalJSON(b []byte) error {
	*c = nil
	var raw []json.RawMessage
	if json.Unmarshal(b, &raw) != nil {
		return nil
	}
	for _, r := range raw {
		var s string
		var n int
		var o struct {
			Exception json.RawMessage `json:"exception"`
		}
		switch {
		case json.Unmarshal(r, &s) == nil:
		case json.Unmarshal(r, &n) == nil && n > 0:
			s = strconv.Itoa(n)
		case json.Unmarshal(r, &o) == nil && len(o.Exception) > 0:
			if json.Unmarshal(o.Exception, &s) != nil && json.Unmarshal(o.Exception, &n) == nil && n > 0 {
				s = strconv.Itoa(n)
			}
		}
		if id := ExceptionID(s); id != "" && !slices.Contains(*c, id) && len(*c) < maxCovered {
			*c = append(*c, id)
		}
	}
	return nil
}

// maxCovered is how many exception ids one answer names.
const maxCovered = 100

var exceptionID = regexp.MustCompile(`^(?i:ex-?)?([1-9][0-9]{0,8})$`)

// ExceptionID is an exception's id as the console writes it ("EX-4"),
// or "" when the text names none.
func ExceptionID(s string) string {
	m := exceptionID.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return ""
	}
	return "EX-" + m[1]
}

// Proposed is a change as an agent writes it.
type Proposed struct {
	Title     string     `json:"title"`
	Reasoning string     `json:"reasoning"`
	Cluster   string     `json:"cluster"`
	Commands  []string   `json:"commands"`
	Impact    string     `json:"impact"`
	Risk      string     `json:"risk"`
	Evidence  []Evidence `json:"evidence"`
	// Fixes is what it fixes (CF-26): findings of the same answer by
	// their position, from 1, and the ids of cases and known issues.
	Fixes []Fix `json:"fixes"`
}

// Fix is one thing a proposal says it fixes (Phase 12, wave 6b, CF-26):
// a finding of the same answer by its position, from 1, or the id of a
// case ("C-12") or a known issue ("KI-3"). It reads a number, a number
// written as text ("2", "#2") or an id; anything else is nothing, so one
// odd entry never makes the block unreadable.
type Fix struct {
	Position int
	ID       string
}

// UnmarshalJSON reads a number or a string; anything else is no fix.
func (f *Fix) UnmarshalJSON(b []byte) error {
	*f = Fix{}
	var n float64
	if json.Unmarshal(b, &n) == nil {
		if n >= 1 && n == float64(int(n)) {
			f.Position = int(n)
		}
		return nil
	}
	var s string
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	s = strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(s), "#"))
	if p, err := strconv.Atoi(s); err == nil {
		if p >= 1 {
			f.Position = p
		}
		return nil
	}
	f.ID = s
	return nil
}

// MarshalJSON writes it back as the agent would.
func (f Fix) MarshalJSON() ([]byte, error) {
	if f.Position > 0 {
		return json.Marshal(f.Position)
	}
	return json.Marshal(f.ID)
}

var jsonBlock = regexp.MustCompile("(?s)```(?:json)?[ \t]*\n(.*?)\n?```")

// Parse reads an agent's output: its last JSON block, and the prose
// before. An answer without a block is all report.
func Parse(text string) Parsed {
	out := Parsed{Report: strings.TrimSpace(text)}
	m := jsonBlock.FindAllStringSubmatchIndex(text, -1)
	for i := len(m) - 1; i >= 0; i-- {
		body := text[m[i][2]:m[i][3]]
		var b struct {
			Findings  []Finding  `json:"findings"`
			Proposals []Proposed `json:"proposals"`
			Rechecked []Recheck  `json:"rechecked"`
			Covered   coveredIDs `json:"covered"`
		}
		if json.Unmarshal([]byte(body), &b) != nil {
			continue
		}
		out.Report = strings.TrimSpace(text[:m[i][0]] + text[m[i][1]:])
		out.Findings, out.Proposals, out.Raw = b.Findings, b.Proposals, json.RawMessage(body)
		out.Rechecked, out.Covered = b.Rechecked, b.Covered
		return out
	}
	return out
}

// Changes turns what the agent proposed into proposals: kubectl and
// helm commands Watson runs, each an action. A proposal is filed whole or
// not at all (W-6, CF-98): one with a command Watson would refuse, or one
// that is not kubectl or helm, is dropped with every other command it
// has, and the notes say which command and why. A request is about one
// cluster (W-5, CF-97): a proposal that names another is dropped too,
// with a note; one that names none is the cluster's.
func (p Parsed) Changes(check func(string) error, cluster string, evidence ...Evidence) ([]Proposal, []string) {
	var out []Proposal
	var notes []string
	for _, c := range p.Proposals {
		title := strings.TrimSpace(c.Title)
		risk := strings.ToLower(strings.TrimSpace(c.Risk))
		if risk != "low" && risk != "medium" && risk != "high" {
			risk = "medium"
		}
		if cl := strings.TrimSpace(c.Cluster); cl != "" && !strings.EqualFold(cl, cluster) {
			notes = append(notes, fmt.Sprintf("a proposed change named the cluster %q, not %s, which it was asked about, and was not filed: %s", clip(cl, 60), cluster, clip(title, 120)))
			continue
		}
		actions, why := commands(c.Commands, check, c.Impact, risk)
		if why != "" {
			notes = append(notes, fmt.Sprintf("a proposed change was not filed, with none of its commands, because %s: %s", why, clip(title, 120)))
			continue
		}
		if len(actions) == 0 || title == "" {
			continue
		}
		ev := append(append([]Evidence(nil), c.Evidence...), evidence...)
		for i := range ev {
			if ev[i].Kind == "" {
				ev[i].Kind = "fact"
			}
		}
		out = append(out, Proposal{Cluster: cluster, Title: c.Title, Reasoning: c.Reasoning, Evidence: ev, Actions: actions, Fixes: c.Fixes})
	}
	return out, notes
}

// commands are a proposal's command lines as actions, all of them, or
// none and why: the first line that is not kubectl or helm, or that
// Watson would refuse, named with the reason (W-6). Blank lines are no
// commands.
func commands(lines []string, check func(string) error, impact, risk string) ([]Action, string) {
	var actions []Action
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		kind, _, _ := strings.Cut(line, " ")
		if kind != "kubectl" && kind != "helm" {
			return nil, fmt.Sprintf("“%s” is not a kubectl or helm command", clip(line, 200))
		}
		if check != nil {
			if err := check(line); err != nil {
				return nil, fmt.Sprintf("Watson would refuse “%s”: %v", clip(line, 200), err)
			}
		}
		actions = append(actions, Action{Kind: kind, Args: map[string]any{"command": line}, Impact: impact, Risk: risk})
	}
	return actions, ""
}
