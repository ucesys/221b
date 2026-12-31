package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/home"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/views"
)

// The table of Home's last 24 hours (docs/home.md, The last 24 hours;
// HM-18 to HM-21, ADR-185): a line for each cluster, or for one cluster
// its namespaces that had an alert or a change, each with 48 bars from the
// history of alerts and the day's changes. The page asks for it every two
// minutes, apart from the rows.

// homeDayWait is how long the table waits for what it reads: longer than
// the rows, which are on the page already.
const homeDayWait = 15 * time.Second

// homeMarks is how many changes a line has at most, the newest.
const homeMarks = 200

type homeDayAnswer struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	By   string    `json:"by"`
	// Cluster is the one whose namespaces the lines are.
	Cluster string     `json:"cluster,omitempty"`
	Lines   []homeLine `json:"lines"`
	// Apps are the lines of who sees some namespaces only.
	Apps []homeApp `json:"apps,omitempty"`
	// Rest counts what has no line, since nothing was wrong or changed.
	Rest *homeRest `json:"rest,omitempty"`
	// Gaps says that part of the day was not watched.
	Gaps bool `json:"gaps,omitempty"`
	// Cut names what could not be read.
	Cut []string `json:"cut"`
}

// homeLine is a cluster's or a namespace's day.
type homeLine struct {
	// Key is the cluster's id or the namespace; "" is what is in no
	// namespace: the nodes, and changes to the cluster itself.
	Key string `json:"key"`
	// Bars has a letter for each half hour (alerthistory.Bars); "" when
	// the history cannot be read, or not for this person.
	Bars    string     `json:"bars"`
	Changes []homeMark `json:"changes"`
	// Now is what a namespace has now; none when the cluster cannot be
	// reached, and for a cluster, which the page knows more of.
	Now *homeNow `json:"now,omitempty"`

	env  string
	rank int
}

type homeMark struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
	// Full is the whole of what was done, where Text is its short form.
	Full string `json:"full,omitempty"`
}

// homeNow counts what is the matter now, the acknowledged left out, and
// how many pods run (nodes are ready, for the line of no namespace).
type homeNow struct {
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
	Total    int `json:"total"`
	Running  int `json:"running"`
}

type homeRest struct {
	Nodes      int `json:"nodes"`
	Namespaces int `json:"namespaces"`
}

// getHomeDay answers GET /api/v1/home/day.
func (s *Server) getHomeDay(w http.ResponseWriter, r *http.Request) {
	by := cmp.Or(r.URL.Query().Get("by"), homeOfClusters)
	if by != homeOfClusters && by != homeOfNamespaces && by != homeOfApps {
		jsonError(w, http.StatusBadRequest, "by is clusters, namespaces or apps")
		return
	}
	conns := s.homeConns()
	if by == homeOfNamespaces {
		id := r.URL.Query().Get("cluster")
		if id == "" && len(conns) > 0 {
			id = conns[0].id
		}
		i := slices.IndexFunc(conns, func(c homeConn) bool { return c.id == id })
		if i < 0 {
			jsonError(w, http.StatusNotFound, "no cluster "+strconv.Quote(id))
			return
		}
		conns = conns[i : i+1]
	}
	ctx, cancel := context.WithTimeout(r.Context(), homeDayWait)
	defer cancel()
	b, _ := json.Marshal(s.homeDayOf(r.WithContext(ctx), by, conns, s.opts.Now().UTC()))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, b)
}

// homeClusterDay is what was read of one cluster's day, as the person may see
// it.
type homeClusterDay struct {
	conn homeConn
	// bars says its bars can be drawn: the history was read, and what the
	// person may see of it is known.
	bars    bool
	alerts  []alerthistory.Alert
	watches []alerthistory.Watch
	since   time.Time
	changes []home.Change
	now     []alertEntry
	// names are the namespaces the person sees, with their pods.
	names []views.NamespaceRow
	nodes homeNow
}

func (s *Server) homeDayOf(r *http.Request, by string, conns []homeConn, now time.Time) homeDayAnswer {
	from := alerthistory.BarsFrom(now)
	out := homeDayAnswer{From: from, To: now, By: by, Lines: []homeLine{}, Cut: []string{}}
	days := s.readHomeDays(r, conns, from, now, &out.Cut)
	switch by {
	case homeOfApps:
		list, err := s.homeAppsOf(r, conns)
		if err != nil {
			out.Cut = append(out.Cut, err.Error())
		}
		of := map[string]homeClusterDay{}
		for _, d := range days {
			of[d.conn.id] = d
		}
		out.Apps = appLines(list, of, s.deployedHere(r.Context()), from, now)
	case homeOfNamespaces:
		out.Cluster = conns[0].id
		out.Lines, out.Rest = namespaceLines(days[0], from, now)
	default:
		for _, d := range days {
			l := homeLine{Key: d.conn.id, env: d.conn.env, Bars: d.draw(d.alerts, from, now), Changes: marks(d.changes), rank: worstNow(d.now)}
			if d.conn.lost {
				l.rank = 3
			}
			out.Lines = append(out.Lines, l)
		}
	}
	sortLines(out.Lines)
	for _, d := range days {
		out.Gaps = out.Gaps || d.bars && strings.Contains(d.draw(nil, from, now), "-")
	}
	return out
}

// readHomeDays reads each cluster's day at once, and the history for all of
// them in one query.
func (s *Server) readHomeDays(r *http.Request, conns []homeConn, from, now time.Time, cut *[]string) []homeClusterDay {
	ctx := r.Context()
	type kept struct {
		alerts  map[string][]alerthistory.Alert
		watches map[string][]alerthistory.Watch
		since   map[string]time.Time
	}
	var ids []string
	for _, c := range conns {
		ids = append(ids, c.id)
	}
	k, err := within(ctx, func(ctx context.Context) (kept, error) {
		k := kept{alerts: map[string][]alerthistory.Alert{}, watches: map[string][]alerthistory.Watch{}}
		if s.opts.AlertHistory == nil {
			return k, errors.New("this console keeps none")
		}
		alerts, err := s.opts.AlertHistory.During(ctx, ids, from, now)
		if err != nil {
			return k, err
		}
		watches, err := s.opts.AlertHistory.Watches(ctx, ids, from)
		if err != nil {
			return k, err
		}
		for _, a := range alerts {
			k.alerts[a.Cluster] = append(k.alerts[a.Cluster], a)
		}
		for _, w := range watches {
			k.watches[w.Cluster] = append(k.watches[w.Cluster], w)
		}
		k.since, err = s.opts.AlertHistory.WatchedSince(ctx, ids)
		return k, err
	})
	if err != nil {
		*cut = append(*cut, "The history of alerts could not be read: "+err.Error())
	}
	who := s.homeWho(r)
	out := make([]homeClusterDay, len(conns))
	var mu sync.Mutex
	miss := func(c homeConn, what string, err error) {
		mu.Lock()
		defer mu.Unlock()
		*cut = append(*cut, what+" of "+cmp.Or(c.name, c.id)+" could not be read: "+err.Error())
	}
	var wg sync.WaitGroup
	for i, c := range conns {
		out[i] = homeClusterDay{conn: c, watches: k.watches[c.id], since: k.since[c.id]}
		wg.Add(2)
		go func() {
			defer wg.Done()
			d := &out[i]
			x, err2 := within(ctx, func(ctx context.Context) (homeClusterDay, error) {
				return s.homeClusterNow(r.WithContext(ctx), c, who, k.alerts[c.id])
			})
			d.alerts, d.now, d.names, d.nodes = x.alerts, x.now, x.names, x.nodes
			d.bars = err == nil && err2 == nil
			if err2 != nil && c.up {
				miss(c, "The alerts", err2)
			}
		}()
		go func() {
			defer wg.Done()
			// A lost cluster's changes are those the console made and
			// recorded itself; its Prometheus is not asked.
			if !c.up {
				return
			}
			list, err := within(ctx, func(context.Context) ([]home.Change, error) { return s.homeDayChanges(r, c.id, now) })
			if err != nil {
				miss(c, "The changes", err)
			}
			for _, ch := range list {
				if !ch.At.Before(from) {
					out[i].changes = append(out[i].changes, ch)
				}
			}
		}()
	}
	wg.Wait()
	slices.Sort(*cut)
	return out
}

// homeClusterNow is what the person may see of a cluster's alerts of the
// day, and what it has now.
func (s *Server) homeClusterNow(r *http.Request, c homeConn, who homeWho, day []alerthistory.Alert) (homeClusterDay, error) {
	var d homeClusterDay
	var names []string
	for _, a := range day {
		if a.Namespace != "" {
			names = append(names, a.Namespace)
		}
	}
	if !c.up && who.everything {
		// A cluster that cannot be reached cannot be asked what they may
		// see of it, and they see all of the console.
		d.alerts = day
		return d, nil
	}
	sc := s.scopeOf(r, c.id, mergeNames(nil, names))
	if sc.cluster.Error != "" {
		return d, errors.New(sc.cluster.Error)
	}
	d.alerts = sc.seen(day)
	if !c.up {
		return d, nil
	}
	for _, e := range sc.current(nil) {
		var row views.AlertRow
		if views.AlertRank(e.Severity) > 0 && json.Unmarshal(e.Row, &row) == nil && row.Ack == nil {
			d.now = append(d.now, e)
		}
	}
	st, cl, _ := s.alertCluster(c.id)
	if st == nil || cl == nil {
		return d, nil
	}
	var f live.Filter
	if p := s.person(r); !p.Nobody() {
		acc := s.opts.Access.For(c.id, cl, p)
		if _, err := s.prepare(r.Context(), acc, cl, []string{live.ViewNodes, live.ViewNamespaces}); err != nil {
			return d, err
		}
		f = filterOf(acc)
	}
	var snap struct {
		Views map[string]struct {
			Rows []json.RawMessage `json:"rows"`
		} `json:"views"`
	}
	if err := json.Unmarshal(st.Snapshot([]string{live.ViewNodes, live.ViewNamespaces}, f), &snap); err != nil {
		return d, err
	}
	for _, raw := range snap.Views[live.ViewNamespaces].Rows {
		var row views.NamespaceRow
		if json.Unmarshal(raw, &row) == nil {
			d.names = append(d.names, row)
		}
	}
	for _, raw := range snap.Views[live.ViewNodes].Rows {
		var n struct {
			Role   string `json:"role"`
			Status string `json:"status"`
		}
		// Hosts outside Kubernetes are no part of the cluster's figures.
		if json.Unmarshal(raw, &n) == nil && n.Role != "host" {
			d.nodes.Total++
			if nodeUp(n.Status) {
				d.nodes.Running++
			}
		}
	}
	return d, nil
}

// seen are the history's alerts the person may see, as history says of
// each what it may say.
func (sc alertsScope) seen(list []alerthistory.Alert) []alerthistory.Alert {
	var out []alerthistory.Alert
	for _, a := range list {
		if len(sc.history([]alerthistory.Alert{a}, false)) > 0 {
			out = append(out, a)
		}
	}
	return out
}

// draw is the bars of some of the cluster's alerts.
func (d homeClusterDay) draw(alerts []alerthistory.Alert, from, now time.Time) string {
	if !d.bars {
		return ""
	}
	return alerthistory.Bars(alerts, d.watches, d.since, from, now)
}

// namespaceLines are the namespaces of one cluster that had an alert or a
// change in the day, and how much has no line. What is in no namespace has
// one of its own.
func namespaceLines(d homeClusterDay, from, now time.Time) ([]homeLine, *homeRest) {
	alerts, changes, on := map[string][]alerthistory.Alert{}, map[string][]home.Change{}, map[string][]alertEntry{}
	keys := map[string]bool{}
	for _, a := range d.alerts {
		alerts[a.Namespace] = append(alerts[a.Namespace], a)
		keys[a.Namespace] = true
	}
	for _, e := range d.now {
		on[e.Namespace] = append(on[e.Namespace], e)
		keys[e.Namespace] = true
	}
	for _, c := range d.changes {
		var in []string
		for _, o := range c.Objects {
			in = append(in, o.Namespace)
		}
		if len(in) == 0 {
			in = []string{""}
		}
		for _, ns := range mergeNames(nil, in) {
			changes[ns] = append(changes[ns], c)
			keys[ns] = true
		}
	}
	rest := homeRest{Nodes: d.nodes.Total}
	if keys[""] {
		rest.Nodes = 0
	}
	has := map[string]*homeNow{"": {Total: d.nodes.Total, Running: d.nodes.Running}}
	for _, row := range d.names {
		has[row.Name] = &homeNow{Total: row.Pods, Running: row.Pods - row.PodsNotRunning}
		if !keys[row.Name] {
			rest.Namespaces++
		}
	}
	out := []homeLine{}
	for ns := range keys {
		l := homeLine{Key: ns, Bars: d.draw(alerts[ns], from, now), Changes: marks(changes[ns]), rank: worstNow(on[ns])}
		if d.conn.up {
			// A namespace that is gone has nothing now.
			l.Now = cmp.Or(has[ns], &homeNow{})
			for _, e := range on[ns] {
				if views.AlertRank(e.Severity) > 1 {
					l.Now.Errors++
				} else {
					l.Now.Warnings++
				}
			}
		}
		out = append(out, l)
	}
	if !d.conn.up {
		return out, nil
	}
	return out, &rest
}

func worstNow(list []alertEntry) int {
	worst := 0
	for _, e := range list {
		worst = max(worst, views.AlertRank(e.Severity))
	}
	return worst
}

// sortLines puts the worst first: by what is on now, then the clusters'
// environment as the rows have it, then the worst of the day, then the
// name.
func sortLines(list []homeLine) {
	day := func(l homeLine) int {
		return strings.Count(l.Bars, "e")*100 + strings.Count(l.Bars, "w")
	}
	slices.SortFunc(list, func(a, b homeLine) int {
		return cmp.Or(cmp.Compare(b.rank, a.rank), home.ByEnv(a.env, b.env), cmp.Compare(day(b), day(a)), strings.Compare(a.Key, b.Key))
	})
}

func marks(list []home.Change) []homeMark {
	out := []homeMark{}
	for _, c := range list[max(0, len(list)-homeMarks):] {
		m := homeMark{At: c.At, Text: c.Text}
		if c.Full != c.Text {
			m.Full = c.Full
		}
		out = append(out, m)
	}
	return out
}
