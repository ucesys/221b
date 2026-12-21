package lestrade

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/stats"
)

// anomalyStores are both stores of anomalies; each test runs against
// each. verdict keeps a verdict row the anomaly can name.
func anomalyStores() map[string]func(t *testing.T) (AnomalyKeeper, func(id string)) {
	return map[string]func(t *testing.T) (AnomalyKeeper, func(id string)){
		"memory": func(*testing.T) (AnomalyKeeper, func(string)) {
			m := NewMemory()
			m.NameChannel("ch-1", "#ops-early-warnings")
			return m, func(string) {}
		},
		"pg": func(t *testing.T) (AnomalyKeeper, func(string)) {
			d := dbtest.Open(t)
			exec(t, d, `INSERT INTO notification_channels (notification_channel_id, kind, name) VALUES ('ch-1', 'slack', '#ops-early-warnings')`)
			return NewPG(d), func(id string) {
				exec(t, d, `INSERT INTO metric_verdicts (metric_verdict_id, metric_name, state, first_seen_at) VALUES ($1, 'minio_heal_objects_errors_total', 'waiting', now())`, id)
			}
		},
	}
}

func engine() firetest.Object {
	return firetest.Object{Cluster: "c1", Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor", WorkloadKind: "StatefulSet", WorkloadName: "engine-executor"}
}

func floorFinding(at time.Time) stats.Finding {
	return stats.Finding{Kind: stats.FindingRisingFloor, Check: "workload.memory-floor", Object: engine(), Metric: "container_memory_working_set_bytes",
		Query:  `sum by (namespace, pod) (container_memory_working_set_bytes{namespace="analytics",pod=~"engine-executor-[0-9]+"})`,
		Window: stats.Span{From: at.Add(-6 * time.Hour), To: at}, Onset: at.Add(-4 * time.Hour), Detail: "memory floor rising 0.6 GiB an hour",
		Basis: "6 of 6 periods rising", Value: 5e9, Baseline: 2e9, Slope: &stats.Slope{PerHour: 6e8, Low: 5e8, High: 7e8},
		Limit: &stats.Limit{Value: 8.6e9, Text: "the memory limit"}, Arrives: &stats.Span{From: at.Add(5 * time.Hour), To: at.Add(7 * time.Hour)},
		Peers: &stats.Peers{Of: 6, Showing: 6, Words: "the same slope on every replica"}, CoincidesWith: "the rollout at 09:10", Profile: stats.ProfileOscillating}
}

// An anomaly is kept with its finding's figures and read back; one open a
// cluster, check, kind and object; its sightings, confirmation, case,
// diagnosis, escalation, deliveries and verdict are kept; it ends once
// (MX-24).
func TestTheAnomaliesAreKeptAndReadBack(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, verdict := mk(t)
			ctx := context.Background()
			a := Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning", Sentence: "engine-executor: memory floor rising.",
				Object: engine(), Finding: floorFinding(t0), Began: t0, Seen: t0, Looks: 1}
			got, created, err := s.RaiseAnomaly(ctx, a)
			if err != nil || !created || got.ID == "" {
				t.Fatalf("raised: %+v %v %v", got, created, err)
			}
			f := got.Finding
			if f.Kind != stats.FindingRisingFloor || f.Slope == nil || f.Slope.Low != 5e8 || f.Limit == nil || f.Limit.Text != "the memory limit" || f.Arrives == nil ||
				f.Peers == nil || f.Peers.Showing != 6 || f.CoincidesWith != "the rollout at 09:10" || f.Profile != stats.ProfileOscillating ||
				!f.Onset.Equal(t0.Add(-4*time.Hour)) || got.Object.Node != "" || got.Object.WorkloadName != "engine-executor" || got.Looks != 1 || got.Confirmed {
				t.Fatalf("read back: %+v", got)
			}
			again, created, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning", Object: engine(),
				Finding: floorFinding(t0.Add(5 * time.Minute)), Began: t0.Add(5 * time.Minute)})
			if err != nil || created || again.ID != got.ID {
				t.Fatalf("a second open one: %+v %v %v", again, created, err)
			}
			// A trend on the same object and check is another row.
			if _, created, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindTrend, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning", Object: engine(),
				Finding: floorFinding(t0), Began: t0}); err != nil || !created {
				t.Fatalf("a trend beside it: %v %v", created, err)
			}
			nf := floorFinding(t0.Add(5 * time.Minute))
			nf.Value, nf.Detail = 5.1e9, "memory floor rising 0.62 GiB an hour"
			if err := s.SawAnomaly(ctx, got.ID, t0.Add(5*time.Minute), 2, nf, ""); err != nil {
				t.Fatal(err)
			}
			if err := s.ConfirmAnomaly(ctx, got.ID, t0.Add(5*time.Minute), ConfirmedLasted); err != nil {
				t.Fatal(err)
			}
			if err := s.ConfirmAnomaly(ctx, got.ID, t0.Add(6*time.Minute), ConfirmedAlert); err != nil {
				t.Fatal(err)
			}
			if err := s.SetAnomalyCase(ctx, got.ID, "C-12", true); err != nil {
				t.Fatal(err)
			}
			if err := s.AnomalyDiagnosed(ctx, got.ID, t0.Add(6*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if err := s.EscalateAnomaly(ctx, got.ID, "error", "engine-executor: memory floor reaches the limit within the hour."); err != nil {
				t.Fatal(err)
			}
			if err := s.AddAnomalyDeliveries(ctx, got.ID, []cards.Delivery{{ChannelID: "ch-1", At: t0.Add(6 * time.Minute)}, {ChannelID: "ch-gone", At: t0.Add(6 * time.Minute), Error: "no address"}}); err != nil {
				t.Fatal(err)
			}
			vid := "00000000-0000-4000-8000-00000000fe02"
			verdict(vid)
			if err := s.SetAnomalyVerdict(ctx, got.ID, vid); err != nil {
				t.Fatal(err)
			}
			x, ok, err := s.Anomaly(ctx, got.ID)
			if err != nil || !ok {
				t.Fatalf("by id: %v %v", ok, err)
			}
			if !x.Seen.Equal(t0.Add(5*time.Minute)) || x.Looks != 2 || x.Finding.Value != 5.1e9 || x.Finding.Detail != "memory floor rising 0.62 GiB an hour" ||
				!x.Confirmed || x.ConfirmedBy != ConfirmedLasted || x.Case != "C-12" || !x.CaseJoined || x.DiagnosisStarted == nil || x.Severity != "error" ||
				x.Sentence != "engine-executor: memory floor reaches the limit within the hour." || len(x.Told) != 2 || x.VerdictID != vid {
				t.Fatalf("after its changes: %+v", x)
			}
			if x.Told[0].ChannelID != "ch-1" || x.Told[0].Name != "#ops-early-warnings" || x.Told[1].Error != "no address" {
				t.Fatalf("told: %+v", x.Told)
			}
			if name == "pg" && (x.Verdict == nil || x.Verdict.Metric != "minio_heal_objects_errors_total") {
				t.Fatalf("its verdict: %+v", x.Verdict)
			}
			if open, err := s.OpenAnomalies(ctx, "c1"); err != nil || len(open) != 2 {
				t.Fatalf("open: %d %v", len(open), err)
			}
			if ended, err := s.EndAnomaly(ctx, got.ID, t0.Add(20*time.Minute), AnomalyReturned); err != nil || !ended {
				t.Fatalf("ended: %v %v", ended, err)
			}
			if ended, err := s.EndAnomaly(ctx, got.ID, t0.Add(21*time.Minute), AnomalyAcknowledged); err != nil || ended {
				t.Fatalf("ended twice: %v %v", ended, err)
			}
			if _, err := s.EndAnomaly(ctx, got.ID, t0, "held"); err == nil {
				t.Fatal("an end for no reason of an anomaly's")
			}
			x, _, _ = s.Anomaly(ctx, got.ID)
			if x.Ended == nil || !x.Ended.Equal(t0.Add(20*time.Minute)) || x.EndedReason != AnomalyReturned {
				t.Fatalf("its end: %+v", x)
			}
			// Ended, a new one may open on the object.
			if _, created, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning", Object: engine(),
				Finding: floorFinding(t0.Add(time.Hour)), Began: t0.Add(time.Hour)}); err != nil || !created {
				t.Fatalf("after its end: %v %v", created, err)
			}
			if _, ok, _ := s.Anomaly(ctx, "not-an-id"); ok {
				t.Fatal("found by no id")
			}
		})
	}
}

// A later look keeps the profile the anomaly was judged against then, and
// its usual level: one raised with too little history and seen again after
// the nightly pass made a noisy profile says noisy, as its triage read it.
// A look that names no profile keeps the one before (December 16, 2026).
func TestALaterLookKeepsTheProfileItWasJudgedAgainst(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			ctx := context.Background()
			f := floorFinding(t0)
			f.Profile, f.Baseline = stats.ProfileTooLittleHistory, 0
			got, created, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning",
				Object: engine(), Finding: f, Began: t0, Seen: t0, Looks: 1})
			if err != nil || !created {
				t.Fatalf("raised: %v %v", created, err)
			}
			later := floorFinding(t0.Add(5 * time.Minute))
			later.Profile, later.Baseline = stats.ProfileNoisy, 4.4e7
			if err := s.SawAnomaly(ctx, got.ID, t0.Add(5*time.Minute), 2, later, ""); err != nil {
				t.Fatal(err)
			}
			x, _, err := s.Anomaly(ctx, got.ID)
			if err != nil || x.Finding.Profile != stats.ProfileNoisy || x.Finding.Baseline != 4.4e7 {
				t.Fatalf("after a look against a noisy profile: profile %q, baseline %v, %v", x.Finding.Profile, x.Finding.Baseline, err)
			}
			none := floorFinding(t0.Add(10 * time.Minute))
			none.Profile, none.Baseline = "", 4.5e7
			if err := s.SawAnomaly(ctx, got.ID, t0.Add(10*time.Minute), 3, none, ""); err != nil {
				t.Fatal(err)
			}
			if x, _, _ = s.Anomaly(ctx, got.ID); x.Finding.Profile != stats.ProfileNoisy || x.Finding.Baseline != 4.5e7 {
				t.Fatalf("after a look that names none: profile %q, baseline %v", x.Finding.Profile, x.Finding.Baseline)
			}
		})
	}
}

// What Anomalies lists as of a moment: the confirmed ones and the raised
// trends active then; the unconfirmed behind Show unconfirmed; the ended
// in the 24 hours before behind Ended; a trend of one look never; and,
// for the timeline, those on objects related by workload or node
// (MX-24).
func TestWhatTheAnomaliesListSays(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			ctx := context.Background()
			add := func(kind, check string, obj firetest.Object, began time.Time, confirmed bool) string {
				a := Anomaly{Kind: kind, Cluster: "c1", Check: check, Severity: "warning", Object: obj, Finding: floorFinding(began), Began: began, Seen: began}
				got, _, err := s.RaiseAnomaly(ctx, a)
				if err != nil {
					t.Fatal(err)
				}
				if confirmed {
					if err := s.ConfirmAnomaly(ctx, got.ID, began.Add(time.Minute), ConfirmedLasted); err != nil {
						t.Fatal(err)
					}
				}
				return got.ID
			}
			node := firetest.Object{Cluster: "c1", Kind: "Node", Name: "w-07", Node: "w-07"}
			confirmed := add(AlertKindAnomaly, "workload.memory-floor", engine(), t0, true)
			unconfirmed := add(AlertKindAnomaly, "workload.cpu", engine(), t0.Add(time.Minute), false)
			trend := add(AlertKindTrend, "workload.memory-floor", engine(), t0, true)
			oneLook := add(AlertKindTrend, "node.filesystem", node, t0, false)
			onNode := add(AlertKindAnomaly, "node.conntrack", node, t0, true)
			ended := add(AlertKindAnomaly, "workload.restarts", engine(), t0.Add(-3*time.Hour), true)
			if _, err := s.EndAnomaly(ctx, ended, t0.Add(-2*time.Hour), AnomalyReturned); err != nil {
				t.Fatal(err)
			}
			ids := func(q AnomalyQuery) map[string]bool {
				list, err := s.Anomalies(ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				out := map[string]bool{}
				for _, a := range list {
					out[a.ID] = true
				}
				return out
			}
			at := t0.Add(10 * time.Minute)
			if got := ids(AnomalyQuery{At: at}); len(got) != 3 || !got[confirmed] || !got[trend] || !got[onNode] {
				t.Fatalf("active: %v", got)
			}
			if got := ids(AnomalyQuery{At: at, Unconfirmed: true}); len(got) != 4 || !got[unconfirmed] || got[oneLook] {
				t.Fatalf("with the unconfirmed: %v", got)
			}
			if got := ids(AnomalyQuery{At: at, Ended: true}); len(got) != 4 || !got[ended] {
				t.Fatalf("with the ended: %v", got)
			}
			if got := ids(AnomalyQuery{At: at.Add(25 * time.Hour), Ended: true}); got[ended] {
				t.Fatal("an anomaly ended more than a day before is listed")
			}
			// As of a moment before its confirmation, it was unconfirmed.
			if got := ids(AnomalyQuery{At: t0.Add(30 * time.Second)}); got[confirmed] {
				t.Fatal("listed as confirmed before it was")
			}
			if got := ids(AnomalyQuery{At: at, Clusters: []string{"c2"}}); len(got) != 0 {
				t.Fatalf("another cluster's: %v", got)
			}
			pod := firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "analytics", Name: "engine-executor-3", Node: "w-07", WorkloadKind: "StatefulSet", WorkloadName: "engine-executor"}
			list, err := s.Between(ctx, "c1", []firetest.Object{pod}, t0.Add(-time.Hour), at)
			if err != nil || len(list) != 5 {
				t.Fatalf("on the pod, its workload and its node: %d %v", len(list), err)
			}
			other := firetest.Object{Cluster: "c1", Kind: "Deployment", Namespace: "web", Name: "shop"}
			if list, _ := s.Between(ctx, "c1", []firetest.Object{other}, t0.Add(-time.Hour), at); len(list) != 0 {
				t.Fatalf("on another object: %+v", list)
			}
			// The profiles leave out the confirmed ones, never the
			// unconfirmed nor a trend of one look (decision 14).
			spans, err := s.Abnormal(ctx, "c1", t0.Add(-time.Hour), at)
			if err != nil {
				t.Fatal(err)
			}
			refs := map[string]bool{}
			for _, sp := range spans {
				refs[sp.Span.Ref] = true
				if sp.Span.Reason != stats.SpanAnomaly {
					t.Fatalf("a span's reason: %+v", sp)
				}
			}
			if !refs[confirmed] || !refs[trend] || !refs[onNode] || refs[unconfirmed] || refs[oneLook] || refs[ended] {
				t.Fatalf("the abnormal spans: %v", refs)
			}
		})
	}
}

// Observability › Alerts and its As of keep to Kubernetes' own alerts:
// an anomaly's or a trend's row is never an alert active at a moment, nor
// one begun between two (alerthistory.Kinds is as it was).
func TestAnomaliesAndTrendsNeverShowUnderAlerts(t *testing.T) {
	d := dbtest.Open(t)
	s := NewPG(d)
	ctx := context.Background()
	for _, kind := range []string{AlertKindAnomaly, AlertKindTrend} {
		if _, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: kind, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning", Object: engine(),
			Finding: floorFinding(t0), Began: t0, Seen: t0}); err != nil {
			t.Fatal(err)
		}
	}
	h := alerthistory.NewPG(d)
	if list, err := h.Active(ctx, nil, t0.Add(time.Minute)); err != nil || len(list) != 0 {
		t.Fatalf("as of a moment: %+v %v", list, err)
	}
	if list, err := h.Between(ctx, "c1", t0.Add(-time.Minute), t0.Add(time.Minute)); err != nil || len(list) != 0 {
		t.Fatalf("between two moments: %+v %v", list, err)
	}
	if len(alerthistory.Kinds) != 3 {
		t.Fatalf("the history's kinds changed: %v", alerthistory.Kinds)
	}
}

// Both stores keep what an anomaly carries since step 0083: a leak's
// stage and figures, what the other metric did, its peers as each look
// finds them, and its cluster event; and give the anomalies that ended
// lately, the latest first (MX-61, MX-63, MX-64).
func TestAnAnomalysLeakOtherMetricAndEventAreKeptMX64(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			ctx := context.Background()
			f := floorFinding(t0)
			f.Kind = stats.FindingLeak
			f.Leak = &stats.Leak{Stage: stats.LeakClimbing, ClimbFor: 7 * time.Hour, Restarts: 1, Pods: 2, PodsOf: 6}
			f.Together = &stats.Together{Other: "vCPU", Change: -0.02}
			lead, created, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning",
				Sentence: "engine-executor: memory climbing.", Object: engine(), Finding: f, Began: t0, Seen: t0, Looks: 1})
			if err != nil || !created {
				t.Fatalf("raised: %v %v", created, err)
			}
			got, _, err := s.Anomaly(ctx, lead.ID)
			if err != nil || got.Finding.Kind != stats.FindingLeak || got.Finding.Leak == nil || *got.Finding.Leak != *f.Leak ||
				got.Finding.Together == nil || *got.Finding.Together != *f.Together || got.Event != "" {
				t.Fatalf("read back: %+v %+v %q %v", got.Finding.Leak, got.Finding.Together, got.Event, err)
			}
			// A later look finds it at its ceiling, on 3 pods of 6, vCPU
			// unmoved; and with no other metric read.
			later := f
			later.Leak = &stats.Leak{Stage: stats.LeakAtCeiling, ClimbFor: 9 * time.Hour, Restarts: 1, Ceiling: 8e9, Pods: 3, PodsOf: 6}
			later.Together = nil
			later.Peers = &stats.Peers{Of: 6, Showing: 3, Words: "3 of 6 pods"}
			if err := s.SawAnomaly(ctx, lead.ID, t0.Add(5*time.Minute), 2, later, ""); err != nil {
				t.Fatal(err)
			}
			got, _, _ = s.Anomaly(ctx, lead.ID)
			if got.Finding.Leak == nil || *got.Finding.Leak != *later.Leak || got.Finding.Together != nil || got.Finding.Peers == nil || *got.Finding.Peers != *later.Peers {
				t.Fatalf("as the later look found it: %+v %+v %+v", got.Finding.Leak, got.Finding.Together, got.Finding.Peers)
			}
			// Another workload's, one event with it.
			other := engine()
			other.Name, other.WorkloadName = "engine-driver", "engine-driver"
			if err := s.SetAnomalyEvent(ctx, lead.ID, lead.ID); err != nil {
				t.Fatal(err)
			}
			b, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning",
				Sentence: "engine-driver: memory climbing.", Object: other, Finding: floorFinding(t0), Began: t0.Add(time.Minute), Seen: t0.Add(time.Minute), Looks: 1, Event: lead.ID})
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{lead.ID, b.ID} {
				if a, _, _ := s.Anomaly(ctx, id); a.Event != lead.ID {
					t.Errorf("%s: event %q, not %q", a.Object.Name, a.Event, lead.ID)
				}
			}
			// The event's anomalies, the first begun first; none of an unknown event.
			events, ok := s.(interface {
				EventAnomalies(context.Context, string) ([]Anomaly, error)
			})
			if !ok {
				t.Fatalf("%T reads no event's anomalies", s)
			}
			if list, err := events.EventAnomalies(ctx, lead.ID); err != nil || len(list) != 2 || list[0].ID != lead.ID || list[1].ID != b.ID {
				t.Fatalf("the event's anomalies: %+v %v", list, err)
			}
			if list, err := events.EventAnomalies(ctx, "8a1c5a9e-0000-4000-8000-000000000000"); err != nil || len(list) != 0 {
				t.Fatalf("an unknown event: %+v %v", list, err)
			}
			if list, err := events.EventAnomalies(ctx, "not an id"); err != nil || len(list) != 0 {
				t.Fatalf("not an id: %+v %v", list, err)
			}
			// The ended ones, the latest end first; not those ended before.
			if _, err := s.EndAnomaly(ctx, b.ID, t0.Add(20*time.Minute), AnomalyReturned); err != nil {
				t.Fatal(err)
			}
			if _, err := s.EndAnomaly(ctx, lead.ID, t0.Add(30*time.Minute), AnomalyReturned); err != nil {
				t.Fatal(err)
			}
			ended, err := s.EndedSince(ctx, "c1", t0.Add(20*time.Minute))
			if err != nil || len(ended) != 2 || ended[0].ID != lead.ID || ended[1].ID != b.ID {
				t.Fatalf("ended since: %+v %v", ended, err)
			}
			if ended, _ := s.EndedSince(ctx, "c1", t0.Add(25*time.Minute)); len(ended) != 1 || ended[0].ID != lead.ID {
				t.Fatalf("ended since the first ended: %+v", ended)
			}
			if ended, _ := s.EndedSince(ctx, "c2", t0); len(ended) != 0 {
				t.Fatalf("another cluster's: %+v", ended)
			}
		})
	}
}
