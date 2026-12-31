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

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/home"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/schedule"
	"github.com/ucesys/221b/server/internal/views"
)

// Home for someone who sees some namespaces only (docs/home.md, HM-27):
// their apps in the place of the clusters. An app is a Helm release in one
// of their namespaces, add-ons left out, or a workload that no release
// made.

// kindRelease is what an app that is a Helm release is.
const kindRelease = "HelmRelease"

// homeAppAt is an app on one cluster, as the person may see it.
type homeAppAt struct {
	conn      homeConn
	namespace string
	kind      string // kindRelease, or the workload's
	name      string
	chart     string
	version   string
	revision  int
	updated   time.Time
	// status is what is said of the release itself: "its upgrade failed".
	tone, status string
	makes        map[string]bool // "Kind/name" of what it is made of
	pods         map[string]bool
}

// key is what makes it the same app on another cluster: the name and the
// chart, or for a workload its kind.
func (a homeAppAt) key() string { return a.kind + "/" + a.chart + "/" + a.name }

// owns says whether an object is the app's: one that its release makes, its
// workload, or a pod or a claim of those, which may be gone.
func (a homeAppAt) owns(o home.Object) bool {
	if o.Namespace != a.namespace || o.Name == "" {
		return false
	}
	if strings.EqualFold(o.Kind, a.kind) && o.Name == a.name {
		return true
	}
	kind := canonical(o.Kind)
	if a.makes[kind+"/"+o.Name] || kind == "Pod" && a.pods[o.Name] {
		return true
	}
	for m := range a.makes {
		k, name, _ := strings.Cut(m, "/")
		switch {
		case kind == "Pod" && views.MadeBy(k, name, o.Name):
			return true
		case kind == "PersistentVolumeClaim" && k == "StatefulSet" && views.ClaimOf(name, o.Name):
			return true
		}
	}
	return false
}

// homeAppList are the apps of a cluster the person may see.
func (s *Server) homeAppList(r *http.Request, c homeConn) ([]homeAppAt, error) {
	st, cl, _ := s.alertCluster(c.id)
	if !c.up || st == nil || cl == nil {
		return nil, nil
	}
	var f live.Filter
	if p := s.person(r); !p.Nobody() {
		acc := s.opts.Access.For(c.id, cl, p)
		if _, err := s.prepare(r.Context(), acc, cl, homeViews); err != nil {
			return nil, err
		}
		f = filterOf(acc)
	}
	var snap struct {
		Views map[string]struct {
			Rows []json.RawMessage `json:"rows"`
		} `json:"views"`
	}
	if err := json.Unmarshal(st.Snapshot([]string{live.ViewPods, live.ViewHelm}, f), &snap); err != nil {
		return nil, err
	}
	var out []homeAppAt
	// The add-ons are kept until their pods are told from the rest.
	addOns := []homeAppAt{}
	for _, raw := range snap.Views[live.ViewHelm].Rows {
		var row views.ReleaseRow
		if json.Unmarshal(raw, &row) != nil || row.Status == "uninstalled" {
			continue
		}
		a := homeAppAt{conn: c, namespace: row.Namespace, kind: kindRelease, name: row.Name, chart: row.Chart, version: cmp.Or(row.AppVersion, row.ChartVersion), revision: row.Revision, makes: map[string]bool{}, pods: map[string]bool{}}
		if row.Updated != nil {
			a.updated = *row.Updated
		}
		switch row.Tone {
		case "err":
			a.tone, a.status = "err", "its last upgrade failed"
			if row.Revision < 2 {
				a.status = "its installation failed"
			}
		case "warn":
			a.tone, a.status = "warn", strings.ReplaceAll(row.Status, "-", " ")
		}
		for _, m := range views.ReleaseMakes(cl, row.Namespace, row.Name) {
			a.makes[m] = true
		}
		if row.Group == "addons" {
			addOns = append(addOns, a)
			continue
		}
		out = append(out, a)
	}
	releases := len(out)
	of := map[string]int{}
	for _, raw := range snap.Views[live.ViewPods].Rows {
		var p views.PodRow
		if json.Unmarshal(raw, &p) != nil || views.SystemNamespace(p.Namespace) {
			continue
		}
		o := home.Object{Kind: "Pod", Namespace: p.Namespace, Name: p.Name}
		mine := func(a homeAppAt) bool {
			return a.namespace == p.Namespace && (p.Release == a.name || a.makes[p.OwnerKind+"/"+p.OwnerName] || a.owns(o))
		}
		if slices.ContainsFunc(addOns, mine) {
			continue
		}
		if i := slices.IndexFunc(out[:releases], mine); i >= 0 {
			out[i].pods[p.Name] = true
			if p.OwnerKind != "" {
				out[i].makes[p.OwnerKind+"/"+p.OwnerName] = true
			}
			continue
		}
		kind, name := p.OwnerKind, p.OwnerName
		if kind == "Node" || kind == "Job" || kind == "" && p.Done {
			continue // a node's own pod, and one that ran once
		}
		if kind == "" {
			kind, name = "Pod", p.Name
		}
		k := kind + "/" + p.Namespace + "/" + name
		i, ok := of[k]
		if !ok {
			i = len(out)
			of[k] = i
			out = append(out, homeAppAt{conn: c, namespace: p.Namespace, kind: kind, name: name, makes: map[string]bool{kind + "/" + name: true}, pods: map[string]bool{}})
		}
		out[i].pods[p.Name] = true
		if out[i].version == "" || p.Created.After(out[i].updated) {
			// The newest pod runs what was asked for last.
			out[i].updated = p.Created
			if pod, ok := cl.Object("pods", p.Namespace, p.Name).(*corev1.Pod); ok && len(pod.Spec.Containers) > 0 {
				im := apps.ParseImage(pod.Spec.Containers[0].Image)
				out[i].version = im.Tag
			}
		}
	}
	return out, nil
}

// homeApp is a line of Your apps.
type homeApp struct {
	Key     string     `json:"key"`
	Kind    string     `json:"kind"`
	Name    string     `json:"name"`
	Chart   string     `json:"chart,omitempty"`
	Cells   []homeCell `json:"cells"`
	Bars    string     `json:"bars"`
	Changes []homeMark `json:"changes"`

	rank int
}

// homeCell is an app on one cluster.
type homeCell struct {
	Cluster     string `json:"cluster"`
	ClusterName string `json:"clusterName"`
	Env         string `json:"env"`
	Namespace   string `json:"namespace"`
	Version     string `json:"version,omitempty"`
	// Tone is ok, warn or err; Why what is the matter in a few words.
	Tone string `json:"tone"`
	Why  string `json:"why,omitempty"`
	// Drift says 221B deployed it, so its objects can be compared with its
	// chart (GET apps/{namespace}/{name}/drift).
	Drift bool `json:"drift,omitempty"`
}

// appLines are the apps' lines: one for each app, on however many clusters
// it runs, the worst first.
func appLines(list []homeAppAt, days map[string]homeClusterDay, deployed map[string]bool, from, now time.Time) []homeApp {
	at := map[string]int{}
	out := []homeApp{}
	changes := map[string][]home.Change{}
	for _, a := range list {
		i, ok := at[a.key()]
		if !ok {
			i = len(out)
			at[a.key()] = i
			out = append(out, homeApp{Key: a.key(), Kind: a.kind, Name: a.name, Chart: a.chart, Cells: []homeCell{}})
		}
		d := days[a.conn.id]
		cell := homeCell{Cluster: a.conn.id, ClusterName: cmp.Or(a.conn.name, a.conn.id), Env: a.conn.env, Namespace: a.namespace, Version: a.version, Drift: deployed[a.conn.id+"/"+a.namespace+"/"+a.name] && a.kind == kindRelease}
		var on []alertEntry
		for _, e := range d.now {
			if a.owns(home.Object{Kind: alertObjectKind(e.Kind), Namespace: e.Namespace, Name: e.Name}) {
				on = append(on, e)
			}
		}
		cell.Tone, cell.Why = appNow(a, on)
		var past []alerthistory.Alert
		for _, x := range d.alerts {
			if a.owns(home.Object{Kind: x.ObjectKind, Namespace: x.Namespace, Name: x.Name}) {
				past = append(past, x)
			}
		}
		out[i].Bars = worstBars(out[i].Bars, d.draw(past, from, now))
		for _, c := range d.changes {
			if slices.ContainsFunc(c.Objects, a.owns) {
				changes[a.key()] = append(changes[a.key()], c)
			}
		}
		out[i].Cells = append(out[i].Cells, cell)
		out[i].rank = max(out[i].rank, map[string]int{"warn": 1, "err": 2}[cell.Tone])
	}
	for i := range out {
		list := changes[out[i].Key]
		slices.SortStableFunc(list, func(a, b home.Change) int { return a.At.Compare(b.At) })
		out[i].Changes = marks(list)
	}
	slices.SortFunc(out, func(a, b homeApp) int {
		return cmp.Or(b.rank-a.rank, strings.Count(b.Bars, "e")-strings.Count(a.Bars, "e"), strings.Count(b.Bars, "w")-strings.Count(a.Bars, "w"), strings.Compare(a.Name, b.Name), strings.Compare(a.Key, b.Key))
	})
	return out
}

func alertObjectKind(kind string) string {
	switch kind {
	case views.AlertNode:
		return "Node"
	case views.AlertPVC:
		return "PersistentVolumeClaim"
	}
	return "Pod"
}

// appNow is how an app is now, by its alerts and its release.
func appNow(a homeAppAt, on []alertEntry) (tone, why string) {
	failing, pending, claims := 0, 0, 0
	for _, e := range on {
		var row views.AlertRow
		_ = json.Unmarshal(e.Row, &row)
		switch {
		case e.Kind == views.AlertPVC:
			claims++
		case views.AlertRank(e.Severity) > 1:
			failing++
		default:
			pending++
		}
	}
	are := func(n int, one, many, does, do string) string {
		if n == 1 {
			return "1 " + one + " " + does
		}
		return strconv.Itoa(n) + " " + many + " " + do
	}
	switch {
	case failing > 0:
		return "err", are(failing, "pod", "pods", "is failing", "are failing")
	case a.tone == "err":
		return "err", a.status
	case pending > 0:
		return "warn", are(pending, "pod", "pods", "is pending", "are pending")
	case claims > 0:
		return "warn", are(claims, "volume claim", "volume claims", "needs a look", "need a look")
	case a.tone != "":
		return a.tone, a.status
	}
	return "ok", ""
}

// worstBars lays one cluster's bars over another's: a half hour is as bad
// as on the worse of the two, and healthy only when both were watched.
func worstBars(a, b string) string {
	if a == "" || b == "" || len(a) != len(b) {
		return cmp.Or(a, b)
	}
	const order = "o-we"
	out := []byte(a)
	for i := range out {
		if strings.IndexByte(order, b[i]) > strings.IndexByte(order, a[i]) {
			out[i] = b[i]
		}
	}
	return string(out)
}

// homeAppsOf reads the apps of the clusters at once. An error names one
// that could not be read.
func (s *Server) homeAppsOf(r *http.Request, conns []homeConn) ([]homeAppAt, error) {
	lists, errs := make([][]homeAppAt, len(conns)), make([]error, len(conns))
	var wg sync.WaitGroup
	for i, c := range conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := within(r.Context(), func(ctx context.Context) ([]homeAppAt, error) { return s.homeAppList(r.WithContext(ctx), c) })
			lists[i] = list
			if err != nil {
				errs[i] = fmt.Errorf("the apps on %s: %w", cmp.Or(c.name, c.id), err)
			}
		}()
	}
	wg.Wait()
	return slices.Concat(lists...), errors.Join(errs...)
}

// deployedHere are the releases that 221B deployed, as cluster/namespace/name.
func (s *Server) deployedHere(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	if s.opts.Apps == nil {
		return out
	}
	list, err := within(ctx, s.opts.Apps.List)
	if err != nil {
		return out
	}
	for _, rec := range list {
		out[rec.Cluster+"/"+rec.Namespace+"/"+rec.Name] = true
	}
	return out
}

// homeOwn is what the page says of the person's apps.
type homeOwn struct {
	Total int `json:"total"`
	// Attention is how many have a row; Well names the others, when they
	// are few and nothing is the matter with them.
	Attention int      `json:"attention"`
	Well      []string `json:"well,omitempty"`
	// Namespaces are the person's.
	Namespaces []string `json:"namespaces"`
}

// ownApps counts the apps that have a row.
func ownApps(list []homeAppAt, rows []home.Problem, on func(cluster string) []alertEntry) *homeOwn {
	out := &homeOwn{Namespaces: []string{}}
	name, has, ill := map[string]string{}, map[string]bool{}, map[string]bool{}
	for _, a := range list {
		k := a.key()
		name[k] = a.name
		if !slices.Contains(out.Namespaces, a.namespace) {
			out.Namespaces = append(out.Namespaces, a.namespace)
		}
		for _, p := range rows {
			if p.Cluster == a.conn.id && slices.ContainsFunc(p.Objects, a.owns) {
				has[k] = true
			}
		}
		if a.tone != "" || slices.ContainsFunc(on(a.conn.id), func(e alertEntry) bool {
			return a.owns(home.Object{Kind: alertObjectKind(e.Kind), Namespace: e.Namespace, Name: e.Name})
		}) {
			ill[k] = true
		}
	}
	slices.Sort(out.Namespaces)
	out.Total, out.Attention = len(name), len(has)
	for k, n := range name {
		if !has[k] && !ill[k] {
			out.Well = append(out.Well, n)
		}
	}
	slices.Sort(out.Well)
	if len(out.Well) > 2 || out.Attention == 0 || len(out.Well)+out.Attention < out.Total {
		out.Well = nil
	}
	return out
}

// homeNews is a line of Since you were last here.
type homeNews struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
	// Case is the case it is about, C-31; Release the release.
	Case    string       `json:"case,omitempty"`
	Release *homeRelease `json:"release,omitempty"`
}

type homeRelease struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// becameOf is what became of the cases the person is involved in and which
// versions of their apps came since a moment, the newest first, at most
// five.
func becameOf(cases []casework.Brief, list []homeAppAt, since time.Time) []homeNews {
	out := []homeNews{}
	for _, c := range cases {
		if !c.Involved || c.Status != issues.StatusClosed || !c.Since.After(since) {
			continue
		}
		text := "was closed"
		switch c.Outcome {
		case issues.OutcomeFix:
			text = "is fixed"
		case issues.OutcomeDuplicate:
			text = "was closed as a duplicate"
		case issues.OutcomeNoAction:
			text = "was closed: no action needed"
		case issues.OutcomeKnownIssue:
			text = "was closed as a known issue"
		case issues.OutcomeException:
			text = "was closed as an exception"
		}
		out = append(out, homeNews{At: c.Since, Case: c.ID, Text: text})
	}
	for _, a := range list {
		if a.kind != kindRelease || a.tone != "" || a.version == "" || !a.updated.After(since) {
			continue
		}
		where := cmp.Or(a.conn.name, a.conn.id)
		if a.conn.env != "" && a.conn.env != string(clusters.EnvOther) {
			where = a.conn.env
		}
		text := a.name + " " + a.version + " reached " + where
		if a.revision < 2 {
			text = a.name + " " + a.version + " was installed on " + where
		}
		out = append(out, homeNews{At: a.updated, Text: text, Release: &homeRelease{Cluster: a.conn.id, Namespace: a.namespace, Name: a.name}})
	}
	slices.SortFunc(out, func(a, b homeNews) int { return cmp.Or(b.At.Compare(a.At), strings.Compare(a.Text, b.Text)) })
	return out[:min(len(out), 5)]
}

// homeCronJobs are the next runs of the CronJobs in the person's
// namespaces that run at most once a day.
func (s *Server) homeCronJobs(r *http.Request, conns []homeConn, list []homeAppAt, now time.Time) []homeDue {
	var out []homeDue
	seen := map[string]bool{}
	for _, a := range list {
		at := a.conn.id + "/" + a.namespace
		if seen[at] {
			continue
		}
		seen[at] = true
		_, cl, _ := s.alertCluster(a.conn.id)
		if cl == nil {
			continue
		}
		if p := s.person(r); !p.Nobody() {
			if may, err := cl.CanI(r.Context(), p, "list", "batch", "cronjobs", a.namespace); err != nil || !may {
				continue
			}
		}
		for _, o := range cl.Objects("cronjobs", a.namespace) {
			if cj, ok := o.(*batchv1.CronJob); ok {
				if d, ok := cronDue(cj, now); ok {
					d.Cluster, d.ClusterName = a.conn.id, cmp.Or(a.conn.name, a.conn.id)
					out = append(out, d)
				}
			}
		}
	}
	return out
}

// cronDue is a CronJob's next run, when it runs at most once a day.
func cronDue(cj *batchv1.CronJob, now time.Time) (homeDue, bool) {
	if cj.Spec.Suspend != nil && *cj.Spec.Suspend {
		return homeDue{}, false
	}
	sp := schedule.Spec{Kind: schedule.Cron, Cron: cj.Spec.Schedule}
	if cj.Spec.TimeZone != nil {
		sp.TimeZone = *cj.Spec.TimeZone
	}
	sc, err := schedule.Parse(sp)
	if err != nil {
		return homeDue{}, false
	}
	next := sc.Next(now)
	if next.IsZero() || !daily(&sp, next) {
		return homeDue{}, false
	}
	o := home.Object{Kind: "CronJob", Namespace: cj.Namespace, Name: cj.Name}
	return homeDue{At: next, Text: cj.Name + " runs", Kind: "object", ID: "cronjob/" + cj.Namespace + "/" + cj.Name, Object: &o, within: comingDay}, true
}
