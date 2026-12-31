package promsim

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// clock is a simulated clock a test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// zero is the moment the scenarios of a test are anchored at.
var zero = time.Date(2026, 11, 30, 9, 10, 0, 0, time.UTC)

func newProm(t *testing.T, o Options, scenarios ...string) (*Prometheus, *clock, *httptest.Server) {
	t.Helper()
	c := &clock{t: zero}
	o.Now = c.now
	p, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range scenarios {
		if err := p.Start(s, zero); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	clocks.Store(srv.URL, c)
	t.Cleanup(func() { clocks.Delete(srv.URL) })
	return p, c, srv
}

type apiResponse struct {
	Status    string          `json:"status"`
	Data      json.RawMessage `json:"data"`
	ErrorType string          `json:"errorType"`
	Error     string          `json:"error"`
	Warnings  []string        `json:"warnings"`
	Infos     []string        `json:"infos"`
	code      int
}

func get(t *testing.T, base, path string, params url.Values) apiResponse {
	t.Helper()
	u := base + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var r apiResponse
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatalf("%s: not JSON: %s", path, body)
	}
	r.code = resp.StatusCode
	return r
}

type vectorSample struct {
	Metric map[string]string `json:"metric"`
	Value  [2]any            `json:"value"`
}

func (s vectorSample) float(t *testing.T) float64 {
	t.Helper()
	f, err := strconv.ParseFloat(s.Value[1].(string), 64)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// clocks are the clocks of the servers of a test, by address.
var clocks sync.Map

// instant evaluates an expression at a moment and returns its vector,
// moving the server's clock on to that moment first if it is behind: the
// simulated clock moves forward as a scenario is replayed.
func instant(t *testing.T, base, expr string, at time.Time) []vectorSample {
	t.Helper()
	if c, ok := clocks.Load(base); ok && at.After(c.(*clock).now()) {
		c.(*clock).set(at)
	}
	return query(t, base, expr, at)
}

// query evaluates an expression at a moment, leaving the clock alone.
func query(t *testing.T, base, expr string, at time.Time) []vectorSample {
	t.Helper()
	r := get(t, base, "/api/v1/query", url.Values{"query": {expr}, "time": {strconv.FormatInt(at.Unix(), 10)}})
	if r.Status != "success" {
		t.Fatalf("%s at %s: %s %s", expr, at, r.ErrorType, r.Error)
	}
	var d struct {
		ResultType string         `json:"resultType"`
		Result     []vectorSample `json:"result"`
	}
	if err := json.Unmarshal(r.Data, &d); err != nil {
		t.Fatal(err)
	}
	if d.ResultType != "vector" {
		t.Fatalf("%s: result type %s", expr, d.ResultType)
	}
	return d.Result
}

func pods(v []vectorSample) []string {
	var out []string
	for _, s := range v {
		out = append(out, s.Metric["namespace"]+"/"+s.Metric["pod"])
	}
	sort.Strings(out)
	return out
}

// The design's firing test for a metric that is normally constant: a
// counter that went up, or a series that was not there and now is.
const firing = `increase(fabric_connection_drops_total[2m]) > 0 or (fabric_connection_drops_total > 0 unless fabric_connection_drops_total offset 2m)`

func TestEveryScenarioLoads(t *testing.T) {
	// Every file of the folder is a scenario, so that each part of a
	// milestone can add its own without editing a list here.
	names := ScenarioNames()
	files, err := filepath.Glob(filepath.Join("scenarios", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, f := range files {
		want = append(want, strings.TrimSuffix(filepath.Base(f), ".txt"))
	}
	sort.Strings(want)
	if len(want) == 0 || !slices.Equal(names, want) {
		t.Fatalf("scenarios %v, want the files of scenarios/: %v", names, want)
	}
	// The two that say when the store started change the store, not its
	// series: -prometheus-scenarios all leaves them out.
	var seriesWant []string
	for _, n := range want {
		if n != "two-hour-store" && n != "young-store" {
			seriesWant = append(seriesWant, n)
		}
	}
	if series := SeriesScenarios(); !slices.Equal(series, seriesWant) {
		t.Fatalf("the scenarios of series %v", series)
	}
	for _, n := range []string{"two-hour-store", "young-store"} {
		if _, _, srv := newProm(t, Options{}, n); srv == nil {
			t.Fatal(n)
		}
	}
	// All at once, as -prometheus-scenarios all runs them: no two write
	// the same series.
	p, _, _ := newProm(t, Options{}, SeriesScenarios()...)
	seen := map[string]string{}
	for _, s := range p.series {
		k := s.lset.String()
		if other, ok := seen[k]; ok {
			t.Errorf("%s and %s both write %s", other, s.owner, k)
		}
		seen[k] = s.owner
		if len(s.ts) == 0 {
			t.Errorf("%s: %s has no sample", s.owner, k)
		}
	}
	for _, n := range names {
		if ScenarioAbout(n) == "" {
			t.Errorf("%s says nothing of itself", n)
		}
	}
	if _, ok := scenarioSource("../promsim"); ok {
		t.Error("a scenario name left the folder")
	}
}

func TestScenarioFabricDrop(t *testing.T) {
	_, c, srv := newProm(t, Options{}, "fabric-drop")
	if got := instant(t, srv.URL, firing, zero.Add(-30*time.Second)); len(got) != 0 {
		t.Fatalf("before the drop: %v", pods(got))
	}
	if got := pods(instant(t, srv.URL, firing, zero.Add(30*time.Second))); !slices.Equal(got, []string{"analytics/executor-3"}) {
		t.Fatalf("after the drop: %v", got)
	}
	restarted := `increase(kube_pod_container_status_restarts_total{namespace="analytics"}[5m]) > 0`
	if got := instant(t, srv.URL, restarted, zero.Add(11*time.Minute)); len(got) != 0 {
		t.Fatalf("restarted before twelve minutes: %v", pods(got))
	}
	if got := pods(instant(t, srv.URL, restarted, zero.Add(14*time.Minute))); !slices.Equal(got, []string{"analytics/executor-3"}) {
		t.Fatalf("the executor did not restart: %v", got)
	}
	// The scenario's alerting rule fires on the clock.
	c.set(zero.Add(10 * time.Minute))
	if a := alertsNow(t, srv.URL); len(a) != 0 {
		t.Fatalf("alerts before the restart: %v", a)
	}
	c.set(zero.Add(14 * time.Minute))
	a := alertsNow(t, srv.URL)
	if len(a) != 1 || a[0].Labels["alertname"] != "ExecutorRestarted" || a[0].Labels["pod"] != "executor-3" || a[0].State != "firing" {
		t.Fatalf("alerts after the restart: %+v", a)
	}
}

func TestScenarioFabricDropQuiet(t *testing.T) {
	_, _, srv := newProm(t, Options{}, "fabric-drop-quiet")
	if got := pods(instant(t, srv.URL, firing, zero.Add(30*time.Second))); !slices.Equal(got, []string{"batch/executor-3"}) {
		t.Fatalf("after the drop: %v", got)
	}
	for _, m := range []time.Duration{5, 15, 29} {
		if got := instant(t, srv.URL, `increase(kube_pod_container_status_restarts_total[30m]) > 0`, zero.Add(m*time.Minute)); len(got) != 0 {
			t.Fatalf("something followed after %d minutes: %v", m, pods(got))
		}
	}
}

func TestScenarioFabricDropRollout(t *testing.T) {
	_, _, srv := newProm(t, Options{}, "fabric-drop-rollout")
	updated := `kube_statefulset_status_replicas_updated{namespace="ingest", statefulset="executor"}`
	value := func(expr string, at time.Time) float64 {
		v := instant(t, srv.URL, expr, at)
		if len(v) != 1 {
			t.Fatalf("%s at %s: %d samples", expr, at, len(v))
		}
		return v[0].float(t)
	}
	if v := value(updated, zero.Add(-time.Minute)); v != 6 {
		t.Fatalf("before the rollout %v replicas were updated", v)
	}
	// Under way: fewer than six on the new revision, and the peers of
	// the restarted executors have dropped connections.
	if v := value(updated, zero.Add(3*time.Minute)); v != 2 {
		t.Fatalf("three minutes in, %v replicas were updated", v)
	}
	if got := instant(t, srv.URL, firing, zero.Add(30*time.Second)); len(got) != 5 {
		t.Fatalf("the first restart dropped the connections of %v", pods(got))
	}
	if v := value(updated, zero.Add(13*time.Minute)); v != 6 {
		t.Fatalf("after the rollout %v replicas were updated", v)
	}
	if v := value(`count(kube_statefulset_status_current_revision{namespace="ingest"})`, zero.Add(13*time.Minute)); v != 1 {
		t.Fatalf("%v current revisions after the rollout", v)
	}
	if got := instant(t, srv.URL, `kube_statefulset_status_current_revision{namespace="ingest", revision="executor-5c7d9"}`, zero.Add(13*time.Minute)); len(got) != 1 {
		t.Fatal("the new revision is not the current one after the rollout")
	}
}

func TestScenarioCounterFirstAppears(t *testing.T) {
	_, _, srv := newProm(t, Options{}, "counter-first-appears")
	at := zero.Add(30 * time.Second)
	// increase() needs two samples: the first count is invisible to it.
	if got := instant(t, srv.URL, `increase(fabric_connection_drops_total{namespace="web"}[2m]) > 0`, at); len(got) != 0 {
		t.Fatalf("increase saw the first count: %v", pods(got))
	}
	second := `fabric_connection_drops_total{namespace="web"} > 0 unless fabric_connection_drops_total{namespace="web"} offset 2m`
	if got := pods(instant(t, srv.URL, second, at)); !slices.Equal(got, []string{"web/executor-4"}) {
		t.Fatalf("the second arm found %v", got)
	}
	if got := instant(t, srv.URL, `fabric_connection_drops_total{namespace="web", pod="executor-4"}`, zero.Add(-30*time.Second)); len(got) != 0 {
		t.Fatalf("the counter was there before its first count: %+v", got)
	}
}

func TestScenarioSwitchFailure(t *testing.T) {
	_, _, srv := newProm(t, Options{}, "switch-failure")
	at := zero.Add(30 * time.Second)
	if got := instant(t, srv.URL, firing, at); len(got) != 14 {
		t.Fatalf("%d executors fired, want 14 of 40", len(got))
	}
	if got := instant(t, srv.URL, `count(fabric_connection_drops_total)`, at); got[0].float(t) != 40 {
		t.Fatalf("%v executors", got[0].float(t))
	}
	byNode := instant(t, srv.URL, `count by (node) ((`+firing+`) * on (namespace, pod) group_left (node) kube_pod_info)`, at)
	counts := map[string]float64{}
	for _, s := range byNode {
		counts[s.Metric["node"]] = s.float(t)
	}
	if counts["w-07"]+counts["w-08"] != 11 {
		t.Fatalf("by node %v, want 11 on w-07 and w-08", counts)
	}
}

func TestScenarioLeakAfterRollout(t *testing.T) {
	_, _, srv := newProm(t, Options{}, "leak-after-rollout")
	const gib = 1 << 30
	floor := `min by (namespace) (min_over_time(container_memory_working_set_bytes{namespace="analytics", container="engine"}[20m]))`
	value := func(expr string, at time.Time) float64 {
		v := instant(t, srv.URL, expr, at)
		if len(v) != 1 {
			t.Fatalf("%s at %s: %d samples", expr, at, len(v))
		}
		return v[0].float(t)
	}
	// Before the rollout the floor stays at 2 GiB.
	if a, b := value(floor, zero.Add(-80*time.Minute)), value(floor, zero.Add(-time.Minute)); math.Abs(a-2*gib) > 0.01*gib || math.Abs(b-2*gib) > 0.01*gib {
		t.Fatalf("the floor before the rollout moved: %.2f, %.2f GiB", a/gib, b/gib)
	}
	// After it, the floor rises 0.6 GiB an hour.
	a, b := value(floor, zero.Add(61*time.Minute)), value(floor, zero.Add(181*time.Minute))
	if rate := (b - a) / 2 / gib; math.Abs(rate-0.6) > 0.05 {
		t.Fatalf("the floor rises %.2f GiB an hour, want 0.6", rate)
	}
	// Carried forward to the 8 GiB limit, it arrives in 5 to 7 hours.
	limit := value(`max(kube_pod_container_resource_limits{namespace="analytics", resource="memory"})`, zero.Add(4*time.Hour))
	if limit != 8*gib {
		t.Fatalf("the limit is %.2f GiB", limit/gib)
	}
	now := value(floor, zero.Add(4*time.Hour))
	if hours := (limit - now) / gib / 0.6; hours < 5 || hours > 7 {
		t.Fatalf("the limit is %.1f hours away, want 5 to 7", hours)
	}
	// The rollout is in the series: a new generation, and a new pod.
	if v := value(`kube_deployment_metadata_generation{deployment="query-engine"}`, zero.Add(time.Minute)); v != 5 {
		t.Fatalf("generation %v after the rollout", v)
	}
	if got := pods(instant(t, srv.URL, `container_memory_working_set_bytes{container="engine"}`, zero.Add(10*time.Minute))); !slices.Equal(got, []string{"analytics/query-engine-7c8b5-m9q4z"}) {
		t.Fatalf("after the rollout the pods are %v", got)
	}
}

func TestScenarioFlatTop(t *testing.T) {
	_, _, srv := newProm(t, Options{}, "flat-top")
	// The design's ceiling query: flat, and at the top of its history.
	ceiling := `stddev_over_time(threads_active[15m]) < 0.01 * avg_over_time(threads_active[15m]) and threads_active >= quantile_over_time(0.99, threads_active[14d] offset 1h)`
	if got := instant(t, srv.URL, ceiling, zero.Add(-time.Hour)); len(got) != 0 {
		t.Fatalf("a flat top while it moved: %v", pods(got))
	}
	if got := pods(instant(t, srv.URL, ceiling, zero.Add(20*time.Minute))); !slices.Equal(got, []string{"ingest/gateway-5f7d8-qw3rt"}) {
		t.Fatalf("the flat top was not found: %v", got)
	}
	if got := instant(t, srv.URL, `threads_active >= 0.95 * threads_max`, zero.Add(20*time.Minute)); len(got) != 1 {
		t.Fatal("not at its known limit")
	}
}

func TestScenarioTargetGone(t *testing.T) {
	_, c, srv := newProm(t, Options{}, "target-gone")
	const gone = "192.0.2.13:9100"
	c.set(zero.Add(-time.Minute))
	if h := health(t, srv.URL)[gone]; h != "up" {
		t.Fatalf("before: %q", h)
	}
	c.set(zero.Add(2 * time.Minute))
	if h := health(t, srv.URL)[gone]; h != "down" {
		t.Fatalf("after: %q", h)
	}
	if got := instant(t, srv.URL, `node_load1{instance="`+gone+`"}`, zero.Add(2*time.Minute)); len(got) != 0 {
		t.Fatal("its series did not end")
	}
	if got := instant(t, srv.URL, `node_load1`, zero.Add(2*time.Minute)); len(got) != 3 {
		t.Fatalf("%d other nodes still scraped, want 3", len(got))
	}
	// The scenario's TargetDown rule: pending, then firing after its minute.
	c.set(zero.Add(30 * time.Second))
	if a := alertsNow(t, srv.URL); len(a) != 1 || a[0].State != "pending" {
		t.Fatalf("thirty seconds after: %+v", a)
	}
	c.set(zero.Add(2 * time.Minute))
	a := alertsNow(t, srv.URL)
	if len(a) != 1 || a[0].State != "firing" || a[0].Labels["instance"] != gone || a[0].ActiveAt != zero.Format(time.RFC3339Nano) || a[0].Value != "0e+00" {
		t.Fatalf("two minutes after: %+v", a)
	}
}

// A store that keeps three days does so while its scenario runs: a browser
// test that stops it leaves the next one the store as it was.
func TestTheRetentionEndsWithItsScenario(t *testing.T) {
	p, _, _ := newProm(t, Options{}, "three-day-store")
	if !p.Stop("three-day-store") || p.Retention() != 15*24*time.Hour {
		t.Fatalf("after its scenario the store keeps %s, want the 15 days it kept before", p.Retention())
	}
}

func TestScenarioThreeDayStore(t *testing.T) {
	p, c, srv := newProm(t, Options{}, "three-day-store")
	if p.Retention() != 72*time.Hour {
		t.Fatalf("retention %s", p.Retention())
	}
	var rt map[string]any
	json.Unmarshal(get(t, srv.URL, "/api/v1/status/runtimeinfo", nil).Data, &rt)
	if rt["storageRetention"] != "3d" {
		t.Fatalf("runtimeinfo says %v", rt["storageRetention"])
	}
	var flags map[string]string
	json.Unmarshal(get(t, srv.URL, "/api/v1/status/flags", nil).Data, &flags)
	if flags["storage.tsdb.retention.time"] != "3d" {
		t.Fatalf("flags say %v", flags["storage.tsdb.retention.time"])
	}
	// Moved on by a day, the oldest sample is still three days old: what
	// is older is gone.
	c.set(zero.Add(24 * time.Hour))
	if got := instant(t, srv.URL, `kubelet_volume_stats_used_bytes`, zero.Add(-3*24*time.Hour+time.Hour)); len(got) != 0 {
		t.Fatal("a sample older than the retention was kept")
	}
	oldest := instant(t, srv.URL, `min_over_time(timestamp(kubelet_volume_stats_used_bytes)[4d:1m])`, c.now())
	if len(oldest) != 1 {
		t.Fatal("no oldest sample")
	}
	if age := c.now().Sub(time.Unix(int64(oldest[0].float(t)), 0)); age < 71*time.Hour || age > 72*time.Hour {
		t.Fatalf("the oldest sample is %s old", age)
	}
	if o, ok := p.oldest(c.now().UnixMilli()); !ok || c.now().Sub(time.UnixMilli(o)) > 72*time.Hour {
		t.Fatalf("oldest %v %v", time.UnixMilli(o), ok)
	}
}

// startOf reads runtimeinfo's startTime.
func startOf(t *testing.T, base string) time.Time {
	t.Helper()
	var rt map[string]any
	json.Unmarshal(get(t, base, "/api/v1/status/runtimeinfo", nil).Data, &rt)
	at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(rt["startTime"]))
	if err != nil {
		t.Fatalf("startTime %v: %v", rt["startTime"], err)
	}
	return at
}

// tsdbOf reads status/tsdb's headStats and status/tsdb/blocks' blocks'
// first moments.
func tsdbOf(t *testing.T, base string) (numSeries, headMin int64, blocks []int64) {
	t.Helper()
	var st struct {
		Head struct {
			NumSeries int64 `json:"numSeries"`
			MinTime   int64 `json:"minTime"`
			MaxTime   int64 `json:"maxTime"`
		} `json:"headStats"`
		ByName []struct {
			Name  string `json:"name"`
			Value int64  `json:"value"`
		} `json:"seriesCountByMetricName"`
	}
	if err := json.Unmarshal(get(t, base, "/api/v1/status/tsdb", url.Values{"limit": {"2"}}).Data, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.ByName) > 2 {
		t.Fatalf("limit 2 listed %d names", len(st.ByName))
	}
	var bl struct {
		Blocks []struct {
			MinTime int64 `json:"minTime"`
			MaxTime int64 `json:"maxTime"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal(get(t, base, "/api/v1/status/tsdb/blocks", nil).Data, &bl); err != nil || bl.Blocks == nil {
		t.Fatalf("blocks %v", err)
	}
	for _, b := range bl.Blocks {
		blocks = append(blocks, b.MinTime)
	}
	return st.Head.NumSeries, st.Head.MinTime, blocks
}

// A store that has just started, for as long as young-store runs: it says
// it started moments ago, holds its newest scrape alone (one sample a
// series, so a rate matches nothing and a gauge has its value), has no
// block, and its head begins at that scrape. Stopped, the store is as it
// was, its history back.
func TestScenarioYoungStore(t *testing.T) {
	p, c, srv := newProm(t, Options{}, "fabric-drop", "young-store")
	for _, at := range []time.Duration{12 * time.Second, 45 * time.Second, 20 * time.Minute} {
		c.set(zero.Add(at))
		scrape := zero.Add(at).Truncate(30 * time.Second)
		if got := startOf(t, srv.URL); !got.Equal(scrape.Add(-10 * time.Second)) {
			t.Fatalf("at %s: started %s", at, got)
		}
		if got := instant(t, srv.URL, `fabric_connection_drops_total`, c.now()); len(got) != 6 {
			t.Fatalf("at %s: %d gauges", at, len(got))
		}
		if got := instant(t, srv.URL, `rate(fabric_connection_drops_total[5m])`, c.now()); len(got) != 0 {
			t.Fatalf("at %s: a rate matched %d series", at, len(got))
		}
		n, head, blocks := tsdbOf(t, srv.URL)
		if n == 0 || head != scrape.UnixMilli() || len(blocks) != 0 {
			t.Fatalf("at %s: head %d from %s, blocks %v", at, n, time.UnixMilli(head).UTC(), blocks)
		}
	}
	if !p.Stop("young-store") {
		t.Fatal("not running")
	}
	if got := startOf(t, srv.URL); !got.Equal(zero) {
		t.Fatalf("stopped: started %s", got)
	}
	if got := instant(t, srv.URL, `rate(fabric_connection_drops_total[5m])`, c.now()); len(got) == 0 {
		t.Fatal("stopped: no rate")
	}
	if _, _, blocks := tsdbOf(t, srv.URL); len(blocks) != 1 || blocks[0] != zero.Add(-2*time.Hour).UnixMilli() {
		t.Fatalf("stopped: blocks %v", blocks)
	}
}

// A store that started two hours before the zero holds nothing older,
// though it keeps fifteen days and a scenario wrote three: its oldest
// sample, its oldest block and its start are two hours back.
func TestScenarioTwoHourStore(t *testing.T) {
	_, c, srv := newProm(t, Options{}, "fabric-drop-history", "two-hour-store")
	c.set(zero.Add(time.Minute))
	if got := startOf(t, srv.URL); !got.Equal(zero.Add(-2 * time.Hour)) {
		t.Fatalf("started %s", got)
	}
	oldest := instant(t, srv.URL, `min(min_over_time(timestamp(fabric_connection_drops_total)[4d:30s]))`, c.now())
	if len(oldest) != 1 || int64(oldest[0].float(t)) != zero.Add(-2*time.Hour).Unix() {
		t.Fatalf("the oldest sample %v", oldest)
	}
	n, head, blocks := tsdbOf(t, srv.URL)
	if n == 0 || head != zero.Add(-time.Hour+time.Minute).Truncate(2*time.Hour).UnixMilli() || len(blocks) != 1 || blocks[0] != zero.Add(-2*time.Hour).UnixMilli() {
		t.Fatalf("head %d from %s, blocks %v", n, time.UnixMilli(head).UTC(), blocks)
	}
}

type alertEntry struct {
	Labels   map[string]string `json:"labels"`
	State    string            `json:"state"`
	ActiveAt string            `json:"activeAt"`
	Value    string            `json:"value"`
}

func alertsNow(t *testing.T, base string) []alertEntry {
	t.Helper()
	var d struct {
		Alerts []alertEntry `json:"alerts"`
	}
	r := get(t, base, "/api/v1/alerts", nil)
	if err := json.Unmarshal(r.Data, &d); err != nil {
		t.Fatal(err)
	}
	return d.Alerts
}

func health(t *testing.T, base string) map[string]string {
	t.Helper()
	var d struct {
		ActiveTargets []struct {
			Labels map[string]string `json:"labels"`
			Health string            `json:"health"`
		} `json:"activeTargets"`
	}
	json.Unmarshal(get(t, base, "/api/v1/targets", url.Values{"state": {"active"}}).Data, &d)
	out := map[string]string{}
	for _, tg := range d.ActiveTargets {
		out[tg.Labels["instance"]] = tg.Health
	}
	return out
}

// TestNothingAfterTheClock: a sample is visible only once the clock has
// reached it, whatever the request asks.
func TestNothingAfterTheClock(t *testing.T) {
	_, c, srv := newProm(t, Options{}, "fabric-drop")
	c.set(zero.Add(-time.Minute))
	if got := query(t, srv.URL, firing, zero.Add(time.Minute)); len(got) != 0 {
		t.Fatalf("a query for a later moment saw the future: %v", pods(got))
	}
	r := get(t, srv.URL, "/api/v1/query_range", url.Values{"query": {`fabric_connection_drops_total{pod="executor-3", namespace="analytics"}`}, "start": {fmt.Sprint(zero.Add(-5 * time.Minute).Unix())}, "end": {fmt.Sprint(zero.Add(5 * time.Minute).Unix())}, "step": {"30"}})
	var d struct {
		Result []struct {
			Values [][2]any `json:"values"`
		} `json:"result"`
	}
	json.Unmarshal(r.Data, &d)
	// Points after the clock repeat what was known then, as Prometheus's
	// lookback does; the drop at the zero is in none of them.
	if len(d.Result) != 1 || len(d.Result[0].Values) == 0 {
		t.Fatalf("result %+v", d.Result)
	}
	for _, v := range d.Result[0].Values {
		if v[1] != "0" {
			t.Fatalf("a point %v saw the drop after the clock", v)
		}
	}
	c.set(zero.Add(time.Minute))
	if got := instant(t, srv.URL, firing, zero.Add(time.Minute)); len(got) != 1 {
		t.Fatal("once the clock got there, it did not see it")
	}
}

func TestClusterLabelOnEverySeries(t *testing.T) {
	if _, err := New(Options{ClusterLabel: "nolabel"}); err == nil {
		t.Fatal("a cluster label without a value was taken")
	}
	p, _, srv := newProm(t, Options{ClusterLabel: "cluster=sim-east"}, "fabric-drop")
	p.AddGenerated("test", []Generated{{Labels: map[string]string{"__name__": "node_load1", "instance": "192.0.2.1:9100"}, From: zero.Add(-time.Hour), Step: 30 * time.Second, Value: func(time.Time) (float64, bool) { return 1, true }}}, nil)
	all := instant(t, srv.URL, `{__name__=~".+"}`, zero)
	if len(all) == 0 {
		t.Fatal("no series")
	}
	for _, s := range all {
		if s.Metric["cluster"] != "sim-east" {
			t.Fatalf("%v has no cluster label", s.Metric)
		}
	}
	if got := instant(t, srv.URL, `node_load1{cluster="sim-east"}`, zero); len(got) != 1 {
		t.Fatal("a generated series lacks the label")
	}
}

func TestStartStopAndRunning(t *testing.T) {
	p, _, srv := newProm(t, Options{})
	if err := p.Start("no-such", zero); err == nil || !strings.Contains(err.Error(), "fabric-drop") {
		t.Fatalf("an unknown scenario: %v", err)
	}
	if err := p.Start("fabric-drop", zero); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Running()["fabric-drop"]; !ok {
		t.Fatal("not running")
	}
	// Started again later, it replaces the first run.
	if err := p.Start("fabric-drop", zero.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := instant(t, srv.URL, `count(fabric_connection_drops_total)`, zero); got[0].float(t) != 6 {
		t.Fatalf("%v series after a second start", got[0].float(t))
	}
	if !p.Stop("fabric-drop") || p.Stop("fabric-drop") {
		t.Fatal("stop")
	}
	if got := instant(t, srv.URL, `fabric_connection_drops_total`, zero); len(got) != 0 {
		t.Fatal("its series stayed")
	}
}

func TestScriptErrors(t *testing.T) {
	p, _, _ := newProm(t, Options{})
	for name, src := range map[string]string{
		"no load":        "history 1h\n",
		"bad started":    "started soon\n",
		"started 0":      "started 0s\n",
		"bad series":     "load 30s\n  m{a=} 1 2\n",
		"not indented":   "load 30s\nm 1 2\n",
		"bad duration":   "history soon\nload 30s\n  m 1\n",
		"unknown":        "frobnicate\nload 30s\n  m 1\n",
		"bad alert":      "alert X : sum(\nload 30s\n  m 1\n",
		"alert no colon": "alert X severity=warning\nload 30s\n  m 1\n",
		"histogram":      "load 30s\n  m {{schema:0 sum:1 count:1}}\n",
		"short meta":     "meta m counter\nload 30s\n  m 1\n",
		"no interval":    "load\n  m 1\n",
		"unclosed quote": "alert X summary=\"open : up\nload 30s\n  m 1\n",
	} {
		if err := p.Load("t", src, zero); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
	if err := p.Load("t", "# A script.\nalert Up for=1m summary=\"It is \\\"up\\\".\" team=a : m > 0\nload 30s\n  m{a=\"b\"} 0 1 _ stale 2+1x3\n", zero); err != nil {
		t.Fatal(err)
	}
	r := p.loaded["t"].rules[0]
	if r.hold != time.Minute || r.annotations["summary"] != `It is "up".` || r.labels["team"] != "a" {
		t.Fatalf("rule %+v", r)
	}
	// The script's own series; its rule's ALERTS sort before it.
	i := slices.IndexFunc(p.series, func(s *series) bool { return s.lset.Get("__name__") == "m" })
	if i < 0 {
		t.Fatal("no series m")
	}
	s := p.series[i]
	if len(s.ts) != 7 || !math.IsNaN(s.vs[2]) || s.vs[6] != 5 || s.ts[2]-s.ts[1] != 60000 {
		t.Fatalf("samples %v %v", s.ts, s.vs)
	}
}

// TestAnswersAsPrometheus: the envelope, codes, result types, errors and
// annotations, as a real Prometheus 3.12 answered the same requests
// (compared request by request against one; its own data stays out of
// the repository).
func TestAnswersAsPrometheus(t *testing.T) {
	p, c, srv := newProm(t, Options{}, "target-gone", "fabric-drop")
	c.set(zero.Add(5 * time.Minute))
	p.AddGenerated("test", []Generated{{Labels: map[string]string{"__name__": "node_cpu_seconds_total", "instance": "192.0.2.1:9100", "mode": "idle", "cpu": "0"}, From: zero.Add(-time.Hour), Step: 30 * time.Second, Value: func(t time.Time) (float64, bool) { return float64(t.Unix() - zero.Unix() + 3600), true }}}, nil)
	at := strconv.FormatInt(zero.Add(5*time.Minute).Unix(), 10)
	type want struct {
		code       int
		status     string
		resultType string
		errorType  string
		errorHas   string
		warnings   bool
		infos      bool
	}
	cases := []struct {
		path   string
		params url.Values
		want   want
	}{
		{"/api/v1/query", url.Values{"query": {"up"}, "time": {at}}, want{200, "success", "vector", "", "", false, false}},
		{"/api/v1/query", url.Values{"query": {"1+1"}}, want{200, "success", "scalar", "", "", false, false}},
		{"/api/v1/query", url.Values{"query": {`"hello"`}}, want{200, "success", "string", "", "", false, false}},
		{"/api/v1/query", url.Values{"query": {"up[1m]"}, "time": {at}}, want{200, "success", "matrix", "", "", false, false}},
		{"/api/v1/query", url.Values{"query": {"sum("}}, want{400, "error", "", "bad_data", `invalid parameter "query": 1:5: parse error: unclosed left parenthesis`, false, false}},
		{"/api/v1/query", url.Values{"query": {"up + on() up"}, "time": {at}}, want{422, "error", "", "execution", "many-to-many matching not allowed", false, false}},
		{"/api/v1/query", url.Values{"query": {"sum(rate(node_load1[5m]))"}, "time": {at}}, want{200, "success", "vector", "", "", false, true}},
		{"/api/v1/query", url.Values{"query": {"up"}, "limit": {"1"}, "time": {at}}, want{200, "success", "vector", "", "", true, false}},
		{"/api/v1/query", url.Values{"query": {"up"}, "time": {"abc"}}, want{400, "error", "", "bad_data", `invalid parameter "time": invalid time value for 'time': cannot parse "abc" to a valid timestamp`, false, false}},
		{"/api/v1/query", url.Values{"query": {"up"}, "timeout": {"1ns"}}, want{400, "error", "", "bad_data", `invalid parameter "timeout"`, false, false}},
		{"/api/v1/query", url.Values{"query": {`{namespace=~".*"}`}}, want{400, "error", "", "bad_data", "vector selector must contain at least one non-empty matcher", false, false}},
		{"/api/v1/query", url.Values{"query": {"info(up)"}}, want{400, "error", "", "bad_data", "", false, false}},
		{"/api/v1/query", url.Values{"query": {"up"}, "limit": {"-1"}}, want{400, "error", "", "bad_data", "limit must be non-negative", false, false}},
		{"/api/v1/query_range", url.Values{"query": {"sum(up)"}}, want{400, "error", "", "bad_data", `invalid parameter "start": cannot parse "" to a valid timestamp`, false, false}},
		{"/api/v1/query_range", url.Values{"query": {"sum(up)"}, "start": {at}, "end": {"0"}, "step": {"60"}}, want{400, "error", "", "bad_data", "end timestamp must not be before start time", false, false}},
		{"/api/v1/query_range", url.Values{"query": {"sum(up)"}, "start": {"0"}, "end": {at}, "step": {"0"}}, want{400, "error", "", "bad_data", "zero or negative query resolution step widths are not accepted", false, false}},
		{"/api/v1/query_range", url.Values{"query": {"sum(up)"}, "start": {"0"}, "end": {at}, "step": {"1"}}, want{400, "error", "", "bad_data", "exceeded maximum resolution of 11,000 points per timeseries", false, false}},
		{"/api/v1/query_range", url.Values{"query": {"sum(up)"}, "start": {fmt.Sprint(zero.Unix())}, "end": {at}, "step": {"60"}}, want{200, "success", "matrix", "", "", false, false}},
		{"/api/v1/series", nil, want{400, "error", "", "bad_data", "no match[] parameter provided", false, false}},
		{"/api/v1/series", url.Values{"match[]": {`{job=~".*"}`}}, want{400, "error", "", "bad_data", "match[] must contain at least one non-empty matcher", false, false}},
		{"/api/v1/series", url.Values{"match[]": {"up"}, "limit": {"1"}}, want{200, "success", "", "", "", true, false}},
		{"/api/v1/labels", nil, want{200, "success", "", "", "", false, false}},
		{"/api/v1/label/job/values", url.Values{"match[]": {"up"}}, want{200, "success", "", "", "", false, false}},
		{"/api/v1/metadata", url.Values{"metric": {"node_load1"}}, want{200, "success", "", "", "", false, false}},
		{"/api/v1/rules", url.Values{"type": {"bogus"}}, want{400, "error", "", "bad_data", "", false, false}},
	}
	for _, tc := range cases {
		r := get(t, srv.URL, tc.path, tc.params)
		var d struct {
			ResultType string `json:"resultType"`
		}
		json.Unmarshal(r.Data, &d)
		got := want{r.code, r.Status, d.ResultType, r.ErrorType, "", len(r.Warnings) > 0, len(r.Infos) > 0}
		w := tc.want
		if w.errorHas != "" && !strings.Contains(r.Error, w.errorHas) {
			t.Errorf("%s %v: error %q, want it to say %q", tc.path, tc.params, r.Error, w.errorHas)
		}
		w.errorHas = ""
		if got != w {
			t.Errorf("%s %v: got %+v, want %+v (%s)", tc.path, tc.params, got, w, r.Error)
		}
	}
	// A query is accepted as a form too, as Prometheus takes POST.
	resp, err := http.PostForm(srv.URL+"/api/v1/query", url.Values{"query": {"1"}})
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST: %v %v", err, resp.Status)
	}
	resp.Body.Close()
	// The answer's details: a vector sample is metric and [time, "value"],
	// stats when asked for, the series API a list of label sets.
	r := get(t, srv.URL, "/api/v1/query", url.Values{"query": {"sum(up)"}, "time": {at}, "stats": {"all"}})
	var q struct {
		Result []struct {
			Metric map[string]string `json:"metric"`
			Value  []any             `json:"value"`
		} `json:"result"`
		Stats struct {
			Timings map[string]any `json:"timings"`
			Samples map[string]any `json:"samples"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(r.Data, &q); err != nil {
		t.Fatal(err)
	}
	if len(q.Result) != 1 || len(q.Result[0].Value) != 2 || q.Result[0].Value[0].(float64) != float64(zero.Add(5*time.Minute).Unix()) {
		t.Fatalf("result %+v", q.Result)
	}
	if _, ok := q.Result[0].Value[1].(string); !ok {
		t.Fatal("the value is not a string")
	}
	for _, k := range []string{"evalTotalTime", "execQueueTime", "execTotalTime", "innerEvalTime", "queryPreparationTime", "resultSortTime"} {
		if _, ok := q.Stats.Timings[k]; !ok {
			t.Errorf("stats lack timings.%s", k)
		}
	}
	for _, k := range []string{"totalQueryableSamples", "peakSamples"} {
		if _, ok := q.Stats.Samples[k]; !ok {
			t.Errorf("stats lack samples.%s", k)
		}
	}
	var series []map[string]string
	json.Unmarshal(get(t, srv.URL, "/api/v1/series", url.Values{"match[]": {`up{job="node-exporter"}`}}).Data, &series)
	if len(series) != 4 || series[0]["__name__"] != "up" {
		t.Fatalf("series %v", series)
	}
	var meta map[string][]Metadata
	json.Unmarshal(get(t, srv.URL, "/api/v1/metadata", nil).Data, &meta)
	if m := meta["fabric_connection_drops_total"]; len(m) != 1 || m[0].Type != "counter" {
		t.Fatalf("metadata %v", meta)
	}
	if _, ok := meta["up"]; ok {
		t.Fatal("metadata for up, which Prometheus makes itself and has none")
	}
	var bi map[string]string
	json.Unmarshal(get(t, srv.URL, "/api/v1/status/buildinfo", nil).Data, &bi)
	if bi["version"] != Version {
		t.Fatalf("buildinfo %v", bi)
	}
	var cfg map[string]string
	json.Unmarshal(get(t, srv.URL, "/api/v1/status/config", nil).Data, &cfg)
	if !strings.Contains(cfg["yaml"], "scrape_interval: 30s") || !strings.Contains(cfg["yaml"], "job_name: serviceMonitor/monitoring/kube-prometheus-stack-prometheus-node-exporter/0") {
		t.Fatalf("config %s", cfg["yaml"])
	}
	var rules struct {
		Groups []ruleGroup `json:"groups"`
	}
	json.Unmarshal(get(t, srv.URL, "/api/v1/rules", nil).Data, &rules)
	if len(rules.Groups) != 2 || rules.Groups[0].Rules[0].Type != "alerting" || rules.Groups[0].Interval != 30 {
		t.Fatalf("rules %+v", rules)
	}
	json.Unmarshal(get(t, srv.URL, "/api/v1/rules", url.Values{"type": {"record"}}).Data, &rules)
	if len(rules.Groups) != 0 {
		t.Fatal("recording rules where there are none")
	}
	for _, path := range []string{"/-/ready", "/-/healthy"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s: %v", path, err)
		}
		resp.Body.Close()
	}
	resp, _ = http.Get(srv.URL + "/api/v1/nope")
	if resp.StatusCode != 404 {
		t.Fatalf("an unknown path: %s", resp.Status)
	}
	resp.Body.Close()
}

func TestRequestsCounted(t *testing.T) {
	p, _, srv := newProm(t, Options{})
	if p.Requests() != 0 {
		t.Fatal("requests before any")
	}
	get(t, srv.URL, "/api/v1/query", url.Values{"query": {"1"}})
	get(t, srv.URL, "/api/v1/labels", nil)
	if p.Requests() != 2 {
		t.Fatalf("%d requests", p.Requests())
	}
}

// fabric-drop-history: fifteen days ending at the zero, for the backtest
// (MX-18; the firing test's replay is firetest's).
func TestScenarioFabricDropHistory(t *testing.T) {
	_, _, srv := newProm(t, Options{}, "fabric-drop-history")
	day := 24 * time.Hour
	start := zero.Add(-15 * day)
	value := func(expr string, at time.Time) float64 {
		v := query(t, srv.URL, expr, at)
		if len(v) != 1 {
			t.Fatalf("%s at %s: %d samples", expr, at, len(v))
		}
		return v[0].float(t)
	}
	// Fifteen days of samples every 30 s, the last at the zero.
	if n := value(`count_over_time(kube_pod_info{namespace="lakehouse", pod="engine-executor-0"}[15d])`, zero); n != 15*2880 {
		t.Fatalf("%v samples in fifteen days", n)
	}
	// The drops: one executor at a time, then five at once, as drawn.
	drops := []struct {
		at   time.Duration
		pods []string
	}{
		{36 * time.Hour, []string{"lakehouse/engine-executor-1"}},
		{time.Duration(3.2 * float64(day)), []string{"lakehouse/engine-executor-3"}},
		{time.Duration(5.7 * float64(day)), []string{"lakehouse/engine-executor-0", "lakehouse/engine-executor-1", "lakehouse/engine-executor-2", "lakehouse/engine-executor-3", "lakehouse/engine-executor-4"}},
		{time.Duration(7.4 * float64(day)), []string{"lakehouse/engine-executor-2"}},
		{time.Duration(9.9 * float64(day)), []string{"lakehouse/engine-executor-4"}},
		{time.Duration(12.3 * float64(day)), []string{"lakehouse/engine-executor-5"}},
	}
	for _, d := range drops {
		at := start.Add(d.at).Truncate(30 * time.Second)
		if got := query(t, srv.URL, firing, at.Add(-30*time.Second)); len(got) != 0 {
			t.Fatalf("before the drop at %s: %v", d.at, pods(got))
		}
		if got := pods(query(t, srv.URL, firing, at)); !slices.Equal(got, d.pods) {
			t.Fatalf("the drop at %s: %v, want %v", d.at, got, d.pods)
		}
	}
	// Six restarts in all: five after a drop, one with none before it.
	if n := value(`sum(kube_pod_container_status_restarts_total{namespace="lakehouse"})`, zero); n != 6 {
		t.Fatalf("%v restarts", n)
	}
	// The rollout: nine minutes with fewer than six replicas updated, and
	// a new revision current at its end.
	if n := value(`count_over_time((kube_statefulset_status_replicas_updated{namespace="lakehouse"} < 6)[15d:30s])`, zero); n != 18 {
		t.Fatalf("%v samples of the rollout", n)
	}
	if got := query(t, srv.URL, `kube_statefulset_status_current_revision{namespace="lakehouse", revision="engine-executor-7d9f8"}`, zero); len(got) != 1 {
		t.Fatal("the new revision is not current")
	}
}
