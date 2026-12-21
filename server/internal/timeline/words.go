package timeline

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The lines in words ---

// checkWords name what a catalogue's check watches (decision 16), as a
// line says it. A check left out is named by its metric (the threads'
// check among them: owner-42's test of the server's words reads any
// "threads" as processing capacity). Sockets and open files are said as
// counts, so that a leak's line reads "Socket count of engine starts
// climbing like a leak" (MX-80).
var checkWords = map[string]string{
	"workload.memory-floor":   "Memory",
	"workload.cpu-throttling": "vCPU throttling",
	"workload.cpu":            "vCPU",
	"workload.restarts":       "Restarts",
	"workload.sockets":        "Socket count",
	"workload.open-files":     "Open file count",
	"node.memory-available":   "Available memory",
	"node.filesystem":         "Free disk",
	"node.conntrack":          "Conntrack entries",
	"node.network-errors":     "Network errors",
	"volume.space":            "Space used",
}

// noun is what a finding is of, in words: its check's, else its metric.
func noun(f stats.Finding) string {
	if w, ok := checkWords[f.Check]; ok {
		return w
	}
	return f.Metric
}

// onsetText is a finding's onset as a line says it: "Memory floor of
// engine-executor starts rising, on all 6 replicas".
func onsetText(f stats.Finding, o firetest.Object) string {
	what, of := noun(f), objectWords(o)
	var text string
	switch f.Kind {
	case stats.FindingRisingFloor:
		text = fmt.Sprintf("%s floor of %s starts rising", what, of)
	case stats.FindingLeak:
		// A leak's peers are its climbing pods, said below (MX-63).
		text = fmt.Sprintf("%s of %s starts climbing like a leak", what, of)
	case stats.FindingTrendToLimit:
		text = fmt.Sprintf("%s of %s starts toward its limit", what, of)
	case stats.FindingLevelShift:
		text = fmt.Sprintf("%s of %s shifts to a new level", what, of)
	case stats.FindingFlatTop:
		text = fmt.Sprintf("%s of %s stays flat at its top", what, of)
	case stats.FindingNotComingBack:
		text = fmt.Sprintf("%s of %s stops coming back down", what, of)
	case stats.FindingRateAboveHistory:
		text = fmt.Sprintf("%s of %s rises faster than in any hour before", what, of)
	case stats.FindingSeasonalDeparture:
		text = fmt.Sprintf("%s of %s leaves its usual level for the hour", what, of)
	case stats.FindingConstantBreak:
		text = fmt.Sprintf("%s of %s leaves its constant value", what, of)
	default:
		text = fmt.Sprintf("%s of %s starts to move", what, of)
	}
	if p := f.Peers; p != nil && p.Of > 1 {
		if p.Showing >= p.Of {
			text += fmt.Sprintf(", on all %d replicas", p.Of)
		} else if p.Showing > 0 {
			text += fmt.Sprintf(", on %d of %d replicas", p.Showing, p.Of)
		}
	}
	return text
}

// named is what kind of thing was raised, with the number people call it
// by (MX-46): "Anomaly A-12"; one without is its kind alone.
func named(kind string, number int64) string {
	if n := lestrade.NumberText(number); n != "" {
		return kind + " " + n
	}
	return kind
}

// trendText is a trend's raising as a line says it: "Trend A-12 raised:
// reaches the 8 GiB limit in 5 to 7 hours".
func trendText(a lestrade.Anomaly) string {
	f := a.Finding
	if f.Limit == nil || f.Arrives == nil || f.Arrives.From.IsZero() {
		return named("Trend", a.Number) + " raised: " + strings.TrimSuffix(firstText(a.Sentence, f.Detail, a.Check), ".")
	}
	limit := valueWords(f.Limit.Value, unitOf(f.Metric))
	if limit == "" {
		limit = f.Limit.Text
	}
	return fmt.Sprintf("%s raised: reaches the %s limit %s", named("Trend", a.Number), limit, inWords(f.Arrives.From.Sub(a.Began), f.Arrives.To.Sub(a.Began)))
}

// inWords says when a range of arrivals is from now: "in 5 to 7 hours",
// "in 20 to 50 minutes", "in about 6 hours".
func inWords(lo, hi time.Duration) string {
	if hi < lo {
		lo, hi = hi, lo
	}
	if hi < 90*time.Minute {
		a, b := int(math.Round(lo.Minutes())), int(math.Round(hi.Minutes()))
		if a == b {
			return fmt.Sprintf("in about %d minutes", a)
		}
		return fmt.Sprintf("in %d to %d minutes", a, b)
	}
	a, b := int(math.Round(lo.Hours())), int(math.Round(hi.Hours()))
	if a == b {
		return fmt.Sprintf("in about %d hours", a)
	}
	return fmt.Sprintf("in %d to %d hours", a, b)
}

// momentText is a metric moment as a line says it: "… p99 doubles",
// "Memory of executor-3 rises from 2 GiB to 7 GiB".
func momentText(title string, c stats.Change, unit string) string {
	if c.Before > 0 && c.After > 0 {
		switch r := c.After / c.Before; {
		case r >= Doubles:
			return title + " doubles"
		case r <= 1/Doubles:
			return title + " halves"
		}
	}
	verb := "rises"
	if c.Direction == stats.Down || c.After < c.Before {
		verb = "falls"
	}
	from, to := valueWords(c.Before, unit), valueWords(c.After, unit)
	if from == "" || to == "" {
		return title + " " + verb
	}
	return fmt.Sprintf("%s %s from %s to %s", title, verb, from, to)
}

// objectWords names an object as a line says it.
func objectWords(o firetest.Object) string {
	switch o.Kind {
	case "", metrics.ObjectCluster:
		return "the cluster"
	case "Node":
		return "node " + o.Name
	case "Namespace":
		return "namespace " + o.Name
	}
	return o.Name
}

// namedObject names an object whole, with its kind and namespace:
// "StatefulSet analytics/engine-executor", "node w-07".
func namedObject(o firetest.Object) string {
	switch o.Kind {
	case "", metrics.ObjectCluster, "Node", "Namespace":
		return objectWords(o)
	case "HelmRelease":
		return "Helm release " + o.Namespace + "/" + o.Name
	}
	return o.Kind + " " + o.Namespace + "/" + o.Name
}

// andMore lists the first names, and counts the rest.
func andMore(names []string) string {
	if len(names) <= maxNamed {
		return strings.Join(names, " and ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:maxNamed], ", "), len(names)-maxNamed)
}

// Words say what was already wrong when the window starts, for people:
// "3 alerts were already active when this window starts"; "" for none.
func (a *Already) Words() string {
	switch {
	case a == nil || a.Count == 0:
		return ""
	case a.Count == 1:
		return "1 alert was already active when this window starts"
	}
	return fmt.Sprintf("%d alerts were already active when this window starts", a.Count)
}

// UnreadWords say which source could not be read, and why; "" for none.
func (a *Already) UnreadWords() string {
	if a == nil {
		return ""
	}
	var out []string
	for _, u := range a.Unread {
		out = append(out, fmt.Sprintf("The %s alerts already active when this window starts are not known: %s.", u.Source, strings.TrimSuffix(u.Why, ".")))
	}
	return strings.Join(out, " ")
}

// unitOf is the unit of a metric's values, from its name.
func unitOf(metric string) string {
	switch {
	case strings.HasSuffix(metric, "_bytes"):
		return metrics.UnitBytes
	case strings.HasSuffix(metric, "_seconds"):
		return metrics.UnitSeconds
	case strings.HasSuffix(metric, "_ratio"):
		return metrics.UnitRatio
	}
	return metrics.UnitCount
}

// valueWords writes a value in its unit: "8 GiB", "180 ms", "0.42".
func valueWords(v float64, unit string) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return ""
	}
	trim := func(x float64) string { return strconv.FormatFloat(x, 'f', -1, 64) }
	round := func(x float64) float64 { return math.Round(x*10) / 10 }
	switch unit {
	case metrics.UnitBytes:
		for _, u := range []struct {
			name string
			size float64
		}{{"TiB", 1 << 40}, {"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}} {
			if math.Abs(v) >= u.size {
				return trim(round(v/u.size)) + " " + u.name
			}
		}
		return trim(math.Round(v)) + " B"
	case metrics.UnitSeconds:
		if math.Abs(v) < 1 {
			return trim(math.Round(v*1000)) + " ms"
		}
		return trim(round(v)) + " s"
	case metrics.UnitRatio:
		return trim(math.Round(v*100)) + "%"
	}
	return strconv.FormatFloat(v, 'g', 3, 64)
}

// sentence is s with a capital first letter.
func sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

func firstText(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}
