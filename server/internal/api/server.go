// Package api serves the browser app, the JSON API and the live event
// stream, plus health and metrics endpoints.
package api

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"reflect"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/access"
	"github.com/ucesys/221b/server/internal/acks"
	"github.com/ucesys/221b/server/internal/ai"
	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/credentials"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/earlywarnings"
	"github.com/ucesys/221b/server/internal/fixes"
	"github.com/ucesys/221b/server/internal/fleets"
	"github.com/ucesys/221b/server/internal/imagecheck"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/knowledge"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/learning"
	"github.com/ucesys/221b/server/internal/lessons"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/mail"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/nodes"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/sessions"
	"github.com/ucesys/221b/server/internal/settings"
	"github.com/ucesys/221b/server/internal/sherlock"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/twoperson"
	"github.com/ucesys/221b/server/internal/views"
	"github.com/ucesys/221b/server/internal/watson"
)

// Store is what the API reads rows from; *live.Store implements it.
type Store interface {
	Snapshot(views []string, f live.Filter) []byte
	Row(view, key string) ([]byte, bool)
	Subscribe(views []string, f live.Filter) (*live.Sub, []byte, error)
	SubscribeCounting(views []string, f live.Filter) (*live.Sub, []byte, error)
	Restart(*live.Sub) []byte
	Unsubscribe(*live.Sub)
	Stats() (views []live.ViewStats, subscribers int, recomputes uint64)
	Delays() live.Histogram
}

// Cluster is what the detail endpoints read; *kube.Cluster implements it.
// nil leaves them unserved.
type Cluster interface {
	views.Source
	PodUsageOf(namespace, name string) (nodes.Usage, bool)
	ObjectYAML(ctx context.Context, p kube.Person, k kube.Kind, namespace, name string) (string, error)
	// Endpoints reads one Endpoints object whole, live, as the person.
	Endpoints(ctx context.Context, p kube.Person, namespace, name string) (*corev1.Endpoints, error)
	Logs(ctx context.Context, p kube.Person, namespace, name string, o kube.LogOptions) (io.ReadCloser, error)
	CanI(ctx context.Context, p kube.Person, verb, group, resource, namespace string) (bool, error)
	CanIName(ctx context.Context, p kube.Person, verb, group, resource, namespace, name string) (bool, error)
	// Secret editing (Phase 10): live, as the person, never cached.
	GetSecret(ctx context.Context, p kube.Person, namespace, name string) (*corev1.Secret, error)
	// NewestRelease is the record of a release's newest revision.
	NewestRelease(ctx context.Context, p kube.Person, namespace, name string) (*corev1.Secret, error)
	// dry has Kubernetes try a write.
	UpdateSecret(ctx context.Context, p kube.Person, sec *corev1.Secret, dry bool) error
	CreateSecret(ctx context.Context, p kube.Person, sec *corev1.Secret, dry bool) error
	// CreateNamespace makes a namespace, as the person (Phase 10), or asks
	// what Kubernetes would say (dry).
	CreateNamespace(ctx context.Context, p kube.Person, name string, labels map[string]string, dry bool) error
	// ApplyMetricsRole makes the Role and RoleBinding a metrics source
	// needs, as the person (Phase 14, MX-02), or asks what Kubernetes
	// would say (dry).
	ApplyMetricsRole(ctx context.Context, p kube.Person, role *rbacv1.Role, binding *rbacv1.RoleBinding, dry bool) error
}

// Settings reads and changes the shared settings; *settings.Service
// implements it.
type Settings interface {
	Current() settings.State
	Update(ctx context.Context, s settings.Settings) (settings.State, error)
	// UpdateFleets replaces a cluster's fleets (P4-01).
	UpdateFleets(ctx context.Context, cluster string, list []fleets.Fleet) (settings.State, error)
	// AddFleet adds one to a cluster's fleets as they are (owner-57).
	AddFleet(ctx context.Context, cluster string, f fleets.Fleet, newID func(name string, there func(id string) bool) string) (settings.State, fleets.Fleet, error)
	// UpdateAcks changes a cluster's acknowledged alerts.
	UpdateAcks(ctx context.Context, cluster string, change func([]acks.Ack) []acks.Ack) (settings.State, error)
	// UpdateSherlock replaces Sherlock's settings (P5-05).
	UpdateSherlock(ctx context.Context, sh settings.Sherlock) (settings.State, error)
	// UpdateWatson replaces Watson's settings (P6-07).
	UpdateWatson(ctx context.Context, w settings.Watson) (settings.State, error)
}

// Auth gates requests by session and serves the sign-in endpoints;
// *auth.Service implements it. nil leaves everything open, as before
// Phase 3.
type Auth interface {
	// Gate returns the request with its session attached, or nil after
	// answering it (a 401, or the sign-in page).
	Gate(w http.ResponseWriter, r *http.Request) *http.Request
	Routes() []auth.Route
}

// SSHInfo is what the page is told about SSH (Phase 11, ADR-72);
// *nodessh.Service implements it.
type SSHInfo interface {
	Principal() string
	Fingerprint() string
	List(ctx context.Context, cluster string) ([]nodessh.Pairing, error)
}

// Clusters resolves connections (P3-09) and manages them (P3-05 to
// P3-08); *clusters.Manager implements it.
type Clusters interface {
	Lookup(id string) (*live.Store, clusters.Client, bool)
	// Conn is a connection as one read, for what may change its cluster:
	// its client, mode and fingerprint go together (owner-35).
	Conn(id string) (clusters.Conn, bool)
	List() []clusters.Summary
	Summary(id string) (clusters.Summary, bool)
	Add(ctx context.Context, d clusters.Draft) (clusters.Summary, error)
	Update(ctx context.Context, id string, d clusters.Draft) (clusters.Summary, error)
	// Held says whether an edit read at rowVersion may still be saved
	// (ErrConflict when not, DB-92); 0 holds to nothing.
	Held(ctx context.Context, id string, rowVersion int) error
	Remove(ctx context.Context, id string) error
	TestDraft(ctx context.Context, id string, d clusters.Draft) (clusters.TestResult, error)
	TestSaved(ctx context.Context, id, by string) (clusters.TestResult, error)
	// Sealed and Restore are the backup's: a credential with each secret
	// sealed for a backup (ADR-137), and a connection brought back with
	// one, opened or a placeholder.
	Sealed(ctx context.Context, id string, seal func(string) string) (clusters.Credential, error)
	Restore(ctx context.Context, spec clusters.Spec, cred clusters.Credential) (clusters.Summary, error)
}

// Options configure the HTTP handler.
type Options struct {
	// Store and Cluster are the local cluster's; Clusters, when set,
	// resolves every connection, the local one included.
	Store    Store
	Clusters Clusters
	// AlertHistory is the history of alerts (MX-35), which the alerts'
	// API answers from As of a moment; nil keeps none, and such a
	// question is refused. AlertHistoryDays says how many days it keeps.
	AlertHistory     AlertHistory
	AlertHistoryDays func(ctx context.Context) (int, error)
	// HomeWait is how long Home waits for what it reads (HM-11); 0 is the
	// built-in 3 seconds.
	HomeWait time.Duration
	Auth     Auth
	// Audit records the settings changes; nil records nothing.
	Audit *audit.Log
	// Anomalies are the early warnings Lestrade raised (Phase 14 M2,
	// anomalies.go); nil keeps none.
	Anomalies Anomalies
	// Timeline is Observability › Timeline (Phase 14 M3, timeline.go);
	// nil serves none.
	Timeline *TimelineOptions
	// Observations are what Phase 14 M3 explains with: the anomalies and
	// trends, the profiles, the statistics, the timeline (anomalies.go,
	// metrictools.go).
	Observations Observations
	// SSH is the SSH tools' authority and pairings (Phase 11); nil leaves
	// the tools off.
	SSH SSHInfo
	// KV is the console's small key-value storage next to the settings
	// (Sherlock's spend, the Toolbox's session records, the audit log),
	// for the backup; nil backs none of it up.
	KV kv.Backend
	// Version is the console's version, written into a backup.
	Version string
	// Cluster serves the details of pods, services, releases, logs and YAML.
	Cluster Cluster
	// Settings serves /api/v1/settings; nil leaves the path unserved.
	Settings Settings
	// Options is every option of the console; nil leaves All options out.
	// GeneralOptions is the group of the general ones, its defaults those
	// the console started with; nil is settings.GeneralOptions.
	Options        *options.Registry
	GeneralOptions *options.Group
	// Sherlock answers questions (Phase 5); nil leaves it out.
	Sherlock *sherlock.Service
	// SherlockKeys holds the Claude API key.
	SherlockKeys *sherlock.Keys
	// AI is the agents (Phase 12): providers, agents, their instructions,
	// tests and pilots; nil leaves Administration › AI out.
	AI *ai.Service
	// Watson runs kubectl and helm commands (Phase 6); nil leaves it out.
	Watson *watson.Service
	// WatsonLocalWrite allows changes in the one cluster of a console
	// without connections (tests).
	WatsonLocalWrite bool
	// Ready reports whether the cluster has been listed; it drives /readyz.
	Ready func() bool
	// UI serves the browser app.
	UI http.Handler
	// Gauges adds cluster figures to /metrics.
	Gauges func() []Gauge
	// Database says how the database is (Phase 13); nil for a console that
	// keeps its records in ConfigMaps.
	Database func() DatabaseState
	// OnNotice calls fn when the database says that something of a topic
	// changed (db.DB.Subscribe); nil for a console with no database.
	OnNotice func(topic string, fn func())
	Logger   *slog.Logger
	// MaxStreams caps concurrent event streams.
	MaxStreams int
	// Leader, with several replicas, says whether this one reads the
	// clusters and runs Sherlock and Watson; the others forward every
	// data request to it (P7-02, ADR-70). nil is a single replica.
	Leader Leader
	// Active says whether this replica reads the clusters now (ADR-70):
	// the role checks run only while it does. nil: always.
	Active func() bool
	// Standby says whether this replica is a cold standby, holding no
	// watches (ADR-70): it is ready as soon as it knows the leader, since
	// it forwards everything to it. nil: never.
	Standby func() bool
	// Proxies are the proxies whose X-Forwarded-For is believed.
	Proxies auth.Proxies
	// ProxyWatch notices forwarding headers from anyone else (SEC-30); nil
	// takes the sign-in's, so that /api/v1/me can tell a SuperAdmin.
	ProxyWatch *auth.ProxyWatch
	// ProxyToken is shared by the replicas: a forwarded request carries it,
	// and only then is its client address believed.
	ProxyToken string
	// SherlockDefaultURL is the Claude API's address when the settings name
	// no provider; SherlockProviderLocked keeps the settings from changing
	// the provider (the chart's sherlock.lockProvider).
	SherlockDefaultURL     string
	SherlockProviderLocked bool
	// SherlockDefaultProvider is the provider when the settings name none
	// (the chart's sherlock.provider), and the only one when locked.
	SherlockDefaultProvider sherlock.Provider
	// Heartbeat is how often an idle event stream sends a comment, so
	// proxies do not close it.
	Heartbeat time.Duration
	// AllowedHosts are the host names the server answers to, besides
	// localhost and IP addresses. Any other Host is refused, so a web page
	// cannot reach the console through DNS rebinding while a port-forward
	// is open.
	AllowedHosts []string
	// MaxLogs caps concurrent log streams.
	MaxLogs int
	Now     func() time.Time
	// HTTPSRedirect sends plain-HTTP requests (by X-Forwarded-Proto) to
	// HTTPS, for a TLS-terminating Ingress (P3-11).
	HTTPSRedirect bool
	// Access keeps what each person may see in each cluster (P3-02); nil
	// shows everyone everything, as with sign-in off.
	Access *access.Cache
	// AccessRecheck is how often an open stream asks again whether its
	// person's access has changed (what the cache has forgotten).
	AccessRecheck time.Duration
	// Impersonation maps the signed-in person to the user and groups the
	// clusters know them as.
	Impersonation Impersonation
	// Roles configure the Roles and Permissions pages and the check of the
	// deployed roles (RB-36, RB-41 to RB-44).
	Roles RolesOptions
	// HideHelmSettings says whether the settings people see in Helm
	// values and notes are hidden from Sherlock and the agents
	// (sherlocktools.HideHelmOption), read for each request; nil hides them.
	HideHelmSettings func(ctx context.Context) bool
	// HideAppMetrics says whether the metric tools read only the
	// catalogue's metrics (sherlocktools.HideAppMetricsOption, MX-08),
	// read for each call; nil reads them all, as the option's default.
	HideAppMetrics func(ctx context.Context) bool
	// SecretsReveal lets an Admin or SuperAdmin see a Secret's values, one
	// key at a time and audited (Phase 10, secrets.reveal); off, values
	// are only ever written.
	SecretsReveal bool
	// Apps keeps the Helm applications (Phase 10); nil, or no Watson,
	// leaves the Helm1 page's routes out.
	Apps apps.Store
	// SelfRelease is the Helm release that runs this console: its panel
	// and its cards say so (asked November 17, 2026).
	SelfRelease apps.SelfRelease
	// ImageChecks looks for newer images than the releases run (HA-21,
	// ADR-154); nil leaves the check out.
	ImageChecks *imagecheck.Checker
	// --- Helm repositories (Phase 12, wave 5) ---
	// Repos are the chart repositories and OCI registries applications
	// install from besides git (HR-01); nil is git alone.
	Repos *apps.Repos
	// Credentials are Administration › Credentials (0.12.1, CR-01): nil leaves
	// the page out, and applications fetch without one.
	Credentials *credentials.Service
	// Sessions runs the toolbox's sessions (Phase 9); nil, or no Watson,
	// leaves the toolbox out.
	Sessions *sessions.Manager
	// SessionRecords are the ended sessions' records, for the backup; nil
	// reads them from KV, where they were before Phase 13.
	SessionRecords sessions.Archive
	// Automation runs scripts on nodes, and AutomationStore keeps them
	// (Phase 11 part 2, ADR-73); nil leaves Automation out.
	Automation      *automation.Engine
	AutomationStore *automation.Store
	// TwoPerson keeps what waits for a second SuperAdmin: a cluster taken
	// off production, a local user made a SuperAdmin. Nil applies at once.
	TwoPerson *twoperson.Store
	// Hosts keeps the machines outside Kubernetes that Automation reaches
	// by SSH (Phase 12); nil, or no Automation, leaves them out.
	Hosts HostsService
	// Backup holds the parts of a backup (Phase 12, ADR-80): the console's
	// own are registered in it by New, the other packages' by themselves.
	// nil is a registry of the console's own parts only (tests).
	Backup *backup.Registry
	// BackupS3 runs the scheduled backups to S3 (ADR-81); nil leaves them
	// out of the Backup page.
	BackupS3 *backup.Scheduler
	// Issues is the issue service (Phase 12, docs/issues.md), served under
	// /api/issues/v1/, and IssueRoles who may report and who triage; nil
	// leaves it out.
	Issues     *issues.Service
	IssueRoles IssueRoles
	// --- Watson cards (Phase 12, ADR-99 to ADR-102) ---
	// Cards keeps the agents' proposals, served under /api/v1/aiops/;
	// CardRoles are the roles that may approve them (cases.approverRoles),
	// besides a SuperAdmin. nil leaves them out.
	Cards     *cards.Store
	CardRoles []roles.ID
	// --- Jobs (Phase 12) ---
	// Jobs runs the agents on their own and keeps their runs and findings
	// (JB-01); nil leaves AIOps › Jobs and Runs out.
	Jobs *jobs.Service
	// --- Findings, exceptions and RCAs (Phase 12) ---
	// Lessons keeps the accepted exceptions, served under
	// /api/v1/aiops/exceptions; nil leaves them out.
	Lessons *lessons.Service
	// Fixes keeps the fixes, served under /api/v1/aiops/fixes (wave 6g);
	// nil serves none.
	Fixes *fixes.Service
	// --- Knowledge (Phase 12) ---
	// Knowledge is Mycroft's knowledge, served under /api/v1/knowledge/;
	// nil leaves it out.
	Knowledge *knowledge.Service
	// --- Case work (Phase 12, CW-10) ---
	// Casework keeps the cases, served under /api/v1/aiops/cases; nil
	// leaves AIOps › Cases out.
	Casework *casework.Service
	// Mail is Settings › Email (EM-01), served under
	// /api/v1/settings/email; nil leaves it out.
	Mail *mail.Service
	// --- end of Watson cards.
	// --- Observability (Phase 14) ---
	// Metrics are the clusters' metrics sources and the clients that ask
	// them (MX-01, MX-03), served under /api/v1/admin/metrics/; nil leaves
	// them out.
	Metrics *metrics.Service
	// MetricsScoper narrows a metrics query to what the request's person
	// may see in a cluster (MX-06, promscope); nil: no query is sent, for
	// the client sends none that has not passed one.
	MetricsScoper func(r *http.Request, cluster string) (metrics.Scoper, error)
	// EarlyWarnings keeps the namespaces watched and reads which
	// signatures name which channels, for Administration › Observability ›
	// Early warnings (Phase 14 M2, MX-36); nil keeps none.
	EarlyWarnings earlywarnings.Repo
	// Profiles are what Lestrade watches on each cluster: the profiles
	// and the nightly passes (Phase 14 M3, MX-11, MX-36); nil keeps none.
	Profiles profiles.Reader
	// ProfileLimits reads the limits of the profiles' nightly pass
	// (profiles.OptionGroup; MX-43); nil is the built-in ones.
	ProfileLimits func(ctx context.Context) (profiles.Limits, error)
	// Signatures are the early-warning rules (Phase 14 M2, MX-17 to
	// MX-20), served under /api/v1/observability/signatures; nil leaves
	// them out.
	Signatures *signatures.Service
	// Learning is what the console learned from its completed cases (Phase
	// 14 M4, MX-29 to MX-31); nil names no similar case and no limit that
	// is reached in more than a day.
	Learning *learning.Service
}

// Impersonation says how a person's name and groups are given to the API
// servers: with the prefixes their OIDC configuration adds
// (--oidc-username-prefix, --oidc-groups-prefix), so RBAC written for the
// people matches the console's reads for them.
type Impersonation struct {
	UserPrefix  string
	GroupPrefix string
}

// personOf is the person a session is, as the clusters know them.
func (i Impersonation) personOf(u auth.User) kube.Person {
	if u.Username == "" {
		return kube.Person{}
	}
	// The sign-in works out the name and groups the clusters get, with the
	// prefixes of where the person comes from, and only the groups the
	// chart lists (RB-15, RB-37); nothing is added or prefixed again here.
	if u.KubeName != "" {
		p := kube.Person{User: u.KubeName, Groups: append([]string(nil), u.KubeGroups...)}
		if !slices.Contains(p.Groups, "system:authenticated") {
			p.Groups = append(p.Groups, "system:authenticated")
		}
		return p
	}
	p := kube.Person{User: i.UserPrefix + u.Username}
	authenticated := false
	for _, g := range u.Groups {
		if strings.HasPrefix(g, "system:") {
			p.Groups = append(p.Groups, g)
			authenticated = authenticated || g == "system:authenticated"
		} else {
			p.Groups = append(p.Groups, i.GroupPrefix+g)
		}
	}
	// Every signed-in user carries system:authenticated in Kubernetes, and
	// RBAC bound to it (the discovery role, say) must apply to them.
	if !authenticated {
		p.Groups = append(p.Groups, "system:authenticated")
	}
	return p
}

// Gauge is one value on the metrics endpoint.
type Gauge struct {
	Name, Help string
	// Labels, when set, go between the braces: `view="nodes"`.
	Labels  string
	Value   float64
	Counter bool
}

// Server is the HTTP handler.
type Server struct {
	opts         Options
	mux          *http.ServeMux
	streams      atomic.Int64
	logs         atomic.Int64
	allowedHosts map[string]bool

	reqMu sync.Mutex
	reqs  map[reqKey]uint64
	// quiet are the routes that failed for the database being away (DB-15).
	quiet map[string]*db.Quiet
	// waits tells the open pages that what waits for approval changed (IN-13).
	waits *waitFeed
	// expiring keeps the run requests' expiry, asked at every page of the
	// home, quiet while the database is away (the eleventh cluster test's F1).
	expiring db.Quiet

	// leaderChecks is how often a forwarded stream checks the leader.
	leaderChecks time.Duration
	// patterns are the mux's, for the test that every route is either
	// forwarded or listed as local (ADR-70).
	patterns  []string
	endpoints []Endpoint
	// roleCheck asks RunRoleChecks for a check now.
	roleCheck chan struct{}

	// drifts keeps the applications' drift checks (HA-09), by cluster,
	// release and person, for two minutes.
	drifts sync.Map
	// toolCache keeps what people may use where (TB-05); owners the
	// sign-in checks of people who asked for sessions.
	toolCache toolCache
	owners    sync.Map

	// backups holds the parts of a backup (Options.Backup).
	backups *backup.Registry
	// setup is Getting started's (Phase 12).
	setup setupState
	// monitoring is Install monitoring's (Phase 14): its cards.
	monitoring monitoringState
	// star is the star banner's (CU-21).
	star starState
	// days keeps the changes of the last day that Home read (HM-20).
	days homeDays
}

type reqKey struct {
	route string
	code  int
}

// New builds the handler.
func New(o Options) *Server {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.MaxStreams <= 0 {
		o.MaxStreams = 200
	}
	if o.AccessRecheck <= 0 {
		o.AccessRecheck = 30 * time.Second
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = 15 * time.Second
	}
	if o.Ready == nil {
		o.Ready = func() bool { return true }
	}
	if o.UI == nil {
		o.UI = http.NotFoundHandler()
	}
	if o.MaxLogs <= 0 {
		o.MaxLogs = 50
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Roles.Monitor == nil {
		o.Roles.Monitor = &roles.Monitor{}
	}
	if o.ProxyWatch == nil {
		if a, ok := o.Auth.(interface{ ProxyWatch() *auth.ProxyWatch }); ok {
			o.ProxyWatch = a.ProxyWatch()
		}
	}
	if o.ProxyWatch == nil {
		o.ProxyWatch = auth.NewProxyWatch(o.Logger, o.Now)
	}
	s := &Server{opts: o, mux: http.NewServeMux(), reqs: map[reqKey]uint64{}, allowedHosts: map[string]bool{}, leaderChecks: leaderChecks, roleCheck: make(chan struct{}, 1)}
	s.waits = s.newWaitFeed()
	s.useRules()
	s.addSharedOptions(cmp.Or(o.GeneralOptions, settings.GeneralOptions))
	if s.backups = o.Backup; s.backups == nil {
		s.backups = backup.NewRegistry()
	}
	for _, h := range o.AllowedHosts {
		if h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), "."); h != "" {
			s.allowedHosts[h] = true
		}
	}
	// Every data path exists for the local cluster as /api/v1/<path> and
	// for any connection as /api/v1/clusters/{cluster}/<path> (P3-09).
	s.data("snapshot", "snapshot", s.snapshot)
	s.data("nodes/{name}", "node", s.node)
	s.data("nodes/{name}/kubelet", "node-kubelet", s.nodeKubelet)
	s.data("events", "events", s.events)
	// The alerts of a cluster, now or As of a moment, and of every cluster
	// the person may see (MX-35).
	s.data("alerts", "alerts", s.getAlerts)
	s.handle("GET /api/v1/observability/alerts", "alerts-all", s.getAllAlerts)
	s.anomaliesRoutes() // Observability › Anomalies (Phase 14 M2)
	s.timelineRoutes()  // Observability › Timeline (Phase 14 M3)
	if o.Cluster != nil || o.Clusters != nil {
		s.data("pods/{namespace}/{name}", "pod", s.pod)
		s.data("pods/{namespace}/{name}/log", "pod-log", s.podLog)
		s.data("services/{namespace}/{name}", "service", s.service)
		s.data("helm/{namespace}/{name}", "release", s.release)
		if o.ImageChecks != nil {
			s.data("helm/newer-images", "release-newer-images", s.getNewerImages)
		}
		s.data("objects/{kind}/{namespace}/{name}", "object", s.object)
		s.data("yaml/{kind}/{name}", "yaml", s.yaml)
		s.data("yaml/{kind}/{namespace}/{name}", "yaml", s.yaml)
		s.data("netcheck", "netcheck", s.netCheck)
		// The open row of Policies, whole (check-29).
		s.data("policies/ns/{name}", "policy", s.policy)
		s.data("policies/{kind}/{namespace}/{name}", "policy", s.policy)
		// The Storage tab's scope and drawers (ST-13, ST-20).
		s.data("storage", "storage", s.storageScope)
		s.data("storage/claims/{namespace}/{name}", "storage-claim", s.storageClaim)
		s.data("storage/volumes/{name}", "storage-volume", s.storageVolume)
	}
	if o.Clusters != nil {
		s.handle("GET /api/v1/clusters", "clusters", s.listClusters)
		s.handle("GET /api/v1/home", "home", s.home)
		s.handle("GET /api/v1/home/day", "home", s.getHomeDay)
		s.handle("POST /api/v1/clusters", "cluster-add", s.addCluster)
		s.handle("POST /api/v1/clusters/test", "cluster-test", s.testClusterDraft)
		s.handle("GET /api/v1/clusters/{cluster}", "cluster", s.getCluster)
		s.handle("PUT /api/v1/clusters/{cluster}", "cluster-update", s.updateCluster)
		s.handle("DELETE /api/v1/clusters/{cluster}", "cluster-remove", s.removeCluster)
		s.handle("POST /api/v1/clusters/{cluster}/test", "cluster-test", s.testCluster)
	}
	// --- Star 221B on GitHub (CU-21): a banner for every SuperAdmin.
	s.handle("GET /api/v1/star-prompt", "star-prompt", s.getStarPrompt)
	s.handle("POST /api/v1/star-prompt/never", "star-prompt-never", s.postStarNever)
	if o.Settings != nil {
		s.handle("GET /api/v1/settings", "settings", s.getSettings)
		s.handle("PUT /api/v1/settings", "settings-update", s.putSettings)
		// --- Show costs (Phase 12, wave 6c, CF-40).
		if s.opts.Options != nil {
			s.optionsRoutes()
		}
		s.handle("GET /api/v1/settings/ui", "settings-ui", s.getUISettings)
		s.handle("PUT /api/v1/settings/ui", "settings-ui-update", s.putUISettings)
		s.handle("PUT /api/v1/fleets", "fleets-update", s.putFleets)
		s.handle("POST /api/v1/alerts/ack", "alert-ack", s.postAck)
		s.handle("POST /api/v1/clusters/{cluster}/alerts/ack", "alert-ack", s.postAck)
		s.handle("PUT /api/v1/clusters/{cluster}/fleets", "fleets-update", s.putFleets)
		s.handle("POST /api/v1/fleets/copy", "fleets-copy", s.postFleetCopy)
		s.handle("POST /api/v1/clusters/{cluster}/fleets/copy", "fleets-copy", s.postFleetCopy)
	}
	if o.Sherlock != nil && o.Settings != nil {
		for _, base := range []string{"/api/v1/", "/api/v1/clusters/{cluster}/"} {
			s.handle("GET "+base+"sherlock", "sherlock", s.getSherlock)
			s.handle("GET "+base+"sherlock/events", "sherlock-events", s.sherlockEvents)
			s.handle("GET "+base+"sherlock/conversation", "sherlock-conversation", s.getSherlockConversation)
			s.handle("POST "+base+"sherlock/ask", "sherlock-ask", s.postSherlockAsk)
			s.handle("POST "+base+"sherlock/stop", "sherlock-stop", s.postSherlockStop)
			s.handle("POST "+base+"sherlock/new", "sherlock-new", s.postSherlockNew)
			s.handle("POST "+base+"sherlock/ui/{id}", "sherlock-ui", s.postSherlockUI)
		}
		// The charts of Sherlock's answers, read as the reader (Phase 14).
		s.sherlockChartRoutes()
		s.handle("GET /api/v1/sherlock/config", "sherlock-config", s.getSherlockConfig)
		s.handle("GET /api/v1/sherlock/prompt", "sherlock-prompt", s.getSherlockPrompt)
		s.handle("POST /api/v1/sherlock/test", "sherlock-test", s.postSherlockTest)
		s.handle("PUT /api/v1/sherlock/config", "sherlock-config-update", s.putSherlockConfig)
		s.handle("PUT /api/v1/sherlock/key", "sherlock-key", s.putSherlockKey)
		s.handle("DELETE /api/v1/sherlock/key", "sherlock-key", s.deleteSherlockKey)
	}
	// Phase 12: the AI agents.
	if o.AI != nil && o.Sherlock != nil && o.Settings != nil {
		s.aiRoutes()
	}
	if o.Watson != nil {
		s.watsonRoutes()
	}
	if (o.Sherlock != nil && o.Settings != nil) || o.Watson != nil {
		for _, base := range []string{"/api/v1/", "/api/v1/clusters/{cluster}/"} {
			s.handle("GET "+base+"assistants/events", "assistants-events", s.assistantsEvents)
		}
	}
	if o.Watson != nil && o.Apps != nil {
		s.appsRoutes()
		// --- Helm repositories (Phase 12, wave 5) ---
		if o.Repos != nil {
			s.helmReposRoutes()
		}
	}
	s.secretsRoutes()
	s.helmRevealRoutes()
	if o.Credentials != nil {
		s.credentialsRoutes()
		// What names a credential, for its Used by (CR-06).
		if o.Apps != nil {
			o.Credentials.Register(apps.CredentialUses(o.Apps))
		}
		if o.Repos != nil {
			o.Credentials.Register(o.Repos.CredentialUses)
		}
	}
	if o.Watson != nil && o.Sessions != nil {
		s.toolboxRoutes()
		o.Watson.SetSessionHooks(s.planSession, s.startSession)
	}
	if o.Watson != nil {
		o.Watson.SetReread(s.rereadWho)
		o.Watson.SetAppAccess(s.watsonAppAccess)
		o.Watson.SetRules(s.watsonRules)
		o.Watson.SetActionHooks(s.actionHooks())
	}
	if o.Automation != nil && o.AutomationStore != nil {
		s.automationRoutes()
		o.Automation.SetKube(automationKube{s})
		if o.Hosts != nil {
			s.hostsRoutes()
		}
	}
	if o.Issues != nil {
		s.issuesRoutes()
	}
	if o.Knowledge != nil {
		s.knowledgeRoutes()
	}
	// --- Jobs (Phase 12) ---
	if o.Jobs != nil {
		s.jobsRoutes()
	}
	// --- Findings, exceptions and RCAs (Phase 12) ---
	if o.Lessons != nil {
		s.lessonsRoutes()
	}
	// --- Fixes (Phase 12, wave 6g) ---
	if o.Fixes != nil {
		s.fixesRoutes()
	}
	// --- One search across the Library (Phase 12.1, KN-35) ---
	if o.Knowledge != nil || o.Issues != nil || o.Lessons != nil || o.Fixes != nil {
		s.mycroftSearchRoutes()
	}
	// --- Watson cards (Phase 12) ---
	if o.Cards != nil {
		s.cardsRoutes()
	}
	// --- Case work (Phase 12) ---
	if o.Casework != nil {
		s.caseworkRoutes()
		s.caseEvidenceRoutes() // a case's evidence snapshot (Phase 14 M3, MX-28)
	}
	if o.Mail != nil {
		s.mailRoutes()
	}
	// --- end of Watson cards.
	// --- Observability (Phase 14): the metrics sources.
	if o.Metrics != nil {
		s.metricSourcesRoutes()
		// The drawers' Metrics tabs (MX-09).
		s.metricChartsRoutes()
		s.monitoringRoutes()
		if o.Credentials != nil {
			o.Credentials.Register(s.metricCredentialUses)
		}
	}
	s.earlyWarningsRoutes() // Administration › Observability › Early warnings (M2, MX-36)
	if o.Signatures != nil {
		s.signaturesRoutes()
	}
	// --- Getting started (Phase 12): the checklist, and Sherlock's setup
	// skill reading it.
	s.setupRoutes()
	if o.AI != nil {
		o.AI.SetSetup(setupGuide{s})
	}
	// --- end of Getting started.
	s.rolesRoutes()
	s.auditRoutes()
	s.backupRoutes()
	s.twoPersonRoutes()
	if o.Auth != nil {
		for _, r := range o.Auth.Routes() {
			s.handle(r.Pattern, r.Name, r.Handler)
		}
	}
	s.handle("GET /api/", "api-unknown", s.apiNotFound)
	s.handle("GET /healthz", "healthz", s.healthz)
	s.handle("GET /readyz", "readyz", s.readyz)
	s.handle("GET /metrics", "metrics", s.metrics)
	s.handle("GET /api/v1/database", "database", s.getDatabase)
	s.handle("GET /", "ui", o.UI.ServeHTTP)
	return s
}

// Patterns are the routes registered, as the mux was given them ("GET
// /api/v1/home"; a service's own are one pattern each, its prefix): for
// the tests that ask every route something.
func (s *Server) Patterns() []string { return slices.Clone(s.patterns) }

// Endpoint is a route with the name it is registered under.
type Endpoint struct{ Pattern, Name string }

// Endpoints are all the routes, those a service registers under its own
// prefix among them: for the test that each one that changes something has
// its kind of approval (docs/approvals.md).
func (s *Server) Endpoints() []Endpoint { return slices.Clone(s.endpoints) }

// served adds the routes a service registers in its own handler.
func (s *Server) served(name string, h http.Handler) {
	if p, ok := h.(interface{ Patterns() []string }); ok {
		for _, pattern := range p.Patterns() {
			s.endpoints = append(s.endpoints, Endpoint{pattern, name})
		}
	}
}

func (s *Server) handle(pattern, route string, h http.HandlerFunc) {
	s.patterns = append(s.patterns, pattern)
	s.endpoints = append(s.endpoints, Endpoint{pattern, route})
	s.mux.Handle(pattern, s.observe(route, h))
}

// data registers a GET path for the local cluster and for any connection.
func (s *Server) data(path, route string, h http.HandlerFunc) {
	s.handle("GET /api/v1/"+path, route, h)
	s.handle("GET /api/v1/clusters/{cluster}/"+path, route, h)
}

// lookup finds the store and cluster a request is for: the {cluster} path
// value, or the local cluster without one. It answers 404 for an unknown
// connection and 503 for one whose watches are not running.
func (s *Server) lookup(w http.ResponseWriter, r *http.Request) (Store, Cluster, bool) {
	id := r.PathValue("cluster")
	if id == "" {
		id = clusters.LocalID
	}
	if s.opts.Clusters == nil {
		if id != clusters.LocalID || s.opts.Store == nil {
			jsonError(w, http.StatusNotFound, "no cluster "+strconv.Quote(id))
			return nil, nil, false
		}
		return s.opts.Store, s.opts.Cluster, true
	}
	st, client, ok := s.opts.Clusters.Lookup(id)
	if !ok {
		jsonError(w, http.StatusNotFound, "no cluster "+strconv.Quote(id))
		return nil, nil, false
	}
	cl, _ := client.(Cluster)
	if st == nil || cl == nil {
		jsonError(w, http.StatusServiceUnavailable, "the connection to "+strconv.Quote(id)+" is not running; see its cluster page")
		return nil, nil, false
	}
	return st, cl, true
}

// person is who the request is for, as the clusters know them: nobody
// with sign-in off, when the console reads as itself.
func (s *Server) person(r *http.Request) kube.Person {
	if s.opts.Auth == nil || s.opts.Access == nil {
		return kube.Person{}
	}
	sess, ok := auth.SessionFrom(r.Context())
	if !ok {
		return kube.Person{}
	}
	return s.opts.Impersonation.personOf(sess.User)
}

// clusterID is the connection a data request is for.
func clusterID(r *http.Request) string {
	if id := r.PathValue("cluster"); id != "" {
		return id
	}
	return clusters.LocalID
}

// access is what the request's person may see in the cluster; nil for
// nobody, who sees everything.
func (s *Server) access(r *http.Request, cl Cluster) *access.Access {
	p := s.person(r)
	if p.Nobody() {
		return nil
	}
	return s.opts.Access.For(clusterID(r), cl, p)
}

// rightsVersion counts the changes to what a person may see.
func rightsVersion(a *access.Access) uint64 {
	if a == nil {
		return 0
	}
	return a.Version()
}

// prepareTimeout bounds the reviews before a snapshot or a stream.
const prepareTimeout = 15 * time.Second

// prepare asks Kubernetes what the person may see of the views, if it
// has not been asked lately, and reports whether the answers changed.
func (s *Server) prepare(ctx context.Context, a *access.Access, cl Cluster, names []string) (bool, error) {
	if a == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, prepareTimeout)
	defer cancel()
	return a.PrepareViews(ctx, names, namespaceNames(cl))
}

// refresh asks again, for a page that stays open, about what the person
// may see of the views: also the answers past half their age, before they
// run out (access.Refresh). It is no error that one still standing could
// not be asked again; due says that some are still to be asked.
func (s *Server) refresh(ctx context.Context, a *access.Access, cl Cluster, names []string) (due bool, err error) {
	if a == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, prepareTimeout)
	defer cancel()
	return a.RefreshViews(ctx, names, namespaceNames(cl))
}

// spread is a period of about d, from three quarters of it to a quarter
// more, so that what many streams do every d is not done at once.
func spread(d time.Duration) time.Duration {
	return d*3/4 + rand.N(d/2+1)
}

// namespaceNames lists the namespaces in the cache.
func namespaceNames(cl Cluster) []string {
	objs := cl.Objects("namespaces", "")
	out := make([]string, 0, len(objs))
	for _, o := range objs {
		if m, ok := o.(metav1.Object); ok {
			out = append(out, m.GetName())
		}
	}
	return out
}

// mayList answers whether the person may list the resource in the
// namespace, as the detail endpoints need to know; 403 otherwise. The
// answer is taken from the stream's reviews when there is one, and asked
// for when there is not.
func (s *Server) mayList(w http.ResponseWriter, r *http.Request, cl Cluster, resource, namespace string) bool {
	a := s.access(r, cl)
	if a == nil {
		return true
	}
	pairs := []access.Pair{{Group: groupOf(resource), Resource: resource, Namespace: namespace}}
	if a.Stale(pairs) {
		ctx, cancel := context.WithTimeout(r.Context(), prepareTimeout)
		defer cancel()
		if _, err := a.Prepare(ctx, pairs, 0); err != nil {
			jsonError(w, http.StatusBadGateway, "asking Kubernetes what you may see failed: "+err.Error())
			return false
		}
	}
	if !a.Namespaced(resource, namespace) {
		jsonError(w, http.StatusForbidden, fmt.Sprintf("Kubernetes does not let you list %s in %s", resource, namespace))
		return false
	}
	return true
}

func groupOf(resource string) string {
	for _, k := range kube.Kinds {
		if k.Resource == resource {
			return k.Group
		}
	}
	return ""
}

// accessState is the "access" stream event: why nothing is shown, or
// that Kubernetes answers again ("").
func accessState(err error) map[string]string {
	if err == nil {
		return map[string]string{"error": ""}
	}
	msg := "Kubernetes could not be asked what you may see: " + err.Error() + "."
	if apierrors.IsForbidden(err) {
		msg += " The console's account needs create on subjectaccessreviews there."
	}
	return map[string]string{"error": msg}
}

// ServeHTTP adds security headers and recovers from panics.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.hostAllowed(r.Host) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusMisdirectedRequest)
		fmt.Fprintf(w, "221B does not answer to the host name %q. Open it as localhost or by IP address, or add the name to its allowed hosts.\n", r.Host)
		return
	}
	// A request another replica forwarded says whose it is (P7-02).
	r, forwarded := s.trustForwarded(r)
	if !forwarded {
		s.opts.ProxyWatch.Check(s.opts.Proxies, r)
		r = s.opts.Proxies.Resolve(r)
	}
	h := w.Header()
	for _, kv := range securityHeaders {
		h.Set(kv[0], kv[1])
	}
	defer func() {
		if v := recover(); v != nil {
			if v == http.ErrAbortHandler {
				panic(v)
			}
			s.opts.Logger.Error("handler panicked", "path", r.URL.Path, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
	}()
	if s.opts.HTTPSRedirect && !secureRequest(r) && r.Method == http.MethodGet && r.URL.Path != "/healthz" && r.URL.Path != "/readyz" {
		// Behind a proxy that terminates TLS, plain HTTP is sent to HTTPS (P3-11).
		u := *r.URL
		u.Scheme, u.Host = "https", r.Host
		http.Redirect(w, r, u.String(), http.StatusPermanentRedirect)
		return
	}
	// A port forward's CLI carries the forward's token, not a cookie
	// (TB-20), and so does a git host or bucket calling the knowledge
	// webhook (Phase 12); their handlers check it.
	if s.opts.Auth != nil && !IsTunnelPath(r.URL.Path) && !knowledge.HookPath(r.URL.Path) {
		if r = s.opts.Auth.Gate(w, r); r == nil {
			s.observeOnly("gate", http.StatusUnauthorized)
			return
		}
		if s.reporterOnly(w, r) {
			return
		}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions && strings.HasPrefix(r.URL.Path, "/api/") && !auth.SameSite(r) {
		// Every request that changes anything must come from the console's
		// own pages (X-06).
		jsonError(w, http.StatusForbidden, "this can only be done from the console itself")
		return
	}
	if s.forwardToLeader(w, r, forwarded) {
		return
	}
	// An option changed in the request says who changed it, and is refused
	// when they may not (options.Group).
	s.mux.ServeHTTP(w, r.WithContext(options.WithAuthor(r.Context(), s.author(r))))
}

// author is who a request is from, for the options it changes.
func (s *Server) author(r *http.Request) options.Author {
	who := whoOf(r)
	return options.Author{Subject: who.Subject, Email: who.Email, Name: who.Name, From: fromAddr(r), SuperAdmin: s.isSuperAdmin(r)}
}

// securityHeaders go on every answer.
var securityHeaders = [][2]string{
	{"Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"},
	{"X-Content-Type-Options", "nosniff"},
	{"X-Frame-Options", "DENY"},
	{"Referrer-Policy", "no-referrer"},
	{"Cross-Origin-Opener-Policy", "same-origin"},
	{"Cross-Origin-Resource-Policy", "same-origin"},
	{"Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()"},
}

// secureRequest says whether a request came over TLS, directly or through
// a proxy that says so.
func secureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// observeOnly counts a request the gate answered.
func (s *Server) observeOnly(route string, code int) {
	s.reqMu.Lock()
	s.reqs[reqKey{route, code}]++
	s.reqMu.Unlock()
}

// hostAllowed accepts localhost, *.localhost, IP addresses and the
// configured names. A DNS-rebinding page arrives with its own host name.
func (s *Server) hostAllowed(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	switch {
	case host == "", host == "localhost", strings.HasSuffix(host, ".localhost"):
		return true
	case net.ParseIP(host) != nil:
		return true
	}
	return s.allowedHosts[host]
}

// statusWriter notes the status a handler answers with. Whatever status a
// handler, the console's or a service's own, gave a failure, an answer
// that says the database is unavailable is a 503 (DB-15), so every page
// that needs the database says so the same way, and a browser can tell it
// from a fault of the request. Such an answer is known by its mark
// (db.MarkUnavailable), which an error writer that has the error sets
// (db.Refuse): the services' own do. A handler that passes only an
// error's text (jsonError) is still known by db.ErrUnavailable's own
// sentence in what it writes, for which an error's status is held until
// its text is written; the answer is then marked too, so that the
// browser app goes by the mark alone.
type statusWriter struct {
	http.ResponseWriter
	code int
	// held is an error's status not yet sent; asIs sends every status as
	// it is given (what the leader answered, which it has looked at).
	held, asIs bool
}

func (w *statusWriter) WriteHeader(code int) {
	if w.code != 0 {
		// A second header, as the server would log it.
		if !w.held {
			w.ResponseWriter.WriteHeader(code)
		}
		return
	}
	w.code = code
	if code >= http.StatusBadRequest && !w.asIs {
		if db.MarkedUnavailable(w.Header()) {
			// Marked by whoever had the error: a 503, whatever it was given.
			w.code = http.StatusServiceUnavailable
			w.ResponseWriter.WriteHeader(w.code)
			return
		}
		w.held = true
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	if w.held {
		if bytes.Contains(b, []byte(db.ErrUnavailable.Error())) {
			w.code = http.StatusServiceUnavailable
			db.MarkUnavailable(w.Header())
		}
		w.sendHeld()
	}
	return w.ResponseWriter.Write(b)
}

// sendHeld sends an error's status that was held for its text.
func (w *statusWriter) sendHeld() {
	if w.held {
		w.held = false
		w.ResponseWriter.WriteHeader(w.code)
	}
}

// Unwrap lets http.ResponseController reach Flush and deadlines.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) observe(route string, h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w}
		start := time.Now()
		r = watchAttempt(r)
		if !s.refusesReadOnly(sw, r) {
			h(sw, r)
		}
		sw.sendHeld()
		code := sw.code
		if code == 0 {
			code = http.StatusOK
		}
		s.recordAttempt(r, route, code)
		s.reqMu.Lock()
		s.reqs[reqKey{route, code}]++
		s.reqMu.Unlock()
		switch {
		case code == http.StatusServiceUnavailable && db.MarkedUnavailable(sw.Header()):
			// The database is away: each route says so once, and once when
			// it answers again (DB-15), not at every request.
			s.quietRoute(route, true).Failed(s.opts.Logger, "request failed", db.ErrUnavailable, "method", r.Method, "path", r.URL.Path, "code", code)
		case code >= 500:
			s.opts.Logger.Warn("request failed", "method", r.Method, "path", r.URL.Path, "code", code, "duration", time.Since(start))
		default:
			if q := s.quietRoute(route, false); q != nil {
				q.Worked(s.opts.Logger, "requests are answered again", "route", route)
			}
			s.opts.Logger.Debug("request", "method", r.Method, "path", r.URL.Path, "code", code, "duration", time.Since(start))
		}
	})
}

// quietRoute is a route's Quiet (DB-15), made with make on its first
// failure for the database being away; nil for a route that never had
// one.
func (s *Server) quietRoute(route string, make bool) *db.Quiet {
	s.reqMu.Lock()
	defer s.reqMu.Unlock()
	q := s.quiet[route]
	if q == nil && make {
		if s.quiet == nil {
			s.quiet = map[string]*db.Quiet{}
		}
		q = &db.Quiet{}
		s.quiet[route] = q
	}
	return q
}

// viewsOf reads the views a request asks for: ?views=nodes,pods. Without
// views= it is the nodes; with an empty one it is none, for a page that
// shows the cluster's state and no rows (check-29).
func viewsOf(r *http.Request) ([]string, error) {
	q := r.URL.Query().Get("views")
	if !r.URL.Query().Has("views") {
		return []string{live.ViewNodes}, nil
	}
	var out []string
	for _, v := range strings.Split(q, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	if len(out) > 8 {
		return nil, fmt.Errorf("at most 8 views per stream")
	}
	return out, live.ValidViews(out)
}

func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) {
	st, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	names, err := viewsOf(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	a := s.access(r, cl)
	if _, err := s.prepare(r.Context(), a, cl, names); err != nil {
		// Nothing is shown rather than everything; the stream says why.
		s.opts.Logger.Warn("asking what a person may see failed", "cluster", clusterID(r), "user", a.Person().User, "err", err)
	}
	writeJSON(w, r, st.Snapshot(names, filterOf(a)))
}

// filterOf is the access as the store takes it: a nil *Access must be a
// nil Filter, not an interface holding nil.
func filterOf(a *access.Access) live.Filter {
	if a == nil {
		return nil
	}
	return a
}

func (s *Server) node(w http.ResponseWriter, r *http.Request) {
	row, cl, ok := s.nodeRow(w, r)
	if !ok {
		return
	}
	writeJSON(w, r, live.Redact(live.ViewNodes, row, filterOf(s.access(r, cl))))
}

// nodeRow finds the node a request names, for a person who may list nodes.
func (s *Server) nodeRow(w http.ResponseWriter, r *http.Request) ([]byte, Cluster, bool) {
	st, cl, ok := s.lookup(w, r)
	if !ok {
		return nil, nil, false
	}
	if a := s.access(r, cl); a != nil {
		if _, err := s.prepare(r.Context(), a, cl, []string{live.ViewNodes}); err != nil {
			jsonError(w, http.StatusBadGateway, accessState(err)["error"])
			return nil, nil, false
		}
		if !a.Cluster("nodes") {
			jsonError(w, http.StatusForbidden, "Kubernetes does not let you list nodes")
			return nil, nil, false
		}
	}
	row, ok := st.Row(live.ViewNodes, r.PathValue("name"))
	if !ok {
		jsonError(w, http.StatusNotFound, "no node named "+strconv.Quote(r.PathValue("name")))
		return nil, nil, false
	}
	return row, cl, true
}

// kubeletReader is a cluster that can ask a kubelet how it is configured.
type kubeletReader interface {
	KubeletConfig(ctx context.Context, node string) (kube.KubeletConfig, error)
}

// nodeKubelet is what a node's kubelet is configured to keep from pods,
// read live for the node's details. The node's capacity and allocatable
// say how much; this says how, so a kubelet that cannot be read is a note
// and not an error.
func (s *Server) nodeKubelet(w http.ResponseWriter, r *http.Request) {
	_, cl, ok := s.nodeRow(w, r)
	if !ok {
		return
	}
	type answer struct {
		Config *kube.KubeletConfig `json:"config,omitempty"`
		Note   string              `json:"note,omitempty"`
	}
	reader, ok := cl.(kubeletReader)
	if !ok {
		answerJSON(w, r, answer{Note: "This connection cannot read its kubelets."})
		return
	}
	cfg, err := reader.KubeletConfig(r.Context(), r.PathValue("name"))
	if err != nil {
		answerJSON(w, r, answer{Note: err.Error()})
		return
	}
	answerJSON(w, r, answer{Config: &cfg})
}

func (s *Server) apiNotFound(w http.ResponseWriter, r *http.Request) {
	jsonError(w, http.StatusNotFound, "no such API path")
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	st := s.opts.Settings.Current()
	if !s.isSuperAdmin(r) {
		st = s.settingsFor(r, st)
	}
	b, _ := json.Marshal(st)
	writeJSON(w, r, b)
}

// settingsFor keeps the settings to what the request's person may have:
// never Sherlock's or Watson's, and of each cluster the fleets when they
// may list its nodes and the acknowledgements of the alerts they may see.
// A cluster that cannot be asked gives nothing.
func (s *Server) settingsFor(r *http.Request, st settings.State) settings.State {
	out := st.ForAnyone()
	ctx, cancel := context.WithTimeout(r.Context(), prepareTimeout)
	defer cancel()
	ids := map[string]bool{}
	for id := range st.Fleets {
		ids[id] = true
	}
	for id := range st.Acks {
		ids[id] = true
	}
	for id := range ids {
		pairs := []access.Pair{{Resource: "nodes"}}
		for _, a := range st.Acks[id] {
			if resource, ns, _ := live.Scope(live.ViewAlerts, a.Key); resource != "" {
				pairs = append(pairs, access.Pair{Group: groupOf(resource), Resource: resource, Namespace: ns})
			}
		}
		a := s.accessOn(ctx, r, id, pairs)
		if a == nil {
			continue
		}
		if list, ok := st.Fleets[id]; ok && a.Cluster("nodes") {
			if out.Fleets == nil {
				out.Fleets = map[string][]fleets.Fleet{}
			}
			out.Fleets[id] = list
		}
		for _, ack := range st.Acks[id] {
			if a.Allow(live.ViewAlerts, ack.Key) {
				if out.Acks == nil {
					out.Acks = map[string][]acks.Ack{}
				}
				out.Acks[id] = append(out.Acks[id], ack)
			}
		}
	}
	return out
}

// accessOn is what the request's person may see on the connection, with
// Kubernetes asked about the pairs; nil when it cannot be told.
func (s *Server) accessOn(ctx context.Context, r *http.Request, id string, pairs []access.Pair) *access.Access {
	var cl Cluster
	if s.opts.Clusters != nil {
		_, client, ok := s.opts.Clusters.Lookup(id)
		if !ok {
			return nil
		}
		cl, _ = client.(Cluster)
	} else if id == clusters.LocalID {
		cl = s.opts.Cluster
	}
	p := s.person(r)
	if cl == nil || p.Nobody() {
		return nil
	}
	a := s.opts.Access.For(id, cl, p)
	if a.Stale(pairs) {
		if _, err := a.Prepare(ctx, pairs, 0); err != nil {
			return nil
		}
	}
	return a
}

// maxSettingsBody bounds a settings update; the settings are a few fields.
const maxSettingsBody = 4096

// putSettings changes the shared settings, for admins (P3-03). It takes
// JSON only; ServeHTTP already refused requests another site made the
// browser send (X-06).
func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	sess, ok := auth.SessionFrom(r.Context())
	if s.opts.Auth != nil && (!ok || !sess.Admin) {
		jsonError(w, http.StatusForbidden, "only an administrator can change the settings")
		return
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send the settings as application/json")
		return
	}
	var in settings.Settings
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSettingsBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "the settings are not valid: "+err.Error())
		return
	}
	// Show costs is a SuperAdmin's, on its own route (CF-40).
	if in.HideCosts {
		jsonError(w, http.StatusBadRequest, "Show costs is changed in Administration › AI › Agents, by a SuperAdmin")
		return
	}
	// Sherlock's and Watson's settings change on their own routes, which
	// validate and audit them.
	if in.Sherlock != nil || in.Watson != nil {
		jsonError(w, http.StatusBadRequest, "Sherlock's and Watson's settings are not changed here: use their own pages")
		return
	}
	// Ask to star 221B on GitHub is no longer a setting (CU-21, 0.14.0):
	// every SuperAdmin is asked in a banner until they tick Never show
	// again. The stored value stays as it was, for a rollback to 0.13.2.
	if in.StarPrompt != nil {
		jsonError(w, http.StatusBadRequest, "starPrompt is no longer a setting: every SuperAdmin is asked to star 221B in a banner, until they tick Never show again")
		return
	}
	if err := in.Validate(); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	before := s.opts.Settings.Current().Settings
	st, err := s.opts.Settings.Update(r.Context(), in)
	if err != nil {
		s.opts.Logger.Warn("settings not saved", "err", err)
		jsonError(w, settingsStatus(err, http.StatusInternalServerError), "The settings were not saved: "+err.Error())
		return
	}
	s.opts.Logger.Info("settings changed from a browser", "refresh", st.Refresh(), "from", r.RemoteAddr, "user", sess.User.Username)
	detail := generalDetail(st)
	detail += changedByCluster("fleets", before.Fleets, st.Fleets) + changedByCluster("acknowledged alerts", before.Acks, st.Acks)
	s.record(r, audit.ActionSettings, "settings", detail)
	b, _ := json.Marshal(st)
	writeJSON(w, r, b)
}

// changedByCluster names, for the audit record, the clusters whose list
// changed and how long it was and is.
func changedByCluster[T any](what string, before, after map[string][]T) string {
	var ids []string
	for id, list := range after {
		if !reflect.DeepEqual(before[id], list) {
			ids = append(ids, id)
		}
	}
	for id := range before {
		if _, kept := after[id]; !kept {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := ""
	for _, id := range ids {
		out += fmt.Sprintf(", %s on %s: %d to %d", what, id, len(before[id]), len(after[id]))
	}
	return out
}

// settingsStatus is the status for a settings save that failed: 409 when
// a newer 221B saved them, which this one does not overwrite (P7-03).
func settingsStatus(err error, otherwise int) int {
	if errors.Is(err, settings.ErrNewer) {
		return http.StatusConflict
	}
	return otherwise
}

// record writes an audit event for the request's session, about the console
// itself.
func (s *Server) record(r *http.Request, action, target, detail string) {
	s.writeAudit(r, "", audit.OutcomeOK, action, target, detail)
}

// recordOn writes an audit event about the request's cluster, with how the
// attempt ended.
func (s *Server) recordOn(r *http.Request, outcome, action, target, detail string) {
	s.writeAudit(r, clusterID(r), outcome, action, target, detail)
}

func (s *Server) writeAudit(r *http.Request, cluster, outcome, action, target, detail string) {
	if s.opts.Audit == nil {
		return
	}
	recorded(r)
	sess, _ := auth.SessionFrom(r.Context())
	s.opts.Audit.Record(audit.Event{Action: action, Who: audit.Who{Subject: sess.User.Subject, Email: sess.User.Email, Name: sess.User.Name}, Cluster: cluster, Target: target, Detail: detail, Outcome: outcome, From: fromAddr(r)})
}

// refusedOr is how an attempt Kubernetes answered with err ended: denied
// when it refused the person, failed otherwise.
func refusedOr(err error) string {
	if apierrors.IsForbidden(err) {
		return audit.OutcomeDenied
	}
	return audit.OutcomeFailed
}

// fromAddr is the address a request came from, without the port.
func fromAddr(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, "ok\n")
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	// A cold standby serves nothing of its own: it is ready once it knows
	// where to forward (ADR-70).
	if s.opts.Standby != nil && s.opts.Standby() {
		if s.opts.Leader == nil || s.opts.Leader.LeaderAddr() == "" {
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, "waiting for a leader to forward to\n")
			return
		}
		io.WriteString(w, "ok\n")
		return
	}
	if !s.opts.Ready() {
		w.WriteHeader(http.StatusServiceUnavailable)
		io.WriteString(w, "waiting for the first list of nodes and pods\n")
		return
	}
	io.WriteString(w, "ok\n")
}

// events streams the rows of the views asked for (?views=nodes,pods) as
// Server-Sent Events: one "snapshot" event, then a "rows" event per change
// of a view, a "meta" event per change of the cluster details or settings
// and a "refresh" event per refresh tick. With ?count=alerts, how many
// alerts the person has comes with the snapshot and the meta events, in
// place of the alerts (check-29).
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	st, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	names, err := viewsOf(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	// What the person may see is asked before the stream opens, and again
	// as the answers age, so a change in their RBAC reaches them. When
	// Kubernetes cannot be asked (the API server is away, or the console's
	// account may not ask), nothing is shown and the stream says why.
	// A count of the alerts asks what the alerts do.
	counting := r.URL.Query().Get("count") == live.ViewAlerts
	asked := names
	if counting {
		asked = append(slices.Clone(names), live.ViewAlerts)
	}
	a := s.access(r, cl)
	_, prepareErr := s.prepare(r.Context(), a, cl, asked)
	if prepareErr != nil {
		s.opts.Logger.Warn("asking what a person may see failed", "cluster", clusterID(r), "user", a.Person().User, "err", prepareErr)
	}
	if n := s.streams.Add(1); n > int64(s.opts.MaxStreams) {
		s.streams.Add(-1)
		w.Header().Set("Retry-After", "10")
		jsonError(w, http.StatusServiceUnavailable, "too many open event streams")
		return
	}
	defer s.streams.Add(-1)

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	h.Set("Vary", "Accept-Encoding")
	var out io.Writer = w
	var gz *gzip.Writer
	if acceptsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		gz, _ = gzip.NewWriterLevel(w, gzip.BestSpeed)
		out = gz
		defer gz.Close()
	}
	flush := func() error {
		if gz != nil {
			if err := gz.Flush(); err != nil {
				return err
			}
		}
		return rc.Flush()
	}
	write := func(event string, data []byte) error {
		_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if _, err := fmt.Fprintf(out, "event: %s\ndata: ", event); err != nil {
			return err
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
		if _, err := io.WriteString(out, "\n\n"); err != nil {
			return err
		}
		return flush()
	}

	rights := rightsVersion(a)
	subscribe := st.Subscribe
	if counting {
		subscribe = st.SubscribeCounting
	}
	sub, snap, err := subscribe(names, filterOf(a))
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	defer st.Unsubscribe(sub)
	w.WriteHeader(http.StatusOK)
	if _, err := io.WriteString(out, "retry: 3000\n\n"); err != nil {
		return
	}
	accessEvent := func(err error) error {
		b, _ := json.Marshal(accessState(err))
		return write("access", b)
	}
	// Before the rows, so that the page does not take those the person may
	// not see yet for all there are.
	if prepareErr != nil {
		if err := accessEvent(prepareErr); err != nil {
			return
		}
	}
	if err := write("snapshot", snap); err != nil {
		return
	}
	// What waits for approval changed (waiting.go): the page reads its Inbox again.
	waits, unfollow := s.followWaits(r)
	defer unfollow()
	beat := time.NewTicker(s.opts.Heartbeat)
	defer beat.Stop()
	// The person's access is asked again before it runs out, or when
	// namespaces appear; a change sends a fresh snapshot. While Kubernetes
	// cannot be asked, it is tried again sooner. The questions are asked
	// beside the stream, which goes on sending rows meanwhile, and at times
	// spread apart, so that pages opened together do not all ask at once.
	var recheck <-chan time.Time
	var recheckTicker *time.Ticker
	period := s.opts.AccessRecheck
	if prepareErr != nil {
		period = min(period, 5*time.Second)
	}
	type recheckResult struct {
		due bool
		err error
	}
	rechecked := make(chan recheckResult, 1)
	checking := false
	recheckNow := func() {
		checking = true
		go func() {
			due, err := s.refresh(r.Context(), a, cl, asked)
			rechecked <- recheckResult{due, err}
		}()
	}
	if a != nil {
		recheckTicker = time.NewTicker(spread(period))
		defer recheckTicker.Stop()
		recheck = recheckTicker.C
		// Answers already past half their age, as when another page of the
		// person's has just closed, are asked again now, not a period later.
		if prepareErr == nil {
			recheckNow()
		}
	}
	// A replica that stops leading stops reading the clusters, and its
	// figures freeze: ending the stream makes the browser reopen it, which
	// reaches the new leader (ADR-70).
	var leading <-chan time.Time
	if s.opts.Leader != nil {
		t := time.NewTicker(s.leaderChecks)
		defer t.Stop()
		leading = t.C
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-leading:
			if !s.opts.Leader.IsLeader() {
				return
			}
		case <-beat.C:
			if !s.sessionStands(r) {
				return
			}
			// A connection replaced since (new credentials) has a new store:
			// ending the stream makes the browser reopen it there.
			if s.opts.Clusters != nil {
				if now, _, ok := s.opts.Clusters.Lookup(clusterID(r)); !ok || now != st {
					return
				}
			}
			_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if _, err := io.WriteString(out, ": ping\n\n"); err != nil {
				return
			}
			if err := flush(); err != nil {
				return
			}
		case <-waits:
			if err := write("waiting", []byte("{}")); err != nil {
				return
			}
		case <-recheck:
			if !checking {
				recheckNow()
			}
		case res := <-rechecked:
			checking = false
			err := res.err
			if (err == nil) != (prepareErr == nil) {
				// Kubernetes can be asked again, or no longer: the browser hears.
				if werr := accessEvent(err); werr != nil {
					return
				}
				period = s.opts.AccessRecheck
				if err != nil {
					period = min(period, 5*time.Second)
				}
			}
			// Answers left unasked are tried again soon, before they run out.
			next := period
			if res.due {
				next = min(next, 5*time.Second)
			}
			recheckTicker.Reset(spread(next))
			if err != nil && prepareErr == nil {
				s.opts.Logger.Warn("asking what a person may see failed", "cluster", clusterID(r), "user", a.Person().User, "err", err)
			}
			prepareErr = err
			// What changed may have been asked by another tab, or a drawer,
			// of the same person (check-21).
			if now := rightsVersion(a); now != rights {
				rights = now
				sub.Resync()
			}
		case <-sub.Wake():
			events, resync := sub.Take()
			if resync {
				if err := write("snapshot", st.Restart(sub)); err != nil {
					return
				}
				continue
			}
			for _, e := range events {
				if err := write(e.Name, e.Data); err != nil {
					return
				}
			}
		}
	}
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	var b strings.Builder
	viewStats, subs, recomputes := s.opts.Store.Stats()
	leads := 1.0
	if s.opts.Leader != nil && !s.opts.Leader.IsLeader() {
		leads = 0
	}
	gauges := []Gauge{
		// The leader reads the clusters (ADR-70): its figures are the
		// console's; a follower's view gauges are its own, mostly empty.
		{Name: "b221_leader", Help: "1 on the replica that reads the clusters and serves the data; 0 on one that forwards to it.", Value: leads},
		{Name: "b221_event_streams", Help: "Open browser event streams.", Value: float64(subs)},
		{Name: "b221_log_streams", Help: "Open pod log streams.", Value: float64(s.logs.Load())},
		{Name: "b221_recomputes_total", Help: "Times the rows were recomputed.", Value: float64(recomputes), Counter: true},
	}
	for _, v := range viewStats {
		labels := fmt.Sprintf("view=%q", v.Name)
		gauges = append(gauges,
			Gauge{Name: "b221_rows_version", Help: "Version of a view's rows; it increases with every published change.", Labels: labels, Value: float64(v.Version), Counter: true},
			Gauge{Name: "b221_rows", Help: "Rows held per view.", Labels: labels, Value: float64(v.Rows)},
			Gauge{Name: "b221_view_subscribers", Help: "Browsers showing each view.", Labels: labels, Value: float64(v.Subscribers)},
		)
	}
	if s.opts.Gauges != nil {
		gauges = append(gauges, s.opts.Gauges()...)
	}
	// The exposition format keeps every sample of a metric together, after
	// its one HELP and TYPE line, so labelled gauges are grouped by name in
	// the order their names first appear.
	var names []string
	families := map[string][]Gauge{}
	for _, g := range gauges {
		if _, ok := families[g.Name]; !ok {
			names = append(names, g.Name)
		}
		families[g.Name] = append(families[g.Name], g)
	}
	for _, name := range names {
		family := families[name]
		kind := "gauge"
		if family[0].Counter {
			kind = "counter"
		}
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, family[0].Help, name, kind)
		for _, g := range family {
			if g.Labels != "" {
				fmt.Fprintf(&b, "%s{%s} %s\n", name, g.Labels, strconv.FormatFloat(g.Value, 'f', -1, 64))
			} else {
				fmt.Fprintf(&b, "%s %s\n", name, strconv.FormatFloat(g.Value, 'f', -1, 64))
			}
		}
	}
	d := s.opts.Store.Delays()
	b.WriteString("# HELP b221_change_delay_seconds Time from a watch event reaching 221B to the change going out to browsers.\n# TYPE b221_change_delay_seconds histogram\n")
	for i, le := range live.DelayBuckets {
		fmt.Fprintf(&b, "b221_change_delay_seconds_bucket{le=\"%s\"} %d\n", strconv.FormatFloat(le, 'f', -1, 64), d.Counts[i])
	}
	n := d.Counts[len(live.DelayBuckets)]
	fmt.Fprintf(&b, "b221_change_delay_seconds_bucket{le=\"+Inf\"} %d\nb221_change_delay_seconds_sum %s\nb221_change_delay_seconds_count %d\n", n, strconv.FormatFloat(d.Sum, 'f', -1, 64), n)
	b.WriteString("# HELP b221_http_requests_total HTTP requests by route and status code.\n# TYPE b221_http_requests_total counter\n")
	s.reqMu.Lock()
	keys := make([]reqKey, 0, len(s.reqs))
	for k := range s.reqs {
		keys = append(keys, k)
	}
	s.reqMu.Unlock()
	sortKeys(keys)
	for _, k := range keys {
		s.reqMu.Lock()
		n := s.reqs[k]
		s.reqMu.Unlock()
		fmt.Fprintf(&b, "b221_http_requests_total{route=%q,code=\"%d\"} %d\n", k.route, k.code, n)
	}
	io.WriteString(w, b.String())
}

func sortKeys(keys []reqKey) {
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].route != keys[j].route {
			return keys[i].route < keys[j].route
		}
		return keys[i].code < keys[j].code
	})
}

// acceptsGzip reports whether the request accepts gzip with a quality
// above zero ("gzip", "gzip;q=0.8"; not "gzip;q=0").
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		fields := strings.Split(part, ";")
		if !strings.EqualFold(strings.TrimSpace(fields[0]), "gzip") {
			continue
		}
		q := 1.0
		for _, f := range fields[1:] {
			if k, v, ok := strings.Cut(strings.TrimSpace(f), "="); ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = parsed
				}
			}
		}
		return q > 0
	}
	return false
}

func writeJSON(w http.ResponseWriter, r *http.Request, body []byte) {
	writeJSONStatus(w, r, http.StatusOK, body)
}

// writeJSONStatus is writeJSON with another status. The status is sent
// after the headers are set: once it is, later headers are dropped, and a
// gzipped body without its Content-Encoding cannot be read.
func writeJSONStatus(w http.ResponseWriter, r *http.Request, code int, body []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("Vary", "Accept-Encoding")
	if len(body) > 1024 && acceptsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		w.WriteHeader(code)
		gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
		gz.Write(body)
		gz.Close()
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(code)
	w.Write(body)
}

func jsonError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	b, _ := json.Marshal(map[string]string{"error": msg})
	w.Write(append(b, '\n'))
}
