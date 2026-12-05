package lestrade

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/signatures"
)

// What a warning says (docs/observability.md, "How it reaches people"):
// the sentence that matters, what it has meant before, and what to check
// first. The sentence names no time of day: the channels' message and the
// case add the time in the console's zone, the browser in its own.

// Sentence is what a warning's firings say: one object and what changed
// on it, or, for a grouped warning, how many objects and the nodes most
// of them are on (decision 6).
func Sentence(firings []Firing, v signatures.Version) string {
	if len(firings) == 0 {
		return ""
	}
	what := v.Metric
	if what == "" {
		what = firstNonEmpty(v.Title, v.Check)
	}
	if len(firings) == 1 {
		f := firings[0]
		switch v.Detector {
		case firetest.DetectorTargetNotScraped:
			return fmt.Sprintf("%s: its target is no longer scraped", f.Object.Name)
		case firetest.DetectorInvariantBreak:
			return fmt.Sprintf("%s: %s rose by %s", f.Object.Name, what, number(f.Value))
		}
		return fmt.Sprintf("%s: %s (value %s)", f.Object.Name, lowerFirst(firstNonEmpty(v.Title, what)), number(f.Value))
	}
	verb := "fired"
	switch v.Detector {
	case firetest.DetectorTargetNotScraped:
		verb = "stopped being scraped"
		what = "targets"
	case firetest.DetectorInvariantBreak:
		verb = "rose"
	}
	var s string
	if v.Detector == firetest.DetectorTargetNotScraped {
		s = fmt.Sprintf("%d targets %s", len(firings), verb)
	} else {
		s = fmt.Sprintf("%s %s on %d %s", what, verb, len(firings), plural(len(firings), "object", "objects"))
	}
	if n, nodes := mostOnNodes(firings); len(nodes) > 0 {
		many := fmt.Sprintf("%d of them", n)
		if n == len(firings) {
			many = "all of them"
		}
		s += fmt.Sprintf(", %s on %s %s", many, plural(len(nodes), "node", "nodes"), joinAnd(nodes))
	}
	return s
}

// mostOnNodes are the fewest nodes, at most three and fewer than the
// objects, that more than half of the firings are on, and how many are;
// none when no such nodes are.
func mostOnNodes(firings []Firing) (int, []string) {
	count := map[string]int{}
	for _, f := range firings {
		if f.Object.Node != "" && f.Object.Kind != "Node" {
			count[f.Object.Node]++
		}
	}
	nodes := make([]string, 0, len(count))
	for n := range count {
		nodes = append(nodes, n)
	}
	slices.SortFunc(nodes, func(a, b string) int {
		if count[a] != count[b] {
			return count[b] - count[a]
		}
		return strings.Compare(a, b)
	})
	n := 0
	for i, node := range nodes {
		if i == 3 || i+1 >= len(firings) {
			break
		}
		n += count[node]
		if 2*n > len(firings) {
			out := slices.Clone(nodes[:i+1])
			slices.Sort(out)
			return n, out
		}
	}
	return 0, nil
}

// Basis is what the warning has meant before: the counts once there are
// any (followed by the outcome in so many of the past occurrences), else
// the author's figure.
func Basis(v signatures.Version) string {
	predicts := firstNonEmpty(strings.TrimSpace(v.Predicts), "what it predicts")
	within := ""
	if v.Within > 0 {
		within = " within " + Minutes(v.Within)
	}
	scored := v.Counts.Followed + v.Counts.NotFollowed
	switch {
	case scored > 0:
		s := fmt.Sprintf("Followed by %s%s in %d of %d past occurrences.", lowerFirst(predicts), within, v.Counts.Followed, scored)
		if v.Likelihood != nil {
			s += fmt.Sprintf(" The author's stated figure is %d%%.", *v.Likelihood)
		}
		return s
	case v.Likelihood != nil:
		return fmt.Sprintf("Followed by %s%s in %d%% of cases, as its author states; no past occurrence is scored yet.", lowerFirst(predicts), within, *v.Likelihood)
	}
	return fmt.Sprintf("Predicts %s%s; no past occurrence is scored yet.", lowerFirst(predicts), within)
}

// Estimate is how likely the outcome is, in percent (decision 4): from
// the author's stated figure weighed as ten occurrences, moved by the
// results; prevented firings and those during a change count neither
// way. With no stated figure it is the plain ratio, once there are five
// results; nil before.
func Estimate(v signatures.Version) *int {
	f, n := v.Counts.Followed, v.Counts.NotFollowed
	var p float64
	switch {
	case v.Likelihood != nil:
		p = (float64(*v.Likelihood)/100*10 + float64(f)) / float64(10+f+n)
	case f+n >= 5:
		p = float64(f) / float64(f+n)
	default:
		return nil
	}
	out := int(p*100 + 0.5)
	return &out
}

// Minutes says a duration in minutes, or hours when whole.
func Minutes(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m >= 120 && m%60 == 0 {
		return fmt.Sprintf("%d hours", m/60)
	}
	return fmt.Sprintf("%d %s", m, plural(m, "minute", "minutes"))
}

// ChangeWords say a change under way, by its kind and what it is on.
func ChangeWords(kind string, on firetest.Object) string {
	name := on.Name
	if on.WorkloadName != "" && on.Kind != "Node" {
		name = on.WorkloadKind + " " + on.WorkloadName
	}
	switch kind {
	case planned.KindRollout:
		return "a rollout of " + name
	case planned.KindReplicas:
		return "a change of replicas of " + name
	case planned.KindPodDeleting:
		return "the pod " + on.Name + " being deleted"
	case planned.KindNodeCordoned:
		return "node " + firstNonEmpty(on.Node, on.Name) + " cordoned"
	case planned.KindNodeDraining:
		return "node " + firstNonEmpty(on.Node, on.Name) + " draining"
	case planned.KindWatsonCommand:
		return "a Watson command on " + name
	case planned.KindApprovedChange:
		return "an approved change on " + name
	case planned.KindAutomationRun:
		return "an Automation run on " + name
	case planned.KindConsoleDelete:
		return "a deletion through the console on " + name
	case planned.KindCaseFix:
		return "a fix recorded on its case"
	case "":
		return ""
	}
	return "a change (" + kind + ") on " + name
}

// stamp says a moment as the channels and the case read it: the time in
// the console's zone, with the zone.
func stamp(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	return t.In(loc).Format("15:04 MST")
}

// number says a value with at most three significant digits: an
// increase is extrapolated over its window (1.2222…), which says no more
// than 1.22.
func number(v float64) string { return strconv.FormatFloat(v, 'g', 3, 64) }

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func joinAnd(list []string) string {
	switch len(list) {
	case 0:
		return ""
	case 1:
		return list[0]
	}
	return strings.Join(list[:len(list)-1], ", ") + " and " + list[len(list)-1]
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	if len(s) > 1 && strings.ToUpper(s[:2]) == s[:2] {
		return s // an initialism: OOM, CPU
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func firstNonEmpty(list ...string) string {
	for _, s := range list {
		if s != "" {
			return s
		}
	}
	return ""
}
