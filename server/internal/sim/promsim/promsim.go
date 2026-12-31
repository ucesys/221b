// Package promsim is a simulated Prometheus for the simulator (MX-32):
// the store's HTTP API (a value now, a range, series, label names and
// values, metadata, the status, targets, rules and firing alerts) served
// from scripted series on the simulator's clock.
//
// It writes no query engine: every expression is evaluated by
// Prometheus's own engine (promql) over an in-memory store that the
// scripts fill. A script is written in the load syntax of Prometheus's own
// tests (promql/promqltest), read with Prometheus's parser, with a few
// lines of its own before it: how much history it has, what it keeps,
// the metadata of its metrics and the alerting rules it fires. The
// scenarios of the design (docs/observability.md, "How it is tested") are
// such scripts, in scenarios/; a test replays each.
//
// A script is anchored at a moment, its zero: the first sample is its
// history before it, and a sample becomes visible only when the clock
// reaches it, so a scenario unfolds as the clock moves.
package promsim

import (
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql"
	"github.com/prometheus/prometheus/promql/parser"
)

// Version is the Prometheus the simulator says it is: the version of the
// engine it embeds.
const Version = "3.16.0"

// Options shape the simulated Prometheus.
type Options struct {
	// Now is the clock; tests fix it. Nothing after it is visible.
	Now func() time.Time
	// ScrapeInterval is the interval the status and the targets report,
	// 30 seconds unless set.
	ScrapeInterval time.Duration
	// Retention is how far back samples are kept, 15 days unless set; a
	// script may shorten it.
	Retention time.Duration
	// ClusterLabel, as "name=value", is put on every series, as on a store
	// that several clusters share (Thanos, Mimir, VictoriaMetrics); empty
	// for a cluster's own Prometheus.
	ClusterLabel string
	// Logger, when set, is told of each request.
	Logger *slog.Logger
}

// Prometheus is the simulated store and its HTTP handler.
type Prometheus struct {
	opts    Options
	parser  parser.Parser
	engine  *promql.Engine
	mux     *http.ServeMux
	cluster labels.Label
	started time.Time

	mu sync.RWMutex
	// young is the start a running scenario gives the store, if any.
	young   *youngStart
	series  []*series
	loaded  map[string]*script // running scenarios, by name
	meta    map[string]Metadata
	queries int // requests answered, for tests
	// retention is what the store was set to keep, while no scenario
	// running says less.
	retention time.Duration
	// onLoad are told of each scenario loaded (OnLoad, releases.go).
	onLoad []func(name string)
}

// youngStart is a store a scenario says started late: started before the
// zero, holding nothing older, or (now) just started whenever it is asked.
type youngStart struct {
	owner   string
	started time.Time
	now     bool
}

// Started is when the store says it started, and the oldest moment it
// holds a sample of because of it (zero for none): when the simulator
// started, unless a running scenario says the store started later. A store
// that has just started (a script's "started now") holds its newest scrape
// alone, on the scrape interval's grid, and started a third of an interval
// before it, whenever it is asked.
func (p *Prometheus) Started(now time.Time) (time.Time, time.Time) {
	p.mu.RLock()
	y := p.young
	p.mu.RUnlock()
	switch {
	case y == nil:
		return p.started, time.Time{}
	case y.now:
		floor := now.Truncate(p.opts.ScrapeInterval)
		return floor.Add(-p.opts.ScrapeInterval / 3), floor
	}
	return y.started, y.started
}

// Metadata is what /api/v1/metadata says of a metric.
type Metadata struct {
	Type string `json:"type"`
	Help string `json:"help"`
	Unit string `json:"unit"`
}

// New builds an empty simulated Prometheus; scenarios and the cluster's
// own series are added after.
func New(o Options) (*Prometheus, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.ScrapeInterval <= 0 {
		o.ScrapeInterval = 30 * time.Second
	}
	if o.Retention <= 0 {
		o.Retention = 15 * 24 * time.Hour
	}
	p := &Prometheus{opts: o, retention: o.Retention, loaded: map[string]*script{}, meta: map[string]Metadata{}}
	if o.ClusterLabel != "" {
		name, value, ok := strings.Cut(o.ClusterLabel, "=")
		if !ok || !model.LegacyValidation.IsValidLabelName(name) || value == "" {
			return nil, fmt.Errorf("the cluster label %q is not name=value", o.ClusterLabel)
		}
		p.cluster = labels.Label{Name: name, Value: value}
	}
	p.parser = parser.NewParser(parser.Options{})
	p.engine = promql.NewEngine(promql.EngineOpts{
		MaxSamples:           50_000_000,
		Timeout:              2 * time.Minute,
		LookbackDelta:        5 * time.Minute,
		EnableAtModifier:     true,
		EnableNegativeOffset: true,
		Parser:               p.parser,
		// The interval of a subquery with no step, as Prometheus takes it
		// from its evaluation interval.
		NoStepSubqueryIntervalFn: func(int64) int64 { return o.ScrapeInterval.Milliseconds() },
	})
	p.started = o.Now()
	for name, m := range builtinMetadata {
		p.meta[name] = m
	}
	p.routes()
	return p, nil
}

func (p *Prometheus) now() time.Time { return p.opts.Now() }

// Now is the store's clock.
func (p *Prometheus) Now() time.Time { return p.opts.Now() }

// Retention is how far back the store keeps samples.
func (p *Prometheus) Retention() time.Duration {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.opts.Retention
}

// ScrapeInterval is the interval the store reports.
func (p *Prometheus) ScrapeInterval() time.Duration { return p.opts.ScrapeInterval }

// Requests counts the API requests answered, for tests that must prove
// nothing asked.
func (p *Prometheus) Requests() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.queries
}

// withCluster adds the cluster label to a label set, when there is one.
func (p *Prometheus) withCluster(ls labels.Labels) labels.Labels {
	if p.cluster.Name == "" {
		return ls
	}
	b := labels.NewBuilder(ls)
	b.Set(p.cluster.Name, p.cluster.Value)
	return b.Labels()
}

// Start runs the named scenario with its zero at the given moment,
// replacing an earlier run of it.
func (p *Prometheus) Start(name string, zero time.Time) error {
	src, ok := scenarioSource(name)
	if !ok {
		return fmt.Errorf("no scenario %q; the scenarios are %s", name, strings.Join(ScenarioNames(), ", "))
	}
	return p.Load(name, src, zero)
}

// Load runs a script under a name with its zero at the given moment,
// replacing whatever ran under that name.
func (p *Prometheus) Load(name, src string, zero time.Time) error {
	sc, err := parseScript(p.parser, src)
	if err != nil {
		return fmt.Errorf("scenario %s: %w", name, err)
	}
	sc.name, sc.zero = name, zero
	built := sc.build(p)
	alerts, err := p.alertSeries(sc, built)
	if err != nil {
		return fmt.Errorf("scenario %s: its alerts: %w", name, err)
	}
	built = append(built, alerts...)
	// Told once the store holds it, after the lock is let go.
	defer p.told(name)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.removeLocked(name)
	p.insertLocked(built...)
	p.loaded[name] = sc
	for metric, m := range sc.meta {
		p.meta[metric] = m
	}
	p.retainLocked()
	if sc.started > 0 || sc.startedNow {
		p.young = &youngStart{owner: name, started: zero.Add(-sc.started), now: sc.startedNow}
	} else if p.young != nil && p.young.owner == name {
		p.young = nil
	}
	return nil
}

// Stop removes a running scenario and its series.
func (p *Prometheus) Stop(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.loaded[name]; !ok {
		return false
	}
	p.removeLocked(name)
	delete(p.loaded, name)
	p.retainLocked()
	if p.young != nil && p.young.owner == name {
		p.young = nil
	}
	return true
}

// retainLocked keeps the store's samples as long as the shortest retention
// of the scenarios running says, and as it was set when none says one.
func (p *Prometheus) retainLocked() {
	p.opts.Retention = p.retention
	for _, sc := range p.loaded {
		if sc.retention > 0 && sc.retention < p.opts.Retention {
			p.opts.Retention = sc.retention
		}
	}
}

// Running lists the scenarios running, by name, with their zeros.
func (p *Prometheus) Running() map[string]time.Time {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := map[string]time.Time{}
	for name, sc := range p.loaded {
		out[name] = sc.zero
	}
	return out
}

// Generated is a series of the simulated cluster, given as a function of
// time: a sample every step from From on, where Value says there is one.
type Generated struct {
	Labels map[string]string
	From   time.Time
	Step   time.Duration
	Value  func(t time.Time) (float64, bool)
}

// AddGenerated adds the simulated cluster's own series under an owner
// (replacing what that owner added before), with the metadata of their
// metrics.
func (p *Prometheus) AddGenerated(owner string, gens []Generated, meta map[string]Metadata) {
	var built []*series
	for _, g := range gens {
		value := g.Value
		built = append(built, &series{
			lset:  p.withCluster(labels.FromMap(g.Labels)),
			owner: "cluster:" + owner,
			gen: func(t int64) (float64, bool) {
				return value(time.UnixMilli(t))
			},
			from: g.From.UnixMilli(),
			step: g.Step.Milliseconds(),
		})
	}
	sort.Slice(built, func(i, j int) bool { return labels.Compare(built[i].lset, built[j].lset) < 0 })
	p.mu.Lock()
	defer p.mu.Unlock()
	p.removeLocked("cluster:" + owner)
	p.insertLocked(built...)
	for metric, m := range meta {
		p.meta[metric] = m
	}
}

// ServeHTTP serves the store's HTTP API.
func (p *Prometheus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		p.mu.Lock()
		p.queries++
		p.mu.Unlock()
	}
	if p.opts.Logger != nil {
		p.opts.Logger.Info("prometheus", "method", r.Method, "path", r.URL.Path)
	}
	p.mux.ServeHTTP(w, r)
}
