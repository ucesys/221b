package lestrade

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- Expected for this workload (MX-68, MX-69; the owner, December 20
// and 21, 2026) ---

// nearItsLimit is a finding rated high by its finding alone: within 10% of
// its limit, nothing harmed.
var nearItsLimit = stats.Finding{Kind: stats.FindingLevelShift, Check: "workload.memory-floor", Metric: "container_memory_working_set_bytes",
	Value: 95, Baseline: 40, Limit: &stats.Limit{Value: 100, Text: "the memory limit"}, Onset: t0.Add(-90 * time.Minute)}

// The app concludes Expected for this workload by itself, with no AI, in
// three cases; a sign of harm always wins, and so does a sign not read
// (MX-69).
func TestTheAppConcludesExpectedByItselfMX69(t *testing.T) {
	read := Harm{Read: true}
	killed := Harm{Read: true, Restarts: 1, RestartedPods: []string{"object-store-7d9f8-x2k4p"}, OOMKilled: []string{"object-store-7d9f8-x2k4p"}}
	throttled := Harm{Read: true, Throttled: 0.4, ThrottledPod: "object-store-7d9f8-x2k4p"}
	leak := stats.Finding{Kind: stats.FindingLeak, Check: "workload.memory-floor", Metric: "container_memory_working_set_bytes", Value: 60, Baseline: 15,
		Leak: &stats.Leak{Stage: stats.LeakAtCeiling, ClimbFor: 9 * time.Hour, Pods: 1, PodsOf: 1, FollowsVCPU: true}}
	together := leak
	together.Leak = &stats.Leak{Stage: stats.LeakAtCeiling, ClimbFor: 9 * time.Hour}
	together.Together = &stats.Together{Other: "vCPU", Change: 0.6, Same: true}
	alone := leak
	alone.Leak = &stats.Leak{Stage: stats.LeakAtCeiling, ClimbFor: 9 * time.Hour}
	release := Expected{Release: &Release{Words: "Helm release object-store revision 15", At: t0}}
	marked := func(v float64) Expected {
		return Expected{Marked: &Marked{By: "Ada", At: t0.Add(-3 * 24 * time.Hour), Value: v, Baseline: 40}}
	}
	below := nearItsLimit
	below.Value, below.Baseline, below.Limit = 10, 40, &stats.Limit{Value: 9.5, Text: "the free memory", Below: true}
	for _, c := range []struct {
		name  string
		f     stats.Finding
		h     Harm
		e     Expected
		level string
		why   string
	}{
		{"a leak whose vCPU followed it", leak, read, Expected{}, RiskLow, "Expected for this workload: its vCPU moved with it: most likely its load, not a leak."},
		{"a leak that moved with its vCPU", together, read, Expected{}, RiskLow, "Expected for this workload: its vCPU moved with it: most likely its load, not a leak."},
		{"a leak alone", alone, read, Expected{}, RiskHigh, "It leaks: it climbed to a ceiling and stays there."},
		{"a leak whose vCPU followed it, killed for memory", leak, killed, Expected{}, RiskHigh, "Killed for running out of memory in the last hour: object-store-7d9f8"},
		{"a leak whose vCPU followed it, its signs not all read", leak, Harm{Read: true, Unread: "the restarts cannot be read"}, Expected{}, RiskHigh, "It leaks"},
		{"a release at its onset", nearItsLimit, read, release, RiskLow, "Expected for this workload: it changed with Helm release object-store revision 15 at 14:02, and nothing was harmed."},
		{"a release at its onset, throttled", nearItsLimit, throttled, release, RiskHigh, "Its vCPU was throttled in 40%"},
		{"a release at its onset, its store not asked", nearItsLimit, Harm{}, release, RiskHigh, "Within 10% of the memory limit."},
		{"no release", nearItsLimit, read, Expected{}, RiskHigh, "Within 10% of the memory limit."},
		{"marked before at a value 25% under", nearItsLimit, read, marked(76), RiskLow, "Expected for this workload: Ada marked the same on November 28."},
		{"marked before at a lower value", nearItsLimit, read, marked(70), RiskHigh, "Within 10% of the memory limit."},
		{"marked before, killed since", nearItsLimit, killed, marked(95), RiskHigh, "Killed for running out of memory"},
		{"marked before as a fall", below, read, marked(95), RiskHigh, "Within 10% of the free memory."},
	} {
		got := ConcludeRisk(c.f, nil, c.h, stats.Thresholds{}, t0, c.e, time.UTC)
		if got.Level != c.level || !strings.Contains(got.Reason, c.why) {
			t.Errorf("%s: %+v, want %s with %q", c.name, got, c.level, c.why)
		}
		if why, ok := got.ExpectedWhy(); ok != (c.level == RiskLow) || ok && !strings.HasPrefix(c.why, ExpectedWords+": "+why) {
			t.Errorf("%s: its conclusion %q %v", c.name, why, ok)
		}
	}
	// A fall is held to its own way: marked at 10, a fall to 8 is no more
	// than 25% further.
	fall := Expected{Marked: &Marked{By: "Ada", At: t0, Value: 10, Baseline: 40}}
	below.Value = 8
	if got := ConcludeRisk(below, nil, read, stats.Thresholds{}, t0, fall, time.UTC); got.Level != RiskLow {
		t.Errorf("a fall no further than the one marked: %+v", got)
	}
	below.Value = 7
	if got := ConcludeRisk(below, nil, read, stats.Thresholds{}, t0, fall, time.UTC); got.Level != RiskHigh {
		t.Errorf("a fall further than the one marked: %+v", got)
	}
}

// flatThen is a series a point a minute from from to to: level, then
// climbing by climb in all over the last two hours.
func flatThen(from, to time.Time, level, climb float64) []metrics.Point {
	var out []metrics.Point
	start := to.Add(-2 * time.Hour)
	for at := from; !at.After(to); at = at.Add(time.Minute) {
		v := level
		if at.After(start) {
			v += climb * float64(at.Sub(start)) / float64(2*time.Hour)
		}
		out = append(out, metrics.Point{T: at, V: v})
	}
	return out
}

// A new level holds when it does not keep moving the way it moved: over the
// last two hours, or since its onset and at least an hour, by no more than
// 5%, for a leak or a rising floor no more than 1% (MX-69).
func TestANewLevelHoldsMX69(t *testing.T) {
	now := t0
	shiftUp := stats.Finding{Kind: stats.FindingLevelShift, Value: 100, Baseline: 40, Onset: now.Add(-3 * time.Hour)}
	leakUp := stats.Finding{Kind: stats.FindingLeak, Value: 100, Baseline: 40, Onset: now.Add(-3 * time.Hour), Leak: &stats.Leak{Stage: stats.LeakAtCeiling}}
	fall := stats.Finding{Kind: stats.FindingLevelShift, Value: 10, Baseline: 40, Onset: now.Add(-3 * time.Hour)}
	since := func(f stats.Finding, d time.Duration) stats.Finding { f.Onset = now.Add(-d); return f }
	stage := func(f stats.Finding, s string) stats.Finding { l := *f.Leak; l.Stage = s; f.Leak = &l; return f }
	arriving := shiftUp
	arriving.Arrives = &stats.Span{From: now.Add(48 * time.Hour), To: now.Add(72 * time.Hour)}
	for _, c := range []struct {
		name   string
		f      stats.Finding
		series []metrics.Point
		want   bool
	}{
		{"flat", shiftUp, flatThen(now.Add(-4*time.Hour), now, 100, 0), true},
		{"a level shift up 3% more", shiftUp, flatThen(now.Add(-4*time.Hour), now, 100, 3.5), true},
		{"a level shift up 10% more", shiftUp, flatThen(now.Add(-4*time.Hour), now, 100, 10), false},
		{"a level shift coming back", shiftUp, flatThen(now.Add(-4*time.Hour), now, 100, -20), true},
		{"a leak up 3% more", leakUp, flatThen(now.Add(-4*time.Hour), now, 100, 3.5), false},
		{"a leak at its ceiling", leakUp, flatThen(now.Add(-4*time.Hour), now, 100, 0), true},
		{"a leak arriving at its ceiling", stage(leakUp, stats.LeakArriving), flatThen(now.Add(-4*time.Hour), now, 100, 0), false},
		{"a leak climbing again after a restart", stage(leakUp, stats.LeakSawtooth), flatThen(now.Add(-4*time.Hour), now, 100, 0), false},
		{"on course to its limit", arriving, flatThen(now.Add(-4*time.Hour), now, 100, 0), false},
		{"a fall going on", fall, flatThen(now.Add(-4*time.Hour), now, 10, -2), false},
		{"a fall that holds", fall, flatThen(now.Add(-4*time.Hour), now, 10, 0.2), true},
		{"since its onset 70 minutes ago", since(shiftUp, 70*time.Minute), flatThen(now.Add(-70*time.Minute), now, 100, 0), true},
		{"since its onset 40 minutes ago", since(shiftUp, 40*time.Minute), flatThen(now.Add(-40*time.Minute), now, 100, 0), false},
		{"no points", shiftUp, nil, false},
	} {
		if got := levelHolds(c.f, c.series, now); got != c.want {
			t.Errorf("%s: holds %v, want %v", c.name, got, c.want)
		}
	}
}

// changeReads are the reads of a cluster's changes, and what they answer.
type changeReads struct {
	mu    sync.Mutex
	froms []time.Time
	spans []profiles.ObjectSpan
}

func (c *changeReads) read(_ context.Context, _ firetest.Querier, _ string, from, to time.Time) ([]profiles.ObjectSpan, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.froms = append(c.froms, from)
	var out []profiles.ObjectSpan
	for _, s := range c.spans {
		if !s.Span.From.Before(from) && !s.Span.From.After(to) {
			out = append(out, s)
		}
	}
	return out, nil
}

// readsFrom counts the reads that began at from.
func (c *changeReads) readsFrom(from time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, f := range c.froms {
		if f.Equal(from) {
			n++
		}
	}
	return n
}

func helmOn(name string, at time.Time, revision int) profiles.ObjectSpan {
	return profiles.ObjectSpan{Object: firetest.Object{Kind: "Deployment", Namespace: "analytics", Name: name},
		Span: stats.Span{From: at, To: at.Add(5 * time.Minute), Reason: stats.SpanChange, Ref: fmt.Sprintf("Helm release %s revision %d", name, revision)}}
}

// A release is its workload's that began from 30 minutes before the onset
// to 5 minutes after: a rollout or Helm revision of the workload or of one
// of its pods, else a planned change acted on it, never one on its node;
// the day's changes are read once a look for the cluster, and an older
// onset alone (MX-69).
func TestAReleaseAtItsOnsetMX69(t *testing.T) {
	ctx := context.Background()
	now := t0
	onset := now.Add(-90 * time.Minute)
	reads := &changeReads{spans: []profiles.ObjectSpan{
		helmOn("query-engine", onset.Add(-40*time.Minute), 14),
		helmOn("reporter", onset.Add(-10*time.Minute), 3),
		{Object: firetest.Object{Kind: "Node", Name: "w-02"}, Span: stats.Span{From: onset.Add(-5 * time.Minute), Reason: stats.SpanChange}},
	}}
	pl := &fakePlanned{underway: map[string]planned.Change{}, acted: map[string]planned.Change{}}
	clock := &simClock{t: now}
	q := simQuerier(t, clock, nil)
	w := New(Options{Now: clock.now, Changes: reads.read, Planned: pl, Querier: func(context.Context, string) (firetest.Querier, time.Duration, error) { return q, time.Minute, nil }})
	e := w.harmAt(ctx, "c1", now)
	engineObj := firetest.Object{Cluster: "c1", Kind: "Deployment", Namespace: "analytics", Name: "query-engine"}
	if r := w.releaseAt(ctx, e, "c1", engineObj, onset); r != nil {
		t.Fatalf("a revision 40 minutes before its onset, and one on its node, are no release of it: %+v", r)
	}
	reads.mu.Lock()
	reads.spans = append(reads.spans, helmOn("query-engine", onset.Add(-25*time.Minute), 15), helmOn("query-engine", onset.Add(6*time.Minute), 16))
	reads.mu.Unlock()
	// Read once for the look: the one added since is not seen.
	if r := w.releaseAt(ctx, e, "c1", engineObj, onset); r != nil {
		t.Fatalf("the look's changes were read again: %+v", r)
	}
	if n := reads.readsFrom(now.Add(-25 * time.Hour)); n != 1 {
		t.Fatalf("the day's changes were read %d times for one look", n)
	}
	e = w.harmAt(ctx, "c1", now.Add(5*time.Minute))
	r := w.releaseAt(ctx, e, "c1", engineObj, onset)
	if r == nil || r.Words != "Helm release query-engine revision 15" || !r.At.Equal(onset.Add(-25*time.Minute)) {
		t.Fatalf("the release at its onset: %+v", r)
	}
	// Of one of its pods, as a rollout reads it.
	pod := firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "analytics", Name: "reporter-6d4f9-bcdfg", WorkloadKind: "Deployment", WorkloadName: "reporter"}
	if r := w.releaseAt(ctx, e, "c1", pod, onset); r == nil || r.Words != "Helm release reporter revision 3" {
		t.Fatalf("its workload's release, for a pod: %+v", r)
	}
	// An onset older than the day is read alone, around it.
	old := now.Add(-3 * 24 * time.Hour)
	reads.mu.Lock()
	reads.spans = append(reads.spans, profiles.ObjectSpan{Object: engineObj, Span: stats.Span{From: old.Add(-3 * time.Minute), Reason: stats.SpanChange}})
	reads.mu.Unlock()
	if r := w.releaseAt(ctx, e, "c1", engineObj, old); r == nil || r.Words != "the rollout of Deployment query-engine" {
		t.Fatalf("the rollout at an old onset: %+v", r)
	}
	if n := reads.readsFrom(old.Add(-releaseBefore - time.Hour)); n != 1 {
		t.Fatalf("the old onset was read %d times", n)
	}
	// None of those: a planned change acted on it, never one on its node.
	other := firetest.Object{Cluster: "c1", Kind: "Deployment", Namespace: "analytics", Name: "gateway"}
	pl.acted[objectText(other)] = planned.Change{Kind: planned.KindNodeDraining, Words: "node w-02 draining", On: other, OnNode: true, Began: onset}
	if r := w.releaseAt(ctx, e, "c1", other, onset); r != nil {
		t.Fatalf("a change on its node: %+v", r)
	}
	pl.acted[objectText(other)] = planned.Change{Kind: planned.KindRollout, Words: "rollout of Deployment gateway", On: other, Began: onset.Add(-time.Minute)}
	if r := w.releaseAt(ctx, e, "c1", other, onset); r == nil || r.Words != "rollout of Deployment gateway" {
		t.Fatalf("a planned change acted on it: %+v", r)
	}
}

// expectedScript is two workloads' memory, flat, one sample a minute from
// three hours before the zero, harmed by nothing.
func expectedScript() string {
	pod := func(name string) string {
		return fmt.Sprintf(`namespace="analytics", pod=%q, container="main", job="kubelet", node="w-02"`, name)
	}
	info := func(name, rs string) string {
		return fmt.Sprintf(`kube_pod_info{namespace="analytics", pod=%q, node="w-02", created_by_kind="ReplicaSet", created_by_name=%q, job="kube-state-metrics"}`, name, rs)
	}
	ksm := func(name string) string {
		return fmt.Sprintf(`namespace="analytics", pod=%q, container="main", job="kube-state-metrics"`, name)
	}
	return fmt.Sprintf(`# Two workloads whose memory rose to near its limit and holds; nothing harmed.
history 3h
meta container_memory_working_set_bytes gauge Current working set of the container in bytes.
load 1m
  container_memory_working_set_bytes{%[1]s} 2147483648x300
  container_memory_working_set_bytes{%[2]s} 2147483648x300
  %[3]s 1x300
  %[4]s 1x300
  kube_pod_container_status_restarts_total{%[5]s} 0x300
  kube_pod_container_status_restarts_total{%[6]s} 0x300
`, pod("query-engine-7c8b5-m9q4z"), pod("reporter-6d4f9-bcdfg"), info("query-engine-7c8b5-m9q4z", "query-engine-7c8b5"), info("reporter-6d4f9-bcdfg", "reporter-6d4f9"),
		ksm("query-engine-7c8b5-m9q4z"), ksm("reporter-6d4f9-bcdfg"))
}

// Through the steady lane: the workload released at its onset whose new
// level holds is low, with the release; the other, as near its limit, stays
// high; the day's changes are read once for the look, whatever the number
// of anomalies (MX-69).
func TestTheLaneConcludesAReleaseMX69(t *testing.T) {
	at := t0
	onset := at.Add(-90 * time.Minute)
	reads := &changeReads{spans: []profiles.ObjectSpan{helmOn("query-engine", onset.Add(-10*time.Minute), 15)}}
	m := newM3(t, at, nil, func(o *Options) {
		withCountedScript(t, expectedScript(), &countingQuerier{})(o)
		o.Changes = reads.read
	})
	near := stats.Finding{Detail: "memory working set moved from 1.0 GiB to 2.0 GiB", Value: 2147483648, Baseline: 1073741824, Onset: onset,
		Limit: &stats.Limit{Value: 2.2e9, Text: "the 2.2 GB memory limit"}}
	m.tests.set(stats.FindingLevelShift, func(in stats.Input) *stats.Finding {
		if in.Check != "workload.memory-floor" {
			return nil
		}
		f := near
		return &f
	})
	m.steadyAt(at)
	risks := map[string]Risk{}
	for _, a := range m.anomalies(AlertKindAnomaly) {
		risks[a.Object.Name] = a.Risk
	}
	if r := risks["query-engine"]; r.Level != RiskLow || r.Reason != "Expected for this workload: it changed with Helm release query-engine revision 15 at 12:22, and nothing was harmed." {
		t.Errorf("query-engine, released at its onset: %+v", r)
	}
	if r := risks["reporter"]; r.Level != RiskHigh || !strings.Contains(r.Reason, "Within 10% of the 2.2 GB memory limit.") {
		t.Errorf("the reporter: %+v", r)
	}
	if len(risks) != 2 {
		t.Fatalf("the anomalies: %+v", risks)
	}
	if n := reads.readsFrom(at.Add(-25 * time.Hour)); n != 1 {
		t.Fatalf("the day's changes were read %d times for one look", n)
	}
}

// A person's earlier Expected on the same object and check, in the last 30
// days, explains a move no more than 25% further; not another kind, not
// Wiggins', not one older, not the anomaly's own, not another object's.
// Both stores read it (MX-69).
func TestAPersonsEarlierExpectedMX69(t *testing.T) {
	ctx := context.Background()
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			st := s.(TriageStore)
			clock := &simClock{t: t0}
			q := simQuerier(t, clock, nil)
			w := New(Options{Anomalies: s, Now: clock.now, Querier: func(context.Context, string) (firetest.Querier, time.Duration, error) { return q, time.Minute, nil }})
			raise := func(obj firetest.Object, began time.Time, d *Dismissal) Anomaly {
				t.Helper()
				a, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning", Sentence: "engine-executor: up.",
					Object: obj, Finding: floorFinding(began), Began: began, Seen: began, Looks: 1})
				if err != nil {
					t.Fatal(err)
				}
				if d != nil {
					if _, err := st.DismissAnomaly(ctx, a.ID, *d); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := s.EndAnomaly(ctx, a.ID, began.Add(time.Hour), AnomalyReturned); err != nil {
					t.Fatal(err)
				}
				return a
			}
			person := func(kind string, at time.Time) *Dismissal {
				return &Dismissal{At: at, By: "ada@example.com", ByKind: DismissedByPerson, Reason: "x", ReasonKind: kind}
			}
			near := floorFinding(t0)
			near.Limit = &stats.Limit{Value: 6.4e9, Text: "the memory limit"}
			rate := func(value float64, self string) Risk {
				t.Helper()
				f := near
				f.Value = value
				r, _ := w.assess(ctx, &found{obj: engine(), f: f}, t0, self)
				return r
			}
			if r := rate(6e9, ""); r.Level != RiskHigh {
				t.Fatalf("with no mark: %+v", r)
			}
			// Marked before in words that are no Expected, by Wiggins, too
			// long ago, or on another object.
			raise(engine(), t0.Add(-10*24*time.Hour), person(DismissAccepted, t0.Add(-10*24*time.Hour)))
			raise(engine(), t0.Add(-9*24*time.Hour), &Dismissal{At: t0.Add(-9 * 24 * time.Hour), By: WigginsName, ByKind: DismissedByWiggins, Reason: "Its load."})
			raise(engine(), t0.Add(-40*24*time.Hour), person(DismissNormal, t0.Add(-31*24*time.Hour)))
			sibling := engine()
			sibling.Name = "engine-planner"
			raise(sibling, t0.Add(-2*24*time.Hour), person(DismissNormal, t0.Add(-2*24*time.Hour)))
			if r := rate(6e9, ""); r.Level != RiskHigh {
				t.Fatalf("with no Expected of a person's on it in 30 days: %+v", r)
			}
			// Marked Expected 12 and 3 days ago, at 5e9: the latest says.
			raise(engine(), t0.Add(-12*24*time.Hour), &Dismissal{At: t0.Add(-12 * 24 * time.Hour), By: "olivia@example.com", ByKind: DismissedByPerson, Reason: "x", ReasonKind: DismissNormal})
			mine := raise(engine(), t0.Add(-3*24*time.Hour), person(DismissNormal, t0.Add(-3*24*time.Hour)))
			got, ok, err := st.LatestExpected(ctx, "c1", "workload.memory-floor", engine(), t0.Add(-30*24*time.Hour), "")
			if err != nil || !ok || got.ID != mine.ID || got.Finding.Value != 5e9 || got.Dismissed == nil || got.Dismissed.By != "ada@example.com" {
				t.Fatalf("the latest Expected: %v %v %+v", err, ok, got)
			}
			if r := rate(6.25e9, ""); r.Level != RiskLow || r.Reason != "Expected for this workload: ada@example.com marked the same on November 28." {
				t.Fatalf("25%% further than the one marked: %+v", r)
			}
			if r := rate(6.3e9, ""); r.Level != RiskHigh {
				t.Fatalf("more than 25%% further: %+v", r)
			}
			// Its own mark is no earlier one: the one before it says.
			if r := rate(6e9, mine.ID); r.Level != RiskLow || !strings.Contains(r.Reason, "olivia@example.com marked the same on November 19.") {
				t.Fatalf("without its own mark: %+v", r)
			}
		})
	}
}

// A person's Expected sets the anomaly's risk to low with who marked it and
// when, its highest kept; with no harm it stays so at the next looks; harm
// seen later lifts the mark, as Restore does, by Lestrade, in the audit log
// with the harm, and it is rated as usual and listed again. Both stores,
// through the steady lane (MX-68).
func TestAPersonsExpectedIsLowUntilHarmMX68(t *testing.T) {
	for _, name := range []string{"memory", "pg"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			at := t0.Add(time.Hour)
			rec := &auditRecorder{}
			var store AnomalyKeeper
			m := newM3(t, at, map[string]time.Time{"leak-after-rollout": t0}, func(o *Options) {
				if name == "pg" {
					o.Anomalies = NewPG(dbtest.Open(t))
				}
				store = o.Anomalies
				o.Audit = rec
			})
			m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", harmedShift))
			m.steadyAt(at)
			open, err := store.OpenAnomalies(ctx, "c1")
			if err != nil || len(open) != 1 || open[0].Risk.Level != RiskMedium {
				t.Fatalf("raised: %v %+v", err, open)
			}
			id := open[0].ID
			d, err := m.w.Dismiss(ctx, id, "ada@example.com", DismissNormal, "")
			if err != nil || d.Reason != "Expected for this workload." {
				t.Fatalf("marked: %v %+v", err, d)
			}
			marked := Risk{RiskLow, "Expected for this workload: marked by ada@example.com at 15:02."}
			check := func(when string, risk Risk, dismissed bool) Anomaly {
				t.Helper()
				a, _, err := store.Anomaly(ctx, id)
				if err != nil || a.Risk != risk || a.PeakRisk != RiskMedium || (a.Dismissed != nil) != dismissed {
					t.Fatalf("%s: %v risk %+v, peak %q, dismissed %+v", when, err, a.Risk, a.PeakRisk, a.Dismissed)
				}
				return a
			}
			check("marked", marked, true)
			m.steadyAt(at.Add(5 * time.Minute))
			check("at the next look, nothing harmed", marked, true)
			if len(rec.list) != 0 {
				t.Fatalf("recorded with nothing harmed: %+v", rec.list)
			}
			// An alert opens on one of its pods: a sign of harm.
			m.history.alerts = []alerthistory.Alert{{ID: "a1", Cluster: "c1", Kind: "pod", ObjectKind: "Pod", Namespace: "analytics", Name: "query-engine-7c8b5-m9q4z",
				Severity: "failed", Reason: "OOMKilled", Began: at.Add(8 * time.Minute), Seen: at.Add(10 * time.Minute)}}
			m.steadyAt(at.Add(10 * time.Minute))
			a, _, _ := store.Anomaly(ctx, id)
			if a.Dismissed != nil || a.Risk.Level != RiskMedium || !strings.Contains(a.Risk.Reason, "An alert is open on it: pod alert on query-engine-7c8b5-m9q4z, failed: OOMKilled.") {
				t.Fatalf("harmed: risk %+v, dismissed %+v", a.Risk, a.Dismissed)
			}
			if shown, _ := store.Anomalies(ctx, AnomalyQuery{At: at.Add(10 * time.Minute), Unconfirmed: true}); len(shown) != 1 {
				t.Fatalf("not listed again: %+v", shown)
			}
			var restores []string
			for _, e := range rec.list {
				if e.Action == ActionAnomalyRestore {
					restores = append(restores, e.Who.Name+" | "+e.Target+" | "+e.Detail)
				}
			}
			if len(restores) != 1 || !strings.HasPrefix(restores[0], "Lestrade (no AI) | anomaly:"+id+" | ") || !strings.Contains(restores[0], "restored by Lestrade (no AI), dismissed by ada@example.com: Expected for this workload. — harmed since: An alert is open on it") {
				t.Fatalf("the restore recorded: %+v", restores)
			}
		})
	}
}

// The words of the kind normal are Expected for this workload wherever
// people and Wiggins read them; a dismissal kept in the words of before is
// read in today's; and Wiggins' packet says when a person or the app
// concluded it, and why (MX-68, MX-69).
func TestExpectedForThisWorkloadIsSaidMX68(t *testing.T) {
	if dismissWords[DismissNormal] != "Expected for this workload" {
		t.Fatalf("the kind normal in words: %q", dismissWords[DismissNormal])
	}
	old := Dismissal{By: "ada", ByKind: DismissedByPerson, Reason: "Normal for this workload: It grows with the day's load.", ReasonKind: DismissNormal}
	if got := old.ReasonWords(); got != "Expected for this workload: It grows with the day's load." {
		t.Fatalf("a dismissal kept before: %q", got)
	}
	if got := dismissedWords(&old); got != "dismissed it: “Expected for this workload: It grows with the day's load.”" {
		t.Fatalf("Wiggins is given: %q", got)
	}
	other := Dismissal{Reason: "Normal for this workload, I think.", ReasonKind: DismissOther}
	if got := other.ReasonWords(); got != other.Reason {
		t.Fatalf("another kind's words are a person's own: %q", got)
	}
	prompt, err := os.ReadFile(filepath.Join("..", "ai", "prompts", "wiggins.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(prompt), "as normal") || !strings.Contains(string(prompt), "a dismissal as Expected for this workload above all") ||
		!strings.Contains(string(prompt), "concluded it Expected for this workload") {
		t.Fatalf("Wiggins' instructions:\n%s", prompt)
	}
	w := New(Options{})
	at := t0
	d := Dismissal{At: at, By: "ada@example.com", ByKind: DismissedByPerson, Reason: "Expected for this workload.", ReasonKind: DismissNormal}
	a := &Anomaly{ID: "a1", Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Object: leakEngine, Began: at, Finding: nearItsLimit,
		Risk: MarkedRisk(d, time.UTC), Dismissed: &d}
	part := w.anomalyPart(context.Background(), a, Harm{Read: true})
	if !strings.Contains(part, "concluded Expected for this workload by a person: marked by ada@example.com at 14:02.\n") {
		t.Fatalf("a person's mark in the packet:\n%s", part)
	}
	a.Dismissed = nil
	a.Risk = ConcludeRisk(nearItsLimit, nil, Harm{Read: true}, stats.Thresholds{}, at, Expected{Release: &Release{Words: "Helm release query-engine revision 15", At: at}}, time.UTC)
	part = w.anomalyPart(context.Background(), a, Harm{Read: true})
	if !strings.Contains(part, "concluded Expected for this workload by the app, with no AI: it changed with Helm release query-engine revision 15 at 14:02, and nothing was harmed.\n") {
		t.Fatalf("the app's conclusion in the packet:\n%s", part)
	}
	a.Risk = Risk{RiskMedium, "Within 10% of the memory limit."}
	if part = w.anomalyPart(context.Background(), a, Harm{Read: true}); strings.Contains(part, "concluded") {
		t.Fatalf("a conclusion said of one not concluded:\n%s", part)
	}
}
