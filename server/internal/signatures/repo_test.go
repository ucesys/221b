package signatures

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/firetest"
)

// Both stores keep the same promises; each test runs against each.
func stores() map[string]func(t *testing.T) Store {
	return map[string]func(t *testing.T) Store{
		"memory": func(*testing.T) Store { return NewMemory() },
		"pg":     func(t *testing.T) Store { return NewPG(dbtest.Open(t)) },
	}
}

var t0 = time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)

// testChannels are the notification channels the tests' signatures name.
var testChannels = []Channel{{ID: "ch-1", Name: "early-warnings", Kind: "slack"}, {ID: "ch-2", Name: "Pager", Kind: "webhook"}, {ID: "ch-3", Name: "twin", Kind: "teams"}, {ID: "ch-4", Name: "twin", Kind: "teams"}}

// withChannels gives the store the test's notification channels, as
// Settings › Notifications keeps them.
func withChannels(t *testing.T, st Store) {
	t.Helper()
	switch s := st.(type) {
	case *Memory:
		s.SetChannels(testChannels)
	case *PG:
		for i, c := range testChannels {
			if err := s.d.Do(context.Background(), func(q db.Querier) error {
				_, err := q.Exec(context.Background(), `INSERT INTO notification_channels (notification_channel_id, position, kind, name) VALUES ($1, $2, $3, $4)`, c.ID, i, c.Kind, c.Name)
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// addFiring records a firing as Lestrade does: its row of alert_history
// of kind early-warning, and its row of signature_firings.
func addFiring(t *testing.T, st Store, f Firing) {
	t.Helper()
	if f.GroupID == "" {
		f.GroupID = f.AlertHistoryID
	}
	switch s := st.(type) {
	case *Memory:
		s.AddFiring(f)
	case *PG:
		if err := s.d.Tx(context.Background(), func(tx pgx.Tx) error {
			ctx := context.Background()
			if _, err := tx.Exec(ctx, `INSERT INTO alert_history (alert_history_id, cluster_id, alert_kind, object_kind, object_namespace, object_name, severity, began_at, ended_at, seen_at)
				VALUES ($1, $2, $3, $4, $5, $6, 'error', $7, $8, $7)`, f.AlertHistoryID, f.Cluster, AlertKind, f.ObjectKind, f.Namespace, f.Name, f.Began, f.Ended); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO signature_firings (alert_history_id, signature_id, signature_version_id, group_alert_history_id, is_pilot, is_raised,
				fired_value, node_name, is_during_change, change_kind, holds_until, outcome_due_at, result, case_key)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
				f.AlertHistoryID, f.SignatureID, f.VersionID, f.GroupID, f.Pilot, f.Raised, f.Value, f.Node, f.DuringChange, f.ChangeKind, f.HoldsUntil, f.OutcomeDueAt, f.Result, f.CaseKey)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// fabric is the design's signature, by f, in draft.
func fabric(t *testing.T) (Signature, Version) {
	t.Helper()
	v, errs := Parse(designForm)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	v.CreatedAt, v.CreatedBy = t0, "ada@example.com"
	return Signature{Check: v.Check, State: StateDraft, Origin: v.Origin, StateChangedAt: t0, StateChangedBy: "ada@example.com", CreatedAt: t0, CreatedBy: "ada@example.com"}, v
}

// A signature is made with its first version, every field kept as a
// column and its channels resolved by name; a new version is numbered
// after it; a check name is one signature's, and a channel that is none
// is refused with nothing saved.
func TestCreateAndVersions(t *testing.T) {
	for name, open := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			withChannels(t, st)
			sig, v := fabric(t)
			v.Channels = []string{"early-warnings", "pager", "ch-2"}
			e, err := st.Create(ctx, sig, v)
			if err != nil {
				t.Fatal(err)
			}
			got := e.Newest()
			if e.Signature.ID == "" || e.Signature.Check != "engine.fabric-drop" || e.Signature.State != StateDraft || e.Signature.LiveVersionID != "" || got.Number != 1 || got.SignatureID != e.Signature.ID {
				t.Fatalf("made: %+v", e)
			}
			want := v
			want.ID, want.SignatureID, want.Number, want.Channels, want.Origin, want.OriginCase = got.ID, e.Signature.ID, 1, []string{"ch-1", "ch-2"}, "", ""
			if !reflect.DeepEqual(got, want) {
				t.Errorf("kept\n%+v\nwant\n%+v", got, want)
			}
			if again, err := st.Get(ctx, e.Signature.ID); err != nil || !reflect.DeepEqual(again, e) {
				t.Errorf("read again: %v\n%+v\n%+v", err, again, e)
			}

			// The check name is taken; a channel that is no channel's is refused.
			var taken *CheckTakenError
			if _, err := st.Create(ctx, sig, v); !errors.As(err, &taken) || taken.ID != e.Signature.ID {
				t.Errorf("a second engine.fabric-drop: %v", err)
			}
			other := sig
			other.Check, v.Check = "engine.other", "engine.other"
			v.Channels = []string{"early-warnings", "nowhere"}
			var unknown *UnknownChannelError
			if _, err := st.Create(ctx, other, v); !errors.As(err, &unknown) || !reflect.DeepEqual(unknown.Names, []string{"nowhere"}) {
				t.Errorf("an unknown channel: %v", err)
			}
			v.Channels = []string{"twin"}
			var ambiguous *AmbiguousChannelError
			if _, err := st.Create(ctx, other, v); !errors.As(err, &ambiguous) || ambiguous.Name != "twin" || len(ambiguous.IDs) != 2 {
				t.Errorf("a name two channels have: %v", err)
			}
			if list, err := st.List(ctx); err != nil || len(list) != 1 {
				t.Errorf("a refused signature was kept: %v %d", err, len(list))
			}

			// A new version: numbered 2, its own lists, none of version 1's.
			v2 := v
			v2.Check, v2.Title, v2.Channels, v2.Checks, v2.Outcomes, v2.Likelihood = "engine.fabric-drop", "Fabric drop", nil, []string{"Only this"}, []Outcome{{Kind: firetest.OutcomeQuery, Query: "up == 0"}}, nil
			e, err = st.AddVersion(ctx, e.Signature.ID, v2)
			if err != nil {
				t.Fatal(err)
			}
			if len(e.Versions) != 2 || e.Newest().Number != 2 || e.Newest().Title != "Fabric drop" || len(e.Newest().Channels) != 0 || e.Newest().Likelihood != nil ||
				!reflect.DeepEqual(e.Newest().Outcomes, v2.Outcomes) || !reflect.DeepEqual(e.Versions[0].Channels, []string{"ch-1", "ch-2"}) {
				t.Errorf("version 2: %+v", e.Versions)
			}
			v2.Channels = []string{"nowhere"}
			if _, err := st.AddVersion(ctx, e.Signature.ID, v2); !errors.As(err, &unknown) {
				t.Errorf("version 3 with an unknown channel: %v", err)
			}
			if _, err := st.AddVersion(ctx, db.NewID(), v2); !errors.Is(err, ErrNotFound) {
				t.Errorf("a version of nothing: %v", err)
			}
			if _, err := st.Get(ctx, "not-an-id"); !errors.Is(err, ErrNotFound) {
				t.Errorf("not an id: %v", err)
			}
		})
	}
}

// A change of state is decided on the signature as it is, and puts a
// version in effect that must be the signature's own.
func TestChangeState(t *testing.T) {
	for name, open := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			sig, v := fabric(t)
			v.Channels = nil
			a, err := st.Create(ctx, sig, v)
			if err != nil {
				t.Fatal(err)
			}
			sig.Check, v.Check = "engine.b", "engine.b"
			b, err := st.Create(ctx, sig, v)
			if err != nil {
				t.Fatal(err)
			}
			at := t0.Add(time.Hour)
			e, c, err := st.ChangeState(ctx, a.Signature.ID, func(e Entry) (StateChange, error) { return Decide(e, StatePilot, "", at, "ada@example.com") })
			if err != nil {
				t.Fatal(err)
			}
			if c.From != StateDraft || c.To != StatePilot || e.Signature.State != StatePilot || e.Signature.LiveVersionID != a.Newest().ID || !e.Signature.StateChangedAt.Equal(at) || e.Signature.StateChangedBy != "ada@example.com" {
				t.Errorf("to pilot: %+v %+v", c, e.Signature)
			}
			// Another signature's version is refused, and nothing changes.
			if _, _, err := st.ChangeState(ctx, a.Signature.ID, func(Entry) (StateChange, error) {
				return StateChange{From: StatePilot, To: StateLive, VersionID: b.Newest().ID, At: at}, nil
			}); err == nil {
				t.Error("another signature's version was put in effect")
			}
			// A refusal changes nothing either.
			if _, _, err := st.ChangeState(ctx, a.Signature.ID, func(e Entry) (StateChange, error) { return Decide(e, StateLive, "", at, "x") }); err != nil {
				t.Fatalf("pilot to live: %v", err)
			}
			_, _, err = st.ChangeState(ctx, a.Signature.ID, func(e Entry) (StateChange, error) { return Decide(e, StateTest, "", at, "x") })
			var se *StateError
			if !errors.As(err, &se) {
				t.Errorf("to test with no backtest: %v", err)
			}
			if e, _ := st.Get(ctx, a.Signature.ID); e.Signature.State != StateLive {
				t.Errorf("after a refusal: %+v", e.Signature)
			}
			if _, _, err := st.ChangeState(ctx, db.NewID(), func(e Entry) (StateChange, error) { return Decide(e, StateLive, "x", at, "x") }); !errors.Is(err, ErrNotFound) {
				t.Errorf("nothing's state: %v", err)
			}
			w, err := st.Watched(ctx)
			if err != nil || len(w) != 1 || w[0].Signature.Check != "engine.fabric-drop" || w[0].Version.ID != a.Newest().ID || w[0].Version.Check != "engine.fabric-drop" {
				t.Errorf("watched: %v %+v", err, w)
			}
		})
	}
}

// A firing's result is given once and counted on its version in the same
// step, a second call changes nothing; a pilot's firing is scored like a
// live one's (MX-19, MX-20, decision 1). The median warning and the last
// firing come from the firings still kept.
func TestAResultIsCountedOnce(t *testing.T) {
	for name, open := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			sig, v := fabric(t)
			v.Channels = nil
			e, err := st.Create(ctx, sig, v)
			if err != nil {
				t.Fatal(err)
			}
			e, _, err = st.ChangeState(ctx, e.Signature.ID, func(e Entry) (StateChange, error) { return Decide(e, StatePilot, "", t0, "ada") })
			if err != nil {
				t.Fatal(err)
			}
			sid, vid := e.Signature.ID, e.Signature.LiveVersionID
			ids := []string{db.NewID(), db.NewID(), db.NewID(), db.NewID()}
			for i, id := range ids {
				began := t0.Add(time.Duration(i) * time.Hour)
				addFiring(t, st, Firing{AlertHistoryID: id, SignatureID: sid, VersionID: vid, Cluster: "c1", ObjectKind: "Pod", Namespace: "analytics", Name: "executor-1",
					Began: began, Pilot: true, HoldsUntil: began.Add(30 * time.Minute), OutcomeDueAt: began.Add(20 * time.Minute)})
			}
			give := func(id, result string, seen time.Time) error {
				return st.AddResult(ctx, FiringResult{AlertHistoryID: id, VersionID: vid, Result: result, At: t0.Add(5 * time.Hour), OutcomeSeenKind: "restarted", OutcomeSeenAt: seen})
			}
			for _, r := range []struct {
				id, result string
				seen       time.Time
			}{
				{ids[0], ResultFollowed, t0.Add(9 * time.Minute)},
				{ids[0], ResultNotFollowed, time.Time{}}, // given already: nothing changes
				{ids[1], ResultFollowed, t0.Add(time.Hour + 13*time.Minute)},
				{ids[1], ResultFollowed, t0.Add(time.Hour + 13*time.Minute)},
				{ids[2], ResultPrevented, time.Time{}},
				{ids[3], ResultDuringChange, time.Time{}},
			} {
				if err := give(r.id, r.result, r.seen); err != nil {
					t.Fatal(err)
				}
			}
			if err := give(db.NewID(), ResultFollowed, time.Time{}); !errors.Is(err, ErrNoFiring) {
				t.Errorf("a firing not kept: %v", err)
			}
			if err := give(ids[0], "maybe", time.Time{}); err == nil {
				t.Error("a result that is none")
			}
			e, err = st.Get(ctx, sid)
			if err != nil {
				t.Fatal(err)
			}
			if got := e.Newest().Counts; got != (Counts{Followed: 2, Prevented: 1, DuringChange: 1}) {
				t.Errorf("counts: %+v", got)
			}
			if e.Leads != 2 || e.MedianLead != 11*time.Minute || e.LastFired == nil || !e.LastFired.Equal(t0.Add(3*time.Hour)) {
				t.Errorf("median %s of %d, last %v", e.MedianLead, e.Leads, e.LastFired)
			}
			list, err := st.Firings(ctx, sid, 0)
			if err != nil || len(list) != 4 {
				t.Fatalf("firings: %v %d", err, len(list))
			}
			f := list[3]
			if f.AlertHistoryID != ids[0] || f.Result != ResultFollowed || f.OutcomeSeenKind != "restarted" || f.OutcomeSeenAt == nil || !f.OutcomeSeenAt.Equal(t0.Add(9*time.Minute)) ||
				f.ResultAt == nil || !f.Pilot || f.VersionNumber != 1 || f.Namespace != "analytics" || f.GroupID != ids[0] || f.Cluster != "c1" {
				t.Errorf("the first firing: %+v", f)
			}
			if list[0].AlertHistoryID != ids[3] || list[0].Result != ResultDuringChange {
				t.Errorf("newest first: %+v", list[0])
			}
			if list, _ := st.Firings(ctx, sid, 2); len(list) != 2 {
				t.Errorf("a limit of 2: %d", len(list))
			}
		})
	}
}

// Each signature's state on each cluster is kept, replaced by the next
// look's; a backtest is recorded as it starts and as it ends.
func TestClusterStatesAndBacktests(t *testing.T) {
	for name, open := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			sig, v := fabric(t)
			v.Channels = nil
			e, err := st.Create(ctx, sig, v)
			if err != nil {
				t.Fatal(err)
			}
			id := e.Signature.ID
			if err := st.SetClusterStates(ctx, []ClusterState{{SignatureID: id, Cluster: "c2", State: ClusterNoSeries, Reason: "no series", CheckedAt: t0}, {SignatureID: id, Cluster: "c1", State: ClusterEvaluated, CheckedAt: t0}}); err != nil {
				t.Fatal(err)
			}
			if err := st.SetClusterStates(ctx, []ClusterState{{SignatureID: id, Cluster: "c2", State: ClusterNoObject, Reason: "nothing it applies to", CheckedAt: t0.Add(time.Minute)}}); err != nil {
				t.Fatal(err)
			}
			e, _ = st.Get(ctx, id)
			want := []ClusterState{{SignatureID: id, Cluster: "c1", State: ClusterEvaluated, CheckedAt: t0}, {SignatureID: id, Cluster: "c2", State: ClusterNoObject, Reason: "nothing it applies to", CheckedAt: t0.Add(time.Minute)}}
			if !reflect.DeepEqual(e.ClusterStates, want) {
				t.Errorf("states: %+v", e.ClusterStates)
			}

			b1, err := st.StartBacktest(ctx, Backtest{VersionID: e.Newest().ID, Cluster: "c1", From: t0.Add(-15 * 24 * time.Hour), To: t0, StartedAt: t0, StartedBy: "ada"})
			if err != nil || b1.ID == "" || b1.State != BacktestRunning {
				t.Fatalf("started: %v %+v", err, b1)
			}
			b2, _ := st.StartBacktest(ctx, Backtest{VersionID: e.Newest().ID, Cluster: "c2", From: t0.Add(-time.Hour), To: t0.Add(time.Minute), StartedAt: t0.Add(time.Minute), StartedBy: "ada"})
			end := t0.Add(2 * time.Minute)
			b1.State, b1.Fired, b1.DuringChange, b1.Followed, b1.MedianLead, b1.EndedAt = BacktestDone, 6, 1, 4, 11*time.Minute, &end
			if err := st.EndBacktest(ctx, b1); err != nil {
				t.Fatal(err)
			}
			b2.State, b2.Error, b2.EndedAt = BacktestTooLittle, "the store holds 1 hour", &end
			if err := st.EndBacktest(ctx, b2); err != nil {
				t.Fatal(err)
			}
			e, _ = st.Get(ctx, id)
			if len(e.Backtests) != 2 || e.Backtests[0].ID != b2.ID || e.Backtests[1].ID != b1.ID {
				t.Fatalf("backtests: %+v", e.Backtests)
			}
			got := e.Backtests[1]
			if got.VersionNumber != 1 || got.State != BacktestDone || got.Fired != 6 || got.DuringChange != 1 || got.Followed != 4 || got.MedianLead != 11*time.Minute ||
				got.EndedAt == nil || !got.EndedAt.Equal(end) || !got.From.Equal(t0.Add(-15*24*time.Hour)) || got.Cluster != "c1" || got.StartedBy != "ada" || !got.Finished() {
				t.Errorf("done: %+v", got)
			}
			if e.Backtests[0].State != BacktestTooLittle || e.Backtests[0].Error != "the store holds 1 hour" || !e.Backtests[0].Finished() {
				t.Errorf("too little: %+v", e.Backtests[0])
			}
		})
	}
}

// The built-in signature is made once, live, with its version in effect,
// whatever the starts; and a channel named by a signature in pilot or
// live is known by those.
func TestBuiltinAndNaming(t *testing.T) {
	for name, open := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			withChannels(t, st)
			svc := New(Options{Store: st, Now: func() time.Time { return t0 }})
			for range 3 {
				if err := svc.EnsureBuiltin(ctx); err != nil {
					t.Fatal(err)
				}
			}
			list, err := st.List(ctx)
			// target.not-scraped, and M3's built-ins in Pilot (decision 31).
			if err != nil || len(list) != 1+len(builtinCases) {
				t.Fatalf("list: %v %+v", err, list)
			}
			i := slices.IndexFunc(list, func(e Entry) bool { return e.Signature.Check == firetest.TargetNotScraped })
			if i < 0 {
				t.Fatalf("no %s: %+v", firetest.TargetNotScraped, list)
			}
			b := list[i]
			if b.Signature.Check != firetest.TargetNotScraped || b.Signature.Origin != OriginBuiltin || b.Signature.State != StateLive || b.Signature.LiveVersionID != b.Newest().ID || b.Newest().Detector != firetest.DetectorTargetNotScraped {
				t.Errorf("built in: %+v", b)
			}
			for _, e := range list {
				if e.Signature.Check != firetest.TargetNotScraped && (e.Signature.State != StatePilot || e.Newest().FiresAfter == 0 || e.Signature.LiveVersionID != e.Newest().ID) {
					t.Errorf("an M3 built-in: %+v %+v", e.Signature, e.Newest())
				}
			}
			w, _ := st.Watched(ctx)
			if len(w) != len(list) || !slices.ContainsFunc(w, func(x Watched) bool { return x.Signature.Check == firetest.TargetNotScraped }) {
				t.Errorf("watched: %+v", w)
			}
			// A retired built-in signature stays retired.
			if _, _, err := svc.SetState(ctx, b.Signature.ID, StateRetired, "", "ada"); err != nil {
				t.Fatal(err)
			}
			if err := svc.EnsureBuiltin(ctx); err != nil {
				t.Fatal(err)
			}
			if e, _ := st.Get(ctx, b.Signature.ID); e.Signature.State != StateRetired {
				t.Errorf("made live again: %+v", e.Signature)
			}

			sig, v := fabric(t)
			e, err := st.Create(ctx, sig, v)
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := st.Naming(ctx, "ch-1"); len(got) != 0 {
				t.Errorf("a draft names it: %v", got)
			}
			if _, _, err := svc.SetState(ctx, e.Signature.ID, StatePilot, "", "ada"); err != nil {
				t.Fatal(err)
			}
			if got, _ := st.Naming(ctx, "ch-1"); !reflect.DeepEqual(got, []string{"engine.fabric-drop"}) {
				t.Errorf("a pilot names it: %v", got)
			}
			if got, _ := st.Naming(ctx, "ch-2"); len(got) != 0 {
				t.Errorf("ch-2: %v", got)
			}
			if got, _ := st.Channels(ctx); len(got) != 4 || got[0] != testChannels[0] {
				t.Errorf("channels: %+v", got)
			}
		})
	}
}
