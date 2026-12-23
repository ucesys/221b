package casework

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
)

// --- A case's evidence snapshot (Phase 14 M3, MX-28) ---
//
// A case keeps a few charts of the series that explain it (decisions 24
// and 25 of the M3 contract), so that it still shows them after the store
// has forgotten the data: taken when Lestrade opens or joins a case for an
// early warning, a trend or an anomaly, as the console; when a person adds
// a window to it from the Timeline, through their own scoper; and
// extended to the case's completion when the store still reaches it.
// Each chart keeps its queries as the catalogue or the finding writes
// them, never as narrowed, and is read back filtered to what the reader
// may see (FilterEvidence). Snapshot is lestrade.Evidence.

// The caps and windows of decisions 24 and 25.
const (
	// MaxEvidenceWindow is the longest window a chart keeps.
	MaxEvidenceWindow = 7 * 24 * time.Hour
	// EvidenceBefore is how long before an onset a chart begins; an early
	// warning's begins EvidenceBeforeWarning before it.
	EvidenceBefore        = 2 * time.Hour
	EvidenceBeforeWarning = 20 * time.Minute
)

// EvidenceOptions wire the snapshot (SetEvidence).
type EvidenceOptions struct {
	// Store keeps the charts; nil keeps none.
	Store issues.EvidenceStore
	// Console reaches a cluster's store as the console itself, with its
	// scrape interval: what a chart is extended to the case's completion
	// through. Nil extends none.
	Console func(ctx context.Context, cluster string) (firetest.Querier, time.Duration, error)
}

// evidence is the service's snapshot, as SetEvidence wired it.
type evidence struct {
	mu sync.Mutex
	o  EvidenceOptions
}

// SetEvidence wires the snapshot.
func (s *Service) SetEvidence(o EvidenceOptions) {
	s.ev.mu.Lock()
	defer s.ev.mu.Unlock()
	s.ev.o = o
}

func (s *Service) evidenceOptions() EvidenceOptions {
	s.ev.mu.Lock()
	defer s.ev.mu.Unlock()
	return s.ev.o
}

// EvidenceWindow is the window of a chart Lestrade takes (decision 25):
// from two hours before the onset (20 minutes for an early warning) to the
// moment taken, at most MaxEvidenceWindow.
func EvidenceWindow(reason string, onset, at time.Time) (time.Time, time.Time) {
	before := EvidenceBefore
	if reason == EvidenceEarlyWarning {
		before = EvidenceBeforeWarning
	}
	from := onset.Add(-before)
	if onset.IsZero() || from.After(at) {
		from = at.Add(-before)
	}
	if at.Sub(from) > MaxEvidenceWindow {
		from = at.Add(-MaxEvidenceWindow)
	}
	return from, at
}

// EvidenceStep is a chart's step: the larger of the scrape interval and
// the window over 299, in whole seconds, so that a line keeps at most 300
// points (decision 24).
func EvidenceStep(from, to time.Time, scrape time.Duration) time.Duration {
	per := time.Duration(math.Ceil(float64(to.Sub(from)) / float64(issues.MaxEvidencePoints-1)))
	step := max(scrape, per, time.Second)
	if r := step % time.Second; r != 0 {
		step += time.Second - r
	}
	return step
}

var evidenceReasons = []string{EvidenceEarlyWarning, EvidenceTrend, EvidenceAnomaly, EvidenceTimeline, EvidenceCompleted}

// evidenceRanger asks a firetest.Querier as metrics.Charts asks a client:
// the Querier is narrowed already (the console's, or the person's).
type evidenceRanger struct{ q firetest.Querier }

func (r evidenceRanger) QueryRange(ctx context.Context, _ metrics.Scoper, query string, rg metrics.Range) (metrics.Result, error) {
	return r.q.QueryRange(ctx, query, rg)
}

// Snapshot takes charts into a case's snapshot (lestrade.Evidence;
// decisions 24 and 25), asking their queries through q: the console's for
// what Lestrade takes, a person's own for the Timeline's Add to case. A
// chart whose queries match nothing is not kept; one taken again for the
// same row of the history, query and object takes its place; a case keeps
// at most four. Nothing is kept on a console that keeps no snapshot.
func (s *Service) Snapshot(ctx context.Context, q firetest.Querier, caseKey string, charts []EvidenceChartInput) error {
	st := s.evidenceOptions().Store
	if st == nil || len(charts) == 0 {
		return nil
	}
	n, ok := number(caseKey)
	if !ok {
		return fmt.Errorf("%w: there is no case %q", ErrNotFound, caseKey)
	}
	if q == nil {
		return fmt.Errorf("%w: a snapshot is asked through a store", ErrInvalid)
	}
	var errs []error
	for _, in := range charts {
		c, ok, err := takeChart(ctx, q, in, s.now())
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok {
			continue
		}
		if _, err := st.Put(ctx, n, c); err != nil {
			if errors.Is(err, issues.ErrEvidenceFull) {
				s.o.Logger.Info("a chart was not kept in a case's snapshot: it keeps the most it may", "case", caseID(n), "chart", c.Title)
				break
			}
			if errors.Is(err, issues.ErrNotFound) {
				return fmt.Errorf("%w: there is no case %s", ErrNotFound, caseID(n))
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// takeChart asks a chart's lines over its window and makes the chart a
// case keeps of the answer; false when its main lines matched nothing.
func takeChart(ctx context.Context, q firetest.Querier, in EvidenceChartInput, now time.Time) (issues.EvidenceChart, bool, error) {
	if !slices.Contains(evidenceReasons, in.Reason) {
		return issues.EvidenceChart{}, false, fmt.Errorf("%w: %q is not why a chart is taken (%s)", ErrInvalid, in.Reason, strings.Join(evidenceReasons, ", "))
	}
	if strings.TrimSpace(in.Cluster) == "" || len(in.Chart.Lines) == 0 {
		return issues.EvidenceChart{}, false, fmt.Errorf("%w: a chart of the evidence names its cluster and its queries", ErrInvalid)
	}
	to := in.To
	if to.IsZero() {
		to = now
	}
	from := in.From
	if !from.Before(to) {
		return issues.EvidenceChart{}, false, fmt.Errorf("%w: a chart's window ends after it begins", ErrInvalid)
	}
	if to.Sub(from) > MaxEvidenceWindow {
		from = to.Add(-MaxEvidenceWindow)
	}
	step := EvidenceStep(from, to, in.Step)
	ans := metrics.Charts(ctx, evidenceRanger{q}, nil, []metrics.Chart{in.Chart}, metrics.Window{Start: from, End: to, Step: step}, nil)[0]
	if ans.State != metrics.ChartReady {
		return issues.EvidenceChart{}, false, nil
	}
	byKey := map[string]metrics.Line{}
	main := in.Chart.Lines[0]
	for i := len(in.Chart.Lines) - 1; i >= 0; i-- {
		l := in.Chart.Lines[i]
		byKey[l.Key] = l
		if l.Main {
			main = l
		}
	}
	// The namespace that grants a line: the object's, for an object in a
	// namespace; none for a node or the cluster, whose series the
	// reader's right to the chart's family grants (FilterEvidence).
	ns := in.Object.Namespace
	if in.Object.Kind == "Node" || in.Object.Kind == "" || in.Object.Kind == "Cluster" {
		ns = ""
	}
	var lines []issues.EvidenceLine
	for _, cs := range ans.Series {
		l := byKey[cs.Line]
		role := cs.Role
		if role == metrics.RoleUse || role == "" {
			role = EvidenceLineMain
		}
		el := issues.EvidenceLine{Name: cs.Name, Role: role, Namespace: ns, Query: l.Query, By: l.By}
		for _, p := range cs.Points {
			el.Points = append(el.Points, issues.EvidencePoint{At: p.T.UTC(), Value: p.V})
		}
		if len(el.Points) > issues.MaxEvidencePoints {
			el.Points = el.Points[len(el.Points)-issues.MaxEvidencePoints:]
		}
		lines = append(lines, el)
	}
	if len(lines) > issues.MaxEvidenceLines {
		lines = spreadLines(lines)
	}
	if len(lines) > issues.MaxEvidenceLines {
		lines = lines[:issues.MaxEvidenceLines]
	}
	metric := ""
	if m := metrics.MetricsOf(in.Chart); len(m) > 0 {
		metric = m[0]
	}
	c := issues.EvidenceChart{Cluster: in.Cluster, Title: firstOf(in.Chart.Title, metric), Unit: in.Chart.Unit, Metric: metric, Query: main.Query,
		ObjectKind: in.Object.Kind, ObjectNamespace: in.Object.Namespace, ObjectName: in.Object.Name,
		From: from.UTC(), To: to.UTC(), Step: step, Reason: in.Reason, AlertHistoryID: in.AlertHistoryID, TakenAt: now.UTC(), TakenBy: firstOf(in.By, ewWho.Name), Lines: lines}
	if in.Object.Kind == "Node" {
		c.ObjectNamespace = ""
	}
	return c, true, nil
}

// spreadLines keeps a chart within its ten lines (decision 24): each query
// that drew more than one line is drawn as its highest, median and lowest
// at each moment, as the drawers draw a workload of many pods.
func spreadLines(lines []issues.EvidenceLine) []issues.EvidenceLine {
	type group struct {
		first int
		lines []issues.EvidenceLine
	}
	var order []string
	groups := map[string]*group{}
	for i, l := range lines {
		k := l.Query + "\x00" + l.By + "\x00" + l.Role
		g, ok := groups[k]
		if !ok {
			g = &group{first: i}
			groups[k] = g
			order = append(order, k)
		}
		g.lines = append(g.lines, l)
	}
	var out []issues.EvidenceLine
	for _, k := range order {
		g := groups[k]
		if len(g.lines) == 1 || g.lines[0].By == "" {
			out = append(out, g.lines...)
			continue
		}
		at := map[int64][]float64{}
		for _, l := range g.lines {
			for _, p := range l.Points {
				if !math.IsNaN(p.Value) {
					at[p.At.UnixMilli()] = append(at[p.At.UnixMilli()], p.Value)
				}
			}
		}
		times := make([]int64, 0, len(at))
		for t := range at {
			times = append(times, t)
		}
		slices.Sort(times)
		base := g.lines[0]
		hi := issues.EvidenceLine{Name: "highest", Role: base.Role, Namespace: base.Namespace, Query: base.Query, By: base.By}
		med, lo := hi, hi
		med.Name, lo.Name = "median", "lowest"
		for _, t := range times {
			vs := at[t]
			sort.Float64s(vs)
			tt := time.UnixMilli(t).UTC()
			m := vs[len(vs)/2]
			if len(vs)%2 == 0 {
				m = (vs[len(vs)/2-1] + vs[len(vs)/2]) / 2
			}
			hi.Points = append(hi.Points, issues.EvidencePoint{At: tt, Value: vs[len(vs)-1]})
			med.Points = append(med.Points, issues.EvidencePoint{At: tt, Value: m})
			lo.Points = append(lo.Points, issues.EvidencePoint{At: tt, Value: vs[0]})
		}
		out = append(out, hi, med, lo)
	}
	return out
}

// chartOf is the chart a kept chart was drawn from: its lines' queries,
// each once, with the label that told its series apart.
func chartOf(c issues.EvidenceChart) metrics.Chart {
	ch := metrics.Chart{Key: "evidence", Title: c.Title, Unit: c.Unit}
	seen := map[string]bool{}
	for _, l := range c.Lines {
		q := firstOf(l.Query, c.Query)
		k := q + "\x00" + l.By + "\x00" + l.Role
		if seen[k] {
			continue
		}
		seen[k] = true
		role := l.Role
		if role == EvidenceLineMain {
			role = metrics.RoleUse
		}
		// A line copied from the Timeline named its series by their label
		// too, "pod engine-executor-2" (MX-76): asked again, they still are.
		labelled := l.By != "" && strings.HasPrefix(l.Name, l.By+" ")
		ch.Lines = append(ch.Lines, metrics.Line{Key: fmt.Sprintf("line-%d", len(ch.Lines)), Name: l.Name, Role: role, Query: q, By: l.By, Labelled: labelled, Main: l.Role == EvidenceLineMain})
	}
	if len(ch.Lines) == 0 && c.Query != "" {
		ch.Lines = []metrics.Line{{Key: "line-0", Name: c.Metric, Role: metrics.RoleUse, Query: c.Query, Main: true}}
	}
	return ch
}

// refreshEvidenceLater extends a case's charts to its completion in the
// background (decision 25).
func (s *Service) refreshEvidenceLater(n int) {
	o := s.evidenceOptions()
	if o.Store == nil || o.Console == nil {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(s.base), 2*time.Minute)
		defer cancel()
		s.refreshEvidence(ctx, n)
	}()
}

// refreshEvidence extends each chart of a closed case to the close, asked
// again as the console, when the store still reaches its start: a chart
// whose start the store has forgotten keeps what it was, since asking
// again would lose the onset it was taken for. It stays within its seven
// days.
func (s *Service) refreshEvidence(ctx context.Context, n int) {
	o := s.evidenceOptions()
	if o.Store == nil || o.Console == nil {
		return
	}
	charts, err := o.Store.Charts(ctx, n)
	if err != nil {
		s.o.Logger.Warn("a closed case's snapshot could not be read to extend it", "case", caseID(n), "err", err)
		return
	}
	now := s.now()
	for _, c := range charts {
		to := now
		if to.Sub(c.From) > MaxEvidenceWindow {
			to = c.From.Add(MaxEvidenceWindow)
		}
		if !to.After(c.To) {
			continue
		}
		q, scrape, err := o.Console(ctx, c.Cluster)
		if err != nil {
			s.o.Logger.Info("a closed case's chart was not extended: its store cannot be asked", "case", caseID(n), "chart", c.Title, "why", err)
			continue
		}
		in := EvidenceChartInput{Cluster: c.Cluster, Chart: chartOf(c), Object: firetest.Object{Cluster: c.Cluster, Kind: c.ObjectKind, Namespace: c.ObjectNamespace, Name: c.ObjectName},
			From: c.From, To: to, Step: scrape, Reason: c.Reason, AlertHistoryID: c.AlertHistoryID, By: c.TakenBy}
		fresh, ok, err := takeChart(ctx, q, in, now)
		if err != nil || !ok || !reaches(fresh, c.From) {
			s.o.Logger.Info("a closed case's chart keeps its window: the store no longer reaches its start", "case", caseID(n), "chart", c.Title)
			continue
		}
		fresh.RefreshedAt = &now
		if _, err := o.Store.Refresh(ctx, c.ID, fresh); err != nil {
			s.o.Logger.Warn("a closed case's chart could not be extended", "case", caseID(n), "chart", c.Title, "err", err)
		}
	}
}

// reaches says a chart asked again still begins where it began: a main
// line has a point within two of its steps of the start.
func reaches(c issues.EvidenceChart, from time.Time) bool {
	for _, l := range c.Lines {
		if l.Role == EvidenceLineMain && len(l.Points) > 0 && !l.Points[0].At.After(from.Add(2*c.Step)) {
			return true
		}
	}
	return false
}

// EvidenceOf is a case's snapshot for one who may read the case (the
// API's GET …/evidence): the case's cluster and its charts as kept,
// which FilterEvidence then narrows to the reader.
func (s *Service) EvidenceOf(ctx context.Context, c Caller, id string) (string, []issues.EvidenceChart, error) {
	t, err := s.Trouble(ctx, c, id, false)
	if err != nil {
		return "", nil, err
	}
	st := s.evidenceOptions().Store
	if st == nil {
		return t.Cluster, nil, nil
	}
	charts, err := st.Charts(ctx, t.Number)
	return t.Cluster, charts, err
}

// ---------- read back, filtered ----------

// EvidenceView is a chart of the snapshot as one reader may see it (the
// answer of GET /api/v1/aiops/cases/{id}/evidence).
type EvidenceView struct {
	ID          string             `json:"id"`
	Cluster     string             `json:"cluster"`
	Title       string             `json:"title"`
	Unit        string             `json:"unit"`
	Metric      string             `json:"metric"`
	Query       string             `json:"query"`
	Object      EvidenceObject     `json:"object"`
	From        time.Time          `json:"from"`
	To          time.Time          `json:"to"`
	StepSeconds int                `json:"stepSeconds"`
	Reason      string             `json:"reason"`
	TakenAt     time.Time          `json:"takenAt"`
	TakenBy     string             `json:"takenBy"`
	RefreshedAt *time.Time         `json:"refreshedAt,omitempty"`
	Series      []EvidenceViewLine `json:"series"`
	Cut         []string           `json:"cut,omitempty"`
}

// EvidenceObject is what a chart is about.
type EvidenceObject struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// EvidenceViewLine is a line of a chart as shown.
type EvidenceViewLine struct {
	Name   string          `json:"name"`
	Role   string          `json:"role"`
	Points []metrics.Point `json:"points"`
}

// everyNamespace is what only one who sees every namespace may ask: a
// series of no namespace of a namespaced metric.
const everyNamespace = `up{namespace=""}`

// FilterEvidence is a case's snapshot as the reader whose scoper sc is
// may see it (decision 25: read back filtered by series_namespace), each
// chart saying what it leaves out:
//   - a line of a namespace is kept when the reader may see that
//     namespace and may ask its query;
//   - a line of no namespace (a node's, the cluster's) is kept for one who
//     sees every namespace, or when its query reads only the families of
//     nodes and volumes and the reader may ask it: a node's "requested by
//     pods", taken as the console across every namespace, is not given to
//     one who sees only some.
//
// A nil sc is a reader whose rights could not be asked (why says why):
// every line is left out, and each chart says so.
func FilterEvidence(ctx context.Context, sc metrics.Scoper, why string, charts []issues.EvidenceChart) []EvidenceView {
	out := []EvidenceView{}
	nodesOnly, _ := promscope.New(promscope.Grant{Nodes: true, Volumes: true}, promscope.Store{})
	may := func(scoper metrics.Scoper, q string) bool {
		if scoper == nil || q == "" {
			return false
		}
		_, err := scoper.Scope(ctx, q)
		return err == nil
	}
	for _, c := range charts {
		v := EvidenceView{ID: c.ID, Cluster: c.Cluster, Title: c.Title, Unit: c.Unit, Metric: c.Metric, Query: c.Query,
			Object: EvidenceObject{Kind: c.ObjectKind, Namespace: c.ObjectNamespace, Name: c.ObjectName},
			From:   c.From, To: c.To, StepSeconds: max(int(c.Step/time.Second), 1), Reason: c.Reason, TakenAt: c.TakenAt, TakenBy: c.TakenBy, RefreshedAt: c.RefreshedAt,
			Series: []EvidenceViewLine{}}
		if sc == nil {
			v.Cut = []string{firstOf(why, "What you may see of the cluster's metrics cannot be asked now") + ": the chart's lines are left out."}
			out = append(out, v)
			continue
		}
		every := may(sc, everyNamespace)
		hidden := map[string]int{}
		refused := 0
		for _, l := range c.Lines {
			q := firstOf(l.Query, c.Query)
			switch {
			case !may(sc, q):
				refused++
				continue
			case l.Namespace != "":
				if !may(sc, fmt.Sprintf("up{namespace=%q}", l.Namespace)) {
					hidden[l.Namespace]++
					continue
				}
			case !every && !may(nodesOnly, q):
				refused++
				continue
			}
			vl := EvidenceViewLine{Name: l.Name, Role: l.Role, Points: make([]metrics.Point, 0, len(l.Points))}
			for _, p := range l.Points {
				vl.Points = append(vl.Points, metrics.Point{T: p.At, V: p.Value})
			}
			v.Series = append(v.Series, vl)
		}
		names := make([]string, 0, len(hidden))
		for ns := range hidden {
			names = append(names, ns)
		}
		sort.Strings(names)
		for _, ns := range names {
			v.Cut = append(v.Cut, fmt.Sprintf("%s of the namespace %s, which you may not see, %s left out.", lineWords(hidden[ns]), ns, isAre(hidden[ns])))
		}
		if refused > 0 {
			v.Cut = append(v.Cut, fmt.Sprintf("%s %s left out: you may not read %s series.", lineWords(refused), isAre(refused), theirIts(refused)))
		}
		out = append(out, v)
	}
	return out
}

func lineWords(n int) string {
	if n == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", n)
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

func theirIts(n int) string {
	if n == 1 {
		return "its"
	}
	return "their"
}
