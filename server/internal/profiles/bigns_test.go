package profiles

import (
	"context"
	"fmt"
	"maps"
	"math"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/prometheus/model/labels"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- Very large namespaces (MX-48) ---
//
// Made-up clusters of any size, on a fake store that enforces the client's
// caps: 1,000 series, 250,000 points and 32 MiB an answer, 8 KiB a request
// (fakestore_test.go). One test reads the simulated Prometheus instead,
// whose engine is the real one, through the metrics client itself. The same
// cluster read with no caps says what the whole gives.

// madePod is a pod of a made-up cluster, there from from to to (zero: all
// along).
type madePod struct {
	namespace, kind, owner, name string
	from, to                     time.Time
	seed                         int
}

const genLetters = "bcdfghjklmnpqrstvwxz2456789"

// suffix is n letters as Kubernetes makes them, from a number.
func suffix(v, n int) string {
	b := make([]byte, n)
	x := uint64(v)*2654435761 + 97
	for i := range b {
		b[i] = genLetters[x%uint64(len(genLetters))]
		x = x/uint64(len(genLetters)) + uint64(v+i)*40503
	}
	return string(b)
}

// made are the pods of one workload. A Deployment's are replaced whole as
// often as rollouts says, each generation from a ReplicaSet of its own.
func made(namespace, kind, owner string, replicas, rollouts int, now time.Time) []madePod {
	var out []madePod
	life := History / time.Duration(max(rollouts, 1))
	for g := range max(rollouts, 1) {
		for i := range replicas {
			p := madePod{namespace: namespace, kind: kind, owner: owner, seed: len(owner)*1000 + g*replicas + i}
			switch kind {
			case "StatefulSet":
				p.name = fmt.Sprintf("%s-%d", owner, i)
			case "Deployment":
				p.kind, p.owner = "ReplicaSet", owner+"-"+suffix(g+len(owner), 9)
				p.name = p.owner + "-" + suffix(g*replicas+i, 5)
			case "Job":
				p.owner = fmt.Sprintf("%s-%d", owner, i)
				p.name = p.owner + "-" + suffix(i, 5)
				p.from = now.Add(-History + time.Duration(i)*time.Hour)
				p.to = p.from.Add(40 * time.Minute)
			default:
				p.name = owner + "-" + suffix(i, 5)
			}
			if rollouts > 1 {
				p.from = now.Add(-History + time.Duration(g)*life)
				if g < rollouts-1 {
					p.to = p.from.Add(life)
				}
			}
			out = append(out, p)
		}
	}
	return out
}

// madeSeries are the pods' series, a sample every step: what the
// catalogue's memory and restarts read, the pods' owners, and an
// application's two, queue_limit (which never changes but on a workload
// called moves) and drops_total.
func madeSeries(pods []madePod, now time.Time, step time.Duration) []promsim.Generated {
	var out []promsim.Generated
	sets := map[string]bool{}
	for _, p := range pods {
		there := func(t time.Time) bool { return !t.Before(p.from) && (p.to.IsZero() || t.Before(p.to)) }
		add := func(ls map[string]string, value func(t time.Time) float64) {
			ls["namespace"] = p.namespace
			out = append(out, promsim.Generated{Labels: ls, From: now.Truncate(Step).Add(-History - time.Hour), Step: step, Value: func(t time.Time) (float64, bool) {
				if !there(t) {
					return 0, false
				}
				return value(t), true
			}})
		}
		one := func(v float64) func(time.Time) float64 { return func(time.Time) float64 { return v } }
		seed := p.seed
		add(map[string]string{"__name__": "container_memory_working_set_bytes", "pod": p.name, "container": "app"}, func(t time.Time) float64 {
			n := t.Unix() / 300
			return 1e8 + float64(seed*7919%1000)*1e5 + 2e6*float64((n*int64(seed%7+3)+int64(seed))%48)
		})
		add(map[string]string{"__name__": "kube_pod_container_resource_limits", "pod": p.name, "container": "app", "resource": "memory"}, one(1e9+float64(seed)))
		restarts := one(0)
		if p.namespace != "quiet" && seed%5 == 0 {
			restarts = func(t time.Time) float64 { return float64((t.Unix()/86400 + int64(seed)) % 9) }
		}
		add(map[string]string{"__name__": "kube_pod_container_status_restarts_total", "pod": p.name, "container": "app"}, restarts)
		add(map[string]string{"__name__": "kube_pod_info", "pod": p.name, "node": "w-01", "created_by_kind": p.kind, "created_by_name": p.owner}, one(1))
		limit := one(float64(len(p.owner)))
		if strings.HasPrefix(p.owner, "moves") && seed%2 == 0 {
			limit = func(t time.Time) float64 {
				if t.After(now.Add(-50*time.Hour)) && t.Before(now.Add(-49*time.Hour)) {
					return 99
				}
				return 5
			}
		}
		add(map[string]string{"__name__": "queue_limit", "pod": p.name}, limit)
		add(map[string]string{"__name__": "drops_total", "pod": p.name}, one(float64(seed%2)))
		if p.kind == "ReplicaSet" && !sets[p.owner] {
			sets[p.owner] = true
			add(map[string]string{"__name__": "kube_replicaset_owner", "replicaset": p.owner, "owner_kind": "Deployment", "owner_name": p.owner[:strings.LastIndexByte(p.owner, '-')]}, one(1))
		}
	}
	return out
}

// tally is a querier that counts what is asked, and what came back.
type tally struct {
	q  firetest.Querier
	mu sync.Mutex
	// queries, ranges and cut count the questions, those over time and the
	// answers that were cut; now and most those under way.
	queries, ranges, cut, now, most int
	asked                           []string
	fail                            func(query string, r *metrics.Range) error
}

func (y *tally) begin(query string, r *metrics.Range) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.queries++
	if r != nil {
		y.ranges++
	}
	y.now++
	y.most = max(y.most, y.now)
	y.asked = append(y.asked, query)
	if y.fail != nil {
		return y.fail(query, r)
	}
	return nil
}

func (y *tally) end(res metrics.Result) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.now--
	if len(res.Cut) > 0 {
		y.cut++
	}
}

func (y *tally) Query(ctx context.Context, q string, at time.Time) (res metrics.Result, err error) {
	defer func() { y.end(res) }()
	if err := y.begin(q, nil); err != nil {
		return metrics.Result{}, err
	}
	return y.q.Query(ctx, q, at)
}

func (y *tally) QueryRange(ctx context.Context, q string, r metrics.Range) (res metrics.Result, err error) {
	defer func() { y.end(res) }()
	if err := y.begin(q, &r); err != nil {
		return metrics.Result{}, err
	}
	return y.q.QueryRange(ctx, q, r)
}

// madeStore is a made-up cluster's store as the console reads it, and as
// it would be read with no caps on an answer.
func madeStore(gens []promsim.Generated) (capped, whole *tally) {
	return &tally{q: newFakeStore(gens, false)}, &tally{q: newFakeStore(gens, true)}
}

// engineStore is the same cluster's store on the simulated Prometheus, read
// through the metrics client with its caps.
func engineStore(t *testing.T, c *clock, gens []promsim.Generated) *tally {
	t.Helper()
	p, err := promsim.New(promsim.Options{Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	p.AddGenerated("made", gens, nil)
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	sc, err := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{})
	if err != nil {
		t.Fatal(err)
	}
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The time is the test machine's, not the store's.
	return &tally{q: firetest.Bind(metrics.NewClient(tr, metrics.Limits{Timeout: 5 * time.Minute, Wait: 5 * time.Minute}, nil, nil, c.now), sc)}
}

// itemsOf is a catalogue of some items.
func itemsOf(keys ...string) CatalogueFunc {
	return func() []Item {
		var out []Item
		for _, k := range keys {
			it, ok := ItemOf(k)
			if !ok {
				panic(k)
			}
			out = append(out, it)
		}
		return out
	}
}

// everyPoint and everyCycle stand in for the statistics: their figures
// change with any point they are given, its moment, or its order. The real
// ones cost most of a large test's time.
func everyPoint(points []metrics.Point, _ time.Duration, _ bool, _ []stats.Span, _ time.Time) stats.Profile {
	pr := stats.Profile{Kind: stats.ProfileNoisy, Min: math.Inf(1), Max: math.Inf(-1)}
	for i, p := range points {
		pr.Min, pr.Max = min(pr.Min, p.V), max(pr.Max, p.V)
		pr.Median += p.V * float64(i%97+1)
		pr.MAD += p.V * float64(p.T.Unix()/300%89+1)
	}
	if len(points) > 0 && pr.Min == pr.Max {
		v := pr.Min
		pr.Kind, pr.Constant = stats.ProfileConstant, &v
	}
	return pr
}

func everyCycle(points []metrics.Point, step time.Duration) (time.Duration, bool) {
	sum := 0.0
	for i, p := range points {
		sum += p.V * float64(i%83+1)
	}
	return time.Duration(math.Mod(sum, 1e6))*time.Second + step, len(points) > 1
}

// passOver runs a pass on a made-up store, and gives its profiles as they
// were kept.
func passOver(t *testing.T, c *clock, q firetest.Querier, o PassOptions, holding func(int)) (Pass, []stats.Profile) {
	t.Helper()
	s := NewMemory()
	o.Store, o.Now = s, c.now
	o.Classify, o.Cycle = everyPoint, everyCycle
	o.Querier = func(context.Context, string) (firetest.Querier, time.Duration, error) {
		return q, 30 * time.Second, nil
	}
	p := NewPasser(o)
	p.holding = holding
	got, err := p.Run(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.List(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	for i := range list {
		list[i].ID, list[i].PassID = "", ""
	}
	return got, list
}

// sameProfiles compares what two passes kept.
func sameProfiles(t *testing.T, got, want []stats.Profile) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%d profiles, want %d", len(got), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("read in pieces:\n%+v\nread whole:\n%+v", got[i], want[i])
		}
	}
}

// What a large namespace's profiles are does not depend on how it is read:
// in pieces they are, to the last figure, those of the whole. The points a
// part holds at once stay within maxPoints, and no more than its four
// parts ask at a time.
func TestALargeNamespaceReadInPiecesHasTheProfilesOfTheWhole(t *testing.T) {
	c := &clock{t: t0}
	now := t0
	several := func(n int, f func(i int) []madePod) (out []madePod) {
		for i := range n {
			out = append(out, f(i)...)
		}
		return out
	}
	workloads := itemsOf("workload.memory-floor", "workload.restarts")
	// Workloads of every size and kind, beside 300 pods of Jobs, whose names
	// begin as the workloads' do.
	everySize := slices.Concat(made("shop", "Deployment", "web", 90, 3, now), made("shop", "StatefulSet", "web-db", 30, 1, now),
		made("shop", "DaemonSet", "agent", 60, 1, now), made("shop", "Job", "web-import", 300, 1, now), made("shop", "Deployment", "moves", 20, 2, now),
		several(40, func(i int) []madePod { return made("shop", "Deployment", fmt.Sprintf("svc-%02d", i), 3, 1, now) }),
		made("quiet", "StatefulSet", "still", 5, 1, now), made("small", "StatefulSet", "db", 3, 1, now))
	all := PassOptions{Catalogue: workloads, Watched: func(context.Context, string) ([]string, error) { return []string{"shop", "small"}, nil },
		Signatures: func(context.Context) ([]SignatureMetric, error) {
			return []SignatureMetric{{Metric: "queue_limit"}, {Metric: "drops_total", Namespace: "shop"}}, nil
		}}
	for name, test := range map[string]struct {
		pods []madePod
		o    PassOptions
		// profiles is how many there must be.
		profiles int
		// engine reads the last days of it on the simulated Prometheus, in
		// pieces: the whole is the fake store's, so the two agree.
		engine time.Duration
	}{
		// Two items and queue_limit on 46 workloads, and drops_total on all
		// but the one of the namespace that is not watched: a metric both
		// watched and a signature's has one profile.
		"workloads of every size": {pods: everySize, o: all, profiles: 3*46 + 45},
		"workloads of several sizes, on the engine": {
			pods: slices.Concat(made("shop", "Deployment", "web", 40, 3, now), made("shop", "StatefulSet", "web-db", 20, 1, now), made("shop", "Job", "web-import", 60, 1, now),
				several(10, func(i int) []madePod { return made("shop", "Deployment", fmt.Sprintf("svc-%02d", i), 3, 1, now) }), made("small", "StatefulSet", "db", 3, 1, now)),
			o: PassOptions{Catalogue: itemsOf("workload.restarts"), Signatures: func(context.Context) ([]SignatureMetric, error) {
				return []SignatureMetric{{Metric: "queue_limit"}}, nil
			}}, profiles: 2 * 13, engine: 10 * 24 * time.Hour,
		},
		"one workload of 600 pods": {
			pods: made("shop", "StatefulSet", "engine", 600, 1, now), o: PassOptions{Catalogue: workloads}, profiles: 2,
		},
		"a flat workload of 300 pods": {
			pods: made("quiet", "StatefulSet", "engine", 300, 1, now), o: PassOptions{Catalogue: workloads}, profiles: 2,
		},
		"2,520 pods over 14 days, each replaced daily": {
			pods: several(5, func(i int) []madePod { return made("shop", "Deployment", "svc-"+suffix(i, 4), 36, 14, now) }),
			o:    PassOptions{Catalogue: workloads}, profiles: 10,
		},
		// More objects than one shard has room for.
		"600 workloads of one pod": {
			pods:     several(600, func(i int) []madePod { return made("shop", "StatefulSet", fmt.Sprintf("app-%03d", i), 1, 1, now) }),
			o:        PassOptions{Catalogue: itemsOf("workload.restarts")},
			profiles: 600,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gens := madeSeries(test.pods, now, Step)
			capped, whole := madeStore(gens)
			if test.engine > 0 {
				capped = engineStore(t, c, gens)
				test.o.Reach = func(context.Context, string) (time.Time, bool) { return now.Add(-test.engine), true }
			}
			// A span on one pod is left out of its workload's profiles.
			on := firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: test.pods[0].namespace, Name: test.pods[0].name}
			test.o.Abnormal = func(context.Context, string, time.Time, time.Time) ([]ObjectSpan, error) {
				spans := []ObjectSpan{{Object: on, Span: stats.Span{From: now.Add(-51 * time.Hour), To: now.Add(-48 * time.Hour), Reason: stats.SpanAlert}}}
				for _, p := range test.pods {
					if strings.HasPrefix(p.owner, "moves") {
						o := on
						o.Name = p.name
						spans = append(spans, ObjectSpan{Object: o, Span: spans[0].Span})
						break
					}
				}
				return spans, nil
			}
			_, want := passOver(t, c, whole, test.o, nil)
			if len(want) != test.profiles {
				t.Fatalf("read whole there are %d profiles, want %d", len(want), test.profiles)
			}
			var mu sync.Mutex
			most := 0
			pass, got := passOver(t, c, capped, test.o, func(n int) { mu.Lock(); most = max(most, n); mu.Unlock() })
			if pass.State != PassDone || pass.Error != "" {
				t.Fatalf("the pass: %+v", pass)
			}
			sameProfiles(t, got, want)
			if most == 0 || most > maxPoints {
				t.Errorf("a part held %d points at once, want at most %d", most, maxPoints)
			}
			if capped.most > InFlight {
				t.Errorf("%d queries at once", capped.most)
			}
			t.Logf("%d pods: %d queries (%d cut), %d read whole; at most %d points held", len(test.pods), capped.queries, capped.cut, whole.queries, most)
			// The order the cap deals the places in is the whole's too.
			test.o.Limits = limitsOf(MinPerCluster, time.Hour)
			if test.profiles > MinPerCluster && len(test.pods) != test.profiles {
				_, want = passOver(t, c, whole, test.o, nil)
				_, got = passOver(t, c, capped, test.o, nil)
				sameProfiles(t, got, want)
			}
		})
	}
}

// Every pod is tied to its workload however many there are: the answers
// about owners and limits are read whole, in pieces.
func TestThePodsOfALargeNamespaceAreAllTied(t *testing.T) {
	pods := slices.Concat(made("shop", "Deployment", "web", 700, 2, t0), made("shop", "StatefulSet", "db", 1100, 1, t0))
	gens := slices.DeleteFunc(madeSeries(pods, t0, time.Hour), func(g promsim.Generated) bool {
		return !strings.HasPrefix(g.Labels["__name__"], "kube_")
	})
	capped, _ := madeStore(gens)
	for _, ns := range []string{"shop", ""} {
		o := NewOwners(capped, nil, t0, History)
		if err := o.Learn(context.Background(), ns); err != nil {
			t.Fatal(err)
		}
		count := map[string]int{}
		for _, p := range pods {
			if wl, ok := o.Workload(p.namespace, p.name); ok {
				count[wl.Kind+"/"+wl.Name]++
			}
		}
		if want := map[string]int{"Deployment/web": 1400, "StatefulSet/db": 1100}; !maps.Equal(count, want) {
			t.Errorf("asked of %q, the pods tied: %v, want %v", ns, count, want)
		}
	}
	// The greatest limit is the last pod's of those there now.
	r := &run{q: &counting{q: capped}, from: t0.Add(-History), to: t0, owners: NewOwners(capped, nil, t0, History)}
	it, _ := ItemOf("workload.memory-floor")
	limits, err := r.limits(context.Background(), it, "shop")
	if err != nil || limits["StatefulSet/shop/db"] != 1e9+2000+1099 || limits["Deployment/shop/web"] != 1e9+3000+1399 {
		t.Errorf("the limits: %v %v", limits, err)
	}
}

// Claims and nodes are read in pieces as pods are.
func TestManyClaimsAndNodesAreProfiled(t *testing.T) {
	c := &clock{t: t0}
	var gens []promsim.Generated
	for i := range 320 {
		add := func(ls map[string]string, v func(n int64) float64) {
			gens = append(gens, promsim.Generated{Labels: ls, From: t0.Add(-History - time.Hour), Step: Step, Value: func(t time.Time) (float64, bool) { return v(t.Unix() / 300), true }})
		}
		saw := func(n int64) float64 { return float64(1000 + (n*int64(i%5+1)+int64(i))%40) }
		claim, instance, node := fmt.Sprintf("data-db-%d", i), fmt.Sprintf("198.51.%d.%d:9100", i/200, i%200+1), fmt.Sprintf("node-%03d", i)
		add(map[string]string{"__name__": "kubelet_volume_stats_used_bytes", "namespace": "shop", "persistentvolumeclaim": claim}, saw)
		add(map[string]string{"__name__": "kubelet_volume_stats_capacity_bytes", "namespace": "shop", "persistentvolumeclaim": claim}, func(int64) float64 { return float64(5000 + i) })
		add(map[string]string{"__name__": "kube_persistentvolumeclaim_info", "namespace": "shop", "persistentvolumeclaim": claim}, func(int64) float64 { return 1 })
		add(map[string]string{"__name__": "node_nf_conntrack_entries", "instance": instance}, saw)
		add(map[string]string{"__name__": "node_nf_conntrack_entries_limit", "instance": instance}, func(int64) float64 { return float64(9000 + i) })
		add(map[string]string{"__name__": "kube_node_info", "node": node, "internal_ip": strings.TrimSuffix(instance, ":9100")}, func(int64) float64 { return 1 })
	}
	capped, whole := madeStore(gens)
	o := PassOptions{Catalogue: itemsOf("node.conntrack", "volume.space"), Namespaces: func(context.Context, string) ([]string, error) { return []string{"shop"}, nil },
		Signatures: func(context.Context) ([]SignatureMetric, error) {
			return []SignatureMetric{{Metric: "node_nf_conntrack_entries"}}, nil
		}}
	_, want := passOver(t, c, whole, o, nil)
	pass, got := passOver(t, c, capped, o, nil)
	if pass.State != PassDone || len(want) != 3*320 {
		t.Fatalf("%+v, %d read whole", pass, len(want))
	}
	sameProfiles(t, got, want)
}

// A namespace one answer holds costs what it did before it could be read
// in pieces: these are the numbers of that build, and one question more for
// each metric with constant series, since when each object has it.
func TestASmallNamespaceAsksNoMoreThanBefore(t *testing.T) {
	c := &clock{t: t0}
	for _, test := range []struct {
		name string
		pods []madePod
		// before is how many queries the same pass asked before MX-48.
		before int
		// constants is how many metrics have constant series.
		constants int
	}{
		{"3 pods", made("shop", "StatefulSet", "db", 3, 1, t0), 17, 2},
		{"50 pods, flat restarts", made("quiet", "Deployment", "web", 50, 1, t0), 19, 2},
		{"55 pods, half of them replaced", slices.Concat(made("shop", "Deployment", "web", 27, 2, t0), made("shop", "StatefulSet", "db", 1, 1, t0)), 19, 2},
	} {
		capped, _ := madeStore(madeSeries(test.pods, t0, Step))
		pass, _ := passOver(t, c, capped, PassOptions{Catalogue: itemsOf("workload.memory-floor", "workload.restarts"),
			Watched: func(context.Context, string) ([]string, error) { return []string{test.pods[0].namespace}, nil },
			Signatures: func(context.Context) ([]SignatureMetric, error) {
				return []SignatureMetric{{Metric: "queue_limit"}}, nil
			}}, nil)
		if pass.State != PassDone || capped.queries > test.before+test.constants || pass.Queries != capped.queries {
			t.Errorf("%s: %d queries, %d before: %+v", test.name, capped.queries, test.before, pass)
		}
		t.Logf("%s: %d queries, %d before", test.name, capped.queries, test.before)
	}
}

// One pod with more series of a metric than an answer keeps cannot be read
// whole: what it is of is not watched for that metric, the rest is, and
// the pass says the namespace and how many.
func TestAnAnswerThatStaysCutIsSaid(t *testing.T) {
	c := &clock{t: t0}
	gens := madeSeries(slices.Concat(made("shop", "StatefulSet", "db", 2, 1, t0), made("shop", "StatefulSet", "wide", 1, 1, t0)), t0, time.Hour)
	for i := range 1500 {
		gens = append(gens, promsim.Generated{Labels: map[string]string{"__name__": "queue_limit", "namespace": "shop", "pod": "wide-0", "shard": fmt.Sprint(i)},
			From: t0.Add(-History), Step: time.Minute, Value: func(time.Time) (float64, bool) { return 7, true }})
	}
	capped, _ := madeStore(gens)
	pass, got := passOver(t, c, capped, PassOptions{Catalogue: itemsOf("workload.restarts"),
		Watched: func(context.Context, string) ([]string, error) { return []string{"shop"}, nil }}, nil)
	const want = "in shop 1,000 of 1,501 series of queue_limit could be read: one name there has more of them than an answer of the store keeps, and what they are of is left out"
	if pass.State != PassPartial || pass.Error != want {
		t.Fatalf("the pass: %s, %q", pass.State, pass.Error)
	}
	watched := map[string]int{}
	for _, p := range got {
		if p.WatchedFor == stats.WatchedNamespace {
			watched[p.Metric+" of "+p.Object.Name] = p.Series
		}
	}
	if want := map[string]int{"queue_limit of db": 2, "drops_total of db": 2, "drops_total of wide": 1}; !maps.Equal(watched, want) {
		t.Errorf("watched: %v, want %v", watched, want)
	}
}

// What is left out is said for a few answers, and counted for the rest.
func TestAPassNamesAFewOfTheAnswersCut(t *testing.T) {
	var shorts []Short
	for i := range 7 {
		shorts = append(shorts, Short{Namespace: fmt.Sprint("n", i), Metric: "x", Kept: 1000, Of: 1234567})
	}
	shorts[1].Namespace = ""
	got := whyPartial(nil, shorts, time.Hour)
	if !strings.HasPrefix(got, "in n0 1,000 of 1,234,567 series of x could be read") || !strings.Contains(got, "; on the cluster 1,000 of") ||
		!strings.HasSuffix(got, "; and 2 more answers of the store were cut") || strings.Contains(got, "in n5") {
		t.Fatal(got)
	}
}

// A query the store does not answer in time is asked again shorter, once
// a part, and the rest of the part as short: a store that answers nothing
// in time costs a part two queries.
func TestAPartTooSlowToReadAtOnceIsReadShorter(t *testing.T) {
	c := &clock{t: t0}
	for _, n := range []int{4, 70} {
		capped, whole := madeStore(madeSeries(made("shop", "StatefulSet", "db", n, 1, t0), t0, Step))
		o := PassOptions{Catalogue: itemsOf("workload.restarts")}
		_, want := passOver(t, c, whole, o, nil)
		late := func(longest time.Duration) func(string, *metrics.Range) error {
			return func(_ string, r *metrics.Range) error {
				if r != nil && r.End.Sub(r.Start) > longest {
					return &metrics.TimeoutError{After: 20 * time.Second}
				}
				return nil
			}
		}
		capped.fail = late(5 * 24 * time.Hour)
		pass, got := passOver(t, c, capped, o, nil)
		if pass.State != PassDone {
			t.Fatalf("%d pods: %+v", n, pass)
		}
		sameProfiles(t, got, want)
		capped.fail, capped.ranges = late(0), 0
		if pass, _ := passOver(t, c, capped, o, nil); pass.State != PassFailed || capped.ranges != 2 || !strings.Contains(pass.Error, "did not answer within 20s") {
			t.Fatalf("a store that answers nothing in time: %d range queries, %+v", capped.ranges, pass)
		}
	}
}

// The owners of a namespace that could not be read are asked again, and
// are not taken for none: its next parts would lose their profiles.
func TestTheOwnersThatFailedAreAskedAgain(t *testing.T) {
	c := &clock{t: t0}
	capped, _ := madeStore(madeSeries(made("shop", "StatefulSet", "db", 2, 1, t0), t0, Step))
	failures := 0
	capped.fail = func(q string, _ *metrics.Range) error {
		if strings.Contains(q, "kube_pod_info") && strings.HasPrefix(q, "last") && failures == 0 {
			failures++
			return &metrics.StoreError{Status: 503, Message: "away"}
		}
		return nil
	}
	pass, got := passOver(t, c, capped, PassOptions{Catalogue: itemsOf("workload.memory-floor", "workload.restarts"),
		Namespaces: func(context.Context, string) ([]string, error) { return []string{"shop"}, nil }}, nil)
	if pass.State != PassPartial || len(got) != 1 {
		t.Fatalf("%d profiles: %+v", len(got), pass)
	}
}

func oneMatching(re string) func(string) bool {
	return labels.MustNewMatcher(labels.MatchRegexp, "pod", re).Matches
}

// A cover matches every name it is of and no other; a split's parts hold
// each name once, those never seen included.
func TestNamesAreCoveredAndSplit(t *testing.T) {
	var all []string
	for i := range 400 {
		all = append(all, fmt.Sprintf("web-%d", i), "web-"+suffix(i%9, 9)+"-"+suffix(i, 5), fmt.Sprintf("w.b-%d", i%50), "web-"+suffix(i, 2))
	}
	all = uniqueSorted(append(all, "web", "w", "we(b", "[web", "wéb-1", "wéb-2"))
	for _, size := range []int{1, 7, 90, len(all) - 1, len(all)} {
		for _, some := range chunked(all, size) {
			re := cover(some, without(all, some))
			if (re == "") != (len(some) == len(all)) {
				t.Fatalf("%d of %d names: %q", len(some), len(all), re)
			}
			if re == "" {
				continue
			}
			m := oneMatching(re)
			for _, n := range all {
				if m(n) != slices.Contains(some, n) {
					t.Fatalf("%q matches %q: %v", re, n, m(n))
				}
			}
		}
	}
	if re := cover([]string{"web-7c8b5-m9q4z", "web-7c8b5-x2k7p"}, []string{"db-0", "db-1"}); re != "w.*" {
		t.Errorf("a cover as short as it may be: %q", re)
	}
	for _, seen := range []int{2, 3, 50, 300} {
		for _, k := range []int{2, 4, 9} {
			names := map[string]int{"": 1}
			for _, n := range all[:seen] {
				names[n] = 1
			}
			parts := split("pod", names, k)
			if len(parts) < 2 || len(parts) > k {
				t.Fatalf("%d names in %d parts, want up to %d", seen, len(parts), k)
			}
			for _, n := range append(slices.Clone(all), "", "never-seen") {
				in := 0
				for _, m := range parts {
					if m.Matches(n) {
						in++
					}
				}
				if in != 1 {
					t.Fatalf("%q is in %d of the parts %v", n, in, parts)
				}
			}
		}
	}
	if split("pod", map[string]int{"web-0": 1000}, 3) != nil {
		t.Error("one name was split")
	}
}
