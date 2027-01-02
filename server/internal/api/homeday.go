package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/home"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/timeline"
	"github.com/ucesys/221b/server/internal/watson"
)

// homeChanger is what reads a cluster's changes alone (timeline.Service).
type homeChanger interface {
	Changes(ctx context.Context, v timeline.Viewer, cluster string, from, to time.Time) ([]timeline.Event, []string, error)
}

// The changes of the last day, as each person's Timeline has them (HM-20):
// read in windows of six hours, so that a large cluster stays under
// Prometheus' limit on samples. The windows that are over are kept, since
// the past does not change; the one that runs is read again after
// homeDayFor.
const (
	homeWindow  = 6 * time.Hour
	homeDay     = 24 * time.Hour
	homeDayFor  = 2 * time.Minute
	homeSettles = 2 * time.Minute
	// homeDayRead bounds one reading, which goes on after the page stopped
	// waiting for it, for the next to find.
	homeDayRead = time.Minute
	homeDayMax  = 5000
)

// homeViews are the views that a part of Home reads.
var homeViews = []string{live.ViewNodes, live.ViewPods, live.ViewNamespaces, live.ViewAlerts, live.ViewStorage, live.ViewNetworks, live.ViewHelm}

// homeDays keeps the windows read, by person, cluster and window.
type homeDays struct {
	mu sync.Mutex
	m  map[string]*homeWindowRead
}

type homeWindowRead struct {
	done    chan struct{}
	started time.Time
	used    time.Time
	changes []home.Change
	cut     []string
	err     error
}

// homePersonKey tells one person's reading from another's: who they are,
// what the console lets them see, and the version of what Kubernetes does,
// so that a right taken away takes the kept windows with it.
func (s *Server) homePersonKey(r *http.Request, cluster string) string {
	p := s.person(r)
	key := p.User + "\x00" + strings.Join(p.Groups, "\x00") + fmt.Sprint("|", s.isSuperAdmin(r), s.maySeeCards(r))
	if cl := s.clusterOf(cluster); cl != nil && !p.Nobody() {
		key += fmt.Sprint("|", s.opts.Access.For(cluster, cl, p).Version())
	}
	return key
}

// homeDayChanges are the changes of a cluster's last day, the oldest first,
// as the person may see them. An error names what could not be read of
// them; what was read is there too.
func (s *Server) homeDayChanges(r *http.Request, cluster string, now time.Time) ([]home.Change, error) {
	if s.opts.Timeline == nil {
		return nil, nil
	}
	ch, ok := s.opts.Timeline.Builder.(homeChanger)
	if !ok {
		return nil, nil
	}
	// The version of the person's rights counts, so they are asked first:
	// those of everything Home reads, since each new answer is a version.
	if cl, p := s.clusterOf(cluster), s.person(r); cl != nil && !p.Nobody() {
		if _, err := s.prepare(r.Context(), s.opts.Access.For(cluster, cl, p), cl, homeViews); err != nil {
			return nil, err
		}
	}
	if _, _, _, err := s.timelineViewer(r, cluster); err != nil {
		return nil, err
	}
	person := s.homePersonKey(r, cluster)
	from := now.Add(-homeDay)
	var reads []*homeWindowRead
	for start := from.Truncate(homeWindow); start.Before(now); start = start.Add(homeWindow) {
		reads = append(reads, s.homeWindow(r, ch, person, cluster, start, now))
	}
	var out []home.Change
	var errs []string
	for _, x := range reads {
		select {
		case <-x.done:
		case <-r.Context().Done():
			return out, errSlow
		}
		if x.err != nil && !slices.Contains(errs, x.err.Error()) {
			errs = append(errs, x.err.Error())
		}
		for _, c := range x.cut {
			if !slices.Contains(errs, c) {
				errs = append(errs, c)
			}
		}
		for _, c := range x.changes {
			if !c.At.Before(from) && !c.At.After(now) {
				out = append(out, c)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b home.Change) int { return a.At.Compare(b.At) })
	if len(errs) > 0 {
		return out, errors.New(strings.Join(errs, "; "))
	}
	return out, nil
}

// homeWindow is one window's reading: the one kept, or a new one, which
// goes on by itself.
func (s *Server) homeWindow(r *http.Request, ch homeChanger, person, cluster string, start, now time.Time) *homeWindowRead {
	end := start.Add(homeWindow)
	key := person + "|" + cluster + "|" + strconv.FormatInt(start.Unix(), 10)
	d := &s.days
	d.mu.Lock()
	defer d.mu.Unlock()
	if x := d.m[key]; x != nil {
		failed := false
		select {
		case <-x.done:
			failed = x.err != nil || len(x.cut) > 0
		default:
		}
		over := x.started.After(end.Add(homeSettles))
		if age := now.Sub(x.started); age >= 0 && (over && !failed || age < homeDayFor) {
			x.used = now
			return x
		}
	}
	if d.m == nil {
		d.m = map[string]*homeWindowRead{}
	}
	for k, x := range d.m {
		if now.Sub(x.used) > 2*homeWindow || len(d.m) > homeDayMax {
			delete(d.m, k)
		}
	}
	x := &homeWindowRead{done: make(chan struct{}), started: now, used: now}
	d.m[key] = x
	to := end
	if to.After(now) {
		to = now
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), homeDayRead)
	r = r.WithContext(ctx)
	go func() {
		defer cancel()
		defer close(x.done)
		v, why, failed, _, err := s.timelineViewerOf(r, cluster)
		if err != nil {
			x.err = err
			return
		}
		if failed {
			// It is read again soon, and said: no such changes is not what
			// was found.
			x.cut = append(x.cut, "the cluster's store: "+why)
		}
		events, cut, err := ch.Changes(ctx, v, cluster, start, to)
		if err != nil {
			x.err = err
			return
		}
		for _, c := range cut {
			// A cluster with no metrics source has no such changes: that is
			// how it is set up, and not something that failed.
			if c != timeline.CutNoStore {
				x.cut = append(x.cut, c)
			}
		}
		cl := s.clusterOf(cluster)
		for _, e := range events {
			x.changes = append(x.changes, homeChange(cl, cluster, e))
		}
	}()
	return x
}

// homeChange is a line of the Timeline as Home writes it, in a few words
// (docs/home.md, An opened row), with the whole of it in Full.
func homeChange(cl Cluster, cluster string, e timeline.Event) home.Change {
	c := home.Change{At: e.At, Cluster: cluster, Text: shortChange(e.Text), Full: e.Text, Link: e.Link}
	add := func(kind, ns, name string) {
		if o := (home.Object{Kind: kind, Namespace: ns, Name: name}); kind != "" && name != "" && !slices.Contains(c.Objects, o) {
			c.Objects = append(c.Objects, o)
		}
	}
	o := e.Object
	if o.Kind == "HelmRelease" {
		if words, objects := releaseChange(cl, e); words != "" {
			c.Text, c.Objects = words, objects
		}
	}
	add(o.Kind, o.Namespace, o.Name)
	if o.WorkloadName != "" {
		add(o.WorkloadKind, o.Namespace, o.WorkloadName)
	}
	return c
}

// releaseVersion is what runs, as people say it: the app's version, or the
// chart's where it names none.
func releaseVersion(r *kube.HelmRelease) string {
	return cmp.Or(strings.TrimPrefix(r.App, "v"), r.Version)
}

// releaseChange is a Helm revision in a few words, "reports upgraded from
// 4.2.1 to 4.3.0", and the workloads its manifest makes.
func releaseChange(cl Cluster, e timeline.Event) (string, []home.Object) {
	_, rev, ok := strings.Cut(e.Ref, "#")
	n, err := strconv.Atoi(rev)
	if cl == nil || !ok || err != nil {
		return "", nil
	}
	var this, before *kube.HelmRelease
	for _, o := range cl.Objects("secrets", e.Object.Namespace) {
		sec, ok := o.(*kube.SecretSummary)
		if !ok || sec.Type != kube.HelmSecretType || sec.Release == nil || sec.Release.Name != e.Object.Name {
			continue
		}
		switch r := sec.Release; {
		case r.Revision == n:
			this = r
		case r.Revision < n && (before == nil || r.Revision > before.Revision):
			before = r
		}
	}
	if this == nil {
		return "", nil
	}
	var objects []home.Object
	for _, x := range this.Resources {
		if releaseKinds[x.Kind] {
			objects = append(objects, home.Object{Kind: x.Kind, Namespace: cmp.Or(x.Namespace, this.Namespace), Name: x.Name})
		}
	}
	to := releaseVersion(this)
	failed := strings.EqualFold(this.Status, "failed")
	switch {
	case failed:
		return fmt.Sprintf("%s failed to deploy %s", this.Name, to), objects
	case before == nil && n > 1:
		return fmt.Sprintf("%s %s deployed", this.Name, to), objects
	case before == nil:
		return fmt.Sprintf("%s %s installed", this.Name, to), objects
	case strings.HasPrefix(strings.ToLower(this.Desc), "rollback"):
		return fmt.Sprintf("%s rolled back to %s", this.Name, to), objects
	case releaseVersion(before) != to:
		return fmt.Sprintf("%s upgraded from %s to %s", this.Name, releaseVersion(before), to), objects
	}
	return fmt.Sprintf("%s deployed again, still %s", this.Name, to), objects
}

var releaseKinds = map[string]bool{"Deployment": true, "StatefulSet": true, "DaemonSet": true, "CronJob": true, "Job": true}

// shortChange makes what Watson ran short: "engine restarted through
// Watson". What has no short form stays as it is.
func shortChange(text string) string {
	line, ok := strings.CutPrefix(text, "Watson: ")
	if !ok {
		return text
	}
	cmd, err := watson.Parse(line)
	if err != nil || cmd.Tool != "kubectl" && cmd.Tool != "helm" {
		return text
	}
	verb := strings.Join(cmd.Verb, " ")
	pos := cmd.Positionals
	name := ""
	if cmd.Tool == "kubectl" && (verb == "cordon" || verb == "uncordon" || verb == "drain") {
		if len(pos) == 1 {
			name = pos[0]
		}
	} else if cmd.Tool == "helm" {
		if len(pos) > 0 {
			name = pos[0]
		}
	} else if len(pos) == 1 {
		if _, n, ok := strings.Cut(pos[0], "/"); ok {
			name = n
		}
	} else if len(pos) == 2 && !strings.Contains(pos[0], "/") {
		name = pos[1]
	}
	if name == "" || strings.ContainsAny(name, ",=") {
		return text
	}
	did := ""
	switch cmd.Tool + " " + verb {
	case "kubectl cordon":
		did = "cordoned"
	case "kubectl uncordon":
		did = "uncordoned"
	case "kubectl drain":
		did = "drained"
	case "kubectl delete":
		did = "deleted"
	case "kubectl rollout restart":
		did = "restarted"
	case "kubectl rollout undo":
		did = "rolled back"
	case "kubectl rollout pause":
		did = "paused"
	case "kubectl rollout resume":
		did = "resumed"
	case "kubectl scale":
		n := cmd.Flag("replicas")
		if n == "" {
			return text
		}
		did = "scaled to " + n
	case "helm rollback":
		did = "rolled back"
	case "helm uninstall":
		did = "uninstalled"
	default:
		return text
	}
	return name + " " + did + " through Watson"
}
