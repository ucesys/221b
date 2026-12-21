package profiles

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The cap and the pass's time, shared (MX-43) ---

// bigStore is a made-up store of any size: StatefulSets of one pod, each
// with the series of the catalogue's workload items, on as many namespaces
// as given. It counts what it is asked.
type bigStore struct {
	mu sync.Mutex
	// workloads are how many each namespace has.
	workloads map[string]int
	// flat has every series keep one value.
	flat bool
	// cutOver is the points past which an answer is cut, 0 for never.
	cutOver int
	// ask, when set, is called with each range query's namespace before it
	// is answered: an error fails it.
	ask func(ctx context.Context, namespace string) error

	queries, ranges int
}

var inNamespace = regexp.MustCompile(`namespace="([^"]+)"`)

func (b *bigStore) Query(ctx context.Context, q string, _ time.Time) (metrics.Result, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.queries++
	m := inNamespace.FindStringSubmatch(q)
	if m == nil || !strings.Contains(q, "kube_pod_info") {
		return metrics.Result{}, ctx.Err()
	}
	var res metrics.Result
	for i := range b.workloads[m[1]] {
		res.Series = append(res.Series, metrics.Series{Labels: map[string]string{"namespace": m[1], "pod": fmt.Sprintf("app-%03d-0", i),
			"created_by_kind": "StatefulSet", "created_by_name": fmt.Sprintf("app-%03d", i)}})
	}
	return res, ctx.Err()
}

func (b *bigStore) QueryRange(ctx context.Context, q string, r metrics.Range) (metrics.Result, error) {
	m := inNamespace.FindStringSubmatch(q)
	ns := ""
	if m != nil {
		ns = m[1]
	}
	if b.ask != nil {
		if err := b.ask(ctx, ns); err != nil {
			return metrics.Result{}, err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.queries++
	b.ranges++
	// A point every few hours is a history; every step, when the caps are
	// what is tested.
	every := 12 * time.Hour
	if b.cutOver > 0 {
		every = r.Step
	}
	var res metrics.Result
	points := 0
	for i := range b.workloads[ns] {
		s := metrics.Series{Labels: map[string]string{"namespace": ns, "pod": fmt.Sprintf("app-%03d-0", i)}}
		for at, n := r.Start, 0; !at.After(r.End); at, n = at.Add(every), n+1 {
			v := 1.0
			if !b.flat {
				v = float64(n % 2)
			}
			s.Points = append(s.Points, metrics.Point{T: at, V: v})
		}
		if points += len(s.Points); b.cutOver > 0 && points > b.cutOver {
			res.Cut = []string{"the answer was cut"}
			break
		}
		res.Series = append(res.Series, s)
	}
	return res, ctx.Err()
}

func spaces(n, workloads int) map[string]int {
	out := map[string]int{}
	for i := range n {
		out[fmt.Sprintf("ns-%03d", i)] = workloads
	}
	return out
}

// restartsOnly is a catalogue of one item, whose part is one range query
// and the owners.
func restartsOnly() []Item {
	it, _ := ItemOf("workload.restarts")
	return []Item{it}
}

func (b *bigStore) passer(s Store, c *clock, o PassOptions) *Passer {
	o.Namespaces = func(context.Context, string) ([]string, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		return slices.Collect(maps.Keys(b.workloads)), nil
	}
	return passer(s, c, b, &classified{}, o)
}

// perNamespace counts a cluster's profiles by namespace.
func perNamespace(t *testing.T, s Store) map[string]int {
	t.Helper()
	list, err := s.Plain(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, p := range list {
		out[p.Object.Namespace]++
	}
	return out
}

// The cap is dealt to the namespaces in turns: each has its even share,
// and what one does not need goes to the others. (A fixed order gave all
// of it to the first ones.)
func TestTheCapIsSharedEvenlyAmongTheNamespaces(t *testing.T) {
	c := &clock{t: t0}
	b := &bigStore{workloads: spaces(10, 10)}
	b.workloads["ns-009"] = 1
	s := NewMemory()
	got, err := b.passer(s, c, PassOptions{Catalogue: restartsOnly, Limits: limitsOf(28, time.Hour)}).Run(context.Background(), "c1")
	if err != nil || got.State != PassDone || got.Profiled != 28 || got.Capped != 91-28 {
		t.Fatalf("%+v %v", got, err)
	}
	for ns, n := range perNamespace(t, s) {
		want := 3
		if ns == "ns-009" {
			want = 1
		}
		if n != want {
			t.Errorf("%s has %d profiles, want %d", ns, n, want)
		}
	}
	if n := len(perNamespace(t, s)); n != 10 {
		t.Errorf("%d of 10 namespaces have profiles", n)
	}
}

// Nodes come first, then claims and workloads, then the signatures'
// metrics, then the watched namespaces' constant series; a metric on an
// object that has a place already takes no second one.
func TestTheOrderOfTheCap(t *testing.T) {
	catalogue := Catalogue()
	of := func(key string) *Item {
		i := slices.IndexFunc(catalogue, func(it Item) bool { return it.Key == key })
		return &catalogue[i]
	}
	made := func(watched, key, metric, kind, ns string, names ...string) []stats.Profile {
		var out []stats.Profile
		for _, n := range names {
			out = append(out, stats.Profile{WatchedFor: watched, CatalogueKey: key, Metric: metric, Object: firetest.Object{Kind: kind, Namespace: ns, Name: n}})
		}
		return out
	}
	tasks := []*task{
		{item: of("node.filesystem"), out: made(stats.WatchedCatalogue, "node.filesystem", "fs", "Node", "", "w1", "w2")},
		{item: of("volume.space"), namespace: "a", out: made(stats.WatchedCatalogue, "volume.space", "space", "PersistentVolumeClaim", "a", "data")},
		{item: of("workload.cpu"), namespace: "a", out: made(stats.WatchedCatalogue, "workload.cpu", "cpu", "Deployment", "a", "x", "y")},
		{item: of("workload.cpu"), namespace: "b", out: made(stats.WatchedCatalogue, "workload.cpu", "cpu", "Deployment", "b", "z")},
		{signature: &SignatureMetric{Metric: "drops"}, out: made(stats.WatchedSignature, "", "drops", "Deployment", "a", "x")},
		{constant: true, namespace: "a", out: made(stats.WatchedNamespace, "", "drops", "Deployment", "a", "x", "y")},
	}
	names := func(limit int) (string, int) {
		out := share("c1", tasks, nil, limit)
		var list []string
		for _, p := range out.write {
			list = append(list, p.WatchedFor[:1]+":"+p.Metric+"/"+p.Object.Name)
		}
		return strings.Join(list, " "), out.capped
	}
	if got, capped := names(100); got != "c:fs/w1 c:fs/w2 c:space/data c:cpu/z c:cpu/x c:cpu/y n:drops/x n:drops/y" || capped != 0 {
		t.Errorf("no cap: %s, %d left out", got, capped)
	}
	if got, capped := names(4); got != "c:fs/w1 c:fs/w2 c:space/data c:cpu/z" || capped != 5 {
		t.Errorf("a cap of 4: %s, %d left out", got, capped)
	}
}

// A pass whose time ends keeps what it worked out, in a write its time
// does not end, and says how many parts it did not reach; the next begins
// with those, so that every namespace has its turn; and no profile goes
// because its part was not reached.
func TestAPassWhoseTimeEndsGoesOnWhereItStopped(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			c := &clock{t: t0}
			s := mk(t)
			b := &bigStore{workloads: spaces(20, 2)}
			// Each pass answers for the 5 namespaces whose turn it is, then
			// its time runs out. Which 5 are answered does not depend on
			// whose question reaches the store first: 4 parts are asked at
			// once, and the first 5 questions to arrive were once answered,
			// which in some runs were not the first 5 parts.
			var turn map[string]bool
			var mu sync.Mutex
			b.ask = func(ctx context.Context, ns string) error {
				mu.Lock()
				ok := turn[ns]
				mu.Unlock()
				if !ok {
					<-ctx.Done()
				}
				return ctx.Err()
			}
			// Four nights reach them all, and a fifth begins again. Each
			// namespace is passed over three nights in a row, which is when a
			// profile that is asked and not found goes.
			for night := range 5 {
				c.set(t0.Add(time.Duration(night) * 24 * time.Hour))
				mu.Lock()
				turn = map[string]bool{}
				for i := range 5 {
					turn[fmt.Sprintf("ns-%03d", (5*night+i)%20)] = true
				}
				mu.Unlock()
				got, err := b.passer(s, c, PassOptions{Catalogue: restartsOnly, Limits: limitsOf(1000, time.Second)}).Run(context.Background(), "c1")
				if err != nil {
					t.Fatal(err)
				}
				if got.State != PassPartial || got.Ended == nil || got.Profiled != 10 || got.Removed != 0 || !strings.Contains(got.Error, "15 of 20 parts were not reached") {
					t.Fatalf("night %d: %+v", night, got)
				}
				if by := perNamespace(t, s); len(by) != min(5*(night+1), 20) {
					t.Fatalf("after night %d %d of 20 namespaces have profiles", night, len(by))
				}
			}
		})
	}
}

// Parts too large for any budget do not keep the others from their turn:
// cut short with the whole budget, they wait for the rest.
func TestPartsTooLargeForTheBudgetLetTheOthersHaveTheirTurn(t *testing.T) {
	c := &clock{t: t0}
	s := NewMemory()
	b := &bigStore{workloads: spaces(12, 1)}
	b.ask = func(ctx context.Context, ns string) error {
		if ns < "ns-005" { // more of them than are asked at once
			<-ctx.Done()
		}
		return ctx.Err()
	}
	for night := range 3 {
		c.set(t0.Add(time.Duration(night) * 24 * time.Hour))
		if _, err := b.passer(s, c, PassOptions{Catalogue: restartsOnly, Limits: limitsOf(1000, 300*time.Millisecond)}).Run(context.Background(), "c1"); err != nil {
			t.Fatal(err)
		}
	}
	if by := perNamespace(t, s); len(by) != 7 {
		t.Fatalf("after three nights %d of the 7 other namespaces have profiles: %v", len(by), by)
	}
}

// A part that cannot be read leaves its profiles as they are, however many
// nights it fails; those of an object that is gone go after three, the
// rest of its namespace still there.
func TestAPartThatFailsKeepsItsProfilesAndAnObjectGoneLosesIts(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			c := &clock{t: t0}
			s := mk(t)
			b := &bigStore{workloads: map[string]int{"fails": 2, "shrinks": 2, "gone": 1}}
			failing := false
			b.ask = func(_ context.Context, ns string) error {
				if failing && ns == "fails" {
					return errors.New("the store did not answer")
				}
				return nil
			}
			run := func(night int) Pass {
				t.Helper()
				c.set(t0.Add(time.Duration(night) * 24 * time.Hour))
				got, err := b.passer(s, c, PassOptions{Catalogue: restartsOnly}).Run(context.Background(), "c1")
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			if got := run(0); got.State != PassDone || got.Profiled != 5 {
				t.Fatalf("the first night: %+v", got)
			}
			failing = true
			b.workloads["shrinks"] = 1
			delete(b.workloads, "gone")
			removed := 0
			for night := 1; night <= 5; night++ {
				got := run(night)
				if got.State != PassPartial || got.Error != "workload.restarts in fails: the store did not answer" {
					t.Fatalf("night %d: %+v", night, got)
				}
				if removed += got.Removed; night < 3 && removed != 0 || night >= 3 && removed != 2 {
					t.Fatalf("by night %d %d were removed", night, removed)
				}
			}
			if by := perNamespace(t, s); by["fails"] != 2 || by["shrinks"] != 1 || by["gone"] != 0 {
				t.Fatalf("left: %v", by)
			}
		})
	}
}

// A profile kept from before holds its place while its part does not
// answer, so that the cluster stays within the cap.
func TestTheProfilesNotReachedHoldTheirPlaces(t *testing.T) {
	it, _ := ItemOf("workload.restarts")
	var kept []Kept
	for i := range 4 {
		kept = append(kept, Kept{ID: fmt.Sprint("old-", i), WatchedFor: stats.WatchedCatalogue, CatalogueKey: it.Key, Metric: it.Metric, ObjectKind: "Deployment", Namespace: "a", Name: fmt.Sprint("w", i)})
	}
	var fresh []stats.Profile
	for i := range 5 {
		fresh = append(fresh, stats.Profile{WatchedFor: stats.WatchedCatalogue, CatalogueKey: it.Key, Metric: it.Metric, Object: firetest.Object{Kind: "Deployment", Namespace: "b", Name: fmt.Sprint("w", i)}})
	}
	got := share("c1", []*task{{item: &it, namespace: "a", unreached: true}, {item: &it, namespace: "b", out: fresh}}, kept, 6)
	if len(got.write) != 3 || got.capped != 2 || !slices.Equal(got.notRenewed, []string{"old-3"}) {
		t.Fatalf("%d written, %d left out, not renewed %v", len(got.write), got.capped, got.notRenewed)
	}
}

// An answer the store's caps cut is asked again in pieces: a namespace of
// more pods than one answer holds over two weeks has its profiles.
func TestANamespaceLargerThanOneAnswerIsProfiled(t *testing.T) {
	c := &clock{t: t0}
	s := NewMemory()
	b := &bigStore{workloads: spaces(1, 100), cutOver: 250_000}
	got, err := b.passer(s, c, PassOptions{Catalogue: restartsOnly}).Run(context.Background(), "c1")
	if err != nil || got.State != PassDone || got.Profiled != 100 {
		t.Fatalf("%+v %v", got, err)
	}
	p := s.profiles[profileKey{"c1", "workload.restarts", "kube_pod_container_status_restarts_total", "StatefulSet", "ns-000", "app-042"}]
	if want := int(History/Step) + 1; p.Samples != want {
		t.Fatalf("%d samples, want the whole history's %d, each once", p.Samples, want)
	}
	// More than a part may hold at once are read in pieces too (MX-48).
	b.workloads = spaces(1, 300)
	if got, err = b.passer(s, c, PassOptions{Catalogue: restartsOnly}).Run(context.Background(), "c1"); err != nil || got.State != PassDone || got.Profiled != 300 {
		t.Fatalf("%+v %v", got, err)
	}
}

// The flat objects of a part cost its two queries of extremes once, not
// two for each.
func TestTheFlatObjectsOfAPartShareTheirQueries(t *testing.T) {
	c := &clock{t: t0}
	s := NewMemory()
	b := &bigStore{workloads: spaces(1, 50), flat: true}
	got, err := b.passer(s, c, PassOptions{Catalogue: restartsOnly}).Run(context.Background(), "c1")
	if err != nil || got.Profiled != 50 || b.ranges != 3 {
		t.Fatalf("%d range queries for 50 flat workloads: %+v %v", b.ranges, got, err)
	}
	if list, _ := s.Plain(context.Background(), "c1"); list[0].Kind != stats.ProfileConstant || *list[0].Constant != 1 {
		t.Fatalf("a flat workload's profile: %+v", list[0])
	}
}

// 20,000 profiles, the cap as built in: the pass, the writes, the reads of
// a look and the page's, each in a bounded number of statements; what is
// known of the objects is read once, not for each profile.
func TestTwentyThousandProfiles(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			c := &clock{t: t0}
			s := mk(t)
			b := &bigStore{workloads: spaces(250, 20)}
			asked := 0
			items := slices.DeleteFunc(Catalogue(), func(it Item) bool { return it.ObjectKind != ObjectWorkload })
			// 5,000 workloads, each with a series of every item: what the cap
			// leaves out grows with the items (5 until MX-80, 7 since).
			capped := 5000*len(items) - DefaultPerCluster
			o := PassOptions{
				Catalogue: func() []Item { return slices.Clone(items) },
				Cases: func(context.Context, string, time.Time, time.Time) (func(...firetest.Object) []stats.Span, error) {
					asked++
					return func(...firetest.Object) []stats.Span {
						return []stats.Span{{From: t0.Add(-48 * time.Hour), To: t0.Add(-47 * time.Hour), Ref: "C-7"}}
					}, nil
				},
			}
			for night := range 2 {
				c.set(t0.Add(time.Duration(night) * 24 * time.Hour))
				began := time.Now()
				got, err := b.passer(s, c, o).Run(ctx, "c1")
				if err != nil || got.State != PassDone || got.Profiled != DefaultPerCluster || got.Capped != capped || got.Removed != 0 {
					t.Fatalf("night %d: %+v %v", night, got, err)
				}
				t.Logf("night %d: %s for %d queries", night, time.Since(began), got.Queries)
			}
			if asked != 2 {
				t.Errorf("the cases were read %d times in two passes", asked)
			}
			for what, read := range map[string]func() (int, error){
				"a look's":     func() (int, error) { l, err := s.List(ctx, "c1"); return len(l), err },
				"the CSV's":    func() (int, error) { l, err := s.Plain(ctx, "c1"); return len(l), err },
				"the review's": func() (int, error) { r, err := s.Review(ctx, "c1", t0, 100); return r.Profiles, err },
			} {
				began := time.Now()
				if n, err := read(); err != nil || n != DefaultPerCluster {
					t.Fatalf("%s read: %d %v", what, n, err)
				}
				t.Logf("%s read: %s", what, time.Since(began))
			}
			for ns, n := range perNamespace(t, s) {
				if n != 80 {
					t.Fatalf("%s has %d profiles, want 80", ns, n)
				}
			}
			// The cap keeps the workloads' first items: sockets and open
			// files, the last, take no place of their vCPU (MX-80).
			list, _ := s.Plain(ctx, "c1")
			kept := map[string]int{}
			for _, p := range list {
				kept[p.CatalogueKey]++
			}
			first := []string{"workload.memory-floor", "workload.threads", "workload.cpu-throttling", "workload.cpu"}
			for _, it := range items {
				if want := map[bool]int{true: 5000, false: 0}[slices.Contains(first, it.Key)]; kept[it.Key] != want {
					t.Errorf("%s: %d profiles kept, want %d", it.Key, kept[it.Key], want)
				}
			}
		})
	}
}

// The limits are options, as built in and within their bounds; a pass
// never runs so long that another replica takes it for dead.
func TestTheLimitsAreOptions(t *testing.T) {
	if MaxPassMinutes*time.Minute >= StaleAfter {
		t.Errorf("a pass may run for %d minutes, and is taken for dead after %s", MaxPassMinutes, StaleAfter)
	}
	set, ok := OptionGroup.Set(OptionSet)
	if !ok || set.Link != OptionLink || len(set.Options) != 2 {
		t.Fatalf("the set: %+v", set)
	}
	for id, want := range map[string][3]float64{OptionPerCluster: {20_000, 100, 100_000}, OptionPassMinutes: {60, 5, 300}} {
		o, _, ok := OptionGroup.Option(id)
		if !ok || o.Kind != options.Int || fmt.Sprint(o.Default) != fmt.Sprint(int(want[0])) || !o.Bounded || o.Min != want[1] || o.Max != want[2] {
			t.Errorf("%s: %+v", id, o)
		}
	}
	read := OptionReader(func(_ context.Context, id string) (int, error) {
		return map[string]int{OptionPerCluster: 500, OptionPassMinutes: 30}[id], nil
	})
	if l, err := read.Limits(context.Background()); err != nil || l != (Limits{PerCluster: 500, Budget: 30 * time.Minute}) {
		t.Errorf("read: %+v %v", l, err)
	}
	// What cannot be read is the built-in limits, and the pass runs.
	c := &clock{t: t0}
	b := &bigStore{workloads: spaces(1, 1)}
	got, err := b.passer(NewMemory(), c, PassOptions{Catalogue: restartsOnly, Limits: func(context.Context) (Limits, error) { return Limits{}, errors.New("the database is away") }}).Run(context.Background(), "c1")
	if err != nil || got.State != PassDone || got.Profiled != 1 {
		t.Errorf("with no option to read: %+v %v", got, err)
	}
}

// A pass names the first parts it could not read, and counts the rest.
func TestAPassNamesAFewOfItsFailures(t *testing.T) {
	it, _ := ItemOf("workload.restarts")
	var tasks []*task
	for i := range 9 {
		tasks = append(tasks, &task{item: &it, namespace: fmt.Sprint("n", i), err: errors.New("no answer")})
	}
	tasks = append(tasks, &task{item: &it, namespace: "late", unreached: true})
	got := whyPartial(tasks, nil, 5*time.Minute)
	if !strings.HasPrefix(got, "the time budget of 5 minutes ended: 1 of 10 parts were not reached") || !strings.Contains(got, "in n4: no answer; and 4 more of 10 parts could not be read") ||
		strings.Contains(got, "in n5") {
		t.Fatal(got)
	}
}
