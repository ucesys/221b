package lestrade

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- What Wiggins is given (after M3) ---
//
// Gathered without AI and quoted as data, as every job's task frames what
// it reads: the anomaly's sentence and finding, with the rules it is judged
// by (MX-67): the signs of harm on its object read as the packet is made,
// its leak's stage, what the workload's other metric did meanwhile and how
// many of its replicas show it, and when a person or the app concluded it
// Expected for this workload, why (MX-68, MX-69); its chart thinned to about
// 60 points, the changes in its window, the events and the cluster's
// alerts on its object and its node, the early warnings raised there
// (MX-45), other anomalies on the same workload or node, the matching known
// issues and accepted exceptions, and the past outcomes of the same check
// on the same object and workload. A light model on a 24 GB card may have
// an 8 to 16 thousand token window, so the packet keeps to a token budget:
// past it, its oldest dated lines go first, whichever list they are in but
// the early warnings', the last few changes and the past outcomes that give
// a person's reason; then the oldest of those outcomes (MX-46); then the
// changes, the oldest of which is often the cause; then the oldest early
// warnings, which are few and each say what usually follows; then half the
// chart's points, then the texts are clipped. A list says how many of its
// lines were left out: one cut to nothing is not one with nothing in it.

// The packet's budget and bounds.
const (
	// PacketTokens is the packet's budget, in tokens estimated at four
	// bytes a token: about 6,000, which leaves room for the instructions
	// and the answer on an 8 thousand token window.
	PacketTokens = 6000
	// chartPoints is how many points the chart is thinned to.
	chartPoints = 60
	// packetLines bounds each dated list before the budget is applied.
	packetLines = 20
	// packetWarnings bounds the early warnings, the newest kept.
	packetWarnings = 8
	// packetMatches bounds the known issues and the exceptions.
	packetMatches = 5
	// keepChanges is how many changes stay while other lines can go.
	keepChanges = 5
)

// estimateTokens is a text's tokens, estimated: four bytes a token.
func estimateTokens(s string) int { return (len(s) + 3) / 4 }

// packetLine is a dated line of one of the packet's lists.
type packetLine struct {
	at   time.Time
	text string
	// reason says the line gives a person's reason to dismiss: it is cut
	// only once every line without one is gone.
	reason bool
}

// triagePacket is what the question quotes, and how many of its oldest
// lines the budget left out.
type triagePacket struct {
	text string
	cut  int
	// lines counts the dated lines kept, by section, for the tests.
	lines map[string]int
}

// packetParts are the packet's sections before the budget.
type packetParts struct {
	anomaly string
	chart   chartPart
	dated   map[string][]packetLine
	matches map[string][]string
	// left counts the lines each list lost, which the packet says: a list
	// cut to nothing is not a list with nothing in it.
	left map[string]int
}

// chartPart is the chart: its head, and its points.
type chartPart struct {
	head   string
	points []metrics.Point
	unread string
	// say writes a value in the unit the anomaly's sentence uses.
	say func(float64) string
}

// datedSections are the dated lists, in the order the packet says them.
var datedSections = []string{"changes", "events", "alerts", warningsSection, "other-anomalies", "past-outcomes"}

// warningsSection is the list of the early warnings beside the anomaly,
// cut only once every other dated line is gone.
const warningsSection = "early-warnings"

// packet gathers what Wiggins is given about an anomaly, within the budget.
func (w *Watch) packet(ctx context.Context, a *Anomaly) triagePacket {
	now := w.o.Now().UTC()
	onset := a.Finding.Onset
	if onset.IsZero() {
		onset = a.Began
	}
	from, to := casework.EvidenceWindow(casework.EvidenceAnomaly, onset, now)
	harm := w.readHarm(ctx, a.Cluster, now).of(a.Object)
	parts := packetParts{anomaly: w.anomalyPart(ctx, a, harm), dated: map[string][]packetLine{}, matches: map[string][]string{}}
	parts.chart = w.chartPart(ctx, a, from, to)
	parts.chart.say = saying(a)
	parts.dated["changes"] = w.changeLines(ctx, a, from, to)
	parts.dated["events"] = w.eventLines(a, from, to)
	parts.dated["alerts"] = w.alertLines(ctx, a, from, to)
	parts.dated[warningsSection] = w.warningLines(ctx, a, now)
	parts.dated["other-anomalies"] = w.otherAnomalyLines(ctx, a, from, to)
	parts.dated["past-outcomes"] = w.pastLines(ctx, a)
	parts.matches["known-issues"] = w.knownIssueLines(ctx, a)
	parts.matches["exceptions"] = w.exceptionLines(ctx, a, now)
	return fitPacket(parts, PacketTokens)
}

// fitPacket renders the parts within a budget of tokens: past it, the
// oldest dated line goes first, one at a time, in the order oldestLine
// gives the lists; then the chart's points are halved, down to 12; then
// each text is clipped. Each list says how many lines it lost.
func fitPacket(p packetParts, budget int) triagePacket {
	p.left = map[string]int{}
	for _, s := range datedSections {
		list := p.dated[s]
		slices.SortFunc(list, func(a, b packetLine) int { return b.at.Compare(a.at) })
		most := packetLines
		if s == warningsSection {
			most = packetWarnings
		}
		if len(list) > most {
			p.left[s] += len(list) - most
			list = list[:most]
		}
		p.dated[s] = list
	}
	cut := 0
	for {
		text := renderPacket(p)
		if estimateTokens(text) <= budget {
			return triagePacket{text: text, cut: cut, lines: linesOf(p)}
		}
		oldest, i := oldestLine(p.dated)
		switch {
		case oldest != "":
			p.dated[oldest] = slices.Delete(slices.Clone(p.dated[oldest]), i, i+1)
			p.left[oldest]++
			cut++
		case len(p.chart.points) > 12:
			p.chart.points = thin(p.chart.points, len(p.chart.points)/2)
		default:
			// The texts themselves: what is left is clipped to the budget.
			text = clipText(text, budget*4)
			return triagePacket{text: text, cut: cut, lines: linesOf(p)}
		}
	}
}

// oldestLine is the dated line to cut next: its list and its place there;
// "" when none is left. It is the oldest one, whichever list it is in; one
// that gives a person's reason when no other is left, then the last few
// changes, and the early warnings last.
func oldestLine(dated map[string][]packetLine) (string, int) {
	rank := func(section string, l packetLine) int {
		switch {
		case section == warningsSection:
			return 3
		case section == "changes" && len(dated[section]) <= keepChanges:
			// The change before the trouble is older than what it did.
			return 2
		case l.reason:
			return 1
		}
		return 0
	}
	in, at := "", 0
	var next packetLine
	for _, s := range datedSections {
		for i, l := range dated[s] {
			if in == "" || rank(s, l) < rank(in, next) || rank(s, l) == rank(in, next) && l.at.Before(next.at) {
				in, at, next = s, i, l
			}
		}
	}
	return in, at
}

func linesOf(p packetParts) map[string]int {
	out := map[string]int{"chart": len(p.chart.points)}
	for _, s := range datedSections {
		out[s] = len(p.dated[s])
	}
	return out
}

// renderPacket is the packet in words, each section quoted.
func renderPacket(p packetParts) string {
	var parts []string
	parts = append(parts, jobs.Quote("anomaly", p.anomaly))
	var c strings.Builder
	c.WriteString(p.chart.head)
	if p.chart.unread != "" {
		c.WriteString("\n" + p.chart.unread)
	}
	for _, pt := range p.chart.points {
		say := p.chart.say
		if say == nil {
			say = packetNumber
		}
		fmt.Fprintf(&c, "\n%s %s", pt.T.UTC().Format("01-02 15:04"), say(pt.V))
	}
	parts = append(parts, jobs.Quote("chart", c.String()))
	empty := map[string]string{
		"changes": "None found: no rollout, Helm revision or planned change on it, its workload or its node in the window.",
		"events":  "None in the cluster's cache on it, its pods or its node in the window.",
		"alerts":  "None on it, its pods or its node in the window.", warningsSection: "None raised on it, its workload or its node around it.",
		"other-anomalies": "None on the same object, workload or node in the window.",
		"past-outcomes":   "None: this check was not triaged, nor dismissed by a person, before on this object or its workload.",
		"known-issues":    "None that names it, its workload or its metric.", "exceptions": "None for this check or this object.",
	}
	for _, s := range []string{"changes", "events", "alerts", warningsSection, "other-anomalies"} {
		parts = append(parts, jobs.Quote(s, linesText(p.dated[s], empty[s], p.left[s])))
	}
	for _, s := range []string{"known-issues", "exceptions"} {
		text := empty[s]
		if len(p.matches[s]) > 0 {
			text = strings.Join(p.matches[s], "\n")
		}
		parts = append(parts, jobs.Quote(s, text))
	}
	parts = append(parts, jobs.Quote("past-outcomes", linesText(p.dated["past-outcomes"], empty["past-outcomes"], p.left["past-outcomes"])))
	return strings.Join(parts, "\n\n")
}

func linesText(list []packetLine, empty string, left int) string {
	if len(list) == 0 && left == 0 {
		return empty
	}
	var out []string
	for _, l := range list {
		out = append(out, l.text)
	}
	if left > 0 {
		out = append(out, fmt.Sprintf("(%d older left out for length)", left))
	}
	return strings.Join(out, "\n")
}

// saying writes an anomaly's values as its sentence does: 3.17 GiB, not
// 3.4e+09, which a light model has to convert before it can compare.
func saying(a *Anomaly) func(float64) string {
	declared, metric := unitOfCheck(a.Check), a.Finding.Metric
	return func(v float64) string {
		if math.IsNaN(v) || math.IsInf(v, 0) || stats.UnitName(declared, metric) == "" {
			return packetNumber(v)
		}
		return stats.Value(v, declared, metric)
	}
}

// packetNumber is a value of no known unit as the packet says it: four
// significant figures.
func packetNumber(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "none"
	}
	return strconv.FormatFloat(v, 'g', 4, 64)
}

// when is a moment as the packet says it, in UTC.
func when(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

// objectWords names an object with its workload and node.
func objectWords(o firetest.Object) string {
	s := o.Kind + " " + o.Name
	if o.Namespace != "" && o.Kind != "Node" {
		s = o.Kind + " " + o.Namespace + "/" + o.Name
	}
	if o.WorkloadName != "" && !(o.WorkloadKind == o.Kind && o.WorkloadName == o.Name) {
		s += "; workload " + o.WorkloadKind + " " + o.WorkloadName
	}
	if o.Node != "" && o.Kind != "Node" {
		s += "; node " + o.Node
	}
	return s
}

// anomalyPart is the anomaly and its finding, with the harm on its object
// (MX-67).
func (w *Watch) anomalyPart(ctx context.Context, a *Anomaly, harm Harm) string {
	f, say := a.Finding, saying(a)
	var b strings.Builder
	if w.hidesFigures(ctx, a.Check) {
		fmt.Fprintf(&b, "check: %s\nobject: %s\nfound by: %s (%s)\n", a.Check, objectWords(a.Object), f.Kind, FindingWords(f.Kind))
		fmt.Fprintf(&b, "began: %s; confirmed: %s\n", when(firstTime(f.Onset, a.Began)), confirmedWords(a))
		if a.Risk.Level != "" {
			fmt.Fprintf(&b, "risk, rated with no AI: %s\n", a.Risk.Level)
		}
		fmt.Fprintf(&b, "signs of harm on it now: %s\n", harm.Words())
		if f.Peers != nil && f.Peers.Of > 0 {
			fmt.Fprintf(&b, "replicas showing it: %d of %d\n", f.Peers.Showing, f.Peers.Of)
		}
		fmt.Fprintf(&b, "its figures: %s\n", figuresHidden)
		return b.String()
	}
	fmt.Fprintf(&b, "check: %s\nobject: %s\nsentence: %s\n", a.Check, objectWords(a.Object), clipText(a.Sentence, 500))
	fmt.Fprintf(&b, "found by: %s (%s)\n", f.Kind, FindingWords(f.Kind))
	fmt.Fprintf(&b, "began: %s; confirmed: %s\n", when(firstTime(f.Onset, a.Began)), confirmedWords(a))
	if f.Metric != "" {
		fmt.Fprintf(&b, "metric: %s\n", f.Metric)
	}
	if a.Risk.Level != "" {
		fmt.Fprintf(&b, "risk, rated with no AI: %s. %s\n", a.Risk.Level, a.Risk.Reason)
	}
	// Concluded Expected for this workload, by a person's mark or by the
	// app (MX-68, MX-69): said apart, with who concluded it.
	if why, ok := a.Risk.ExpectedWhy(); ok {
		who := "the app, with no AI"
		if a.Dismissed.expected() {
			who = "a person"
		}
		fmt.Fprintf(&b, "concluded %s by %s: %s\n", ExpectedWords, who, why)
	}
	fmt.Fprintf(&b, "signs of harm on it now: %s\n", harm.Words())
	if f.Leak != nil {
		fmt.Fprintf(&b, "leak: %s\n", leakWords(*f.Leak, say))
	}
	if f.Together != nil {
		fmt.Fprintf(&b, "its other metric: %s\n", togetherWords(*f.Together))
	}
	if f.Peers != nil && f.Peers.Of > 0 {
		fmt.Fprintf(&b, "replicas showing it: %d of %d\n", f.Peers.Showing, f.Peers.Of)
	}
	fmt.Fprintf(&b, "value now: %s; usual level: %s\n", say(f.Value), say(f.Baseline))
	switch p := w.profileOf(ctx, a); {
	case p == nil:
	case p.Counter && p.Constant == nil:
		// A counter's percentiles are of its running total: its usual range
		// is what it rises by in an hour.
		fmt.Fprintf(&b, "usual range: a counter, up by at most %s in any hour of its profile's history\n", say(p.MaxHourlyIncrease))
	default:
		fmt.Fprintf(&b, "usual range: %s to %s (its profile's 1st to 99th percentile; median %s)\n", say(p.Low), say(p.High), say(p.Median))
	}
	if f.Profile != "" {
		fmt.Fprintf(&b, "profile: %s\n", f.Profile)
	}
	if f.Limit != nil {
		fmt.Fprintf(&b, "limit: %s (%s)\n", say(f.Limit.Value), firstNonEmpty(f.Limit.Text, "its limit"))
	}
	if f.Peers != nil && f.Peers.Words != "" {
		fmt.Fprintf(&b, "peers: %s\n", f.Peers.Words)
	}
	if f.CoincidesWith != "" {
		fmt.Fprintf(&b, "coincides with: %s\n", f.CoincidesWith)
	}
	if f.Detail != "" {
		fmt.Fprintf(&b, "detail: %s\n", clipText(f.Detail, 500))
	}
	if f.Basis != "" {
		fmt.Fprintf(&b, "basis: %s\n", clipText(f.Basis, 500))
	}
	return b.String()
}

// figuresHidden is what is said in place of the figures of an anomaly on a
// metric that may be the application's own.
const figuresHidden = "left out: they may be read from the application's own metrics, which this console hides from AI. Judge by the rest, and leave it to a person when that is not enough."

// hidesFigures says whether a check's figures are kept from AI: the option
// is on, and the check reads an application's own metric where the
// cluster's store has no other (open files, from process_open_fds). A
// signature's metric is one a person chose, and is not hidden.
func (w *Watch) hidesFigures(ctx context.Context, check string) bool {
	it, ok := profiles.ItemOf(check)
	return ok && it.AppMetric != "" && w.o.HideAppMetrics != nil && w.o.HideAppMetrics(ctx)
}

// messageOf is an anomaly as an agent that diagnoses it is told: its
// sentence and its basis, without them where its figures are hidden.
func (w *Watch) messageOf(ctx context.Context, a *Anomaly) string {
	if w.hidesFigures(ctx, a.Check) {
		return fmt.Sprintf("%s on %s: %s. Its figures are %s", a.Check, objectWords(a.Object), FindingWords(a.Finding.Kind), figuresHidden)
	}
	return strings.TrimSpace(a.Sentence + " " + a.Finding.Basis)
}

// unitOfCheck is the unit the catalogue gives a check's values; "" for a
// check that is no item of it.
func unitOfCheck(check string) string {
	for _, it := range profiles.Catalogue() {
		if it.Key == check {
			return it.Unit
		}
	}
	return ""
}

func firstTime(list ...time.Time) time.Time {
	for _, t := range list {
		if !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

// confirmedWords says what confirmed an anomaly.
func confirmedWords(a *Anomaly) string {
	words := map[string]string{ConfirmedLasted: "it lasted, found at three steady looks in a row", ConfirmedSecondMetric: "another metric's anomaly on it, its workload or its node",
		ConfirmedEarlyWarning: "an early warning there", ConfirmedAlert: "an open alert there", ConfirmedEvent: "a Warning event there", ConfirmedVerdict: "a credible verdict on its metric"}
	s := firstNonEmpty(words[a.ConfirmedBy], a.ConfirmedBy, "yes")
	if a.ConfirmedAt != nil {
		s = when(*a.ConfirmedAt) + ", by " + s
	}
	return s
}

// FindingWords are a finding's kind in words.
func FindingWords(kind string) string {
	switch kind {
	case stats.FindingConstantBreak:
		return "a change from a constant"
	case stats.FindingRateAboveHistory:
		return "a rate above its history"
	case stats.FindingSeasonalDeparture:
		return "away from the same hour on earlier days"
	case stats.FindingLevelShift:
		return "a level shift"
	case stats.FindingRisingFloor:
		return "a rising floor"
	case stats.FindingNotComingBack:
		return "not coming back to its usual level"
	case stats.FindingFlatTop:
		return "a flat top"
	case stats.FindingTrendToLimit:
		return "on course to its limit"
	case stats.FindingLeak:
		return "a leak"
	}
	return kind
}

// leakWords say what the leak test found (MX-63): its stage, how long it
// climbed, on how many pods, whether their vCPU followed it, its restarts
// and its ceiling.
func leakWords(l stats.Leak, say func(float64) string) string {
	s := fmt.Sprintf("stage %s; its floor climbed for %s", firstNonEmpty(l.Stage, "none"), stats.Lasted(l.ClimbFor))
	if l.PodsOf > 0 {
		s += fmt.Sprintf(", on %d of %d pods", l.Pods, l.PodsOf)
	}
	if l.FollowsVCPU {
		s += "; its pods' vCPU followed it"
	} else {
		s += "; its pods' vCPU did not follow it"
	}
	if l.Restarts > 0 {
		s += fmt.Sprintf("; its pods restarted or were killed %s while it climbed", plural(l.Restarts, "once", fmt.Sprintf("%d times", l.Restarts)))
	}
	if l.Ceiling != 0 {
		s += "; it stays at " + say(l.Ceiling)
	}
	return s
}

// togetherWords say what the workload's other metric did over the finding
// (MX-61).
func togetherWords(t stats.Together) string {
	way := "rose"
	if t.Change < 0 {
		way = "fell"
	}
	s := fmt.Sprintf("%s %s by %.0f%% over the same span", firstNonEmpty(t.Other, "the other metric"), way, 100*math.Abs(t.Change))
	if t.Same {
		return s + ": the two moved together"
	}
	return s + ": the two did not move together"
}

// profileOf is the profile an anomaly left; nil when it is gone or none
// is kept.
func (w *Watch) profileOf(ctx context.Context, a *Anomaly) *stats.Profile {
	if w.o.Profiles == nil || a.ProfileID == "" {
		return nil
	}
	objs := []firetest.Object{a.Object}
	if wl := workloadOf(a.Object); wl != nil {
		objs = append(objs, *wl)
	}
	for _, o := range objs {
		list, err := w.o.Profiles.Of(ctx, a.Cluster, o)
		if err != nil {
			continue
		}
		for i := range list {
			if list[i].ID == a.ProfileID {
				return &list[i]
			}
		}
	}
	return nil
}

// chartPart is the anomaly's series from before its onset to now, as the
// finding writes it, thinned; its first series, or the one of its pod.
func (w *Watch) chartPart(ctx context.Context, a *Anomaly, from, to time.Time) chartPart {
	f := a.Finding
	if w.hidesFigures(ctx, a.Check) {
		return chartPart{head: "the series:", unread: "Not given: " + figuresHidden}
	}
	head := fmt.Sprintf("the series, as written: %s\nfrom %s to %s; time (UTC) and value:", firstNonEmpty(f.Query, "none"), when(from), when(to))
	if f.Query == "" {
		return chartPart{head: head, unread: "Not read: the finding names no series."}
	}
	q, scrape, err := w.querier(ctx, a.Cluster)
	if err != nil {
		return chartPart{head: head, unread: "Not read: the cluster's metrics cannot be asked (" + err.Error() + ")."}
	}
	step := casework.EvidenceStep(from, to, scrape)
	res, err := q.QueryRange(ctx, f.Query, metrics.Range{Start: from, End: to, Step: step})
	if err != nil {
		return chartPart{head: head, unread: "Not read: " + err.Error() + "."}
	}
	if len(res.Series) == 0 {
		return chartPart{head: head, unread: "No points in the window."}
	}
	s := res.Series[0]
	for _, x := range res.Series {
		if x.Labels["pod"] == a.Object.Name && a.Object.Kind == "Pod" {
			s = x
		}
	}
	if len(res.Series) > 1 {
		head += fmt.Sprintf(" (the series of %s; %d series in all)", firstNonEmpty(s.Labels["pod"], s.Labels["instance"], "the first"), len(res.Series))
	}
	return chartPart{head: head, points: thin(s.Points, chartPoints)}
}

// thin keeps at most n points, evenly spread, the first and the last
// among them.
func thin(list []metrics.Point, n int) []metrics.Point {
	if n <= 0 || len(list) <= n {
		return slices.Clone(list)
	}
	if n == 1 {
		return []metrics.Point{list[len(list)-1]}
	}
	out := make([]metrics.Point, 0, n)
	for i := range n {
		out = append(out, list[i*(len(list)-1)/(n-1)])
	}
	return out
}

// changeLines are the changes on the object, its workload or its node in
// the window: rollouts, Helm revisions and planned changes, as
// find_changes reads them.
func (w *Watch) changeLines(ctx context.Context, a *Anomaly, from, to time.Time) []packetLine {
	if w.o.Changes == nil {
		return nil
	}
	q, _, err := w.querier(ctx, a.Cluster)
	if err != nil {
		return nil
	}
	spans, err := w.o.Changes(ctx, q, a.Cluster, from, to)
	if err != nil {
		return nil
	}
	var out []packetLine
	for _, s := range spans {
		if !related(a.Object, s.Object) {
			continue
		}
		text := fmt.Sprintf("%s %s on %s", when(s.Span.From), firstNonEmpty(s.Span.Reason, "change"), objectWords(s.Object))
		if s.Span.Ref != "" {
			text += ": " + clipText(s.Span.Ref, 160)
		}
		out = append(out, packetLine{at: s.Span.From, text: text})
	}
	return out
}

// eventLines are the cluster's cached events on the object, its pods or
// its node in the window.
func (w *Watch) eventLines(a *Anomaly, from, to time.Time) []packetLine {
	if w.o.Cache == nil {
		return nil
	}
	src := w.o.Cache(a.Cluster)
	if src == nil {
		return nil
	}
	ns := a.Object.Namespace
	if a.Object.Kind == "Node" {
		ns = ""
	}
	var out []packetLine
	for _, obj := range src.Objects("events", ns) {
		ev, ok := obj.(*corev1.Event)
		if !ok {
			continue
		}
		at := ev.LastTimestamp.Time
		if !ev.EventTime.IsZero() && ev.EventTime.After(at) {
			at = ev.EventTime.Time
		}
		if at.IsZero() || at.Before(from) || at.After(to.Add(time.Minute)) {
			continue
		}
		io := ev.InvolvedObject
		on := firetest.Object{Kind: io.Kind, Namespace: io.Namespace, Name: io.Name}
		if on.Kind == "Node" {
			on.Node = on.Name
		}
		if !related(a.Object, on) {
			continue
		}
		text := fmt.Sprintf("%s %s %s on %s: %s", when(at), ev.Type, ev.Reason, objectWords(on), clipText(strings.TrimSpace(ev.Message), 200))
		if ev.Count > 1 {
			text += fmt.Sprintf(" (%d times)", ev.Count)
		}
		out = append(out, packetLine{at: at, text: text})
	}
	return out
}

// alertLines are the cluster's alerts on the object, its pods or its node
// in the window.
func (w *Watch) alertLines(ctx context.Context, a *Anomaly, from, to time.Time) []packetLine {
	if w.o.History == nil {
		return nil
	}
	list, err := w.o.History.Between(ctx, a.Cluster, from, to)
	if err != nil {
		return nil
	}
	var out []packetLine
	for _, al := range list {
		// An early warning is said in its own list, never twice.
		if al.Kind == signatures.AlertKind {
			continue
		}
		obj := firetest.Object{Kind: al.ObjectKind, Namespace: al.Namespace, Name: al.Name}
		if obj.Kind == "Node" {
			obj.Node = obj.Name
		}
		if !related(a.Object, obj) {
			continue
		}
		end := "still active"
		if al.Ended != nil {
			end = "ended " + when(*al.Ended)
		}
		text := fmt.Sprintf("%s %s alert on %s, %s, %s: %s", when(al.Began), al.Kind, objectWords(obj), al.Severity, end, clipText(strings.TrimSpace(al.Reason+" "+al.Message), 200))
		out = append(out, packetLine{at: al.Began, text: text})
	}
	return out
}

// warningLines are the early warnings raised on the object, its workload
// or its node around the anomaly (Beside), as the anomaly's drawer lists
// them: what each said, what its signature predicts, and where it stands.
func (w *Watch) warningLines(ctx context.Context, a *Anomaly, now time.Time) []packetLine {
	if w.o.Store == nil {
		return nil
	}
	list, err := w.o.Store.Warnings(ctx, Beside(*a, now))
	if err != nil {
		return nil
	}
	var out []packetLine
	for _, wn := range list {
		h := wn.Head()
		on := wn.On(a.Object)
		text := fmt.Sprintf("%s %s early warning %s on %s", when(h.Began), h.Severity, h.Check, objectWords(on[0].Object))
		if len(wn.Firings) > 1 {
			text += fmt.Sprintf(" (%d objects in all)", len(wn.Firings))
		}
		text += ", " + warningStateWords(wn, now) + ": " + clipText(strings.Join(strings.Fields(firstNonEmpty(h.Sentence, wn.Version.Title)), " "), 160)
		if p := wn.Version.Predicts; p != "" {
			text += "; predicts " + clipText(p, 120)
		}
		out = append(out, packetLine{at: h.Began, text: text})
	}
	return out
}

// warningStateWords say where an early warning stands.
func warningStateWords(wn Warning, now time.Time) string {
	end := wn.Ended(now)
	if end == nil {
		return "waiting for its outcome"
	}
	switch wn.State(now) {
	case StateOutcome:
		return "its outcome seen " + when(*end)
	case StateAcknowledged:
		return "acknowledged " + when(*end)
	}
	return "ended " + when(*end) + " with no outcome"
}

// otherAnomalyLines are the other anomalies and trends on the same
// object, workload or node in the window.
func (w *Watch) otherAnomalyLines(ctx context.Context, a *Anomaly, from, to time.Time) []packetLine {
	if w.o.Anomalies == nil {
		return nil
	}
	list, err := w.o.Anomalies.Between(ctx, a.Cluster, []firetest.Object{a.Object}, from, to)
	if err != nil {
		return nil
	}
	var out []packetLine
	for _, b := range list {
		if b.ID == a.ID {
			continue
		}
		state := "unconfirmed"
		if b.Confirmed {
			state = "confirmed"
		}
		if b.Ended != nil {
			state += ", ended " + when(*b.Ended)
		}
		sentence := clipText(b.Sentence, 200)
		if w.hidesFigures(ctx, b.Check) {
			sentence = "its figures are hidden from AI"
		}
		text := fmt.Sprintf("%s %s %s on %s (%s): %s", when(b.Began), b.Kind, b.Check, objectWords(b.Object), state, sentence)
		out = append(out, packetLine{at: b.Began, text: text})
	}
	return out
}

// pastReason bounds a person's reason to dismiss in a line, in bytes.
const pastReason = 200

// dismissedWords say a person's dismissal with its reason: "dismissed it:
// “Expected for this workload.”", one kept in the words of before MX-68 in
// today's.
func dismissedWords(d *Dismissal) string {
	return "dismissed it: “" + clipText(strings.Join(strings.Fields(d.ReasonWords()), " "), pastReason) + "”"
}

// pastLines are the past outcomes of the same check on the same object
// and workload, the newest pastTriages in all: Wiggins' verdict and what a
// person did, with their reason when they dismissed it; and the anomalies a
// person dismissed that Wiggins was not asked about, or did not answer on
// (MX-46).
func (w *Watch) pastLines(ctx context.Context, a *Anomaly) []packetLine {
	store := w.triages()
	if store == nil {
		return nil
	}
	list, err := store.PastTriages(ctx, a.Cluster, a.Check, a.Object, a.ID, pastTriages)
	if err != nil {
		return nil
	}
	var out []packetLine
	hidden := w.hidesFigures(ctx, a.Check)
	for _, p := range list {
		why := clipText(p.Reason, 200)
		if hidden {
			why = "its reason may give figures, which are hidden from AI."
		}
		text := fmt.Sprintf("%s on %s: Wiggins said %s (%s confidence, %s): %s", when(p.Began), objectWords(p.Object), p.Verdict, p.Confidence, p.Mode, why)
		did := []string{}
		reason := p.Dismissed != nil && p.Dismissed.ByKind == DismissedByPerson && p.Dismissed.Reason != ""
		said := false
		for _, o := range p.Outcomes {
			s := outcomeWords(o.Kind)
			if o.Kind == OutcomeDismissed && reason {
				s, said = dismissedWords(p.Dismissed), true
			}
			if o.Overruled {
				s += ", overruling it"
			}
			did = append(did, s)
		}
		if reason && !said {
			did = append(did, dismissedWords(p.Dismissed))
		}
		if len(did) == 0 {
			did = append(did, "nothing")
		}
		text += " A person did: " + strings.Join(did, "; ") + "."
		out = append(out, packetLine{at: p.Created, text: text, reason: reason})
	}
	alone, err := store.PastDismissals(ctx, a.Cluster, a.Check, a.Object, a.ID, pastTriages)
	if err != nil {
		w.o.Logger.Debug("the dismissals of before cannot be read: the packet goes without", "anomaly", a.ID, "err", err)
	}
	for _, d := range alone {
		out = append(out, packetLine{at: d.At, reason: true,
			text: fmt.Sprintf("%s on %s: Wiggins gave no verdict. A person did: %s.", when(d.Began), objectWords(d.Object), dismissedWords(&d.Dismissal))})
	}
	slices.SortStableFunc(out, func(a, b packetLine) int { return b.at.Compare(a.at) })
	if len(out) > pastTriages {
		out = out[:pastTriages]
	}
	return out
}

// outcomeWords are a person's outcome in words.
func outcomeWords(kind string) string {
	switch kind {
	case OutcomeDismissed:
		return "dismissed it"
	case OutcomeCaseOpened:
		return "opened a case"
	case OutcomeRestored:
		return "restored it"
	case OutcomeClosedNotAProblem:
		return "closed its case as not a problem"
	}
	return kind
}

// knownIssueLines are the open known issues that name the object, its
// workload, its metric or its check.
func (w *Watch) knownIssueLines(ctx context.Context, a *Anomaly) []string {
	if w.o.KnownIssues == nil {
		return nil
	}
	list, err := w.o.KnownIssues(ctx)
	if err != nil {
		return nil
	}
	words := []string{a.Object.Name, a.Finding.Metric, a.Check}
	if wl := workloadOf(a.Object); wl != nil {
		words = append(words, wl.Name)
	}
	var out []string
	for _, k := range list {
		if k.Draft || k.Resolved != nil {
			continue
		}
		text := strings.ToLower(strings.Join(append(append([]string{k.Title, k.Workaround}, k.Symptoms...), k.Services...), " "))
		match := false
		for _, word := range words {
			if len(word) >= 3 && strings.Contains(text, strings.ToLower(word)) {
				match = true
			}
		}
		if !match {
			continue
		}
		line := fmt.Sprintf("%s: %s", k.ID, clipText(k.Title, 160))
		if len(k.Symptoms) > 0 {
			line += "; symptoms: " + clipText(strings.Join(k.Symptoms, "; "), 200)
		}
		if k.Workaround != "" {
			line += "; workaround: " + clipText(k.Workaround, 160)
		}
		out = append(out, line)
		if len(out) == packetMatches {
			break
		}
	}
	return out
}

// exceptionLines are the accepted exceptions of the cluster for the check,
// or for the object, its workload or its node.
func (w *Watch) exceptionLines(ctx context.Context, a *Anomaly, now time.Time) []string {
	if w.o.Exceptions == nil {
		return nil
	}
	list, err := w.o.Exceptions(ctx)
	if err != nil {
		return nil
	}
	names := objectNames(a.Object)
	var out []string
	for _, e := range list {
		if !e.Active(now) || e.Cluster != "" && e.Cluster != a.Cluster {
			continue
		}
		onObject := false
		res := e.Resource
		if o, err := jobs.NormalizeObject(res); err == nil {
			res = o.String()
		}
		for _, n := range names {
			if res != "" && strings.EqualFold(res, n) {
				onObject = true
			}
		}
		if !onObject && !strings.EqualFold(e.Check, a.Check) {
			continue
		}
		out = append(out, fmt.Sprintf("%s: %s on %s: %s", e.ID, e.Check, firstNonEmpty(e.Resource, "any object"), clipText(e.Reason, 200)))
		if len(out) == packetMatches {
			break
		}
	}
	return out
}
