package timeline

import (
	"cmp"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ucesys/221b/server/internal/clusteralerts"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/views"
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

// onsetText is a finding's onset as a line says it, its object named as
// its chart's title names it (MX-76): "Memory floor of StatefulSet
// engine-executor starts rising, on all 6 replicas".
func onsetText(f stats.Finding, o firetest.Object) string {
	what, of := noun(f), objectTitle(o)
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

// momentText is a metric moment as a line says it, in its chart's title's
// words (MX-76): "… p99 of Deployment engine doubles", "vCPU of pod
// engine-7c8b5-m9q4z rises from 0.2 to 1.4".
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

// objectTitle names an object as a chart's title does (MX-76): "pod
// engine-7c8b5-m9q4z", "Deployment engine", "node w-07", "volume claim
// data-0", "the cluster".
func objectTitle(o firetest.Object) string {
	switch o.Kind {
	case "", metrics.ObjectCluster:
		return "the cluster"
	case "Pod":
		return "pod " + o.Name
	case "Node":
		return "node " + o.Name
	case "PersistentVolumeClaim":
		return "volume claim " + o.Name
	case "Namespace":
		return "namespace " + o.Name
	}
	return o.Kind + " " + o.Name
}

// ofObject is what a chart shows of an object, as its title and a metric
// line say it: "vCPU of pod engine-7c8b5-m9q4z".
func ofObject(what string, o firetest.Object) string {
	return what + " of " + objectTitle(o)
}

// placeWords say where an object is, as the line under a chart's title
// says it (MX-76): its namespace and, for a pod, its workload, "analytics
// · Deployment engine"; "" for what is in no namespace.
func placeWords(o firetest.Object) string {
	var parts []string
	if o.Namespace != "" && o.Kind != "Node" {
		parts = append(parts, o.Namespace)
	}
	if o.Kind == "Pod" && o.WorkloadKind != "" {
		parts = append(parts, o.WorkloadKind+" "+o.WorkloadName)
	}
	return strings.Join(parts, " · ")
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

// --- A line's severity, one scale for every kind (MX-75) ---

// alertSeverity is an alert of the history's: failed and error are high, a
// warning or a pod pending medium, a pod that recovered low; one whose
// container was killed out of memory is high whatever it says.
func alertSeverity(sev, reason string) (string, string) {
	word := sev + " (" + SourceObservabilityAlert + ")"
	switch {
	case reason == "OOMKilled":
		return SeverityHigh, "OOMKilled (" + SourceObservabilityAlert + ")"
	case sev == views.SevFailed || sev == views.SevError:
		return SeverityHigh, word
	case sev == views.SevWarning || sev == views.SevPending:
		return SeverityMedium, word
	case sev == views.SevRecovered:
		return SeverityLow, word
	}
	return "", ""
}

// storeAlertSeverity is an alert of the cluster's Prometheus: its rule's
// severity label read as Observability › Alerts reads it, critical and
// error high, warning medium, info low; a word of the rule's own, or none,
// is as the console shows it (clusteralerts.Severity).
func storeAlertSeverity(label, console string) (string, string) {
	word := strings.TrimSpace(label)
	switch strings.ToLower(word) {
	case "critical", "error":
		return SeverityHigh, word + " (" + SourcePrometheusAlert + ")"
	case "warning":
		return SeverityMedium, word + " (" + SourcePrometheusAlert + ")"
	case "info":
		return SeverityLow, word + " (" + SourcePrometheusAlert + ")"
	}
	word = cmp.Or(word, "no severity")
	if console == clusteralerts.SeverityError {
		return SeverityHigh, word + " (" + SourcePrometheusAlert + ")"
	}
	return SeverityMedium, word + " (" + SourcePrometheusAlert + ")"
}

// riskSeverity is an anomaly's or a trend's: its risk level as its last
// look rated it (a person's mark included), "high risk"; one never rated
// (of an earlier release) by its severity, as an alert's.
func riskSeverity(level, sev string) (string, string) {
	switch level {
	case lestrade.RiskHigh:
		return SeverityHigh, "high risk"
	case lestrade.RiskMedium:
		return SeverityMedium, "medium risk"
	case lestrade.RiskLow:
		return SeverityLow, "low risk"
	}
	return signatureSeverity(sev)
}

// signatureSeverity is an early warning's: its signature's severity, error
// high and warning medium.
func signatureSeverity(sev string) (string, string) {
	switch sev {
	case "error":
		return SeverityHigh, sev
	case "warning":
		return SeverityMedium, sev
	}
	return "", ""
}

// prioritySeverity is a case's: P0 and P1 high, P2 medium, P3 low.
func prioritySeverity(p int) (string, string) {
	word := fmt.Sprintf("P%d", p)
	switch {
	case p <= 1:
		return SeverityHigh, word
	case p == 2:
		return SeverityMedium, word
	}
	return SeverityLow, word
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
