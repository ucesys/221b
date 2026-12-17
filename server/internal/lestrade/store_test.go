package lestrade

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
)

// kept is a store under test, with the signatures' rows its firings need.
type kept interface {
	Store
	signatures.Repo
}

// stores are both stores; each test runs against each. watch gives the
// store a signature in effect, as the signatures' repository would hold
// it (its rows in the database), and names a channel.
func stores() map[string]func(t *testing.T) (kept, func(signatures.Signature, signatures.Version)) {
	return map[string]func(t *testing.T) (kept, func(signatures.Signature, signatures.Version)){
		"memory": func(*testing.T) (kept, func(signatures.Signature, signatures.Version)) {
			m := NewMemory()
			m.NameChannel("ch-1", "#ops-early-warnings")
			return m, m.Watch
		},
		"pg": func(t *testing.T) (kept, func(signatures.Signature, signatures.Version)) {
			d := dbtest.Open(t)
			exec(t, d, `INSERT INTO notification_channels (notification_channel_id, kind, name) VALUES ('ch-1', 'slack', '#ops-early-warnings')`)
			return NewPG(d), func(s signatures.Signature, v signatures.Version) { seed(t, d, s, v) }
		},
	}
}

func exec(t *testing.T, d *db.DB, sql string, args ...any) {
	t.Helper()
	if err := d.Do(context.Background(), func(q db.Querier) error { _, err := q.Exec(context.Background(), sql, args...); return err }); err != nil {
		t.Fatal(err)
	}
}

// seed writes a signature and its version as part A's repository would.
func seed(t *testing.T, d *db.DB, s signatures.Signature, v signatures.Version) {
	t.Helper()
	exec(t, d, `INSERT INTO signatures (signature_id, check_name, state, state_changed_at, created_at) VALUES ($1, $2, $3, now(), now())`, s.ID, s.Check, s.State)
	exec(t, d, `INSERT INTO signature_versions (signature_version_id, signature_id, version_number, title, detector, metric_name, during_change,
		hold_seconds, predicts, within_seconds, likelihood_percent, lead_time_text, severity, known_issue_key, created_at)
		VALUES ($1, $2, 1, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, now())`,
		v.ID, s.ID, v.Title, v.Detector, v.Metric, v.DuringChange, int(v.Hold/time.Second), v.Predicts, int(v.Within/time.Second), v.Likelihood, v.LeadTime, v.Severity, v.KnownIssue)
	exec(t, d, `UPDATE signatures SET live_signature_version_id = $2 WHERE signature_id = $1`, s.ID, v.ID)
	for i, o := range v.Outcomes {
		exec(t, d, `INSERT INTO signature_version_outcomes (signature_version_id, position, outcome_kind, outcome_query) VALUES ($1, $2, $3, $4)`, v.ID, i, o.Kind, o.Query)
	}
	for i, c := range v.Checks {
		exec(t, d, `INSERT INTO signature_version_checks (signature_version_id, position, check_text) VALUES ($1, $2, $3)`, v.ID, i, c)
	}
}

var (
	t0      = time.Date(2026, 12, 1, 14, 2, 0, 0, time.UTC)
	eighty  = 80
	fabSig  = signatures.Signature{ID: "0193a000-0000-7000-8000-000000000001", Check: "engine.fabric-drop", State: signatures.StateLive}
	fabVers = signatures.Version{ID: "0193a000-0000-7000-8000-000000000002", Title: "Fabric connection drop between executors",
		Detector: firetest.DetectorInvariantBreak, Metric: "fabric_connection_drops_total", DuringChange: signatures.DuringRecord, Hold: 30 * time.Minute,
		Predicts: "Loss of the executor", Within: 20 * time.Minute, Likelihood: &eighty, LeadTime: "10 to 15 minutes", Severity: "error",
		Outcomes: []signatures.Outcome{{Kind: firetest.OutcomeRestarted}, {Kind: firetest.OutcomeGone}},
		Checks:   []string{"The executor's node: network errors and drops", "Other executors on the same node"}}
)

func pod(name, node string) firetest.Object {
	return firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "analytics", Name: name, Node: node, WorkloadKind: "StatefulSet", WorkloadName: "executor"}
}

func firing(id, group string, obj firetest.Object, at time.Time) Firing {
	return Firing{ID: id, Group: group, Cluster: obj.Cluster, SignatureID: fabSig.ID, VersionID: fabVers.ID, Check: fabSig.Check, Severity: "error",
		Object: obj, Value: 3, Sentence: obj.Name + ": fabric_connection_drops_total rose by 3 at 14:02 UTC.", Raised: true,
		Began: at, Seen: at, HoldsUntil: at.Add(30 * time.Minute), OutcomeDue: at.Add(20 * time.Minute)}
}

// The ids of a test's firings: UUIDs, as alert_history keeps them.
const (
	idA = "0193a000-0000-7000-8000-00000000000a"
	idB = "0193a000-0000-7000-8000-00000000000b"
	idC = "0193a000-0000-7000-8000-00000000000c"
	idD = "0193a000-0000-7000-8000-00000000000d"
	idE = "0193a000-0000-7000-8000-00000000000e"
)

// A warning is its firings: its first and those that joined it, active
// until it is ended or its hold passes; recorded firings and pilots' end
// as they begin. Each store keeps them, lists them as of a moment, and
// says what each told and the version that fired.
func TestTheStoresKeepWarnings(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, watch := mk(t)
			watch(fabSig, fabVers)
			head := firing(idA, idA, pod("executor-3", "w-07"), t0)
			member := firing(idB, idA, pod("executor-4", "w-07"), t0.Add(30*time.Second))
			recorded := firing(idC, idC, pod("executor-5", "w-08"), t0.Add(-time.Hour))
			recorded.Raised, recorded.DuringChange, recorded.ChangeKind, recorded.ChangeWords = false, true, "rollout", "rollout of StatefulSet executor"
			ended := t0.Add(-time.Hour)
			recorded.Ended = &ended
			pilot := firing(idD, idD, pod("executor-6", "w-09"), t0)
			pilot.Raised, pilot.Pilot = false, true
			pilot.Ended = &t0
			if err := s.Add(ctx, []Firing{head, member, recorded, pilot}); err != nil {
				t.Fatal(err)
			}
			if err := s.Add(ctx, []Firing{firing(idE, "0193a000-0000-7000-8000-0000000000ff", pod("x", "y"), t0)}); err == nil {
				t.Fatal("a firing of a warning that is not kept was added")
			}
			if err := s.SetCase(ctx, idA, "C-52"); err != nil {
				t.Fatal(err)
			}
			if err := s.AddDeliveries(ctx, idA, []cards.Delivery{{ChannelID: "ch-1", At: t0.Add(9 * time.Second)}, {ChannelID: "ch-gone", At: t0, Error: "refused"}}); err != nil {
				t.Fatal(err)
			}
			// Recent: those active, and those begun or seen since.
			recent, err := s.Recent(ctx, "c1", t0.Add(-time.Minute))
			if err != nil || len(recent) != 3 {
				t.Fatalf("recent: %d %v", len(recent), err)
			}
			if open, err := s.Open(ctx); err != nil || len(open) != 2 {
				t.Fatalf("open: %d %v", len(open), err)
			}
			pending, err := s.Pending(ctx)
			if err != nil || len(pending) != 4 || len(pending[0].Outcomes) != 2 || pending[0].Outcomes[0].Kind != firetest.OutcomeRestarted {
				t.Fatalf("pending: %+v %v", pending, err)
			}
			// As of a minute later: one warning of two objects, and its
			// version, case and channels.
			q := Query{At: t0.Add(time.Minute)}
			list, err := s.Warnings(ctx, q)
			if err != nil || len(list) != 1 {
				t.Fatalf("warnings: %d %v", len(list), err)
			}
			w := list[0]
			if w.Head().ID != idA || len(w.Firings) != 2 || w.Firings[1].ID != idB || w.Head().Case != "C-52" {
				t.Fatalf("the warning: %+v", w.Firings)
			}
			if w.Version.Title != fabVers.Title || w.Version.Within != 20*time.Minute || len(w.Version.Checks) != 2 || len(w.Version.Outcomes) != 2 ||
				w.Version.Likelihood == nil || *w.Version.Likelihood != 80 || w.Signature.Check != "engine.fabric-drop" {
				t.Fatalf("the version: %+v %+v", w.Version, w.Signature)
			}
			if len(w.Told) != 2 || w.Told[0].ChannelID != "ch-1" || w.Told[0].Name != "#ops-early-warnings" || w.Told[1].Error != "refused" || w.Told[1].Name != "" {
				t.Fatalf("told: %+v", w.Told)
			}
			if w.Head().Object != pod("executor-3", "w-07") || w.Head().Value != 3 {
				t.Fatalf("the object: %+v", w.Head().Object)
			}
			// As of before the second joined, it is one object.
			if list, _ := s.Warnings(ctx, Query{At: t0.Add(10 * time.Second)}); len(list) != 1 || len(list[0].Firings) != 1 {
				t.Fatalf("as of before it grew: %+v", list)
			}
			// Another cluster's, none; recorded ones behind their flag.
			if list, _ := s.Warnings(ctx, Query{At: q.At, Clusters: []string{"c2"}}); len(list) != 0 {
				t.Fatal("another cluster lists this one's")
			}
			if list, _ := s.Warnings(ctx, Query{At: q.At, DuringChange: true}); len(list) != 2 || list[1].Head().ID != idC || list[1].State(q.At) != StateRecorded ||
				list[1].Head().ChangeWords != "rollout of StatefulSet executor" {
				t.Fatalf("with those during a change: %+v", list)
			}
			// Its hold: active at 29 minutes, gone at 30, whether or not a
			// look has ended it.
			if list, _ := s.Warnings(ctx, Query{At: t0.Add(29 * time.Minute)}); len(list) != 1 || list[0].State(t0.Add(29*time.Minute)) != StateWaiting {
				t.Fatal("not active at 29 minutes")
			}
			if list, _ := s.Warnings(ctx, Query{At: t0.Add(30*time.Minute + 30*time.Second)}); len(list) != 0 {
				t.Fatal("still active once its hold passed")
			}
			// A new firing on the same object extends the hold.
			if err := s.Touch(ctx, []Touch{{ID: idB, Seen: t0.Add(5 * time.Minute), HoldsUntil: t0.Add(35 * time.Minute)}}); err != nil {
				t.Fatal(err)
			}
			if list, _ := s.Warnings(ctx, Query{At: t0.Add(31 * time.Minute)}); len(list) != 1 {
				t.Fatal("the hold was not extended")
			}
			// Ended (acknowledged): every firing of it, once.
			if ok, err := s.End(ctx, idA, t0.Add(3*time.Minute), EndedAcknowledged); err != nil || !ok {
				t.Fatalf("end: %v %v", ok, err)
			}
			if ok, _ := s.End(ctx, idA, t0.Add(4*time.Minute), EndedHold); ok {
				t.Fatal("ended twice")
			}
			w, found, err := s.Warning(ctx, idB)
			if err != nil || !found || w.Head().ID != idA {
				t.Fatalf("by its second firing: %v %v", found, err)
			}
			for _, f := range w.Firings {
				if f.Ended == nil || !f.Ended.Equal(t0.Add(3*time.Minute)) || f.EndedReason != EndedAcknowledged {
					t.Fatalf("a firing of the ended warning: %+v", f)
				}
			}
			if st := w.State(t0.Add(3 * time.Minute)); st != StateAcknowledged {
				t.Fatalf("state %s", st)
			}
			if st := w.State(t0.Add(2 * time.Minute)); st != StateWaiting {
				t.Fatalf("state before it was acknowledged: %s", st)
			}
			if list, _ := s.Warnings(ctx, Query{At: t0.Add(5 * time.Minute)}); len(list) != 0 {
				t.Fatal("an acknowledged warning is still listed")
			}
			if list, _ := s.Warnings(ctx, Query{At: t0.Add(5 * time.Minute), Ended: true}); len(list) != 1 {
				t.Fatal("an ended warning is not listed with those ended")
			}
			if list, _ := s.Warnings(ctx, Query{At: t0.Add(25 * time.Hour), Ended: true}); len(list) != 0 {
				t.Fatal("a warning ended more than a day before is listed")
			}
			if _, found, err := s.Warning(ctx, "no-such-id"); found || err != nil {
				t.Fatalf("an id that is none: %v %v", found, err)
			}
			if _, found, err := s.Warning(ctx, "0193a000-0000-7000-8000-000000000999"); found || err != nil {
				t.Fatalf("an unknown id: %v %v", found, err)
			}
			// Pilots are never listed.
			if list, _ := s.Warnings(ctx, Query{At: t0, Ended: true, DuringChange: true}); len(list) != 2 {
				t.Fatalf("pilots listed: %d", len(list))
			}
		})
	}
}

// The warnings beside an anomaly (MX-45): those raised on its object, its
// workload or its node that were active at any moment from a little before
// its onset to its end, however long ago that was, each with all its
// firings and its state as it is now; never a recorded or a pilot's one.
func TestTheStoresFindTheWarningsBesideAnAnomaly(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, watch := mk(t)
			watch(fabSig, fabVers)
			id := func(n int) string { return fmt.Sprintf("0193a000-0000-7000-8000-0000000001%02d", n) }
			engine := pod("executor-3", "w-07")
			other := pod("coordinator-0", "w-09")
			other.WorkloadName = "coordinator"
			onNode := pod("coordinator-1", "w-07")
			onNode.WorkloadName = "coordinator"
			onset, over := t0, t0.Add(2*time.Hour)
			recorded := firing(id(5), id(5), engine, t0.Add(10*time.Minute))
			recorded.Raised, recorded.DuringChange, recorded.Ended = false, true, &recorded.Began
			pilot := firing(id(6), id(6), engine, t0.Add(10*time.Minute))
			pilot.Raised, pilot.Pilot, pilot.Ended = false, true, &pilot.Began
			list := []Firing{
				firing(id(1), id(1), engine, t0.Add(-50*time.Minute)), // its hold passed 20 minutes before the onset
				firing(id(2), id(2), engine, t0.Add(-70*time.Minute)), // 40 minutes before
				firing(id(3), id(3), other, t0.Add(30*time.Minute)),   // another object
				firing(id(4), id(4), onNode, t0.Add(40*time.Minute)),  // a pod of its node
				firing(id(7), id(7), engine, over.Add(time.Minute)),   // after it ended
				firing(id(8), id(8), other, over.Add(-2*time.Minute)), // its second object joins on the workload
				firing(id(9), id(8), engine, over.Add(-time.Minute)),  // the one that joined
				firing(id(10), id(8), onNode, over.Add(time.Minute)),  // and one after the span
				recorded, pilot,
			}
			if err := s.Add(ctx, list); err != nil {
				t.Fatal(err)
			}
			if _, err := s.End(ctx, id(4), t0.Add(45*time.Minute), EndedAcknowledged); err != nil {
				t.Fatal(err)
			}
			a := Anomaly{Cluster: "c1", Object: engine, Began: onset.Add(10 * time.Minute), Ended: &over, Finding: stats.Finding{Onset: onset}}
			// Asked 20 days later: the history keeps it.
			now := t0.Add(20 * 24 * time.Hour)
			got, err := s.Warnings(ctx, Beside(a, now))
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, w := range got {
				ids = append(ids, w.Head().ID)
			}
			if want := []string{id(8), id(4), id(1)}; !slices.Equal(ids, want) {
				t.Fatalf("beside it: %v, want %v", ids, want)
			}
			if len(got[0].Firings) != 3 || len(got[0].On(engine)) != 2 || got[1].State(now) != StateAcknowledged || got[2].State(now) != StateHeld {
				t.Errorf("not whole, or not as they are now: %d firings, %d on it, %s, %s", len(got[0].Firings), len(got[0].On(engine)), got[1].State(now), got[2].State(now))
			}
			// Another cluster's object of the same name has none.
			a.Cluster = "c2"
			if got, _ := s.Warnings(ctx, Beside(a, now)); len(got) != 0 {
				t.Errorf("another cluster's: %d", len(got))
			}
		})
	}
}

// A firing's result is given once and counted once on its version
// (decision 1; part A's Repo, which PG stands in for until the join).
func TestAResultIsGivenAndCountedOnce(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, watch := mk(t)
			watch(fabSig, fabVers)
			if err := s.Add(ctx, []Firing{firing(idA, idA, pod("executor-3", "w-07"), t0)}); err != nil {
				t.Fatal(err)
			}
			r := signatures.FiringResult{AlertHistoryID: idA, VersionID: fabVers.ID, Result: signatures.ResultFollowed, At: t0.Add(13 * time.Minute),
				OutcomeSeenKind: firetest.OutcomeRestarted, OutcomeSeenAt: t0.Add(12 * time.Minute)}
			for range 2 {
				if err := s.AddResult(ctx, r); err != nil {
					t.Fatal(err)
				}
			}
			r.Result = signatures.ResultNotFollowed
			if err := s.AddResult(ctx, r); err != nil {
				t.Fatal(err)
			}
			w, _, err := s.Warning(ctx, idA)
			if err != nil {
				t.Fatal(err)
			}
			f := w.Head()
			if f.Result != signatures.ResultFollowed || f.OutcomeSeenKind != firetest.OutcomeRestarted || f.OutcomeSeenAt == nil || !f.OutcomeSeenAt.Equal(t0.Add(12*time.Minute)) {
				t.Fatalf("the result: %+v", f)
			}
			if c := w.Version.Counts; c != (signatures.Counts{Followed: 1}) {
				t.Fatalf("the counts: %+v", c)
			}
			if p, _ := s.Pending(ctx); len(p) != 0 {
				t.Fatal("a firing with its result still waits")
			}
			if err := s.SetClusterStates(ctx, []signatures.ClusterState{{SignatureID: fabSig.ID, Cluster: "c1", State: signatures.ClusterNoSeries, Reason: "no such series", CheckedAt: t0}}); err != nil {
				t.Fatal(err)
			}
			if err := s.SetClusterStates(ctx, []signatures.ClusterState{{SignatureID: fabSig.ID, Cluster: "c1", State: signatures.ClusterEvaluated, CheckedAt: t0.Add(time.Minute)}}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
