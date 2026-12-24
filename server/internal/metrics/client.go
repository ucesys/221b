package metrics

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/certpin"
	"github.com/ucesys/221b/server/internal/credentials"
)

// Scoper narrows a query to what its asker may see before it leaves the
// console (MX-06): the namespaces the person or identity may see, and the
// cluster's label on a shared store; it refuses a query it cannot narrow.
// The client sends no query that has not passed one, and there is no
// pass-through in the server: the real one is promscope's.
type Scoper interface {
	Scope(ctx context.Context, query string) (string, error)
}

// MatchScoper is a Scoper that narrows a series selector of the series
// endpoint (match[]) its own way (promscope.Scoper.ScopeMatch). Where the
// scoper has it, Series and Metadata use it in place of Scope.
type MatchScoper interface {
	ScopeMatch(ctx context.Context, selector string) (string, error)
}

// Transport reaches a store: one GET of a path of its HTTP API.
type Transport interface {
	Get(ctx context.Context, path string, params url.Values) (Response, error)
	// Key names the store and the way it is reached, for the cache.
	Key() string
}

// Response is a store's answer: its HTTP status and body.
type Response struct {
	Status int
	Body   []byte
}

// The errors a request ends with.
var (
	// ErrDisabled: the chart's metrics.enabled is off, and the console
	// asks no cluster for metrics (MX-04).
	ErrDisabled = errors.New("metrics are off: the chart's metrics.enabled is false, so the console asks no cluster for metrics")
	// ErrNoSource: the cluster has no metrics source, or it is None.
	ErrNoSource = errors.New("this cluster has no metrics source: a SuperAdmin sets one in Administration › Observability")
	// ErrNoScoper: a query was given no scoper, and is not sent.
	ErrNoScoper = errors.New("a metrics query must be narrowed to its asker before it is sent, and this one was given nothing to narrow it")
	// ErrBusy: the cluster's queries in flight are at their limit, and
	// this one waited as long as it may (MX-07).
	ErrBusy = errors.New("too many metric queries are under way on this cluster")
)

// TimeoutError is a request cut off at its time limit (MX-07).
type TimeoutError struct{ After time.Duration }

func (e *TimeoutError) Error() string {
	return fmt.Sprintf("the metrics store did not answer within %s, and the query was cut off: ask for a shorter window or fewer series", e.After)
}

// BusyError says how long a request waited for its turn.
type BusyError struct{ Waited time.Duration }

func (e *BusyError) Error() string {
	return fmt.Sprintf("%s: this one waited %s for its turn and gave up; try again in a moment", ErrBusy, e.Waited)
}

func (e *BusyError) Unwrap() error { return ErrBusy }

// StoreError is an answer that is not a result: the store's own error, or
// a status that is not its API's.
type StoreError struct {
	Status int
	// Type is Prometheus's errorType (bad_data, execution, timeout…), ""
	// for an answer that is not its API's.
	Type    string
	Message string
	// TooLarge says the answer was past MaxBody, and was not read: one to
	// fewer series or a shorter window may be.
	TooLarge bool
}

func (e *StoreError) Error() string {
	switch {
	case e.Type != "":
		return fmt.Sprintf("the metrics store refused the query (%s): %s", e.Type, e.Message)
	case e.Message != "":
		return fmt.Sprintf("the metrics store answered %d: %s", e.Status, e.Message)
	}
	return fmt.Sprintf("the metrics store answered %d", e.Status)
}

// Limits bound every request (MX-07). The zero value of a field is its
// default.
type Limits struct {
	// Timeout cuts a request off; it is also sent as the query's timeout.
	Timeout time.Duration
	// MaxSeries caps the series of an answer, MaxPoints its points in all,
	// MaxPointsPerSeries a range's points in each series (the step widens
	// to fit, as Prometheus itself refuses more than 11,000).
	MaxSeries          int
	MaxPoints          int
	MaxPointsPerSeries int
	// InFlight is how many requests may be under way on one cluster; one
	// over it waits up to Wait for its turn, then gives up.
	InFlight int
	Wait     time.Duration
	// CacheFor is how long an answer is reused; CacheEntries and
	// CacheBytes bound what one cluster keeps.
	CacheFor     time.Duration
	CacheEntries int
	CacheBytes   int
	// MaxBody is the largest answer read.
	MaxBody int64
	// MaxURL is the longest request sent: a query goes as a URL parameter,
	// for a POST through the service proxy needs create on services/proxy,
	// which the console is not granted, so one too long is refused.
	MaxURL int
}

// DefaultLimits are the limits as built in.
var DefaultLimits = Limits{
	Timeout: 20 * time.Second, MaxSeries: 1000, MaxPoints: 250_000, MaxPointsPerSeries: 11_000,
	InFlight: 8, Wait: 5 * time.Second, CacheFor: 15 * time.Second, CacheEntries: 256, CacheBytes: 16 << 20, MaxBody: 32 << 20, MaxURL: 8 << 10,
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits
	if l.Timeout > 0 {
		d.Timeout = l.Timeout
	}
	if l.MaxSeries > 0 {
		d.MaxSeries = l.MaxSeries
	}
	if l.MaxPoints > 0 {
		d.MaxPoints = l.MaxPoints
	}
	if l.MaxPointsPerSeries > 1 {
		d.MaxPointsPerSeries = l.MaxPointsPerSeries
	}
	if l.InFlight > 0 {
		d.InFlight = l.InFlight
	}
	if l.Wait > 0 {
		d.Wait = l.Wait
	}
	if l.CacheFor != 0 {
		d.CacheFor = l.CacheFor
	}
	if l.CacheEntries > 0 {
		d.CacheEntries = l.CacheEntries
	}
	if l.CacheBytes > 0 {
		d.CacheBytes = l.CacheBytes
	}
	if l.MaxBody > 0 {
		d.MaxBody = l.MaxBody
	}
	if l.MaxURL > 0 {
		d.MaxURL = l.MaxURL
	}
	return d
}

// Client asks one cluster's store. Make it with Service.Client, or
// NewClient in tests.
type Client struct {
	t     Transport
	lim   Limits
	gate  *gate
	cache *cache
	// fresh skips the cache's answers (and still keeps its own there): a
	// source's test asks the store as it is now (Fresh).
	fresh bool
	now   func() time.Time
}

// Fresh is the client asking the store each time, past the cache, whose
// answers it still refreshes: a test of a source says what the store
// answers now, not what it answered up to 15 s ago.
func (c *Client) Fresh() *Client {
	f := *c
	f.fresh = true
	return &f
}

// NewClient asks the store t reaches, within lim; gate and cache are the
// cluster's own (nil makes new ones), so that every client of one cluster
// shares its limit on requests in flight and its cache.
func NewClient(t Transport, lim Limits, g *gate, c *cache, now func() time.Time) *Client {
	lim = lim.withDefaults()
	if g == nil {
		g = newGate(lim.InFlight)
	}
	if c == nil {
		c = newCache(lim.CacheEntries, lim.CacheBytes)
	}
	if now == nil {
		now = time.Now
	}
	return &Client{t: t, lim: lim, gate: g, cache: c, now: now}
}

// Point is one sample: when, and its value.
type Point struct {
	T time.Time
	V float64
}

// MarshalJSON writes a point as Prometheus does: [seconds, "value"].
func (p Point) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{float64(p.T.UnixMilli()) / 1000, strconv.FormatFloat(p.V, 'f', -1, 64)})
}

// Series is a series' labels, its metric's name under __name__, and its
// points: one for an instant query.
type Series struct {
	Labels map[string]string `json:"metric"`
	Points []Point           `json:"points"`
}

// Result is a query's answer.
type Result struct {
	// Type is vector, matrix, scalar or string.
	Type   string   `json:"resultType"`
	Series []Series `json:"series"`
	// Scalar is a scalar's or a string's value.
	Scalar *Point `json:"scalar,omitempty"`
	Text   string `json:"text,omitempty"`
	// Warnings are the store's own.
	Warnings []string `json:"warnings,omitempty"`
	// Cut says what the limits cut from the answer, in words; empty when
	// it is whole.
	Cut []string `json:"cut,omitempty"`
}

// Range is a query over time.
type Range struct {
	Start, End time.Time
	Step       time.Duration
}

// Query is a value now (at zero) or at a moment.
func (c *Client) Query(ctx context.Context, s Scoper, query string, at time.Time) (Result, error) {
	q, err := scope(ctx, s, query)
	if err != nil {
		return Result{}, err
	}
	p := url.Values{"query": {q}, "timeout": {promDuration(c.lim.Timeout)}, "limit": {strconv.Itoa(c.lim.MaxSeries + 1)}}
	if !at.IsZero() {
		p.Set("time", promTime(at))
	}
	return c.result(ctx, "/api/v1/query", p, nil)
}

// QueryRange is a query over a range. A step that would give a series more
// points than the limit is widened, and the result says so.
func (c *Client) QueryRange(ctx context.Context, s Scoper, query string, r Range) (Result, error) {
	if !r.End.After(r.Start) || r.Step <= 0 {
		return Result{}, &StoreError{Status: http.StatusBadRequest, Type: "bad_data", Message: "a range needs an end after its start and a step"}
	}
	q, err := scope(ctx, s, query)
	if err != nil {
		return Result{}, err
	}
	var cut []string
	if n := int(r.End.Sub(r.Start)/r.Step) + 1; n > c.lim.MaxPointsPerSeries {
		step := (r.End.Sub(r.Start) + time.Duration(c.lim.MaxPointsPerSeries-2)) / time.Duration(c.lim.MaxPointsPerSeries-1)
		step = step.Round(time.Second)
		if step < time.Second {
			step = time.Second
		}
		for int(r.End.Sub(r.Start)/step)+1 > c.lim.MaxPointsPerSeries {
			step += time.Second
		}
		cut = append(cut, fmt.Sprintf("the step was widened from %s to %s, so that a series has at most %d points", r.Step, step, c.lim.MaxPointsPerSeries))
		r.Step = step
	}
	p := url.Values{"query": {q}, "start": {promTime(r.Start)}, "end": {promTime(r.End)}, "step": {promDuration(r.Step)},
		"timeout": {promDuration(c.lim.Timeout)}, "limit": {strconv.Itoa(c.lim.MaxSeries + 1)}}
	return c.result(ctx, "/api/v1/query_range", p, cut)
}

// Series lists the series that match the selectors, each narrowed by the
// scoper, between start and end (zero: the store's default).
func (c *Client) Series(ctx context.Context, s Scoper, match []string, start, end time.Time) ([]map[string]string, []string, error) {
	if len(match) == 0 {
		return nil, nil, &StoreError{Status: http.StatusBadRequest, Type: "bad_data", Message: "name at least one series selector"}
	}
	p := url.Values{"limit": {strconv.Itoa(c.lim.MaxSeries + 1)}}
	for _, m := range match {
		q, err := scopeMatch(ctx, s, m)
		if err != nil {
			return nil, nil, err
		}
		p.Add("match[]", q)
	}
	if !start.IsZero() {
		p.Set("start", promTime(start))
	}
	if !end.IsZero() {
		p.Set("end", promTime(end))
	}
	var out []map[string]string
	warn, err := c.data(ctx, "/api/v1/series", p, &out)
	if err != nil {
		return nil, nil, err
	}
	if len(out) > c.lim.MaxSeries {
		warn = append(warn, fmt.Sprintf("only the first %d series are listed: the answer was cut to the cap", c.lim.MaxSeries))
		out = out[:c.lim.MaxSeries]
	}
	return out, warn, nil
}

// Metadata is what a metric means: its type, help text and unit. The
// metric's name passes the scoper as a query, so that a family the asker
// may not read is refused; what it is rewritten to is not used, for the
// store's metadata has no labels to narrow.
func (c *Client) Metadata(ctx context.Context, s Scoper, metric string) ([]Metadata, error) {
	if !metricName.MatchString(metric) {
		return nil, &StoreError{Status: http.StatusBadRequest, Type: "bad_data", Message: "give one metric's name"}
	}
	if _, err := scopeMatch(ctx, s, metric); err != nil {
		return nil, err
	}
	var out map[string][]Metadata
	if _, err := c.data(ctx, "/api/v1/metadata", url.Values{"metric": {metric}, "limit": {"1"}}, &out); err != nil {
		return nil, err
	}
	return out[metric], nil
}

// Metadata is one metric's type, help text and unit.
type Metadata struct {
	Type string `json:"type"`
	Help string `json:"help"`
	Unit string `json:"unit"`
}

// metricName is a metric's name.
var metricName = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)

func scope(ctx context.Context, s Scoper, query string) (string, error) {
	if s == nil {
		return "", ErrNoScoper
	}
	return s.Scope(ctx, query)
}

// scopeMatch narrows a series selector: by the scoper's ScopeMatch where it
// has one, else as a query.
func scopeMatch(ctx context.Context, s Scoper, selector string) (string, error) {
	if m, ok := s.(MatchScoper); ok && s != nil {
		return m.ScopeMatch(ctx, selector)
	}
	return scope(ctx, s, selector)
}

// --- What the source's test reads: status, not queries ---

// BuildInfo is the store's build, from status/buildinfo.
type BuildInfo struct {
	Version  string `json:"version"`
	Revision string `json:"revision"`
}

func (c *Client) buildInfo(ctx context.Context) (BuildInfo, error) {
	var b BuildInfo
	_, err := c.data(ctx, "/api/v1/status/buildinfo", nil, &b)
	return b, err
}

func (c *Client) runtimeInfo(ctx context.Context) (string, error) {
	var r struct {
		StorageRetention string `json:"storageRetention"`
	}
	_, err := c.data(ctx, "/api/v1/status/runtimeinfo", nil, &r)
	return r.StorageRetention, err
}

func (c *Client) targetIntervals(ctx context.Context) (map[string]int, error) {
	var t struct {
		Active []struct {
			Interval string `json:"scrapeInterval"`
		} `json:"activeTargets"`
	}
	if _, err := c.data(ctx, "/api/v1/targets", url.Values{"state": {"active"}}, &t); err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, a := range t.Active {
		if a.Interval != "" {
			out[a.Interval]++
		}
	}
	return out, nil
}

func (c *Client) configYAML(ctx context.Context) (string, error) {
	var cfg struct {
		YAML string `json:"yaml"`
	}
	_, err := c.data(ctx, "/api/v1/status/config", nil, &cfg)
	return cfg.YAML, err
}

// --- The request and its answer ---

// envelope is the answer of every endpoint of the API.
type envelope struct {
	Status    string          `json:"status"`
	Data      json.RawMessage `json:"data"`
	ErrorType string          `json:"errorType"`
	Error     string          `json:"error"`
	Warnings  []string        `json:"warnings"`
	Infos     []string        `json:"infos"`
}

// data asks for path and decodes its data into v; it returns the store's
// warnings.
func (c *Client) data(ctx context.Context, path string, p url.Values, v any) ([]string, error) {
	body, err := c.get(ctx, path, p)
	if err != nil {
		return nil, err
	}
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, &StoreError{Status: http.StatusOK, Message: "the answer is not the Prometheus API's"}
	}
	if err := json.Unmarshal(env.Data, v); err != nil {
		return nil, &StoreError{Status: http.StatusOK, Message: "the answer's data is not what the Prometheus API sends: " + err.Error()}
	}
	return env.Warnings, nil
}

func (c *Client) result(ctx context.Context, path string, p url.Values, cut []string) (Result, error) {
	body, err := c.get(ctx, path, p)
	if err != nil {
		return Result{}, err
	}
	r, err := parseResult(body, c.lim)
	if err != nil {
		return Result{}, err
	}
	r.Cut = append(cut, r.Cut...)
	return r, nil
}

// get makes one request within the limits: the cache first, then a turn
// among the cluster's requests in flight, then the store, with the time
// limit on it all.
func (c *Client) get(ctx context.Context, path string, p url.Values) ([]byte, error) {
	enc := p.Encode()
	if n := len(path) + 1 + len(enc); n > c.lim.MaxURL {
		return nil, &StoreError{Status: http.StatusRequestURITooLong, Type: "bad_data",
			Message: fmt.Sprintf("the request is %d bytes long, and at most %d are sent: queries go as GET, the one request the console's permission allows; ask a shorter query", n, c.lim.MaxURL)}
	}
	key := c.t.Key() + " " + path + "?" + enc
	now := c.now()
	if b, ok := c.cache.get(key, now); ok && !c.fresh {
		return b, nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.lim.Timeout)
	defer cancel()
	release, err := c.gate.enter(ctx, c.lim.Wait)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil {
			return nil, &TimeoutError{After: c.lim.Timeout}
		}
		return nil, err
	}
	defer release()
	resp, err := c.t.Get(ctx, path, p)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
			return nil, &TimeoutError{After: c.lim.Timeout}
		}
		return nil, err
	}
	if int64(len(resp.Body)) > c.lim.MaxBody {
		return nil, &StoreError{Status: resp.Status, TooLarge: true, Message: fmt.Sprintf("the answer is larger than %d MiB, and is not read: ask for fewer series or a shorter window", c.lim.MaxBody>>20)}
	}
	if resp.Status/100 != 2 {
		var env envelope
		if json.Unmarshal(resp.Body, &env) == nil && env.Status == "error" {
			if env.ErrorType == "timeout" {
				return nil, &TimeoutError{After: c.lim.Timeout}
			}
			return nil, &StoreError{Status: resp.Status, Type: env.ErrorType, Message: env.Error}
		}
		return nil, &StoreError{Status: resp.Status, Message: firstLine(resp.Body)}
	}
	c.cache.put(key, resp.Body, now.Add(c.lim.CacheFor))
	return resp.Body, nil
}

// firstLine is the start of a body that is not the API's, for an error.
func firstLine(b []byte) string {
	s := strings.TrimSpace(string(b))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// parseResult reads a query's answer, cut to the limits.
func parseResult(body []byte, lim Limits) (Result, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil || env.Status != "success" {
		return Result{}, &StoreError{Status: http.StatusOK, Message: "the answer is not the Prometheus API's"}
	}
	var data struct {
		Type   string          `json:"resultType"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return Result{}, &StoreError{Status: http.StatusOK, Message: "the answer holds no result"}
	}
	r := Result{Type: data.Type, Warnings: env.Warnings}
	switch data.Type {
	case "scalar", "string":
		var pair []json.RawMessage
		if err := json.Unmarshal(data.Result, &pair); err != nil || len(pair) != 2 {
			return Result{}, &StoreError{Status: http.StatusOK, Message: "a scalar that is not [time, value]"}
		}
		p, text, err := parsePoint(pair)
		if err != nil {
			return Result{}, err
		}
		r.Scalar, r.Text = &p, text
		return r, nil
	case "vector", "matrix":
	default:
		return Result{}, &StoreError{Status: http.StatusOK, Message: "an unknown result type " + strconv.Quote(data.Type)}
	}
	var raw []struct {
		Metric     map[string]string   `json:"metric"`
		Value      []json.RawMessage   `json:"value"`
		Values     [][]json.RawMessage `json:"values"`
		Histogram  json.RawMessage     `json:"histogram"`
		Histograms json.RawMessage     `json:"histograms"`
	}
	if err := json.Unmarshal(data.Result, &raw); err != nil {
		return Result{}, &StoreError{Status: http.StatusOK, Message: "a result that is not a list of series"}
	}
	// The store's own limit warns that it truncated; the cap is said once.
	r.Warnings = dropTruncated(r.Warnings)
	total, histograms := 0, 0
	for i, s := range raw {
		if i == lim.MaxSeries {
			r.Cut = append(r.Cut, fmt.Sprintf("only the first %d series are kept: the answer was cut to the cap", lim.MaxSeries))
			break
		}
		if s.Histogram != nil || s.Histograms != nil {
			histograms++
		}
		pairs := s.Values
		if s.Value != nil {
			pairs = [][]json.RawMessage{s.Value}
		}
		if len(pairs) == 0 {
			continue
		}
		left := lim.MaxPoints - total
		if left <= 0 {
			r.Cut = append(r.Cut, fmt.Sprintf("only the first %d series are kept: the answer was cut to %d points", len(r.Series), lim.MaxPoints))
			break
		}
		over := len(pairs) > left
		if over {
			pairs = pairs[:left]
		}
		ser := Series{Labels: s.Metric, Points: make([]Point, 0, len(pairs))}
		for _, pair := range pairs {
			p, _, err := parsePoint(pair)
			if err != nil {
				return Result{}, err
			}
			ser.Points = append(ser.Points, p)
		}
		total += len(ser.Points)
		r.Series = append(r.Series, ser)
		if over {
			r.Cut = append(r.Cut, fmt.Sprintf("the answer was cut to %d points: %d series are kept, the last of them in part", lim.MaxPoints, len(r.Series)))
			break
		}
	}
	if histograms > 0 {
		r.Cut = append(r.Cut, fmt.Sprintf("%d series hold native histogram samples, which are not read: ask for a quantile or a rate of them instead", histograms))
	}
	return r, nil
}

func dropTruncated(w []string) []string {
	var out []string
	for _, s := range w {
		if !strings.Contains(s, "results truncated due to limit") {
			out = append(out, s)
		}
	}
	return out
}

// parsePoint reads [seconds, "value"].
func parsePoint(pair []json.RawMessage) (Point, string, error) {
	if len(pair) != 2 {
		return Point{}, "", &StoreError{Status: http.StatusOK, Message: "a sample that is not [time, value]"}
	}
	var sec float64
	if err := json.Unmarshal(pair[0], &sec); err != nil {
		return Point{}, "", &StoreError{Status: http.StatusOK, Message: "a sample's time is not a number"}
	}
	var text string
	if err := json.Unmarshal(pair[1], &text); err != nil {
		return Point{}, "", &StoreError{Status: http.StatusOK, Message: "a sample's value is not a string"}
	}
	t := time.UnixMilli(int64(math.Round(sec * 1000))).UTC()
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		// A string result's value is text; a sample's is a number.
		return Point{T: t, V: math.NaN()}, text, nil
	}
	return Point{T: t, V: v}, "", nil
}

// promTime is a time as the API takes it: seconds, to the millisecond.
func promTime(t time.Time) string {
	return strconv.FormatFloat(float64(t.UnixMilli())/1000, 'f', -1, 64)
}

// promDuration is a duration as the API takes it: "20s", "1.5s".
func promDuration(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + "s"
}

// --- The two ways to reach a store ---

// proxyTransport reaches a Service through the API server's service proxy,
// with the cluster's own REST client: the console's account for it.
type proxyTransport struct {
	rc                         rest.Interface
	key                        string
	namespace, service, prefix string
	port                       int
}

// NewProxyTransport reaches src's Service through the API server cfg
// names, and reads at most max bytes of an answer (one more, which says it
// was longer). Only GET is sent: get on services/proxy allows nothing else.
func NewProxyTransport(cfg *rest.Config, src Source, max int64) (Transport, error) {
	if src.Kind != KindProxy {
		return nil, ErrNoSource
	}
	if max <= 0 {
		max = DefaultLimits.MaxBody
	}
	// The REST client reads an answer whole, however long: its body ends
	// at the limit instead. The configuration is the cluster's, so a copy
	// is wrapped.
	cfg = rest.CopyConfig(cfg)
	cfg.Wrap(func(rt http.RoundTripper) http.RoundTripper { return cappedTransport{rt, max} })
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &proxyTransport{rc: cs.CoreV1().RESTClient(), key: "proxy " + cfg.Host + " " + proxyPath(src.Namespace, src.Service, src.Port, src.PathPrefix, ""),
		namespace: src.Namespace, service: src.Service, prefix: src.PathPrefix, port: src.Port}, nil
}

// cappedTransport gives at most max+1 bytes of an answer.
type cappedTransport struct {
	rt  http.RoundTripper
	max int64
}

func (t cappedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.rt.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	resp.Body = cappedBody{io.LimitReader(resp.Body, t.max+1), resp.Body}
	return resp, nil
}

// WrappedRoundTripper is the transport it caps, for client-go.
func (t cappedTransport) WrappedRoundTripper() http.RoundTripper { return t.rt }

type cappedBody struct {
	io.Reader
	io.Closer
}

func (t *proxyTransport) Key() string { return t.key }

func (t *proxyTransport) Get(ctx context.Context, path string, p url.Values) (Response, error) {
	req := t.rc.Get().AbsPath(proxyPath(t.namespace, t.service, t.port, t.prefix, path))
	for k, vs := range p {
		for _, v := range vs {
			req = req.Param(k, v)
		}
	}
	res := req.Do(ctx)
	var code int
	res.StatusCode(&code)
	body, err := res.Raw()
	if code == 0 && err != nil {
		return Response{}, err
	}
	return Response{Status: code, Body: body}, nil
}

// directTransport reaches a store at its own address, with a credential.
type directTransport struct {
	base string
	use  *credentials.Use
	hc   *http.Client
	max  int64
}

// NewDirectTransport reaches the address of src, signing each request with
// use (nil: no credential), and reads at most max bytes of an answer.
func NewDirectTransport(src Source, use *credentials.Use, max int64) (Transport, error) {
	if src.Kind != KindDirect {
		return nil, ErrNoSource
	}
	if max <= 0 {
		max = DefaultLimits.MaxBody
	}
	var trust certpin.Trust
	var cert *tls.Certificate
	if use != nil {
		trust, cert = use.Trust(), use.Certificate()
	}
	return &directTransport{base: strings.TrimRight(src.Address, "/"), use: use, hc: directClients.of(trust, cert), max: max}, nil
}

// clientKey is what a direct connection is made with: what it trusts and
// the client certificate it shows ("" for none). A credential in a header
// is each request's own, so it is no part of it.
type clientKey struct {
	trust certpin.Trust
	cert  string
}

// clientPool keeps the HTTP client of each clientKey, so that the requests
// to a store share its connections: a Client is made for each look and
// each page.
type clientPool struct {
	mu sync.Mutex
	by map[clientKey]*http.Client
}

// maxDirectClients is how many are kept: a certificate that is renewed
// leaves its client behind, and past this one is dropped.
const maxDirectClients = 32

var directClients = &clientPool{by: map[clientKey]*http.Client{}}

func (p *clientPool) of(trust certpin.Trust, cert *tls.Certificate) *http.Client {
	k := clientKey{trust: trust}
	if cert != nil {
		h := sha256.New()
		for _, der := range cert.Certificate {
			h.Write(der)
		}
		k.cert = string(h.Sum(nil))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if hc, ok := p.by[k]; ok {
		return hc
	}
	if len(p.by) >= maxDirectClients {
		for old, hc := range p.by {
			// A request under way keeps its connection.
			hc.CloseIdleConnections()
			delete(p.by, old)
			break
		}
	}
	base := &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true, MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second}
	hc := &http.Client{Transport: certpin.Transport(base, trust, cert), CheckRedirect: func(*http.Request, []*http.Request) error {
		// A redirect could take the credential elsewhere: it is not followed.
		return http.ErrUseLastResponse
	}}
	p.by[k] = hc
	return hc
}

func (t *directTransport) Key() string {
	id := ""
	if t.use != nil {
		id = t.use.ID
	}
	return "direct " + t.base + " " + id
}

func (t *directTransport) Get(ctx context.Context, path string, p url.Values) (Response, error) {
	u := t.base + path
	if len(p) > 0 {
		u += "?" + p.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("Accept", "application/json")
	if t.use != nil {
		if err := t.use.Apply(req); err != nil {
			return Response{}, err
		}
	}
	resp, err := t.hc.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, t.max+1))
	if err != nil {
		return Response{}, err
	}
	return Response{Status: resp.StatusCode, Body: body}, nil
}
