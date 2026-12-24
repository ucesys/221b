package signatures

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	plabels "github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/ucesys/221b/server/internal/firetest"
)

// The form (docs/observability.md, "What one contains"): one field a line,
// "name: value", with a list's items on the lines below it, each "- item".
// A "#" after a space starts a comment, so that "#ops" in a check stays;
// a value in quotes is taken as it is. It is read line by line rather than
// as YAML, because a check such as "The executor's node: network errors"
// would be a mapping in YAML.

// The form's fields, in the order the design writes them.
var formFields = []string{
	"id", "title", "applies_to", "detector", "condition", "metric", "fires", "during_change", "hold",
	"predicts", "outcome", "within", "likelihood", "lead_time", "severity", "notify", "checks",
	"known_issue", "source", "state",
}

// checkName is a check id: an area and a name, in the lower case, digits,
// dots and dashes of the findings' check ids (lessons.Key), at most 100.
var checkName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*(\.[a-z0-9][a-z0-9_-]*)+$`)

// metricName is a Prometheus metric's name.
var metricName = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)

// knownIssue is a known issue's id as people read it.
var knownIssue = regexp.MustCompile(`^KI-[0-9]+$`)

// fromCase is a source that names the case it was mined from.
var fromCase = regexp.MustCompile(`^(?i:mined\s+from|suggested\s+from|from)\s+(C-[0-9]+)$`)

// FiresAtOnce is how a signature fires on the fast lane (decision 10 of
// M2): its test fires the moment it holds.
const FiresAtOnce = "at once"

// firesAfter reads "after <d>" of the form's fires (decision 32 of the M3
// contract): its test must have held that long, on the steady lane.
var firesAfter = regexp.MustCompile(`^(?i:after)\s+(.+)$`)

// m2Detectors are the detectors that are not profile tests, in the
// form's words.
var m2Detectors = []string{firetest.DetectorInvariantBreak, firetest.DetectorQuery, firetest.DetectorTargetNotScraped}

// detectorWords says which detectors there are, for the form's errors.
func detectorWords() string {
	return strings.Join(m2Detectors, ", ") + " (with a condition), one of the profile tests (" + strings.Join(firetest.ProfileTestDetectors, ", ") + "), or a PromQL condition"
}

// The longest a within or a hold may be.
const maxSpan = 7 * 24 * time.Hour

// The kinds a signature may apply to, as people write them.
var appliesKinds = []string{"Pod", "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job", "CronJob", "Node", "PersistentVolumeClaim"}

// ProfileTestKind says whether a profile test can judge a kind of
// applies_to ("" for any): profiles are kept of Deployments, StatefulSets
// and DaemonSets, which take in their pods and ReplicaSets, and of nodes
// for a signature's metric, not of a Job's pods, which do not last, nor of
// a claim's.
func ProfileTestKind(kind string) bool {
	return kind != "Job" && kind != "CronJob" && kind != "PersistentVolumeClaim"
}

// The outcomes of the list, in the design's order.
var outcomeKinds = []string{firetest.OutcomeRestarted, firetest.OutcomeOOMKilled, firetest.OutcomeNotReady, firetest.OutcomeGone, firetest.OutcomeNodeNotReady}

var promql = parser.NewParser(parser.Options{})

// Parse is of the shape the parts agreed on.
var _ ParseFunc = Parse

// field is one field of a form as written.
type field struct {
	name  string
	line  int
	value string
	items []item
	// listed says it was written as a list.
	listed bool
}

type item struct {
	line  int
	value string
}

// Parse reads a signature's form (MX-17): the Version it says, with what
// is wrong with it field by field. A form with errors gives the fields it
// could read. The id is the signature's check name (Version.Check); the
// channels are given by name, as the form names them, for the repository
// to resolve; the hold, when the form gives none, is twice the upper lead
// time (decision 7).
func Parse(text string) (Version, []FieldError) {
	v := Version{Form: text}
	fields, errs := readForm(text)
	get := func(name string) (field, bool) {
		f, ok := fields[name]
		return f, ok && (f.value != "" || len(f.items) > 0)
	}
	bad := func(f field, format string, a ...any) {
		errs = append(errs, FieldError{Field: f.name, Line: f.line, Message: fmt.Sprintf(format, a...)})
	}
	missing := func(name, why string) {
		errs = append(errs, FieldError{Field: name, Message: why})
	}
	single := func(f field) (string, bool) {
		if f.listed {
			bad(f, "%s is one value on its line, not a list", f.name)
			return "", false
		}
		return f.value, true
	}

	// id: the check name.
	if f, ok := get("id"); !ok {
		missing("id", "id is missing: the signature's check id, such as engine.fabric-drop")
	} else if s, ok := single(f); ok {
		if len(s) > 100 || !checkName.MatchString(s) {
			bad(f, "id %q is not a check id: lower-case words joined by dots, such as engine.fabric-drop (at most 100 characters)", s)
		} else {
			v.Check = s
		}
	}
	if f, ok := get("title"); !ok {
		missing("title", "title is missing: what it finds, in a few words")
	} else if s, ok := single(f); ok {
		v.Title = s
	}
	if f, ok := get("applies_to"); ok {
		if s, ok := single(f); ok {
			kind, ns, sel, err := parseAppliesTo(s)
			if err != "" {
				bad(f, "%s", err)
			}
			v.AppliesKind, v.AppliesNamespace, v.AppliesSelector = kind, ns, sel
		}
	}

	// detector, its condition and its metric.
	if f, ok := get("detector"); !ok {
		missing("detector", "detector is missing: "+detectorWords())
	} else if s, ok := single(f); ok {
		d := strings.ToLower(strings.TrimSpace(s))
		switch {
		case slices.Contains(m2Detectors, d):
			v.Detector = d
		case slices.Contains(firetest.ProfileTestDetectors, d):
			// One of the profile tests (decision 33 of the M3 contract):
			// it reads the metric named in metric:, on the objects of
			// applies_to. Its name is read before a condition's, since
			// rising-floor reads as PromQL (rising minus floor).
			v.Detector = d
		case looksLikeTestName(d):
			bad(f, "detector %q is not one of the detectors: %s", s, detectorWords())
		default:
			// A PromQL condition in place of the detector's name.
			if why := condition(s); why == "" {
				v.Detector, v.Condition = firetest.DetectorQuery, s
			} else {
				bad(f, "detector %q is not one of the detectors: %s", s, detectorWords())
			}
		}
	}
	profileTest := slices.Contains(firetest.ProfileTestDetectors, v.Detector)
	if f, ok := get("applies_to"); ok && profileTest && !ProfileTestKind(v.AppliesKind) {
		bad(f, "%s compares with a profile, and a %s has none: apply it to a Deployment, a StatefulSet, a DaemonSet, a Pod or a Node, or use another detector", v.Detector, v.AppliesKind)
	}
	if f, ok := get("condition"); ok {
		if s, ok := single(f); ok {
			switch {
			case v.Detector != "" && v.Detector != firetest.DetectorQuery:
				bad(f, "a condition is for the detector query only")
			case v.Condition != "":
				bad(f, "the detector is a condition already")
			default:
				if why := condition(s); why != "" {
					bad(f, "condition is not a PromQL condition: %s", why)
				} else {
					v.Condition = s
				}
			}
		}
	} else if v.Detector == firetest.DetectorQuery && v.Condition == "" {
		missing("condition", "condition is missing: the detector query needs its PromQL condition")
	}
	if f, ok := get("metric"); ok {
		if s, ok := single(f); ok {
			switch {
			case v.Detector == firetest.DetectorTargetNotScraped:
				bad(f, "target-not-scraped watches the targets themselves: it names no metric")
			case !metricName.MatchString(s):
				bad(f, "metric %q is not a metric's name, such as fabric_connection_drops_total", s)
			default:
				v.Metric = s
			}
		}
	} else if v.Detector == firetest.DetectorInvariantBreak {
		missing("metric", "metric is missing: the metric whose change fires it")
	} else if profileTest {
		missing("metric", "metric is missing: the metric the profile test "+v.Detector+" reads, such as container_memory_working_set_bytes")
	} else if v.Detector == firetest.DetectorQuery && v.Condition != "" {
		v.Metric = firstMetric(v.Condition)
	}

	// When it fires, and what it does during a change.
	v.Fires = FiresAtOnce
	if f, ok := get("fires"); ok {
		if s, ok := single(f); ok {
			low := strings.ToLower(strings.Join(strings.Fields(s), " "))
			m := firesAfter.FindStringSubmatch(low)
			switch {
			case low == FiresAtOnce:
			case m == nil:
				bad(f, "fires %q is neither at once nor after a time, such as after 10m (1 minute to 1 hour)", s)
			case v.Detector == firetest.DetectorTargetNotScraped:
				bad(f, "target-not-scraped fires at once: a target down for a while is no longer one that was being scraped")
			case profileTest:
				bad(f, "the profile test %s holds its own judgement over the steady looks: it fires at once", v.Detector)
			default:
				d, ok := parseSpan(m[1])
				if !ok || d < firetest.MinHeld || d > firetest.MaxHeld {
					bad(f, "fires %q: after takes a time from 1 minute to 1 hour, such as after 10m", s)
					break
				}
				v.FiresAfter = d
				v.Fires = "after " + spanWords(d)
			}
		}
	}
	v.DuringChange = DuringRecord
	if f, ok := get("during_change"); ok {
		if s, ok := single(f); ok {
			switch d := strings.ToLower(s); d {
			case DuringRecord, DuringWarn, DuringFire:
				v.DuringChange = d
			default:
				bad(f, "during_change %q is not record, warn or fire", s)
			}
		}
	}

	// What it predicts, and the outcome the console can check.
	if f, ok := get("predicts"); !ok {
		missing("predicts", "predicts is missing: what it means will happen, in words for people")
	} else if s, ok := single(f); ok {
		v.Predicts = s
	}
	if f, ok := get("outcome"); !ok {
		missing("outcome", "outcome is missing: how the console can tell it happened (restarted, oom-killed, not-ready, gone, node-not-ready, or a PromQL condition)")
	} else {
		v.Outcomes = parseOutcomes(f, bad)
	}
	if f, ok := get("within"); !ok {
		missing("within", "within is missing: how soon the outcome follows, such as 20m")
	} else if s, ok := single(f); ok {
		if d, ok := parseSpan(s); ok {
			v.Within = d
		} else {
			bad(f, "within %q is not a time such as 20m, 2h or 90 minutes (at most 7 days)", s)
		}
	}
	if f, ok := get("likelihood"); ok {
		if s, ok := single(f); ok {
			if n, ok := parsePercent(s); ok {
				v.Likelihood = &n
			} else {
				bad(f, "likelihood %q is not a percentage from 0 to 100, such as 80%%", s)
			}
		}
	}
	var upper time.Duration
	if f, ok := get("lead_time"); ok {
		if s, ok := single(f); ok {
			v.LeadTime = s
			upper = upperLead(s)
		}
	}
	if f, ok := get("hold"); ok {
		if s, ok := single(f); ok {
			if d, ok := parseSpan(s); ok {
				v.Hold = d
			} else {
				bad(f, "hold %q is not a time such as 30m or 2h (at most 7 days)", s)
			}
		}
	} else if upper > 0 {
		v.Hold = min(2*upper, maxSpan)
	} else {
		missing("hold", "hold is missing, and the lead time gives no figure to take twice: say how long a warning stays without news, such as 30m")
	}
	if f, ok := get("severity"); !ok {
		missing("severity", "severity is missing: error or warning")
	} else if s, ok := single(f); ok {
		switch d := strings.ToLower(s); d {
		case "error", "warning":
			v.Severity = d
		default:
			bad(f, "severity %q is not error or warning", s)
		}
	}

	// Who is told, and what to look at.
	if f, ok := get("notify"); ok {
		for _, it := range itemsOf(f, true) {
			if strings.EqualFold(it.value, "none") {
				continue
			}
			if !slices.Contains(v.Channels, it.value) {
				v.Channels = append(v.Channels, it.value)
			}
		}
	}
	if f, ok := get("checks"); ok {
		for _, it := range itemsOf(f, false) {
			v.Checks = append(v.Checks, it.value)
		}
	}
	if f, ok := get("known_issue"); ok {
		if s, ok := single(f); ok {
			if knownIssue.MatchString(s) {
				v.KnownIssue = s
			} else {
				bad(f, "known_issue %q is not a known issue's id, such as KI-12", s)
			}
		}
	}
	v.Origin = OriginOperator
	if f, ok := get("source"); ok {
		if s, ok := single(f); ok {
			switch low := strings.ToLower(s); {
			case low == OriginOperator || low == OriginPack || low == OriginBuiltin:
				v.Origin = low
			case fromCase.MatchString(s):
				v.Origin, v.OriginCase = OriginSuggested, fromCase.FindStringSubmatch(s)[1]
			default:
				bad(f, "source %q is not operator, pack, built in, or mined from a case such as C-41", s)
			}
		}
	}
	// The state a form says is the author's note: a signature changes
	// state only through its buttons, which a SuperAdmin presses.
	if f, ok := get("state"); ok {
		if s, ok := single(f); ok && !slices.Contains([]string{StateDraft, StateTest, StatePilot, StateLive, StateRetired}, strings.ToLower(s)) {
			bad(f, "state %q is not draft, test, pilot, live or retired", s)
		}
	}
	slices.SortStableFunc(errs, func(a, b FieldError) int {
		// The form's order: missing fields (line 0) after those on a line.
		la, lb := a.Line, b.Line
		if la == 0 {
			la = math.MaxInt
		}
		if lb == 0 {
			lb = math.MaxInt
		}
		return cmp.Compare(la, lb)
	})
	return v, errs
}

// readForm reads the form's lines into fields, with what is wrong with
// the form's shape.
func readForm(text string) (map[string]field, []FieldError) {
	fields := map[string]field{}
	var errs []FieldError
	var last string
	for i, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		n := i + 1
		line := stripComment(raw)
		if strings.TrimSpace(line) == "" {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			f, ok := fields[last]
			switch {
			case !ok:
				errs = append(errs, FieldError{Line: n, Message: "a list's item with no field above it"})
			case f.value != "":
				errs = append(errs, FieldError{Field: last, Line: n, Message: last + " has a value on its line and a list below it: give one or the other"})
			default:
				f.listed = true
				if v := unquote(strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))); v != "" {
					f.items = append(f.items, item{line: n, value: v})
				}
				fields[last] = f
			}
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			errs = append(errs, FieldError{Line: n, Message: "an indented line that is not a list's item (\"- …\")"})
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" || strings.ContainsAny(name, " \t") {
			errs = append(errs, FieldError{Line: n, Message: "not a field: write name: value"})
			continue
		}
		last = name
		if !slices.Contains(formFields, name) {
			errs = append(errs, FieldError{Field: name, Line: n, Message: fmt.Sprintf("%s is not a field of a signature", name)})
			continue
		}
		if f, dup := fields[name]; dup {
			errs = append(errs, FieldError{Field: name, Line: n, Message: fmt.Sprintf("%s is given twice (line %d first)", name, f.line)})
			continue
		}
		fields[name] = field{name: name, line: n, value: unquote(strings.TrimSpace(value))}
	}
	return fields, errs
}

// stripComment takes away a comment: from a "#" that follows a space and
// is followed by a space or the end of the line, outside quotes.
func stripComment(s string) string {
	var quote rune
	for i, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			// A quote opens only at the start of a value.
			if i > 0 && (s[i-1] == ' ' || s[i-1] == ':' || s[i-1] == '\t') {
				quote = r
			}
		case r == '#':
			if (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
				return strings.TrimRight(s[:i], " \t")
			}
		}
	}
	return strings.TrimRight(s, " \t")
}

// unquote takes a value out of its quotes.
func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

// itemsOf is a list field's items: its lines, or its one value split at
// commas when split.
func itemsOf(f field, split bool) []item {
	if f.listed {
		return f.items
	}
	if !split {
		return []item{{line: f.line, value: f.value}}
	}
	var out []item
	for _, p := range strings.Split(f.value, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, item{line: f.line, value: p})
		}
	}
	return out
}

// parseOutcomes reads the outcomes: on one line, kinds of the list joined
// by "or" ("restarted or gone"), or one PromQL condition; as a list, each
// item a kind or a condition.
func parseOutcomes(f field, bad func(field, string, ...any)) []Outcome {
	var out []Outcome
	one := func(at field, s string) {
		low := strings.ToLower(strings.TrimSpace(s))
		if slices.Contains(outcomeKinds, low) {
			if !slices.ContainsFunc(out, func(o Outcome) bool { return o.Kind == low }) {
				out = append(out, Outcome{Kind: low})
			}
			return
		}
		if condition(s) == "" {
			out = append(out, Outcome{Kind: firetest.OutcomeQuery, Query: strings.TrimSpace(s)})
			return
		}
		bad(at, "outcome %q is neither one of the list (%s) nor a PromQL condition", s, strings.Join(outcomeKinds, ", "))
	}
	if f.listed {
		for _, it := range f.items {
			one(field{name: f.name, line: it.line}, it.value)
		}
		return out
	}
	parts := regexp.MustCompile(`(?i)\s+or\s+|\s*,\s*`).Split(strings.TrimSpace(f.value), -1)
	allKinds := true
	for _, p := range parts {
		if !slices.Contains(outcomeKinds, strings.ToLower(p)) {
			allKinds = false
		}
	}
	if allKinds {
		for _, p := range parts {
			one(f, p)
		}
		return out
	}
	// Not every part is of the list: the whole is a condition, whose own
	// "or" is PromQL's, or it is wrong.
	one(f, f.value)
	return out
}

// condition says why s is not a PromQL condition: "" when it is one. A
// bare metric's name is not, so that a mistyped outcome is not taken for
// a query of a metric of that name.
func condition(s string) string {
	expr, err := promql.ParseExpr(s)
	if err != nil {
		return err.Error()
	}
	if bare(expr) {
		return "metrics' names alone are not a condition"
	}
	return ""
}

// bare says an expression is only metrics' names, joined by or, and or
// unless at most: words of an outcome, such as "restarted or exploded",
// read as PromQL.
func bare(expr parser.Expr) bool {
	switch e := expr.(type) {
	case *parser.ParenExpr:
		return bare(e.Expr)
	case *parser.BinaryExpr:
		return (e.Op == parser.LOR || e.Op == parser.LAND || e.Op == parser.LUNLESS) && bare(e.LHS) && bare(e.RHS)
	case *parser.VectorSelector:
		for _, m := range e.LabelMatchers {
			if m.Name != plabels.MetricName {
				return false
			}
		}
		return true
	}
	return false
}

// firstMetric is the first metric's name a condition selects; "" when it
// names none.
func firstMetric(q string) string {
	expr, err := promql.ParseExpr(q)
	if err != nil {
		return ""
	}
	for _, sel := range parser.ExtractSelectors(expr) {
		for _, m := range sel {
			if m.Name == plabels.MetricName && m.Type == plabels.MatchEqual {
				return m.Value
			}
		}
	}
	return ""
}

var appliesTo = regexp.MustCompile(`^(?i:(?:an?\s+|every\s+)?([A-Za-z]+?)s?)?(?:\s*\bin\s+(?:the\s+)?(?:namespace\s+)?([a-z0-9]([-a-z0-9]*[a-z0-9])?))?(?:\s*\b(?:with\s+(?:the\s+)?labels?|labell?ed)\s+(.+))?$`)

// parseAppliesTo reads what a signature applies to: "StatefulSet with
// label app.kubernetes.io/component=executor", "Pod in namespace analytics",
// "any". It answers why not when it cannot.
func parseAppliesTo(s string) (kind, namespace, selector, why string) {
	s = strings.TrimSpace(s)
	switch strings.ToLower(s) {
	case "", "any", "anything", "every object", "all":
		return "", "", "", ""
	}
	m := appliesTo.FindStringSubmatch(s)
	if m == nil {
		return "", "", "", fmt.Sprintf("applies_to %q is not a kind with a namespace or a label, such as StatefulSet with label app.kubernetes.io/component=executor", s)
	}
	if m[1] != "" {
		i := slices.IndexFunc(appliesKinds, func(k string) bool { return strings.EqualFold(k, m[1]) })
		if i < 0 {
			return "", "", "", fmt.Sprintf("applies_to: %q is not a kind a signature applies to (%s)", m[1], strings.Join(appliesKinds, ", "))
		}
		kind = appliesKinds[i]
	}
	namespace, selector = m[2], strings.TrimSpace(m[4])
	if selector != "" {
		if _, err := labels.Parse(selector); err != nil {
			return kind, namespace, "", fmt.Sprintf("applies_to: the label selector %q does not read: %v", selector, err)
		}
	}
	if kind == "Node" && namespace != "" {
		return kind, "", selector, "applies_to: a node is in no namespace"
	}
	return kind, namespace, selector, ""
}

// looksLikeTestName says a detector is written as a test's name (lower
// case words joined by dashes, such as rising-flor), not as a condition:
// a mistyped name is then said to be no detector's, not read as PromQL's
// subtraction of two metrics.
func looksLikeTestName(s string) bool {
	return testName.MatchString(s) && strings.Contains(s, "-")
}

var testName = regexp.MustCompile(`^[a-z]+(-[a-z]+)+$`)

// spanWords writes a time as the form takes it: 10m, 1h, 90s.
func spanWords(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	case d%time.Minute == 0:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	}
	return strconv.Itoa(int(d/time.Second)) + "s"
}

var span = regexp.MustCompile(`^(\d+)\s*(s|secs?|seconds?|m|mins?|minutes?|h|hrs?|hours?|d|days?)$`)

// parseSpan reads a time: 20m, 1h30m, 90 minutes, 2 hours; more than none
// and at most 7 days.
func parseSpan(s string) (time.Duration, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	d, err := time.ParseDuration(s)
	if err != nil {
		m := span.FindStringSubmatch(s)
		if m == nil {
			return 0, false
		}
		n, _ := strconv.Atoi(m[1])
		d = time.Duration(n) * unit(m[2])
	}
	if d <= 0 || d > maxSpan || d%time.Second != 0 {
		return 0, false
	}
	return d, true
}

func unit(u string) time.Duration {
	switch u[0] {
	case 's':
		return time.Second
	case 'm':
		return time.Minute
	case 'h':
		return time.Hour
	default:
		return 24 * time.Hour
	}
}

// parsePercent reads a likelihood: 80% or 80.
func parsePercent(s string) (int, bool) {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%"))
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 0 && n <= 100
}

var leadFigure = regexp.MustCompile(`(\d+)`)
var leadUnit = regexp.MustCompile(`(?i)\b(s|secs?|seconds?|m|mins?|minutes?|h|hrs?|hours?|d|days?)\b`)

// upperLead is the longest time a lead time in words names, each figure in
// the unit that follows it ("10 to 15 minutes, sometimes less" is 15
// minutes, "30 seconds to 5 minutes" 5); 0 when it names none.
func upperLead(s string) time.Duration {
	var best time.Duration
	for _, m := range leadFigure.FindAllStringSubmatchIndex(s, -1) {
		n, err := strconv.Atoi(s[m[2]:m[3]])
		u := leadUnit.FindStringSubmatch(s[m[3]:])
		if err != nil || u == nil || strings.HasPrefix(s[m[3]:], "%") {
			continue
		}
		// Beyond maxSpan every figure is the same: twice it is cut there.
		d := unit(strings.ToLower(u[1]))
		best = max(best, time.Duration(min(n, int(maxSpan/d)))*d)
	}
	return best
}

// FieldLine is the line of the form a field is on; 0 when it has none.
func FieldLine(text, name string) int {
	fields, _ := readForm(text)
	return fields[name].line
}
