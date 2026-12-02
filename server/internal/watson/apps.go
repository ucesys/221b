package watson

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/action"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/kube"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/credentials"
)

// Helm applications (Phase 10, HA-06 to HA-08): helm install, upgrade and
// uninstall of a chart fetched from a git repository, as the person. The
// line names the source (--git, --path, --ref, --tag); --app takes the
// values file and parameters the console keeps for the application, and
// the record is brought up to date when the change succeeds: its commit
// and chart version, and the source the line named. Nothing else on the
// record changes, --set on the line included, which applies to that deploy.

// appSource reads the source from the line: its --git flags, or the
// repository chart after the release (Phase 12, wave 5, HR-07).
func appSource(ctx context.Context, c *Command, t Target) (apps.Source, bool, error) {
	if len(c.Positionals) > 1 {
		s, err := apps.ParseChartRef(c.Positionals[1], c.Flag("version"))
		return s, true, err
	}
	if !c.Has("git") {
		return apps.Source{}, false, nil
	}
	s := apps.Source{Repo: c.Flag("git"), Path: c.Flag("path"), Ref: c.Flag("ref"), RefKind: apps.RefBranch}
	if c.Has("tag") {
		s.RefKind = apps.RefTag
	}
	// --- Administration › Settings › Repositories (0.12.1, RP-04): --git NAME is a git
	// repository of the list, by its name; an address the list has is
	// recorded as that repository (the one with --credential's
	// credential when several are at it).
	if name := strings.TrimSpace(s.Repo); name != "" && !strings.ContainsAny(name, "/:.") {
		s.Repository = name
		var err error
		if s, _, err = t.Repos.ResolveGit(ctx, s); err != nil {
			return s, true, fmt.Errorf("--git %s: %w (Administration › Settings › Repositories lists the git repositories by name; or give the address)", name, err)
		}
	}
	s, err := apps.Normalize(s)
	if err != nil || s.Repository != "" {
		return s, true, err
	}
	list, err := t.Repos.MatchGit(ctx, s.Repo)
	if err != nil {
		return s, true, err
	}
	if c.Has("credential") && t.Credentials != nil {
		if cr, err := t.Credentials.ByName(ctx, c.Flag("credential")); err == nil {
			list = slices.DeleteFunc(list, func(x apps.Repository) bool { return x.Credential != cr.ID })
		}
	}
	if len(list) == 1 {
		s.Repository = list[0].Name
	}
	return s, true, nil
}

// appPin is what an install or upgrade card showed: the source, the
// commit the plan resolved, and a digest of the values it used. The run
// deploys that commit, so what is approved is what is deployed, or it
// refuses (P6-04).
type appPin struct {
	src    apps.Source
	commit string
	values string
	// removed counts the values the release has now that the deploy
	// would remove (asked November 17, 2026).
	removed int
	// err is why the card could not work out what it would deploy.
	err error
}

// fetchRule says where a card's chart may be fetched from (owner-30).
type fetchRule int

const (
	// fetchAny is a person's command, or a change that was approved.
	fetchAny fetchRule = iota
	// fetchKnown is an agent's card nobody who may approve it has asked
	// about: only a source that is set up, and no other place it sends
	// the console to, is contacted.
	fetchKnown
	// fetchMust is such a card that someone who may approve it asked
	// about: any source, which must give its chart.
	fetchMust
)

// known says whether the chart's source is set up, the application's own
// or a repository of the list, and the source as it is fetched. It
// contacts nothing.
func (a *appChart) known(ctx context.Context, t Target, ns, name string) (apps.Source, bool, error) {
	var saved *apps.Source
	if a.rec != nil {
		saved = &a.rec.Source
	} else if t.Apps != nil {
		switch rec, _, err := t.Apps.Get(ctx, t.Cluster, ns, name); {
		case err == nil:
			saved = &rec.Source
		case !errors.Is(err, apps.ErrNotFound):
			return a.src, false, err
		}
	}
	return t.Repos.Known(ctx, a.src, saved)
}

// valuesDigest sums up the values a deploy uses, and whether the chart's
// own values.yaml counts: nothing else the record holds changes a render.
func (a *appChart) valuesDigest() string {
	return digest(a.vals, a.rec != nil && a.rec.IgnoreDefaults)
}

// fetchesChart says whether a line fetches a chart from where it names:
// a git repository (--git), a Helm repository or an OCI registry (the
// chart after the release). A dry run fetches it too.
func fetchesChart(c *Command) bool {
	switch c.Name() {
	case "helm install", "helm upgrade":
		return c.Has("git") || len(c.Positionals) > 1
	}
	return false
}

// appRefusal says why a person may not use --app, or fetch a chart, in the
// command's namespace, or "": the record is read and the chart fetched
// with the console's account, from the console's pod, so the person's
// rights are asked here, those of managing applications: for the role and
// for that namespace. The answer is the same whether a record is kept
// there or not.
func (s *Service) appRefusal(ctx context.Context, cl Cluster, who Who, c *Command) string {
	if c == nil {
		return ""
	}
	app, fetch := c.Has("app"), fetchesChart(c)
	if !app && !fetch {
		return ""
	}
	if !who.ManageApps {
		if app {
			return "Only Admins and SuperAdmins use an application's saved values and credential."
		}
		return "Only Admins and SuperAdmins install or upgrade a chart from a repository."
	}
	s.mu.Lock()
	ask := s.opts.AppAccess
	s.mu.Unlock()
	if ask == nil {
		return ""
	}
	ns := helmNamespace(c)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	may, err := ask(ctx, cl, who, ns)
	if err != nil {
		return "Asking Kubernetes what you may do in " + ns + " failed: " + err.Error()
	}
	if !may {
		return "Kubernetes does not let you manage applications in " + ns + "."
	}
	return ""
}

// mayManageApp says whether a person may manage applications in a
// namespace: the role, and Kubernetes' answer when the API asks for one.
func (s *Service) mayManageApp(ctx context.Context, cl Cluster, who Who, ns string) bool {
	if !who.ManageApps {
		return false
	}
	s.mu.Lock()
	ask := s.opts.AppAccess
	s.mu.Unlock()
	if ask == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	may, err := ask(ctx, cl, who, ns)
	return err == nil && may
}

// appChart fetches and loads the chart a command names, with the values
// it asks for. The record, when the command uses one, supplies the
// source, the credential, the values file and the parameters.
type appChart struct {
	src apps.Source
	rec *apps.Record
	// cred is the credential a git source is fetched with, by id ("" for
	// none), and credSet says the line chose it: --credential, or the one
	// credential that covers the repository (CR-11).
	cred    string
	credSet bool
	co      *apps.Checkout
	vals    map[string]any
	values  string
	params  []string
	// set are the line's --set parameters.
	set []string
	// composed says the values need the checkout: see loadAppChart.
	composed bool
}

func loadAppChart(ctx context.Context, c *Command, t Target, ns, name string) (*appChart, error) {
	src, given, err := appSource(ctx, c, t)
	if err != nil {
		return nil, err
	}
	// A repository's chart takes its address from the repositories the
	// console knows (HR-07).
	if given && src.FromRepository() {
		if t.Repos == nil {
			return nil, errors.New("this console keeps no chart repositories: name a chart in git with --git")
		}
		if src, err = t.Repos.Resolve(ctx, src); err != nil {
			return nil, err
		}
	}
	a := &appChart{src: src}
	token := apps.GitAuth{}
	legacy := ""
	if c.Has("app") {
		if t.Apps == nil {
			return nil, errors.New("this console keeps no applications")
		}
		rec, tok, err := t.Apps.Get(ctx, t.Cluster, ns, name)
		switch {
		case errors.Is(err, apps.ErrNotFound):
			if !given {
				return nil, fmt.Errorf("no application %s/%s is kept: name its source with --git", ns, name)
			}
		case err != nil:
			return nil, err
		default:
			// The saved credential and values belong to the saved repository:
			// another one on the line would receive them.
			if given && !apps.SameRepo(src, rec.Source) {
				return nil, fmt.Errorf("%s/%s is kept with its chart in %s: --app cannot take its credential and values to another repository", ns, name, keptIn(rec.Source))
			}
			a.rec, legacy = &rec, tok
			if !given {
				a.src = rec.Source
			}
			a.values, a.params = rec.Values, rec.Params
		}
	}
	if a.src.Repo == "" {
		return nil, errors.New("name the chart: --git URL with --ref BRANCH|TAG for a chart in git, or REPO/CHART or oci://REGISTRY/PATH/CHART with --version")
	}
	// Before the credential too: getting one can ask its service.
	refused := func() string { return "" }
	fetchCtx := ctx
	if t.fetch == fetchKnown {
		from, known, err := a.known(ctx, t, ns, name)
		if err != nil {
			return nil, err
		}
		if !known {
			return nil, apps.Elsewhere{Address: from.Address()}
		}
		fetchCtx, refused = apps.LimitFetch(ctx, from.Repo)
	}
	if !a.src.FromRepository() {
		if token, err = a.gitAuth(ctx, c, t, ns, name, legacy); err != nil {
			return nil, err
		}
	} else if c.Has("credential") {
		return nil, errors.New("a repository's chart is fetched with its repository's credential (Administration › Settings › Repositories): --credential goes with --git")
	}
	// What --set keeps of the saved command --command names, and what the
	// record keeps, stays masked in what is deployed (check-27).
	saved, err := a.savedCommand(c)
	if err != nil {
		return nil, err
	}
	next, err := apps.Saved(a.values, a.params, saved).Change(nil, nil, append([]string{}, c.Flags["set"]...))
	if err != nil {
		return nil, err
	}
	own := a.params
	a.set = next.Command()
	a.params = append(own[:len(own):len(own)], a.set...)
	if a.vals, err = apps.Values(a.values, a.params); err != nil {
		return nil, err
	}
	pinned := t.pin != nil && t.pin.commit != ""
	// A repository's chart named without --version deploys the version
	// its card settled on (HR-08).
	if pinned && a.src.FromRepository() && a.src.Ref == "" {
		a.src.Ref = t.pin.src.Ref
	}
	if pinned {
		if t.pin.src != a.src {
			return nil, errors.New("the application's source changed after this card was made: send the command again for a fresh card")
		}
		a.co, err = t.Repos.FetchDigest(ctx, a.src, token, t.pin.commit)
		if err != nil {
			return nil, fmt.Errorf("%s %s, which this card shows, cannot be fetched: %w. Send the command again for a fresh card", commitWord(t.pin.commit), short(t.pin.commit), err)
		}
	} else if a.co, err = t.Repos.Fetch(fetchCtx, a.src, token); err != nil {
		if addr := refused(); addr != "" {
			return nil, apps.Elsewhere{Address: addr}
		}
		return nil, err
	}
	if a.src.FromRepository() {
		a.src.Ref = a.co.Version
	}
	// The record's second values file, its fleet and whether the chart's
	// own values.yaml counts need the checkout (R2-08, R2-09, R2-11).
	a.composed = a.rec != nil && (a.rec.ValuesFile != "" || a.rec.IgnoreDefaults || a.rec.FleetLabel != "")
	if a.composed {
		if _, a.vals, err = apps.Compose(a.co, a.src, a.rec, a.set); err != nil {
			return nil, err
		}
		// Now with the second values file, which can name what is beside a
		// parameter's value.
		base, err := apps.BaseValues(a.co, a.src, a.rec)
		if err != nil {
			return nil, err
		}
		if _, err := apps.SavedOver(base, own, saved).Change(nil, nil, append([]string{}, c.Flags["set"]...)); err != nil {
			return nil, err
		}
	}
	if pinned && t.pin.values != a.valuesDigest() {
		return nil, errors.New("the application's values changed after this card was made: send the command again for a fresh card")
	}
	return a, nil
}

// savedCommand are the parameters of the saved command --command names.
func (a *appChart) savedCommand(c *Command) ([]string, error) {
	if !c.Has("command") {
		return nil, nil
	}
	if a.rec == nil {
		return nil, errors.New("--command names one of an application's saved commands: it goes with --app, for an application that is kept")
	}
	i := a.rec.CommandIndex(c.Flag("command"))
	if i < 0 {
		return nil, fmt.Errorf("the application has no command %q", c.Flag("command"))
	}
	return a.rec.Commands[i].Params, nil
}

// gitAuth is the credential a git source is fetched with (CR-11): the one
// --credential names; else the application's, when a record is kept for
// it with this repository; else the one credential that covers the
// repository. Several that cover it are refused: Watson never guesses.
func (a *appChart) gitAuth(ctx context.Context, c *Command, t Target, ns, name, legacy string) (apps.GitAuth, error) {
	repo := a.src.Repo
	// A git repository of Administration › Settings › Repositories is fetched with its own
	// credential (RP-03).
	if a.src.Repository != "" && t.Repos != nil {
		if listed, err := t.Repos.Raw(ctx, a.src.Repository); err == nil && listed.Kind == apps.KindGit {
			if c.Has("credential") {
				if t.Credentials == nil {
					return apps.GitAuth{}, errors.New("this console keeps no credentials")
				}
				cr, err := t.Credentials.ByName(ctx, c.Flag("credential"))
				if err != nil {
					return apps.GitAuth{}, err
				}
				if cr.ID != listed.Credential {
					return apps.GitAuth{}, fmt.Errorf("%s is fetched with its own credential, chosen in Administration › Settings › Repositories: leave --credential out", listed.Name)
				}
			}
			a.cred, a.credSet = listed.Credential, true
			// The repository's pinned certificate when its credential has
			// none (CR-16).
			if listed.Credential == "" {
				return apps.GitAuth{Trust: listed.OwnTrust()}, nil
			}
			auth, err := apps.CredentialAuth(ctx, t.Credentials, listed.Credential, listed.URL)
			auth.Trust = auth.Trust.Or(listed.OwnTrust())
			return auth, err
		}
	}
	if c.Has("credential") {
		if t.Credentials == nil {
			return apps.GitAuth{}, errors.New("this console keeps no credentials")
		}
		cr, err := t.Credentials.ByName(ctx, c.Flag("credential"))
		if err != nil {
			return apps.GitAuth{}, err
		}
		a.cred, a.credSet = cr.ID, true
		return apps.CredentialAuth(ctx, t.Credentials, cr.ID, repo)
	}
	rec := a.rec
	if rec == nil && t.Apps != nil {
		// The application's own credential, when one is kept for this
		// repository, even without --app.
		if got, tok, err := t.Apps.Get(ctx, t.Cluster, ns, name); err == nil && apps.SameRepo(got.Source, a.src) {
			rec, legacy = &got, tok
		}
	}
	if rec != nil && (rec.CredMigrated || rec.Credential != "" || legacy != "") {
		a.cred = rec.Credential
		return apps.AuthFor(ctx, t.Credentials, apps.Record{Source: a.src, Credential: rec.Credential, CredMigrated: rec.CredMigrated}, legacy)
	}
	if t.Credentials == nil {
		return apps.GitAuth{}, nil
	}
	list, err := t.Credentials.Matching(ctx, credentials.UseGit, repo)
	if err != nil {
		return apps.GitAuth{}, err
	}
	switch len(list) {
	case 0:
		a.credSet = true
		return apps.GitAuth{}, nil
	case 1:
		a.cred, a.credSet = list[0].ID, true
		return apps.CredentialAuth(ctx, t.Credentials, list[0].ID, repo)
	}
	names := make([]string, 0, len(list))
	for _, cr := range list {
		names = append(names, lineQuote(cr.Name))
	}
	return apps.GitAuth{}, fmt.Errorf("%d credentials cover %s (%s): say which with --credential NAME", len(list), repo, strings.Join(names, ", "))
}

// lineQuote is a name as a Watson line takes it: single-quoted unless it
// is plain.
func lineQuote(s string) string {
	plain := s != ""
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._/@:-", r)) {
			plain = false
		}
	}
	if plain {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// pinTo keeps what the card shows, for its dry run and its run.
func (a *appChart) pinTo(pin *appPin) {
	if pin != nil {
		*pin = appPin{src: a.src, commit: a.co.Commit, values: a.valuesDigest()}
	}
}

// load builds the chart from the checkout, a new one each time: Helm
// changes the chart it renders.
func (a *appChart) load() (*chart.Chart, error) {
	if a.composed {
		ch, _, err := apps.Compose(a.co, a.src, a.rec, a.set)
		return ch, err
	}
	ch, err := apps.LoadChart(a.co, a.src.Path)
	if err != nil {
		return nil, err
	}
	if err := apps.CheckDependencies(ch, a.vals); err != nil {
		return nil, err
	}
	return ch, nil
}

// saveDeploy brings the application's record up to date after a deploy.
// The record is read again, since an upgrade can take minutes and a save
// made meanwhile stands: only the source the line named and what was
// deployed change; the first deploy of an application makes its record.
func (a *appChart) saveDeploy(ctx context.Context, c *Command, t Target, out io.Writer, ns, name, chartVersion string) error {
	var err error
	for range 3 {
		if err = a.saveDeployOnce(ctx, c, t, out, ns, name, chartVersion); !errors.Is(err, apps.ErrConflict) {
			return err
		}
	}
	return err
}

func (a *appChart) saveDeployOnce(ctx context.Context, c *Command, t Target, out io.Writer, ns, name, chartVersion string) error {
	now := time.Now().UTC()
	rec, _, err := t.Apps.Get(ctx, t.Cluster, ns, name)
	moved := false
	switch {
	case errors.Is(err, apps.ErrNotFound):
		rec = apps.Record{Cluster: t.Cluster, Namespace: ns, Name: name, Created: now, CreatedBy: t.Person.User}
		if a.rec != nil {
			rec = *a.rec
			rec.Rev = ""
		}
		rec.Source, rec.Values, rec.Params = a.src, a.values, a.params
		// A new record names the credential it was fetched with (CR-11).
		rec.Credential, rec.CredMigrated = a.cred, true
	case err != nil:
		return err
	case c.Has("git") || len(c.Positionals) > 1:
		// A credential goes only where it covers: a source moved to
		// another repository takes the one the line chose, or none.
		moved = !apps.SameRepo(a.src, rec.Source) && (rec.Credential != "" || rec.HasToken && !rec.CredMigrated)
		if moved || a.credSet {
			rec.Credential, rec.CredMigrated = a.cred, true
		}
		rec.Source = a.src
	}
	if rec.Source.FromRepository() {
		rec.Credential = ""
	}
	rec.Commit, rec.CommitDate, rec.CommitSubject = a.co.Commit, a.co.CommitDate, a.co.CommitSubject
	rec.ChartVersion, rec.Updated, rec.UpdatedBy = chartVersion, now, t.Person.User
	if err := t.Apps.Save(ctx, rec, nil); err != nil {
		return err
	}
	if moved {
		fmt.Fprintln(out, "# watson: the application moved to another repository; its credential for the old one no longer applies")
	}
	return nil
}

// helmApp runs helm install, upgrade or uninstall.
func helmApp(ctx context.Context, c *Command, t Target, out io.Writer, ns string) error {
	name := c.Positionals[0]
	dry := c.Has("dry-run") && c.Flag("dry-run") != "false" && c.Flag("dry-run") != "none"
	// A dry run prints what it renders, and Watson never prints Secret
	// values. So it renders on the console, where lookup finds nothing,
	// whatever --dry-run says, in a process of its own (render.go).
	timeout := 300 * time.Second
	if v := c.Flag("timeout"); v != "" {
		var err error
		if timeout, err = time.ParseDuration(v); err != nil {
			return fmt.Errorf("invalid --timeout %q: %w", v, err)
		}
	}
	wait := kube.HookOnlyStrategy
	if c.Has("wait") {
		switch c.Flag("wait") {
		case "", "true", "watcher":
			wait = kube.StatusWatcherStrategy
		case "legacy":
			wait = kube.LegacyStrategy
		}
	}
	cfg, err := helmConfig(ctx, c, t, io.Discard, ns)
	if err != nil {
		return err
	}
	if c.Name() == "helm uninstall" {
		u := action.NewUninstall(cfg)
		u.KeepHistory, u.DryRun, u.Timeout, u.WaitStrategy = c.Has("keep-history"), dry, timeout, wait
		u.DisableHooks = c.Has("no-hooks")
		res, err := u.Run(name)
		// An application whose install never made a release, or whose
		// release is gone, is removed by forgetting its record (HA-08).
		if errors.Is(err, driver.ErrReleaseNotFound) && !dry && t.Apps != nil {
			if _, _, gerr := t.Apps.Get(ctx, t.Cluster, ns, name); gerr == nil {
				// The record goes through the console's account: only someone
				// who may remove applications there removes it (HA-02).
				if !t.mayForget {
					return fmt.Errorf("there is no release %q; removing the application's record needs an Admin or SuperAdmin whom Kubernetes lets manage applications in %s", name, ns)
				}
				if derr := t.Apps.Delete(ctx, t.Cluster, ns, name); derr != nil {
					return fmt.Errorf("there is no release %q, and the application's record was not removed: %w", name, derr)
				}
				fmt.Fprintf(out, "there is no release %q: the application's record was removed\n", name)
				return nil
			}
		}
		if err != nil {
			return err
		}
		if dry {
			fmt.Fprintf(out, "DRY RUN: release %q would be uninstalled\n", name)
			return nil
		}
		if res != nil && res.Info != "" {
			fmt.Fprintln(out, res.Info)
		}
		fmt.Fprintf(out, "release %q uninstalled\n", name)
		if t.Apps != nil {
			if err := t.Apps.Delete(ctx, t.Cluster, ns, name); err != nil {
				fmt.Fprintf(out, "# watson: the application's record was not removed: %v\n", err)
			}
		}
		return nil
	}

	if !dry && t.pin != nil && t.pin.commit == "" {
		return errors.New("this card could not settle on a commit, so nothing was deployed: send the command again for a fresh card")
	}
	a, err := loadAppChart(ctx, c, t, ns, name)
	if err != nil {
		return err
	}
	ch, err := a.load()
	if err != nil {
		return err
	}
	// A template cannot be stopped once a deploy runs it, so a copy goes
	// through the limits first. Anything else it finds is left to the real
	// render, which has the cluster to ask.
	// A dry run renders in that process anyway.
	if check, err := a.load(); !dry && err == nil {
		if _, err := apps.Render(ctx, check, a.vals, name, ns, ""); errors.Is(err, apps.ErrRenderLimit) {
			return err
		}
	}
	funcs, _ := apps.RenderFuncs(ch)
	cfg.CustomTemplateFuncs = funcs
	vals := a.vals
	desc := "221B: " + a.src.String() + " (" + short(a.co.Commit) + ")"
	install := c.Name() == "helm install"
	replace := false
	if !install && c.Has("install") {
		// helm upgrade --install: an install when there is no release yet,
		// or only the history an uninstall --keep-history kept, which the
		// install replaces, as the helm CLI does.
		h := action.NewHistory(cfg)
		h.Max = 1
		versions, err := h.Run(name)
		if errors.Is(err, driver.ErrReleaseNotFound) {
			install = true
		} else if rels, verr := v1List(versions); err == nil && verr == nil {
			sort.Slice(rels, func(i, j int) bool { return rels[i].Version > rels[j].Version })
			if uninstalled(rels) {
				install, replace = true, true
			}
		}
	}
	if dry {
		return a.dryRun(ctx, cfg, out, ch, ns, name, install)
	}
	var rel *release.Release
	if install {
		i := action.NewInstall(cfg)
		i.ReleaseName, i.Namespace, i.CreateNamespace = name, ns, c.Has("create-namespace")
		i.Replace = replace
		i.Timeout, i.WaitStrategy, i.DisableHooks = timeout, wait, c.Has("no-hooks")
		i.WaitOptions = append(i.WaitOptions, kube.WithStatusComputeWorkers(4))
		// The API server validates what it is sent, and says what is wrong;
		// the SDK's own check needs the OpenAPI document, which the
		// simulator does not serve.
		i.DisableOpenAPIValidation = true
		// Objects are created and updated as the helm CLI did before
		// server-side apply, with "helm" as the field manager (helm.go), so
		// the CLI and the console can take over from each other; an
		// upgrade follows what the release used ("auto").
		i.ServerSideApply = false
		i.Description = desc
		r, err := apps.Install(ctx, i, ch, vals)
		if err != nil {
			return err
		}
		if rel, err = v1(r); err != nil {
			return err
		}
	} else {
		u := action.NewUpgrade(cfg)
		u.Namespace = ns
		u.Timeout, u.WaitStrategy, u.DisableHooks = timeout, wait, c.Has("no-hooks")
		u.WaitOptions = append(u.WaitOptions, kube.WithStatusComputeWorkers(4))
		u.DisableOpenAPIValidation = true
		u.MaxHistory, u.Description = 10, desc
		r, err := apps.Upgrade(ctx, cfg, u, name, ch, vals)
		if err != nil {
			return err
		}
		if rel, err = v1(r); err != nil {
			return err
		}
	}
	if err := (statusPrinter{rel: rel, showMetadata: true}).WriteTable(out); err != nil {
		return err
	}
	if t.Apps != nil {
		if err := a.saveDeploy(ctx, c, t, out, ns, name, ch.Metadata.Version); err != nil {
			fmt.Fprintf(out, "# watson: the application's record was not saved: %v\n", err)
		}
	}
	return nil
}

func short(commit string) string { return apps.ShortDigest(commit) }

// commitWord is what a card's pin names: a git commit, or a repository
// chart's archive by its digest.
func commitWord(commit string) string {
	if strings.HasPrefix(commit, "sha256:") {
		return "the chart archive"
	}
	return "commit"
}

// keptIn is where an application's chart is kept, for a refusal.
func keptIn(s apps.Source) string {
	if s.FromRepository() {
		return s.ChartRef()
	}
	return s.Repo
}

// appImpact is the card of an install, upgrade or uninstall: the chart
// and commit it would deploy, and the objects it creates, changes or
// deletes, from a render on the console (HA-07).
func appImpact(ctx context.Context, cs *clients, c *Command, t Target) (targets []string, guards []guard, impact []string) {
	ns := helmNamespace(c)
	name := c.Positionals[0]
	targets = []string{"release " + ns + "/" + name}
	read := func(ctx context.Context, cs *clients) ([]*release.Release, error) {
		d := driver.NewSecrets(cs.cs.CoreV1().Secrets(ns))
		res, err := d.Query(map[string]string{"name": name, "owner": "helm"})
		if err != nil && !errors.Is(err, driver.ErrReleaseNotFound) {
			return nil, err
		}
		rels, err := v1List(res)
		if err != nil {
			return nil, err
		}
		if err := damaged(rels); err != nil {
			return nil, err
		}
		sort.Slice(rels, func(i, j int) bool { return rels[i].Version > rels[j].Version })
		return rels, nil
	}
	rels, relErr := read(ctx, cs)
	if relErr != nil && !apierrors.IsForbidden(relErr) {
		return targets, []guard{unreadable("release "+ns+"/"+name, relErr)}, []string{"Watson could not read the release: " + relErr.Error()}
	}
	if relErr != nil {
		impact = append(impact, couldNotRead("the release", relErr))
	}
	var cur *release.Release
	if len(rels) > 0 {
		cur = rels[0]
	}
	state := func(rels []*release.Release) string {
		if len(rels) == 0 {
			return "absent"
		}
		return digest(rels[0].Version, rels[0].Info.Status.String())
	}
	if relErr == nil {
		guards = append(guards, guard{what: "release " + ns + "/" + name, want: state(rels), read: func(ctx context.Context, cs *clients) (string, error) {
			rels, err := read(ctx, cs)
			if err != nil {
				return "", err
			}
			return state(rels), nil
		}})
	}

	if c.Name() == "helm uninstall" {
		if relErr != nil {
			return targets, guards, impact
		}
		if cur == nil {
			if t.Apps != nil {
				if _, _, err := t.Apps.Get(ctx, t.Cluster, ns, name); err == nil {
					return targets, guards, []string{fmt.Sprintf("There is no release %s in %s: the console forgets the application.", name, ns)}
				}
			}
			return targets, guards, []string{fmt.Sprintf("There is no release %s in %s: helm will refuse.", name, ns)}
		}
		objs := objectNames(cur.Manifest)
		impact = append(impact, fmt.Sprintf("Uninstalls release %s/%s (%s %s, revision %d): deletes %s: %s.", ns, name, chartName(cur.Chart), cur.Chart.Metadata.Version, cur.Version, plural(len(objs), "object", "objects"), listText(objs, 8)))
		if c.Has("keep-history") {
			impact = append(impact, "The release's history is kept: helm history still lists it.")
		} else {
			impact = append(impact, "The release's history is removed with it; the console forgets the application.")
		}
		return targets, guards, impact
	}

	failed := func(what string, err error) ([]string, []guard, []string) {
		err = fmt.Errorf("Watson could not %s the chart: %w", what, err)
		if t.pin != nil {
			t.pin.err = err
		}
		return targets, guards, append(impact, err.Error())
	}
	render := func(ch *chart.Chart, vals map[string]any) (apps.Rendered, error) {
		return apps.RenderRelease(ctx, ch, vals, apps.ReleaseOptions{Name: name, Namespace: ns, Alone: t.fetch == fetchKnown})
	}
	a, err := loadAppChart(ctx, c, t, ns, name)
	if err != nil {
		return failed("fetch", err)
	}
	ch, err := a.load()
	if err != nil {
		return failed("load", err)
	}
	a.pinTo(t.pin)
	r, err := render(ch, a.vals)
	if err != nil {
		return failed("render", err)
	}
	when := ""
	if !a.co.CommitDate.IsZero() {
		when = ", " + a.co.CommitDate.Format("Jan 2 2006")
	}
	from := fmt.Sprintf("%s at commit %s (%q%s)", a.src, short(a.co.Commit), a.co.CommitSubject, when)
	if a.src.FromRepository() {
		from = fmt.Sprintf("%s, archive %s%s", a.src, short(a.co.Commit), when)
	}
	install := c.Name() == "helm install" || (c.Has("install") && (cur == nil || uninstalled(rels)))
	switch {
	case relErr != nil:
		// What runs now is not known, so nothing is said about what changes.
		impact = append(impact, fmt.Sprintf("Deploys chart %s %s (app %s) from %s.", ch.Metadata.Name, ch.Metadata.Version, ch.Metadata.AppVersion, from))
	case install && cur != nil && c.Name() == "helm upgrade":
		objs := objectNames(r.Manifest)
		impact = append(impact, fmt.Sprintf("Release %s/%s was uninstalled with its history kept (revision %d): installs chart %s %s (app %s) from %s over it, as revision %d: creates %s: %s.", ns, name, cur.Version, ch.Metadata.Name, ch.Metadata.Version, ch.Metadata.AppVersion, from, cur.Version+1, plural(len(objs), "object", "objects"), listText(objs, 8)))
	case install && cur != nil:
		impact = append(impact, fmt.Sprintf("Release %s/%s exists already (revision %d): helm will refuse. Upgrade it instead.", ns, name, cur.Version))
	case install:
		objs := objectNames(r.Manifest)
		impact = append(impact, fmt.Sprintf("Installs chart %s %s (app %s) from %s: creates %s: %s.", ch.Metadata.Name, ch.Metadata.Version, ch.Metadata.AppVersion, from, plural(len(objs), "object", "objects"), listText(objs, 8)))
	case cur == nil:
		impact = append(impact, fmt.Sprintf("There is no release %s in %s: helm will refuse. Install it, or add --install.", name, ns))
	case strings.HasPrefix(cur.Info.Status.String(), "pending"):
		impact = append(impact, fmt.Sprintf("Release %s/%s is %s (revision %d): helm will refuse while another operation is in progress.", ns, name, cur.Info.Status, cur.Version))
	case upgradeBase(rels) == nil:
		impact = append(impact, fmt.Sprintf("Release %s/%s has no deployed revision to upgrade from (revision %d is %s): helm will refuse.", ns, name, cur.Version, cur.Info.Status))
	default:
		// Helm upgrades from the last deployed revision, not from a newer
		// one that failed: what it changes, deletes and resets is against
		// that one.
		base := upgradeBase(rels)
		vals := a.vals
		if len(vals) == 0 && len(base.Config) > 0 {
			// An upgrade given no values keeps the release's (Helm's
			// reuseValues): the card renders with them and removes none.
			vals = base.Config
			if again, err := a.load(); err == nil {
				if rr, err := render(again, vals); err == nil {
					r = rr
				}
			}
		}
		impact = append(impact, fmt.Sprintf("Upgrades release %s/%s from %s %s (revision %d, %s) to %s %s (app %s) from %s. Helm records it as revision %d.",
			ns, name, chartName(base.Chart), base.Chart.Metadata.Version, base.Version, base.Info.Status, ch.Metadata.Name, ch.Metadata.Version, ch.Metadata.AppVersion, from, cur.Version+1))
		if base != cur {
			impact = append(impact, fmt.Sprintf("The newest revision, %d, is %s: Helm upgrades from revision %d, the last deployed, and this card compares against it.", cur.Version, cur.Info.Status, base.Version))
		}
		if len(a.vals) == 0 && len(base.Config) > 0 {
			impact = append(impact, "The line gives no values, so Helm keeps the values the release has (helm get values).")
		}
		changed, added, removed := manifestDiff(base.Manifest, r.Manifest)
		if len(changed)+len(added)+len(removed) == 0 {
			impact = append(impact, "The objects are the same as deployed: Helm applies them again and records the new revision.")
		}
		if len(changed) > 0 {
			impact = append(impact, fmt.Sprintf("Changes %s: %s.", plural(len(changed), "object", "objects"), listText(changed, 6)))
		}
		if len(added) > 0 {
			impact = append(impact, fmt.Sprintf("Creates %s: %s.", plural(len(added), "object", "objects"), listText(added, 6)))
		}
		if len(removed) > 0 {
			impact = append(impact, fmt.Sprintf("Deletes %s: %s.", plural(len(removed), "object", "objects"), listText(removed, 6)))
		}
		// The release's values the deploy would remove or change: an
		// upgrade takes only the values it is given.
		gone, changedVals := apps.ValueChanges(base.Config, vals)
		impact = append(impact, valueImpact(gone, changedVals)...)
		if t.pin != nil {
			t.pin.removed = len(gone)
		}
	}
	if imgs := apps.Images(r.Manifest); len(imgs) > 0 {
		seen := map[string]bool{}
		var names []string
		for _, im := range imgs {
			if !seen[im.Image] {
				seen[im.Image] = true
				names = append(names, im.Image)
			}
		}
		impact = append(impact, fmt.Sprintf("Runs %s: %s.", plural(len(names), "image", "images"), listText(names, 6)))
	}
	return targets, guards, impact
}

// uninstalled says whether the newest revision is one an uninstall
// --keep-history kept: helm upgrade --install installs over it. rels are
// newest first.
func uninstalled(rels []*release.Release) bool {
	return len(rels) > 0 && rels[0].Info != nil && rels[0].Info.Status.String() == "uninstalled"
}

// upgradeBase is the revision Helm upgrades from (prepareUpgrade): the
// newest when it is deployed, else the last deployed one, else the newest
// when it failed or was superseded with none deployed; nil when there is
// none, and helm refuses. rels are newest first.
func upgradeBase(rels []*release.Release) *release.Release {
	if len(rels) == 0 {
		return nil
	}
	for _, r := range rels {
		if r.Info.Status.String() == "deployed" {
			return r
		}
	}
	if st := rels[0].Info.Status.String(); st == "failed" || st == "superseded" {
		return rels[0]
	}
	return nil
}

// objectNames lists a manifest's objects as "Kind name".
func objectNames(manifest string) []string {
	changed, added, _ := manifestDiff("", manifest)
	return append(changed, added...)
}

// RenderUpgrade renders what an upgrade of the release from the chart
// would apply (HA-17): the release's revision and values are read as the
// person, the cluster's version and APIs are the real ones, and the chart
// renders on the console, in a process of its own, where lookup finds
// nothing, so what it shows is what the chart and its values say.
func (s *Service) RenderUpgrade(ctx context.Context, cl Cluster, who Who, ns, name string, ch *chart.Chart, vals map[string]any) (string, error) {
	t := Target{Config: cl.Config, Person: who.Person, Cluster: cl.ID, Apps: s.opts.Apps, Repos: s.opts.Repos, Credentials: s.opts.Credentials}
	d, err := s.disc.For(cl.ID, cl.Config)
	if err != nil {
		return "", err
	}
	t.Discovery = d
	cfg, err := helmConfig(ctx, &Command{Namespace: ns}, t, io.Discard, ns)
	if err != nil {
		return "", err
	}
	o, err := upgradeOptions(cfg, ns, name)
	if err != nil {
		return "", err
	}
	r, err := apps.RenderRelease(ctx, ch, vals, o)
	return r.Manifest, err
}
