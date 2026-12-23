package metrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/promscope"
)

// --- The drawers' charts, answered (MX-09) ---

// The states of one chart.
const (
	ChartReady = "ready" // it has series to draw (Cut says what the limits cut)
	ChartEmpty = "empty" // its queries matched nothing
	// ChartWaiting: its queries matched nothing, and the store started too
	// short a time before the window ended to hold two scrapes (Reach.Waiting).
	ChartWaiting = "waiting"
	ChartRefused = "refused" // the asker may not read its series
	ChartTimeout = "timeout" // the store did not answer in time
	ChartBusy    = "busy"    // too many queries were under way on the cluster
	ChartFailed  = "failed"  // the store refused it or could not be reached
)

// ChartAnswer is one chart with its series, or why it has none.
type ChartAnswer struct {
	Chart
	State string `json:"state"`
	// Message says why a chart has no series: which metric matched
	// nothing, what the store answered, what the asker may not read.
	Message string `json:"message,omitempty"`
	// Metrics are the metrics its main lines read.
	Metrics []string `json:"metrics"`
	// Series are what it draws.
	Series []ChartSeries `json:"series"`
	// Queries are the queries as the catalogue writes them, before they
	// were narrowed to the asker.
	Queries []string `json:"queries"`
	// Cut says what the limits cut from the answers, in words.
	Cut []string `json:"cut,omitempty"`
	// Spread says the lines are the highest, the median and the lowest of
	// that many series, which were more than MaxLines.
	Spread int `json:"spread,omitempty"`
	// Reach is how far back the store's data reaches, where it says; the
	// span of the window before it is drawn hatched.
	Reach *Reach `json:"reach,omitempty"`
	// WaitSeconds is, for a chart that waits, how long after the store's
	// start it may match nothing (Reach.WaitFor).
	WaitSeconds int `json:"waitSeconds,omitempty"`
}

// ChartSeries is one line of a chart.
type ChartSeries struct {
	// Line is the catalogue's line it comes from, and Role how it is
	// drawn; Name is its name in the legend: the line's, or the value of
	// the label that tells the line's series apart.
	Line string `json:"line"`
	Role string `json:"role"`
	Name string `json:"name"`
	// Points are [seconds, "value"], as Prometheus writes them.
	Points []Point `json:"points"`
}

// UnmarshalJSON reads a point as Prometheus writes it: [seconds, "value"].
func (p *Point) UnmarshalJSON(b []byte) error {
	var pair []json.RawMessage
	if err := json.Unmarshal(b, &pair); err != nil {
		return err
	}
	pt, _, err := parsePoint(pair)
	if err != nil {
		return err
	}
	*p = pt
	return nil
}

// MaxLines is the most series a line draws one by one: above it, the
// highest, the median and the lowest at each moment.
const MaxLines = 10

// queryRanger is what Charts asks: the Client.
type queryRanger interface {
	QueryRange(ctx context.Context, s Scoper, query string, r Range) (Result, error)
}

// chartParallel is how many of one drawer's queries go at once, well under
// a cluster's limit, so that one drawer leaves room for the rest.
const chartParallel = 4

// Charts answers the charts over the window, every query narrowed by the
// scoper, a few at a time. Each answer carries the store's reach (nil:
// the store does not say it, and the charts answer as they always have);
// a chart that matched nothing in a store too young for two scrapes waits.
func Charts(ctx context.Context, c queryRanger, s Scoper, charts []Chart, w Window, reach *Reach) []ChartAnswer {
	type job struct{ chart, line int }
	var jobs []job
	for i, ch := range charts {
		for j := range ch.Lines {
			jobs = append(jobs, job{i, j})
		}
	}
	results := make([][]lineResult, len(charts))
	for i, ch := range charts {
		results[i] = make([]lineResult, len(ch.Lines))
	}
	r := Range{Start: w.Start, End: w.End, Step: w.Step}
	sem := make(chan struct{}, chartParallel)
	var wg sync.WaitGroup
	for _, jb := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(jb job) {
			defer wg.Done()
			defer func() { <-sem }()
			lr := r
			if l := charts[jb.chart].Lines[jb.line]; l.Step > 0 {
				lr.Step = l.Step
			}
			res, err := c.QueryRange(ctx, s, charts[jb.chart].Lines[jb.line].Query, lr)
			results[jb.chart][jb.line] = lineResult{res: res, err: err}
		}(jb)
	}
	wg.Wait()
	out := make([]ChartAnswer, len(charts))
	for i, ch := range charts {
		out[i] = answer(ch, results[i])
		out[i].reached(reach, w)
	}
	return out
}

// reached gives an answer the store's reach, and the waiting state to a
// chart that matched nothing in a young store; one whose window ends
// before the store's data begins says so.
func (a *ChartAnswer) reached(r *Reach, w Window) {
	if r == nil {
		return
	}
	a.Reach = r
	if a.State != ChartEmpty {
		return
	}
	step := w.Step
	for _, l := range a.Lines {
		step = max(step, l.Step)
	}
	switch {
	case r.Waiting(w.End, step):
		a.State, a.Message = ChartWaiting, r.WaitingText(w.End, step)
		a.WaitSeconds = int(r.WaitFor(step) / time.Second)
	case !w.End.After(r.From):
		a.Message += ": this window ends before the store's data begins (" + r.BeforeText() + ")"
	}
}

type lineResult struct {
	res Result
	err error
}

// answer makes a chart's answer of its lines' results.
func answer(ch Chart, lines []lineResult) ChartAnswer {
	a := ChartAnswer{Chart: ch, Metrics: MetricsOf(ch), Series: []ChartSeries{}}
	for _, l := range ch.Lines {
		a.Queries = append(a.Queries, l.Query)
	}
	var firstErr error
	mainHas := false
	for j, l := range ch.Lines {
		lr := lines[j]
		if lr.err != nil {
			if l.Main && firstErr == nil {
				firstErr = lr.err
			}
			continue
		}
		a.Cut = append(a.Cut, lr.res.Cut...)
		series := slices.DeleteFunc(slices.Clone(lr.res.Series), func(s Series) bool { return len(s.Points) == 0 })
		if len(series) == 0 {
			continue
		}
		if l.Main {
			mainHas = true
		}
		if l.By == BySeries {
			// Series of an application's gauge are not alike: the highest
			// are kept, and the rest said.
			if n := len(series); n > MaxLines {
				sort.SliceStable(series, func(x, y int) bool { return last(series[x]) > last(series[y]) })
				series = series[:MaxLines]
				a.Cut = append(a.Cut, fmt.Sprintf("%d of %d series: the answer was cut to %d, the highest first", MaxLines, n, MaxLines))
			}
			names := seriesNames(series)
			for i, s := range series {
				a.Series = append(a.Series, ChartSeries{Line: l.Key, Role: l.Role, Name: names[i], Points: s.Points})
			}
			continue
		}
		if l.By != "" && len(series) > MaxLines {
			a.Spread = len(series)
			a.Series = append(a.Series, spread(l, series)...)
			continue
		}
		sort.SliceStable(series, func(x, y int) bool { return series[x].Labels[l.By] < series[y].Labels[l.By] })
		for _, s := range series {
			name := l.Name
			if l.By != "" && s.Labels[l.By] != "" {
				name = s.Labels[l.By]
				if l.Labelled {
					name = l.By + " " + name
				}
			}
			a.Series = append(a.Series, ChartSeries{Line: l.Key, Role: l.Role, Name: name, Points: s.Points})
		}
	}
	a.Cut = slices.Compact(a.Cut)
	switch {
	case mainHas:
		a.State = ChartReady
	case firstErr != nil:
		a.State, a.Message = stateOf(firstErr)
		a.Series = []ChartSeries{}
	default:
		a.State = ChartEmpty
		a.Message = "No series matched " + strings.Join(a.Metrics, ", ")
		a.Series = []ChartSeries{}
	}
	return a
}

// stateOf is the state of a chart whose query failed, and its words.
func stateOf(err error) (string, string) {
	var te *TimeoutError
	var be *BusyError
	switch {
	case errors.Is(err, promscope.ErrRefused):
		msg := strings.TrimPrefix(err.Error(), promscope.ErrRefused.Error()+": ")
		if msg != "" {
			msg = strings.ToUpper(msg[:1]) + msg[1:]
		}
		return ChartRefused, msg
	case errors.As(err, &te):
		return ChartTimeout, fmt.Sprintf("Cut off after %s: the store took too long to answer", te.After)
	case errors.As(err, &be):
		return ChartBusy, err.Error()
	}
	return ChartFailed, err.Error()
}

// last is a series' newest value.
func last(s Series) float64 {
	if len(s.Points) == 0 || math.IsNaN(s.Points[len(s.Points)-1].V) {
		return math.Inf(-1)
	}
	return s.Points[len(s.Points)-1].V
}

// spread is the highest, the median and the lowest of many series at each
// moment: what a workload of more than MaxLines pods draws.
func spread(l Line, series []Series) []ChartSeries {
	at := map[int64][]float64{}
	for _, s := range series {
		for _, p := range s.Points {
			if !math.IsNaN(p.V) {
				at[p.T.UnixMilli()] = append(at[p.T.UnixMilli()], p.V)
			}
		}
	}
	times := make([]int64, 0, len(at))
	for t := range at {
		times = append(times, t)
	}
	slices.Sort(times)
	hi, med, lo := make([]Point, 0, len(times)), make([]Point, 0, len(times)), make([]Point, 0, len(times))
	for _, t := range times {
		vs := at[t]
		slices.Sort(vs)
		tt := time.UnixMilli(t).UTC()
		m := vs[len(vs)/2]
		if len(vs)%2 == 0 {
			m = (vs[len(vs)/2-1] + vs[len(vs)/2]) / 2
		}
		hi = append(hi, Point{T: tt, V: vs[len(vs)-1]})
		med = append(med, Point{T: tt, V: m})
		lo = append(lo, Point{T: tt, V: vs[0]})
	}
	return []ChartSeries{
		{Line: l.Key, Role: l.Role, Name: "highest", Points: hi},
		{Line: l.Key, Role: l.Role, Name: "median", Points: med},
		{Line: l.Key, Role: l.Role, Name: "lowest", Points: lo},
	}
}
