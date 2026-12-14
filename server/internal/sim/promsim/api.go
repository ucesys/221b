package promsim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql"
	"github.com/prometheus/prometheus/promql/parser"
	"github.com/prometheus/prometheus/storage"
	"github.com/prometheus/prometheus/util/stats"
)

// The HTTP API, answered as Prometheus 3 answers it: the same envelope
// ({"status", "data", "warnings", "infos"} or {"status", "errorType",
// "error"}), the same HTTP codes, the same parameters and messages. The
// shapes were compared with a real Prometheus 3.12 (see the tests).

func (p *Prometheus) routes() {
	m := http.NewServeMux()
	for _, method := range []string{"GET", "POST"} {
		m.HandleFunc(method+" /api/v1/query", p.query)
		m.HandleFunc(method+" /api/v1/query_range", p.queryRange)
		m.HandleFunc(method+" /api/v1/series", p.seriesAPI)
		m.HandleFunc(method+" /api/v1/labels", p.labelNames)
	}
	m.HandleFunc("GET /api/v1/label/{name}/values", p.labelValues)
	m.HandleFunc("GET /api/v1/metadata", p.metadata)
	m.HandleFunc("GET /api/v1/targets", p.targets)
	m.HandleFunc("GET /api/v1/rules", p.rules)
	m.HandleFunc("GET /api/v1/alerts", p.alerts)
	m.HandleFunc("GET /api/v1/status/buildinfo", p.buildInfo)
	m.HandleFunc("GET /api/v1/status/runtimeinfo", p.runtimeInfo)
	m.HandleFunc("GET /api/v1/status/tsdb", p.tsdbStatus)
	m.HandleFunc("GET /api/v1/status/tsdb/blocks", p.tsdbBlocks)
	m.HandleFunc("GET /api/v1/status/flags", p.flags)
	m.HandleFunc("GET /api/v1/status/config", p.config)
	m.HandleFunc("GET /-/ready", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "Prometheus Server is Ready.\n") })
	m.HandleFunc("GET /-/healthy", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "Prometheus Server is Healthy.\n") })
	p.mux = m
}

// The error types of Prometheus's API.
const (
	errorBadData   = "bad_data"
	errorExec      = "execution"
	errorTimeout   = "timeout"
	errorCanceled  = "canceled"
	errorInternal  = "internal"
	errorNotFound  = "not_found"
	maxPoints      = 11000
	maxAnnotations = 10
)

type response struct {
	Status    string   `json:"status"`
	Data      any      `json:"data,omitempty"`
	ErrorType string   `json:"errorType,omitempty"`
	Error     string   `json:"error,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
	Infos     []string `json:"infos,omitempty"`
}

func respond(w http.ResponseWriter, data any, warnings, infos []string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(response{Status: "success", Data: data, Warnings: warnings, Infos: infos})
}

func respondError(w http.ResponseWriter, typ, msg string) {
	code := http.StatusInternalServerError
	switch typ {
	case errorBadData:
		code = http.StatusBadRequest
	case errorExec:
		code = http.StatusUnprocessableEntity
	case errorCanceled, errorTimeout:
		code = http.StatusServiceUnavailable
	case errorNotFound:
		code = http.StatusNotFound
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(response{Status: "error", ErrorType: typ, Error: msg})
}

func badParam(w http.ResponseWriter, name string, err error) {
	respondError(w, errorBadData, fmt.Sprintf("invalid parameter %q: %v", name, err))
}

// engineError is how Prometheus reports an error of the engine.
func engineError(w http.ResponseWriter, err error) {
	var timeout promql.ErrQueryTimeout
	var canceled promql.ErrQueryCanceled
	var storageErr promql.ErrStorage
	switch {
	case errors.As(err, &canceled), errors.Is(err, context.Canceled):
		respondError(w, errorCanceled, err.Error())
	case errors.As(err, &timeout), errors.Is(err, context.DeadlineExceeded):
		respondError(w, errorTimeout, err.Error())
	case errors.As(err, &storageErr):
		respondError(w, errorInternal, err.Error())
	default:
		respondError(w, errorExec, err.Error())
	}
}

// The bounds Prometheus takes for a missing start or end.
var (
	minTime = time.Unix(math.MinInt64/1000+62135596801, 0).UTC()
	maxTime = time.Unix(math.MaxInt64/1000-62135596801, 999999999).UTC()
)

func parseTime(s string) (time.Time, error) {
	if t, err := strconv.ParseFloat(s, 64); err == nil {
		sec, ns := math.Modf(t)
		ns = math.Round(ns*1000) / 1000
		return time.Unix(int64(sec), int64(ns*float64(time.Second))).UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("cannot parse %q to a valid timestamp", s)
}

func parseTimeParam(r *http.Request, name string, def time.Time) (time.Time, error) {
	v := r.FormValue(name)
	if v == "" {
		return def, nil
	}
	t, err := parseTime(v)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid time value for '%s': %w", name, err)
	}
	return t, nil
}

func parseDuration(s string) (time.Duration, error) {
	if d, err := strconv.ParseFloat(s, 64); err == nil {
		ts := d * float64(time.Second)
		if math.IsNaN(ts) || ts >= float64(math.MaxInt64) || ts < float64(math.MinInt64) {
			return 0, fmt.Errorf("cannot parse %q to a valid duration. It overflows int64", s)
		}
		return time.Duration(ts), nil
	}
	if d, err := model.ParseDuration(s); err == nil {
		return time.Duration(d), nil
	}
	return 0, fmt.Errorf("cannot parse %q to a valid duration", s)
}

func parseLimit(r *http.Request) (int, error) {
	s := r.FormValue("limit")
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("cannot parse %q to a valid limit", s)
	}
	if n < 0 {
		return 0, errors.New("limit must be non-negative")
	}
	return n, nil
}

// queryData is the data of a query's answer.
type queryData struct {
	ResultType parser.ValueType `json:"resultType"`
	Result     parser.Value     `json:"result"`
	Stats      stats.QueryStats `json:"stats,omitempty"`
}

// withTimeout applies the timeout parameter.
func withTimeout(r *http.Request) (context.Context, context.CancelFunc, error) {
	ctx := r.Context()
	if s := r.FormValue("timeout"); s != "" {
		d, err := parseDuration(s)
		if err != nil {
			return nil, nil, err
		}
		c, cancel := context.WithTimeout(ctx, d)
		return c, cancel, nil
	}
	c, cancel := context.WithCancel(ctx)
	return c, cancel, nil
}

func (p *Prometheus) query(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		respondError(w, errorBadData, err.Error())
		return
	}
	limit, err := parseLimit(r)
	if err != nil {
		badParam(w, "limit", err)
		return
	}
	ts, err := parseTimeParam(r, "time", p.now())
	if err != nil {
		badParam(w, "time", err)
		return
	}
	ctx, cancel, err := withTimeout(r)
	if err != nil {
		badParam(w, "timeout", err)
		return
	}
	defer cancel()
	q, err := p.engine.NewInstantQuery(ctx, p, nil, r.FormValue("query"), ts)
	if err != nil {
		badParam(w, "query", err)
		return
	}
	defer q.Close()
	p.answer(ctx, w, r, q, limit)
}

func (p *Prometheus) queryRange(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		respondError(w, errorBadData, err.Error())
		return
	}
	limit, err := parseLimit(r)
	if err != nil {
		badParam(w, "limit", err)
		return
	}
	start, err := parseTime(r.FormValue("start"))
	if err != nil {
		badParam(w, "start", err)
		return
	}
	end, err := parseTime(r.FormValue("end"))
	if err != nil {
		badParam(w, "end", err)
		return
	}
	if end.Before(start) {
		badParam(w, "end", errors.New("end timestamp must not be before start time"))
		return
	}
	step, err := parseDuration(r.FormValue("step"))
	if err != nil {
		badParam(w, "step", err)
		return
	}
	if step <= 0 {
		badParam(w, "step", errors.New("zero or negative query resolution step widths are not accepted. Try a positive integer"))
		return
	}
	if end.Sub(start)/step > maxPoints {
		respondError(w, errorBadData, "exceeded maximum resolution of 11,000 points per timeseries. Try decreasing the query resolution (?step=XX)")
		return
	}
	ctx, cancel, err := withTimeout(r)
	if err != nil {
		badParam(w, "timeout", err)
		return
	}
	defer cancel()
	q, err := p.engine.NewRangeQuery(ctx, p, nil, r.FormValue("query"), start, end, step)
	if err != nil {
		badParam(w, "query", err)
		return
	}
	defer q.Close()
	p.answer(ctx, w, r, q, limit)
}

func (p *Prometheus) answer(ctx context.Context, w http.ResponseWriter, r *http.Request, q promql.Query, limit int) {
	res := q.Exec(ctx)
	if res.Err != nil {
		engineError(w, res.Err)
		return
	}
	warnings, infos := res.Warnings.AsStrings(r.FormValue("query"), maxAnnotations, maxAnnotations)
	if limit > 0 {
		truncated := false
		switch v := res.Value.(type) {
		case promql.Vector:
			if len(v) > limit {
				res.Value, truncated = v[:limit], true
			}
		case promql.Matrix:
			if len(v) > limit {
				res.Value, truncated = v[:limit], true
			}
		}
		if truncated {
			warnings = append(warnings, "results truncated due to limit")
		}
	}
	d := queryData{ResultType: res.Value.Type(), Result: res.Value}
	if r.FormValue("stats") != "" {
		d.Stats = stats.NewQueryStats(q.Stats())
	}
	respond(w, d, emptyNil(warnings), emptyNil(infos))
}

func emptyNil(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

// matcherSets reads match[], refusing a set that would match every series.
func (p *Prometheus) matcherSets(r *http.Request) ([][]*labels.Matcher, error) {
	sets, err := p.parser.ParseMetricSelectors(r.Form["match[]"])
	if err != nil {
		return nil, err
	}
outer:
	for _, ms := range sets {
		for _, m := range ms {
			if m != nil && !m.Matches("") {
				continue outer
			}
		}
		return nil, errors.New("match[] must contain at least one non-empty matcher")
	}
	return sets, nil
}

func (p *Prometheus) timeRange(r *http.Request) (storage.Querier, error) {
	start, err := parseTimeParam(r, "start", minTime)
	if err != nil {
		return nil, err
	}
	end, err := parseTimeParam(r, "end", maxTime)
	if err != nil {
		return nil, err
	}
	return p.Querier(start.UnixMilli(), end.UnixMilli())
}

func (p *Prometheus) seriesAPI(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		respondError(w, errorBadData, err.Error())
		return
	}
	if len(r.Form["match[]"]) == 0 {
		respondError(w, errorBadData, "no match[] parameter provided")
		return
	}
	limit, err := parseLimit(r)
	if err != nil {
		badParam(w, "limit", err)
		return
	}
	q, err := p.timeRange(r)
	if err != nil {
		respondError(w, errorBadData, err.Error())
		return
	}
	sets, err := p.matcherSets(r)
	if err != nil {
		respondError(w, errorBadData, err.Error())
		return
	}
	seen := map[uint64]bool{}
	var found []labels.Labels
	for _, ms := range sets {
		ss := q.Select(r.Context(), true, nil, ms...)
		for ss.Next() {
			ls := ss.At().Labels()
			if h := ls.Hash(); !seen[h] {
				seen[h] = true
				found = append(found, ls)
			}
		}
	}
	sort.Slice(found, func(i, j int) bool { return labels.Compare(found[i], found[j]) < 0 })
	var warnings []string
	if limit > 0 && len(found) > limit {
		found, warnings = found[:limit], []string{"results truncated due to limit"}
	}
	if found == nil {
		found = []labels.Labels{}
	}
	respond(w, found, warnings, nil)
}

func (p *Prometheus) labelNames(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		respondError(w, errorBadData, err.Error())
		return
	}
	p.labelList(w, r, func(q storage.Querier, ms []*labels.Matcher) ([]string, error) {
		names, _, err := q.LabelNames(r.Context(), nil, ms...)
		return names, err
	})
}

func (p *Prometheus) labelValues(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		respondError(w, errorBadData, err.Error())
		return
	}
	name := r.PathValue("name")
	if strings.HasPrefix(name, "U__") {
		name = model.UnescapeName(name, model.ValueEncodingEscaping)
	}
	if !model.UTF8Validation.IsValidLabelName(name) {
		respondError(w, errorBadData, fmt.Sprintf("invalid label name: %q", name))
		return
	}
	p.labelList(w, r, func(q storage.Querier, ms []*labels.Matcher) ([]string, error) {
		vals, _, err := q.LabelValues(r.Context(), name, nil, ms...)
		return vals, err
	})
}

func (p *Prometheus) labelList(w http.ResponseWriter, r *http.Request, get func(storage.Querier, []*labels.Matcher) ([]string, error)) {
	limit, err := parseLimit(r)
	if err != nil {
		badParam(w, "limit", err)
		return
	}
	q, err := p.timeRange(r)
	if err != nil {
		respondError(w, errorBadData, err.Error())
		return
	}
	var sets [][]*labels.Matcher
	if len(r.Form["match[]"]) > 0 {
		if sets, err = p.matcherSets(r); err != nil {
			respondError(w, errorBadData, err.Error())
			return
		}
	} else {
		sets = [][]*labels.Matcher{nil}
	}
	set := map[string]bool{}
	for _, ms := range sets {
		vals, err := get(q, ms)
		if err != nil {
			respondError(w, errorExec, err.Error())
			return
		}
		for _, v := range vals {
			set[v] = true
		}
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	var warnings []string
	if limit > 0 && len(out) > limit {
		out, warnings = out[:limit], []string{"results truncated due to limit"}
	}
	respond(w, out, warnings, nil)
}

// metadata answers for the metrics the store holds now.
func (p *Prometheus) metadata(w http.ResponseWriter, r *http.Request) {
	limit, err := strconv.Atoi(firstOf(r.FormValue("limit"), "-1"))
	if err != nil {
		respondError(w, errorBadData, "limit must be a number")
		return
	}
	perMetric, err := strconv.Atoi(firstOf(r.FormValue("limit_per_metric"), "-1"))
	if err != nil {
		respondError(w, errorBadData, "limit_per_metric must be a number")
		return
	}
	now := p.now().UnixMilli()
	q, _ := p.Querier(now-p.Retention().Milliseconds(), now)
	names, _, _ := q.LabelValues(r.Context(), labels.MetricName, nil)
	want := r.FormValue("metric")
	out := map[string][]Metadata{}
	p.mu.RLock()
	for _, n := range names {
		if want != "" && n != want {
			continue
		}
		m, ok := p.meta[n]
		if !ok {
			m, ok = p.meta[familyOf(n)]
		}
		if !ok || perMetric == 0 {
			continue
		}
		if limit >= 0 && len(out) >= limit {
			break
		}
		out[n] = []Metadata{m}
	}
	p.mu.RUnlock()
	respond(w, out, nil, nil)
}

// familyOf is the family a sample of a summary or histogram belongs to,
// whose metadata it shares.
func familyOf(name string) string {
	for _, suffix := range []string{"_bucket", "_sum", "_count"} {
		if strings.HasSuffix(name, suffix) {
			return strings.TrimSuffix(name, suffix)
		}
	}
	return name
}

func firstOf(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

func (p *Prometheus) buildInfo(w http.ResponseWriter, _ *http.Request) {
	respond(w, map[string]string{
		"version":   Version,
		"revision":  "0000000000000000000000000000000000000000",
		"branch":    "HEAD",
		"buildUser": "221b-sim",
		"buildDate": "20261201-00:00:00",
		"goVersion": runtime.Version(),
	}, nil, nil)
}

func (p *Prometheus) runtimeInfo(w http.ResponseWriter, _ *http.Request) {
	now := p.now()
	started, _ := p.Started(now)
	respond(w, map[string]any{
		"startTime":           started.UTC().Format(time.RFC3339Nano),
		"CWD":                 "/prometheus",
		"hostname":            "prometheus-kube-prometheus-stack-prometheus-0",
		"serverTime":          now.UTC().Format(time.RFC3339Nano),
		"reloadConfigSuccess": true,
		"lastConfigTime":      started.UTC().Truncate(time.Second).Format(time.RFC3339),
		"corruptionCount":     0,
		"goroutineCount":      runtime.NumGoroutine(),
		"GOMAXPROCS":          runtime.GOMAXPROCS(0),
		"GOMEMLIMIT":          int64(math.MaxInt64),
		"GOGC":                "75",
		"GODEBUG":             "",
		"storageRetention":    model.Duration(p.Retention()).String(),
	}, nil, nil)
}

// The head and the blocks, as Prometheus's TSDB holds the samples: the
// head the last two to three hours, from the start of a two-hour range,
// and what is older in a block before it. The store keeps no blocks, so
// they are made up of what it holds; their sizes are estimates.

// headEdge is where the head begins: the start of the two-hour range an
// hour ago.
func headEdge(now time.Time) int64 {
	return now.Add(-time.Hour).Truncate(2 * time.Hour).UnixMilli()
}

// nameValue is an entry of the TSDB status's lists.
type nameValue struct {
	Name  string `json:"name"`
	Value uint64 `json:"value"`
}

func topOf(counts map[string]uint64, limit int) []nameValue {
	out := make([]nameValue, 0, len(counts))
	for k, v := range counts {
		out = append(out, nameValue{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Value != out[j].Value {
			return out[i].Value > out[j].Value
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// tsdbStatus is /api/v1/status/tsdb: the head's figures and the lists of
// its largest names and labels, ?limit= of each (10 unless set).
func (p *Prometheus) tsdbStatus(w http.ResponseWriter, r *http.Request) {
	limit := 10
	if s := r.FormValue("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			respondError(w, errorBadData, "limit must be a positive number")
			return
		}
		limit = n
	}
	now := p.now()
	t := now.UnixMilli()
	lo := headEdge(now)
	if o, ok := p.oldest(t); ok {
		lo = max(lo, o)
	}
	byName, byLabel, memory, byPair := map[string]uint64{}, map[string]uint64{}, map[string]uint64{}, map[string]uint64{}
	values := map[string]map[string]bool{}
	var numSeries, chunks uint64
	mint, maxt := int64(math.MaxInt64), int64(math.MinInt64)
	p.mu.RLock()
	for _, s := range p.series {
		first, ok := s.first(lo, t)
		if !ok {
			continue
		}
		numSeries++
		mint = min(mint, first)
		if at, _, ok := s.last(t, t-first); ok {
			maxt = max(maxt, at)
		}
		chunks += uint64(max(1, (t-first)/(120*max(s.step, p.opts.ScrapeInterval.Milliseconds()))))
		byName[s.lset.Get(labels.MetricName)]++
		s.lset.Range(func(l labels.Label) {
			byPair[l.Name+"="+l.Value]++
			if values[l.Name] == nil {
				values[l.Name] = map[string]bool{}
			}
			if !values[l.Name][l.Value] {
				values[l.Name][l.Value] = true
				byLabel[l.Name]++
				memory[l.Name] += uint64(len(l.Value))
			}
		})
	}
	p.mu.RUnlock()
	head := map[string]any{"numSeries": numSeries, "numLabelPairs": len(byPair), "chunkCount": chunks, "minTime": mint, "maxTime": maxt}
	if numSeries == 0 {
		// An empty head says nothing of time, as Thanos's answer does.
		head["minTime"], head["maxTime"] = 0, 0
	}
	respond(w, map[string]any{
		"headStats":                   head,
		"seriesCountByMetricName":     topOf(byName, limit),
		"labelValueCountByLabelName":  topOf(byLabel, limit),
		"memoryInBytesByLabelName":    topOf(memory, limit),
		"seriesCountByLabelValuePair": topOf(byPair, limit),
	}, nil, nil)
}

// block is an entry of /api/v1/status/tsdb/blocks.
type block struct {
	ULID    string `json:"ulid"`
	MinTime int64  `json:"minTime"`
	MaxTime int64  `json:"maxTime"`
	Stats   struct {
		NumSamples      uint64 `json:"numSamples"`
		NumFloatSamples uint64 `json:"numFloatSamples"`
		NumSeries       uint64 `json:"numSeries"`
		NumChunks       uint64 `json:"numChunks"`
	} `json:"stats"`
	Compaction struct {
		Level   int      `json:"level"`
		Sources []string `json:"sources"`
	} `json:"compaction"`
	Version int `json:"version"`
}

// tsdbBlocks is /api/v1/status/tsdb/blocks: what the store holds from
// before the head, as one block; none while it holds nothing older.
func (p *Prometheus) tsdbBlocks(w http.ResponseWriter, _ *http.Request) {
	now := p.now()
	t, edge := now.UnixMilli(), headEdge(now)
	blocks := []block{}
	if o, ok := p.oldest(t); ok && o < edge {
		var b block
		b.ULID = fmt.Sprintf("01J%023X", o)
		b.MinTime, b.MaxTime, b.Version = o, edge, 1
		b.Compaction.Level, b.Compaction.Sources = 1, []string{b.ULID}
		if edge-o > 2*time.Hour.Milliseconds() {
			b.Compaction.Level = 3
		}
		p.mu.RLock()
		for _, s := range p.series {
			first, ok := s.first(o, edge-1)
			if !ok {
				continue
			}
			n := uint64(1)
			if step := max(s.step, p.opts.ScrapeInterval.Milliseconds()); step > 0 {
				n = uint64((edge-first)/step) + 1
			}
			b.Stats.NumSeries++
			b.Stats.NumSamples += n
			b.Stats.NumChunks += max(1, n/120)
		}
		p.mu.RUnlock()
		b.Stats.NumFloatSamples = b.Stats.NumSamples
		blocks = append(blocks, b)
	}
	respond(w, map[string]any{"blocks": blocks}, nil, nil)
}

func (p *Prometheus) flags(w http.ResponseWriter, _ *http.Request) {
	respond(w, map[string]string{
		"agent":                       "false",
		"config.file":                 "/etc/prometheus/config_out/prometheus.env.yaml",
		"enable-feature":              "",
		"log.level":                   "info",
		"query.lookback-delta":        "5m",
		"query.max-concurrency":       "20",
		"query.max-samples":           "50000000",
		"query.timeout":               "2m",
		"storage.tsdb.path":           "/prometheus",
		"storage.tsdb.retention.size": "0B",
		"storage.tsdb.retention.time": model.Duration(p.Retention()).String(),
		"web.enable-admin-api":        "false",
		"web.enable-lifecycle":        "true",
		"web.external-url":            "http://kube-prometheus-stack-prometheus.monitoring:9090",
		"web.listen-address":          "0.0.0.0:9090",
		"web.route-prefix":            "/",
	}, nil, nil)
}

// config is the configuration as Prometheus shows it: the global
// intervals, and a scrape job for each job the store has targets of.
func (p *Prometheus) config(w http.ResponseWriter, _ *http.Request) {
	iv := model.Duration(p.opts.ScrapeInterval).String()
	var b strings.Builder
	fmt.Fprintf(&b, "global:\n  scrape_interval: %s\n  scrape_timeout: 10s\n  scrape_protocols:\n  - OpenMetricsText1.0.0\n  - OpenMetricsText0.0.1\n  - PrometheusText1.0.0\n  - PrometheusText0.0.4\n  evaluation_interval: %s\n", iv, iv)
	fmt.Fprintf(&b, "  external_labels:\n    prometheus: monitoring/kube-prometheus-stack-prometheus\n    prometheus_replica: prometheus-kube-prometheus-stack-prometheus-0\n")
	b.WriteString("scrape_configs:\n")
	for _, t := range p.targetList(p.now()) {
		if strings.Contains(b.String(), "job_name: "+t.ScrapePool+"\n") {
			continue
		}
		fmt.Fprintf(&b, "- job_name: %s\n  honor_labels: %t\n  scrape_interval: %s\n  scrape_timeout: 10s\n  metrics_path: /metrics\n  scheme: http\n", t.ScrapePool, honorsLabels(t.Labels["job"]), iv)
	}
	respond(w, map[string]string{"yaml": b.String()}, nil, nil)
}

// honorsLabels says which jobs keep the labels their targets send, as
// kube-prometheus-stack scrapes kube-state-metrics and the kubelet.
func honorsLabels(job string) bool { return job == "kube-state-metrics" || job == "kubelet" }

// target is one entry of /api/v1/targets.
type target struct {
	DiscoveredLabels   map[string]string `json:"discoveredLabels"`
	Labels             map[string]string `json:"labels"`
	ScrapePool         string            `json:"scrapePool"`
	ScrapeURL          string            `json:"scrapeUrl"`
	GlobalURL          string            `json:"globalUrl"`
	LastError          string            `json:"lastError"`
	LastScrape         string            `json:"lastScrape"`
	LastScrapeDuration float64           `json:"lastScrapeDuration"`
	Health             string            `json:"health"`
	ScrapeInterval     string            `json:"scrapeInterval"`
	ScrapeTimeout      string            `json:"scrapeTimeout"`
}

// targetList is the targets of the store: a target for each series of up
// with a sample within the lookback; its health is the last value of up.
// A target whose up has ended is no longer scraped, and is not listed.
func (p *Prometheus) targetList(now time.Time) []target {
	iv := model.Duration(p.opts.ScrapeInterval).String()
	t := now.UnixMilli()
	p.mu.RLock()
	defer p.mu.RUnlock()
	var out []target
	for _, s := range p.series {
		if s.lset.Get(labels.MetricName) != "up" {
			continue
		}
		at, v, ok := s.last(t, (5 * time.Minute).Milliseconds())
		if !ok || math.IsNaN(v) {
			continue
		}
		lbl := s.lset.Map()
		delete(lbl, labels.MetricName)
		if p.cluster.Name != "" {
			delete(lbl, p.cluster.Name)
		}
		inst, job := lbl["instance"], lbl["job"]
		pool := job
		if ns, svc := lbl["namespace"], firstOf(lbl["service"], job); ns != "" {
			pool = "serviceMonitor/" + ns + "/" + svc + "/0"
		}
		tg := target{
			DiscoveredLabels: map[string]string{"__address__": inst, "__metrics_path__": "/metrics", "__scheme__": "http", "__scrape_interval__": iv, "__scrape_timeout__": "10s", "job": job},
			Labels:           lbl, ScrapePool: pool,
			ScrapeURL: "http://" + inst + "/metrics", GlobalURL: "http://" + inst + "/metrics",
			LastScrape: time.UnixMilli(at).UTC().Format(time.RFC3339Nano), LastScrapeDuration: 0.012,
			Health: "up", ScrapeInterval: iv, ScrapeTimeout: "10s",
		}
		if v == 0 {
			tg.Health, tg.LastError = "down", fmt.Sprintf("Get \"%s\": dial tcp %s: connect: connection refused", tg.ScrapeURL, inst)
		}
		out = append(out, tg)
	}
	return out
}

func (p *Prometheus) targets(w http.ResponseWriter, r *http.Request) {
	state := strings.ToLower(r.FormValue("state"))
	data := map[string]any{"activeTargets": []target{}, "droppedTargets": []any{}}
	if state == "" || state == "any" || state == "active" {
		if list := p.targetList(p.now()); len(list) > 0 {
			data["activeTargets"] = list
		}
	}
	if state == "active" {
		data["droppedTargetCounts"] = nil
	} else {
		data["droppedTargetCounts"] = map[string]int{}
	}
	if state == "dropped" {
		delete(data, "activeTargets")
	}
	respond(w, data, nil, nil)
}

// alert is one alert of a rule, as /api/v1/alerts and /api/v1/rules list it.
type alert struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	State       string            `json:"state"`
	ActiveAt    string            `json:"activeAt"`
	Value       string            `json:"value"`
}

type ruleState struct {
	State          string            `json:"state"`
	Name           string            `json:"name"`
	Query          string            `json:"query"`
	Duration       float64           `json:"duration"`
	KeepFiringFor  float64           `json:"keepFiringFor"`
	Labels         map[string]string `json:"labels"`
	Annotations    map[string]string `json:"annotations"`
	Alerts         []alert           `json:"alerts"`
	Health         string            `json:"health"`
	EvaluationTime float64           `json:"evaluationTime"`
	LastEvaluation string            `json:"lastEvaluation"`
	Type           string            `json:"type"`
}

type ruleGroup struct {
	Name           string      `json:"name"`
	File           string      `json:"file"`
	Rules          []ruleState `json:"rules"`
	Interval       float64     `json:"interval"`
	Limit          int         `json:"limit"`
	EvaluationTime float64     `json:"evaluationTime"`
	LastEvaluation string      `json:"lastEvaluation"`
}

// evaluate works out a rule's alerts now, over its script's own series:
// each series its expression returns now is an alert, active since the
// first of the evaluations in an unbroken run up to now, and firing once
// that is as long ago as the rule's hold time.
func (p *Prometheus) evaluate(ctx context.Context, owner string, r rule, now time.Time) ([]alert, error) {
	step := p.opts.ScrapeInterval
	end := now.Truncate(time.Millisecond)
	start := end.Add(-(r.hold + time.Hour)).Truncate(step)
	if start.After(end) {
		start = end
	}
	// A script's rules read its own series (alertseries.go).
	q, err := p.engine.NewRangeQuery(ctx, p.own(owner), nil, r.expr, start, end, step)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	res := q.Exec(ctx)
	if res.Err != nil {
		return nil, res.Err
	}
	m, err := res.Matrix()
	if err != nil {
		return nil, err
	}
	// The evaluations of the range, newest last.
	var evals []int64
	for t := start; !t.After(end); t = t.Add(step) {
		evals = append(evals, t.UnixMilli())
	}
	var out []alert
	for _, s := range m {
		if len(s.Floats) == 0 || s.Floats[len(s.Floats)-1].T != evals[len(evals)-1] {
			continue
		}
		// Walk back while the series was there at every evaluation.
		active := len(evals) - 1
		j := len(s.Floats) - 1
		for active > 0 && j > 0 && s.Floats[j-1].T == evals[active-1] {
			active--
			j--
		}
		activeAt := time.UnixMilli(evals[active]).UTC()
		lbl := s.Metric.Map()
		delete(lbl, labels.MetricName)
		for k, v := range r.labels {
			lbl[k] = v
		}
		lbl["alertname"] = r.name
		state := "pending"
		if now.Sub(activeAt) >= r.hold {
			state = "firing"
		}
		ann := map[string]string{}
		for k, v := range r.annotations {
			ann[k] = v
		}
		out = append(out, alert{Labels: lbl, Annotations: ann, State: state, ActiveAt: activeAt.Format(time.RFC3339Nano), Value: strconv.FormatFloat(s.Floats[len(s.Floats)-1].F, 'e', -1, 64)})
	}
	sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i].Labels) < fmt.Sprint(out[j].Labels) })
	return out, nil
}

// ruleGroups evaluates every rule of the running scenarios now, a group a
// scenario.
func (p *Prometheus) ruleGroups(ctx context.Context) []ruleGroup {
	now := p.now()
	last := now.Truncate(p.opts.ScrapeInterval).UTC().Format(time.RFC3339Nano)
	p.mu.RLock()
	var names []string
	for name, sc := range p.loaded {
		if len(sc.rules) > 0 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	scripts := make([]*script, len(names))
	for i, n := range names {
		scripts[i] = p.loaded[n]
	}
	p.mu.RUnlock()
	var out []ruleGroup
	for _, sc := range scripts {
		g := ruleGroup{Name: sc.name, File: "/etc/prometheus/rules/prometheus-kube-prometheus-stack-prometheus-rulefiles-0/" + sc.name + ".yaml", Interval: p.opts.ScrapeInterval.Seconds(), LastEvaluation: last, EvaluationTime: 0.001}
		for _, r := range sc.rules {
			st := ruleState{Name: r.name, Query: r.parsed.String(), Duration: r.hold.Seconds(), Labels: r.labels, Annotations: r.annotations, Alerts: []alert{}, Health: "ok", EvaluationTime: 0.0005, LastEvaluation: last, Type: "alerting", State: "inactive"}
			alerts, err := p.evaluate(ctx, sc.name, r, now)
			if err != nil {
				st.Health = "err"
			}
			for _, a := range alerts {
				st.Alerts = append(st.Alerts, a)
				if a.State == "firing" {
					st.State = "firing"
				} else if st.State != "firing" {
					st.State = "pending"
				}
			}
			g.Rules = append(g.Rules, st)
		}
		out = append(out, g)
	}
	return out
}

func (p *Prometheus) rules(w http.ResponseWriter, r *http.Request) {
	typ := strings.ToLower(r.FormValue("type"))
	if typ != "" && typ != "alert" && typ != "record" {
		respondError(w, errorBadData, fmt.Sprintf("not supported value %q", typ))
		return
	}
	exclude := r.FormValue("exclude_alerts") == "true"
	groups := []ruleGroup{}
	for _, g := range p.ruleGroups(r.Context()) {
		if typ == "record" {
			continue
		}
		if exclude {
			for i := range g.Rules {
				g.Rules[i].Alerts = nil
			}
		}
		groups = append(groups, g)
	}
	respond(w, map[string]any{"groups": groups}, nil, nil)
}

func (p *Prometheus) alerts(w http.ResponseWriter, r *http.Request) {
	list := []alert{}
	for _, g := range p.ruleGroups(r.Context()) {
		for _, rs := range g.Rules {
			list = append(list, rs.Alerts...)
		}
	}
	respond(w, map[string]any{"alerts": list}, nil, nil)
}
