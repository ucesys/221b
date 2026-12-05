package lestrade

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/schedule"
)

// Kind is Lestrade as a job (MX-21; docs/observability.md, "Lestrade, the
// watch"): a watcher, not a scheduled job, shown in AIOps › Jobs with no
// agent, on as built in, turned off and given its clusters there, and
// saying "no AI" beside its name. Its runs are the day's record, one a
// day: what it evaluated, what fired, and what it could not evaluate and
// why. It has no lanes to choose: M2 has only the fast lane (decision
// 10).
func (w *Watch) Kind() jobs.Kind {
	return jobs.Kind{ID: KindID, Label: "Lestrade", Order: 35, On: true, NoFindings: true, Badge: "no AI",
		Does:        "The watch: every 30 seconds it evaluates the signatures in pilot and live, raises early warnings, tells the channels and opens their cases; no agent and no AI, so it spends nothing. Each run is the day's record.",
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
	s := w.stats
	w.stats = newStats(now)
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
	fmt.Fprintf(&b, "- Results given: followed %d, prevented %d, did not follow %d\n\n", s.followed, s.prevented, s.notFollowed)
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

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
