package clusters

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/nodes"
)

// LocalID is the connection of the cluster the console runs in, or was
// started against.
const LocalID = "local"

// Client is a connection's Kubernetes client as the manager sees it: a
// *kube.Cluster, or a fake in tests.
type Client interface {
	Info() kube.Info
	Counts() (nodeCount, podCount int, nodeEvents, podEvents uint64)
	RestConfig() *rest.Config
}

// Instance is one connection with its watches.
type Instance struct {
	Spec    Spec
	Cluster Client
	Store   *live.Store
	cancel  context.CancelFunc
	// startErr is why the connection could not even be prepared (a
	// kubeconfig that cannot be read); then Cluster and Store are nil.
	startErr string
	// tested is the latest test, for the cluster page: run here, or read
	// with the connection from a store that keeps it (TestKeeper).
	tested *LastTest
	// conn fingerprints what the instance connects with, so a sync
	// restarts it only when that changed.
	conn string
	// reading runs the watches and pollers as the replica's role says
	// (ADR-70); nil for a fake that is no Reader.
	reading *reading
}

// Options configure the manager.
type Options struct {
	Refresh        time.Duration
	HealthInterval time.Duration
	KubeletStats   bool
	SecretsRead    bool
	// Monitors watches the Prometheus Operator's monitors of each
	// connection (kube.Options.Monitors): the chart's metrics.enabled.
	Monitors bool
	Logger   *slog.Logger
	Now      func() time.Time
	// Activity says whether this replica reads the clusters (ADR-70); nil
	// reads always.
	Activity Activity
	// ReadTimeout bounds each read of the store a sync makes while it
	// holds the lock every edit takes; 0 is 10 seconds.
	ReadTimeout time.Duration
}

// Manager keeps every connection running: the local one the server was
// started with, and those added in the console (P3-09).
type Manager struct {
	store Store
	opts  Options
	log   *slog.Logger
	ctx   context.Context

	mu        sync.RWMutex
	instances map[string]*Instance
	// syncMu orders this replica's own changes with Sync, which applies
	// the other replicas' (P7-02); seen is each saved connection's
	// revision as last applied here.
	syncMu sync.Mutex
	seen   map[string]string
	// syncErr is the last sync error said in the log, to say it once.
	syncErr string
	// localRead says the local cluster's saved spec was read (or the store
	// said there is none): until then it stands under the installation's
	// name and environment, and is not edited (ErrLocalUnread).
	localRead bool
	// soon asks Run for a sync before its next tick (SyncSoon).
	soon chan struct{}
	// settings are the shared settings every store follows.
	settingsRefresh time.Duration
	settingsRaw     []byte
	// hosts are each cluster's hosts outside Kubernetes (Phase 12), as
	// last given: a connection started again has them at once, not at
	// the next read of them.
	hosts map[string][]nodes.Row
}

// New makes a manager over a store.
func New(store Store, o Options) *Manager {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Refresh <= 0 {
		o.Refresh = 3 * time.Second
	}
	if o.ReadTimeout <= 0 {
		o.ReadTimeout = 10 * time.Second
	}
	m := &Manager{store: store, opts: o, log: o.Logger, instances: map[string]*Instance{}, seen: map[string]string{}, ctx: context.Background(), soon: make(chan struct{}, 1)}
	if o.Activity != nil {
		o.Activity.OnChange(m.setActive)
	}
	return m
}

// setActive passes a change of role to every connection's reading.
func (m *Manager) setActive(active bool) {
	m.mu.RLock()
	rs := make([]*reading, 0, len(m.instances))
	for _, inst := range m.instances {
		if inst.reading != nil {
			rs = append(rs, inst.reading)
		}
	}
	m.mu.RUnlock()
	for _, r := range rs {
		r.set(active)
	}
}

// activeNow is the store's view of the role: nil Activity reads always.
func (m *Manager) activeNow() bool { return m.opts.Activity == nil || m.opts.Activity.Active() }

// Store is the connection store, for the API's tests.
func (m *Manager) Store() Store { return m.store }

// SetLocal registers the cluster the server was started with as the
// connection "local", with the watches main built; its spec can be edited
// (name, environment, description) but not its credentials.
func (m *Manager) SetLocal(ctx context.Context, spec Spec, cluster Client, store *live.Store) error {
	spec.ID, spec.Local = LocalID, true
	if spec.Mode == "" {
		spec.Mode = ModeRead
	}
	if spec.Env == "" {
		spec.Env = EnvOther
	}
	// What was saved for it (a name or description changed in the console)
	// wins. A store that cannot be read yet (the API server is still coming
	// up, the database is away) is not fatal: the local cluster never
	// needs it, the installation's name stands, and Sync takes the saved
	// one when the store answers.
	read := true
	if saved, _, err := m.store.Get(ctx, LocalID); err == nil {
		spec.Name, spec.Env, spec.Description, spec.Added, spec.Updated = saved.Name, saved.Env, saved.Description, saved.Added, saved.Updated
		// The version too: an edit of the local cluster is held to the
		// one it read, as any other connection's (DB-92).
		spec.Tested, spec.RowVersion = saved.Tested, saved.RowVersion
	} else if !errors.Is(err, ErrNotFound) {
		read = false
		m.log.Warn("the local connection's saved name could not be read; using the installation's until it can, and refusing its edits", "err", err)
	}
	if spec.Added.IsZero() {
		spec.Added = m.opts.Now().UTC()
	}
	inst := &Instance{Spec: spec, Cluster: cluster, Store: store, tested: spec.Tested}
	m.mu.Lock()
	// The local cluster's watches and pollers follow the role too; ctx
	// bounds them, as it does the server.
	if r, ok := cluster.(Reader); ok && store != nil {
		inst.reading = newReading(ctx, r, store, m.opts.Activity)
	}
	m.instances[LocalID] = inst
	m.localRead = read
	raw, refresh := m.settingsRaw, m.settingsRefresh
	m.mu.Unlock()
	if raw != nil && store != nil {
		store.SetSettings(refresh, raw)
	}
	return nil
}

// Start loads the saved connections and starts their watches. ctx bounds
// every connection's life. A store that cannot be read yet (the API
// server is still coming up) is tried again every few seconds in the
// background, so the console starts and the connections follow.
func (m *Manager) Start(ctx context.Context) error {
	m.ctx = ctx
	if err := m.load(ctx); err != nil {
		m.log.Warn("the saved connections could not be read; trying again", "err", err)
		go func() {
			t := time.NewTicker(10 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if err := m.load(ctx); err == nil {
						return
					}
				}
			}
		}()
	}
	return nil
}

// load starts every saved connection not running yet.
func (m *Manager) load(ctx context.Context) error {
	if err := m.Sync(ctx); err != nil {
		return err
	}
	m.mu.RLock()
	n := len(m.instances)
	m.mu.RUnlock()
	m.log.Info("connections loaded", "count", n, "storage", m.store.Kind())
	return nil
}

// Sync brings the running connections in line with the saved ones, so a
// connection added, changed or removed through another replica is here
// too (P7-02): a new one starts, one whose server or credentials changed
// restarts, one whose name, environment or mode changed keeps running
// with the new spec (Watson's two-person and read-only rules follow it),
// and one deleted stops. The local cluster's saved name and environment
// are read again too.
//
// A store that cannot be asked (the database or the API server is away)
// changes nothing here: every running connection keeps running with what
// it has, and Sync says so with an error. That holds for the whole list
// and for one connection of it: a connection that could not be read is
// read again at the next sync, where one that was read and cannot be
// used (a format this console does not know) is said once and left until
// it changes.
func (m *Manager) Sync(ctx context.Context) error {
	rctx, cancel := context.WithTimeout(ctx, m.opts.ReadTimeout)
	revs, err := m.store.Revisions(rctx)
	cancel()
	if err != nil {
		m.syncLocal(ctx)
		return err
	}
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	if _, saved := revs[LocalID]; !saved {
		m.mu.Lock()
		m.localRead = true
		m.mu.Unlock()
	}
	var notAsked []error
	// In order of id, so that what could not be read is said the same way
	// at every sync, and said once (Run).
	ids := make([]string, 0, len(revs))
	for id := range revs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		rev := revs[id]
		if m.seen[id] == rev {
			continue
		}
		// Each read is bounded: the lock it holds is every edit's.
		gctx, cancel := context.WithTimeout(ctx, m.opts.ReadTimeout)
		spec, cred, err := m.store.Get(gctx, id)
		cancel()
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil && !errors.Is(err, ErrUnreadable) {
			// Not marked as seen: marked, the connection would stay as it
			// is here, or not start at all, until someone changed it. Only
			// a record the store holds and this console cannot read is
			// left until it changes: every other error (the store away, a
			// statement timeout, a lock not granted, a Secret's 403 between
			// the list and the get) may be answered otherwise in a moment.
			notAsked = append(notAsked, fmt.Errorf("the connection %s could not be read: %w", id, err))
			continue
		}
		// Applied or not, this revision is not read again: an unreadable
		// record is said once, not every few seconds.
		m.seen[id] = rev
		if err != nil {
			m.log.Warn("connection not loaded", "cluster", id, "err", err)
			continue
		}
		if id == LocalID {
			m.applyLocal(spec)
			continue
		}
		m.mu.RLock()
		inst := m.instances[id]
		m.mu.RUnlock()
		switch {
		case inst == nil:
			m.start(spec, cred)
		case spec.Unsettled != "" && inst.Cluster != nil:
			// A save that did not finish (or has not yet): the connection
			// keeps running with the server and credential it has, which go
			// together, until the row and its Secret do again.
			m.log.Warn("connection left running as it was: its saved server and credential do not go together", "cluster", id, "why", spec.Unsettled)
		case inst.conn != connKey(spec, cred):
			m.log.Info("connection changed elsewhere; restarting it", "cluster", id)
			m.start(spec, cred)
		default:
			m.mu.Lock()
			inst.Spec = spec
			if spec.Tested != nil {
				inst.tested = spec.Tested
			}
			m.mu.Unlock()
		}
	}
	// Connections deleted elsewhere: only those seen saved before, so one
	// this replica has just added, which a list taken before its save
	// misses, stays.
	m.mu.Lock()
	for id, inst := range m.instances {
		if _, ok := revs[id]; ok || id == LocalID || inst.Spec.Local || m.seen[id] == "" {
			continue
		}
		if inst.cancel != nil {
			inst.cancel()
		}
		delete(m.instances, id)
		m.log.Info("connection removed elsewhere", "cluster", id)
	}
	m.mu.Unlock()
	for id := range m.seen {
		if _, ok := revs[id]; !ok {
			delete(m.seen, id)
		}
	}
	return errors.Join(notAsked...)
}

// NotAsked says whether err is a store that could not be asked, rather
// than a store that answered with something this console cannot use: the
// database away (db.ErrUnavailable), a time that ran out, or the API
// server not reached, overloaded or failing. Sync reads again whatever is
// not ErrUnreadable, these among them.
func NotAsked(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, db.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		return apierrors.IsServerTimeout(err) || apierrors.IsTimeout(err) || apierrors.IsServiceUnavailable(err) || apierrors.IsTooManyRequests(err) ||
			apierrors.IsInternalError(err) || apierrors.IsUnexpectedServerError(err)
	}
	// No answer at all: the connection was refused, reset or timed out.
	var netErr net.Error
	var urlErr *url.Error
	return errors.As(err, &netErr) || errors.As(err, &urlErr)
}

// SyncSoon asks Run for a sync now and not at its next tick: what the
// store calls when another replica says it saved or removed a connection
// (db.Subscribe). It never waits.
func (m *Manager) SyncSoon() {
	select {
	case m.soon <- struct{}{}:
	default:
	}
}

// syncLocal reads the local cluster's saved spec alone, when the list
// of every connection could not be read: its row needs no Secret, so a
// Secrets API that fails does not keep the installation's name and
// environment standing in for the saved ones.
func (m *Manager) syncLocal(ctx context.Context) {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	if _, ok := m.Get(LocalID); !ok {
		return
	}
	gctx, cancel := context.WithTimeout(ctx, m.opts.ReadTimeout)
	defer cancel()
	saved, _, err := m.store.Get(gctx, LocalID)
	switch {
	case err == nil:
		m.applyLocal(saved)
	case errors.Is(err, ErrNotFound):
		m.mu.Lock()
		m.localRead = true
		m.mu.Unlock()
	}
}

// applyLocal takes the local cluster's saved name, environment and
// description; its server, credentials and mode are the installation's.
func (m *Manager) applyLocal(saved Spec) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst := m.instances[LocalID]
	if inst == nil {
		return
	}
	m.localRead = true
	spec := inst.Spec
	spec.Name, spec.Env, spec.Description, spec.Added, spec.Updated = saved.Name, saved.Env, saved.Description, saved.Added, saved.Updated
	spec.RowVersion = saved.RowVersion
	inst.Spec = spec
	if saved.Tested != nil {
		inst.tested = saved.Tested
	}
}

// Run syncs with the saved connections every interval until ctx is done.
func (m *Manager) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.soon:
		}
		err := m.Sync(ctx)
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		if msg != m.syncErr {
			if err != nil {
				m.log.Warn("the saved connections could not be read; the running ones keep running", "err", err)
			} else {
				m.log.Info("the saved connections can be read again")
			}
			m.syncErr = msg
		}
	}
}

// connKey fingerprints what a connection connects with: the server, how
// its certificate is checked and the credential.
func connKey(spec Spec, cred Credential) string {
	b, _ := json.Marshal(struct {
		Server, CA, Auth string
		Cred             Credential
	}{spec.Server, spec.CA, spec.Auth, cred})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// start builds and runs an instance for a connection, replacing a running one.
func (m *Manager) start(spec Spec, cred Credential) *Instance {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old := m.instances[spec.ID]; old != nil && old.cancel != nil {
		old.cancel()
	}
	inst := &Instance{Spec: spec, conn: connKey(spec, cred), tested: spec.Tested}
	if spec.Unsettled != "" {
		inst.startErr = spec.Unsettled
		m.instances[spec.ID] = inst
		m.log.Warn("connection cannot start", "cluster", spec.ID, "err", spec.Unsettled)
		return inst
	}
	if cred.HasPlaceholder() {
		inst.startErr = "Its credential is not in the backup it was restored from: edit the connection and paste it again."
		m.instances[spec.ID] = inst
		return inst
	}
	cfg, err := RestConfig(spec, cred)
	if err != nil {
		inst.startErr = err.Error()
		m.instances[spec.ID] = inst
		m.log.Warn("connection cannot start", "cluster", spec.ID, "err", err)
		return inst
	}
	cluster, err := kube.New(cfg, kube.Options{
		Name:           spec.Name,
		Mode:           kube.ModeURL,
		HealthInterval: m.opts.HealthInterval,
		KubeletStats:   m.opts.KubeletStats,
		SecretsRead:    m.opts.SecretsRead,
		Monitors:       m.opts.Monitors,
		// Real API servers speak protobuf; simulators (plain HTTP) JSON only.
		Protobuf: strings.HasPrefix(spec.Server, "https://"),
		Logger:   m.log.With("cluster", spec.ID),
	})
	if err != nil {
		inst.startErr = err.Error()
		m.instances[spec.ID] = inst
		m.log.Warn("connection cannot start", "cluster", spec.ID, "err", err)
		return inst
	}
	store := live.New(cluster, live.Options{Refresh: m.opts.Refresh, Logger: m.log.With("cluster", spec.ID, "component", "store"), Now: m.opts.Now, Cluster: spec.ID, Active: m.activeNow})
	if m.settingsRaw != nil {
		store.SetSettings(m.settingsRefresh, m.settingsRaw)
	}
	if rows, ok := m.hosts[spec.ID]; ok {
		store.SetHosts(rows)
	}
	cluster.OnChange(store.Notify)
	ctx, cancel := context.WithCancel(m.ctx)
	inst.Cluster, inst.Store, inst.cancel = cluster, store, cancel
	// Watched and polled as the replica's role says (ADR-70).
	inst.reading = newReading(ctx, cluster, store, m.opts.Activity)
	m.instances[spec.ID] = inst
	m.log.Info("connection started", "cluster", spec.ID, "server", spec.Server, "auth", spec.Auth)
	return inst
}

// SetSettings passes the shared settings to every store, now and later.
func (m *Manager) SetSettings(refresh time.Duration, raw []byte) {
	m.mu.Lock()
	m.settingsRefresh, m.settingsRaw = refresh, raw
	stores := make([]*live.Store, 0, len(m.instances))
	for _, inst := range m.instances {
		if inst.Store != nil {
			stores = append(stores, inst.Store)
		}
	}
	m.mu.Unlock()
	for _, s := range stores {
		s.SetSettings(refresh, raw)
	}
}

// SetHosts gives a cluster's hosts outside Kubernetes (Phase 12) to its
// store, now and whenever the connection starts again.
func (m *Manager) SetHosts(id string, rows []nodes.Row) {
	m.mu.Lock()
	if m.hosts == nil {
		m.hosts = map[string][]nodes.Row{}
	}
	m.hosts[id] = rows
	var st *live.Store
	if inst := m.instances[id]; inst != nil {
		st = inst.Store
	}
	m.mu.Unlock()
	if st != nil {
		st.SetHosts(rows)
	}
}

// Get finds a running connection.
func (m *Manager) Get(id string) (*Instance, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.instances[id]
	return inst, ok
}

// Summary is a connection as the cluster menu and page show it: the spec
// and the state of its watches.
type Summary struct {
	Spec
	// State is connecting, connected, disconnected, or failed when the
	// connection could not even start.
	State   string    `json:"state"`
	Message string    `json:"message,omitempty"`
	Since   time.Time `json:"since,omitempty"`
	Version string    `json:"version,omitempty"`
	Nodes   int       `json:"nodes"`
	Pods    int       `json:"pods"`
	Synced  bool      `json:"synced"`
	// Expiring says the credential expires within a week, Expired that it
	// has (P3-07).
	Expiring bool `json:"expiring,omitempty"`
	Expired  bool `json:"expired,omitempty"`
	// LastTest is the latest connection test, when one ran, LastTested
	// when, and LastTestedBy who ran it. Kept with the connection, so a
	// restart does not lose it (DB-64).
	LastTest     *TestResult `json:"lastTest,omitempty"`
	LastTested   *time.Time  `json:"lastTested,omitempty"`
	LastTestedBy string      `json:"lastTestedBy,omitempty"`
	// EditVersion is the version of the connection's row this summary
	// shows (Spec.RowVersion), which an edit gives back (DB-92).
	EditVersion int `json:"rowVersion,omitempty"`
}

func (m *Manager) summarize(inst *Instance) Summary {
	s := Summary{Spec: inst.Spec, EditVersion: inst.Spec.RowVersion}
	now := m.opts.Now()
	if inst.Spec.Cred.Expires != nil {
		s.Expired = inst.Spec.Cred.Expires.Before(now)
		s.Expiring = !s.Expired && inst.Spec.Cred.Expires.Before(now.Add(7*24*time.Hour))
	}
	if inst.Cluster == nil {
		s.State, s.Message = "failed", inst.startErr
	} else {
		info := inst.Cluster.Info()
		s.State, s.Message, s.Since, s.Version, s.Synced = info.State, info.Message, info.Since, info.Version, info.Synced
		// Synced once the nodes, pods and namespaces are in the store: the
		// cluster says so a moment before, and a snapshot read then would
		// be empty. Other kinds may still be listed (Store.Complete).
		if inst.Store != nil {
			s.Synced = s.Synced && inst.Store.Synced()
		}
		s.Nodes, s.Pods, _, _ = inst.Cluster.Counts()
	}
	if t := inst.tested; t != nil {
		r, at := t.Result, t.At
		s.LastTest, s.LastTested, s.LastTestedBy = &r, &at, t.By
	}
	return s
}

// summaryOf summarizes an instance under the lock that TestSaved and
// Update write it under.
func (m *Manager) summaryOf(inst *Instance) Summary {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.summarize(inst)
}

// List summarizes every connection: the local one first, then by name.
func (m *Manager) List() []Summary {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Summary, 0, len(m.instances))
	for _, inst := range m.instances {
		out = append(out, m.summarize(inst))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Local != out[j].Local {
			return out[i].Local
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// Summary describes one connection.
func (m *Manager) Summary(id string) (Summary, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.instances[id]
	if !ok {
		return Summary{}, false
	}
	return m.summarize(inst), true
}

// Draft is what the editor sends: a spec with the credential fields it
// may carry. Credential fields are empty when the saved ones are kept.
type Draft struct {
	Spec
	Credential
	// EditVersion is the version of the connection the editor read
	// (Summary.EditVersion): the edit is saved only over it (DB-92). 0
	// holds to nothing, as before.
	EditVersion int `json:"rowVersion,omitempty"`
}

// nameTaken says whether another connection has the name.
func (m *Manager) nameTaken(name, except string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, inst := range m.instances {
		if id != except && strings.EqualFold(inst.Spec.Name, name) {
			return true
		}
	}
	return false
}

// prepare validates a draft and inspects its credential, returning the
// spec to save and the credential: nil when the saved one is kept as it
// is, so a save leaves the Secret alone (every key in it, and a token
// replaced by hand meanwhile); the credential to connect with is then
// origCred (connectsWith).
func (m *Manager) prepare(d Draft, orig *Spec, origCred Credential) (Spec, *Credential, error) {
	spec := d.Spec
	spec.RowVersion = d.EditVersion
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Description = strings.TrimSpace(spec.Description)
	spec.Server = strings.TrimSpace(spec.Server)
	now := m.opts.Now().UTC()
	if orig != nil {
		spec.ID, spec.Local, spec.Added = orig.ID, orig.Local, orig.Added
		if spec.Local {
			// The local cluster keeps its own connection; only how it is shown changes.
			// Whether Watson may change it is the installation's (localCluster.mode).
			spec.Server, spec.CA, spec.CAInfo, spec.Auth, spec.Cred, spec.Mode = orig.Server, orig.CA, orig.CAInfo, orig.Auth, orig.Cred, orig.Mode
		}
	} else {
		spec.ID = Slug(spec.Name)
		spec.Local = false
		spec.Added = now
		spec.RowVersion = 0
	}
	spec.Updated = now
	if err := ValidateSpec(spec); err != nil {
		return Spec{}, nil, err
	}
	except := ""
	if orig != nil {
		except = orig.ID
	}
	if m.nameTaken(spec.Name, except) {
		return Spec{}, nil, invalid("name", fmt.Sprintf("Another cluster is already called “%s”.", spec.Name))
	}
	if orig == nil {
		if reserved[spec.ID] {
			return Spec{}, nil, invalid("name", "That name is reserved; choose another.")
		}
		if _, ok := m.Get(spec.ID); ok {
			return Spec{}, nil, invalid("name", fmt.Sprintf("Another cluster already has the identifier “%s”; choose a name that differs in more than punctuation.", spec.ID))
		}
	}
	if spec.Local {
		return spec, nil, nil
	}

	// The credential: new when any of its fields is given or the method
	// changed; otherwise the saved one, which must exist.
	given := !d.Credential.Empty()
	methodChanged := orig == nil || orig.Auth != spec.Auth
	// A context alone is no credential: the kubeconfig it is of is
	// pasted with it, so the edit is never saved with the context dropped.
	if name := strings.TrimSpace(d.Credential.Context); !given && !methodChanged && spec.Auth == AuthKubeconfig && name != "" && name != origCred.Context && name != orig.Cred.Context {
		return Spec{}, nil, invalid("context", "Paste the kubeconfig again to sign in with another of its contexts.")
	}
	var cred *Credential
	kept := false
	switch {
	case given || methodChanged:
		if !given {
			return Spec{}, nil, invalid("auth", "Give the credentials for the new sign-in method.")
		}
		c := d.Credential
		check, server, err := CheckCredential(spec.Auth, c, spec.Server, now)
		if err != nil {
			return Spec{}, nil, err
		}
		spec.Server = server
		if _, err := ServerURL(spec.Server); err != nil {
			return Spec{}, nil, invalid("server", err.Error())
		}
		spec.Cred = check.Info
		// A kubeconfig without a current context signs in with the one the
		// check chose, which the rest config must use too.
		if spec.Auth == AuthKubeconfig && strings.TrimSpace(c.Context) == "" {
			c.Context = check.Info.Context
		}
		// The CA travels with the credential in the Secret: the one pasted,
		// else a kubeconfig's own (one pasted again after the cluster's CA
		// was rotated brings the new CA), else the saved one.
		c.CAPEM = strings.TrimSpace(d.Credential.CAPEM)
		if c.CAPEM == "" && spec.Auth == AuthKubeconfig && spec.CA == CAPEM {
			c.CAPEM = kubeconfigCA(c.Kubeconfig, c.Context)
		}
		if c.CAPEM == "" && orig != nil && orig.CA == CAPEM && spec.CA == CAPEM {
			c.CAPEM = origCred.CAPEM
		}
		cred = &c
	default:
		// The saved credential is the saved server's alone: a draft that
		// names another server (scheme, host or port) gives it again, so
		// that neither a test nor a save sends it anywhere else (as the
		// email settings keep their password, EM-01).
		if orig.Unsettled != "" {
			return Spec{}, nil, invalid(credField(spec.Auth), orig.Unsettled)
		}
		// No server given, where a kubeconfig may give it: the saved one,
		// which came from it.
		if spec.Server == "" {
			spec.Server = orig.Server
		}
		if spec.Server != "" && serverOrigin(spec.Server) != serverOrigin(orig.Server) {
			return Spec{}, nil, invalid(credField(spec.Auth), fmt.Sprintf("Give the credentials again for the new API server: the saved ones are kept for %s alone.", orig.Server))
		}
		c := origCred
		// A CA pasted alone replaces the saved one.
		if pem := strings.TrimSpace(d.Credential.CAPEM); pem != "" {
			c.CAPEM = pem
		}
		cred, kept = &c, true
		spec.Cred = orig.Cred
	}
	// The CA certificate, when pasted anew or lifted from a kubeconfig.
	if cred != nil && spec.CA == CAPEM {
		if strings.TrimSpace(cred.CAPEM) == "" {
			return Spec{}, nil, invalid("caPem", "Paste the cluster’s CA certificate (PEM), or choose the system trust store.")
		}
		desc, err := CADescription([]byte(cred.CAPEM))
		if err != nil {
			return Spec{}, nil, invalid("caPem", "The CA certificate is not a certificate in PEM form.")
		}
		spec.CAInfo = desc
	} else if spec.CA != CAPEM {
		spec.CAInfo = ""
		if cred != nil {
			cred.CAPEM = ""
		}
	}
	// The saved credential, unchanged by the edit, is not written again.
	if kept && *cred == origCred {
		cred = nil
	}
	return spec, cred, nil
}

// connectsWith is the credential a prepared edit connects with: the one it
// gives, else the saved one.
func connectsWith(cred *Credential, saved Credential) Credential {
	if cred != nil {
		return *cred
	}
	return saved
}

// kubeconfigCA lifts the CA certificate of a kubeconfig's context.
func kubeconfigCA(kubeconfig, context string) string {
	kc, err := clientcmd.Load([]byte(kubeconfig))
	if err != nil {
		return ""
	}
	name := context
	if name == "" {
		name = kc.CurrentContext
	}
	ctx, ok := kc.Contexts[name]
	if !ok {
		return ""
	}
	cl := kc.Clusters[ctx.Cluster]
	if cl == nil {
		return ""
	}
	return string(cl.CertificateAuthorityData)
}

// Add saves and starts a new connection (P3-05).
func (m *Manager) Add(ctx context.Context, d Draft) (Summary, error) {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	spec, cred, err := m.prepare(d, nil, Credential{})
	if err != nil {
		return Summary{}, err
	}
	if err := m.store.Save(ctx, spec, cred); err != nil {
		return Summary{}, err
	}
	m.readVersion(ctx, &spec)
	inst := m.start(spec, *cred)
	return m.summaryOf(inst), nil
}

// readVersion gives a connection just made the version the store saved
// it at, so that its first edit is held to it (DB-92). A store that
// cannot say leaves it 0 until the next sync reads it.
func (m *Manager) readVersion(ctx context.Context, spec *Spec) {
	if saved, _, err := m.store.Get(ctx, spec.ID); err == nil {
		spec.RowVersion = saved.RowVersion
	}
}

// Redacted is a connection's saved credential with its secrets replaced
// by Placeholder, for a backup: what it signs in with, never the secret.
func (m *Manager) Redacted(ctx context.Context, id string) (Credential, error) {
	_, cred, err := m.getSpec(ctx, id)
	if err != nil {
		return Credential{}, err
	}
	return cred.Redact(), nil
}

// Sealed is a connection's saved credential with each secret replaced by
// what seal makes of it, for a backup (ADR-137): sealed with the install's
// backup key, never in clear.
func (m *Manager) Sealed(ctx context.Context, id string, seal func(string) string) (Credential, error) {
	_, cred, err := m.getSpec(ctx, id)
	if err != nil {
		return Credential{}, err
	}
	return cred.SealWith(seal), nil
}

// Restore saves a connection from a backup as the backup had it: its
// credential opened, or with Placeholder where a secret was not, when it
// shows as failed, saying so, until the credential is pasted again. A connection here
// already keeps its own credential: its identifier or name is refused.
func (m *Manager) Restore(ctx context.Context, spec Spec, cred Credential) (Summary, error) {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	if spec.Local {
		return Summary{}, invalid("id", "The local cluster is the console's own connection and is never restored.")
	}
	if spec.ID == "" || Slug(spec.ID) != spec.ID || reserved[spec.ID] {
		return Summary{}, invalid("id", fmt.Sprintf("“%s” is not an identifier a connection can have.", spec.ID))
	}
	if _, ok := m.Get(spec.ID); ok {
		return Summary{}, invalid("id", fmt.Sprintf("A connection “%s” is here already, with its own credential.", spec.ID))
	}
	// Trimmed and read as an edit is (prepare): a backup is input too.
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Description = strings.TrimSpace(spec.Description)
	spec.Server = strings.TrimSpace(spec.Server)
	if err := ValidateSpec(spec); err != nil {
		return Summary{}, err
	}
	// The credential is read as when it was saved: a kubeconfig that signs
	// in through a plugin, refers to files or acts as another user, or a
	// token that is none, is refused; one that has expired since is
	// restored, and shows as expired. A placeholder is pasted again later.
	if !cred.HasPlaceholder() {
		when := spec.Cred.Set
		if when.IsZero() {
			when = m.opts.Now().UTC()
		}
		check, server, err := CheckCredential(spec.Auth, cred, spec.Server, when)
		if err != nil {
			return Summary{}, err
		}
		spec.Server = server
		if spec.Auth == AuthKubeconfig && strings.TrimSpace(cred.Context) == "" {
			cred.Context = check.Info.Context
		}
	}
	if _, err := ServerURL(spec.Server); err != nil {
		return Summary{}, invalid("server", err.Error())
	}
	if m.nameTaken(spec.Name, "") {
		return Summary{}, invalid("name", fmt.Sprintf("Another cluster is already called “%s”.", spec.Name))
	}
	spec.Updated = m.opts.Now().UTC()
	spec.RowVersion = 0
	if err := m.store.Save(ctx, spec, &cred); err != nil {
		return Summary{}, err
	}
	m.readVersion(ctx, &spec)
	return m.summaryOf(m.start(spec, cred)), nil
}

// Held says whether an edit read at rowVersion may still be saved: nil,
// or ErrConflict when the connection was saved since (DB-92). 0 holds to
// nothing. Update checks the same, and the store again as it writes.
func (m *Manager) Held(ctx context.Context, id string, rowVersion int) error {
	if rowVersion <= 0 {
		return nil
	}
	orig, _, err := m.getSpec(ctx, id)
	if err != nil {
		return err
	}
	if orig.RowVersion > 0 && orig.RowVersion != rowVersion {
		return ErrConflict
	}
	return nil
}

// Update changes a connection; a credential given replaces the saved one.
func (m *Manager) Update(ctx context.Context, id string, d Draft) (Summary, error) {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	orig, origCred, err := m.getSpec(ctx, id)
	if err != nil {
		return Summary{}, err
	}
	spec, cred, err := m.prepare(d, &orig, origCred)
	if err != nil {
		return Summary{}, err
	}
	// An edit read at a version is saved only over it (DB-92): checked
	// here against what the store has, and by the store as it writes.
	if d.EditVersion > 0 && orig.RowVersion > 0 && d.EditVersion != orig.RowVersion {
		return Summary{}, ErrConflict
	}
	saved := func() {
		if orig.RowVersion > 0 {
			spec.RowVersion = orig.RowVersion + 1
		}
	}
	// The kept test stays the connection's through an edit, as the store
	// keeps it.
	spec.Tested = orig.Tested
	if spec.Local {
		m.mu.RLock()
		read := m.localRead
		m.mu.RUnlock()
		if !read {
			return Summary{}, ErrLocalUnread
		}
		if err := m.store.Save(ctx, spec, nil); err != nil {
			return Summary{}, err
		}
		// The version saved at, also the first time, when nothing was
		// saved for the local cluster before (DB-92).
		m.readVersion(ctx, &spec)
		m.mu.Lock()
		inst := m.instances[LocalID]
		inst.Spec = spec
		m.mu.Unlock()
		return m.summaryOf(inst), nil
	}
	if err := m.store.Save(ctx, spec, cred); err != nil {
		return Summary{}, err
	}
	saved()
	use := connectsWith(cred, origCred)
	changed := orig.Server != spec.Server || orig.CA != spec.CA || orig.Auth != spec.Auth || cred != nil
	if changed {
		return m.summaryOf(m.start(spec, use)), nil
	}
	m.mu.Lock()
	inst := m.instances[id]
	if inst != nil {
		inst.Spec = spec
	}
	m.mu.Unlock()
	if inst == nil {
		return m.summaryOf(m.start(spec, use)), nil
	}
	return m.summaryOf(inst), nil
}

// getSpec reads a connection from the store, or the local one from memory.
func (m *Manager) getSpec(ctx context.Context, id string) (Spec, Credential, error) {
	// The spec is read under the lock Update and Sync write it under.
	m.mu.RLock()
	inst, ok := m.instances[id]
	var running Spec
	if ok {
		running = inst.Spec
	}
	m.mu.RUnlock()
	if !ok {
		return Spec{}, Credential{}, ErrNotFound
	}
	if running.Local {
		return running, Credential{}, nil
	}
	spec, cred, err := m.store.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return running, Credential{}, nil
	}
	return spec, cred, err
}

// Remove deletes a connection with its Secret (P3-08) and stops it. The
// local cluster cannot be removed. A store that cannot remove it (the
// database is away) leaves the connection running and listed, so the
// removal can be asked for again: stopped first, it would be saved and
// shown nowhere.
func (m *Manager) Remove(ctx context.Context, id string) error {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	m.mu.RLock()
	inst, ok := m.instances[id]
	m.mu.RUnlock()
	if !ok {
		return ErrNotFound
	}
	if inst.Spec.Local {
		return invalid("id", "The cluster the console runs in cannot be removed.")
	}
	if err := m.store.Delete(ctx, id); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	m.mu.Lock()
	if m.instances[id] == inst {
		delete(m.instances, id)
	}
	m.mu.Unlock()
	// Not seen any more: made again soon, the connection is one this
	// replica has just added, which a list taken before its save misses
	// and Sync leaves running.
	delete(m.seen, id)
	if inst.cancel != nil {
		inst.cancel()
	}
	m.log.Info("connection removed", "cluster", id)
	return nil
}

// TestDraft tests a draft from the editor; credential fields left empty
// fall back to the saved ones of the connection it edits.
func (m *Manager) TestDraft(ctx context.Context, id string, d Draft) (TestResult, error) {
	var orig *Spec
	origCred := Credential{}
	if id != "" {
		s, c, err := m.getSpec(ctx, id)
		if err != nil {
			return TestResult{}, err
		}
		orig, origCred = &s, c
		if s.Local {
			return m.testLocal(ctx, id)
		}
	}
	spec, cred, err := m.prepare(d, orig, origCred)
	if err != nil {
		return TestResult{}, err
	}
	return Test(ctx, spec, connectsWith(cred, origCred), TestOptions{SecretsRead: m.opts.SecretsRead, Now: m.opts.Now}), nil
}

// TestSaved tests a saved connection and keeps the result for its page,
// with when it ran and who ran it (by): in the store, when it keeps tests,
// so a restart does not lose it and every replica shows it (DB-64). A
// store that cannot keep it leaves it here alone, and says so in the log.
func (m *Manager) TestSaved(ctx context.Context, id, by string) (TestResult, error) {
	spec, cred, err := m.getSpec(ctx, id)
	if err != nil {
		return TestResult{}, err
	}
	var r TestResult
	if spec.Local {
		r, err = m.testLocal(ctx, id)
		if err != nil {
			return TestResult{}, err
		}
	} else {
		r = Test(ctx, spec, cred, TestOptions{SecretsRead: m.opts.SecretsRead, Now: m.opts.Now})
	}
	// Kept with the connection the test went to, and only while it is
	// still that one: removed and made again, re-pointed or given another
	// credential while the test ran, it is not the new one's (DB-64).
	tested := spec
	kept := &LastTest{Result: r, At: m.opts.Now().UTC(), By: by, of: &tested}
	// The server is said to whoever ran it and to the audit; the kept
	// test is the connection's, whose server the page shows.
	kept.Result.Server = ""
	if k, ok := m.store.(TestKeeper); ok {
		err := k.SaveTest(ctx, id, *kept)
		switch {
		case errors.Is(err, ErrConflict):
			m.log.Info("the connection changed while it was tested; the test is not kept as its last", "cluster", id)
			return r, nil
		case err != nil && !errors.Is(err, ErrNotFound):
			m.log.Warn("the connection's test could not be kept; it is shown by this replica until it restarts", "cluster", id, "err", err)
		}
	}
	kept.of = nil
	key := connKey(spec, cred)
	m.mu.Lock()
	if inst := m.instances[id]; inst != nil && (spec.Local || inst.conn == key && sameConnection(spec, inst.Spec)) {
		inst.tested = kept
	}
	m.mu.Unlock()
	return r, nil
}

// testLocal tests the console's own connection, with its own credentials.
func (m *Manager) testLocal(ctx context.Context, id string) (TestResult, error) {
	m.mu.RLock()
	inst := m.instances[id]
	var spec Spec
	var cluster Client
	if inst != nil {
		spec, cluster = inst.Spec, inst.Cluster
	}
	m.mu.RUnlock()
	if cluster == nil {
		return TestResult{}, ErrNotFound
	}
	cfg := cluster.RestConfig()
	if cfg == nil {
		return TestResult{}, errors.New("the local connection has no configuration to test")
	}
	spec.Server = cfg.Host
	spec.Auth = AuthNone
	spec.CA = CASkip
	if len(cfg.TLSClientConfig.CAData) > 0 || cfg.TLSClientConfig.CAFile != "" {
		spec.CA = CAPEM
	}
	return testWithConfig(ctx, spec, cfg, TestOptions{SecretsRead: m.opts.SecretsRead, Now: m.opts.Now}), nil
}

// RestConfigOf returns the configuration a running connection uses, for
// per-person calls.
func (m *Manager) RestConfigOf(id string) (*rest.Config, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.instances[id]
	if !ok || inst.Cluster == nil {
		return nil, false
	}
	return inst.Cluster.RestConfig(), true
}

// Stop ends every connection's watches.
func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, inst := range m.instances {
		if inst.cancel != nil {
			inst.cancel()
		}
	}
}

// Fingerprint is what a connection connects to and with (the server, how
// its certificate is checked, the credential): the role check keeps its
// verdict with it, so a connection re-pointed at another cluster is
// compared again (RB-36). It is "" for the local cluster, whose
// connection is the installation's, and for an id with no connection; a
// connection that failed to start has its fingerprint, and no client to
// read roles through. Read with the client, use Conn.
func (m *Manager) Fingerprint(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if inst := m.instances[id]; inst != nil {
		return inst.conn
	}
	return ""
}

// Conn is a connection as one read: its store and cluster (nil ones when
// it could not start), the spec they run with, its name, environment and
// mode among it, and the fingerprint of what they connect with.
type Conn struct {
	Spec        Spec
	Store       *live.Store
	Cluster     Client
	Fingerprint string
}

// Conn returns a connection, all of it from one instance under one lock:
// a verdict read through the cluster is kept with its fingerprint, and a
// change is decided by it and by the mode, so none of them pairs with a
// connection re-pointed in between (RB-36, owner-35).
func (m *Manager) Conn(id string) (Conn, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.instances[id]
	if !ok {
		return Conn{}, false
	}
	return Conn{Spec: inst.Spec, Store: inst.Store, Cluster: inst.Cluster, Fingerprint: inst.conn}, true
}

// Lookup returns a connection's store and cluster for the API; nil ones
// when the connection could not start.
func (m *Manager) Lookup(id string) (*live.Store, Client, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.instances[id]
	if !ok {
		return nil, nil, false
	}
	return inst.Store, inst.Cluster, true
}
