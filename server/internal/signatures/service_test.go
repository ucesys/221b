package signatures

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
)

// entryIn is a signature in a state, with n versions, the newest in
// effect when inEffect, and a finished backtest of the newest when tested.
func entryIn(state string, n int, inEffect, tested bool) Entry {
	e := Entry{Signature: Signature{ID: "s", Check: "engine.x", State: state}}
	for i := 1; i <= n; i++ {
		e.Versions = append(e.Versions, Version{ID: "v" + string(rune('0'+i)), Number: i})
	}
	if n > 1 {
		e.Signature.LiveVersionID = "v1"
	}
	if inEffect {
		e.Signature.LiveVersionID = e.Newest().ID
	}
	if tested {
		e.Backtests = []Backtest{{VersionID: e.Newest().ID, State: BacktestDone}}
	}
	return e
}

// The states and their refusals (MX-19, decision 8): Draft, Test, Pilot,
// Live and Retired, a reason to go live untested, and the newest version
// put in effect.
func TestTheStatesAndTheirRefusals(t *testing.T) {
	for _, c := range []struct {
		name     string
		e        Entry
		to       string
		reason   string
		refused  string
		inEffect string
	}{
		{"draft to test, untested", entryIn(StateDraft, 1, false, false), StateTest, "", "no backtest", ""},
		{"draft to test, tested", entryIn(StateDraft, 1, false, true), StateTest, "", "", ""},
		{"a failed backtest is no test", func() Entry {
			e := entryIn(StateDraft, 1, false, false)
			e.Backtests = []Backtest{{VersionID: "v1", State: BacktestFailed}}
			return e
		}(), StateTest, "", "no backtest", ""},
		{"too little history is a test", func() Entry {
			e := entryIn(StateDraft, 1, false, false)
			e.Backtests = []Backtest{{VersionID: "v1", State: BacktestTooLittle}}
			return e
		}(), StateTest, "", "", ""},
		{"an older version's backtest is not the newest's", func() Entry {
			e := entryIn(StateDraft, 2, false, false)
			e.Backtests = []Backtest{{VersionID: "v1", State: BacktestDone}}
			return e
		}(), StateTest, "", "version 2 has no backtest", ""},
		{"draft to pilot", entryIn(StateDraft, 1, false, false), StatePilot, "", "", "v1"},
		{"test to pilot", entryIn(StateTest, 1, false, true), StatePilot, "", "", "v1"},
		{"pilot to live", entryIn(StatePilot, 1, true, false), StateLive, "", "", "v1"},
		{"draft straight to live, no reason", entryIn(StateDraft, 1, false, false), StateLive, "  ", "needs a reason", ""},
		{"draft straight to live, with a reason", entryIn(StateDraft, 1, false, false), StateLive, "known for years", "", "v1"},
		{"test straight to live, no reason", entryIn(StateTest, 1, false, true), StateLive, "", "needs a reason", ""},
		{"test straight to live, with a reason", entryIn(StateTest, 1, false, true), StateLive, "the backtest says so", "", "v1"},
		{"pilot to live with a newer version, no reason", entryIn(StatePilot, 2, false, false), StateLive, "", "needs a reason, which is recorded: version 2 has not been in Pilot", ""},
		{"pilot to live with a newer version, a reason", entryIn(StatePilot, 2, false, false), StateLive, "a typo", "", "v2"},
		{"live to live, nothing newer", entryIn(StateLive, 1, true, false), StateLive, "x", "in Live already", ""},
		{"live to live with a newer version", entryIn(StateLive, 2, false, false), StateLive, "a better hold", "", "v2"},
		{"pilot again with a newer version", entryIn(StatePilot, 2, false, false), StatePilot, "", "", "v2"},
		{"pilot again, nothing newer", entryIn(StatePilot, 1, true, false), StatePilot, "", "in Pilot already", ""},
		{"live back to pilot", entryIn(StateLive, 1, true, false), StatePilot, "", "", "v1"},
		{"draft again", entryIn(StateDraft, 1, false, false), StateDraft, "", "in Draft already", ""},
		{"live to draft", entryIn(StateLive, 1, true, false), StateDraft, "", "", ""},
		{"retire from draft", entryIn(StateDraft, 1, false, false), StateRetired, "", "", ""},
		{"retire from live", entryIn(StateLive, 1, true, false), StateRetired, "noisy", "", ""},
		{"retired again", entryIn(StateRetired, 1, true, false), StateRetired, "", "goes back to Draft first", ""},
		{"retired to live", entryIn(StateRetired, 1, true, false), StateLive, "x", "goes back to Draft first", ""},
		{"retired to draft", entryIn(StateRetired, 1, true, false), StateDraft, "", "", ""},
		{"no such state", entryIn(StateDraft, 1, false, false), "on", "", "is not a state", ""},
		{"a long reason", entryIn(StateDraft, 1, false, false), StateLive, strings.Repeat("x", MaxReason+1), "longer than", ""},
	} {
		got, err := Decide(c.e, c.to, c.reason, t0, "ada")
		if c.refused != "" {
			var se *StateError
			if !errors.As(err, &se) || !strings.Contains(se.Message, c.refused) {
				t.Errorf("%s: %v, want refused with %q", c.name, err, c.refused)
			}
			if se != nil && se.NeedsReason != strings.Contains(c.refused, "reason") {
				t.Errorf("%s: NeedsReason %v", c.name, se.NeedsReason)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got.From != c.e.Signature.State || got.To != c.to || got.VersionID != c.inEffect || got.Reason != strings.TrimSpace(c.reason) || got.By != "ada" || !got.At.Equal(t0) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

// Making and saving: the form's errors, a channel that is no channel's on
// notify's line, a new id refused on an existing signature, and a
// built-in signature made only by the console.
func TestCreateAndSaveFromTheForm(t *testing.T) {
	ctx := context.Background()
	st := NewMemory()
	withChannels(t, st)
	svc := New(Options{Store: st, Now: func() time.Time { return t0 }})
	var fe *FormError
	if _, err := svc.Create(ctx, "", without("within"), "ada"); !errors.As(err, &fe) || len(fe.Fields) != 1 || fe.Fields[0].Field != "within" {
		t.Errorf("a field missing: %v", err)
	}
	if _, err := svc.Create(ctx, "", strings.Replace(designForm, "notify: early-warnings ", "notify: nowhere ", 1), "ada"); !errors.As(err, &fe) || fe.Fields[0].Field != "notify" || fe.Fields[0].Line != 15 {
		t.Errorf("an unknown channel: %v", err)
	}
	// Channel names are not unique: a name two channels have is refused,
	// named, on notify's line.
	if _, err := svc.Create(ctx, "", strings.Replace(designForm, "notify: early-warnings ", "notify: twin ", 1), "ada"); !errors.As(err, &fe) || fe.Fields[0].Field != "notify" || fe.Fields[0].Line != 15 || !strings.Contains(fe.Fields[0].Message, `2 notification channels are called "twin"`) {
		t.Errorf("a name two channels have: %v", err)
	}
	if v, errs := Parse(BuiltinTargetForm); len(errs) > 0 || v.Detector != firetest.DetectorTargetNotScraped || v.Metric != "" || v.Origin != OriginBuiltin || v.Hold != 30*time.Minute {
		t.Errorf("the built-in form: %+v %+v", v, errs)
	}
	if _, err := svc.Create(ctx, "", BuiltinTargetForm, "ada"); !errors.As(err, &fe) || fe.Fields[0].Field != "source" {
		t.Errorf("a built-in one by a person: %v", err)
	}
	e, err := svc.Create(ctx, "", strings.Replace(designForm, "source: operator ", "source: mined from C-41 ", 1), "ada")
	if err != nil {
		t.Fatal(err)
	}
	if e.Signature.State != StateDraft || e.Signature.Origin != OriginSuggested || e.Signature.OriginCase != "C-41" || e.Signature.CreatedBy != "ada" || e.Newest().CreatedBy != "ada" || e.Newest().Channels[0] != "ch-1" {
		t.Errorf("made: %+v", e)
	}
	var taken *CheckTakenError
	if _, err := svc.Create(ctx, "", designForm, "ada"); !errors.As(err, &taken) {
		t.Errorf("made twice: %v", err)
	}
	if _, err := svc.Save(ctx, e.Signature.ID, strings.Replace(designForm, "id: engine.fabric-drop", "id: engine.other", 1), "abe"); !errors.As(err, &fe) || fe.Fields[0].Field != "id" || fe.Fields[0].Line != 1 {
		t.Errorf("a new id: %v", err)
	}
	e, err = svc.Save(ctx, e.Signature.ID, strings.Replace(designForm, "hold: 30m", "hold: 45m", 1), "abe")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Versions) != 2 || e.Newest().Hold != 45*time.Minute || e.Newest().CreatedBy != "abe" || e.Signature.State != StateDraft || e.Signature.Origin != OriginSuggested {
		t.Errorf("saved: %+v", e)
	}
	// Saving a live signature keeps its state and the version in effect.
	e, _, err = svc.SetState(ctx, e.Signature.ID, StateLive, "known", "ada")
	if err != nil {
		t.Fatal(err)
	}
	e, err = svc.Save(ctx, e.Signature.ID, strings.Replace(designForm, "hold: 30m", "hold: 1h", 1), "abe")
	if err != nil {
		t.Fatal(err)
	}
	if e.Signature.State != StateLive || e.Signature.LiveVersionID != e.Versions[1].ID || e.Newest().Number != 3 {
		t.Errorf("a live one saved: %+v", e.Signature)
	}
	if _, err := svc.Save(ctx, "nope", designForm, "abe"); !errors.Is(err, ErrNotFound) {
		t.Errorf("nothing saved: %v", err)
	}
}

// fakeBacktest stands for firetest.Backtest until part B is joined: it
// answers what it is set to, and records what it was asked.
type fakeBacktest struct {
	mu     sync.Mutex
	result firetest.Result
	err    error
	block  chan struct{}
	asked  []firetest.Spec
	within time.Duration
	from   time.Time
	to     time.Time
	scrape time.Duration
}

func (f *fakeBacktest) run(ctx context.Context, q firetest.Querier, spec firetest.Spec, o firetest.Outcomes, within time.Duration, from, to time.Time, scrape time.Duration) (firetest.Result, error) {
	if _, ok := q.(nopQuerier); !ok {
		return firetest.Result{}, errors.New("not the bound querier")
	}
	if _, ok := o.(noOutcomes); !ok {
		return firetest.Result{}, errors.New("not the outcomes")
	}
	f.mu.Lock()
	f.asked, f.within, f.from, f.to, f.scrape = append(f.asked, spec), within, from, to, scrape
	block := f.block
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return firetest.Result{}, ctx.Err()
		}
	}
	return f.result, f.err
}

type noOutcomes struct{}

func (noOutcomes) Seen(context.Context, string, firetest.Object, []firetest.OutcomeSpec, time.Time, time.Time) (firetest.Seen, bool, error) {
	return firetest.Seen{}, false, nil
}

type nopQuerier struct{}

func (nopQuerier) Query(context.Context, string, time.Time) (metrics.Result, error) {
	return metrics.Result{}, nil
}
func (nopQuerier) QueryRange(context.Context, string, metrics.Range) (metrics.Result, error) {
	return metrics.Result{}, nil
}

// A backtest replays the newest version over all the store keeps, through
// part B's Backtest, and keeps its four numbers; too little history, a
// failure and a cluster that cannot be replayed are said so.
func TestABacktestKeepsItsFourNumbers(t *testing.T) {
	ctx := context.Background()
	st := NewMemory()
	fake := &fakeBacktest{result: firetest.Result{Fired: 6, DuringChange: 1, Followed: 4, MedianLead: 11*time.Minute + 400*time.Millisecond}}
	reach := func(_ context.Context, cluster string) (Reach, error) {
		switch cluster {
		case "c1":
			return Reach{Scrape: 30 * time.Second, Keeps: 15 * 24 * time.Hour}, nil
		case "young":
			return Reach{Scrape: 30 * time.Second}, nil
		}
		return Reach{}, errors.New("the cluster has no metrics source")
	}
	bind := func(*metrics.Client, metrics.Scoper) firetest.Querier { return nopQuerier{} }
	outcomes := func(q firetest.Querier, scrape time.Duration) firetest.Outcomes {
		if _, ok := q.(nopQuerier); !ok || scrape != 30*time.Second {
			return nil
		}
		return noOutcomes{}
	}
	now := t0
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	if _, _, err := New(Options{Store: st, Now: clock}).StartBacktest(ctx, "x", "c1", "ada"); !errors.Is(err, ErrNoBacktest) {
		t.Errorf("no backtest here: %v", err)
	}
	if New(Options{Store: st, Backtest: fake.run, Bind: bind, Reach: reach}).CanBacktest() {
		t.Error("a backtest with no outcomes")
	}
	svc := New(Options{Store: st, Now: clock, Backtest: fake.run, Bind: bind, Outcomes: outcomes, BacktestTimeout: time.Minute})
	if svc.CanBacktest() {
		t.Error("a backtest with nothing to reach the store")
	}
	svc.SetReach(reach)
	svc.SetReach(func(context.Context, string) (Reach, error) { return Reach{}, errors.New("set twice") })
	e, err := svc.Create(ctx, "", strings.Replace(designForm, "notify: early-warnings ", "", 1), "ada")
	if err != nil {
		t.Fatal(err)
	}
	b, v, err := svc.StartBacktest(ctx, e.Signature.ID, "c1", "ada")
	if err != nil || b.State != BacktestRunning || v.Number != 1 || !b.From.Equal(t0.Add(-15*24*time.Hour)) || !b.To.Equal(t0) {
		t.Fatalf("started: %v %+v", err, b)
	}
	svc.Wait()
	e, _ = st.Get(ctx, e.Signature.ID)
	got := e.Backtests[0]
	if got.State != BacktestDone || got.Fired != 6 || got.DuringChange != 1 || got.Followed != 4 || got.MedianLead != 11*time.Minute || got.EndedAt == nil {
		t.Errorf("done: %+v", got)
	}
	if fake.within != 20*time.Minute || fake.scrape != 30*time.Second || fake.asked[0].Metric != "fabric_connection_drops_total" || len(fake.asked[0].Outcomes) != 2 || fake.asked[0].AppliesKind != "StatefulSet" {
		t.Errorf("asked: %+v %s %s", fake.asked, fake.within, fake.scrape)
	}
	// Now it may go to Test.
	if _, _, err := svc.SetState(ctx, e.Signature.ID, StateTest, "", "ada"); err != nil {
		t.Errorf("to test: %v", err)
	}

	var be *BacktestError
	for cluster, want := range map[string]string{"elsewhere": "no metrics source", "young": "test its metrics source"} {
		if _, _, err := svc.StartBacktest(ctx, e.Signature.ID, cluster, "ada"); !errors.As(err, &be) || !strings.Contains(be.Message, want) {
			t.Errorf("%s: %v", cluster, err)
		}
	}
	fake.mu.Lock()
	fake.result = firetest.Result{TooLittle: true, Reason: "the store holds 2 hours of history"}
	fake.mu.Unlock()
	if _, _, err := svc.StartBacktest(ctx, e.Signature.ID, "c1", "ada"); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	e, _ = st.Get(ctx, e.Signature.ID)
	if got := e.Backtests[0]; got.State != BacktestTooLittle || got.Error != "the store holds 2 hours of history" || got.Fired != 0 {
		t.Errorf("too little: %+v", got)
	}

	// One at a time on a cluster; one whose replica went is stale.
	fake.mu.Lock()
	fake.result, fake.err, fake.block = firetest.Result{}, errors.New("the store refused"), make(chan struct{})
	fake.mu.Unlock()
	if _, _, err := svc.StartBacktest(ctx, e.Signature.ID, "c1", "ada"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartBacktest(ctx, e.Signature.ID, "c1", "ada"); !errors.As(err, &be) || !strings.Contains(be.Message, "is running") {
		t.Errorf("twice at once: %v", err)
	}
	e, _ = st.Get(ctx, e.Signature.ID)
	if svc.Stale(e.Backtests[0]) {
		t.Error("stale at once")
	}
	mu.Lock()
	now = now.Add(3 * time.Minute)
	mu.Unlock()
	if !svc.Stale(e.Backtests[0]) {
		t.Error("not stale after its time")
	}
	close(fake.block)
	svc.Wait()
	e, _ = st.Get(ctx, e.Signature.ID)
	if got := e.Backtests[0]; got.State != BacktestFailed || got.Error != "the store refused" {
		t.Errorf("failed: %+v", got)
	}
	if _, _, err := svc.StartBacktest(ctx, "nope", "c1", "ada"); !errors.Is(err, ErrNotFound) {
		t.Errorf("nothing's: %v", err)
	}
}
