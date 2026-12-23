package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/views"
	"github.com/ucesys/221b/server/internal/watson"
)

// --- Install monitoring (Phase 14, MX-38) ---
//
// Where a cluster has no Prometheus, a SuperAdmin installs 221B's preset of
// the community "prometheus" chart as a release of its own: the dialog
// (InstallMonitoring) reads what it proposes here, and proposes one Watson
// card, a helm upgrade --install through the Apps machinery, with the Role
// and RoleBinding for the console's account in the release's
// extraManifests (docs/observability.md, "Installing it where there is
// none"). Nothing changes until the card is approved, with the approver's
// rights. Where the console may not change the cluster, nothing is
// proposed: the values and the command are shown to apply by hand. When
// the card is done, the new server is taken as the cluster's source and
// tested, so that nothing more is set.

// monitoringFrom is where the card says it came from.
const monitoringFrom = "Install monitoring"

// podSecurityEnforce is the label a namespace's Pod Security level is set by.
const podSecurityEnforce = "pod-security.kubernetes.io/enforce"

func (s *Server) monitoringRoutes() {
	for _, base := range []string{"/api/v1/", "/api/v1/clusters/{cluster}/"} {
		s.handle("GET "+base+"monitoring/install", "monitoring-install-form", s.getMonitoringInstall)
		s.handle("POST "+base+"monitoring/install", "monitoring-install", s.postMonitoringInstall)
	}
	if s.opts.Watson != nil {
		s.opts.Watson.AddOnFinish(s.monitoringEnded)
	}
}

// monitoringClass is a storage class the volume may take.
type monitoringClass struct {
	Name    string `json:"name"`
	Default bool   `json:"default,omitempty"`
}

// monitoringView is what the dialog shows: whether the card is offered, the
// answers with what is wrong with them, and the values in full.
type monitoringView struct {
	Cluster string `json:"cluster"`
	Name    string `json:"name"`
	// Offered says the card may be proposed here; Refusal says why not.
	// ReadOnly says the refusal is that the console may not change the
	// cluster: the values are there to apply by hand.
	Offered  bool   `json:"offered"`
	Refusal  string `json:"refusal,omitempty"`
	ReadOnly bool   `json:"readOnly,omitempty"`
	// Input are the answers, the proposed ones where none was given;
	// Invalid says what is wrong with them ("" when the card can be made).
	Input   apps.MonitoringInput `json:"input"`
	Invalid string               `json:"invalid,omitempty"`
	// StorageClasses are the cluster's, the default first.
	StorageClasses []monitoringClass `json:"storageClasses"`
	Chart          string            `json:"chart"`
	Version        string            `json:"version"`
	// Subject is the console's account on the cluster, bound in the
	// release; nil when it is not known.
	Subject *apps.MonitoringSubject `json:"subject,omitempty"`
	// Values is the preset with the answers, in full; Command is how to
	// install it by hand, and Line the card's command.
	Values  string `json:"values"`
	Command string `json:"command"`
	Line    string `json:"line,omitempty"`
	// Service, Port and Role are what the release makes for the console.
	Service string `json:"service"`
	Port    int    `json:"port"`
	Role    string `json:"role"`
	// Creates says what the card makes, as the card lists it.
	Creates []string `json:"creates"`
	// PodSecurity says what node exporter needs of the namespace, and
	// what the namespace says now.
	PodSecurity string `json:"podSecurity"`
}

// monitoringAnswer is what the dialog sends.
type monitoringAnswer struct {
	Namespace    string `json:"namespace"`
	Release      string `json:"release"`
	Days         int    `json:"days"`
	Size         string `json:"size"`
	StorageClass string `json:"storageClass"`
}

// monitoringInput reads the answers from the query (the dialog, as it is
// filled in), the proposed ones where none is given.
func monitoringInput(r *http.Request) apps.MonitoringInput {
	q := r.URL.Query()
	in := apps.MonitoringInput{Namespace: apps.MonitoringNamespace, Release: apps.MonitoringRelease, Days: apps.MonitoringDays, Size: apps.MonitoringSize, StorageClass: "\x00"}
	if v := q.Get("namespace"); v != "" {
		in.Namespace = v
	}
	if v := q.Get("release"); v != "" {
		in.Release = v
	}
	if v := q.Get("days"); v != "" {
		in.Days, _ = strconv.Atoi(v)
	}
	if v := q.Get("size"); v != "" {
		in.Size = v
	}
	if q.Has("storageClass") {
		in.StorageClass = q.Get("storageClass")
	}
	return in
}

// monitoringFor works the dialog out for a cluster and the answers. The
// refusals come first, those that hold whatever is answered; then what is
// wrong with the answers.
func (s *Server) monitoringFor(r *http.Request, c clusters.Summary, in apps.MonitoringInput) monitoringView {
	v := monitoringView{Cluster: c.ID, Name: c.Name, Chart: apps.MonitoringChart, Version: apps.MonitoringVersion, Port: apps.MonitoringPort, StorageClasses: []monitoringClass{}}
	if v.Name == "" {
		v.Name = c.ID
	}
	run := s.running(c.ID)
	cl := run.cl
	if cl != nil {
		v.StorageClasses = storageClasses(cl)
	}
	// No class answered: the cluster's default, by its name, as the
	// dialog shows it; none when the cluster has no default.
	if in.StorageClass == "\x00" {
		in.StorageClass = ""
		if len(v.StorageClasses) > 0 && v.StorageClasses[0].Default {
			in.StorageClass = v.StorageClasses[0].Name
		}
	}
	who := s.consoleAccount(r.Context(), c, run.cfg)
	if sub, ok := apps.SubjectOf(who); ok {
		v.Subject = &sub
		in.Subject = sub
	}
	err := in.Check()
	values := ""
	if err == nil {
		values, err = apps.MonitoringValues(in)
	}
	if err != nil {
		v.Invalid = strings.TrimPrefix(err.Error(), apps.ErrMonitoring.Error()+": ")
		// The preset as proposed stands for values that cannot be filled.
		values, _ = apps.MonitoringValues(apps.MonitoringInput{Namespace: apps.MonitoringNamespace, Release: apps.MonitoringRelease, Days: apps.MonitoringDays, Size: apps.MonitoringSize, Subject: in.Subject})
	}
	v.Service, v.Role = apps.MonitoringServer(in.Release), apps.MonitoringRole(in.Release)
	v.Input, v.Values = in, values
	v.Command = fmt.Sprintf("helm upgrade --install %s %s --version %s --namespace %s --create-namespace -f values.yaml", in.Release, apps.MonitoringChart, apps.MonitoringVersion, in.Namespace)
	v.PodSecurity = podSecurityText(cl, in.Namespace)
	v.Creates = monitoringCreates(cl, in, v.Service, who)
	v.Refusal, v.ReadOnly = s.monitoringRefusal(r, c, run, who)
	v.Offered = v.Refusal == ""
	if v.Offered && v.Invalid == "" {
		v.Invalid = s.monitoringConflict(r.Context(), c.ID, cl, in)
	}
	if v.Offered && v.Invalid == "" {
		v.Line, _ = appLine("upgrade", in.Namespace, in.Release, apps.MonitoringSource(), "--install", "--create-namespace")
	}
	return v
}

// monitoringRefusal says why the card is not offered on a cluster, "" when
// it is; readOnly when the console may not change the cluster (the
// connection or the chart's values say so), where the values are shown to
// apply by hand.
func (s *Server) monitoringRefusal(r *http.Request, c clusters.Summary, run conn, who string) (string, bool) {
	name := c.Name
	if name == "" {
		name = c.ID
	}
	if s.opts.Metrics == nil || !s.opts.Metrics.Enabled() {
		return "Metrics are off in the chart (metrics.enabled), so the console would read nothing from it: turn them on first.", false
	}
	// Where a cluster has a Prometheus already, 221B uses it.
	src, from, err := s.opts.Metrics.Effective(r.Context(), c.ID)
	if err != nil {
		return "The cluster's metrics source cannot be read: " + err.Error(), false
	}
	if src.Kind != metrics.KindNone {
		how := "saved in Metrics sources"
		if from == metrics.FromChart {
			how = "named in the chart's values (metrics.source)"
		}
		return name + " already has a metrics source, " + how + ": 221B uses it, and installs no other.", false
	}
	if run.cl != nil {
		if found := platform.DetectMetrics(run.cl); len(found) > 0 {
			return fmt.Sprintf("%s already has a Prometheus (%s, %s/%s): confirm it in Metrics sources rather than install another.", name, platform.StackName(found[0].Stack), found[0].Namespace, found[0].Service), false
		}
	}
	// Where the console may not change the cluster, the values are shown
	// to apply by hand.
	switch {
	case s.opts.Apps == nil:
		return "This console keeps no Helm applications, so it cannot install the preset: apply the values below by hand.", true
	case s.opts.Watson == nil:
		return "Watson is not part of this console, so it cannot install the preset: apply the values below by hand.", true
	}
	if why, readOnly := s.writeRefusal(r, c.ID, run); why != "" {
		return why + " Apply the values below by hand.", readOnly
	}
	if run.cl == nil || run.cfg == nil {
		return "The connection to " + name + " is not running: see its cluster page.", false
	}
	if _, ok := apps.SubjectOf(who); !ok {
		return "The console cannot tell which account its connection to " + name + " signs in as, so it cannot let that account read the new server. Test the connection on the cluster's page, then come back.", false
	}
	return "", false
}

// monitoringConflict says why these answers cannot be installed on the
// cluster as it is: a release or an application already there, or a
// namespace whose Pod Security refuses node exporter.
func (s *Server) monitoringConflict(ctx context.Context, cluster string, cl Cluster, in apps.MonitoringInput) string {
	if cl != nil {
		if _, deployed := views.BuildReleaseDetails(cl, in.Namespace, in.Release, s.opts.Now().UTC()); deployed {
			return "There is a release " + in.Release + " in " + in.Namespace + " already: choose another name, or upgrade it in Apps."
		}
		if ns, ok := cl.Object("namespaces", "", in.Namespace).(*corev1.Namespace); ok && ns != nil {
			if level := ns.Labels[podSecurityEnforce]; level != "" && level != "privileged" {
				return fmt.Sprintf("The namespace %s enforces Pod Security %q, which refuses node exporter's pods: they need \"privileged\". Choose another namespace, or have %s labelled %s=privileged first.", in.Namespace, level, in.Namespace, podSecurityEnforce)
			}
		}
	}
	if _, _, err := s.opts.Apps.Get(ctx, cluster, in.Namespace, in.Release); err == nil {
		return "The console already keeps an application " + in.Namespace + "/" + in.Release + ": choose another name, or deploy it or remove it in Apps."
	} else if !errors.Is(err, apps.ErrNotFound) {
		return "The applications cannot be read: " + err.Error()
	}
	return ""
}

// storageClasses are the cluster's classes, the default first.
func storageClasses(cl Cluster) []monitoringClass {
	out := []monitoringClass{}
	for _, o := range cl.Objects("storageclasses", "") {
		sc, ok := o.(*storagev1.StorageClass)
		if !ok {
			continue
		}
		out = append(out, monitoringClass{Name: sc.Name, Default: sc.Annotations["storageclass.kubernetes.io/is-default-class"] == "true"})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Default != out[j].Default {
			return out[i].Default
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// podSecurityText says what node exporter needs of its namespace, and what
// the namespace says now. The console does not label it (decided in Phase
// 14: the card installs what the values say and nothing else).
func podSecurityText(cl Cluster, namespace string) string {
	const need = "Node exporter runs with the host's network, processes and file system, so its namespace must allow Pod Security's \"privileged\" level."
	if cl == nil {
		return need
	}
	ns, ok := cl.Object("namespaces", "", namespace).(*corev1.Namespace)
	if !ok || ns == nil {
		return need + " " + namespace + " does not exist yet: helm makes it, with no label, so it takes the cluster's default level. Where that default is \"baseline\" or \"restricted\", node exporter's pods are refused: label " + namespace + " " + podSecurityEnforce + "=privileged first, or choose a namespace that allows it."
	}
	switch level := ns.Labels[podSecurityEnforce]; level {
	case "privileged":
		return need + " " + namespace + " enforces \"privileged\"."
	case "":
		return need + " " + namespace + " sets no level, so it takes the cluster's default: where that is \"baseline\" or \"restricted\", node exporter's pods are refused."
	default:
		return need + " " + namespace + " enforces \"" + level + "\", which refuses them."
	}
}

// monitoringCreates says what the card makes, as the drawn card lists it.
func monitoringCreates(cl Cluster, in apps.MonitoringInput, service, who string) []string {
	class := "of the cluster's default class"
	if in.StorageClass != "" {
		class = "of class " + in.StorageClass
	}
	nodes := "on every node"
	if cl != nil {
		switch n := len(cl.Objects("nodes", "")); {
		case n == 1:
			nodes = "on its one node"
		case n > 1:
			nodes = fmt.Sprintf("on all %d nodes", n)
		}
	}
	account := "the console's account"
	if who != "" {
		account += " (" + who + ")"
	}
	return []string{
		fmt.Sprintf("Prometheus server: one Deployment, a volume of %s %s, %s kept", in.Size, class, plural(in.Days, "day", "days")),
		fmt.Sprintf("node exporter: one DaemonSet, %s; it reads each host's /proc, /sys and /, with the host's network and processes", nodes),
		"kube-state-metrics: one Deployment",
		"ClusterRoles that read every namespace, for Prometheus and kube-state-metrics",
		fmt.Sprintf("Role and RoleBinding %s: %s may get services/proxy of %s, and nothing else", apps.MonitoringRole(in.Release), account, metrics.ProxyResourceName(service, apps.MonitoringPort)),
	}
}

// consoleAccount is who the console's connection to a cluster signs in as:
// the API server's own answer (a SelfSubjectReview, which changes
// nothing), else what the connection's last test found; "" when neither
// says.
func (s *Server) consoleAccount(ctx context.Context, c clusters.Summary, cfg *rest.Config) string {
	if cfg != nil {
		if who := selfReview(ctx, cfg); who != "" {
			return who
		}
	}
	if c.LastTest != nil {
		return c.LastTest.Who
	}
	return ""
}

func selfReview(ctx context.Context, cfg *rest.Config) string {
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rev, err := cs.AuthenticationV1().SelfSubjectReviews().Create(ctx, &authnv1.SelfSubjectReview{}, metav1.CreateOptions{})
	if err != nil {
		return ""
	}
	return rev.Status.UserInfo.Username
}

func (s *Server) monitoringCluster(w http.ResponseWriter, r *http.Request) (clusters.Summary, bool) {
	if !s.isSuperAdmin(r) {
		jsonError(w, http.StatusForbidden, "Only a SuperAdmin installs monitoring.")
		return clusters.Summary{}, false
	}
	id := r.PathValue("cluster")
	if id == "" {
		id = clusters.LocalID
	}
	c, ok := s.metricCluster(id)
	if !ok {
		jsonError(w, http.StatusNotFound, fmt.Sprintf("no cluster %q", id))
		return c, false
	}
	return c, true
}

// getMonitoringInstall is the dialog, for the answers in the query.
func (s *Server) getMonitoringInstall(w http.ResponseWriter, r *http.Request) {
	c, ok := s.monitoringCluster(w, r)
	if !ok {
		return
	}
	writeValue(w, r, s.monitoringFor(r, c, monitoringInput(r)))
}

// monitoringProposed is the answer to Propose to Watson: the card, and
// what it makes.
type monitoringProposed struct {
	Card    watsonItem `json:"card"`
	Creates []string   `json:"creates"`
}

// postMonitoringInstall keeps the preset with the answers as an
// application, and proposes its install to Watson: one card, which runs
// nothing until it is approved.
func (s *Server) postMonitoringInstall(w http.ResponseWriter, r *http.Request) {
	c, ok := s.monitoringCluster(w, r)
	if !ok {
		return
	}
	var a monitoringAnswer
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		jsonError(w, http.StatusBadRequest, "send the namespace, the release's name, the days kept, the volume's size and its storage class")
		return
	}
	in := apps.MonitoringInput{Namespace: a.Namespace, Release: a.Release, Days: a.Days, Size: a.Size, StorageClass: a.StorageClass}
	v := s.monitoringFor(r, c, in)
	switch {
	case !v.Offered:
		jsonError(w, http.StatusConflict, v.Refusal)
		return
	case v.Invalid != "":
		jsonError(w, http.StatusBadRequest, v.Invalid)
		return
	}
	in = v.Input
	wc, who, ok := s.appReady(w, r)
	if !ok || !s.mayManageApp(w, r, in.Namespace) {
		return
	}
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	now := s.opts.Now().UTC()
	rec := apps.Record{Cluster: c.ID, Namespace: in.Namespace, Name: in.Release, Source: apps.MonitoringSource(), Values: v.Values, CreateNamespace: true,
		CredMigrated: true, Created: now, CreatedBy: who.User, Updated: now, UpdatedBy: who.User, CreatorNamespaces: s.reachableNamespaces(r, cl)}
	if err := s.opts.Apps.Save(r.Context(), rec, nil); err != nil {
		appSaveFailed(w, err)
		return
	}
	s.recordOn(r, audit.OutcomeOK, ActionAppSave, in.Namespace+"/"+in.Release, "source="+quoteDetail(rec.Source.String())+" preset=monitoring")
	why := fmt.Sprintf("Installs Prometheus, node exporter and kube-state-metrics on %s as a release of its own, and lets the console read it. Alertmanager and the Pushgateway are off.", v.Name)
	items := s.opts.Watson.Submit(r.Context(), wc, who, v.Line, monitoringFrom, why, false)
	if len(items) == 0 {
		jsonError(w, http.StatusInternalServerError, "Watson took no command")
		return
	}
	it := items[0]
	s.followMonitoring(it.ID, monitoringPending{cluster: c.ID, namespace: in.Namespace, release: in.Release, saved: now})
	snap, lines, _ := s.opts.Watson.Snapshot(it.ID, 0)
	b, _ := json.Marshal(monitoringProposed{Card: s.watsonView(snap, who, wc, lines, 0), Creates: v.Creates})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	w.Write(b)
}

// --- When the card is done ---

// monitoringState keeps the install cards that wait or run, by card, on
// the replica that holds them (Watson's cards live in its memory), and
// how the new server is found and tested afterwards.
type monitoringState struct {
	pending sync.Map
	// every is how often the new server is looked for and tested, and
	// wait how long in all; detect and test are the cluster's detection
	// and the source's test, which tests replace.
	every, wait time.Duration
	detect      func(cluster string) []platform.MetricsStore
	test        func(ctx context.Context, src metrics.Source) metrics.TestResult
}

type monitoringPending struct {
	cluster, namespace, release string
	// saved is when the application was kept for the card.
	saved time.Time
}

// followMonitoring keeps an install card until it ends. One that ended
// before it was kept (refused at once) is settled here, and once.
func (s *Server) followMonitoring(id string, p monitoringPending) {
	s.monitoring.pending.Store(id, p)
	if snap, _, ok := s.opts.Watson.Snapshot(id, 0); ok && snap.Ended() {
		s.monitoringEnded(snap)
	}
}

// editMonitoring edits a card: an install's is followed on as the card
// that takes its place, whose application stays kept.
func (s *Server) editMonitoring(id string, edit func() ([]*watson.Item, error)) ([]*watson.Item, error) {
	v, install := s.monitoring.pending.LoadAndDelete(id)
	items, err := edit()
	if install {
		if err == nil && len(items) > 0 {
			id = items[0].ID
		}
		s.followMonitoring(id, v.(monitoringPending))
	}
	return items, err
}

// forgetMonitoring removes the application kept for an install card that
// ended before it ran anything, so the install can be proposed again
// (MX-05). One changed in Apps since is somebody's, and stays.
func (s *Server) forgetMonitoring(p monitoringPending, it watson.Item) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	key := p.namespace + "/" + p.release
	rec, _, err := s.opts.Apps.Get(ctx, p.cluster, p.namespace, p.release)
	if errors.Is(err, apps.ErrNotFound) {
		return
	}
	if err == nil {
		if rec.Source != apps.MonitoringSource() || !rec.Updated.Equal(rec.Created) || rec.Created.Sub(p.saved).Abs() > time.Millisecond {
			return
		}
		err = s.opts.Apps.Delete(ctx, p.cluster, p.namespace, p.release)
	}
	if err != nil {
		s.opts.Logger.Warn("the application of an install that did not run was not removed: remove it in Apps", "cluster", p.cluster, "application", key, "err", err)
		return
	}
	if s.opts.Audit != nil {
		s.opts.Audit.Record(audit.Event{Time: s.opts.Now().UTC(), Action: ActionAppForget, Who: it.Requester.Audit, From: it.Requester.From, Cluster: p.cluster, Target: key, Outcome: audit.OutcomeOK,
			Detail: "the Install monitoring card ended without running: " + it.Status})
	}
}

// monitoringEnded hears of every Watson command that ends: an install card
// that succeeded has its new server taken as the cluster's source, and one
// that never ran leaves no application behind.
func (s *Server) monitoringEnded(it watson.Item) {
	v, ok := s.monitoring.pending.LoadAndDelete(it.ID)
	if !ok {
		return
	}
	p := v.(monitoringPending)
	if it.Started.IsZero() && it.Status != watson.StatusDone && it.Status != watson.StatusFailed {
		s.forgetMonitoring(p, it)
		return
	}
	if it.Status != watson.StatusDone || it.Exit != 0 {
		return
	}
	by := it.Requester
	if it.Approver != nil {
		by = *it.Approver
	}
	go s.adoptMonitoring(p, by)
}

// adoptMonitoring waits for detection to find the release's server, saves
// it as the cluster's source, as confirmed by whoever approved the card
// (which named it), and tests it until the test passes or the wait ends,
// keeping the last outcome. A source someone set meanwhile is left alone.
func (s *Server) adoptMonitoring(p monitoringPending, by watson.Who) {
	m := s.opts.Metrics
	if m == nil || !m.Enabled() {
		return
	}
	every, wait := s.monitoring.every, s.monitoring.wait
	if every <= 0 {
		every = 5 * time.Second
	}
	if wait <= 0 {
		wait = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	detect := s.monitoring.detect
	if detect == nil {
		detect = func(cluster string) []platform.MetricsStore { found, _ := s.detected(cluster); return found }
	}
	test := s.monitoring.test
	if test == nil {
		test = func(ctx context.Context, src metrics.Source) metrics.TestResult {
			run := s.running(src.Cluster)
			env := metrics.TestEnv{}
			if run.cl != nil {
				env.Objects = run.cl
			}
			return m.TestSource(ctx, src, run.cfg, env)
		}
	}
	pause := func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(every):
			return true
		}
	}
	service := apps.MonitoringServer(p.release)
	var found *platform.MetricsStore
	for found == nil {
		for _, f := range detect(p.cluster) {
			if f.Namespace == p.namespace && f.Service == service && f.Port == apps.MonitoringPort {
				f := f
				found = &f
				break
			}
		}
		if found == nil && !pause() {
			s.opts.Logger.Warn("the Prometheus Install monitoring installed was not found; set the cluster's source in Metrics sources", "cluster", p.cluster, "namespace", p.namespace, "service", service)
			return
		}
	}
	cur, from, err := m.Effective(ctx, p.cluster)
	if err != nil || cur.Kind != metrics.KindNone {
		return
	}
	version := 0
	if from == metrics.FromSaved {
		version = cur.Version
	}
	src := metrics.FromStore(p.cluster, *found)
	src.ConfirmedBy, src.ConfirmedAt = whoName(by), s.opts.Now().UTC()
	saved, err := m.Repo().Save(ctx, src, version)
	if err != nil {
		s.opts.Logger.Warn("the Prometheus Install monitoring installed could not be saved as the cluster's source", "cluster", p.cluster, "err", err)
		return
	}
	s.monitoringAudit(by, p.cluster, ActionMetricSourceSave, metricAudit(saved)+", installed by Install monitoring")
	for {
		res := test(ctx, saved)
		if res.OK || ctx.Err() != nil || !pause() {
			// The last outcome is kept with the source, as the source's own test would.
			_ = m.Repo().NoteTest(context.Background(), p.cluster, saved.Version, res.LastTest(s.opts.Now(), whoName(by)))
			outcome := "passed"
			if !res.OK {
				outcome = "failed at " + res.FailedStep
			}
			s.monitoringAudit(by, p.cluster, ActionMetricSourceTest, metricAudit(saved)+": "+outcome+", after Install monitoring")
			return
		}
	}
}

// whoName is how a source names who confirmed it, as repoBy does.
func whoName(w watson.Who) string {
	for _, v := range []string{w.Audit.Email, w.Audit.Name, w.Audit.Subject, w.Name} {
		if v != "" {
			return v
		}
	}
	return "Install monitoring"
}

// monitoringAudit records what was done when an install card ended, in
// the name of whoever approved it.
// The log stamps the time, in UTC, as it does every other record.
func (s *Server) monitoringAudit(by watson.Who, cluster, action, detail string) {
	if s.opts.Audit == nil {
		return
	}
	s.opts.Audit.Record(audit.Event{Action: action, Who: by.Audit, From: by.From, Cluster: cluster, Target: cluster, Detail: detail, Outcome: audit.OutcomeOK})
}

// --- end of Install monitoring.
