package lestrade

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/schedule"
)

// Kind is Lestrade as a job (MX-21; docs/observability.md, "Lestrade, the
// watch"): a watcher, not a scheduled job, shown in AIOps › Jobs with no
// agent, on as built in, turned off and given its clusters and its lanes
// there, and saying "no AI" beside its name. Its runs are the day's
// record, one a day: what it evaluated, what fired, and what it could not
// evaluate and why. Its lanes are the fast, steady, slow and nightly ones
// (decision 15 of the M3 contract); a job that ticks none runs every lane.
func (w *Watch) Kind() jobs.Kind {
	return jobs.Kind{ID: KindID, Label: "Lestrade", Order: 35, On: true, NoFindings: true, Badge: "no AI", Lanes: slices.Clone(Lanes),
		Does: "The watch, on four lanes: fast, every 30 seconds, the signatures that fire at once and the watched namespaces' constant series; " +
			"steady, every 5 minutes, the signatures that fire after a time and the profile tests, whose findings are anomalies; slow, every 30 minutes, " +
			"trends toward a limit; nightly, the profiles. It raises early warnings, anomalies and trends, tells the channels and opens their cases; " +
			"no agent and no AI, so it spends nothing. Each run is the day's record.",
		Default:     jobs.When{Schedule: &schedule.Spec{Kind: schedule.Daily, At: "00:05"}},
		Schedulable: true,
		Run: func(ctx context.Context, _ *jobs.RunEnv) (jobs.Outcome, error) {
			return jobs.Outcome{Report: w.Report(ctx)}, nil
		}}
}

// Report is the day's record, from the counts since the last one (or
// since this replica began to watch), and starts the next day's.
func (w *Watch) Report(context.Context) string {
	now := w.o.Now().UTC()
	w.mu.Lock()
	s := w.counts
	w.counts = newCounts(now)
	w.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, "## Lestrade, the watch (no AI)\n\nSince %s UTC, on this replica: %d %s.\n\n", s.since.Format("2006-01-02 15:04"), s.looks, plural(s.looks, "look", "looks"))
	b.WriteString("### Evaluated\n\n")
	if len(s.evaluated) == 0 {
		b.WriteString("Nothing: no signature is in pilot or live, or no cluster the job covers has a metrics source.\n\n")
	} else {
		for _, k := range sortedKeys(s.evaluated) {
			fmt.Fprintf(&b, "- %s: %d %s\n", k, s.evaluated[k], plural(s.evaluated[k], "time", "times"))
		}
		b.WriteString("\n")
	}
	b.WriteString("### Fired\n\n")
	fmt.Fprintf(&b, "- Early warnings raised: %d\n- Firings recorded during a planned change: %d\n- Pilots' firings, scored and raising nothing: %d\n- Firings an exception kept from being raised: %d\n",
		s.raised, s.recorded, s.pilot, s.excepted)
	fmt.Fprintf(&b, "- Results given: followed %d, prevented %d, did not follow %d\n", s.followed, s.prevented, s.notFollowed)
	fmt.Fprintf(&b, "- Profile tests run: %d; anomalies found: %d, confirmed: %d; trends raised: %d\n\n", s.profiled, s.anomalies, s.confirmed, s.trends)
	if s.steady > 0 {
		every := w.laneEvery(LaneSteady)
		fmt.Fprintf(&b, "### The steady lane\n\n- Looks: %d; longer than their %s: %d\n", s.steady, spanText(every), s.steadyLong)
		if s.steadyLong > 0 {
			fmt.Fprintf(&b, "- The longest on one cluster: %s on %s, at %s UTC. A look ends with its interval: what it had not evaluated by then waited for the next.\n",
				spanText(s.longest.took), s.longest.cluster, s.longest.at.Format("2006-01-02 15:04"))
		}
		b.WriteString("\n")
	}
	if len(s.constants) > 0 {
		b.WriteString("### The constant series\n\n")
		for _, k := range sortedKeys(s.constants) {
			fmt.Fprintf(&b, "- %s: %d metrics, more than the %d a look asks: they take turns, each asked once in %s about all that changed since.\n",
				k, s.constants[k], MaxConstantMetrics, spanText(round(s.constants[k], w.o.Every)))
		}
		b.WriteString("\n")
	}
	b.WriteString("### Profiles\n\n")
	if len(s.passes) == 0 {
		b.WriteString("No nightly pass ran on this replica.\n\n")
	}
	for _, p := range s.passes {
		fmt.Fprintf(&b, "- %s\n", p)
	}
	if len(s.passes) > 0 {
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "The last passes, what changed and what is not really watched yet: [%s](%s).\n\n", profiles.OptionPage, profiles.OptionLink)
	b.WriteString("### Not evaluated\n\n")
	if len(s.notEvaluated) == 0 && len(s.failed) == 0 {
		b.WriteString("Nothing: every signature was evaluated where it applies.\n")
	}
	for _, k := range sortedKeys(s.notEvaluated) {
		fmt.Fprintf(&b, "- %s: %s\n", k, s.notEvaluated[k])
	}
	for _, k := range sortedKeys(s.failed) {
		fmt.Fprintf(&b, "- %s: %s\n", k, s.failed[k])
	}
	return b.String()
}

// spanText is how long something took, for people: "7 minutes", or with its
// seconds where it was not whole.
func spanText(d time.Duration) string {
	if m := d.Round(time.Second); m >= time.Minute {
		if m%time.Minute == 0 {
			return fmt.Sprintf("%d %s", int(m/time.Minute), plural(int(m/time.Minute), "minute", "minutes"))
		}
		return fmt.Sprintf("%d min %d s", int(m/time.Minute), int(m%time.Minute/time.Second))
	}
	return d.Round(time.Millisecond).String()
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
