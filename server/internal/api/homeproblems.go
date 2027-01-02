package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/home"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/timeline"
	"github.com/ucesys/221b/server/internal/views"
)

// Home has one row for each problem (docs/home.md, HM-06 to HM-11,
// ADR-184): this file gathers what 221B knows, as the person may see it,
// and the package home makes the rows. Each source is read as its own page
// reads it, with the same rights, all at once, and none holds the page up:
// one that has not answered within homeWait is named as not read.

// homeWait is how long Home waits for what it reads.
const homeWait = 3 * time.Second

// homeBesideLeast is the least time there is for what stands beside the
// rows, however long the sources of the rows took: one of them that hangs
// must not empty the rest (Your apps).
const homeBesideLeast = time.Second

// homeRows is how many rows an answer has at most: the page shows ten and
// opens the rest in place.
const homeRows = 100

// The views Home has: the clusters, one cluster's namespaces, or the apps
// of someone who sees some namespaces only.
const (
	homeOfClusters   = "clusters"
	homeOfNamespaces = "namespaces"
	homeOfApps       = "apps"
)

// homeAnswer is what needs attention, as the page shows it.
type homeAnswer struct {
	View string `json:"view"`
	home.Result
	// Total is how many rows there are, More how many are not in Problems.
	Total int `json:"total"`
	More  int `json:"more"`
	// Elsewhere counts the open cases that are not about the person's
	// namespaces, which the Inbox lists (CU-11).
	Elsewhere int `json:"elsewhere,omitempty"`
	// Unread names what could not be read: the page then never says that
	// all is quiet. NoWatch says why nothing watches for anomalies.
	Unread  []homeUnread `json:"unread"`
	NoWatch string       `json:"noWatch,omitempty"`
	// Reads says the person only reads: every step is Open.
	Reads bool `json:"reads,omitempty"`
	// Cleared is how many alerts and anomalies came and went since the
	// person was last here.
	Cleared int `json:"cleared,omitempty"`
	// Coming is what is to come, the soonest first; Agents what the agents
	// did since the person was last here, for who sees every namespace; and
	// SpentUSD what was spent today, none while costs are hidden.
	Coming   []homeDue `json:"coming"`
	Agents   []homeDid `json:"agents,omitempty"`
	SpentUSD *float64  `json:"spentUSD,omitempty"`
	// Apps counts the person's apps, and Became says what became of their
	// cases and which versions came, for who sees some namespaces only.
	Apps   *homeOwn   `json:"apps,omitempty"`
	Became []homeNews `json:"became,omitempty"`
	// Quiet is what there is to do when no row is left.
	Quiet *homeQuiet `json:"quiet,omitempty"`
}

// homeUnread is a source that could not be read, of a cluster or of all.
type homeUnread struct {
	What    string `json:"what"`
	Cluster string `json:"cluster,omitempty"`
	Why     string `json:"why"`
}

// errSlow is a source that has not answered in time.
var errSlow = errors.New("it did not answer in time")

// within runs f and waits for it no longer than ctx allows: a source that
// hangs is left behind, and what it answers later is dropped.
func within[T any](ctx context.Context, f func(context.Context) (T, error)) (T, error) {
	type answer struct {
		v   T
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		v, err := f(ctx)
		ch <- answer{v, err}
	}()
	select {
	case a := <-ch:
		if a.err != nil && ctx.Err() != nil {
			a.err = errSlow
		}
		return a.v, a.err
	case <-ctx.Done():
		var none T
		return none, errSlow
	}
}

// homeConn is what Home knows of a cluster's connection.
type homeConn struct {
	id, name, env string
	// up says the console is connected now, lost that it cannot reach it;
	// neither while it connects for the first time.
	up, lost bool
	since    time.Time
	message  string
	// expires is when its credential does, where that is known.
	expires *time.Time
}

func sinceOr(t, or time.Time) time.Time {
	if t.IsZero() {
		return or
	}
	return t
}

func (s *Server) homeConns() []homeConn {
	if s.opts.Clusters == nil {
		if s.opts.Cluster == nil {
			return nil
		}
		return []homeConn{{id: clusters.LocalID, up: true}}
	}
	var out []homeConn
	for _, sum := range s.opts.Clusters.List() {
		c := homeConn{id: sum.ID, name: sum.Name, env: string(sum.Env), since: sum.Since, message: sum.Message, expires: sum.Cred.Expires}
		switch sum.State {
		case kube.StateConnected:
			c.up = true
		case kube.StateConnecting:
		default:
			c.lost = true
		}
		out = append(out, c)
	}
	return out
}

// homeGathered is what the sources answered.
type homeGathered struct {
	// me is how the cases name the person.
	me     string
	mu     sync.Mutex
	unread []homeUnread

	scopes map[string]alertsScope
	// wide says, of a cluster that could be asked, whether the person sees
	// all of it.
	wide      map[string]bool
	alerts    map[string][]alertEntry
	own       map[string][]alertEntry
	began     map[string][]alerthistory.Alert
	anomalies map[string][]anomalyRow
	covers    map[string]casework.AlertCovers
	opens     map[string]map[string]time.Time
	changes   map[string][]home.Change
	cases     []casework.Brief
	proposals []proposalView
	requests  []approvalRow
	// What stands beside the rows (homeaside.go): the certificates that
	// expire, the limits reached in days (MX-31), the alerts of the time since the person was last here, the
	// anomalies of the day with those that ended or were dismissed, the
	// jobs with their runs, and every proposed change.
	certs     []homeDue
	limits    []homeDue
	past      []alerthistory.Alert
	day       []anomalyRow
	jobs      []jobs.View
	runs      []jobs.RunBrief
	made      []cards.Card
	readsJobs bool
}

func (g *homeGathered) miss(what, cluster string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.unread = append(g.unread, homeUnread{What: what, Cluster: cluster, Why: err.Error()})
}

func (g *homeGathered) keep(f func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f()
}

// homeWho is who looks, as the rows need it.
type homeWho struct {
	home.Person
	// everything says a role sees all of the console: the SuperAdmin's and
	// the SuperViewer's, and everyone's with sign-in off.
	everything bool
	caller     casework.Caller
}

func (s *Server) homeWho(r *http.Request) homeWho {
	w := homeWho{Person: home.Person{Writes: true, SuperAdmin: s.isSuperAdmin(r)}, everything: s.isSuperAdmin(r)}
	if s.opts.Auth != nil {
		sess, _ := auth.SessionFrom(r.Context())
		w.Writes = mayChange(sess)
		w.everything = w.everything || slices.Contains(sess.Roles, roles.SuperViewer)
	}
	if c, ok := s.caseworkCaller(r); ok && s.opts.Casework != nil {
		w.caller, w.ReadsCases = c, c.MayRead()
		w.Cases = c.Approver
	}
	return w
}

// homeProblems gathers everything and makes the rows.
func (s *Server) homeProblems(r *http.Request, since time.Time) homeAnswer {
	wait, began, asked := cmp.Or(s.opts.HomeWait, homeWait), time.Now(), r.Context()
	ctx, cancel := context.WithTimeout(asked, wait)
	defer cancel()
	r = r.WithContext(ctx)
	now := s.opts.Now().UTC()
	conns, who := s.homeConns(), s.homeWho(r)
	g := s.gatherHome(r, conns, who, since, now)

	view := homeOfClusters
	wide := map[string]bool{}
	for _, c := range conns {
		// Who may list pods in every namespace sees the whole cluster.
		// Everyone who signs in may list the nodes (RB-07), which tells
		// nothing.
		all, asked := g.wide[c.id]
		wide[c.id] = asked && all || !asked && who.everything
	}
	switch {
	case !who.everything && len(g.wide) > 0 && !slices.ContainsFunc(conns, func(c homeConn) bool { return wide[c.id] }):
		// Only a cluster that answered says that someone sees some of it:
		// with none reached, who they are stands.
		view = homeOfApps
	case !who.everything && !who.Writes && len(conns) > 0 && len(g.wide) == 0:
		view = homeOfApps
	case len(conns) == 1:
		view = homeOfNamespaces
	}
	out := homeAnswer{View: view, Reads: !who.Writes}
	things, elsewhere := s.homeThings(g, conns, wide, now)
	out.Elsewhere = elsewhere
	var changes []home.Change
	for _, c := range conns {
		changes = append(changes, g.changes[c.id]...)
	}
	out.Result = home.Rows(things, changes, who.Person, now, since)
	names := map[string]string{}
	for _, c := range conns {
		names[c.id] = c.name
	}
	for i := range out.Problems {
		p := &out.Problems[i]
		p.Name = cmp.Or(names[p.Cluster], p.Cluster)
	}
	out.Total = len(out.Problems)
	if out.Total > homeRows {
		out.More, out.Problems = out.Total-homeRows, out.Problems[:homeRows]
	}
	ctx, done := context.WithTimeout(asked, max(wait-time.Since(began), homeBesideLeast))
	defer done()
	r = r.WithContext(ctx)
	// What is for who sees a whole cluster is, of those whose role does not
	// say it, for who one of them said it of.
	sees := who.everything || slices.ContainsFunc(conns, func(c homeConn) bool { return wide[c.id] })
	s.homeBeside(r, &out, g, conns, things, sees, since, now)
	out.Unread = foldUnread(g.unread)
	if !slices.ContainsFunc(out.Unread, func(u homeUnread) bool { return u.What == "anomalies" }) {
		out.NoWatch = s.homeNoWatch(ctx, conns)
	}
	return out
}

// homeBeside fills in what stands beside the rows; sees says the person
// sees the whole of a cluster.
func (s *Server) homeBeside(r *http.Request, out *homeAnswer, g *homeGathered, conns []homeConn, things []home.Thing, sees bool, since, now time.Time) {
	if out.View == homeOfApps {
		s.homeOwnApps(r, out, g, conns, since, now)
	}
	of := out.View
	if !sees {
		of = homeOfApps
	}
	out.Coming = g.homeComing(conns, of, things, now)
	on := map[string]bool{}
	for _, t := range things {
		on[t.ID] = true
	}
	if !since.IsZero() {
		var past []alerthistory.Alert
		for _, a := range g.past {
			if sc, ok := g.scopes[a.Cluster]; ok && sc.shown && len(sc.seen([]alerthistory.Alert{a})) > 0 {
				past = append(past, a)
			}
		}
		out.Cleared = clearedSince(past, on, g.day, since)
	}
	if out.Total == 0 {
		out.Quiet = &homeQuiet{Cases: quietCases(things)}
		out.Quiet.Images, _ = within(r.Context(), func(ctx context.Context) ([]homeQuietImage, error) {
			return s.quietImages(r.WithContext(ctx), conns), nil
		})
		if out.Quiet.Images == nil {
			out.Quiet.Images = []homeQuietImage{}
		}
	}
	if !sees {
		return
	}
	if since.IsZero() {
		since = now.Add(-24 * time.Hour)
	}
	if g.readsJobs {
		byID := map[string]jobs.View{}
		for _, j := range g.jobs {
			byID[j.ID] = j
		}
		out.Agents = homeAgents(g.runs, byID, g.made, g.day, since, out.Total == 0)
	}
	out.SpentUSD = s.homeSpent(r)
}

// homeOwnApps reads the apps of who sees some namespaces only.
func (s *Server) homeOwnApps(r *http.Request, out *homeAnswer, g *homeGathered, conns []homeConn, since, now time.Time) {
	list, err := s.homeAppsOf(r, conns)
	if err != nil {
		g.miss("apps", "", err)
	}
	out.Apps = ownApps(list, out.Problems, func(cluster string) []alertEntry { return g.alerts[cluster] })
	if since.IsZero() {
		since = now.Add(-24 * time.Hour)
	}
	var cases []casework.Brief
	if c, ok := s.caseworkCaller(r); ok && s.opts.Casework != nil && c.MayRead() {
		// That they cannot be read is said of those that are open.
		cases, _ = within(r.Context(), func(ctx context.Context) ([]casework.Brief, error) {
			return s.opts.Casework.List(ctx, c, casework.Filter{Status: string(issues.StatusClosed), Involved: true})
		})
	}
	out.Became = becameOf(cases, list, since)
	g.certs = append(g.certs, s.homeCronJobs(r, conns, list, now)...)
}

// homeNoWatch says why nothing watches for anomalies, "" when something
// does.
func (s *Server) homeNoWatch(ctx context.Context, conns []homeConn) string {
	if s.opts.Anomalies == nil && s.opts.Observations.Anomalies == nil {
		return "This console keeps no anomalies."
	}
	var ids []string
	for _, c := range conns {
		ids = append(ids, c.id)
	}
	why, err := within(ctx, func(ctx context.Context) (string, error) { return s.noMetrics(ctx, ids), nil })
	if err != nil {
		return ""
	}
	return why
}

// foldUnread says a thing that failed alike on several clusters once.
func foldUnread(list []homeUnread) []homeUnread {
	out := []homeUnread{}
	at := map[string]int{}
	slices.SortStableFunc(list, func(a, b homeUnread) int {
		return cmp.Or(cmp.Compare(a.What, b.What), cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Why, b.Why))
	})
	for _, u := range list {
		k := u.What + "|" + u.Why
		if i, ok := at[k]; ok && u.What != "cluster" && u.What != "prometheus" {
			if out[i].Cluster != u.Cluster {
				out[i].Cluster = ""
			}
			continue
		}
		at[k] = len(out)
		out = append(out, u)
	}
	return out
}

// gatherHome reads every source at once, each as its own page reads it.
func (s *Server) gatherHome(r *http.Request, conns []homeConn, who homeWho, since, now time.Time) *homeGathered {
	ctx := r.Context()
	g := &homeGathered{me: who.caller.Key(), scopes: map[string]alertsScope{}, wide: map[string]bool{}, alerts: map[string][]alertEntry{}, own: map[string][]alertEntry{}, began: map[string][]alerthistory.Alert{},
		anomalies: map[string][]anomalyRow{}, covers: map[string]casework.AlertCovers{}, opens: map[string]map[string]time.Time{}, changes: map[string][]home.Change{}}
	var wg sync.WaitGroup
	run := func(f func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f()
		}()
	}
	var ids []string
	for _, c := range conns {
		ids = append(ids, c.id)
		switch {
		case c.lost:
			g.miss("cluster", c.id, errors.New(cmp.Or(c.message, "it cannot be reached")))
		case !c.up:
			g.miss("cluster", c.id, errors.New("the console is still connecting to it"))
		}
		run(func() { s.gatherCluster(r, g, c, now) })
	}
	if s.opts.AlertHistory != nil && len(ids) > 0 {
		run(func() {
			open, err := within(ctx, func(ctx context.Context) (map[string][]alerthistory.Alert, error) { return s.historyAt(ctx, ids, now) })
			if err != nil {
				g.miss("history", "", err)
				return
			}
			g.keep(func() { g.began = open })
		})
	}
	if who.ReadsCases {
		run(func() {
			list, err := within(ctx, func(ctx context.Context) ([]casework.Brief, error) {
				return s.opts.Casework.List(ctx, who.caller, casework.Filter{Pending: true})
			})
			if err != nil {
				g.miss("cases", "", err)
				return
			}
			g.keep(func() { g.cases = list })
		})
	}
	if s.opts.Cards != nil && s.maySeeCards(r) {
		run(func() {
			list, err := within(ctx, func(ctx context.Context) ([]proposalView, error) {
				list, err := s.opts.Cards.List(ctx, cards.Filter{State: cards.Queued})
				if err != nil {
					return nil, err
				}
				var out []proposalView
				for _, c := range list {
					out = append(out, s.viewProposalWith(r.WithContext(ctx), c, nil))
				}
				return out, nil
			})
			if err != nil {
				g.miss("approvals", "", err)
				return
			}
			g.keep(func() { g.proposals = list })
		})
	}
	if who.SuperAdmin {
		run(func() {
			list, err := within(ctx, func(ctx context.Context) ([]approvalRow, error) {
				pending, _, err := s.approvals(r.WithContext(ctx))
				return pending, err
			})
			if err != nil {
				g.miss("approvals", "", err)
				return
			}
			g.keep(func() { g.requests = list })
		})
	}
	s.gatherAside(r, g, conns, since, now, run)
	wg.Wait()
	return g
}

// gatherCluster reads what one cluster shows. Of a cluster that cannot be
// reached nothing that was last seen of it is listed (HM-08), but for the
// anomalies that ended and wait for a person's word.
func (s *Server) gatherCluster(r *http.Request, g *homeGathered, c homeConn, now time.Time) {
	ctx := r.Context()
	var wg sync.WaitGroup
	run := func(f func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f()
		}()
	}
	if c.up {
		run(func() {
			type seen struct {
				sc   alertsScope
				wide bool
				rows []alertEntry
			}
			x, err := within(ctx, func(ctx context.Context) (seen, error) {
				sc := s.scopeOf(r.WithContext(ctx), c.id, nil)
				if !sc.shown {
					return seen{sc: sc}, nil
				}
				return seen{sc, sc.seesAll(ctx), sc.current(nil)}, nil
			})
			if err != nil {
				g.miss("alerts", c.id, err)
				return
			}
			if x.sc.cluster.Error != "" {
				g.miss("alerts", c.id, errors.New(x.sc.cluster.Error))
			}
			g.keep(func() {
				g.scopes[c.id], g.alerts[c.id] = x.sc, x.rows
				if x.sc.shown {
					g.wide[c.id] = x.wide
				}
			})
		})
		run(func() {
			own, err := within(ctx, func(ctx context.Context) (ownAlertsRead, error) {
				return s.ownAlerts(r.WithContext(ctx), c.id, nil), nil
			})
			if err != nil {
				g.miss("prometheus", c.id, err)
				return
			}
			if st := own.state; st != nil && (st.State == OwnFailed || st.State == OwnRefused) {
				g.miss("prometheus", c.id, errors.New(st.Message))
			}
			g.keep(func() { g.own[c.id] = own.then })
		})
		run(func() {
			list, err := within(ctx, func(context.Context) ([]home.Change, error) { return s.homeDayChanges(r, c.id, now) })
			if err != nil {
				g.miss("changes", c.id, err)
			}
			g.keep(func() { g.changes[c.id] = list })
		})
	}
	if s.opts.Casework != nil {
		run(func() {
			type cover struct {
				cov   casework.AlertCovers
				opens map[string]time.Time
			}
			x, err := within(ctx, func(ctx context.Context) (cover, error) {
				cov, err := s.opts.Casework.AlertCovers(ctx, c.id)
				if err != nil {
					return cover{}, err
				}
				return cover{cov, s.opts.Casework.OpensCaseAt(ctx, c.id, cov)}, nil
			})
			if err != nil {
				g.miss("cases", c.id, err)
				return
			}
			g.keep(func() { g.covers[c.id], g.opens[c.id] = x.cov, x.opens })
		})
	}
	if s.opts.Anomalies != nil || s.opts.Observations.Anomalies != nil {
		run(func() {
			read, err := within(ctx, func(ctx context.Context) (anomaliesRead, error) {
				return s.anomalyRows(r.WithContext(ctx), []string{c.id}, anomalyAsk{At: now})
			})
			if err == nil && read.unread != "" {
				err = errors.New(read.unread)
			}
			if err != nil && c.up {
				g.miss("anomalies", c.id, err)
			}
			g.keep(func() {
				for _, row := range read.rows {
					if row.NeedsAttention && (c.up || !row.Active) {
						g.anomalies[c.id] = append(g.anomalies[c.id], row)
					}
				}
			})
		})
	}
	wg.Wait()
}

// homeThings are the things of what was gathered, as the person may see
// them, and how many open cases are about others' namespaces.
func (s *Server) homeThings(g *homeGathered, conns []homeConn, wide map[string]bool, now time.Time) ([]home.Thing, int) {
	var out []home.Thing
	envs := map[string]string{}
	up := map[string]bool{}
	for _, c := range conns {
		envs[c.id], up[c.id] = c.env, c.up
		if c.lost {
			out = append(out, home.Thing{ID: "cluster/" + c.id, Kind: home.Connection, Title: cmp.Or(c.name, c.id) + " cannot be reached", Cluster: c.id, Env: c.env, Began: sinceOr(c.since, now)})
		}
	}
	anyWide := slices.ContainsFunc(conns, func(c homeConn) bool { return wide[c.id] })
	// sees says whether a namespace of a cluster is the person's.
	sees := func(cluster, ns string) bool {
		if wide[cluster] {
			return true
		}
		sc, ok := g.scopes[cluster]
		return ok && sc.shown && ns != "" && sc.filter != nil && sc.filter.AllowNamespace(ns)
	}

	// The cases: everyone's for who sees the clusters; for the others
	// theirs, those they are involved in and those about their namespaces.
	kept := map[int]bool{}
	priority := map[int]int{}
	elsewhere := 0
	for _, b := range g.cases {
		priority[b.Number] = b.Priority
		mine := b.Assignee != nil && b.Assignee.ID == g.me
		about := b.Object != nil && sees(b.Cluster, b.Object.Namespace)
		if !mine && !b.Involved && !about && !wide[b.Cluster] && !(b.Cluster == "" && anyWide) && !(envs[b.Cluster] == "" && !up[b.Cluster] && anyWide) {
			elsewhere++
			continue
		}
		kept[b.Number] = true
		out = append(out, s.caseThing(g, b, mine, envs[b.Cluster]))
	}

	for _, c := range conns {
		out = append(out, s.alertThings(g, c, wide[c.id], now)...)
		for _, row := range g.anomalies[c.id] {
			out = append(out, anomalyThing(row, c.env, priority))
		}
	}

	for _, v := range g.proposals {
		t := s.proposalThing(g, v, envs[v.Cluster], priority)
		if !wide[v.Cluster] && !slices.ContainsFunc(t.Cases, func(c home.Cover) bool { return kept[c.Number] }) &&
			!slices.ContainsFunc(t.Workloads, func(o home.Object) bool { return sees(v.Cluster, o.Namespace) }) {
			continue
		}
		out = append(out, t)
	}
	for _, row := range g.requests {
		out = append(out, s.requestThing(g, row, envs[row.Cluster]))
	}
	return out, elsewhere
}

// canonical is a kind as the rows write it.
func canonical(kind string) string {
	for _, k := range []string{"Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "CronJob", "Job", "Pod", "Node", "PersistentVolumeClaim"} {
		if strings.EqualFold(k, kind) {
			return k
		}
	}
	return kind
}

// workloadOf is what an object counts as: a pod as its workload, as the
// Pods tab has it for the person, anything else as itself.
func (g *homeGathered) workloadOf(cluster string, o home.Object) home.Object {
	o.Kind = canonical(o.Kind)
	sc, ok := g.scopes[cluster]
	if o.Kind != "Pod" || !ok || sc.st == nil {
		return o
	}
	raw, ok := sc.st.Row(live.ViewPods, o.Namespace+"/"+o.Name)
	var p struct {
		OwnerKind string `json:"ownerKind"`
		OwnerName string `json:"ownerName"`
	}
	if ok && sc.filter != nil {
		// Its owners end where the person's rights do.
		raw = live.Redact(live.ViewPods, raw, sc.filter)
	}
	if !ok || json.Unmarshal(raw, &p) != nil || p.OwnerName == "" || p.OwnerKind == "" || p.OwnerKind == "Node" {
		return o
	}
	return home.Object{Kind: p.OwnerKind, Namespace: o.Namespace, Name: p.OwnerName}
}

func (s *Server) caseThing(g *homeGathered, b casework.Brief, mine bool, env string) home.Thing {
	t := home.Thing{ID: "case/" + b.ID, Kind: home.Case, Ref: b.ID, Title: b.Title, Cluster: b.Cluster, Env: env, Began: b.Created, Number: b.Number, Priority: b.Priority,
		Mine: mine, Replied: b.Replied, Fix: b.FixProposed, Analyzing: b.Analyzing || b.AnalysisQueued}
	if b.Assignee != nil {
		t.Assignee = cmp.Or(b.Assignee.Name, b.Assignee.ID)
	}
	if b.Source.Kind == issues.CaseReport {
		t.Reporter = "Somebody"
		if b.CreatedBy != nil && b.CreatedBy.Name != "" {
			t.Reporter = b.CreatedBy.Name
		}
	}
	if o := b.Object; o != nil && o.Name != "" {
		x := home.Object{Kind: canonical(o.Kind), Namespace: o.Namespace, Name: o.Name}
		t.Objects, t.Workloads = []home.Object{x}, []home.Object{g.workloadOf(b.Cluster, x)}
	}
	switch {
	case b.ReplyDue != nil:
		t.Due, t.DueWhat = *b.ReplyDue, "reply"
	case b.FixDue != nil:
		t.Due, t.DueWhat = *b.FixDue, "fix"
	}
	return t
}

// alertThings are a cluster's alerts that are on. For who sees some
// namespaces only a node's alert is there when a pod of theirs is on it.
func (s *Server) alertThings(g *homeGathered, c homeConn, wide bool, now time.Time) []home.Thing {
	var out []home.Thing
	cov, opens := g.covers[c.id], g.opens[c.id]
	covers := func(key, object string) []home.Cover {
		var list []home.Cover
		for _, x := range cov.For(key, object) {
			list = append(list, home.Cover{Number: x.Number, Priority: x.Priority})
		}
		return list
	}
	pods := map[string]bool{}
	for _, e := range g.alerts[c.id] {
		if views.AlertRank(e.Severity) == 0 {
			continue
		}
		var row views.AlertRow
		if json.Unmarshal(e.Row, &row) != nil {
			continue
		}
		o := home.Object{Kind: e.ObjectKind, Namespace: e.Namespace, Name: e.Name}
		a := jobs.Alert{Cluster: c.id, Key: e.Key, Kind: e.Kind, Name: e.Name, Namespace: e.Namespace, Status: row.Status, Reason: e.Reason, Message: e.Message, Node: row.Node}
		sev, _ := timeline.AlertSeverity(e.Severity, "")
		t := home.Thing{ID: "alert/" + c.id + "/" + e.Key, Kind: home.Alert, Title: alertTitle(e, row), Cluster: c.id, Env: c.env, Severity: sev, Objects: []home.Object{o}, Workloads: []home.Object{g.workloadOf(c.id, o)},
			Node: row.Node, Acked: row.Ack != nil, OpensAt: opens[e.Key]}
		t.Began = now
		for _, was := range g.began[c.id] {
			if was.Key() == e.Key && (was.UID == "" || e.UID == "" || was.UID == e.UID) {
				t.Began = was.Began
				break
			}
		}
		// A case opened from the alert is not older than it: the history has
		// an alert at the recorder's next look, up to 30 seconds after it
		// began, and by then someone may have taken it. Otherwise the row's
		// oldest thing, its key, would change under them.
		for _, x := range cov.For(e.Key, a.CaseObject()) {
			for _, b := range g.cases {
				if b.Number == x.Number && !t.Began.Before(b.Created) && t.Began.Sub(b.Created) <= alerthistory.WatchGap {
					t.Began = b.Created.Add(-time.Millisecond)
				}
			}
		}
		if e.Kind == views.AlertNode {
			t.Node, t.Down = e.Name, casework.NodeDownStatus(row.Status)
			t.Pods = g.podsOn(c.id, e.Name)
			if x, ok := cov.Node(c.id, e.Name); ok {
				t.Cases = append(t.Cases, home.Cover{Number: x.Number, Priority: x.Priority})
			}
		} else if e.Kind == views.AlertPod {
			pods[row.Node] = true
		}
		t.Cases = append(t.Cases, covers(e.Key, a.CaseObject())...)
		word := "warning"
		if views.AlertRank(e.Severity) > 1 {
			word = "critical"
		}
		t.NewCase = casework.AlertInput{Cluster: c.id, Key: e.Key, Name: a.Named(), Severity: word, Object: a.CaseObject(), Summary: cmp.Or(row.Why, row.LastMessage, row.WaitingMessage)}
		out = append(out, t)
	}
	if !wide {
		out = slices.DeleteFunc(out, func(t home.Thing) bool { return t.Objects[0].Kind == "Node" && !pods[t.Node] })
		// How many pods a node had is not theirs to know.
		for i := range out {
			out[i].Pods = 0
		}
	}
	for _, e := range g.own[c.id] {
		out = append(out, ownThing(g, c, e, covers, now))
	}
	return out
}

// ownThing is an alerting rule of the cluster's own Prometheus that fires.
func ownThing(g *homeGathered, c homeConn, e alertEntry, covers func(key, object string) []home.Cover, now time.Time) home.Thing {
	label := ""
	if e.Own != nil {
		label = e.Own.StoreSeverity
	}
	sev, _ := timeline.StoreAlertSeverity(label, e.Severity)
	t := home.Thing{ID: "alert/" + c.id + "/" + e.Key, Kind: home.Alert, Title: e.Reason, Cluster: c.id, Env: c.env, Severity: sev, Began: now}
	if e.Began != nil {
		t.Began = *e.Began
	}
	object := ""
	if e.Name != "" && e.ObjectKind != "" {
		o := home.Object{Kind: e.ObjectKind, Namespace: e.Namespace, Name: e.Name}
		t.Title += " on " + e.Name
		t.Objects, t.Workloads = []home.Object{o}, []home.Object{g.workloadOf(c.id, o)}
		switch e.ObjectKind {
		case "Node":
			t.Node = e.Name
		case "Pod":
			t.Node = g.nodeOf(c.id, e.Namespace, e.Name)
		}
		object = strings.TrimPrefix(e.Namespace+"/"+e.ObjectKind+"/"+e.Name, "/")
	}
	t.Cases = covers(e.Key, object)
	return t
}

func (g *homeGathered) nodeOf(cluster, ns, pod string) string {
	sc, ok := g.scopes[cluster]
	if !ok || sc.st == nil {
		return ""
	}
	raw, ok := sc.st.Row(live.ViewPods, ns+"/"+pod)
	var p struct {
		Node string `json:"node"`
	}
	if !ok || json.Unmarshal(raw, &p) != nil {
		return ""
	}
	return p.Node
}

// podsOn is how many pods are bound to a node, as the Nodes tab counts them.
func (g *homeGathered) podsOn(cluster, node string) int {
	sc, ok := g.scopes[cluster]
	if !ok || sc.st == nil {
		return 0
	}
	raw, ok := sc.st.Row(live.ViewNodes, node)
	var n struct {
		Pods struct {
			Running int `json:"running"`
		} `json:"pods"`
	}
	if !ok || json.Unmarshal(raw, &n) != nil {
		return 0
	}
	return n.Pods.Running
}

// alertTitle is an alert in a few words: "web-1 crash-loops", "worker-9
// stopped reporting".
func alertTitle(e alertEntry, row views.AlertRow) string {
	reason := cmp.Or(row.Waiting, row.Status)
	switch e.Kind {
	case views.AlertNode:
		switch {
		case strings.EqualFold(row.Status, "Unknown"):
			return e.Name + " stopped reporting"
		case casework.NodeDownStatus(row.Status):
			return e.Name + " is not ready"
		case len(row.Problems) > 0:
			return e.Name + ": " + homeLower(row.Problems[0].Title)
		}
	case views.AlertPod:
		switch {
		case reason == "CrashLoopBackOff":
			return e.Name + " crash-loops"
		case reason == "ImagePullBackOff" || reason == "ErrImagePull":
			return e.Name + " cannot pull its image"
		case strings.EqualFold(row.Status, "Unknown"):
			return e.Name + " is unknown: its node stopped reporting"
		case row.OOM || row.LastReason == "OOMKilled" && e.Severity != views.SevPending:
			return e.Name + " runs out of memory"
		case e.Severity == views.SevPending:
			if strings.Contains(row.Why, "nodes are available") {
				return e.Name + " is pending: no node fits"
			}
			return e.Name + " is pending"
		}
	case views.AlertPVC:
		if strings.EqualFold(row.Status, "Pending") {
			return e.Name + " waits for its volume"
		}
	}
	return e.Name + ": " + homeLower(cmp.Or(e.Reason, reason))
}

// homeLower starts a reason as the middle of a sentence, but for a word of
// capitals or a Kubernetes reason (OOMKilled, FailedMount).
func homeLower(s string) string {
	first, _, _ := strings.Cut(s, " ")
	if len(first) < 2 || first[1:] != strings.ToLower(first[1:]) {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func anomalyThing(row anomalyRow, env string, priority map[int]int) home.Thing {
	t := home.Thing{ID: "anomaly/" + cmp.Or(row.EarlyWarningID, row.AnomalyID), Kind: home.Anomaly, Title: row.Sentence, Cluster: row.Cluster, Env: env, Began: row.Began, Event: row.Event, Past: !row.Active}
	if row.Number > 0 {
		t.Ref = "A-" + strconv.FormatInt(row.Number, 10)
	}
	level := ""
	if row.Risk != nil {
		level = row.Risk.Level
	}
	if !row.Active && row.PeakRisk != "" {
		// One that ended is here for the highest risk it had (MX-70),
		// whatever its last rating.
		level = row.PeakRisk
	}
	t.Severity, _ = timeline.RiskSeverity(level, row.Severity)
	if row.Type == anomalyEarlyWarning {
		t.Kind = home.Warning
		if !row.OutcomeDueAt.IsZero() {
			t.Expect = &home.Expect{By: row.OutcomeDueAt, Text: cmp.Or(row.predicts, row.Title), Basis: row.Basis}
		}
	} else if f := row.Finding; f != nil && f.Arrives != nil && !f.Arrives.From.IsZero() {
		t.Expect = &home.Expect{By: f.Arrives.From, Text: "It reaches its limit", Basis: f.Basis}
	}
	for _, o := range row.Objects {
		if o.Name == "" || o.Kind == "Cluster" {
			continue
		}
		t.Objects = append(t.Objects, home.Object{Kind: o.Kind, Namespace: o.Namespace, Name: o.Name})
		on := o.Node
		if o.Kind == "Node" {
			on = o.Name
		}
		if len(t.Objects) == 1 {
			t.Node = on
		} else if t.Node != on {
			t.Node = ""
		}
	}
	if w := row.Workload; w != nil {
		t.Workloads = []home.Object{{Kind: w.Kind, Namespace: w.Namespace, Name: w.Name}}
	}
	if row.Case != nil {
		t.Cases = []home.Cover{{Number: row.Case.Number, Priority: priority[row.Case.Number]}}
	}
	if tr := row.Triage; tr != nil && tr.State == lestrade.TriageAnswered {
		switch tr.Verdict {
		case lestrade.VerdictWatch:
			t.Says = "keep watching"
		case lestrade.VerdictCase:
			t.Says = "open a case"
		case lestrade.VerdictDismiss:
			t.Says = "dismiss it"
		}
	}
	return t
}

func (g *homeGathered) targets(cluster string, list []string) (objects, workloads []home.Object) {
	for _, tg := range list {
		o, ok := planned.Target(tg)
		if !ok {
			continue
		}
		x := home.Object{Kind: canonical(o.Kind), Namespace: o.Namespace, Name: o.Name}
		w := g.workloadOf(cluster, x)
		if !slices.Contains(objects, x) {
			objects = append(objects, x)
		}
		if w.Kind != "Node" && !slices.Contains(workloads, w) {
			workloads = append(workloads, w)
		}
	}
	return objects, workloads
}

func (s *Server) proposalThing(g *homeGathered, v proposalView, env string, priority map[int]int) home.Thing {
	t := home.Thing{ID: "proposal/" + v.ID, Kind: home.Proposal, Ref: v.ID, Title: v.Title, Cluster: v.Cluster, Env: env, Began: v.Created, Waits: v.CanApprove, Own: v.Mine && !v.CanApprove, Does: "change"}
	var targets []string
	for _, p := range v.Card.Plans {
		targets = append(targets, p.Targets...)
	}
	t.Objects, t.Workloads = g.targets(v.Cluster, targets)
	for _, id := range v.Resolves {
		if n, ok := caseNumber(id); ok {
			t.Cases = append(t.Cases, home.Cover{Number: n, Priority: priority[n]})
		}
	}
	return t
}

// requestThing is one of the approvals that wait, by the address the Inbox
// gives it (approvalId, web/src/components/aiops/inboxRows.tsx).
func (s *Server) requestThing(g *homeGathered, row approvalRow, env string) home.Thing {
	t := home.Thing{Kind: home.Request, Title: row.What, Cluster: row.Cluster, Env: env, Waits: !row.Own, Own: row.Own}
	if row.RequestedAt != nil {
		t.Began = *row.RequestedAt
	}
	id := row.ID
	switch row.Kind {
	case approvalRun:
		t.Does, t.Title, id = "run", "Run "+row.What, "run-"+row.Cluster+"-"+row.ID
	case approvalScript:
		t.Does, t.Title, id = "script", "Script "+row.What, fmt.Sprintf("script-%s-v%d", row.Script, row.Version)
	case approvalCommand:
		t.Does = "command"
	default:
		t.Does = "change"
	}
	t.ID, t.By = "approval/"+id, row.RequestedBy
	t.Objects, t.Workloads = g.targets(row.Cluster, row.targets)
	return t
}

// homeSince is when the person was last here, as the browser says it with
// ?since=; zero, a day ago, for a first visit, a moment that is none and one
// ahead of the console's clock.
func homeSince(r *http.Request, now time.Time) time.Time {
	t, err := time.Parse(time.RFC3339, r.URL.Query().Get("since"))
	if err != nil || t.After(now) {
		return time.Time{}
	}
	return t.UTC()
}
