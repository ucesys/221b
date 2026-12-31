package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	corev1 "k8s.io/api/core/v1"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/credentials"
	"github.com/ucesys/221b/server/internal/fleets"
	"github.com/ucesys/221b/server/internal/imagecheck"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/views"
	"github.com/ucesys/221b/server/internal/watson"
)

// Helm applications (Phase 10, HA-01 to HA-20): the records the console
// keeps about releases it installed from git, and the reads the Helm1
// page makes about any release: its revisions, their manifests' diffs,
// the images they run, and whether the cluster still matches what Helm
// applied. Every read is made as the person asking; every change is a
// Watson command that runs as them (HA-06).

const (
	ActionAppSave   = "app.save"
	ActionAppForget = "app.forget"
	// ActionAppCommand is a command of an application saved or deleted
	// (asked October 30, 2026); a run is the Watson card's record.
	ActionAppCommand = "app.command"
	// driftFor is how long a drift check is kept before the page asks again.
	driftFor = 2 * time.Minute
)

func (s *Server) appsRoutes() {
	for _, base := range []string{"/api/v1/", "/api/v1/clusters/{cluster}/"} {
		s.handle("GET "+base+"apps", "apps", s.getApps)
		s.handle("POST "+base+"apps", "app-create", s.postApp)
		s.handle("POST "+base+"apps/refs", "app-repo-refs", s.postAppRefs)
		s.handle("POST "+base+"apps/inspect", "app-repo-inspect", s.postAppInspect)
		s.handle("GET "+base+"apps/{namespace}/{name}", "app", s.getApp)
		s.handle("PUT "+base+"apps/{namespace}/{name}", "app-update", s.putApp)
		s.handle("DELETE "+base+"apps/{namespace}/{name}", "app-delete", s.deleteApp)
		s.handle("POST "+base+"apps/{namespace}/{name}/upgrade", "app-upgrade", s.postAppUpgrade)
		s.handle("GET "+base+"apps/{namespace}/{name}/drift", "app-drift", s.getAppDrift)
		s.handle("GET "+base+"apps/{namespace}/{name}/refs", "app-refs", s.getAppRefs)
		s.handle("GET "+base+"apps/{namespace}/{name}/inspect", "app-inspect", s.getAppInspect)
		s.handle("GET "+base+"apps/{namespace}/{name}/revisions", "app-revisions", s.getAppRevisions)
		s.handle("GET "+base+"apps/{namespace}/{name}/diff", "app-diff", s.getAppDiff)
		s.handle("GET "+base+"apps/{namespace}/{name}/images", "app-images", s.getAppImages)
		s.handle("PUT "+base+"apps/{namespace}/{name}/commands/{command}", "app-command-save", s.putAppCommand)
		s.handle("DELETE "+base+"apps/{namespace}/{name}/commands/{command}", "app-command-delete", s.deleteAppCommand)
		s.handle("POST "+base+"apps/{namespace}/{name}/commands/{command}/run", "app-command-run", s.postAppCommandRun)
	}
}

// appView is a record as the page sees it, with its last drift check.
type appView struct {
	apps.Record
	// CredentialRemoved says this change moved the application to a
	// repository its credential does not cover, and it was let go.
	CredentialRemoved bool        `json:"credentialRemoved,omitempty"`
	Drift             *apps.Drift `json:"drift,omitempty"`
	// DriftState sums the drift up: in sync, drifted, unknown, or "" when
	// it was not checked yet.
	DriftState string `json:"driftState,omitempty"`
	// ValuesMasked names the keys of the values file whose credentials
	// are masked in Values; a masked value sent back keeps what it hid.
	ValuesMasked []string `json:"valuesMasked,omitempty"`
	// MaskedAt are the places of those values (kube.MaskedPlaces), by which
	// people may ask to see one (owner-53); only for people.
	MaskedAt []string `json:"maskedAt,omitempty"`
	// ParamsMaskedAt are the same of the parameters, and CommandsMaskedAt
	// of each saved command's, by its name (apps.MaskParamsAt).
	ParamsMaskedAt   []string            `json:"paramsMaskedAt,omitempty"`
	CommandsMaskedAt map[string][]string `json:"commandsMaskedAt,omitempty"`
	// Self says this is the release that runs this console.
	Self bool `json:"self,omitempty"`
}

type driftEntry struct {
	d    apps.Drift
	when time.Time
}

func (s *Server) driftKey(cluster, ns, name string, p kube.Person) string {
	return cluster + "\x00" + ns + "/" + name + "\x00" + p.Key()
}

// cachedDrift is the check kept under the key, unless it is older than
// driftFor or made before since: a check from before the record's last
// deploy says nothing about what runs now (Phase 10.1, M-01).
func (s *Server) cachedDrift(key string, since time.Time) *apps.Drift {
	return s.driftWithin(key, since, driftFor)
}

// driftWithin is the check kept under the key, unless it is older than keep.
func (s *Server) driftWithin(key string, since time.Time, keep time.Duration) *apps.Drift {
	if v, ok := s.drifts.Load(key); ok {
		e := v.(driftEntry)
		if s.opts.Now().Sub(e.when) < keep && (since.IsZero() || e.when.After(since)) {
			d := e.d
			return &d
		}
	}
	return nil
}

// appReady finds the cluster and the person, and refuses while the
// console keeps no applications.
func (s *Server) appReady(w http.ResponseWriter, r *http.Request) (watson.Cluster, watson.Who, bool) {
	if s.opts.Apps == nil {
		jsonError(w, http.StatusNotFound, "this console keeps no Helm applications")
		return watson.Cluster{}, watson.Who{}, false
	}
	return s.watsonReady(w, r)
}

// mayManageApps says whether the person holds a role that changes
// applications: Admin or SuperAdmin (HA-02); Kubernetes decides the rest.
func (s *Server) mayManageApps(w http.ResponseWriter, r *http.Request) bool {
	if s.opts.Auth == nil {
		return true
	}
	sess, ok := auth.SessionFrom(r.Context())
	if ok && (sess.Admin || slices.Contains(sess.Roles, roles.Admin) || slices.Contains(sess.Roles, roles.SuperAdmin)) {
		return true
	}
	jsonError(w, http.StatusForbidden, "only Admins and SuperAdmins install, upgrade or remove applications")
	return false
}

// appAccess asks Kubernetes whether the person may run an application in
// the namespace, as they: a release's records are Secrets there, which
// Helm lists and creates. The console keeps an application's record with
// its own account, which Kubernetes does not check for the person, so the
// question is asked here.
func appAccess(ctx context.Context, cl Cluster, p kube.Person, ns string) (bool, error) {
	for _, verb := range []string{"list", "create"} {
		if may, err := cl.CanI(ctx, p, verb, "", "secrets", ns); err != nil || !may {
			return false, err
		}
	}
	return true, nil
}

// mayManageApp says whether the person may manage an application in the
// namespace: the role, and Kubernetes' answer for that namespace. It comes
// before the record is read, so its answer says nothing about the record.
func (s *Server) mayManageApp(w http.ResponseWriter, r *http.Request, ns string) bool {
	if !s.mayManageApps(w, r) {
		return false
	}
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), prepareTimeout)
	defer cancel()
	may, err := appAccess(ctx, cl, s.person(r), ns)
	if err != nil {
		jsonError(w, http.StatusBadGateway, "asking Kubernetes what you may do failed: "+err.Error())
		return false
	}
	if !may {
		jsonError(w, http.StatusForbidden, "Kubernetes does not let you manage applications in "+ns)
		return false
	}
	return true
}

// watsonAppAccess is appAccess for Watson's --app, which has a person and
// a cluster's id rather than a request.
func (s *Server) watsonAppAccess(ctx context.Context, c watson.Cluster, who watson.Who, ns string) (bool, error) {
	var cl Cluster
	if s.opts.Clusters == nil {
		cl = s.opts.Cluster
	} else if _, client, ok := s.opts.Clusters.Lookup(c.ID); ok {
		cl, _ = client.(Cluster)
	}
	if cl == nil {
		return false, errors.New("the connection is not running")
	}
	return appAccess(ctx, cl, who.Person, ns)
}

func appNames(w http.ResponseWriter, ns, name string) bool {
	if len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 || len(name) > 53 {
		jsonError(w, http.StatusBadRequest, "name a release and its namespace")
		return false
	}
	return true
}

// reachableNamespaces are the namespaces the person may see, sorted, or nil
// with sign-in off, when nothing is limited.
func (s *Server) reachableNamespaces(r *http.Request, cl Cluster) []string {
	a := s.access(r, cl)
	if a == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), prepareTimeout)
	defer cancel()
	if _, err := s.prepare(ctx, a, cl, []string{live.ViewNamespaces}); err != nil {
		return []string{}
	}
	out := []string{}
	for _, o := range cl.Objects("namespaces", "") {
		if ns, ok := o.(*corev1.Namespace); ok && a.AllowNamespace(ns.Name) {
			out = append(out, ns.Name)
		}
	}
	sort.Strings(out)
	return out
}

// sameAccess says whether the person reaches the namespaces the record's
// creator reached. A record from before this was kept says no.
func sameAccess(rec apps.Record, mine []string) bool {
	return len(rec.CreatorNamespaces) > 0 && slices.Equal(rec.CreatorNamespaces, mine)
}

// sharedView is what someone sees of an application they reach only
// through having the creator's access: what it is, not what it is set to,
// since a release's values sit in Secrets of a namespace they do not reach.
func sharedView(rec apps.Record) apps.Record {
	rec.Values, rec.Params, rec.Commands = "", nil, nil
	return rec
}

// getApps lists the applications a person may see: those in a namespace
// they reach, and those an admin with the same namespace access created.
func (s *Server) getApps(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.appReady(w, r)
	if !ok {
		return
	}
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	recs, err := s.opts.Apps.List(r.Context())
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	out := []appView{}
	var mine []string
	asked := false
	for _, rec := range recs {
		if rec.Cluster != c.ID {
			continue
		}
		if may, err := cl.CanI(r.Context(), who.Person, "list", "", "secrets", rec.Namespace); err != nil || !may {
			if !asked {
				mine, asked = s.reachableNamespaces(r, cl), true
			}
			if sameAccess(rec, mine) {
				out = append(out, appView{Record: sharedView(rec)})
			}
			continue
		}
		v := s.viewOf(r.Context(), rec)
		if d := s.cachedDrift(s.driftKey(c.ID, rec.Namespace, rec.Name, who.Person), rec.Updated); d != nil {
			v.Drift, v.DriftState = d, d.State()
		}
		out = append(out, v)
	}
	b, _ := json.Marshal(out)
	writeJSON(w, r, b)
}

func (s *Server) getApp(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.appReady(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	_, cl, ok := s.lookup(w, r)
	if !ok || !appNames(w, ns, name) {
		return
	}
	// Someone with the creator's access sees what the list showed them; the
	// answer for anyone else is the same whether a record is kept or not.
	full, err := cl.CanI(r.Context(), who.Person, "list", "", "secrets", ns)
	rec, _, getErr := s.opts.Apps.Get(r.Context(), c.ID, ns, name)
	if err != nil || !full {
		if getErr != nil || !sameAccess(rec, s.reachableNamespaces(r, cl)) {
			s.mayList(w, r, cl, "secrets", ns)
			return
		}
		b, _ := json.Marshal(appView{Record: sharedView(rec)})
		writeJSON(w, r, b)
		return
	}
	if errors.Is(getErr, apps.ErrNotFound) {
		jsonError(w, http.StatusNotFound, "the console keeps no source for this release")
		return
	}
	if getErr != nil {
		jsonError(w, http.StatusBadGateway, getErr.Error())
		return
	}
	v := s.viewOf(r.Context(), rec)
	if d := s.cachedDrift(s.driftKey(c.ID, ns, name, who.Person), rec.Updated); d != nil {
		v.Drift, v.DriftState = d, d.State()
	}
	b, _ := json.Marshal(v)
	writeJSON(w, r, b)
}

// appInput is what the page sends to create or change an application.
type appInput struct {
	Namespace string       `json:"namespace"`
	Name      string       `json:"name"`
	Source    *apps.Source `json:"source,omitempty"`
	// Credential is the credential of Administration › Credentials a private
	// git repository is fetched with, by id: "" is none, nil keeps it
	// (CR-11).
	Credential      *string  `json:"credential,omitempty"`
	Values          *string  `json:"values,omitempty"`
	Params          []string `json:"params,omitempty"`
	CreateNamespace *bool    `json:"createNamespace,omitempty"`
	// ValuesFile is a second values file in the chart's directory, "" for
	// none (R2-08); IgnoreDefaults leaves the chart's values.yaml out
	// (R2-09); Fleet is the fleet to deploy to, by id, "" for none (R2-11).
	ValuesFile     *string `json:"valuesFile,omitempty"`
	IgnoreDefaults *bool   `json:"ignoreDefaults,omitempty"`
	Fleet          *string `json:"fleet,omitempty"`
	// Upgrade asks for the change to be deployed as well as saved.
	Upgrade bool `json:"upgrade,omitempty"`
	// Install adds --install to an upgrade.
	Install bool `json:"install,omitempty"`
	// Ref and RefKind, on an upgrade, move the application to another
	// branch or tag first (HA-10).
	Ref     string `json:"ref,omitempty"`
	RefKind string `json:"refKind,omitempty"`
}

func (s *Server) readApp(w http.ResponseWriter, r *http.Request) (appInput, bool) {
	var in appInput
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send the application as application/json")
		return in, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "the application is not valid: "+err.Error())
		return in, false
	}
	if in.Source != nil {
		// --- Administration › Settings › Repositories (0.12.1, RP-03): a git source names
		// a repository of the list, whose address and credential it
		// takes; an address typed that the list has is recorded as it.
		src, err := s.listedGit(r.Context(), &in)
		if err == nil {
			src, err = apps.Normalize(src)
		}
		if err == nil && src.Kind == "" && src.Repository == "" {
			src, err = s.matchListedGit(r.Context(), src, &in)
		}
		// --- Helm repositories (Phase 12, wave 5): a repository's chart
		// takes its address from the repositories the console knows, and
		// their credentials, never a token of its own (HR-01).
		if err == nil && src.FromRepository() {
			if src, err = s.opts.Repos.Resolve(r.Context(), src); err == nil && in.Credential != nil && *in.Credential != "" {
				err = errors.New("a repository's chart is fetched with the repository's credential, chosen in Administration › Settings › Repositories: choose none here")
			}
		}
		if err == nil {
			err = apps.CheckSourceHost(r.Context(), src.Repo)
		}
		if err == nil && !src.FromRepository() && in.Credential != nil {
			err = s.checkAppCredential(r.Context(), *in.Credential, src.Repo)
		}
		if err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return in, false
		}
		in.Source = &src
	}
	for i, p := range in.Params {
		p = strings.TrimSpace(p)
		if k, _, ok := strings.Cut(p, "="); !ok || strings.TrimSpace(k) == "" {
			jsonError(w, http.StatusBadRequest, fmt.Sprintf("parameter %d is not key=value", i+1))
			return in, false
		}
		in.Params[i] = p
	}
	if in.Values != nil {
		// With a masked parameter, whether they fit is seen once its value
		// is back (changeSettings).
		with := in.Params
		if slices.ContainsFunc(with, func(p string) bool { return strings.Contains(p, kube.MaskedValue) }) {
			with = nil
		}
		if _, err := apps.Values(*in.Values, with); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return in, false
		}
	}
	if in.ValuesFile != nil {
		f := strings.TrimSpace(*in.ValuesFile)
		if !validValuesFile(f) {
			jsonError(w, http.StatusBadRequest, "the values file is a YAML file in the chart's directory, such as values-prod.yaml")
			return in, false
		}
		in.ValuesFile = &f
	}
	return in, true
}

// listedGit fills in a git source that names a repository of Administration › Settings ›
// Repositories: its address, and its credential as the one chosen.
func (s *Server) listedGit(ctx context.Context, in *appInput) (apps.Source, error) {
	src := *in.Source
	if src.Kind != "" && src.Kind != apps.KindGit || strings.TrimSpace(src.Repository) == "" {
		return src, nil
	}
	src.Repository = strings.TrimSpace(src.Repository)
	src, repo, err := s.opts.Repos.ResolveGit(ctx, src)
	if err != nil {
		return src, errors.New(strings.TrimPrefix(err.Error(), apps.ErrInvalidRepo.Error()+": "))
	}
	if in.Credential != nil && *in.Credential != repo.Credential {
		return src, fmt.Errorf("%s is fetched with its own credential, chosen in Administration › Settings › Repositories: send none here", repo.Name)
	}
	cred := repo.Credential
	in.Credential = &cred
	return src, nil
}

// matchListedGit records the repository of Administration › Settings › Repositories at
// the address typed (RP-04): the one there, or the one with the
// credential chosen; an address the list does not have is kept as typed.
func (s *Server) matchListedGit(ctx context.Context, src apps.Source, in *appInput) (apps.Source, error) {
	list, err := s.opts.Repos.MatchGit(ctx, src.Repo)
	if err != nil {
		return src, err
	}
	if in.Credential != nil {
		list = slices.DeleteFunc(list, func(x apps.Repository) bool { return x.Credential != *in.Credential })
	}
	if len(list) != 1 {
		return src, nil
	}
	src.Repository = list[0].Name
	cred := list[0].Credential
	in.Credential = &cred
	return src, nil
}

// validValuesFile says whether a values file names a YAML file in the
// chart's directory; empty names none.
func validValuesFile(f string) bool {
	return f == "" || !(strings.HasPrefix(f, "/") || strings.Contains(f, "..") || !(strings.HasSuffix(f, ".yaml") || strings.HasSuffix(f, ".yml")))
}

// applyAppInput copies what a request sets onto the record; the fleet
// is looked up in the cluster's fleets for its deploy label (R2-11).
func (s *Server) applyAppInput(rec *apps.Record, in appInput, cluster string) error {
	if in.Values != nil || in.Params != nil {
		// The page shows credentials masked: one sent back as it was
		// shown keeps the value saved (asked November 17, 2026), where it
		// is masked again (check-27).
		if err := changeSettings(rec, in.Values, in.Params); err != nil {
			return err
		}
	}
	if in.CreateNamespace != nil {
		rec.CreateNamespace = *in.CreateNamespace
	}
	if in.ValuesFile != nil {
		rec.ValuesFile = *in.ValuesFile
	}
	if in.IgnoreDefaults != nil {
		rec.IgnoreDefaults = *in.IgnoreDefaults
	}
	if in.Fleet != nil {
		rec.Fleet, rec.FleetLabel = "", ""
		if id := strings.TrimSpace(*in.Fleet); id != "" {
			var list []fleets.Fleet
			if s.opts.Settings != nil {
				list = s.opts.Settings.Current().Fleets[cluster]
			}
			i := slices.IndexFunc(list, func(f fleets.Fleet) bool { return f.ID == id })
			if i < 0 {
				return fmt.Errorf("the cluster has no fleet %q", id)
			}
			if list[i].Deploy == "" {
				return fmt.Errorf("the fleet %s has no deploy label: give it one in its editor", list[i].Name)
			}
			rec.Fleet, rec.FleetLabel = id, list[i].Deploy
		}
	} else if rec.Fleet != "" && s.opts.Settings != nil {
		// The label follows the fleet's editor.
		for _, f := range s.opts.Settings.Current().Fleets[cluster] {
			if f.ID == rec.Fleet && f.Deploy != "" {
				rec.FleetLabel = f.Deploy
			}
		}
	}
	return nil
}

// appLine is the Watson command for an application's change: the source
// is spelled out so the card and the audit log say where the chart comes
// from, and --app takes the saved values (HA-06). The source is checked
// again here, since a record may predate the checks and its fields become
// words of the line.
func appLine(verb, ns, name string, src apps.Source, extra ...string) (string, error) {
	if _, err := apps.Normalize(src); err != nil {
		return "", fmt.Errorf("the application's source cannot be deployed: %w", err)
	}
	// --- Helm repositories (Phase 12, wave 5): repo/chart or
	// oci://.../chart, at its version (HR-07).
	if src.FromRepository() {
		parts := []string{"helm", verb, name, src.ChartRef()}
		if src.Ref != "" {
			parts = append(parts, "--version", src.Ref)
		}
		parts = append(parts, "-n", ns, "--app")
		return strings.Join(append(parts, extra...), " "), nil
	}
	// A git repository of Administration › Settings › Repositories by its name (RP-04).
	git := src.Repo
	if src.Repository != "" {
		git = src.Repository
	}
	parts := []string{"helm", verb, name, "--git", git}
	if src.Path != "" {
		parts = append(parts, "--path", "'"+src.Path+"'")
	}
	parts = append(parts, "--ref", src.Ref)
	if src.RefKind == apps.RefTag {
		parts = append(parts, "--tag")
	}
	parts = append(parts, "-n", ns, "--app")
	return strings.Join(append(parts, extra...), " "), nil
}

// submitAppLine builds an application's command and hands it to Watson.
func (s *Server) submitAppLine(w http.ResponseWriter, r *http.Request, c watson.Cluster, who watson.Who, verb, ns, name string, src apps.Source, extra ...string) {
	line, err := appLine(verb, ns, name, src, extra...)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.submitApp(w, r, c, who, line)
}

// submitApp hands the line to Watson as a card the person approves there
// (asked at the October 27, 2026 review: a deploy is read before it
// runs), and answers with the card as the Watson pane shows it.
func (s *Server) submitApp(w http.ResponseWriter, r *http.Request, c watson.Cluster, who watson.Who, line string) {
	items := s.opts.Watson.Submit(r.Context(), c, who, line, "Helm1", "", false)
	if len(items) == 0 {
		jsonError(w, http.StatusInternalServerError, "Watson took no command")
		return
	}
	it := items[0]
	snap, lines, _ := s.opts.Watson.Snapshot(it.ID, 0)
	b, _ := json.Marshal(s.watsonView(snap, who, c, lines, 0))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	w.Write(b)
}

// postApp creates an application: its record, then its install (HA-05).
func (s *Server) postApp(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.appReady(w, r)
	if !ok || !s.mayManageApps(w, r) {
		return
	}
	in, ok := s.readApp(w, r)
	if !ok {
		return
	}
	if !appNames(w, in.Namespace, in.Name) || !s.mayManageApp(w, r, in.Namespace) {
		return
	}
	if in.Source == nil {
		jsonError(w, http.StatusBadRequest, "name the chart: a git repository with its path and branch or tag, or a chart repository's chart and version")
		return
	}
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	if _, _, err := s.opts.Apps.Get(r.Context(), c.ID, in.Namespace, in.Name); err == nil {
		// A record whose install failed is replaced; one with a release
		// is upgraded instead.
		if _, deployed := views.BuildReleaseDetails(cl, in.Namespace, in.Name, s.opts.Now().UTC()); deployed {
			jsonError(w, http.StatusConflict, "release "+in.Namespace+"/"+in.Name+" exists: upgrade it from its panel, or uninstall it first")
			return
		}
	}
	now := s.opts.Now().UTC()
	rec := apps.Record{Cluster: c.ID, Namespace: in.Namespace, Name: in.Name, Source: *in.Source, Created: now, CreatedBy: who.User, Updated: now, UpdatedBy: who.User}
	if _, cl, ok := s.lookup(w, r); ok {
		rec.CreatorNamespaces = s.reachableNamespaces(r, cl)
	} else {
		return
	}
	if err := s.applyAppInput(&rec, in, c.ID); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	// The record names its credential from the start (CR-11).
	rec.CredMigrated = true
	if in.Credential != nil && !rec.Source.FromRepository() {
		rec.Credential = *in.Credential
	}
	if err := s.opts.Apps.Save(r.Context(), rec, nil); err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.recordOn(r, audit.OutcomeOK, ActionAppSave, in.Namespace+"/"+in.Name, "source="+quoteDetail(rec.Source.String())+" credential="+s.credentialLabel(r.Context(), rec.Credential)+" params="+strconv.Itoa(len(rec.Params)))
	var extra []string
	if rec.CreateNamespace {
		extra = append(extra, "--create-namespace")
	}
	s.submitAppLine(w, r, c, who, "install", in.Namespace, in.Name, *in.Source, extra...)
}

// putApp changes what the console keeps: the source (which adopts a
// release the console did not install, HA-11), the values, the
// parameters or the credential; with upgrade, it deploys the change too.
func (s *Server) putApp(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.appReady(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if !appNames(w, ns, name) || !s.mayManageApp(w, r, ns) {
		return
	}
	in, ok := s.readApp(w, r)
	if !ok {
		return
	}
	now := s.opts.Now().UTC()
	rec, saved, err := s.opts.Apps.Get(r.Context(), c.ID, ns, name)
	// adopted are the values of the release this record adopts: the
	// record starts from them, and values given now are laid over them
	// (asked November 17, 2026: an upgrade takes only the values it is
	// given, so a record of a few keys would reset the rest).
	var adopted map[string]any
	switch {
	case errors.Is(err, apps.ErrNotFound):
		if in.Source == nil {
			jsonError(w, http.StatusBadRequest, "the console keeps no source for this release: give one")
			return
		}
		rec = apps.Record{Cluster: c.ID, Namespace: ns, Name: name, Created: now, CreatedBy: who.User}
		if _, cl, ok := s.lookup(w, r); ok {
			rec.CreatorNamespaces = s.reachableNamespaces(r, cl)
		}
		vals, revision, err := s.releaseValues(r.Context(), c, who, ns, name)
		if err != nil {
			jsonError(w, http.StatusBadGateway, "reading the release's values, which the application starts from: "+err.Error())
			return
		}
		if len(vals) > 0 {
			adopted = vals
			rec.Values, rec.AdoptedRevision = apps.ValuesYAML(vals), revision
		}
	case err != nil:
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	sourceChanged := in.Source != nil && *in.Source != rec.Source
	// A credential goes only to the addresses it covers: an application
	// moved to a repository its credential does not cover lets it go
	// (CR-04); a token of before 0.12.1 belongs to its repository alone.
	credentialRemoved := false
	oldSource := rec.Source
	if in.Source != nil {
		rec.Source = *in.Source
	}
	switch {
	case in.Credential != nil:
		rec.Credential, rec.CredMigrated = *in.Credential, true
	case in.Source != nil && rec.Credential != "" && (rec.Source.FromRepository() || s.checkAppCredential(r.Context(), rec.Credential, rec.Source.Repo) != nil):
		rec.Credential, credentialRemoved = "", true
	case in.Source != nil && !rec.CredMigrated && rec.HasToken && !apps.SameRepo(oldSource, *in.Source):
		rec.CredMigrated, credentialRemoved = true, true
	}
	if rec.Source.FromRepository() {
		rec.Credential = ""
	}
	if adopted != nil && in.Values != nil {
		v, err := adoptedValues(adopted, *in.Values)
		if err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		in.Values = &v
	}
	if err := s.applyAppInput(&rec, in, c.ID); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	if sourceChanged || (in.Source != nil && rec.Commit == "") {
		// What runs may already be what the source renders: then the
		// release is not behind it (round 2 review). A source saved again
		// before any deploy is compared again.
		rec.Commit, rec.CommitDate, rec.CommitSubject, rec.ChartVersion, rec.MatchedRevision, rec.SourceDiff = "", time.Time{}, "", "", 0, ""
		auth, err := apps.AuthFor(r.Context(), s.opts.Credentials, rec, saved)
		if err != nil {
			rec.SourceDiff = "the repository could not be read: " + err.Error()
		} else {
			s.matchSource(r.Context(), c, who, &rec, auth)
		}
	}
	if in.Ref != "" {
		src := rec.Source
		src.Ref, src.RefKind = in.Ref, in.RefKind
		if src, err = apps.Normalize(src); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		rec.Source = src
	}
	rec.Updated, rec.UpdatedBy = now, who.User
	if err := s.opts.Apps.Save(r.Context(), rec, nil); err != nil {
		appSaveFailed(w, err)
		return
	}
	detail := "source=" + quoteDetail(rec.Source.String()) + " credential=" + s.credentialLabel(r.Context(), rec.Credential) + " params=" + strconv.Itoa(len(rec.Params)) + " upgrade=" + strconv.FormatBool(in.Upgrade)
	if adopted != nil {
		detail += " values_from_revision=" + strconv.Itoa(rec.AdoptedRevision)
	}
	s.recordOn(r, audit.OutcomeOK, ActionAppSave, ns+"/"+name, detail)
	if !in.Upgrade {
		v := s.viewOf(r.Context(), rec)
		v.CredentialRemoved = credentialRemoved
		b, _ := json.Marshal(v)
		writeJSON(w, r, b)
		return
	}
	s.submitAppLine(w, r, c, who, "upgrade", ns, name, rec.Source, installFlags(rec, in.Install)...)
}

// appSaveFailed answers a save that did not go through: a record someone
// changed since this request read it is a conflict, and is left as it is.
func appSaveFailed(w http.ResponseWriter, err error) {
	if errors.Is(err, apps.ErrConflict) {
		jsonError(w, http.StatusConflict, "the application changed while this was being saved: open it again and repeat the change")
		return
	}
	jsonError(w, http.StatusBadGateway, err.Error())
}

// matchSource renders the source at its ref as the person and compares
// it with the deployed revision; the same, the record takes the commit
// and the revision, so the release is not behind the source. Any
// trouble leaves the record as it is: behind, until a deploy.
func (s *Server) matchSource(ctx context.Context, c watson.Cluster, who watson.Who, rec *apps.Record, token apps.GitAuth) {
	if c.Config == nil || s.opts.Watson == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	pc, err := clientsAs(c.Config, who.Person)
	if err != nil {
		return
	}
	rel, err := s.revision(pc, rec.Namespace, rec.Name, "")
	if err != nil {
		// No release yet: nothing to compare with.
		return
	}
	co, err := s.opts.Repos.Fetch(ctx, rec.Source, token)
	if err != nil {
		rec.SourceDiff = "the repository could not be read: " + err.Error()
		return
	}
	ch, vals, err := apps.Compose(co, rec.Source, rec, nil)
	if err != nil {
		rec.SourceDiff = "the chart could not be read: " + err.Error()
		return
	}
	manifest, err := s.opts.Watson.RenderUpgrade(ctx, c, who, rec.Namespace, rec.Name, ch, vals)
	if errors.Is(err, apps.ErrRenderLimit) {
		rec.SourceDiff = "the chart could not be rendered: " + err.Error()
		return
	}
	if err != nil {
		version := ""
		if s.opts.Clusters != nil {
			if _, client, ok := s.opts.Clusters.Lookup(c.ID); ok && client != nil {
				version = client.Info().Version
			}
		}
		rendered, err := apps.Render(ctx, ch, vals, rec.Name, rec.Namespace, version)
		if err != nil {
			rec.SourceDiff = "the chart could not be rendered: " + err.Error()
			return
		}
		manifest = rendered.Manifest
	}
	if d := apps.Compare(rel.Manifest, manifest, "deployed", "source", append(releaseValues(rel), vals, ch.Values)...); !d.Same {
		n := len(d.Changed) + len(d.Added) + len(d.Removed)
		rec.SourceDiff = fmt.Sprintf("%d of its objects render differently at %s", n, apps.ShortDigest(co.Commit))
		if ch.Metadata != nil && ch.Metadata.Version != rel.Chart.Metadata.Version {
			rec.SourceDiff += fmt.Sprintf(" (chart %s there, %s deployed)", ch.Metadata.Version, rel.Chart.Metadata.Version)
		}
		return
	}
	rec.Commit, rec.CommitDate, rec.CommitSubject, rec.MatchedRevision = co.Commit, co.CommitDate, co.CommitSubject, rel.Version
	if ch.Metadata != nil {
		rec.ChartVersion = ch.Metadata.Version
	}
}

// installFlags are --install and, when the record asks for it,
// --create-namespace.
func installFlags(rec apps.Record, install bool) []string {
	if !install {
		return nil
	}
	if rec.CreateNamespace {
		return []string{"--install", "--create-namespace"}
	}
	return []string{"--install"}
}

// postAppUpgrade deploys the application again from its source, moved
// to another branch or tag first when the request names one (HA-10).
func (s *Server) postAppUpgrade(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.appReady(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if !appNames(w, ns, name) || !s.mayManageApp(w, r, ns) {
		return
	}
	in, ok := s.readApp(w, r)
	if !ok {
		return
	}
	rec, _, err := s.opts.Apps.Get(r.Context(), c.ID, ns, name)
	if errors.Is(err, apps.ErrNotFound) {
		jsonError(w, http.StatusNotFound, "the console keeps no source for this release: set one first")
		return
	}
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	if in.Ref != "" {
		src := rec.Source
		src.Ref, src.RefKind = in.Ref, in.RefKind
		if src, err = apps.Normalize(src); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		rec.Source, rec.Updated, rec.UpdatedBy = src, s.opts.Now().UTC(), who.User
		if err := s.opts.Apps.Save(r.Context(), rec, nil); err != nil {
			appSaveFailed(w, err)
			return
		}
		s.recordOn(r, audit.OutcomeOK, ActionAppSave, ns+"/"+name, "source="+quoteDetail(rec.Source.String()))
	}
	s.submitAppLine(w, r, c, who, "upgrade", ns, name, rec.Source, installFlags(rec, in.Install)...)
}

// deleteApp uninstalls the release (Watson removes the record when it is
// gone); ?record=1 only forgets the source and keeps the release.
func (s *Server) deleteApp(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.appReady(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if !appNames(w, ns, name) || !s.mayManageApp(w, r, ns) {
		return
	}
	if r.URL.Query().Get("record") == "1" {
		if err := s.opts.Apps.Delete(r.Context(), c.ID, ns, name); err != nil {
			jsonError(w, http.StatusBadGateway, err.Error())
			return
		}
		s.recordOn(r, audit.OutcomeOK, ActionAppForget, ns+"/"+name, "the release is kept")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	line := "helm uninstall " + name + " -n " + ns
	if r.URL.Query().Get("keepHistory") == "1" {
		line += " --keep-history"
	}
	s.submitApp(w, r, c, who, line)
}

// postAppRefs lists a repository's branches and tags for the dialog
// (HA-05), with the credential chosen there (CR-11).
func (s *Server) postAppRefs(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.appReady(w, r); !ok || !s.mayManageApps(w, r) {
		return
	}
	var in struct {
		Repo string `json:"repo"`
		// Credential is the credential chosen in the dialog, by id.
		Credential string `json:"credential,omitempty"`
		// Kind, Repository and Chart name a repository's chart, whose
		// versions are its tags (Phase 12, wave 5).
		Kind       string `json:"kind,omitempty"`
		Repository string `json:"repository,omitempty"`
		Chart      string `json:"chart,omitempty"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "the request is not valid: "+err.Error())
		return
	}
	src, err := apps.Normalize(apps.Source{Kind: in.Kind, Repo: in.Repo, Repository: in.Repository, Chart: in.Chart, Ref: "x"})
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	if src.FromRepository() {
		src.Ref = ""
	}
	auth := apps.GitAuth{}
	if !src.FromRepository() {
		if auth, err = apps.CredentialAuth(r.Context(), s.opts.Credentials, in.Credential, src.Repo); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	refs, err := s.opts.Repos.Refs(r.Context(), src, auth)
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	refs.Heads = nil
	b, _ := json.Marshal(refs)
	writeJSON(w, r, b)
}

// postAppInspect fetches a repository at a ref (its default branch when
// none is given) and says what charts it holds and what its README's
// install example sets, for the new-application form to start from
// (M-07), with the credential chosen there (CR-11).
// getAppInspect looks a kept application's repository over at its ref
// (M-07), with its credential: the charts and their values files, for
// the Source card's choice of a second values file (R2-08). It uses the
// application's credential and answers with what the repository holds, so it is for
// those who manage the application in its namespace.
func (s *Server) getAppInspect(w http.ResponseWriter, r *http.Request) {
	c, _, ok := s.appReady(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if !appNames(w, ns, name) || !s.mayManageApp(w, r, ns) {
		return
	}
	rec, token, err := s.opts.Apps.Get(r.Context(), c.ID, ns, name)
	if errors.Is(err, apps.ErrNotFound) {
		jsonError(w, http.StatusNotFound, "the console keeps no source for this release")
		return
	}
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	auth, err := apps.AuthFor(r.Context(), s.opts.Credentials, rec, token)
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	co, err := s.opts.Repos.Fetch(r.Context(), rec.Source, auth)
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	insp := apps.Inspect(co)
	b, _ := json.Marshal(struct {
		apps.Inspection
		Ref     string `json:"ref"`
		RefKind string `json:"refKind"`
		Commit  string `json:"commit"`
	}{insp, rec.Source.Ref, rec.Source.RefKind, co.Commit})
	writeJSON(w, r, b)
}

func (s *Server) postAppInspect(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.appReady(w, r); !ok || !s.mayManageApps(w, r) {
		return
	}
	var in struct {
		Repo    string `json:"repo"`
		Ref     string `json:"ref,omitempty"`
		RefKind string `json:"refKind,omitempty"`
		// Credential is the credential chosen in the dialog, by id.
		Credential string `json:"credential,omitempty"`
		// Kind, Repository and Chart name a repository's chart at Ref, its
		// version, the newest when none (Phase 12, wave 5).
		Kind       string `json:"kind,omitempty"`
		Repository string `json:"repository,omitempty"`
		Chart      string `json:"chart,omitempty"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "the request is not valid: "+err.Error())
		return
	}
	if in.Kind == apps.KindHelm || in.Kind == apps.KindOCI {
		src, err := apps.Normalize(apps.Source{Kind: in.Kind, Repo: in.Repo, Repository: in.Repository, Chart: in.Chart, Ref: in.Ref})
		if err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		co, err := s.opts.Repos.Fetch(r.Context(), src, apps.GitAuth{})
		if errors.Is(err, apps.ErrNoRepository) {
			jsonError(w, http.StatusNotFound, err.Error())
			return
		}
		if err != nil {
			jsonError(w, http.StatusBadGateway, err.Error())
			return
		}
		b, _ := json.Marshal(struct {
			apps.Inspection
			Ref     string `json:"ref"`
			RefKind string `json:"refKind"`
			Commit  string `json:"commit"`
		}{apps.Inspect(co), co.Version, apps.RefVersion, co.Commit})
		writeJSON(w, r, b)
		return
	}
	src, err := apps.Normalize(apps.Source{Repo: in.Repo, Ref: "x"})
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	src.Ref, src.RefKind = strings.TrimSpace(in.Ref), in.RefKind
	auth, err := apps.CredentialAuth(r.Context(), s.opts.Credentials, in.Credential, src.Repo)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	if src.Ref == "" {
		refs, err := apps.ListRefs(r.Context(), src.Repo, auth)
		if err != nil {
			jsonError(w, http.StatusBadGateway, err.Error())
			return
		}
		if refs.Default == "" {
			jsonError(w, http.StatusBadGateway, "the repository has no default branch; name a branch or a tag")
			return
		}
		src.Ref, src.RefKind = refs.Default, apps.RefBranch
	}
	if src.RefKind == "" {
		src.RefKind = apps.RefBranch
	}
	co, err := apps.Fetch(r.Context(), src, auth)
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	out := struct {
		apps.Inspection
		Ref     string `json:"ref"`
		RefKind string `json:"refKind"`
		Commit  string `json:"commit"`
	}{apps.Inspect(co), src.Ref, src.RefKind, co.Commit}
	b, _ := json.Marshal(out)
	writeJSON(w, r, b)
}

// appRefs is what the page learns about an application's repository:
// its refs, the newer tags, and whether its branch moved on (HA-16).
type appRefs struct {
	apps.Refs
	NewerTags []string `json:"newerTags"`
	// Moved says the deployed branch has commits after the deployed one.
	Moved bool `json:"moved"`
	// Head is the deployed ref's commit now.
	Head string `json:"head,omitempty"`
}

func (s *Server) getAppRefs(w http.ResponseWriter, r *http.Request) {
	c, _, ok := s.appReady(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	// The refs are read with the application's credential: those who manage the
	// application there use it.
	if !appNames(w, ns, name) || !s.mayManageApp(w, r, ns) {
		return
	}
	rec, token, err := s.opts.Apps.Get(r.Context(), c.ID, ns, name)
	if errors.Is(err, apps.ErrNotFound) {
		jsonError(w, http.StatusNotFound, "the console keeps no source for this release")
		return
	}
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	auth, err := apps.AuthFor(r.Context(), s.opts.Credentials, rec, token)
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	refs, err := s.opts.Repos.Refs(r.Context(), rec.Source, auth)
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	out := appRefs{Refs: refs, NewerTags: apps.NewerTags(rec.Source.Ref, refs.Tags), Head: refs.Heads[rec.Source.Ref]}
	if out.NewerTags == nil {
		out.NewerTags = []string{}
	}
	out.Moved = rec.Source.RefKind == apps.RefBranch && out.Head != "" && rec.Commit != "" && out.Head != rec.Commit
	out.Heads = nil
	b, _ := json.Marshal(out)
	writeJSON(w, r, b)
}

// personClients are clients that read as the person.
type personClients struct {
	cs     *kubernetes.Clientset
	dyn    dynamic.Interface
	mapper meta.RESTMapper
}

func clientsAs(cfg *rest.Config, p kube.Person) (*personClients, error) {
	c := rest.CopyConfig(cfg)
	if !p.Nobody() {
		c.Impersonate = rest.ImpersonationConfig{UserName: p.User, Groups: p.ImpersonationGroups()}
	}
	c.ContentType, c.AcceptContentTypes = "application/json", "application/json"
	cs, err := kubernetes.NewForConfig(c)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(c)
	if err != nil {
		return nil, err
	}
	// Discovery is read as the console, as Watson does: what the cluster
	// serves is no secret, and a person's rights do not change it.
	disco, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &personClients{cs: cs, dyn: dyn, mapper: restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(disco))}, nil
}

// releases reads a release's revisions as the person, newest first.
func (pc *personClients) releases(ns, name string) ([]*releaseV1, error) {
	d := driver.NewSecrets(pc.cs.CoreV1().Secrets(ns))
	res, err := d.Query(map[string]string{"name": name, "owner": "helm"})
	if err != nil {
		if errors.Is(err, driver.ErrReleaseNotFound) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]*releaseV1, 0, len(res))
	for _, r := range res {
		rel, err := apps.V1(r)
		if err != nil {
			return nil, err
		}
		out = append(out, rel)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	return out, nil
}

// appClients prepares the person's clients for an application read.
func (s *Server) appClients(w http.ResponseWriter, r *http.Request) (watson.Cluster, watson.Who, *personClients, bool) {
	c, who, ok := s.appReady(w, r)
	if !ok {
		return c, who, nil, false
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	_, cl, ok := s.lookup(w, r)
	if !ok || !appNames(w, ns, name) || !s.mayList(w, r, cl, "secrets", ns) {
		return c, who, nil, false
	}
	if c.Config == nil {
		jsonError(w, http.StatusServiceUnavailable, "the cluster's connection is not ready")
		return c, who, nil, false
	}
	pc, err := clientsAs(c.Config, who.Person)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return c, who, nil, false
	}
	return c, who, pc, true
}

// getAppDrift compares the cluster with the release's manifest, as the
// person (HA-09); the answer is kept two minutes unless ?refresh=1, and
// Home, with ?within=1h, takes one up to an hour old.
func (s *Server) getAppDrift(w http.ResponseWriter, r *http.Request) {
	c, who, pc, ok := s.appClients(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	key := s.driftKey(c.ID, ns, name, who.Person)
	if r.URL.Query().Get("refresh") != "1" {
		var since time.Time
		if rec, _, err := s.opts.Apps.Get(r.Context(), c.ID, ns, name); err == nil {
			since = rec.Updated
		}
		keep := driftFor
		if r.URL.Query().Get("within") == "1h" {
			keep = time.Hour
		}
		if d := s.driftWithin(key, since, keep); d != nil {
			b, _ := json.Marshal(d)
			writeJSON(w, r, b)
			return
		}
	}
	rels, err := pc.releases(ns, name)
	if err != nil {
		jsonError(w, http.StatusBadGateway, "reading the release: "+err.Error())
		return
	}
	if len(rels) == 0 {
		jsonError(w, http.StatusNotFound, fmt.Sprintf("no Helm release %s in %s", name, ns))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	d := apps.CheckDrift(ctx, pc.dyn, pc.mapper, rels[0].Manifest, ns, s.opts.Now().UTC())
	s.drifts.Store(key, driftEntry{d: d, when: s.opts.Now()})
	b, _ := json.Marshal(d)
	writeJSON(w, r, b)
}

// revisionView is one revision as the History tab lists it.
type revisionView struct {
	Revision     int       `json:"revision"`
	Updated      time.Time `json:"updated"`
	Status       string    `json:"status"`
	Chart        string    `json:"chart"`
	ChartVersion string    `json:"chartVersion"`
	AppVersion   string    `json:"appVersion"`
	Description  string    `json:"description"`
	Objects      int       `json:"objects"`
}

func (s *Server) getAppRevisions(w http.ResponseWriter, r *http.Request) {
	_, _, pc, ok := s.appClients(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	rels, err := pc.releases(ns, name)
	if err != nil {
		jsonError(w, http.StatusBadGateway, "reading the release: "+err.Error())
		return
	}
	out := make([]revisionView, 0, len(rels))
	for _, rel := range rels {
		v := revisionView{Revision: rel.Version, Updated: rel.Info.LastDeployed, Status: rel.Info.Status.String(), Description: rel.Info.Description, Objects: len(apps.Compare("", rel.Manifest, "", "").Added)}
		if rel.Chart != nil && rel.Chart.Metadata != nil {
			v.Chart, v.ChartVersion, v.AppVersion = rel.Chart.Metadata.Name, rel.Chart.Metadata.Version, rel.Chart.Metadata.AppVersion
		}
		out = append(out, v)
	}
	b, _ := json.Marshal(out)
	writeJSON(w, r, b)
}

// getAppImages lists the images a revision's manifest runs (HA-15).
func (s *Server) getAppImages(w http.ResponseWriter, r *http.Request) {
	_, _, pc, ok := s.appClients(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	rel, err := s.revision(pc, ns, name, r.URL.Query().Get("revision"))
	if err != nil {
		jsonError(w, http.StatusNotFound, err.Error())
		return
	}
	out := apps.Images(rel.Manifest)
	if out == nil {
		out = []apps.Image{}
	}
	// Checks say, by image, whether a newer one is published (HA-22).
	b, _ := json.Marshal(struct {
		Revision int                          `json:"revision"`
		Images   []apps.Image                 `json:"images"`
		Checks   map[string]imagecheck.Result `json:"checks,omitempty"`
	}{rel.Version, out, s.imageChecks(out)})
	writeJSON(w, r, b)
}

// revision finds one revision: the newest for "".
func (s *Server) revision(pc *personClients, ns, name, rev string) (*releaseV1, error) {
	rels, err := pc.releases(ns, name)
	if err != nil {
		return nil, fmt.Errorf("reading the release: %w", err)
	}
	if len(rels) == 0 {
		return nil, fmt.Errorf("no Helm release %s in %s", name, ns)
	}
	if rev == "" {
		return rels[0], nil
	}
	n, err := strconv.Atoi(rev)
	if err != nil {
		return nil, fmt.Errorf("revision %q is not a number", rev)
	}
	for _, rel := range rels {
		if rel.Version == n {
			return rel, nil
		}
	}
	return nil, fmt.Errorf("release %s/%s has no revision %d", ns, name, n)
}

// getAppDiff compares two revisions (?from=N&to=M), or what is deployed
// with what the source renders now (?to=source, at the saved ref or at
// ?ref=&refKind=) (HA-17).
func (s *Server) getAppDiff(w http.ResponseWriter, r *http.Request) {
	c, who, pc, ok := s.appClients(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	q := r.URL.Query()
	// The source is fetched with the application's credential and rendered with the
	// saved values: those who manage the application there use them.
	if (q.Get("from") == "source" || q.Get("to") == "source") && !s.mayManageApp(w, r, ns) {
		return
	}
	// The record and its credential are read once, when a side is the source.
	var rec *apps.Record
	var token apps.GitAuth
	// side renders one side of the diff: a revision (the deployed one when
	// unnamed), or the source at its saved branch or tag, or at the branch
	// or tag named for that side (asked October 30, 2026: either side may
	// be a branch or tag, so two of the source's refs compare too).
	// Each side also gives the values it was rendered with, whose
	// credentials the diff masks wherever either manifest prints them
	// (kube#5).
	var values []map[string]any
	side := func(which, refQ, kindQ string) (manifest, label string, ok bool) {
		if q.Get(which) != "source" {
			rev, err := s.revision(pc, ns, name, q.Get(which))
			if err != nil {
				jsonError(w, http.StatusNotFound, err.Error())
				return "", "", false
			}
			values = append(values, releaseValues(rev)...)
			return rev.Manifest, fmt.Sprintf("revision %d", rev.Version), true
		}
		if rec == nil {
			got, tok, err := s.opts.Apps.Get(r.Context(), c.ID, ns, name)
			if errors.Is(err, apps.ErrNotFound) {
				jsonError(w, http.StatusNotFound, "the console keeps no source for this release")
				return "", "", false
			}
			if err != nil {
				jsonError(w, http.StatusBadGateway, err.Error())
				return "", "", false
			}
			auth, err := apps.AuthFor(r.Context(), s.opts.Credentials, got, tok)
			if err != nil {
				jsonError(w, http.StatusBadGateway, err.Error())
				return "", "", false
			}
			rec, token = &got, auth
		}
		src := rec.Source
		if ref := q.Get(refQ); ref != "" {
			var err error
			src.Ref, src.RefKind = ref, q.Get(kindQ)
			if src, err = apps.Normalize(src); err != nil {
				jsonError(w, http.StatusBadRequest, err.Error())
				return "", "", false
			}
		}
		co, err := s.opts.Repos.Fetch(r.Context(), src, token)
		if err != nil {
			jsonError(w, http.StatusBadGateway, err.Error())
			return "", "", false
		}
		ch, vals, err := apps.Compose(co, src, rec, nil)
		if err != nil {
			jsonError(w, http.StatusBadGateway, err.Error())
			return "", "", false
		}
		values = append(values, vals, ch.Values)
		if src.FromRepository() {
			src.Ref = co.Version
		}
		label = fmt.Sprintf("%s (%s)", src, apps.ShortDigest(co.Commit))
		if m, err := s.opts.Watson.RenderUpgrade(r.Context(), c, who, ns, name, ch, vals); err == nil {
			return m, label, true
		} else if errors.Is(err, apps.ErrRenderLimit) {
			jsonError(w, http.StatusBadGateway, err.Error())
			return "", "", false
		} else {
			// Without the release (none yet, or not readable), the chart
			// renders as an install.
			version := ""
			if _, client, ok := s.opts.Clusters.Lookup(c.ID); ok && client != nil {
				version = client.Info().Version
			}
			rendered, err2 := apps.Render(r.Context(), ch, vals, name, ns, version)
			if err2 != nil {
				jsonError(w, http.StatusBadGateway, err2.Error())
				return "", "", false
			}
			return rendered.Manifest, label + ", rendered as an install: " + strings.TrimPrefix(err.Error(), "Error: "), true
		}
	}
	fromManifest, fromLabel, ok := side("from", "fromRef", "fromRefKind")
	if !ok {
		return
	}
	toManifest, toLabel, ok := side("to", "ref", "refKind")
	if !ok {
		return
	}
	d := apps.Compare(fromManifest, toManifest, fromLabel, toLabel, values...)
	b, _ := json.Marshal(struct {
		apps.Diff
		From string `json:"from"`
		To   string `json:"to"`
	}{d, fromLabel, toLabel})
	writeJSON(w, r, b)
}

func short12(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func quoteDetail(s string) string { return strconv.Quote(s) }

// releaseV1 is a release in the SDK's v1 format.
type releaseV1 = release.Release

// releaseValues are the values a revision was rendered with: what it was
// installed with and its chart's defaults (kube#5).
func releaseValues(rel *releaseV1) []map[string]any {
	out := []map[string]any{rel.Config}
	if rel.Chart != nil {
		out = append(out, rel.Chart.Values)
	}
	return out
}

// --- Credentials (0.12.1, CR-11) ---

// checkAppCredential checks the credential an application names for its
// git repository: it must serve git and cover the repository's address.
func (s *Server) checkAppCredential(ctx context.Context, id, repo string) error {
	if id == "" {
		return nil
	}
	if s.opts.Credentials == nil {
		return errors.New("this console keeps no credentials")
	}
	_, err := s.opts.Credentials.CheckChoice(ctx, id, credentials.UseGit, repo)
	if err != nil {
		return errors.New(strings.TrimPrefix(err.Error(), credentials.ErrInvalid.Error()+": "))
	}
	return nil
}

// credentialLabel names a credential for the audit log: its name, never
// its secret; "none" for none.
func (s *Server) credentialLabel(ctx context.Context, id string) string {
	if id == "" {
		return "none"
	}
	if c, err := s.opts.Credentials.Get(ctx, id); err == nil {
		return quoteDetail(c.Name)
	}
	return id
}
