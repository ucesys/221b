package signatures

import (
	"context"
	"net/http/httptest"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// capacityWords are the words for processing capacity 221B's own texts do
// not use (owner-42, as ai's TestNoTextOfTheServerSaysCPU).
var capacityWords = regexp.MustCompile(`\b(CPUs?|[Tt]hreads?|[Cc]ores)\b`)

// The built-in signatures of M3 (decision 31 of the M3 contract), with the
// object each fires on in the scenario builtin-signals and the outcome the
// console then sees on it.
var builtinCases = []struct {
	check, object, outcome string
}{
	{"node.clock-drift", "Node/w-03", firetest.OutcomeQuery},
	{"node.conntrack-near-limit", "Node/w-01", firetest.OutcomeQuery},
	{"node.kubelet-certificate-expiry", "Node/w-04", firetest.OutcomeNodeNotReady},
	{"node.memory-pressure", "Node/w-02", firetest.OutcomeQuery},
	{"workload.cpu-throttling-high", "web/Pod/frontend-7c9d8-q2w4e", firetest.OutcomeRestarted},
	{"workload.restarts-accelerating", "analytics/Pod/executor-2", firetest.OutcomeNotReady},
}

// Every built-in form reads, is named after its check, comes from the
// console, holds its condition for a while (the steady lane) and says vCPU
// where it speaks of processing capacity (owner-42).
func TestTheBuiltinFormsRead(t *testing.T) {
	sigs, versions, err := Builtins(t0)
	if err != nil {
		t.Fatal(err)
	}
	var checks []string
	for i, sig := range sigs {
		v := versions[i]
		checks = append(checks, sig.Check)
		if sig.Origin != OriginBuiltin || v.CreatedBy != "" || !v.CreatedAt.Equal(t0) {
			t.Errorf("%s: %+v %+v", sig.Check, sig, v)
		}
		if sig.Check == firetest.TargetNotScraped {
			if sig.State != StateLive || v.FiresAfter != 0 {
				t.Errorf("target.not-scraped stays as M2 made it: %+v", sig)
			}
			continue
		}
		if sig.State != StatePilot || sig.StateReason != PilotReason {
			t.Errorf("%s is made in %s, want pilot", sig.Check, sig.State)
		}
		if v.FiresAfter < firetest.MinHeld || v.Detector != firetest.DetectorQuery || len(v.Outcomes) == 0 || v.Hold == 0 || v.Within == 0 || len(v.Checks) < 3 || v.Severity != "warning" {
			t.Errorf("%s: %+v", sig.Check, v)
		}
		if w := capacityWords.FindString(v.Form); w != "" {
			t.Errorf("%s says %q: say vCPU", sig.Check, w)
		}
	}
	want := []string{firetest.TargetNotScraped}
	for _, c := range builtinCases {
		want = append(want, c.check)
	}
	if !slices.Equal(checks, want) {
		t.Fatalf("the built-ins: %v, want %v", checks, want)
	}
}

// signalStore is the simulated store running builtin-signals, asked as
// the console asks it.
func signalStore(t *testing.T, now func() time.Time) firetest.Querier {
	t.Helper()
	p, err := promsim.New(promsim.Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start("builtin-signals", t0); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Cluster: "c", Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	client := metrics.NewClient(tr, metrics.Limits{CacheFor: -1}, nil, nil, now)
	sc, err := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{Exporters: []string{"monitoring", "kube-system"}})
	if err != nil {
		t.Fatal(err)
	}
	return firetest.Bind(client, sc)
}

func objectName(o firetest.Object) string {
	if o.Namespace == "" {
		return o.Kind + "/" + o.Name
	}
	return o.Namespace + "/" + o.Kind + "/" + o.Name
}

// Each built-in fires on its scenario as the steady lane asks it (held
// for its time, decision 32), on its object only, and not before its
// condition has held; and the outcome it predicts is then seen on that
// object by the store's outcomes, as its backtest and its score look for
// it.
func TestEachBuiltinFiresOnItsScenario(t *testing.T) {
	ctx := context.Background()
	q := signalStore(t, func() time.Time { return t0.Add(30 * time.Minute) })
	sigs, versions, err := Builtins(t0)
	if err != nil {
		t.Fatal(err)
	}
	const scrape = 30 * time.Second
	for _, c := range builtinCases {
		i := slices.IndexFunc(sigs, func(s Signature) bool { return s.Check == c.check })
		v := versions[i]
		spec := v.Spec()
		if spec.HeldFor != v.FiresAfter || spec.HeldFor == 0 {
			t.Fatalf("%s: the spec does not hold its time: %+v", c.check, spec)
		}
		// Before anything happened: fine on every object.
		if got, err := firetest.Evaluate(ctx, q, spec, t0.Add(-100*time.Minute), scrape); err != nil || got.State != firetest.VerdictFine && c.check != "node.kubelet-certificate-expiry" {
			t.Errorf("%s long before: %v %+v", c.check, err, got)
		}
		// The first moment it fires, a look at a time.
		var first time.Time
		var hit firetest.Hit
		for at := t0.Add(-110 * time.Minute); !at.After(t0); at = at.Add(time.Minute) {
			got, err := firetest.Evaluate(ctx, q, spec, at, scrape)
			if err != nil {
				t.Fatalf("%s at %s: %v", c.check, at.Sub(t0), err)
			}
			if got.State == firetest.VerdictFired {
				var names []string
				for _, h := range got.Hits {
					names = append(names, objectName(h.Object))
				}
				if len(got.Hits) != 1 || names[0] != c.object {
					t.Fatalf("%s at %s fired on %v, want %s", c.check, at.Sub(t0), names, c.object)
				}
				first, hit = at, got.Hits[0]
				break
			}
		}
		if first.IsZero() {
			t.Fatalf("%s never fired", c.check)
		}
		// It held its time first: at once it would have fired earlier.
		atOnce := spec
		atOnce.HeldFor = 0
		if got, _ := firetest.Evaluate(ctx, q, atOnce, first.Add(-v.FiresAfter), scrape); c.check != "node.kubelet-certificate-expiry" && got.State != firetest.VerdictFired {
			t.Errorf("%s: at once it fires %s before: %+v", c.check, v.FiresAfter, got)
		}
		if got, _ := firetest.Evaluate(ctx, q, spec, first.Add(-time.Minute), scrape); got.State == firetest.VerdictFired {
			t.Errorf("%s fired a minute before it had held %s", c.check, v.FiresAfter)
		}
		hit.Object.Cluster = "c"
		seen, ok, err := firetest.StoreOutcomes(q, scrape).Seen(ctx, "c", hit.Object, spec.Outcomes, first, first.Add(v.Within))
		if err != nil || !ok || seen.Kind != c.outcome || !seen.At.After(first) || seen.At.After(t0) {
			t.Errorf("%s fired at %s on %s: its outcome %v %v %+v", c.check, first.Sub(t0), c.object, ok, err, seen)
		}
		// And on another object of the scenario its outcome is not seen.
		other := firetest.Object{Cluster: "c", Kind: "Node", Name: "w-01", Node: "w-01"}
		if hit.Object.Name == "w-01" {
			other = firetest.Object{Cluster: "c", Kind: "Node", Name: "w-02", Node: "w-02"}
		}
		if hit.Object.Kind == "Pod" {
			other = firetest.Object{Cluster: "c", Kind: "Pod", Namespace: "analytics", Name: "executor-1", Node: "w-03"}
		}
		if seen, ok, _ := firetest.StoreOutcomes(q, scrape).Seen(ctx, "c", other, spec.Outcomes, first, first.Add(v.Within)); ok {
			t.Errorf("%s: its outcome is seen on %s too: %+v", c.check, objectName(other), seen)
		}
		t.Logf("%s fires at %s on %s, its outcome %s at %s", c.check, first.Sub(t0), c.object, seen.Kind, seen.At.Sub(t0))
	}
}

// The built-ins are made once each, whatever the starts: target.not-scraped
// Live, the others in Pilot with their version in effect, and a backtest
// started for each made in Pilot on every cluster once the API says how a
// store is reached and which clusters there are (decision 31). One a
// SuperAdmin edited or retired is left as it is, and is not made again.
func TestTheBuiltinsAreMadeOnceInPilotWithABacktest(t *testing.T) {
	ctx := context.Background()
	st := NewMemory()
	fake := &fakeBacktest{result: firetest.Result{Fired: 2, Followed: 1}}
	reach := func(_ context.Context, cluster string) (Reach, error) {
		return Reach{Scrape: 30 * time.Second, Keeps: 3 * 24 * time.Hour}, nil
	}
	bind := func(*metrics.Client, metrics.Scoper) firetest.Querier { return nopQuerier{} }
	outcomes := func(firetest.Querier, time.Duration) firetest.Outcomes { return noOutcomes{} }
	svc := New(Options{Store: st, Now: func() time.Time { return t0 }, Backtest: fake.run, Bind: bind, Outcomes: outcomes})
	for range 3 {
		if err := svc.EnsureBuiltin(ctx); err != nil {
			t.Fatal(err)
		}
	}
	list, err := st.List(ctx)
	if err != nil || len(list) != 1+len(builtinCases) {
		t.Fatalf("list: %v %d", err, len(list))
	}
	for _, e := range list {
		if e.Signature.LiveVersionID != e.Newest().ID || len(e.Versions) != 1 || e.Signature.Origin != OriginBuiltin {
			t.Errorf("%s: %+v", e.Signature.Check, e.Signature)
		}
		if want := StatePilot; e.Signature.Check == firetest.TargetNotScraped && e.Signature.State != StateLive || e.Signature.Check != firetest.TargetNotScraped && e.Signature.State != want {
			t.Errorf("%s is in %s", e.Signature.Check, e.Signature.State)
		}
	}
	if w, _ := st.Watched(ctx); len(w) != len(list) {
		t.Errorf("watched: %d of %d", len(w), len(list))
	}
	// No backtest until the API says how a store is reached and which
	// clusters there are; then one for each made in Pilot on each cluster.
	svc.Wait()
	if len(fake.asked) != 0 {
		t.Fatalf("backtested before a reach: %d", len(fake.asked))
	}
	svc.SetClusters(func() []string { return []string{"c1", "c2"} })
	svc.Wait()
	if len(fake.asked) != 0 {
		t.Fatalf("backtested with no reach: %d", len(fake.asked))
	}
	svc.SetReach(reach)
	svc.Wait()
	if len(fake.asked) != 2*len(builtinCases) {
		t.Fatalf("%d backtests, want %d", len(fake.asked), 2*len(builtinCases))
	}
	var asked []string
	for _, sp := range fake.asked {
		asked = append(asked, sp.Check)
		if sp.HeldFor == 0 {
			t.Errorf("%s was backtested at once, not held", sp.Check)
		}
	}
	sort.Strings(asked)
	if asked[0] != "node.clock-drift" || slices.Contains(asked, firetest.TargetNotScraped) {
		t.Errorf("backtested: %v", asked)
	}
	for _, e := range mustList(t, st) {
		n := 0
		for _, b := range e.Backtests {
			if b.State == BacktestDone && b.StartedBy == "" {
				n++
			}
		}
		if e.Signature.Check != firetest.TargetNotScraped && n != 2 {
			t.Errorf("%s has %d backtests done, want 2", e.Signature.Check, n)
		}
	}
	// Started once: another start makes and backtests nothing more.
	if err := svc.EnsureBuiltin(ctx); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if len(fake.asked) != 2*len(builtinCases) {
		t.Fatalf("backtested again: %d", len(fake.asked))
	}

	// An edited built-in keeps its edit, and a retired one stays retired.
	byCheck := map[string]Entry{}
	for _, e := range mustList(t, st) {
		byCheck[e.Signature.Check] = e
	}
	drift := byCheck["node.clock-drift"]
	edited := strings.Replace(drift.Newest().Form, "> 0.05", "> 0.1", 1)
	edited = strings.Replace(edited, "source: builtin\n", "", 1)
	if _, err := svc.Save(ctx, drift.Signature.ID, edited, "ada"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.SetState(ctx, byCheck["node.memory-pressure"].Signature.ID, StateRetired, "", "ada"); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureBuiltin(ctx); err != nil {
		t.Fatal(err)
	}
	after := map[string]Entry{}
	for _, e := range mustList(t, st) {
		after[e.Signature.Check] = e
	}
	if e := after["node.clock-drift"]; len(e.Versions) != 2 || !strings.Contains(e.Newest().Condition, "> 0.1") {
		t.Errorf("the edit was undone: %+v", e.Versions)
	}
	if e := after["node.memory-pressure"]; e.Signature.State != StateRetired {
		t.Errorf("made again: %+v", e.Signature)
	}
	if len(after) != 1+len(builtinCases) {
		t.Errorf("%d signatures", len(after))
	}
}

// A check name a person took first is theirs: the built-in is not made.
func TestABuiltinsNameTakenFirstIsLeftAlone(t *testing.T) {
	ctx := context.Background()
	st := NewMemory()
	svc := New(Options{Store: st, Now: func() time.Time { return t0 }})
	form := strings.Replace(strings.Replace(designForm, "engine.fabric-drop", "node.clock-drift", 1), "notify: early-warnings ", "", 1)
	if _, err := svc.Create(ctx, "", form, "ada"); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureBuiltin(ctx); err != nil {
		t.Fatal(err)
	}
	for _, e := range mustList(t, st) {
		if e.Signature.Check == "node.clock-drift" && (e.Signature.Origin != OriginOperator || e.Signature.State != StateDraft) {
			t.Errorf("the person's signature was replaced: %+v", e.Signature)
		}
	}
}

func mustList(t *testing.T, st Store) []Entry {
	t.Helper()
	list, err := st.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return list
}
