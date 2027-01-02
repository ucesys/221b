package home

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// The person of the examples is a SuperAdmin, and it is 07:00 on December
// 30, 2026 (docs/home-handover.md, The two examples, as data).
var (
	now      = time.Date(2026, 12, 30, 7, 0, 0, 0, time.UTC)
	lastHere = time.Date(2026, 12, 29, 17, 52, 0, 0, time.UTC)
	super    = Person{Writes: true, SuperAdmin: true, Cases: true, ReadsCases: true}
	reader   = Person{}
)

func at(clock string) time.Time {
	t, err := time.Parse("15:04", clock)
	if err != nil {
		panic(err)
	}
	return time.Date(2026, 12, 30, t.Hour(), t.Minute(), 0, 0, time.UTC)
}

func set(ns, name string) Object    { return Object{Kind: "StatefulSet", Namespace: ns, Name: name} }
func deploy(ns, name string) Object { return Object{Kind: "Deployment", Namespace: ns, Name: name} }
func pod(ns, name string) Object    { return Object{Kind: "Pod", Namespace: ns, Name: name} }
func node(name string) Object       { return Object{Kind: "Node", Name: name} }

// on puts a thing on a cluster of an environment.
func on(cluster, env string, things ...Thing) []Thing {
	for i := range things {
		things[i].Cluster, things[i].Env = cluster, env
		if things[i].ID == "" {
			things[i].ID = cluster + "/" + things[i].Title
		}
	}
	return things
}

func anAlert(title, sev string, began time.Time, o Object, workloads ...Object) Thing {
	return Thing{Kind: Alert, Title: title, Severity: sev, Began: began, Objects: []Object{o}, Workloads: workloads, NewCase: title}
}

func aNode(name string, began time.Time) Thing {
	t := anAlert(name+" stopped reporting", High, began, node(name))
	t.Node, t.Down = name, true
	return t
}

func aCase(n, priority int, title string, began time.Time, about ...Object) Thing {
	return Thing{ID: fmt.Sprintf("C-%d", n), Kind: Case, Ref: fmt.Sprintf("C-%d", n), Number: n, Priority: priority, Title: title, Began: began, Objects: about}
}

func anAnomaly(ref, title, sev string, began time.Time, o Object) Thing {
	return Thing{ID: ref, Kind: Anomaly, Ref: ref, Title: title, Severity: sev, Began: began, Objects: []Object{o}, Workloads: []Object{o}}
}

// drawnMorning is the first example: five rows.
func drawnMorning() []Thing {
	engine, executor := set("analytics", "engine"), set("analytics", "engine-executor")
	c41 := aCase(41, 1, "Executors lose the fabric at night", at("05:00"), executor)
	c41.Mine = true
	pc12 := Thing{ID: "PC-12", Kind: Proposal, Ref: "PC-12", Title: "raise the memory limit", Began: at("06:10"), Workloads: []Object{engine}, Cases: []Cover{{41, 1}}, Waits: true}
	a122 := anAnomaly("A-122", "Fabric drops", Medium, at("06:58"), pod("analytics", "engine-executor-3"))
	a122.Kind, a122.Workloads = Warning, []Object{executor}
	a122.Expect = &Expect{By: at("07:13"), Text: "The engine slows", Basis: "It did after 4 of the last 5 drops like this one"}
	things := on("lakehouse-prod", Production, c41, pc12,
		anAnomaly("A-118", "Memory starts to climb", Medium, at("03:54"), engine),
		anAnomaly("A-121", "Throughput drops by half", Medium, at("06:24"), executor),
		anAlert("engine-executor-3 crash-loops", High, at("06:33"), pod("analytics", "engine-executor-3"), executor),
		a122, aNode("worker-9", at("06:50")), aNode("worker-7", at("06:52")),
		anAlert("KubeMemoryOvercommit", Medium, at("05:04"), Object{}),
		anAlert("mailer-0 is pending", Medium, at("05:12"), pod("shop", "mailer-0"), set("shop", "mailer")),
		anAlert("search-1 is pending", Medium, at("05:20"), pod("shop", "search-1"), set("shop", "search")))
	run := Thing{ID: "run-1", Kind: Request, Title: "Run containerd-mirror v3 on 12 nodes", Began: at("16:40").Add(-24 * time.Hour), Waits: true, Does: "run"}
	for i := 1; i <= 12; i++ {
		run.Objects = append(run.Objects, node(fmt.Sprintf("worker-%d", i)))
	}
	things = append(things, on("lakehouse-prod", Production, run)...)
	c40 := aCase(40, 2, "Reports queue grows after the 02:00 import", at("02:04"), set("web", "reports"))
	c40.Reporter, c40.Due, c40.DueWhat = "Sam Ortiz", at("06:04"), "reply"
	things = append(things, on("lakehouse-staging", Staging, c40,
		anAlert("reports-0 is pending", Medium, at("05:59"), pod("web", "reports-0"), set("web", "reports")),
		anAlert("data-1 waits", Medium, at("05:40"), Object{Kind: "PersistentVolumeClaim", Namespace: "shop", Name: "data-1"}),
		anAlert("batch-7 is pending", Medium, at("05:48"), pod("jobs", "batch-7")))...)
	things = append(things, on("edge-dev", Development,
		anAnomaly("A-109", "The gateway now restarts twice an hour", Medium, at("07:00").Add(-48*time.Hour), deploy("web", "gateway")),
		aCase(37, 3, "The gateway's certificate expires", at("03:00").Add(-24*time.Hour)))...)
	return append(things, on("lab", "other", Thing{ID: "lab", Kind: Connection, Title: "lab cannot be reached", Began: at("04:10")})...)
}

// failedNode is the second: 47 alerts on one production cluster.
func failedNode() []Thing {
	crash := anAlert("api-1 crash-loops", High, at("04:00"), pod("shop", "api-1"), deploy("shop", "api"))
	crash.Node = "worker-001"
	pull := anAlert("web-1 cannot pull its image", High, at("04:05"), pod("web", "web-1"), deploy("web", "web"))
	pull.Node = "worker-002"
	things := []Thing{crash, pull, aNode("worker-037", at("06:00"))}
	for i := range 34 {
		p := anAlert(fmt.Sprintf("app-%d is unknown", i), High, at("06:00").Add(time.Duration(i)*time.Second), pod("apps", fmt.Sprintf("app-%d", i)), deploy("apps", fmt.Sprintf("app%d", i%20)))
		p.Node = "worker-037"
		things = append(things, p)
	}
	for i := range 6 {
		things = append(things, anAlert(fmt.Sprintf("batch-%d is pending", i), Medium, at("03:00").Add(time.Duration(i)*time.Minute), pod("jobs", fmt.Sprintf("batch-%d", i))))
	}
	for i := range 2 {
		n := anAlert(fmt.Sprintf("worker-%d is short of memory", i+100), Medium, at("05:00"), node(fmt.Sprintf("worker-%d", i+100)))
		n.Node = n.Objects[0].Name
		things = append(things, n, anAlert(fmt.Sprintf("data-%d waits", i), Medium, at("05:05"), Object{Kind: "PersistentVolumeClaim", Namespace: "shop", Name: fmt.Sprintf("data-%d", i)}))
	}
	return on("lakehouse-prod", Production, things...)
}

func rows(things []Thing, p Person) Result { return Rows(things, nil, p, now, lastHere) }

func titles(r Result) []string {
	out := []string{}
	for _, p := range r.Problems {
		out = append(out, p.Title)
	}
	return out
}

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %v\nwant %v", what, got, want)
	}
}

// accounted checks that each thing is in one row or in the counts.
func accounted(t *testing.T, things []Thing, r Result) {
	t.Helper()
	in := map[string]int{}
	for _, p := range r.Problems {
		for _, id := range p.things {
			in[id]++
		}
	}
	counted := 0
	for _, l := range r.Less {
		counted += l.Count
	}
	quiet := 0
	for _, x := range things {
		switch n := in[x.ID]; {
		case n > 1:
			t.Errorf("%s is in %d rows", x.ID, n)
		case n == 0 && countedAs(&x) == "":
			quiet++
		}
	}
	if len(in)+counted+quiet != len(things) {
		t.Errorf("%d in rows, %d counted and %d said elsewhere, of %d things", len(in), counted, quiet, len(things))
	}
}

func TestTheDrawnMorningIsFiveRows(t *testing.T) {
	things := drawnMorning()
	r := rows(things, super)
	eq(t, "the rows", titles(r), []string{"Executors lose the fabric at night", "worker-7 and worker-9 stopped reporting", "Run containerd-mirror v3 on 12 nodes",
		"Reports queue grows after the 02:00 import", "The gateway now restarts twice an hour"})
	accounted(t, things, r)
	if len(r.Problems) != 5 {
		t.FailNow()
	}
	var sev, steps, why []string
	for _, p := range r.Problems {
		sev, steps, why = append(sev, p.Severity), append(steps, strings.TrimSpace(p.Step.Do+" "+p.Step.What)), append(why, p.Step.Why)
	}
	eq(t, "the severities", sev, []string{High, High, Medium, Medium, Medium})
	eq(t, "the steps", steps, []string{"review change", "take", "review run", "take", "decide"})
	eq(t, "why", why, []string{"PC-12 waits for your approval", "No case yet", "Waits for your approval", "Nobody has it", "Waits for a decision"})
	eq(t, "less urgent", r.Less, []Less{{"alerts", 5}, {"cases", 1}})
	eq(t, "urgent, on production, new", []int{r.Urgent, r.Production, r.New}, []int{2, 2, 3})

	engine := r.Problems[0]
	eq(t, "what the engine's row holds", engine.Counts, Counts{Alerts: 1, Anomalies: 2, Warnings: 1})
	eq(t, "what ties it", engine.Tied, []string{"case", "workload"})
	eq(t, "what the case holds", engine.Holds, []string{"PC-12"})
	eq(t, "its key", engine.Key, "A-118")
	eq(t, "its objects", engine.Objects, []Object{set("analytics", "engine-executor")})
	if engine.Next == nil || !engine.Next.By.Equal(at("07:13")) {
		t.Errorf("what is expected: %+v", engine.Next)
	}
	eq(t, "its moments", len(engine.Moments), 4)
	nodes := r.Problems[1]
	eq(t, "the nodes", nodes.Objects, []Object{node("worker-7"), node("worker-9")})
	eq(t, "a case for each node", nodes.Step.Alerts, []any{"worker-9 stopped reporting", "worker-7 stopped reporting"})
	eq(t, "the report's moments", r.Problems[3].Moments[0].Text, "Sam Ortiz reports it")
}

func TestAFailedNodeIsOneRowOfItsPods(t *testing.T) {
	things := failedNode()
	eq(t, "the alerts", len(things), 47)
	r := rows(things, super)
	eq(t, "the rows", titles(r), []string{"api-1 crash-loops", "web-1 cannot pull its image", "worker-037 stopped reporting"})
	eq(t, "the node's alerts", r.Problems[2].Counts.Alerts, 35)
	eq(t, "less urgent", r.Less, []Less{{"alerts", 10}})
	eq(t, "the pods are one moment", len(r.Problems[2].Moments), 2)
	accounted(t, things, r)
}

func TestNodesDownTogether(t *testing.T) {
	r := rows(on("p", Production, aNode("a", at("06:00")), aNode("b", at("06:10")), aNode("c", at("06:11")), aNode("d", at("06:30"))), super)
	eq(t, "ten minutes from the first", titles(r), []string{"a and b stopped reporting", "c stopped reporting", "d stopped reporting"})
	r = rows(append(on("p", Production, aNode("a", at("06:00"))), on("q", Production, aNode("b", at("06:01")))...), super)
	eq(t, "of one cluster only", len(r.Problems), 2)
	// 221B gives each node a case of its own: the one exception to two
	// cases in a row (HM-02).
	r = rows(on("p", Production, aNode("a", at("06:00")), aNode("b", at("06:01")), aCase(1, 0, "a is down", at("06:05"), node("a")), aCase(2, 0, "b is down", at("06:06"), node("b"))), super)
	eq(t, "one row", titles(r), []string{"a and b stopped reporting"})
	eq(t, "with both cases", r.Problems[0].Step.Cases, []string{"C-1", "C-2"})
	// Two cases about one node are two problems.
	r = rows(on("p", Production, aNode("a", at("06:00")), aCase(1, 1, "a is down", at("06:05"), node("a")), aCase(2, 1, "a is slow", at("06:06"), node("a"))), super)
	eq(t, "two cases about one node", titles(r), []string{"a is down", "a is slow"})
	// One case that holds the alerts of two nodes, an hour apart, is one.
	a, b := aNode("a", at("05:00")), aNode("b", at("06:00"))
	a.Cases, b.Cases = []Cover{{1, 1}}, []Cover{{1, 1}}
	r = rows(on("p", Production, a, b, aCase(1, 1, "The rack", at("05:05"))), super)
	eq(t, "one case for both", len(r.Problems), 1)
}

// Each rule of what shares a row, in their order, and their limits.
func TestWhatSharesARow(t *testing.T) {
	web, db := deploy("shop", "web"), set("shop", "db")
	covered := anAlert("web-1 crash-loops", High, at("05:00"), pod("shop", "web-1"), web)
	covered.Cases = []Cover{{1, 2}}
	resolves := Thing{ID: "PC-1", Kind: Proposal, Ref: "PC-1", Title: "scale db", Began: at("05:30"), Workloads: []Object{db}, Cases: []Cover{{1, 2}}, Waits: true}
	both := Thing{ID: "PC-2", Kind: Proposal, Ref: "PC-2", Title: "move both", Began: at("05:40"), Workloads: []Object{web, db}, Waits: true}
	event := func(a Thing, e string) Thing { a.Event = e; return a }
	onNode := covered
	onNode.Node = "n1"
	named := anAnomaly("A-1", "slow", Medium, at("05:10"), db)
	named.Cases = []Cover{{1, 2}}
	for _, c := range []struct {
		name   string
		things []Thing
		want   []string // the ids of each row, sorted
	}{
		{"a case and the alert it covers", []Thing{aCase(1, 2, "a", at("04:00")), covered}, []string{"C-1 p/web-1 crash-loops"}},
		{"a case and the anomaly that names it", []Thing{aCase(1, 2, "a", at("04:00")), named}, []string{"A-1 C-1"}},
		{"the node before the case", []Thing{aCase(1, 2, "a", at("04:00")), onNode, aNode("n1", at("05:00"))}, []string{"C-1", "p/n1 stopped reporting p/web-1 crash-loops"}},
		{"the workload of the case", []Thing{aCase(1, 2, "a", at("04:00"), web), anAnomaly("A-1", "x", Medium, at("05:00"), web)}, []string{"A-1 C-1"}},
		{"the workload of its change", []Thing{aCase(1, 2, "a", at("04:00"), web), resolves, anAnomaly("A-1", "x", Medium, at("05:00"), db)}, []string{"A-1 C-1 PC-1"}},
		{"what joined pulls in nothing", []Thing{aCase(1, 2, "a", at("04:00"), web), both, anAnomaly("A-1", "x", Medium, at("05:00"), db)}, []string{"A-1", "C-1 PC-2"}},
		{"no case, one workload", []Thing{anAnomaly("A-1", "x", Medium, at("05:00"), web), covered2(web)}, []string{"A-1 p/web-2 crash-loops"}},
		{"a change ties each workload it changes", []Thing{anAnomaly("A-1", "x", Medium, at("05:00"), web), anAnomaly("A-2", "y", Medium, at("05:00"), db), both}, []string{"A-1 A-2 PC-2"}},
		{"two cases on one workload", []Thing{aCase(1, 2, "a", at("04:00"), web), aCase(2, 2, "b", at("04:10"), web)}, []string{"C-1", "C-2"}},
		{"the more severe case", []Thing{aCase(1, 2, "a", at("04:00"), web), aCase(2, 1, "b", at("04:10"), web), anAnomaly("A-1", "x", Medium, at("05:00"), web)}, []string{"A-1 C-2", "C-1"}},
		{"then the older", []Thing{aCase(1, 2, "a", at("04:20"), web), aCase(2, 2, "b", at("04:10"), web), anAnomaly("A-1", "x", Medium, at("05:00"), web)}, []string{"A-1 C-2", "C-1"}},
		{"one event", []Thing{event(anAnomaly("A-1", "x", Medium, at("05:00"), web), "e"), event(anAnomaly("A-2", "y", Medium, at("05:00"), db), "e")}, []string{"A-1 A-2"}},
		{"an event whose anomaly is in a case's row", []Thing{aCase(1, 2, "a", at("04:00"), web), event(anAnomaly("A-1", "x", Medium, at("05:00"), web), "e"), event(anAnomaly("A-2", "y", Medium, at("05:00"), db), "e")}, []string{"A-1 A-2 C-1"}},
		{"two that are no longer alone keep their rows", []Thing{aCase(1, 2, "a", at("04:00"), web), aCase(2, 2, "b", at("04:00"), db), event(anAnomaly("A-1", "x", Medium, at("05:00"), web), "e"), event(anAnomaly("A-2", "y", Medium, at("05:00"), db), "e")}, []string{"A-1 C-1", "A-2 C-2"}},
		{"a namespace and a minute tie nothing", []Thing{anAnomaly("A-1", "x", Medium, at("05:00"), web), anAnomaly("A-2", "y", Medium, at("05:00"), db)}, []string{"A-1", "A-2"}},
		{"the same volume claim", []Thing{anAnomaly("A-1", "fills up", Medium, at("05:00"), Object{Kind: "PersistentVolumeClaim", Namespace: "shop", Name: "d"}), aCase(1, 2, "a", at("04:00"), Object{Kind: "persistentvolumeclaim", Namespace: "shop", Name: "d"})}, []string{"A-1 C-1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			things := on("p", Production, slices.Clone(c.things)...)
			r := rows(things, super)
			got := []string{}
			for _, p := range r.Problems {
				ids := slices.Clone(p.things)
				slices.Sort(ids)
				got = append(got, strings.Join(ids, " "))
			}
			slices.Sort(got)
			eq(t, "the rows", got, c.want)
			accounted(t, things, r)
		})
	}
	// The same name on another cluster is another workload.
	r := rows(append(on("p", Production, anAnomaly("A-1", "x", Medium, at("05:00"), web)), on("q", Production, anAnomaly("A-2", "x", Medium, at("05:00"), web))...), super)
	eq(t, "two clusters", len(r.Problems), 2)
}

func covered2(web Object) Thing {
	return anAlert("web-2 crash-loops", High, at("05:00"), pod("shop", "web-2"), web)
}

// An analysis that names a case with the same cause moves nothing; the row
// carries the suggestion (HM-02).
func TestAnOpinionJoinsNothing(t *testing.T) {
	a, b := aCase(1, 2, "a", at("04:00"), deploy("shop", "web")), aCase(2, 2, "b", at("04:10"), deploy("shop", "api"))
	b.SameCause = []string{"C-1"}
	r := rows(on("p", Production, a, b), super)
	eq(t, "two rows", titles(r), []string{"a", "b"})
	eq(t, "the suggestion", r.Problems[1].SameCause, []string{"C-1"})
}

// Each line of what starts a row and what is only counted (HM-03).
func TestWhatStartsARow(t *testing.T) {
	web := deploy("shop", "web")
	acked := covered2(web)
	acked.Acked = true
	past := anAnomaly("A-1", "x", High, at("05:00"), web)
	past.Past = true
	warn := anAnomaly("A-1", "x", Low, at("05:00"), web)
	warn.Kind = Warning
	warned := warn
	warned.Severity = Medium
	request := func(waits, own bool) Thing {
		return Thing{ID: "r", Kind: Request, Title: "r", Began: at("05:00"), Does: "run", Waits: waits, Own: own}
	}
	lost := Thing{ID: "l", Kind: Connection, Title: "lost", Began: at("05:00")}
	for _, c := range []struct {
		name string
		env  string
		t    Thing
		row  string // its severity, "" for none
		less string
	}{
		{"P0", Production, aCase(1, 0, "x", at("05:00")), High, ""},
		{"P1", Production, aCase(1, 1, "x", at("05:00")), High, ""},
		{"P2", Production, aCase(1, 2, "x", at("05:00")), Medium, ""},
		{"P3", Production, aCase(1, 3, "x", at("05:00")), "", "cases"},
		{"P4", Production, aCase(1, 4, "x", at("05:00")), "", "cases"},
		{"an approval", Production, request(true, false), Medium, ""},
		{"their own request", Production, request(true, true), "", "requests"},
		{"a critical alert", Production, covered2(web), High, ""},
		{"an acknowledged one", Production, acked, "", "acknowledged"},
		{"a warning", Production, anAlert("w", Medium, at("05:00"), web), "", "alerts"},
		{"an anomaly rated high", Production, anAnomaly("A-1", "x", High, at("05:00"), web), High, ""},
		{"one that ended", Production, past, Medium, ""},
		{"rated medium", Production, anAnomaly("A-1", "x", Medium, at("05:00"), web), Medium, ""},
		{"rated low", Production, anAnomaly("A-1", "x", Low, at("05:00"), web), "", "anomalies"},
		{"an early warning", Production, warned, Medium, ""},
		{"a low one", Production, warn, "", "warnings"},
		{"a production cluster lost", Production, lost, High, ""},
		{"a staging one", Staging, lost, Medium, ""},
		{"a development one", Development, lost, "", ""},
		{"a lab", "other", lost, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			things := on("p", c.env, c.t)
			r := rows(things, super)
			sev, less := "", ""
			if len(r.Problems) == 1 {
				sev = r.Problems[0].Severity
			}
			if len(r.Less) == 1 {
				less = r.Less[0].What
			}
			eq(t, "the row and the count", []string{sev, less}, []string{c.row, c.less})
			accounted(t, things, r)
		})
	}
}

// A case's priority speaks for the alerts it covers, and for no other
// (HM-04).
func TestHowSevereARowIs(t *testing.T) {
	web := deploy("shop", "web")
	covered := covered2(web)
	covered.Cases = []Cover{{1, 3}}
	r := rows(on("p", Production, aCase(1, 3, "judged", at("04:00"), web), covered), super)
	eq(t, "a P3 case whose own alert is critical", len(r.Problems), 0)
	eq(t, "is counted, with its alert", r.Less, []Less{{"covered", 1}, {"cases", 1}})
	r = rows(on("p", Production, aCase(1, 3, "judged", at("04:00"), web), covered2(web)), super)
	if len(r.Problems) != 1 || r.Problems[0].Severity != High || r.Problems[0].Title != "judged" {
		t.Errorf("an alert that is only on its workload keeps its word: %+v", r.Problems)
	}
}

func TestTheOrder(t *testing.T) {
	made := func(name, env, sev string, began time.Time) []Thing {
		return on(env+"-cluster", env, anAnomaly(name, name, sev, began, deploy("shop", name)))
	}
	r := rows(slices.Concat(made("other", "other", High, at("01:00")), made("dev", Development, High, at("01:00")), made("staging", Staging, High, at("01:00")),
		made("newer", Production, High, at("03:00")), made("older", Production, High, at("02:00")), made("medium", Production, Medium, at("00:30"))), super)
	eq(t, "severity, environment, wait", titles(r), []string{"older", "newer", "staging", "dev", "other", "medium"})
	eq(t, "urgent, on production", []int{r.Urgent, r.Production}, []int{5, 2})
}

// Each line of the step's table, for each kind of person (HM-05).
func TestTheStep(t *testing.T) {
	web := deploy("shop", "web")
	admin := Person{Writes: true, Cases: true, ReadsCases: true}
	proposal := Thing{ID: "PC-1", Kind: Proposal, Ref: "PC-1", Title: "scale", Began: at("05:00"), Workloads: []Object{web}, Cases: []Cover{{1, 2}}, Waits: true}
	request := func(does string) Thing {
		return Thing{ID: "r", Kind: Request, Title: "r", Began: at("05:00"), Does: does, Waits: true}
	}
	with := func(c Thing, f func(*Thing)) Thing { f(&c); return c }
	c := aCase(1, 2, "x", at("05:00"), web)
	mine := with(c, func(c *Thing) { c.Mine, c.Assignee = true, "Ada" })
	covered := covered2(web)
	covered.Cases = []Cover{{9, 1}}
	for _, x := range []struct {
		name                       string
		things                     []Thing
		super, admin, reads, words string
	}{
		{"a change for its case", []Thing{mine, proposal}, "review", "review", "open", "PC-1 waits for your approval"},
		{"a run", []Thing{request("run")}, "review", "review", "open", "Waits for your approval"},
		{"a script", []Thing{request("script")}, "review", "review", "open", "Waits for your approval"},
		{"a cluster that is lost", []Thing{{ID: "l", Kind: Connection, Title: "lost", Began: at("05:00")}}, "check", "open", "open", "It cannot be reached"},
		{"a report that is theirs", []Thing{with(mine, func(c *Thing) { c.Reporter = "Sam" })}, "reply", "reply", "open", "Nobody has replied"},
		{"one they answered", []Thing{with(mine, func(c *Thing) { c.Reporter, c.Replied = "Sam", true })}, "open", "open", "open", "It is yours"},
		{"nobody's case", []Thing{with(c, func(c *Thing) { c.Fix = true })}, "take", "take", "open", "Nobody has it"},
		{"an alert with no case", []Thing{covered2(web)}, "take", "take", "open", "No case yet"},
		{"an alert and an anomaly", []Thing{covered2(web), anAnomaly("A-1", "x", High, at("04:00"), web)}, "take", "take", "open", "No case yet"},
		{"an alert of a case that is not here", []Thing{covered}, "open", "open", "open", "C-9 covers it"},
		{"an anomaly", []Thing{with(anAnomaly("A-1", "x", High, at("05:00"), web), func(a *Thing) { a.Says = "keep watching" })}, "decide", "decide", "open", "Wiggins says: keep watching"},
		{"a fix", []Thing{with(mine, func(c *Thing) { c.Fix = true })}, "fix", "fix", "open", "A fix is suggested"},
		{"somebody else's case", []Thing{with(c, func(c *Thing) { c.Assignee, c.Fix = "Dana", true })}, "open", "open", "open", "Dana has it"},
	} {
		t.Run(x.name, func(t *testing.T) {
			var got []string
			for _, p := range []Person{super, admin, reader} {
				r := Rows(on("p", Production, slices.Clone(x.things)...), nil, p, now, lastHere)
				if len(r.Problems) != 1 {
					t.Fatalf("rows: %+v", r.Problems)
				}
				got = append(got, r.Problems[0].Step.Do)
				if p == super {
					eq(t, "the words", r.Problems[0].Step.Why, x.words)
				}
			}
			eq(t, "SuperAdmin, Admin, who reads", got, []string{x.super, x.admin, x.reads})
		})
	}
	// Two nodes are down, and somebody has the case of the first.
	first := aCase(1, 2, "a is down", at("06:05"), node("a"))
	first.Assignee = "Dana"
	two := Rows(on("p", Production, aNode("a", at("06:00")), aNode("b", at("06:01")), first, aCase(2, 2, "b is down", at("06:06"), node("b"))), nil, super, now, lastHere).Problems[0].Step
	eq(t, "the case nobody has", []any{two.Do, two.Why, two.Cases}, []any{"take", "Nobody has C-2", []string{"C-2"}})
	// Who may not read the cases is not told which covers it.
	blind := Rows(on("p", Production, slices.Clone([]Thing{covered})...), nil, Person{}, now, lastHere)
	eq(t, "no case is named", blind.Problems[0].Step.Why, "A case covers it")
	// The id of what the row is called by goes with its kind, whatever in it
	// is the oldest.
	led := Rows(on("p", Production, covered2(web), anAnomaly("A-1", "x", Medium, at("04:00"), web)), nil, admin, now, lastHere).Problems[0]
	eq(t, "the leading thing", []string{string(led.Lead), led.LeadKey}, []string{string(Alert), "p/web-2 crash-loops"})
	if led.Key == led.LeadKey {
		t.Errorf("the anomaly is older, and the row's key is %s", led.Key)
	}
	// Without the cases' part of the console nobody can take anything.
	r := Rows(on("p", Production, covered2(web)), nil, Person{Writes: true}, now, lastHere)
	eq(t, "no cases kept", r.Problems[0].Step.Do, "open")
}

func TestARowsChangesAndMoments(t *testing.T) {
	web := deploy("shop", "web")
	changes := []Change{
		{At: at("04:30"), Cluster: "p", Text: "web scaled to 5", Full: "kubectl scale deployment web -n shop --replicas=5", Objects: []Object{web}},
		{At: at("04:40"), Cluster: "q", Text: "another cluster's", Objects: []Object{web}},
		{At: at("04:50"), Cluster: "p", Text: "web-2 deleted", Objects: []Object{pod("shop", "web-2")}},
	}
	alert := covered2(web)
	alert.OpensAt = at("07:05")
	r := Rows(on("p", Production, alert), changes, super, now, lastHere)
	p := r.Problems[0]
	eq(t, "its changes", p.Counts.Changes, 2)
	var texts []string
	for _, m := range p.Moments {
		texts = append(texts, m.Text)
	}
	eq(t, "in order", texts, []string{"web scaled to 5", "web-2 deleted", "web-2 crash-loops"})
	if p.Next == nil || !p.Next.By.Equal(at("07:05")) || p.Step.OpensAt == nil {
		t.Errorf("when 221B opens a case: %+v %+v", p.Next, p.Step)
	}
	things := []Thing{alert}
	for i := range 10 {
		things = append(things, anAnomaly(fmt.Sprintf("A-%d", i), "x", Medium, at("02:00").Add(time.Duration(i)*time.Minute), web))
	}
	p = Rows(on("p", Production, things...), changes, super, now, lastHere).Problems[0]
	eq(t, "at most six, with what is expected", len(p.Moments), 5)
	eq(t, "what began it first", p.Moments[0].At, at("02:00"))
	eq(t, "the alert last", p.Moments[4].Text, "web-2 crash-loops")
}

// madeMorning is a morning of anything: a few workloads and nodes, so that
// the rules meet.
func madeMorning(r *rand.Rand) []Thing {
	clusters := []struct{ id, env string }{{"p", Production}, {"s", Staging}, {"o", "other"}}
	var out []Thing
	n := 5 + r.IntN(40)
	when := func() time.Time { return at("00:00").Add(time.Duration(r.IntN(420)) * time.Minute) }
	sev := func() string { return []string{High, High, Medium, Low}[r.IntN(4)] }
	for i := range n {
		cl := clusters[r.IntN(len(clusters))]
		w := deploy("ns", fmt.Sprintf("w%d", r.IntN(6)))
		nd := fmt.Sprintf("n%d", r.IntN(4))
		var x Thing
		var cases []Cover
		for range r.IntN(3) {
			k := 1 + r.IntN(8)
			cases = append(cases, Cover{Number: k, Priority: k % 5})
		}
		switch r.IntN(8) {
		case 0:
			x = aNode(nd, when())
		case 1, 2:
			x = anAlert("alert", sev(), when(), pod("ns", fmt.Sprintf("%s-%d", w.Name, i)), w)
			x.Node, x.Acked = nd, r.IntN(5) == 0
		case 3, 4:
			x = anAnomaly("", "anomaly", sev(), when(), w)
			x.Event, x.Past = []string{"", "", "e1", "e2"}[r.IntN(4)], r.IntN(4) == 0
		case 5:
			x = Thing{Kind: Proposal, Began: when(), Workloads: []Object{w, deploy("ns", fmt.Sprintf("w%d", r.IntN(6)))}, Waits: r.IntN(2) == 0, Own: r.IntN(4) == 0}
		case 6:
			x = Thing{Kind: Request, Began: when(), Objects: []Object{node(nd)}, Waits: true}
		case 7:
			x = Thing{Kind: Connection, Began: when()}
		}
		x.Title, x.Cases, x.ID = fmt.Sprintf("t%d", i), cases, fmt.Sprintf("t%d", i)
		out = append(out, on(cl.id, cl.env, x)...)
	}
	for k := 1; k <= 8; k++ {
		if r.IntN(2) == 0 {
			continue
		}
		cl := clusters[r.IntN(len(clusters))]
		o := deploy("ns", fmt.Sprintf("w%d", r.IntN(6)))
		if r.IntN(3) == 0 {
			o = node(fmt.Sprintf("n%d", r.IntN(4)))
		}
		out = append(out, on(cl.id, cl.env, aCase(k, k%5, fmt.Sprintf("c%d", k), when(), o))...)
	}
	return out
}

// Made mornings give the same rows in any order, each thing once, and no
// two cases in one row but for nodes that went down together (HM-01, HM-02).
func TestShuffledMorningsGiveTheSameRows(t *testing.T) {
	r := rand.New(rand.NewPCG(221, 2))
	for i := range 2000 {
		things := madeMorning(r)
		want := rows(things, super)
		accounted(t, things, want)
		for _, p := range want.Problems {
			nodes := 0
			for _, o := range p.Objects {
				if o.Kind == "Node" {
					nodes++
				}
			}
			if len(p.Cases) > max(1, nodes) {
				t.Fatalf("morning %d: %d cases in one row: %+v", i, len(p.Cases), p)
			}
		}
		for range 4 {
			r.Shuffle(len(things), func(a, b int) { things[a], things[b] = things[b], things[a] })
			if got := rows(things, super); !reflect.DeepEqual(got, want) {
				t.Fatalf("morning %d, in another order:\n got %+v\nwant %+v", i, got, want)
			}
		}
		if t.Failed() {
			t.FailNow()
		}
	}
}

// Tying 2,000 things together takes less than 20 milliseconds (HM-11): the
// best of a few runs, as a busy machine makes any one slow, and five times
// that with the race detector, which slows it as much.
func TestTyingIsFast(t *testing.T) {
	var things []Thing
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 2000 {
		w := deploy("ns", fmt.Sprintf("w%d", r.IntN(400)))
		a := anAlert(fmt.Sprintf("a%d", i), High, at("05:00").Add(time.Duration(i)*time.Second), pod("ns", fmt.Sprintf("p%d", i)), w)
		a.Node = fmt.Sprintf("n%d", r.IntN(200))
		switch {
		case i%50 == 0:
			a = aNode(fmt.Sprintf("n%d", i/50), at("05:00"))
		case i%20 == 0:
			a = aCase(i, i%5, "c", at("05:00"), w)
		}
		things = append(things, a)
	}
	things = on("p", Production, things...)
	limit := 20 * time.Millisecond
	if raceDetector {
		limit *= 5
	}
	best := time.Hour
	for range 5 {
		began := time.Now()
		rows(things, super)
		best = min(best, time.Since(began))
	}
	if best > limit {
		t.Errorf("tying 2,000 things took %v, not under %v", best, limit)
	}
}

// The page reads a row's lists without asking whether they are there: a
// problem that names no object says an empty list, never null.
func TestARowsListsAreNeverNull(t *testing.T) {
	r := rows(on("lakehouse-prod", Production, anAlert("KubeMemoryOvercommit", Medium, at("05:04"), Object{}), aCase(50, 1, "Something is slow", at("04:00"))), super)
	if len(r.Problems) == 0 {
		t.Fatal("no rows")
	}
	r.Problems = append(r.Problems, rows(on("lakehouse-prod", Production, Thing{ID: "a", Kind: Anomaly, Title: "a", Began: at("05:00"), Severity: Medium}), super).Problems...)
	for _, p := range r.Problems {
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "null") {
			t.Errorf("%s: %s", p.Title, b)
		}
	}
}
