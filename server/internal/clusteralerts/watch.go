package clusteralerts

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/metrics"
)

// The watcher (decision 26): on the replica that reads the clusters, every
// 30 s, it reads each cluster's own alerts as the console and starts the
// Alert diagnosis job on each alert it sees firing for the first time,
// under the job's severity setting, as watchAlerts does for Kubernetes'
// alerts. What fires when it first looks at a cluster counts as seen, so
// that a restart or a failover does not diagnose everything again; an
// alert that stops firing is forgotten, and diagnosed again if it fires
// again. It keeps nothing but what it has seen, in memory.

// Every is how often the watcher looks.
const Every = 30 * time.Second

// Cluster is a cluster the watcher looks at.
type Cluster struct{ ID, Name string }

// Source is how the watcher asks one cluster's store as the console: the
// console's own Querier, the store's alerts, and the shared store's label.
type Source struct {
	Querier firetest.Querier
	Alerts  func(ctx context.Context) ([]metrics.StoreAlert, error)
	Store   Store
	Resolve Resolve
}

// Options configure a Watcher.
type Options struct {
	// Clusters are those to look at.
	Clusters func() []Cluster
	// Source asks a cluster's store as the console; an error (no source,
	// metrics off, the connection down) skips the cluster for that look.
	Source func(ctx context.Context, cluster string) (Source, error)
	// Diagnose starts the jobs an alert starts (jobs.Service.Fire).
	Diagnose func(ev jobs.Event) int
	// Leads says whether this replica reads the clusters; nil always does.
	Leads func() bool
	// Every is how often it looks; zero is Every.
	Every  time.Duration
	Now    func() time.Time
	Logger *slog.Logger
}

// Watcher starts the diagnosis of the cluster's own alerts.
type Watcher struct {
	o  Options
	mu sync.Mutex
	// seen are the alerts firing at the last look, by cluster and key;
	// a cluster absent was never looked at.
	seen map[string]map[string]bool
}

// NewWatcher makes a Watcher.
func NewWatcher(o Options) *Watcher {
	if o.Every <= 0 {
		o.Every = Every
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Watcher{o: o, seen: map[string]map[string]bool{}}
}

// Run looks every interval until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	t := time.NewTicker(w.o.Every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.Look(ctx)
		}
	}
}

// Look looks at every cluster once, on the leader; it says how many
// diagnoses it started. A replica that does not lead forgets what it saw,
// so that it counts what fires as seen when it leads.
func (w *Watcher) Look(ctx context.Context) int {
	if w.o.Leads != nil && !w.o.Leads() {
		w.mu.Lock()
		w.seen = map[string]map[string]bool{}
		w.mu.Unlock()
		return 0
	}
	if w.o.Clusters == nil || w.o.Source == nil {
		return 0
	}
	n := 0
	for _, c := range w.o.Clusters() {
		n += w.lookAt(ctx, c)
	}
	return n
}

func (w *Watcher) lookAt(ctx context.Context, c Cluster) int {
	src, err := w.o.Source(ctx, c.ID)
	if err != nil || src.Querier == nil {
		return 0
	}
	alerts, _, err := Read(ctx, src.Querier, ReadOptions{Cluster: c.ID, Alerts: src.Alerts, Store: src.Store, Resolve: src.Resolve})
	if err != nil {
		w.o.Logger.Warn("the cluster's own alerts cannot be read", "cluster", c.ID, "err", err)
		return 0
	}
	now := map[string]bool{}
	for _, a := range alerts {
		now[a.Key] = true
	}
	w.mu.Lock()
	before, looked := w.seen[c.ID]
	w.seen[c.ID] = now
	w.mu.Unlock()
	if !looked {
		// Firing already at the first look: seen.
		return 0
	}
	n := 0
	for _, a := range alerts {
		if before[a.Key] || w.o.Diagnose == nil {
			continue
		}
		n++
		w.o.Diagnose(Event(a, c.Name))
	}
	return n
}

// Event is the Alert diagnosis job's event of an alert: its key names the
// cluster and the alert, so that a repeat within the job's window counts
// as one (JB-11); it carries no fingerprint, so the job acknowledges
// nothing of the store's.
func Event(a Alert, clusterName string) jobs.Event {
	sev := jobs.SeverityWarning
	if a.Severity == SeverityError {
		sev = jobs.SeverityError
	}
	key := EventKey(a.Cluster, a.Key)
	where := objectText(a.Object)
	if clusterName == "" {
		clusterName = a.Cluster
	}
	msg := a.Summary
	if a.Description != "" {
		if msg != "" {
			msg += " "
		}
		msg += a.Description
	}
	if msg == "" {
		msg = "The cluster's Prometheus rule " + a.Name + " is firing."
	}
	return jobs.Event{Kind: jobs.EventAlert, Cluster: a.Cluster, Key: key, Ref: key, Severity: sev,
		Label: fmt.Sprintf("The cluster's own alert %s on %s in %s", a.Name, where, clusterName),
		Data: jobs.Alert{Cluster: a.Cluster, Key: a.Key, Kind: Kind, ObjectKind: a.Object.Kind, Severity: sev,
			Name: firstOf(a.Object.Name, clusterName), Namespace: a.Object.Namespace, Node: a.Object.Node, Status: "Firing", Reason: a.Name, Message: msg}}
}

// EventKey is the key of a diagnosis of the cluster's own alert:
// "prometheus:<cluster>/<key>".
func EventKey(cluster, key string) string { return Kind + ":" + cluster + "/" + key }

// objectText names an alert's object in words.
func objectText(o firetest.Object) string {
	switch o.Kind {
	case "", metrics.ObjectCluster:
		return "the cluster"
	case "Namespace":
		return "namespace " + o.Name
	case metrics.ObjectNode:
		return "node " + o.Name
	}
	if o.Namespace != "" {
		return o.Namespace + "/" + o.Name
	}
	return o.Name
}

func firstOf(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}
