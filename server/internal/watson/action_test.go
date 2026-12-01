package watson

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
)

const planted = "planted-value-1"

// fakeValues are a card's values, whose clearing is seen.
type fakeValues struct {
	mu      sync.Mutex
	b       []byte
	size    int
	cleared int
}

func newValues() *fakeValues { return &fakeValues{b: []byte(planted)} }

func (f *fakeValues) Size() int { return max(f.size, len(planted)) }
func (f *fakeValues) Clear() {
	f.mu.Lock()
	defer f.mu.Unlock()
	clear(f.b)
	f.cleared++
}
func (f *fakeValues) read() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.b)
}
func (f *fakeValues) gone() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cleared > 0
}

// cardHooks stand in for the API.
type cardHooks struct {
	mu     sync.Mutex
	state  string
	err    error
	stands string
	looks  []Look
	plan   func(ctx context.Context, v Values) ActionPlan
	run    func(ctx context.Context, it Item, approver Who, v Values, say func(string, string)) error
	ran    []string
	saw    string
}

func (h *cardHooks) set(f func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f()
}

func (h *cardHooks) on(svc *Service) {
	svc.SetActionHooks(ActionHooks{
		Plan: func(ctx context.Context, _ Cluster, _ Item, v Values) ActionPlan {
			if h.plan != nil {
				return h.plan(ctx, v)
			}
			return ActionPlan{Targets: []string{"secret/db -n web"}, Impact: []string{"Changes 1 key: password."}, What: "Secret web/db", State: h.state}
		},
		State: func(context.Context, Cluster, Item) (string, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.state, h.err
		},
		Stands: func(_ context.Context, _ Cluster, _ Item, look Look) (string, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.looks = append(h.looks, look)
			return h.stands, nil
		},
		Run: func(ctx context.Context, _ Cluster, it Item, approver Who, v Values, say func(string, string)) error {
			h.mu.Lock()
			h.ran = append(h.ran, it.Requester.User+" asked, "+approver.User+" approved")
			if f, ok := v.(*fakeValues); ok {
				h.saw = f.read()
			}
			run := h.run
			h.mu.Unlock()
			if run != nil {
				return run(ctx, it, approver, v, say)
			}
			say("out", "Secret web/db changed.")
			return nil
		},
	})
}

func textLogger(to *auditBuf) *slog.Logger {
	return slog.New(slog.NewTextHandler(to, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func (a *auditBuf) text() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.b.String()
}

func secretCard() ActionCard {
	return ActionCard{Kind: KindSecretUpdate, Summary: "edit Secret web/db", Needs: NeedsAdmin, Request: SecretRequest{Namespace: "web", Name: "db", Set: []string{"password"}, Version: "7"}}
}

func admin(w Who) Who {
	w.ManageApps = true
	return w
}

func super(w Who) Who {
	w.Admin, w.ManageApps = true, true
	return w
}

func isReady(i Item) bool { return finished(i.Status) || i.Plan != nil && i.Plan.Ready }

func isDone(i Item) bool { return finished(i.Status) }

// A card runs as the person who approves it, with the values it held,
// which are cleared once it has run; nothing of them is on the card, in
// the audit log or in what a copy of the card prints.
func TestACardRunsAsItsApproverAndClearsItsValues(t *testing.T) {
	svc, cl, _, _, buf := setup(t, Options{TwoPerson: func(Cluster) bool { return true }})
	h := &cardHooks{state: "uid 7"}
	h.on(svc)
	v := newValues()
	it := svc.SubmitCard(cl, admin(alice()), secretCard(), v, "Secret page")
	if it.Status != StatusPending || !it.Change || !it.Action.Holds || svc.Held() != 1 {
		t.Fatalf("%s %+v, %d held", it.Status, it.Action, svc.Held())
	}
	snap := wait(t, svc, it.ID, isReady)
	if _, err := svc.Edit(context.Background(), cl, admin(alice()), it.ID, "kubectl get pods"); !errors.Is(err, ErrState) {
		t.Fatalf("edited: %v", err)
	}
	var r *Refusal
	if _, err := svc.Approve(context.Background(), cl, admin(alice()), it.ID); !errorsAs(err, &r) || r.Rule != "two people" {
		t.Fatalf("her own card: %v", err)
	}
	// Who may not approve it does not see it.
	if _, err := svc.Approve(context.Background(), cl, bob(), it.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a Viewer: %v", err)
	}
	if v.gone() {
		t.Fatal("cleared before it ran")
	}
	if _, err := svc.Approve(context.Background(), cl, admin(bob()), it.ID); err != nil {
		t.Fatal(err)
	}
	done := wait(t, svc, it.ID, isDone)
	if done.Status != StatusDone || !strings.Contains(outputOf(svc, it.ID), "changed") {
		t.Fatalf("%s %q", done.Status, outputOf(svc, it.ID))
	}
	if h.saw != planted || len(h.ran) != 1 || h.ran[0] != "alice@corp.example asked, bob@corp.example approved" {
		t.Fatalf("ran %v with %q", h.ran, h.saw)
	}
	if !v.gone() || v.read() == planted || svc.Held() != 0 {
		t.Fatalf("the values are still there: %q, %d held", v.read(), svc.Held())
	}
	if _, err := svc.Approve(context.Background(), cl, admin(bob()), it.ID); !errors.Is(err, ErrState) {
		t.Fatalf("approved twice: %v", err)
	}
	result := eventOf(t, buf, ActionResult)
	if result.Target != KindSecretUpdate || result.Outcome != audit.OutcomeOK || result.Who.Subject != "bob" || !strings.Contains(result.Detail, `requested_by="Alice"`) {
		t.Fatalf("the record: %+v", result)
	}
	for _, x := range []any{snap, done, *snap.Action, buf.events()} {
		j, _ := json.Marshal(x)
		for _, out := range []string{string(j), fmt.Sprintf("%v %+v %#v", x, x, x)} {
			if strings.Contains(out, planted) {
				t.Fatalf("a value shows: %s", out)
			}
		}
	}
}

// eventOf waits for the audit log's record of an action.
func eventOf(t *testing.T, buf *auditBuf, action string) audit.Event {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		for _, e := range buf.events() {
			if e.Action == action {
				return e
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s in %+v", action, buf.events())
		}
	}
}

// However a card ends, its values are cleared then, the card says so, and
// it cannot be approved.
func TestEveryEndOfACardClearsItsValues(t *testing.T) {
	type env struct {
		svc *Service
		cl  Cluster
		h   *cardHooks
		id  string
		now *atomic.Int64
	}
	approve := func(e env) { _, _ = e.svc.Approve(context.Background(), e.cl, admin(alice()), e.id) }
	for _, c := range []struct {
		name   string
		end    func(e env)
		plan   func(ctx context.Context, v Values) ActionPlan
		status string
		says   string
		ran    bool
	}{
		{name: "discarded", end: func(e env) { _, _ = e.svc.Discard(e.cl, admin(alice()), e.id) }, status: StatusDiscarded},
		{name: "superseded", end: func(e env) { e.svc.Supersede(e.id, "Approved elsewhere.") }, status: StatusDiscarded, says: "Approved elsewhere."},
		{name: "expired", end: func(e env) { e.now.Add(int64(31 * time.Minute)) }, status: StatusLapsed, says: "30 minutes"},
		{name: "changed", end: func(e env) { e.h.set(func() { e.h.state = "uid 8" }) }, status: StatusLapsed, says: "Secret web/db changed"},
		{name: "gone", end: func(e env) { e.h.set(func() { e.h.err = Changed("Secret web/db is gone.") }) }, status: StatusLapsed, says: "Secret web/db is gone."},
		{name: "session ended", end: func(e env) { e.h.set(func() { e.h.stands = "Alice’s session has ended." }) }, status: StatusLapsed, says: "session has ended"},
		{name: "not leading", end: func(e env) { e.svc.StandDown("This replica stopped leading.") }, status: StatusLapsed, says: "stopped leading"},
		{name: "console stopped", end: func(e env) { e.svc.Drain(context.Background(), time.Second) }, status: StatusLapsed, says: "The console stopped"},
		{name: "dry run refused", plan: func(context.Context, Values) ActionPlan { return ActionPlan{Refused: "Kubernetes refused it."} }, status: StatusRefused, says: "Kubernetes refused it."},
		{name: "panic in the plan", plan: func(_ context.Context, v Values) ActionPlan { panic(v.(*fakeValues).read()) }, status: StatusRefused, says: "Watson failed"},
		{name: "failed", end: func(e env) {
			e.h.set(func() {
				e.h.run = func(context.Context, Item, Who, Values, func(string, string)) error {
					return errors.New("no such host")
				}
			})
			approve(e)
		}, status: StatusFailed, ran: true},
		{name: "panic in the run", end: func(e env) {
			e.h.set(func() {
				e.h.run = func(_ context.Context, _ Item, _ Who, v Values, _ func(string, string)) error {
					panic(errors.New(v.(*fakeValues).read()))
				}
			})
			approve(e)
		}, status: StatusFailed, ran: true},
		{name: "changed as it ran", end: func(e env) {
			e.h.set(func() {
				e.h.run = func(context.Context, Item, Who, Values, func(string, string)) error {
					return Changed("Secret web/db changed as it was written.")
				}
			})
			approve(e)
		}, status: StatusLapsed, says: "as it was written", ran: true},
		{name: "refused as it ran", end: func(e env) {
			e.h.set(func() {
				e.h.run = func(context.Context, Item, Who, Values, func(string, string)) error {
					return refuse("read-only cluster", "Refused: it is read-only.")
				}
			})
			approve(e)
		}, status: StatusRefused, says: "read-only", ran: true},
		{name: "stopped as it ran", end: func(e env) {
			started := make(chan struct{})
			e.h.set(func() {
				e.h.run = func(ctx context.Context, _ Item, _ Who, _ Values, _ func(string, string)) error {
					close(started)
					<-ctx.Done()
					return ctx.Err()
				}
			})
			approve(e)
			<-started
			_, _ = e.svc.Stop(e.cl, admin(alice()), e.id)
		}, status: StatusStopped, says: "Stopped by Alice.", ran: true},
		{name: "leadership lost as it ran", end: func(e env) {
			started := make(chan struct{})
			e.h.set(func() {
				e.h.run = func(ctx context.Context, _ Item, _ Who, _ Values, _ func(string, string)) error {
					close(started)
					<-ctx.Done()
					return ctx.Err()
				}
			})
			approve(e)
			<-started
			e.svc.StandDown("This replica stopped leading.")
		}, status: StatusStopped, ran: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var log auditBuf
			var now atomic.Int64
			now.Store(time.Now().UnixNano())
			svc, cl, _, _, buf := setup(t, Options{Logger: textLogger(&log), Now: func() time.Time { return time.Unix(0, now.Load()) }, CheckEvery: 10 * time.Millisecond})
			h := &cardHooks{state: "uid 7", plan: c.plan}
			h.on(svc)
			v := newValues()
			it := svc.SubmitCard(cl, admin(alice()), secretCard(), v, "Secret page")
			ready := wait(t, svc, it.ID, isReady)
			if c.end != nil {
				if ready.Status != StatusPending || v.gone() {
					t.Fatalf("%s before it ended", ready.Status)
				}
				c.end(env{svc, cl, h, it.ID, &now})
			}
			got := wait(t, svc, it.ID, isDone)
			if got.Status != c.status || !strings.Contains(got.Reason, c.says) {
				t.Fatalf("%s %q, want %s %q", got.Status, got.Reason, c.status, c.says)
			}
			if !c.ran && !strings.Contains(got.Reason, "enter them again") {
				t.Errorf("it does not say its values are gone: %q", got.Reason)
			}
			if !v.gone() || v.read() == planted || svc.Held() != 0 {
				t.Errorf("the values are still there: %q, %d held", v.read(), svc.Held())
			}
			if _, err := svc.Approve(context.Background(), cl, admin(alice()), it.ID); !errors.Is(err, ErrState) {
				t.Errorf("approved after it ended: %v", err)
			}
			h.mu.Lock()
			ran := len(h.ran) > 0
			h.mu.Unlock()
			if ran != c.ran {
				t.Errorf("ran: %v", ran)
			}
			// Its end is in the audit log, and no value is anywhere.
			eventOf(t, buf, map[string]string{StatusDiscarded: ActionDiscard, StatusLapsed: ActionLapse, StatusRefused: ActionRefuse}[c.status]+map[bool]string{true: ActionResult}[c.status == StatusFailed || c.status == StatusStopped])
			snap, lines, _ := svc.Snapshot(it.ID, 0)
			for _, out := range []string{fmt.Sprintf("%+v %+v %+v %+v", snap, snap.Action, snap.Plan, lines), fmt.Sprint(buf.events()), log.text()} {
				if strings.Contains(out, planted) {
					t.Errorf("a value shows: %s", out)
				}
			}
		})
	}
}

// A card whose values are gone, however that came, ends and says so: it
// never runs.
func TestACardThatLostItsValuesIsNeverApproved(t *testing.T) {
	for _, watch := range []bool{false, true} {
		every := time.Hour
		if watch {
			every = 10 * time.Millisecond
		}
		svc, cl, _, _, _ := setup(t, Options{CheckEvery: every})
		h := &cardHooks{state: "uid 7"}
		h.on(svc)
		it := svc.SubmitCard(cl, admin(alice()), secretCard(), newValues(), "Secret page")
		wait(t, svc, it.ID, isReady)
		svc.mu.Lock()
		svc.dropLocked(it.ID)
		svc.mu.Unlock()
		if !watch {
			if _, err := svc.Approve(context.Background(), cl, admin(alice()), it.ID); !errors.Is(err, ErrState) || !strings.Contains(err.Error(), "lost the values") {
				t.Fatalf("approved: %v", err)
			}
		}
		if got := wait(t, svc, it.ID, isDone); got.Status != StatusLapsed || !strings.Contains(got.Reason, "lost the values") || len(h.ran) != 0 {
			t.Fatalf("%s %q, ran %v", got.Status, got.Reason, h.ran)
		}
	}
}

// Values lent to a dry run as their card ends stay whole until it gives
// them back, which its end brings about.
func TestValuesLentToADryRunAreClearedAsItGivesThemBack(t *testing.T) {
	svc, cl, _, _, _ := setup(t, Options{})
	started, saw := make(chan struct{}), make(chan string, 1)
	h := &cardHooks{plan: func(ctx context.Context, v Values) ActionPlan {
		close(started)
		<-ctx.Done()
		saw <- v.(*fakeValues).read()
		return ActionPlan{}
	}}
	h.on(svc)
	v := newValues()
	it := svc.SubmitCard(cl, admin(alice()), secretCard(), v, "Secret page")
	<-started
	if _, err := svc.Discard(cl, admin(alice()), it.ID); err != nil {
		t.Fatal(err)
	}
	if got := <-saw; got != planted {
		t.Fatalf("the dry run had %q", got)
	}
	for deadline := time.Now().Add(5 * time.Second); !v.gone(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never cleared")
		}
	}
	if got, _, _ := svc.Snapshot(it.ID, 0); got.Status != StatusDiscarded || got.Plan.Ready {
		t.Fatalf("%s %+v", got.Status, got.Plan)
	}
}

// What waits is limited: how many cards hold values, one person's and all,
// and how much; and none does on a replica that does not lead, or stops.
func TestWaitingValuesAreLimited(t *testing.T) {
	leads := true
	svc, cl, _, _, _ := setup(t, Options{Leads: func() bool { return leads }})
	(&cardHooks{}).on(svc)
	person := func(n int) Who {
		w := admin(alice())
		w.User, w.Session = fmt.Sprint("user-", n), fmt.Sprint("s-", n)
		return w
	}
	refused := func(what string, who Who, v *fakeValues) {
		t.Helper()
		it := svc.SubmitCard(cl, who, secretCard(), v, "")
		if it.Status != StatusRefused || it.Rule != ruleValues || !v.gone() {
			t.Fatalf("%s: %s %q, cleared %v", what, it.Status, it.Reason, v.gone())
		}
	}
	refused("too large", person(0), &fakeValues{b: []byte(planted), size: MaxHeldBytes + 1})
	for i := range MaxHeld {
		if it := svc.SubmitCard(cl, person(i/MaxHeldByOne), secretCard(), newValues(), ""); it.Status != StatusPending {
			t.Fatalf("card %d: %s", i, it.Reason)
		}
		if i == MaxHeldByOne-1 {
			refused("one person's", person(0), newValues())
		}
	}
	refused("everyone's", person(99), newValues())
	if svc.Held() != MaxHeld {
		t.Fatalf("%d held", svc.Held())
	}
	// A card without values is not counted.
	if it := svc.SubmitCard(cl, person(0), secretCard(), nil, ""); it.Status != StatusPending || it.Action.Holds {
		t.Fatalf("without values: %s", it.Reason)
	}
	svc.DropValues("gone")
	leads = false
	refused("not leading", person(0), newValues())
	leads = true
	if it := svc.SubmitCard(cl, person(0), secretCard(), newValues(), ""); it.Status != StatusPending {
		t.Fatalf("leading again: %s", it.Reason)
	}
	svc.Drain(context.Background(), time.Second)
	refused("stopping", person(0), newValues())
}

// The option is for new cards that hold values, whoever has to approve
// them: each keeps the time it was made with, and other cards keep theirs.
func TestACardWithValuesExpiresAsTheOptionSays(t *testing.T) {
	var minutes atomic.Int64
	for _, two := range []bool{false, true} {
		svc, cl, _, _, _ := setup(t, Options{TwoPerson: func(Cluster) bool { return two }, CardMinutes: func() int { return int(minutes.Load()) }})
		(&cardHooks{}).on(svc)
		expires := func(v Values) (time.Duration, int) {
			it := svc.SubmitCard(cl, super(alice()), secretCard(), v, "")
			snap, _, _ := svc.Snapshot(it.ID, 0)
			return snap.Expires.Sub(snap.Created), snap.Action.Minutes
		}
		minutes.Store(45)
		first := svc.SubmitCard(cl, super(alice()), secretCard(), newValues(), "")
		for set, want := range map[int64]int{1: MinCardMinutes, 5: 5, 45: 45, 120: 120, 500: MaxCardMinutes} {
			minutes.Store(set)
			if d, m := expires(newValues()); d != time.Duration(want)*time.Minute || m != want {
				t.Errorf("%d minutes: %s, %d", set, d, m)
			}
		}
		if snap, _, _ := svc.Snapshot(first.ID, 0); snap.Expires.Sub(snap.Created) != 45*time.Minute || snap.Action.Minutes != 45 {
			t.Errorf("a change moved a card there already: %s", snap.Expires.Sub(snap.Created))
		}
		want := 10 * time.Minute
		if two {
			want = 30 * time.Minute
		}
		if d, m := expires(nil); d != want || m != 0 {
			t.Errorf("a card without values: %s, %d", d, m)
		}
		if it := svc.Submit(context.Background(), cl, alice(), "kubectl cordon worker-001", "typed", "", false)[0]; it.Expires.Sub(it.Created) != 10*time.Minute {
			t.Errorf("a command's card: %s", it.Expires.Sub(it.Created))
		}
	}
	svc, cl, _, _, _ := setup(t, Options{})
	(&cardHooks{}).on(svc)
	if it := svc.SubmitCard(cl, super(alice()), secretCard(), newValues(), ""); it.Expires.Sub(it.Created) != DefaultCardMinutes*time.Minute {
		t.Errorf("the default: %s", it.Expires.Sub(it.Created))
	}
	o := OptionGroup.Options()[0]
	if o.ID != "watson.secret_card_minutes" || o.Default != 30 || !o.Bounded || o.Min != 5 || o.Max != 120 || o.Unit != "minutes" {
		t.Errorf("the option: %+v", o)
	}
}

// The role a card needs is needed to ask for it and to approve it, by a
// click and by a standing approval, and the cluster's rules hold when it
// is asked for and when it runs.
func TestACardFollowsTheRolesAndTheRules(t *testing.T) {
	viewer := alice()
	for _, c := range []struct {
		needs   string
		who     Who
		allowed bool
	}{
		{"", viewer, true}, {"", admin(alice()), true}, {"", super(alice()), true},
		{NeedsAdmin, viewer, false}, {NeedsAdmin, admin(alice()), true}, {NeedsAdmin, super(alice()), true},
		{NeedsSuperAdmin, viewer, false}, {NeedsSuperAdmin, admin(alice()), false}, {NeedsSuperAdmin, super(alice()), true},
	} {
		svc, cl, _, _, buf := setup(t, Options{TwoPerson: func(Cluster) bool { return true }, ApproveAllMax: func(Cluster) time.Duration { return time.Hour }})
		h := &cardHooks{}
		h.on(svc)
		card := secretCard()
		card.Needs = c.needs
		v := newValues()
		it := svc.SubmitCard(cl, c.who, card, v, "")
		if (it.Status == StatusPending) != c.allowed || v.gone() == c.allowed {
			t.Errorf("%q asked by %+v: %s %q", c.needs, c.who, it.Status, it.Reason)
		}
		if !c.allowed {
			if e := eventOf(t, buf, ActionRefuse); e.Outcome != audit.OutcomeDenied || !strings.Contains(e.Detail, `rule="role"`) {
				t.Errorf("the refusal's record: %+v", e)
			}
		}
		// The same person, as the second one.
		asked := svc.SubmitCard(cl, super(bob()), card, newValues(), "")
		wait(t, svc, asked.ID, isReady)
		if svc.Visible(svc.Get(asked.ID), c.who, cl) != c.allowed {
			t.Errorf("%q shown to %+v: %v", c.needs, c.who, !c.allowed)
		}
		if _, err := svc.Approve(context.Background(), cl, c.who, asked.ID); (err == nil) != c.allowed {
			t.Errorf("%q approved by %+v: %v", c.needs, c.who, err)
		}
		// And by a standing approval.
		if _, err := svc.ApproveAll(cl, c.who, 10*time.Minute); err != nil {
			t.Fatal(err)
		}
		if c.allowed {
			wait(t, svc, asked.ID, isDone)
		}
		standing := svc.SubmitCard(cl, super(bob()), card, newValues(), "")
		if c.allowed {
			if got := wait(t, svc, standing.ID, isDone); got.Status != StatusDone || got.Approver.User != c.who.User {
				t.Errorf("%q under %+v's standing approval: %s", c.needs, c.who, got.Status)
			}
		} else {
			wait(t, svc, standing.ID, isReady)
			time.Sleep(100 * time.Millisecond)
			if got, _, _ := svc.Snapshot(standing.ID, 0); got.Status != StatusPending {
				t.Errorf("%q under %+v's standing approval: %s", c.needs, c.who, got.Status)
			}
		}
	}

	// Their own card, once the role is lost.
	svc, cl, _, _, _ := setup(t, Options{})
	h := &cardHooks{}
	h.on(svc)
	it := svc.SubmitCard(cl, admin(alice()), secretCard(), newValues(), "")
	wait(t, svc, it.ID, isReady)
	var r *Refusal
	if _, err := svc.Approve(context.Background(), cl, viewer, it.ID); !errorsAs(err, &r) || r.Rule != ruleRole || len(h.ran) != 0 {
		t.Errorf("approved without the role: %v", err)
	}

	// Read-only, or locked by strict, as it is asked for and as it runs.
	for _, rule := range []func(*Cluster){func(c *Cluster) { c.ReadOnly = true }, func(c *Cluster) { c.Locked = "rbac.enforce is strict" }} {
		svc, cl, _, _, _ := setup(t, Options{})
		h := &cardHooks{}
		h.on(svc)
		strict := cl
		rule(&strict)
		v := newValues()
		if it := svc.SubmitCard(strict, super(alice()), secretCard(), v, ""); it.Status != StatusRefused || !v.gone() {
			t.Errorf("asked for: %s", it.Status)
		}
		v = newValues()
		it := svc.SubmitCard(cl, super(alice()), secretCard(), v, "")
		wait(t, svc, it.ID, isReady)
		svc.SetRules(func(string) (Cluster, bool) { return strict, true })
		if _, err := svc.Approve(context.Background(), cl, super(alice()), it.ID); err != nil {
			t.Fatal(err)
		}
		if got := wait(t, svc, it.ID, isDone); got.Status != StatusRefused || !v.gone() || len(h.ran) != 0 {
			t.Errorf("as it ran: %s %q, ran %v", got.Status, got.Reason, h.ran)
		}
	}
}

// A read-only connection takes the cards that change nothing there, and
// no other, as they are asked for, approved and run: removing a host
// (owner-50) and reading facts (owner-51). Each still waits for its approval, no standing one counts
// there, and it needs its role. The role check (rbac.enforce strict)
// refuses every kind. Commands and sessions are refused as before.
func TestOnlyWhatChangesNothingRunsReadOnly(t *testing.T) {
	readOnly := func(c *Cluster) { c.ReadOnly = true }
	strict := func(c *Cluster) { c.Locked = "rbac.enforce is strict" }
	both := func(c *Cluster) { readOnly(c); strict(c) }
	takes := map[string]bool{KindHostRemove: true, KindFactsCollect: true}
	for _, kind := range []string{KindNamespaceCreate, KindSecretCreate, KindSecretUpdate, KindFactsCollect, KindHostPair, KindHostTrust, KindHostRemove} {
		for name, c := range map[string]struct {
			rule  func(*Cluster)
			taken bool
		}{"read-only": {readOnly, takes[kind]}, "strict": {strict, false}, "both": {both, false}} {
			svc, cl, _, _, _ := setup(t, Options{ApproveAllMax: func(Cluster) time.Duration { return time.Hour }})
			h := &cardHooks{}
			h.on(svc)
			ruled := cl
			c.rule(&ruled)
			card := ActionCard{Kind: kind, Summary: kind, Needs: NeedsSuperAdmin}
			ran := func() int {
				h.mu.Lock()
				defer h.mu.Unlock()
				return len(h.ran)
			}

			// A standing approval given before the rule.
			if _, err := svc.ApproveAll(cl, super(alice()), 10*time.Minute); err != nil {
				t.Fatal(err)
			}
			it := svc.SubmitCard(ruled, super(alice()), card, nil, "")
			if (it.Status == StatusPending) != c.taken {
				t.Errorf("%s, %s, asked for: %s %q", kind, name, it.Status, it.Reason)
			}
			if c.taken {
				wait(t, svc, it.ID, isReady)
				svc.SetRules(func(string) (Cluster, bool) { return ruled, true })
				svc.autoApprove(cl, it.ID)
				if got, _, _ := svc.Snapshot(it.ID, 0); got.Status != StatusPending || ran() != 0 {
					t.Errorf("%s, %s, under a standing approval: %s", kind, name, got.Status)
				}
				if _, err := svc.ApproveAll(ruled, super(alice()), time.Minute); err == nil {
					t.Errorf("%s, %s: a standing approval was given", kind, name)
				}
				var r *Refusal
				if _, err := svc.Approve(context.Background(), ruled, admin(alice()), it.ID); !errorsAs(err, &r) || r.Rule != ruleRole {
					t.Errorf("%s, %s, approved without the role: %v", kind, name, err)
				}
				if it := svc.SubmitCard(ruled, admin(alice()), card, nil, ""); it.Status != StatusRefused || it.Rule != ruleRole {
					t.Errorf("%s, %s, asked for without the role: %s", kind, name, it.Status)
				}
				if _, err := svc.Approve(context.Background(), ruled, super(alice()), it.ID); err != nil {
					t.Fatal(err)
				}
				if got := wait(t, svc, it.ID, isDone); got.Status != StatusDone || ran() != 1 {
					t.Errorf("%s, %s, as it ran: %s %q", kind, name, got.Status, got.Reason)
				}
				continue
			}
			// Made before the rule, then approved under it, and run under it.
			svc.Revoke(cl, super(alice()))
			it = svc.SubmitCard(cl, super(alice()), card, nil, "")
			wait(t, svc, it.ID, isReady)
			var r *Refusal
			if _, err := svc.Approve(context.Background(), ruled, super(alice()), it.ID); !errorsAs(err, &r) {
				t.Errorf("%s, %s, approved: %v", kind, name, err)
			}
			svc.SetRules(func(string) (Cluster, bool) { return ruled, true })
			if _, err := svc.Approve(context.Background(), cl, super(alice()), it.ID); err != nil {
				t.Fatal(err)
			}
			if got := wait(t, svc, it.ID, isDone); got.Status != StatusRefused || ran() != 0 {
				t.Errorf("%s, %s, as it ran: %s %q", kind, name, got.Status, got.Reason)
			}
		}
	}
	svc, cl, _, _, _ := setup(t, Options{})
	ruled := cl
	readOnly(&ruled)
	if it := svc.SubmitSession(ruled, super(alice()), SessionCard{Tool: "ssh"}, ""); it.Status != StatusRefused {
		t.Errorf("a session: %s", it.Status)
	}
	if r := svc.Refusal(ruled, super(alice())); r == nil {
		t.Error("a command is not refused")
	}
}

// Who asked is looked at while their card waits, Kubernetes' answer less
// often, and their groups are read again as it is approved. A card that
// holds nothing waits as any card does.
func TestWhoAskedIsLookedAtWhileTheirCardWaits(t *testing.T) {
	var now atomic.Int64
	now.Store(time.Now().UnixNano())
	svc, cl, _, _, _ := setup(t, Options{CheckEvery: 5 * time.Millisecond, Now: func() time.Time { return time.Unix(0, now.Load()) }})
	h := &cardHooks{}
	h.on(svc)
	looked := func(look Look) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, l := range h.looks {
			if l == look {
				return true
			}
		}
		return false
	}
	until := func(look Look) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !looked(look); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("never looked as far as %d", look)
			}
		}
	}
	plain := svc.SubmitCard(cl, admin(alice()), secretCard(), nil, "")
	wait(t, svc, plain.ID, isReady)
	time.Sleep(50 * time.Millisecond)
	if looked(LookSession) {
		t.Error("looked at who asked for a card that holds nothing")
	}
	it := svc.SubmitCard(cl, admin(alice()), secretCard(), newValues(), "")
	wait(t, svc, it.ID, isReady)
	until(LookSession)
	if looked(LookRights) || looked(LookDirectory) {
		t.Error("Kubernetes or the directory is asked at every look")
	}
	now.Add(int64(lookEvery))
	until(LookRights)
	if looked(LookDirectory) {
		t.Error("the directory is asked without an approval")
	}
	if _, err := svc.Approve(context.Background(), cl, admin(alice()), it.ID); err != nil {
		t.Fatal(err)
	}
	until(LookDirectory)
}
