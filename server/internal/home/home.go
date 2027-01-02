// Package home makes the home page's rows (docs/home.md, HM-01 to HM-05,
// ADR-184): things and a person in, one row for each problem out, each with
// its severity, its place, its step and why it is one.
//
// It reads nothing and asks nothing. What ties two things is something
// 221B has recorded already, or the node or the workload they are on; no
// analysis, no name and no moment ties anything. The API gathers the things
// as the person may see them (server/internal/api).
package home

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/timeline"
)

// Kind is what a thing is.
type Kind string

// The kinds of things.
const (
	Case       Kind = "case"
	Alert      Kind = "alert"
	Anomaly    Kind = "anomaly" // an anomaly or a trend
	Warning    Kind = "warning" // an early warning
	Proposal   Kind = "proposal"
	Request    Kind = "request" // a script, a variable, a run, a command, a change to the console
	Connection Kind = "connection"
)

// The severities, the Timeline's (MX-75).
const (
	High   = timeline.SeverityHigh
	Medium = timeline.SeverityMedium
	Low    = timeline.SeverityLow
)

// The environments a cluster may have.
const (
	Production  = "production"
	Staging     = "staging"
	Development = "development"
)

// NodesTogether is how long after the first node of a cluster went down
// another is still part of the same problem.
const NodesTogether = 10 * time.Minute

// maxMoments is how many moments an opened row shows.
const maxMoments = 6

// Object is what a thing is about.
type Object struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// Cover is an open case that a thing's records name, with the priority it
// has.
type Cover struct {
	Number   int
	Priority int
}

// Expect is what is expected of a row, and by when.
type Expect struct {
	By    time.Time `json:"by"`
	Text  string    `json:"text"`
	Basis string    `json:"basis,omitempty"`
}

// Thing is one thing that 221B knows, as one person may see it.
type Thing struct {
	// ID is its own, and a row's key when it is the row's first.
	ID   string
	Kind Kind
	// Ref is what people call it: C-41, PC-12, A-121.
	Ref string
	// Title is what it says, Text the few words of its moment ("" for the
	// title).
	Title, Text string
	Cluster     string
	Env         string
	// Severity is its own word on the scale of high, medium and low.
	Severity string
	Began    time.Time
	// Objects are what it is about, Workloads the workloads of those: a
	// pod counts as its workload, a change as each workload it changes.
	Objects   []Object
	Workloads []Object
	// Node is the node it is about, or that its pod runs on; Down says it
	// is the alert of a node that is not ready or stopped reporting.
	Node string
	Down bool
	// Cases are the open cases its records name: those that cover an
	// alert, an anomaly's own, those a change resolves.
	Cases []Cover
	// Event is the cluster event an anomaly is part of (MX-64).
	Event string
	// Acked is an alert that somebody acknowledged, Past an anomaly that
	// ended and still waits for a person's word (MX-70).
	Acked bool
	Past  bool
	// Waits is a request or a proposed change that this person may decide
	// now, Own one they asked for themselves. Does is the button's word
	// for a request: run, script, command or change.
	Waits bool
	Own   bool
	Does  string
	// By is who asked for a request.
	By string
	// OpensAt is when the safety net opens a case for an alert (CF-78).
	OpensAt time.Time
	// Expect is what an early warning predicts.
	Expect *Expect
	// Says is what Wiggins said of an anomaly: "keep watching".
	Says string
	// Pods is how many pods ran on a node that is down, when known.
	Pods int
	// NewCase is what a case is opened with from an alert, which the page
	// sends back as New Case does; the package only hands it on.
	NewCase any

	// What is a case's alone.
	Number   int
	Priority int
	// Mine is a case of this person's; Assignee who has it, "" nobody.
	Mine     bool
	Assignee string
	// Reporter is the person who reported it, "" for a case nobody
	// reported; Replied that somebody answered them.
	Reporter string
	Replied  bool
	// Due is the next target of its clock, DueWhat which: reply or fix.
	Due     time.Time
	DueWhat string
	// Fix says an analysis suggested a fix, Analyzing that one runs.
	Fix       bool
	Analyzing bool
	// SameCause are the cases an analysis says have the same cause
	// (CF-118): an opinion, which the row tells and nothing follows.
	SameCause []string
}

// Change is something that changed, which a row shows and which starts none.
type Change struct {
	At      time.Time
	Cluster string
	// Text is its few words, Full the whole of what was done.
	Text, Full string
	Link       string
	Objects    []Object
}

// Person is who looks at the page.
type Person struct {
	// Writes is false for who only reads: a Viewer, a SuperViewer.
	Writes bool
	// SuperAdmin may look after the connections.
	SuperAdmin bool
	// Cases says the person works the cases, so that one can be theirs.
	Cases bool
	// ReadsCases is false for who may not read the cases: no row then names
	// one.
	ReadsCases bool
}

// Problem is one row.
type Problem struct {
	// Key is the id of its oldest thing, by which the row keeps its place,
	// and LeadKey the id of the thing Lead and Ref are of.
	Key      string    `json:"key"`
	LeadKey  string    `json:"leadKey"`
	Severity string    `json:"severity"`
	Title    string    `json:"title"`
	Lead     Kind      `json:"lead"`
	Ref      string    `json:"ref,omitempty"`
	Cluster  string    `json:"cluster,omitempty"`
	Name     string    `json:"clusterName,omitempty"`
	Env      string    `json:"env,omitempty"`
	Objects  []Object  `json:"objects"`
	Cases    []CaseRef `json:"cases,omitempty"`
	Counts   Counts    `json:"counts"`
	Began    time.Time `json:"began"`
	New      bool      `json:"new,omitempty"`
	Step     Step      `json:"step"`
	Moments  []Moment  `json:"moments"`
	Next     *Expect   `json:"next,omitempty"`
	// Tied says by what the row's things belong together: node, case,
	// workload, event; Holds the changes that its case holds.
	Tied  []string `json:"tied,omitempty"`
	Holds []string `json:"holds,omitempty"`
	// By is who asked for a request that starts the row.
	By string `json:"by,omitempty"`
	// SameCause are the cases an analysis says have the same cause.
	SameCause []string `json:"sameCause,omitempty"`
	// Pods is how many pods ran on the nodes that are down.
	Pods int `json:"pods,omitempty"`

	// things are the ids of what it holds, for the tests.
	things []string
}

// CaseRef is a case of a row's.
type CaseRef struct {
	ID       string `json:"id"`
	Number   int    `json:"number"`
	Priority int    `json:"priority"`
	Mine     bool   `json:"mine,omitempty"`
	Assignee string `json:"assignee,omitempty"`
	Reporter string `json:"reporter,omitempty"`
}

// Counts is how many of each a row holds.
type Counts struct {
	Alerts    int `json:"alerts,omitempty"`
	Anomalies int `json:"anomalies,omitempty"`
	Warnings  int `json:"warnings,omitempty"`
	Changes   int `json:"changes,omitempty"`
}

// Moment is one moment of what happened.
type Moment struct {
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"`
	Severity string    `json:"severity,omitempty"`
	Text     string    `json:"text"`
	Full     string    `json:"full,omitempty"`
	Link     string    `json:"link,omitempty"`
}

// Less is what is on and in no row, counted.
type Less struct {
	What  string `json:"what"`
	Count int    `json:"count"`
}

// Result is the list.
type Result struct {
	Problems []Problem `json:"problems"`
	Less     []Less    `json:"less"`
	// Urgent is how many rows are of high severity, Production how many of
	// those are on production, New how many began since the person was here.
	Urgent     int `json:"urgent"`
	Production int `json:"production"`
	New        int `json:"new"`
}

// Rows makes the rows of things for a person, as of now; changes are the
// day's, and since is when the person was last here (a day ago, for a first
// visit).
func Rows(things []Thing, changes []Change, p Person, now, since time.Time) Result {
	if since.IsZero() {
		since = now.Add(-24 * time.Hour)
	}
	out := Result{Problems: []Problem{}, Less: []Less{}}
	less := map[string]int{}
	byObject := map[string][]int{}
	for i, c := range changes {
		for _, o := range c.Objects {
			k := objectKey(c.Cluster, o)
			byObject[k] = append(byObject[k], i)
		}
	}
	for _, g := range tie(things) {
		if !slices.ContainsFunc(g.things, starts) {
			for _, t := range g.things {
				if what := countedAs(t); what != "" {
					less[what]++
				}
			}
			continue
		}
		out.Problems = append(out.Problems, g.problem(changes, byObject, p, now, since))
	}
	slices.SortStableFunc(out.Problems, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(rank(b.Severity), rank(a.Severity)), cmp.Compare(envRank(a.Env), envRank(b.Env)), a.Began.Compare(b.Began), strings.Compare(a.Key, b.Key))
	})
	for _, r := range out.Problems {
		if r.Severity == High {
			out.Urgent++
			if r.Env == Production {
				out.Production++
			}
		}
		if r.New {
			out.New++
		}
	}
	for _, what := range []string{"alerts", "covered", "acknowledged", "anomalies", "warnings", "cases", "requests"} {
		if less[what] > 0 {
			out.Less = append(out.Less, Less{What: what, Count: less[what]})
		}
	}
	return out
}

// countedAs is what a thing in no row is counted as; "" for a cluster that
// cannot be reached, whose own line says it, and for a change that waits
// for others, which is not this person's news.
func countedAs(t *Thing) string {
	switch t.Kind {
	case Case:
		return "cases"
	case Alert:
		if t.Acked {
			return "acknowledged"
		}
		if t.Severity == High {
			// Critical, but a case of P3 or P4 covers it.
			return "covered"
		}
		return "alerts"
	case Anomaly:
		return "anomalies"
	case Warning:
		return "warnings"
	case Proposal, Request:
		// What they asked for; one that waits for others only ties.
		if t.Own {
			return "requests"
		}
	}
	return ""
}

// starts says whether a thing starts a row, or is only counted unless a row
// takes it in.
func starts(t *Thing) bool {
	switch t.Kind {
	case Case:
		return severity(t) != Low
	case Proposal, Request:
		return t.Waits && !t.Own
	case Alert:
		return t.Severity == High && !t.Acked && severity(t) != Low
	case Anomaly, Warning, Connection:
		return rank(severity(t)) >= rank(Medium)
	}
	return false
}

// severity is how severe a thing makes its row. For an alert that a case
// covers the case's priority speaks: someone has read it and decided. One
// that is acknowledged is judged too, and an anomaly that ended waits only
// for a person's word.
func severity(t *Thing) string {
	switch t.Kind {
	case Case:
		s, _ := timeline.PrioritySeverity(t.Priority)
		return s
	case Proposal, Request:
		if t.Waits && !t.Own {
			return Medium
		}
		return Low
	case Alert:
		if t.Acked {
			return Low
		}
		if len(t.Cases) > 0 {
			best := t.Cases[0].Priority
			for _, c := range t.Cases {
				best = min(best, c.Priority)
			}
			s, _ := timeline.PrioritySeverity(best)
			return s
		}
	case Anomaly:
		if t.Past && t.Severity == High {
			return Medium
		}
	case Connection:
		switch t.Env {
		case Production:
			return High
		case Staging:
			return Medium
		}
		return Low
	}
	return t.Severity
}

func rank(s string) int {
	switch s {
	case High:
		return 3
	case Medium:
		return 2
	case Low:
		return 1
	}
	return 0
}

// ByEnv orders environments as the rows have them: production first.
func ByEnv(a, b string) int { return cmp.Compare(envRank(a), envRank(b)) }

func envRank(env string) int {
	switch env {
	case Production:
		return 0
	case Staging:
		return 1
	case Development:
		return 2
	}
	return 3
}

// objectKey names an object of a cluster, whatever the case its kind is
// written in ("deployment shop/web" of a change's targets).
func objectKey(cluster string, o Object) string {
	return cluster + "|" + strings.ToLower(o.Kind) + "|" + o.Namespace + "|" + o.Name
}

// about are the keys of the workloads a thing is about, or of its objects
// where they are no workloads (a volume claim, a node). A request ties to
// what it changes only by workload: a run on twelve nodes is not part of the
// problem of one of them. A namespace or a whole cluster ties nothing.
func about(t *Thing) []string {
	list := t.Workloads
	if len(list) == 0 {
		list = t.Objects
	}
	var out []string
	for _, o := range list {
		switch strings.ToLower(o.Kind) {
		case "", "cluster", "namespace":
			continue
		case "node":
			if t.Kind == Request || t.Kind == Proposal {
				continue
			}
		}
		if o.Name == "" {
			continue
		}
		if k := objectKey(t.Cluster, o); !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}
