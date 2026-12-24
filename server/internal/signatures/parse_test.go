package signatures

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
)

// The design's example, as docs/observability.md writes it, comments and
// all ("What one contains").
const designForm = `id: engine.fabric-drop
title: Fabric connection drop between executors
applies_to: StatefulSet with label app.kubernetes.io/component=executor
detector: invariant-break            # one of the profile tests, or a PromQL condition
metric: fabric_connection_drops_total
fires: at once
during_change: record                # record, warn or fire
hold: 30m                            # how long the warning stays without news
predicts: loss of the executor       # in words, for people
outcome: restarted or gone           # how the console can tell that it happened
within: 20m
likelihood: 80%                      # as stated by its author
lead_time: 10 to 15 minutes, sometimes less
severity: error
notify: early-warnings               # the channels to tell at once
checks:                              # what the person should look at first
  - The executor's node: network errors and drops, in the last 30 minutes
  - Other executors on the same node or switch
  - The coordinator's view of this executor
known_issue: KI-12                   # optional
source: operator                     # operator, mined from C-41, or a pack
state: live                          # draft, test, pilot, live, retired
`

// A whole signature: every field of the design's form is read (MX-17).
func TestParseAWholeSignature(t *testing.T) {
	v, errs := Parse(designForm)
	if len(errs) > 0 {
		t.Fatalf("errors: %+v", errs)
	}
	eighty := 80
	want := Version{
		Check: "engine.fabric-drop", Form: designForm, Title: "Fabric connection drop between executors",
		AppliesKind: "StatefulSet", AppliesSelector: "app.kubernetes.io/component=executor",
		Detector: firetest.DetectorInvariantBreak, Metric: "fabric_connection_drops_total", Fires: "at once", DuringChange: DuringRecord, Hold: 30 * time.Minute,
		Predicts: "loss of the executor", Outcomes: []Outcome{{Kind: firetest.OutcomeRestarted}, {Kind: firetest.OutcomeGone}},
		Within: 20 * time.Minute, Likelihood: &eighty, LeadTime: "10 to 15 minutes, sometimes less", Severity: "error",
		Channels: []string{"early-warnings"},
		Checks: []string{
			"The executor's node: network errors and drops, in the last 30 minutes",
			"Other executors on the same node or switch",
			"The coordinator's view of this executor",
		},
		KnownIssue: "KI-12", Origin: OriginOperator,
	}
	if !reflect.DeepEqual(v, want) {
		t.Errorf("got\n%+v\nwant\n%+v", v, want)
	}
}

// without is the design's form with the lines of some fields taken out.
func without(names ...string) string {
	var out []string
	skip := false
	for _, line := range strings.Split(designForm, "\n") {
		if strings.HasPrefix(line, "  -") {
			if !skip {
				out = append(out, line)
			}
			continue
		}
		name, _, _ := strings.Cut(line, ":")
		skip = false
		for _, n := range names {
			if name == n {
				skip = true
			}
		}
		if !skip {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// Each required field missing is named, on no line; the rest is still read.
func TestParseEachRequiredFieldMissing(t *testing.T) {
	for _, name := range []string{"id", "title", "detector", "metric", "predicts", "outcome", "within", "severity"} {
		t.Run(name, func(t *testing.T) {
			v, errs := Parse(without(name))
			if len(errs) != 1 || errs[0].Field != name || errs[0].Line != 0 || !strings.Contains(errs[0].Message, name+" is missing") {
				t.Fatalf("errors: %+v", errs)
			}
			if name != "title" && v.Title == "" {
				t.Errorf("the rest was not read: %+v", v)
			}
		})
	}
	// None of the others is required: the hold is twice the upper lead
	// time, the change's rule is record, it fires at once, it tells every
	// channel switched on for early warnings, and no figure was stated.
	v, errs := Parse(without("applies_to", "fires", "during_change", "hold", "likelihood", "notify", "checks", "known_issue", "source", "state"))
	if len(errs) > 0 {
		t.Fatalf("errors: %+v", errs)
	}
	if v.Hold != 30*time.Minute || v.DuringChange != DuringRecord || v.Fires != FiresAtOnce || v.Likelihood != nil || len(v.Channels) != 0 || v.AppliesKind != "" || v.Origin != OriginOperator {
		t.Errorf("defaults: %+v", v)
	}
	// Without a hold the lead time must give a figure to take twice.
	form := strings.Replace(without("hold"), "lead_time: 10 to 15 minutes, sometimes less", "lead_time: a little", 1)
	if _, errs := Parse(form); len(errs) != 1 || errs[0].Field != "hold" {
		t.Errorf("no hold and no figure: %+v", errs)
	}
	// The detector query needs its condition; target-not-scraped names no
	// metric.
	if _, errs := Parse(strings.Replace(designForm, "detector: invariant-break ", "detector: query ", 1)); len(errs) != 1 || errs[0].Field != "condition" {
		t.Errorf("a query with no condition: %+v", errs)
	}
	if _, errs := Parse(strings.Replace(designForm, "detector: invariant-break ", "detector: target-not-scraped ", 1)); len(errs) != 1 || errs[0].Field != "metric" || errs[0].Line != 5 {
		t.Errorf("target-not-scraped with a metric: %+v", errs)
	}
}

// An outcome that is neither of the list nor a query is refused, on its
// line; one of the list, several, or a PromQL condition are read.
func TestParseAnOutcomeNeitherInTheListNorAQuery(t *testing.T) {
	with := func(outcome string) string {
		return strings.Replace(designForm, "outcome: restarted or gone           # how the console can tell that it happened", "outcome: "+outcome, 1)
	}
	for _, bad := range []string{
		"loss of the executor",
		"restartd",              // a typo: a metric's name alone is not a condition
		"restarted or exploded", // one of the list, one not
		"rate(foo[5m] > 1",      // not PromQL
	} {
		_, errs := Parse(with(bad))
		if len(errs) != 1 || errs[0].Field != "outcome" || errs[0].Line != 10 || !strings.Contains(errs[0].Message, "neither one of the list") {
			t.Errorf("%q: %+v", bad, errs)
		}
	}
	for outcome, want := range map[string][]Outcome{
		"oom-killed":                     {{Kind: firetest.OutcomeOOMKilled}},
		"not-ready, node-not-ready":      {{Kind: firetest.OutcomeNotReady}, {Kind: firetest.OutcomeNodeNotReady}},
		"restarted or Gone or restarted": {{Kind: firetest.OutcomeRestarted}, {Kind: firetest.OutcomeGone}},
		`kube_pod_status_ready{condition="false"} == 1 or kube_pod_container_status_restarts_total > 3`: {{Kind: firetest.OutcomeQuery, Query: `kube_pod_status_ready{condition="false"} == 1 or kube_pod_container_status_restarts_total > 3`}},
		`up{job="engine"}`: {{Kind: firetest.OutcomeQuery, Query: `up{job="engine"}`}},
	} {
		v, errs := Parse(with(outcome))
		if len(errs) > 0 || !reflect.DeepEqual(v.Outcomes, want) {
			t.Errorf("%q: %+v %+v", outcome, v.Outcomes, errs)
		}
	}
	// As a list: each item one of the list or a condition, each on its line.
	form := with("\n  - restarted\n  - kube_pod_status_ready{condition=\"false\"} == 1\n  - loss of the executor")
	v, errs := Parse(form)
	if len(errs) != 1 || errs[0].Field != "outcome" || errs[0].Line != 13 {
		t.Errorf("a list: %+v", errs)
	}
	if len(v.Outcomes) != 2 || v.Outcomes[1].Kind != firetest.OutcomeQuery {
		t.Errorf("a list's outcomes: %+v", v.Outcomes)
	}
}

// What the form's shape and the other fields refuse, each on its line.
func TestParseRefusesWhatItCannotRead(t *testing.T) {
	for name, c := range map[string]struct {
		from, to string
		field    string
		line     int
	}{
		"unknown field":   {"severity: error", "severity: error\nowner: me", "owner", 15},
		"twice":           {"severity: error", "severity: error\nseverity: warning", "severity", 15},
		"id":              {"id: engine.fabric-drop", "id: Fabric Drop", "id", 1},
		"id with no area": {"id: engine.fabric-drop", "id: fabric-drop", "id", 1},
		"applies_to kind": {"applies_to: StatefulSet", "applies_to: Widget", "applies_to", 3},
		"selector":        {"label app.kubernetes.io/component=executor", "label app in (", "applies_to", 3},
		"metric":          {"metric: fabric_connection_drops_total", "metric: fabric-drops", "metric", 5},
		"fires":           {"fires: at once", "fires: hourly", "fires", 6},
		"during_change":   {"during_change: record ", "during_change: ignore ", "during_change", 7},
		"hold":            {"hold: 30m ", "hold: a while ", "hold", 8},
		"hold too long":   {"hold: 30m ", "hold: 8 days ", "hold", 8},
		"within":          {"within: 20m", "within: soon", "within", 11},
		"likelihood":      {"likelihood: 80%", "likelihood: 120%", "likelihood", 12},
		"severity":        {"severity: error", "severity: critical", "severity", 14},
		"known_issue":     {"known_issue: KI-12", "known_issue: issue 12", "known_issue", 20},
		"source":          {"source: operator ", "source: a friend ", "source", 21},
		"state":           {"state: live ", "state: on ", "state", 22},
		"indented":        {"within: 20m", "within: 20m\n   stray", "", 12},
		"list for one":    {"within: 20m", "within:\n  - 20m", "within", 11},
	} {
		_, errs := Parse(strings.Replace(designForm, c.from, c.to, 1))
		if len(errs) != 1 || errs[0].Field != c.field || errs[0].Line != c.line {
			t.Errorf("%s: %+v", name, errs)
		}
	}
}

// The other forms a field takes.
func TestParseReadsEachFieldsForms(t *testing.T) {
	form := `id: kafka.under-replicated
title: "Partitions under-replicated # of them"
applies_to: Pods in namespace kafka labelled app=broker
detector: kafka_under_replicated_partitions > 0
fires: At once
during_change: Warn
predicts: a broker drops out
outcome: not-ready
within: 1h30m
likelihood: 60
lead_time: about 6 to 8 min
severity: Warning
notify:
  - Slack #ops-early-warnings
  - pager
checks: The broker's disk
source: mined from C-41
`
	v, errs := Parse(form)
	if len(errs) > 0 {
		t.Fatalf("errors: %+v", errs)
	}
	sixty := 60
	if v.Title != "Partitions under-replicated # of them" || v.AppliesKind != "Pod" || v.AppliesNamespace != "kafka" || v.AppliesSelector != "app=broker" ||
		v.Detector != firetest.DetectorQuery || v.Condition != "kafka_under_replicated_partitions > 0" || v.Metric != "kafka_under_replicated_partitions" ||
		v.DuringChange != DuringWarn || v.Within != 90*time.Minute || !reflect.DeepEqual(v.Likelihood, &sixty) || v.Hold != 16*time.Minute || v.Severity != "warning" ||
		!reflect.DeepEqual(v.Channels, []string{"Slack #ops-early-warnings", "pager"}) || !reflect.DeepEqual(v.Checks, []string{"The broker's disk"}) ||
		v.Origin != OriginSuggested || v.OriginCase != "C-41" {
		t.Errorf("%+v", v)
	}
	// A query's condition on a line of its own; target-not-scraped; a node.
	v, errs = Parse(strings.Replace(form, "detector: kafka_under_replicated_partitions > 0", "detector: query\ncondition: sum by (pod) (rate(engine_spill_bytes_total[5m])) > 1e6", 1))
	if len(errs) > 0 || v.Condition != "sum by (pod) (rate(engine_spill_bytes_total[5m])) > 1e6" || v.Metric != "engine_spill_bytes_total" {
		t.Errorf("a condition: %+v %+v", v, errs)
	}
	if _, errs := Parse(strings.Replace(form, "applies_to: Pods in namespace kafka labelled app=broker", "applies_to: Node in kube-system", 1)); len(errs) != 1 || errs[0].Field != "applies_to" {
		t.Errorf("a node in a namespace: %+v", errs)
	}
	v, errs = Parse(strings.Replace(form, "applies_to: Pods in namespace kafka labelled app=broker", "applies_to: every node", 1))
	if len(errs) > 0 || v.AppliesKind != "Node" {
		t.Errorf("every node: %+v %+v", v, errs)
	}
}

// A profile test on a kind that has no profile is refused, with why: it
// would never fire. Any other detector takes the kind.
func TestAProfileTestIsRefusedOnAKindWithNoProfile(t *testing.T) {
	form := func(kind, detector string) string {
		return "id: engine.leak\ntitle: A leak\napplies_to: " + kind + "\ndetector: " + detector + "\nmetric: engine_buffers\nfires: at once\nhold: 30m\npredicts: a kill\noutcome: restarted\nwithin: 2h\nseverity: warning\n"
	}
	for _, kind := range []string{"Job", "CronJob", "PersistentVolumeClaim"} {
		if _, errs := Parse(form(kind, "rising-floor")); len(errs) != 1 || errs[0].Field != "applies_to" {
			t.Errorf("%s: %+v", kind, errs)
		}
		if _, errs := Parse(form(kind, "invariant-break")); len(errs) != 0 {
			t.Errorf("%s with another detector: %+v", kind, errs)
		}
	}
	for _, kind := range []string{"Pod", "ReplicaSet", "Deployment", "Node"} {
		if _, errs := Parse(form(kind, "rising-floor")); len(errs) != 0 {
			t.Errorf("%s: %+v", kind, errs)
		}
	}
}

func TestUpperLead(t *testing.T) {
	for s, want := range map[string]time.Duration{
		"10 to 15 minutes, sometimes less": 15 * time.Minute,
		"2h":                               2 * time.Hour,
		"about 90 s":                       90 * time.Second,
		"a day or 2 days":                  48 * time.Hour,
		"soon":                             0,
		"30 seconds to 5 minutes":          5 * time.Minute,
		"90 minutes to 2 hours":            2 * time.Hour,
		"5 minutes in 95% of cases":        5 * time.Minute,
		"15":                               0,
	} {
		if got := upperLead(s); got != want {
			t.Errorf("%q: %s, want %s", s, got, want)
		}
	}
}
