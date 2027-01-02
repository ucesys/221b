package learning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
)

// --- A signature suggested from a completed case (MX-29) ---
//
// The server finds what moved first, with no AI: the case's fingerprint.
// The Troubleshooter is then asked once, with no tools, whether one of
// those metrics would predict such a problem, and by what mechanism. The
// server writes the signature from its answer, checks it as a person's
// form is checked, keeps it as a draft and backtests it. It fires nothing
// until a SuperAdmin promotes it to its pilot from the Inbox.

// leastLead is how long before the problem a metric must have begun to
// move to be a warning of it.
const leastLead = 10 * time.Minute

// testsOn are the tests that see a catalogue item's movement by its metric's
// name alone, which is all a signature has of it (the series of an object,
// summed): of a counter only how fast it grows; no trend to a limit, as a
// signature knows none (the slow lane watches those); and none of what the
// name does not say, a node's fullest disk among all its filesystems, or
// open files, which the store may have under another name, the
// application's own.
func testsOn(check string) []string {
	it, ok := itemOf(check)
	switch {
	case !ok || it.AppMetric != "" || it.Key == "node.filesystem":
		return nil
	case it.Counter || strings.HasSuffix(it.Metric, "_total"):
		return []string{firetest.DetectorRateAboveHistory}
	}
	return []string{firetest.DetectorRisingFloor, firetest.DetectorNotComingBack, firetest.DetectorLevelShift, firetest.DetectorFlatTop,
		firetest.DetectorConstantBreak, firetest.DetectorSeasonalDeparture}
}

// Precursors are the shifts of a fingerprint that began long enough before
// the problem to warn of it, and that a signature can see.
func Precursors(f Fingerprint) []Shift {
	var out []Shift
	for _, s := range f.Shifts {
		if f.ProblemBegan.Sub(s.Began) >= leastLead && len(testsOn(s.Check)) > 0 {
			out = append(out, s)
		}
	}
	return out
}

// whyNotSuggested says why a completed case gives no signature, before any
// agent is asked; "" when one may be.
func whyNotSuggested(c casework.Completed, f Fingerprint) string {
	switch {
	case c.RCA == nil:
		return "it has no RCA"
	case c.RCA.Began == nil:
		return "its RCA does not say when the problem began"
	case c.RCA.Category == "":
		return "its RCA has no root-cause category"
	case !signatures.ProfileTestKind(f.Object.Kind):
		return fmt.Sprintf("it is about a %s, which no signature's test can judge", f.Object.Kind)
	}
	if cat, ok := casework.RCACategoryOf(c.RCA.Category); !ok || !cat.Precursor {
		return fmt.Sprintf("its root cause is %q, which shows nothing in the metrics beforehand", firstOf(cat.Label, c.RCA.Category))
	}
	if len(Precursors(f)) == 0 {
		return "no metric that a signature can watch left its usual level in the hours before the problem began"
	}
	return ""
}

// runCases is how many cases a run by hand looks at.
const runCases = 3

// SignatureTask is the job's built-in instructions.
const SignatureTask = `Say whether one of the metrics that moved before this problem would warn of the next one like it, and write the warning.

- Choose one metric of the list: the one whose movement is closest to the cause the RCA gives, and that moved early enough for a person to act.
- Say the mechanism: how what the metric measures leads to the outcome, on the evidence of this case and what you know of such software. If you can only say that the two happened together, suggest nothing.
- Choose the test that sees this movement in general, not these exact numbers: the next time it will be at another level and on another day.
- Suggest nothing when the metric's movement is normal work (a load that comes and goes, a cache that fills once), or when the cause is one that will not come back.`

// SignatureSystem is what the call is told after the agent's instructions.
const SignatureSystem = "This is a run of the Signature suggestions job. You have no tools: everything you may use is in the question, quoted as data."

// testsWords say each profile test, for the question.
var testsWords = []struct{ test, says string }{
	{firetest.DetectorRisingFloor, "the metric's lowest points keep rising, as memory that is never given back does"},
	{firetest.DetectorNotComingBack, "it rose and did not come back down, as it always did before"},
	{firetest.DetectorLevelShift, "it moved to another level and stayed there"},
	{firetest.DetectorRateAboveHistory, "a counter grows faster than it ever did"},
	{firetest.DetectorFlatTop, "it stays at its highest, or at its limit"},
	{firetest.DetectorConstantBreak, "a value that never changes changed"},
	{firetest.DetectorSeasonalDeparture, "it leaves what is usual for that hour of the week"},
}

// outcomesWords are the outcomes the console can check.
var outcomesWords = []struct{ outcome, says string }{
	{firetest.OutcomeOOMKilled, "a container of it is killed for memory"},
	{firetest.OutcomeRestarted, "a container of it restarts"},
	{firetest.OutcomeNotReady, "it stops being ready"},
	{firetest.OutcomeGone, "it is gone"},
	{firetest.OutcomeNodeNotReady, "its node stops being ready"},
}

// suggestion is what the agent answers.
type suggestion struct {
	Suggest   bool     `json:"suggest"`
	Why       string   `json:"why"`
	Mechanism string   `json:"mechanism"`
	Metric    string   `json:"metric"`
	Test      string   `json:"test"`
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Predicts  string   `json:"predicts"`
	Outcome   string   `json:"outcome"`
	Within    string   `json:"within"`
	Severity  string   `json:"severity"`
	Checks    []string `json:"checks"`
}

// Kind is the Signature suggestions job, for the jobs' registry.
func (s *Service) Kind() jobs.Kind {
	return jobs.Kind{ID: jobs.KindSignature, Label: "Signature suggestions", Agent: "troubleshooter", AgentName: "Troubleshooter", Order: 46,
		Does: "Suggests a signature from a completed case: the metric that would have warned of it, backtested, for a SuperAdmin to promote or dismiss",
		Task: SignatureTask,
		Reads: "Nothing of its own: one call with no tools. It is given, quoted as data, the case's title, object and RCA, and the metrics of the object that left their usual level before the problem began, " +
			"which the console measures without AI. It is asked only when the RCA says when the problem began, its category is one that shows in the metrics beforehand, and a metric moved. Run now looks at the last three such cases with no suggestion.",
		Proposes:   "At most one signature a case, kept as a draft and backtested, which fires nothing until a SuperAdmin promotes it to its pilot in AIOps › Inbox. No finding and no proposed change.",
		Default:    jobs.When{Event: jobs.EventCompleted},
		Budget:     jobs.Budget{RunUSD: 0.5, DayUSD: 2},
		Events:     []string{jobs.EventCompleted},
		NoFindings: true,
		Single:     true,
		Run:        s.runSuggest}
}

func (s *Service) runSuggest(ctx context.Context, env *jobs.RunEnv) (jobs.Outcome, error) {
	if s.o.Signatures == nil {
		return jobs.Outcome{}, errors.New("the signatures are not kept on this console")
	}
	taken, err := s.suggestedFrom(ctx)
	if err != nil {
		return jobs.Outcome{}, err
	}
	if env.Event != nil {
		n, ok := env.Event.Data.(int)
		if !ok {
			return jobs.Outcome{}, errors.New("the event is not a completed case")
		}
		line, err := s.suggest(ctx, env, n, taken)
		return jobs.Outcome{Report: line}, err
	}
	// By hand: the last cases that have a precursor and no suggestion.
	prints, err := s.o.Store.Fingerprints(ctx, "Deployment", "StatefulSet", "DaemonSet", "Node")
	if err != nil {
		return jobs.Outcome{}, err
	}
	var report []string
	for _, f := range prints {
		if len(report) == runCases {
			break
		}
		if !slices.Contains(env.Clusters, f.Cluster) || taken[fmt.Sprintf("C-%d", f.Number)] != "" {
			continue
		}
		c, ok, err := s.o.Cases.Completed(ctx, f.Number)
		if err != nil {
			return jobs.Outcome{}, err
		}
		if !ok || whyNotSuggested(c, f) != "" {
			continue
		}
		line, err := s.suggest(ctx, env, f.Number, taken)
		if err != nil {
			return jobs.Outcome{Report: strings.Join(report, "\n\n")}, err
		}
		report = append(report, line)
	}
	if len(report) == 0 {
		return jobs.Outcome{Report: "No completed case waits for a suggestion: one needs an RCA that says when the problem began, a root-cause category that shows in the metrics beforehand, and a metric that moved before it."}, nil
	}
	return jobs.Outcome{Report: strings.Join(report, "\n\n")}, nil
}

// suggestedFrom are the check names of the signatures suggested already,
// by the case they came from.
func (s *Service) suggestedFrom(ctx context.Context) (map[string]string, error) {
	list, err := s.o.Signatures.Store().List(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range list {
		if e.Signature.OriginCase != "" {
			out[e.Signature.OriginCase] = e.Signature.Check
		}
	}
	return out, nil
}

// suggest asks about one case, and says in a line what came of it.
func (s *Service) suggest(ctx context.Context, env *jobs.RunEnv, n int, taken map[string]string) (string, error) {
	c, ok, err := s.o.Cases.Completed(ctx, n)
	if err != nil {
		return "", err
	}
	key := fmt.Sprintf("C-%d", n)
	if !ok {
		return fmt.Sprintf("Case %s is no longer completed: nothing was asked.", key), nil
	}
	if by := taken[key]; by != "" {
		return fmt.Sprintf("Case %s has the signature %s already: nothing was asked.", key, by), nil
	}
	f, err := s.fingerprint(ctx, c)
	if err != nil {
		return "", fmt.Errorf("the metrics before case %s could not be read: %w", key, err)
	}
	if why := whyNotSuggested(c, f); why != "" {
		return fmt.Sprintf("No signature is suggested from case %s: %s.", key, why), nil
	}
	waiting, err := s.waitingLike(ctx, f)
	if err != nil {
		return "", err
	}
	task := suggestTask(env.Instructions(), env.ClusterName(c.Cluster), c, f, waiting)
	res, err := env.Complete(ctx, c.Cluster, SignatureSystem, task)
	if err != nil {
		return "", err
	}
	ans, form, why := readSuggestion(res.Text, c, f)
	if why != "" {
		again, err := env.Complete(ctx, c.Cluster, SignatureSystem, task+"\n\nYou answered this, which cannot be used: "+why+"\n\n"+jobs.Quote("answer", clip(res.Text, 4000))+"\n\nAnswer again in the form asked for.")
		if err != nil {
			return "", err
		}
		first := why
		if ans, form, why = readSuggestion(again.Text, c, f); why != "" {
			env.Note("the answer about case %s could not be used (%s), nor when asked again (%s)", key, first, why)
			return fmt.Sprintf("No signature is suggested from case %s: the answer could not be used (%s).", key, why), nil
		}
	}
	if !ans.Suggest {
		return fmt.Sprintf("No signature is suggested from case %s: %s", key, clip(ans.Why, 600)), nil
	}
	e, err := s.o.Signatures.Suggest(ctx, form, clip(ans.Mechanism, MaxMechanism), env.RunID, "Troubleshooter (AI)")
	var dup *signatures.CheckTakenError
	if errors.As(err, &dup) {
		return fmt.Sprintf("Case %s would give the signature %s, which there is already: nothing was added.", key, dup.Check), nil
	}
	if err != nil {
		return "", fmt.Errorf("the signature suggested from case %s cannot be kept: %w", key, err)
	}
	taken[key] = e.Signature.Check
	line := fmt.Sprintf("**%s**, suggested from case %s: %s. It waits in the Inbox for a SuperAdmin.\n\n%s", e.Signature.Check, key, e.Newest().Title, e.Signature.Suggestion)
	if _, _, err := s.o.Signatures.StartBacktest(ctx, e.Signature.ID, c.Cluster, "Troubleshooter (AI)"); err != nil {
		env.Note("the backtest of %s could not be started: %v", e.Signature.Check, err)
		line += "\n\nIts backtest could not be started: " + err.Error() + "."
	}
	return line, nil
}

// waitingLike are the signatures there are on the same kind of object, so
// that the agent does not write one twice.
func (s *Service) waitingLike(ctx context.Context, f Fingerprint) ([]string, error) {
	list, err := s.o.Signatures.Store().List(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range list {
		v := e.Newest()
		if e.Signature.State == signatures.StateRetired || !slices.ContainsFunc(Precursors(f), func(x Shift) bool { return x.Metric == v.Metric }) {
			continue
		}
		if v.AppliesNamespace != "" && v.AppliesNamespace != f.Object.Namespace || v.AppliesKind != "" && v.AppliesKind != f.Object.Kind && v.AppliesKind != "Pod" {
			continue
		}
		out = append(out, fmt.Sprintf("%s (%s): %s", v.Check, e.Signature.State, clip(v.Title, 200)))
	}
	return out, nil
}

// MaxMechanism bounds the mechanism a suggestion keeps, in characters.
const MaxMechanism = 1500

// suggestTask is the question: the instructions, the case and what moved,
// quoted as data, and the form of the answer.
func suggestTask(instructions, cluster string, c casework.Completed, f Fingerprint, there []string) string {
	var d strings.Builder
	fmt.Fprintf(&d, "Case %s on cluster %s, about %s %s", c.Key, cluster, f.Object.Kind, f.Object.Name)
	if f.Object.Namespace != "" {
		fmt.Fprintf(&d, " in namespace %s", f.Object.Namespace)
	}
	fmt.Fprintf(&d, "\nTitle: %s\nThe problem began: %s\nRoot-cause category: %s\n", clip(c.Title, 300), stamp(f.ProblemBegan), c.RCA.Category)
	for _, p := range []struct{ name, text string }{{"Cause", c.RCA.Cause}, {"Fix", c.RCA.Fix}, {"Prevention", c.RCA.Prevention}, {"More", c.RCA.Text}} {
		if t := strings.TrimSpace(p.text); t != "" {
			fmt.Fprintf(&d, "%s: %s\n", p.name, clip(t, 1500))
		}
	}
	d.WriteString("\nMetrics of the object that left their usual level before the problem began, the first to move first:\n")
	for _, s := range Precursors(f) {
		it, _ := itemOf(s.Check)
		fmt.Fprintf(&d, "- %s (%s): %s from %s, %s before the problem; from %s to %s", s.Metric, firstOf(it.Title, s.Check), s.Direction, stamp(s.Began), span(f.ProblemBegan.Sub(s.Began)), amount(s.Before, it.Unit), amount(s.After, it.Unit))
		if it.LimitText != "" {
			fmt.Fprintf(&d, "; its limit is %s", it.LimitText)
		}
		fmt.Fprintf(&d, "; tests that see it: %s", strings.Join(testsOn(s.Check), ", "))
		d.WriteString("\n")
	}
	var after []string
	for _, s := range f.Shifts {
		if f.ProblemBegan.Sub(s.Began) < leastLead {
			after = append(after, fmt.Sprintf("%s %s at %s", s.Metric, s.Direction, stamp(s.Began)))
		}
	}
	if len(after) > 0 {
		fmt.Fprintf(&d, "\nMoved only as the problem began or after it, so none of these can warn of it: %s\n", strings.Join(after, "; "))
	}
	if len(there) > 0 {
		fmt.Fprintf(&d, "\nSignatures there are already on these metrics (suggest none that says the same):\n- %s\n", strings.Join(there, "\n- "))
	}
	var b strings.Builder
	b.WriteString(instructions)
	b.WriteString("\n\n" + jobs.Quote("case", d.String()))
	b.WriteString("\n\nThe tests there are:\n")
	for _, t := range testsWords {
		fmt.Fprintf(&b, "- %s: %s\n", t.test, t.says)
	}
	b.WriteString("\nThe outcomes the console can check:\n")
	for _, o := range outcomesWords {
		fmt.Fprintf(&b, "- %s: %s\n", o.outcome, o.says)
	}
	b.WriteString("\nEnd with exactly one fenced block of JSON, and nothing after it:\n\n```json\n" +
		`{"suggest": true, "why": "why none, when suggest is false; else empty", "mechanism": "how the metric's movement leads to the outcome, in two to four sentences", "metric": "a metric of the list, as written there", "test": "one of the tests that see that metric",
 "id": "area.what-is-seen", "title": "what it sees, in at most ten words", "predicts": "what will happen, in one sentence", "outcome": "one of the outcomes", "within": "8h", "severity": "warning", "checks": ["what a person looks at first", "then"]}` +
		"\n```\n\n" + `- "id" is lower-case words, an area and a name joined by a dot, such as engine.memory-not-released.
- "within" is how soon the outcome follows once the test sees the movement, such as 30m, 8h or 2d: at least as long as the warning this case gave.
- "severity" is warning, or error when the outcome stops a service for its users.
- "checks" are two to four things to look at, each a short line, that tell the real problem from a harmless movement.`)
	return b.String()
}

// itemOf is a catalogue item by its key.
func itemOf(key string) (profiles.Item, bool) {
	for _, it := range profiles.Catalogue() {
		if it.Key == key {
			return it, true
		}
	}
	return profiles.Item{}, false
}

// readSuggestion reads the agent's answer into a signature's form, or says
// what is wrong with it. An answer that suggests none needs no form.
func readSuggestion(text string, c casework.Completed, f Fingerprint) (suggestion, string, string) {
	p := jobs.Parse(text)
	var a suggestion
	if len(p.Raw) == 0 {
		return a, "", "it has no block of JSON"
	}
	if err := json.Unmarshal(p.Raw, &a); err != nil {
		return a, "", "its JSON does not read: " + err.Error()
	}
	if !a.Suggest {
		if strings.TrimSpace(a.Why) == "" {
			return a, "", `"suggest" is false and "why" is empty`
		}
		return a, "", ""
	}
	if len(strings.Fields(a.Mechanism)) < 8 {
		return a, "", `"mechanism" does not say how the metric's movement leads to the outcome`
	}
	i := slices.IndexFunc(Precursors(f), func(s Shift) bool { return s.Metric == strings.TrimSpace(a.Metric) })
	if i < 0 {
		return a, "", fmt.Sprintf("%q is not one of the metrics that moved before the problem", clip(a.Metric, 100))
	}
	if !slices.Contains(firetest.ProfileTestDetectors, a.Test) {
		return a, "", fmt.Sprintf("%q is not one of the tests", clip(a.Test, 60))
	}
	if on := testsOn(Precursors(f)[i].Check); !slices.Contains(on, a.Test) {
		return a, "", fmt.Sprintf("the test %s cannot see %s: use one of %s", a.Test, a.Metric, strings.Join(on, ", "))
	}
	if !slices.ContainsFunc(outcomesWords, func(o struct{ outcome, says string }) bool { return o.outcome == a.Outcome }) {
		return a, "", fmt.Sprintf("%q is not one of the outcomes", clip(a.Outcome, 60))
	}
	form := formOf(a, c, f, Precursors(f)[i])
	if _, errs := signatures.Parse(form); len(errs) > 0 {
		return a, "", (&signatures.FormError{Fields: errs}).Error()
	}
	return a, form, ""
}

// formOf writes a suggestion as the signature's form a person would write
// (docs/observability.md, "What one contains"): the object it applies to,
// the lead time and where it came from are the console's, not the agent's.
func formOf(a suggestion, c casework.Completed, f Fingerprint, s Shift) string {
	lead := f.ProblemBegan.Sub(s.Began)
	within := one(a.Within)
	// An outcome looked for over less than the warning the case gave
	// would miss the case itself.
	if v, errs := signatures.Parse("within: " + within); v.Within < lead || slices.ContainsFunc(errs, func(e signatures.FieldError) bool { return e.Field == "within" }) {
		within = span(min(2*lead, 7*24*time.Hour))
	}
	applies := f.Object.Kind
	if f.Object.Namespace != "" {
		applies += " in namespace " + f.Object.Namespace
	}
	var b strings.Builder
	for _, l := range [][2]string{{"id", one(a.ID)}, {"title", one(a.Title)}, {"applies_to", applies}, {"detector", a.Test}, {"metric", s.Metric}, {"fires", signatures.FiresAtOnce},
		{"during_change", signatures.DuringRecord}, {"predicts", one(a.Predicts)}, {"outcome", a.Outcome}, {"within", within}, {"lead_time", span(lead)}, {"severity", firstOf(one(a.Severity), "warning")}} {
		fmt.Fprintf(&b, "%s: %s\n", l[0], l[1])
	}
	b.WriteString("notify: none\n")
	if len(a.Checks) > 0 {
		b.WriteString("checks:\n")
		for _, x := range a.Checks[:min(len(a.Checks), 6)] {
			if x = one(x); x != "" {
				fmt.Fprintf(&b, "  - %s\n", x)
			}
		}
	}
	fmt.Fprintf(&b, "source: mined from %s\n", c.Key)
	return b.String()
}

// one is a value on one line of the form: no line break, and no " #",
// which would begin a comment.
func one(s string) string {
	return clip(strings.ReplaceAll(strings.Join(strings.Fields(s), " "), " #", " no. "), 300)
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

// span writes a time as the form takes it, to the figure that says it:
// 45m, 7h, 3d.
func span(d time.Duration) string {
	switch {
	case d < 90*time.Minute:
		return fmt.Sprintf("%dm", max(1, int(d.Round(time.Minute)/time.Minute)))
	case d < 72*time.Hour:
		return fmt.Sprintf("%dh", int((d+30*time.Minute)/time.Hour))
	}
	return fmt.Sprintf("%dd", int((d+12*time.Hour)/(24*time.Hour)))
}

// amount says a value in its unit.
func amount(v float64, unit string) string {
	switch unit {
	case "bytes":
		return bytesText(v)
	case "ratio":
		return fmt.Sprintf("%.0f%%", 100*v)
	case "vcpu":
		return fmt.Sprintf("%.2f vCPU", v)
	}
	return fmt.Sprintf("%.4g", v)
}

func bytesText(v float64) string {
	for _, u := range []struct {
		of   float64
		name string
	}{{1 << 40, "TiB"}, {1 << 30, "GiB"}, {1 << 20, "MiB"}, {1 << 10, "KiB"}} {
		if v >= u.of || -v >= u.of {
			return fmt.Sprintf("%.1f %s", v/u.of, u.name)
		}
	}
	return fmt.Sprintf("%.0f B", v)
}
