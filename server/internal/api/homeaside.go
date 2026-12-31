package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/home"
	"github.com/ucesys/221b/server/internal/imagecheck"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/schedule"
	"github.com/ucesys/221b/server/internal/views"
)

// Beside Home's rows (docs/home.md): what comes (HM-23), what the agents
// did (HM-24), what came and went since the person was last here (HM-22),
// and what there is to do when nothing needs attention (HM-25).

// The limits of Coming up, by what is to come.
const (
	comingMost        = 6
	comingDay         = 24 * time.Hour
	comingJobs        = 7 * 24 * time.Hour
	comingCredentials = 21 * 24 * time.Hour
	didMost           = 5
)

// homeDue is one line of Coming up.
type homeDue struct {
	At time.Time `json:"at"`
	// By says it is by that time, and may be sooner.
	By   bool   `json:"by,omitempty"`
	Text string `json:"text"`
	// Note is said under it.
	Note        string `json:"note,omitempty"`
	Cluster     string `json:"cluster,omitempty"`
	ClusterName string `json:"clusterName,omitempty"`
	// Kind and ID are the record it is of: an anomaly, a case, a job, a
	// cluster, or an object (Object) of the cluster. Ref is what people
	// call it.
	Kind   string       `json:"kind"`
	ID     string       `json:"id,omitempty"`
	Ref    string       `json:"ref,omitempty"`
	Object *home.Object `json:"object,omitempty"`

	within time.Duration
}

// comingUp keeps what is to come within its limit, the soonest first, at
// most six.
func comingUp(list []homeDue, now time.Time) []homeDue {
	out := []homeDue{}
	for _, d := range list {
		if left := d.At.Sub(now); left > 0 && (d.within == 0 || left <= d.within) {
			out = append(out, d)
		}
	}
	slices.SortStableFunc(out, func(a, b homeDue) int {
		return cmp.Or(a.At.Compare(b.At), strings.Compare(a.Kind+a.ID, b.Kind+b.ID))
	})
	return out[:min(len(out), comingMost)]
}

// daily says whether a schedule runs once a day or less often: a day that
// loses an hour to the clocks has 23.
func daily(sp *schedule.Spec, next time.Time) bool {
	if sp == nil {
		return true
	}
	s, err := schedule.Parse(*sp)
	if err != nil {
		return false
	}
	for range 4 {
		after := s.Next(next)
		if after.IsZero() {
			return true
		}
		if after.Sub(next) < 23*time.Hour {
			return false
		}
		next = after
	}
	return true
}

// homeComing are the lines of what was gathered.
func (g *homeGathered) homeComing(conns []homeConn, view string, things []home.Thing, now time.Time) []homeDue {
	var list []homeDue
	names := map[string]string{}
	for _, c := range conns {
		names[c.id] = cmp.Or(c.name, c.id)
		if c.expires != nil && view != homeOfApps {
			list = append(list, homeDue{At: *c.expires, Text: "The credential for " + names[c.id] + " expires", Note: "221B loses that cluster then", Kind: "cluster", ID: c.id, within: comingCredentials})
		}
	}
	for _, t := range things {
		switch {
		case t.Expect != nil && !t.Past:
			d := homeDue{At: t.Expect.By, By: true, Text: t.Expect.Text, Cluster: t.Cluster, ClusterName: names[t.Cluster], Kind: string(t.Kind), ID: t.ID, Ref: t.Ref}
			if t.Kind != home.Warning {
				d.Text, d.within = t.Title, comingDay
				d.Note = "it reaches its limit"
			}
			list = append(list, d)
		case t.Kind == home.Case && t.Mine && !t.Due.IsZero():
			what := map[string]string{"reply": "A reply to the reporter is due", "fix": "A fix is due"}[t.DueWhat]
			list = append(list, homeDue{At: t.Due, By: true, Text: what, Note: t.Title, Cluster: t.Cluster, ClusterName: names[t.Cluster], Kind: "case", ID: t.ID, Ref: t.Ref, within: comingDay})
		}
	}
	for _, j := range g.jobs {
		if j.On && !j.Next.IsZero() && daily(j.When.Schedule, j.Next) {
			list = append(list, homeDue{At: j.Next, Text: cmp.Or(j.Name, j.Label), Kind: "job", ID: j.ID, within: comingJobs})
		}
	}
	list = append(list, notRaised(g.limits, things)...)
	return comingUp(append(list, g.certs...), now)
}

// homeCerts are when the certificates of a cluster's Ingresses expire, as
// the Networks tab reads them, for the hosts the person may see.
func (s *Server) homeCerts(r *http.Request, c homeConn) ([]homeDue, error) {
	st, cl, _ := s.alertCluster(c.id)
	if st == nil || cl == nil {
		return nil, nil
	}
	var f live.Filter
	if p := s.person(r); !p.Nobody() {
		acc := s.opts.Access.For(c.id, cl, p)
		if _, err := s.prepare(r.Context(), acc, cl, []string{live.ViewNetworks}); err != nil {
			return nil, err
		}
		f = filterOf(acc)
	}
	var snap struct {
		Views map[string]struct {
			Rows []json.RawMessage `json:"rows"`
		} `json:"views"`
	}
	if err := json.Unmarshal(st.Snapshot([]string{live.ViewNetworks}, f), &snap); err != nil {
		return nil, err
	}
	var out []homeDue
	seen := map[string]bool{}
	for _, raw := range snap.Views[live.ViewNetworks].Rows {
		var row views.TraceRow
		if !bytes.Contains(raw, []byte(`"notAfter"`)) || json.Unmarshal(raw, &row) != nil || row.NotAfter == nil {
			continue
		}
		o := home.Object{Kind: "Ingress", Namespace: row.Namespace, Name: row.Ingress}
		if k := row.Host + "|" + o.Namespace + "/" + o.Name; !seen[k] {
			seen[k] = true
			out = append(out, homeDue{At: *row.NotAfter, Text: "The certificate of " + cmp.Or(row.Host, o.Name) + " expires", Cluster: c.id, ClusterName: cmp.Or(c.name, c.id), Kind: "object", ID: k, Object: &o, within: comingCredentials})
		}
	}
	return out, nil
}

// homeDid is a line of What the agents did.
type homeDid struct {
	Agent string `json:"agent"`
	Text  string `json:"text"`
	// Failed says a run of its failed: Kind and ID are the run then.
	Failed bool   `json:"failed,omitempty"`
	Kind   string `json:"kind,omitempty"`
	ID     string `json:"id,omitempty"`
}

// homeAgents has a line for each agent that did something since a moment:
// those whose run failed first, then the one that worked last, at most
// five.
func homeAgents(runs []jobs.RunBrief, views map[string]jobs.View, cardsMade []cards.Card, anomalies []anomalyRow, since time.Time, quiet bool) []homeDid {
	type agent struct {
		name  string
		last  time.Time
		runs  map[string][]jobs.RunBrief // by the job's kind
		order []string
	}
	by := map[string]*agent{}
	var failed []homeDid
	fails := map[string]int{}
	at := func(name string, t time.Time) *agent {
		a := by[name]
		if a == nil {
			a = &agent{name: name, runs: map[string][]jobs.RunBrief{}}
			by[name] = a
		}
		if t.After(a.last) {
			a.last = t
		}
		return a
	}
	for _, r := range runs {
		if !r.Ended.After(since) {
			continue
		}
		v := views[r.Job]
		name := cmp.Or(v.AgentName, r.Label, v.Label)
		switch r.Status {
		case jobs.StatusFailed, jobs.StatusBudget, jobs.StatusInterrupted:
			if i, ok := fails[r.Job]; ok {
				// The newest is said, the runs being newest first.
				failed[i].ID = cmp.Or(failed[i].ID, r.ID)
				continue
			}
			fails[r.Job] = len(failed)
			what := cmp.Or(v.Name, r.Label, v.Label)
			failed = append(failed, homeDid{Agent: name, Text: "did not finish " + strconv.Quote(what) + ": " + firstWords(cmp.Or(r.Note, "its run failed"), 140), Failed: true, Kind: "run", ID: r.ID})
		case jobs.StatusOK:
			if v.AgentName == "" || v.NoAI {
				continue // a backup or a cleaning is no agent's work
			}
			a := at(name, r.Ended)
			if _, ok := a.runs[v.Kind]; !ok {
				a.order = append(a.order, v.Kind)
			}
			a.runs[v.Kind] = append(a.runs[v.Kind], r)
		}
	}
	extra := map[string][]string{}
	for _, c := range cardsMade {
		if p := c.ProposedBy; p != nil && p.Kind == cards.ActorAgent && p.Name != "" && c.Created.After(since) {
			at(p.Name, c.Created)
			extra[p.Name] = append(extra[p.Name], c.ID)
		}
	}
	judged, dismissed, raised := 0, 0, 0
	for _, x := range anomalies {
		if x.Began.After(since) && x.Type != anomalyRecorded {
			raised++
		}
		if t := x.Triage; t != nil && t.State == lestrade.TriageAnswered && t.Answered != nil && t.Answered.After(since) {
			judged++
			if x.Dismissed != nil && x.Dismissed.ByWiggins {
				dismissed++
			}
		}
	}
	var out []homeDid
	var list []*agent
	for _, a := range by {
		list = append(list, a)
	}
	slices.SortFunc(list, func(a, b *agent) int {
		return cmp.Or(b.last.Compare(a.last), strings.Compare(a.name, b.name))
	})
	for _, a := range list {
		var did []string
		for _, kind := range a.order {
			did = append(did, runsText(kind, a.runs[kind], judged, dismissed))
		}
		if ids := extra[a.name]; len(ids) > 0 {
			slices.Sort(ids)
			did = append(did, "proposed "+named(ids, "change", "changes"))
		}
		out = append(out, homeDid{Agent: a.name, Text: andJoin(did)})
	}
	if raised > 0 {
		out = append(out, homeDid{Agent: "Lestrade", Text: "raised " + count(raised, "anomaly", "anomalies"), Kind: "anomalies"})
	} else if quiet && anomalies != nil {
		out = append(out, homeDid{Agent: "Lestrade", Text: "raised nothing", Kind: "anomalies"})
	}
	out = append(failed, out...)
	return append([]homeDid{}, out[:min(len(out), didMost)]...)
}

// runsText is what an agent's runs of one kind did, in a few words.
func runsText(kind string, runs []jobs.RunBrief, judged, dismissed int) string {
	opened, refs, on := 0, []string{}, map[string]bool{}
	for _, r := range runs {
		opened += r.Routed.Opened + r.Routed.Reopened + r.Routed.Regression
		if ref := strings.TrimPrefix(r.Ref, "case:"); ref != "" && !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
		for _, c := range r.Clusters {
			on[c] = true
		}
	}
	and := ""
	if opened > 0 {
		and = " and opened " + count(opened, "case", "cases")
	}
	switch kind {
	case jobs.KindCase:
		slices.Sort(refs)
		return "analyzed " + named(refs, "case", "cases")
	case jobs.KindAlert:
		return "diagnosed " + count(max(len(refs), 1), "alert", "alerts") + and
	case jobs.KindAudit:
		if and == "" {
			and = " and found nothing new"
		}
		return "checked " + count(max(len(on), 1), "cluster", "clusters") + and
	case jobs.KindTriage:
		return "read " + count(max(len(refs), 1), "report", "reports")
	case jobs.KindDigest:
		return "wrote the daily digest"
	case jobs.KindSignature:
		return "looked for a signature in " + count(max(len(refs), 1), "closed case", "closed cases")
	case jobs.KindCapacity:
		return "reviewed the capacity" + and
	case jobs.KindAnomalyTriage:
		switch {
		case dismissed > 0:
			return fmt.Sprintf("dismissed %d of %s", dismissed, count(judged, "anomaly", "anomalies"))
		case judged > 0:
			return "judged " + count(judged, "anomaly", "anomalies") + " and dismissed none"
		}
		return "judged " + count(len(runs), "anomaly", "anomalies")
	}
	var labels []string
	for _, r := range runs {
		if !slices.Contains(labels, r.Label) {
			labels = append(labels, r.Label)
		}
	}
	if len(labels) > 1 {
		return "ran " + count(len(labels), "job", "jobs") + and
	}
	return "ran " + strconv.Quote(labels[0]) + and
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// named says up to three by name, more by their number.
func named(ids []string, one, many string) string {
	if len(ids) == 0 {
		return "a " + one
	}
	if len(ids) > 3 {
		return count(len(ids), one, many)
	}
	return andJoin(ids)
}

func andJoin(list []string) string {
	if len(list) < 2 {
		return strings.Join(list, "")
	}
	return strings.Join(list[:len(list)-1], ", ") + " and " + list[len(list)-1]
}

// firstWords is the first line of a text, cut at a word.
func firstWords(s string, most int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	r := []rune(s)
	if len(r) <= most {
		return s
	}
	cut := string(r[:most])
	if i := strings.LastIndex(cut, " "); i > most/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:.") + "…"
}

// homeSpent is what was spent today; none while costs are hidden (CF-40).
func (s *Server) homeSpent(r *http.Request) *float64 {
	if s.opts.Settings != nil && !s.opts.Settings.Current().ShowsCosts() {
		return nil
	}
	return s.homeSpend(r).figure()
}

// figure is the day's spend as one: the agents' ledger, which holds what
// the jobs spent too, or for who does not see the ledger the jobs' own.
func (sp *homeSpend) figure() *float64 {
	if sp == nil || sp.State != homeReady {
		return nil
	}
	if sp.AIUSD != nil {
		return sp.AIUSD
	}
	return sp.JobsUSD
}

// clearedSince counts the alerts that came and went since a moment, each
// object once: one that is on again, or that a row or a count of the page
// has, did not go.
func clearedSince(list []alerthistory.Alert, on map[string]bool, anomalies []anomalyRow, since time.Time) int {
	gone := map[string]bool{}
	for _, a := range list {
		k := "alert/" + a.Cluster + "/" + a.Key()
		if a.Began.After(since) && a.Ended != nil && !on[k] {
			gone[k] = true
		}
	}
	for _, x := range anomalies {
		if k := "anomaly/" + cmp.Or(x.EarlyWarningID, x.AnomalyID); x.Began.After(since) && !x.Active && !on[k] {
			gone[k] = true
		}
	}
	return len(gone)
}

// homeQuiet is what there is to do when nothing needs attention.
type homeQuiet struct {
	Cases  []homeQuietCase  `json:"cases"`
	Images []homeQuietImage `json:"images"`
}

type homeQuietCase struct {
	ID       string       `json:"id"`
	Number   int          `json:"number"`
	Title    string       `json:"title"`
	Priority int          `json:"priority"`
	Cluster  string       `json:"cluster,omitempty"`
	Object   *home.Object `json:"object,omitempty"`
	Created  time.Time    `json:"created"`
}

type homeQuietImage struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Release   string `json:"release"`
	Image     string `json:"image"`
	Runs      string `json:"runs"`
	Newer     string `json:"newer"`
}

// quietCases are up to three cases of P3 or P4, the oldest first.
func quietCases(things []home.Thing) []homeQuietCase {
	out := []homeQuietCase{}
	for _, t := range things {
		if t.Kind != home.Case || t.Priority < 3 {
			continue
		}
		c := homeQuietCase{ID: t.Ref, Number: t.Number, Title: t.Title, Priority: t.Priority, Cluster: t.Cluster, Created: t.Began}
		if len(t.Objects) > 0 {
			c.Object = &t.Objects[0]
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b homeQuietCase) int { return cmp.Or(a.Created.Compare(b.Created), a.Number-b.Number) })
	return out[:min(len(out), 3)]
}

// quietImages are up to two Helm releases with a newer image published, as
// the Helm tab knows it: what the checks have found, waiting for none.
func (s *Server) quietImages(r *http.Request, conns []homeConn) []homeQuietImage {
	out := []homeQuietImage{}
	if !s.checksImages() {
		return out
	}
	for _, c := range conns {
		_, cl, _ := s.alertCluster(c.id)
		if !c.up || cl == nil || !cl.SecretsRead() {
			continue
		}
		a := s.access(r, cl)
		if s.opts.Clusters != nil {
			a = nil
			if p := s.person(r); !p.Nobody() {
				a = s.opts.Access.For(c.id, cl, p)
			}
		}
		if _, err := s.prepare(r.Context(), a, cl, []string{live.ViewHelm}); err != nil {
			continue
		}
		for _, key := range views.ReleaseKeys(cl) {
			if a != nil && !a.Allow(live.ViewHelm, key) {
				continue
			}
			ns, name, _ := strings.Cut(key, "/")
			for _, ref := range views.ReleaseImages(cl, ns, name) {
				res := s.checkImage(ref)
				im := apps.ParseImage(ref)
				// A tag that moved is no version to go to.
				if res.State != imagecheck.StateNewer || res.Newer == im.Tag {
					continue
				}
				out = append(out, homeQuietImage{Cluster: c.id, Namespace: ns, Release: name, Image: im.Repository, Runs: im.Tag, Newer: res.Newer})
				break
			}
			if len(out) == 2 {
				return out
			}
		}
	}
	return out
}

// gatherAside reads what stands beside the rows, each source as its own
// page reads it.
func (s *Server) gatherAside(r *http.Request, g *homeGathered, conns []homeConn, since, now time.Time, run func(func())) {
	ctx := r.Context()
	var ids []string
	for _, c := range conns {
		ids = append(ids, c.id)
		if c.up {
			run(func() {
				list, err := within(ctx, func(ctx context.Context) ([]homeDue, error) { return s.homeCerts(r.WithContext(ctx), c) })
				if err != nil {
					g.miss("certificates", c.id, err)
				}
				g.keep(func() { g.certs = append(g.certs, list...) })
			})
		}
	}
	if s.opts.Learning != nil && len(ids) > 0 {
		run(func() {
			list, err := within(ctx, func(ctx context.Context) ([]homeDue, error) { return s.homeCapacity(r.WithContext(ctx), conns, now) })
			if err != nil {
				g.miss("capacity", "", err)
				return
			}
			g.keep(func() { g.limits = list })
		})
	}
	if s.opts.AlertHistory != nil && !since.IsZero() && len(ids) > 0 {
		run(func() {
			list, err := within(ctx, func(ctx context.Context) ([]alerthistory.Alert, error) {
				return s.opts.AlertHistory.During(ctx, ids, since, now)
			})
			// That it cannot be read is said already, of what is on now.
			if err == nil {
				g.keep(func() { g.past = list })
			}
		})
	}
	if s.opts.Anomalies != nil || s.opts.Observations.Anomalies != nil {
		run(func() {
			read, err := within(ctx, func(ctx context.Context) (anomaliesRead, error) {
				return s.anomalyRows(r.WithContext(ctx), ids, anomalyAsk{At: now, Ended: true, Dismissed: true})
			})
			if err == nil && read.unread == "" {
				g.keep(func() { g.day = read.rows })
			}
		})
	}
	if s.opts.Cards != nil && s.maySeeCards(r) {
		run(func() {
			// That they cannot be read is said of those that wait.
			if list, err := within(ctx, func(ctx context.Context) ([]cards.Card, error) { return s.opts.Cards.List(ctx, cards.Filter{}) }); err == nil {
				g.keep(func() { g.made = list })
			}
		})
	}
	if s.opts.Jobs != nil {
		if c, ok := s.jobsCaller(r); ok && s.opts.Jobs.MayRead(ctx, c) {
			run(func() {
				type both struct {
					jobs []jobs.View
					runs []jobs.RunBrief
				}
				x, err := within(ctx, func(ctx context.Context) (both, error) {
					list, err := s.opts.Jobs.List(ctx)
					if err != nil {
						return both{}, err
					}
					runs, _, err := s.opts.Jobs.Runs(ctx, jobs.RunFilter{Limit: 500})
					return both{list, runs}, err
				})
				if err != nil {
					g.miss("jobs", "", err)
					return
				}
				g.keep(func() { g.jobs, g.runs, g.readsJobs = x.jobs, x.runs, true })
			})
		}
	}
}
