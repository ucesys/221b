package metrics

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"sigs.k8s.io/yaml"

	"github.com/ucesys/221b/server/internal/platform"
)

// The steps of a source's test, in order (MX-03), as a connection's test
// has them (clusters.Test): the Service exists (or the address is one),
// the console may reach it, it answers as Prometheus, how far back it
// keeps data, how often it scrapes.
const (
	StepService    = "service"
	StepAddress    = "address"
	StepAccess     = "access"
	StepPrometheus = "prometheus"
	StepRetention  = "retention"
	StepInterval   = "interval"
)

// Step is one step of a test: ok, warn, err, or muted when not reached.
type Step struct {
	Key  string `json:"k"`
	Tone string `json:"tone"`
	Text string `json:"t"`
}

// TestResult is a test's outcome.
type TestResult struct {
	Steps []Step `json:"steps"`
	OK    bool   `json:"ok"`
	// Summary sums it up; FailedStep and Error are the first step that
	// failed and its text.
	Summary    string `json:"summary"`
	FailedStep string `json:"failedStep,omitempty"`
	Error      string `json:"error,omitempty"`
	// Version is what the store says it is; RetentionSeconds and
	// ScrapeIntervalSeconds what the test found (0: not found).
	Version               string `json:"version,omitempty"`
	RetentionSeconds      int64  `json:"retentionSeconds"`
	ScrapeIntervalSeconds int    `json:"scrapeIntervalSeconds"`
}

// LastTest is what of the outcome a source keeps.
func (r TestResult) LastTest(at time.Time, by string) LastTest {
	return LastTest{At: at.UTC(), By: by, OK: r.OK, FailedStep: r.FailedStep, Error: r.Error, RetentionSeconds: r.RetentionSeconds, ScrapeIntervalSeconds: r.ScrapeIntervalSeconds}
}

// AccessReview asks the API server whether the console's account may get
// services/proxy for the resource name in the namespace: allowed, and the
// authorizer's reason when it says no.
type AccessReview func(ctx context.Context, namespace, name string) (allowed bool, reason string, err error)

// TestEnv is what a test reads besides the source.
type TestEnv struct {
	// Objects is the cluster's cache; nil when its connection is not
	// running.
	Objects platform.Source
	// Review asks the API server who may reach the Service.
	Review AccessReview
	// Client asks the store, or ClientErr says why there is none.
	Client    *Client
	ClientErr error
	// Scoper narrows the test's one query (the oldest sample's).
	Scoper Scoper
	Now    func() time.Time
}

type tester struct {
	steps []Step
	dead  bool
}

func (t *tester) add(key, tone, text string) {
	t.steps = append(t.steps, Step{Key: key, Tone: tone, Text: text})
	if tone == "err" {
		t.dead = true
	}
}

// Test runs a source's steps and says what each found and, where one
// fails, what to do. A step after one that failed is not reached.
func Test(ctx context.Context, src Source, env TestEnv) TestResult {
	if env.Now == nil {
		env.Now = time.Now
	}
	t := &tester{}
	var r TestResult
	switch src.Kind {
	case KindNone:
		return TestResult{Steps: []Step{}, Summary: "None: this cluster has no metrics source, so there is nothing to test."}
	case KindProxy:
		t.serviceStep(src, env)
		if !t.dead {
			t.accessStep(ctx, src, env)
		}
	case KindDirect:
		if env.ClientErr != nil {
			t.add(StepAddress, "err", sentence(env.ClientErr.Error()))
		} else {
			t.add(StepAddress, "ok", "The console asks "+src.Address+credentialText(src)+".")
		}
	default:
		return TestResult{Steps: []Step{}, Summary: "The source has no kind.", Error: "The source has no kind."}
	}
	if !t.dead && env.ClientErr != nil {
		t.add(StepPrometheus, "err", sentence(env.ClientErr.Error()))
	}
	if !t.dead {
		r.Version = t.prometheusStep(ctx, src, env)
	}
	if !t.dead {
		r.RetentionSeconds = t.retentionStep(ctx, env)
		r.ScrapeIntervalSeconds = t.intervalStep(ctx, env)
	}
	// What was not reached says so, in order.
	order := []string{StepService, StepAccess, StepPrometheus, StepRetention, StepInterval}
	if src.Kind == KindDirect {
		order = []string{StepAddress, StepAccess, StepPrometheus, StepRetention, StepInterval}
	}
	have := map[string]bool{}
	for _, s := range t.steps {
		have[s.Key] = true
	}
	for _, k := range order {
		if !have[k] {
			t.steps = append(t.steps, Step{Key: k, Tone: "muted", Text: "Not reached."})
		}
	}
	r.Steps = t.steps
	r.OK = !t.dead
	for _, s := range t.steps {
		if s.Tone == "err" {
			r.FailedStep, r.Error = s.Key, s.Text
			break
		}
	}
	if r.OK {
		parts := []string{"Ready"}
		if r.Version != "" {
			parts = append(parts, "version "+r.Version)
		}
		if r.RetentionSeconds > 0 {
			parts = append(parts, "keeps "+Days(r.RetentionSeconds))
		}
		if r.ScrapeIntervalSeconds > 0 {
			parts = append(parts, "scrapes every "+Seconds(r.ScrapeIntervalSeconds))
		}
		r.Summary = strings.Join(parts, ", ") + "."
	} else {
		r.Summary = r.Error
	}
	return r
}

func credentialText(src Source) string {
	if src.Credential == "" {
		return ", with no credential"
	}
	return ", with its credential"
}

func (t *tester) serviceStep(src Source, env TestEnv) {
	if env.Objects == nil {
		t.add(StepService, "err", "The connection to this cluster is not running, so its Service cannot be looked up: see the cluster's page.")
		return
	}
	var svc *corev1.Service
	for _, o := range env.Objects.Objects("services", src.Namespace) {
		if s, ok := o.(*corev1.Service); ok && s.Name == src.Service && s.Namespace == src.Namespace {
			svc = s
			break
		}
	}
	if svc == nil {
		t.add(StepService, "err", fmt.Sprintf("There is no Service %s in the namespace %s: check the namespace and the name, or install monitoring.", src.Service, src.Namespace))
		return
	}
	var ports []string
	found := false
	for _, p := range svc.Spec.Ports {
		if int(p.Port) == src.Port {
			found = true
		}
		if p.Name != "" {
			ports = append(ports, fmt.Sprintf("%d (%s)", p.Port, p.Name))
		} else {
			ports = append(ports, strconv.Itoa(int(p.Port)))
		}
	}
	if !found {
		t.add(StepService, "err", fmt.Sprintf("The Service %s has no port %d: it has %s.", src.Service, src.Port, strings.Join(ports, ", ")))
		return
	}
	if ready := readyEndpoints(env.Objects, src.Namespace, src.Service); ready == 0 {
		t.add(StepService, "warn", fmt.Sprintf("%s, port %d, but no pod is ready behind it.", src.Service, src.Port))
		return
	}
	t.add(StepService, "ok", fmt.Sprintf("%s, port %d.", src.Service, src.Port))
}

// readyEndpoints counts the ready endpoints of a Service's slices; -1
// when the cache holds no slice of it (it may not watch them).
func readyEndpoints(src platform.Source, namespace, service string) int {
	n, seen := 0, false
	for _, o := range src.Objects("endpointslices", namespace) {
		s, ok := o.(*discoveryv1.EndpointSlice)
		if !ok || s.Labels[discoveryv1.LabelServiceName] != service {
			continue
		}
		seen = true
		for _, e := range s.Endpoints {
			if e.Conditions.Ready == nil || *e.Conditions.Ready {
				n++
			}
		}
	}
	if !seen {
		return -1
	}
	return n
}

func (t *tester) accessStep(ctx context.Context, src Source, env TestEnv) {
	name := ProxyResourceName(src.Service, src.Port)
	if env.Review == nil {
		t.add(StepAccess, "err", "The console cannot ask this cluster what its account may do: see the cluster's page.")
		return
	}
	ok, reason, err := env.Review(ctx, src.Namespace, name)
	switch {
	case err != nil:
		t.add(StepAccess, "err", "Asking whether the console's account may reach the Service failed: "+sentence(err.Error()))
	case !ok:
		text := fmt.Sprintf("Forbidden: its account may not get services/proxy for %s in the namespace %s. Apply the Role below, then test again.", name, src.Namespace)
		if reason != "" {
			text = fmt.Sprintf("Forbidden: its account may not get services/proxy for %s in the namespace %s (%s). Apply the Role below, then test again.", name, src.Namespace, strings.TrimSuffix(reason, "."))
		}
		t.add(StepAccess, "err", text)
	default:
		t.add(StepAccess, "ok", fmt.Sprintf("Its account may get services/proxy for %s.", name))
	}
}

// prometheusStep asks for the store's build; one that does not say asks a
// query that needs no data. For a direct source its first answer is also
// the access step's.
func (t *tester) prometheusStep(ctx context.Context, src Source, env TestEnv) string {
	b, err := env.Client.buildInfo(ctx)
	var se *StoreError
	if src.Kind == KindDirect {
		switch {
		case errors.As(err, &se) && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden):
			t.add(StepAccess, "err", fmt.Sprintf("The store refused the console (%d): check the credential, and that it may read.", se.Status))
			return ""
		case err != nil && !errors.As(err, &se):
			t.add(StepAccess, "err", "Nothing answered: "+sentence(err.Error()))
			return ""
		}
		t.add(StepAccess, "ok", "It answered.")
	}
	if err == nil && b.Version != "" {
		t.add(StepPrometheus, "ok", "It answers the Prometheus API, version "+b.Version+".")
		return b.Version
	}
	if errors.As(err, &se) && se.Status == http.StatusForbidden && src.Kind == KindProxy {
		t.add(StepPrometheus, "err", "The API server refused the request (403): the Role is not in effect for the account the connection uses.")
		return ""
	}
	// Some stores do not say their build: a query proves the API.
	r, qerr := env.Client.Query(ctx, env.Scoper, "vector(1)", time.Time{})
	if qerr == nil && r.Type == "vector" {
		t.add(StepPrometheus, "ok", "It answers PromQL, though it does not say its version.")
		return ""
	}
	if err == nil {
		err = qerr
	}
	t.add(StepPrometheus, "err", "It does not answer as Prometheus: "+sentence(err.Error()))
	return ""
}

// probeAges are how far back the oldest sample is looked for when the
// store does not say how long it keeps data.
var probeAges = []time.Duration{24 * time.Hour, 3 * 24 * time.Hour, 7 * 24 * time.Hour, 14 * 24 * time.Hour, 30 * 24 * time.Hour,
	90 * 24 * time.Hour, 180 * 24 * time.Hour, 365 * 24 * time.Hour}

func (t *tester) retentionStep(ctx context.Context, env TestEnv) int64 {
	raw, err := env.Client.runtimeInfo(ctx)
	if err == nil {
		if d, ok := retentionOf(raw); ok {
			t.add(StepRetention, "ok", fmt.Sprintf("It keeps %s (%s).", Days(int64(d/time.Second)), raw))
			return int64(d / time.Second)
		}
	}
	// The store does not say: the oldest sample is found by asking.
	var held time.Duration
	for _, age := range probeAges {
		r, err := env.Client.Query(ctx, env.Scoper, "count(up)", env.Now().Add(-age))
		if err != nil && held == 0 {
			t.add(StepRetention, "warn", "It does not say how long it keeps data, and asking for its oldest sample failed: "+sentence(err.Error()))
			return 0
		}
		if err != nil || len(r.Series) == 0 {
			break
		}
		held = age
	}
	if held == 0 {
		t.add(StepRetention, "warn", "It does not say how long it keeps data, and holds less than a day: weekly baselines and backtests cannot run here.")
		return 0
	}
	text := fmt.Sprintf("It does not say how long it keeps data; it holds samples from %s back.", Days(int64(held/time.Second)))
	if held == probeAges[len(probeAges)-1] {
		text = fmt.Sprintf("It does not say how long it keeps data; it holds samples from at least %s back.", Days(int64(held/time.Second)))
	}
	t.add(StepRetention, "ok", text)
	return int64(held / time.Second)
}

// retentionOf reads Prometheus's storageRetention: "15d", "1d or 50GiB",
// or a size alone, which says nothing of time.
func retentionOf(raw string) (time.Duration, bool) {
	for _, part := range strings.Split(raw, " or ") {
		if d, err := ParseDuration(strings.TrimSpace(part)); err == nil && d > 0 {
			return d, true
		}
	}
	return 0, false
}

func (t *tester) intervalStep(ctx context.Context, env TestEnv) int {
	counts, err := env.Client.targetIntervals(ctx)
	if err == nil && len(counts) > 0 {
		type iv struct {
			text string
			n    int
		}
		var list []iv
		total := 0
		for k, n := range counts {
			list = append(list, iv{k, n})
			total += n
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].n != list[j].n {
				return list[i].n > list[j].n
			}
			return list[i].text < list[j].text
		})
		if d, err := ParseDuration(list[0].text); err == nil && d >= time.Second {
			sec := int(d / time.Second)
			t.add(StepInterval, "ok", fmt.Sprintf("It scrapes most targets every %s (%d of %d).", Seconds(sec), list[0].n, total))
			return sec
		}
	}
	if y, err := env.Client.configYAML(ctx); err == nil {
		var cfg struct {
			Global struct {
				ScrapeInterval string `json:"scrape_interval"`
			} `json:"global"`
		}
		if yaml.Unmarshal([]byte(y), &cfg) == nil {
			raw := cfg.Global.ScrapeInterval
			if raw == "" {
				raw = "1m" // Prometheus's own default
			}
			if d, err := ParseDuration(raw); err == nil && d >= time.Second {
				sec := int(d / time.Second)
				t.add(StepInterval, "ok", fmt.Sprintf("It scrapes every %s, as its configuration says.", Seconds(sec)))
				return sec
			}
		}
	}
	// A store in front of others (Thanos query) lists targets without
	// their interval and has no configuration of its own; Prometheus's own
	// series name the intervals its targets are scraped at.
	if r, err := env.Client.Query(ctx, env.Scoper, `count by (interval) (prometheus_target_interval_length_seconds)`, time.Time{}); err == nil && len(r.Series) > 0 {
		var secs []int
		for _, ser := range r.Series {
			if d, err := ParseDuration(ser.Labels["interval"]); err == nil && d >= time.Second {
				secs = append(secs, int(d/time.Second))
			}
		}
		sort.Ints(secs)
		secs = slicesCompact(secs)
		switch {
		case len(secs) == 1:
			t.add(StepInterval, "ok", fmt.Sprintf("It scrapes every %s, as the Prometheus behind it say.", Seconds(secs[0])))
			return secs[0]
		case len(secs) > 1:
			var words []string
			for _, s := range secs {
				words = append(words, Seconds(s))
			}
			t.add(StepInterval, "warn", "It scrapes at "+strings.Join(words, ", ")+", and does not say which most targets use: how soon a warning can come depends on the series.")
			return 0
		}
	}
	t.add(StepInterval, "warn", "It does not say how often it scrapes: how soon a warning can come is not known here.")
	return 0
}

func slicesCompact(s []int) []int {
	var out []int
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// ParseDuration reads a Prometheus duration: "30s", "1m30s", "15d", "2w",
// "1y", "500ms".
func ParseDuration(s string) (time.Duration, error) {
	if s == "" || s == "0" {
		return 0, fmt.Errorf("an empty duration")
	}
	units := []struct {
		suffix string
		d      time.Duration
	}{{"ms", time.Millisecond}, {"y", 365 * 24 * time.Hour}, {"w", 7 * 24 * time.Hour}, {"d", 24 * time.Hour}, {"h", time.Hour}, {"m", time.Minute}, {"s", time.Second}}
	var total time.Duration
	rest := s
	for rest != "" {
		i := 0
		for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i == 0 || i > 12 {
			return 0, fmt.Errorf("%q is not a duration", s)
		}
		n, _ := strconv.ParseInt(rest[:i], 10, 64)
		rest = rest[i:]
		matched := false
		for _, u := range units {
			if strings.HasPrefix(rest, u.suffix) {
				total += time.Duration(n) * u.d
				rest = rest[len(u.suffix):]
				matched = true
				break
			}
		}
		if !matched {
			return 0, fmt.Errorf("%q is not a duration", s)
		}
	}
	return total, nil
}

// Days says a length of time in days, or hours under a day.
func Days(sec int64) string {
	d := time.Duration(sec) * time.Second
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d days", int64(d/(24*time.Hour)))
	case d >= 24*time.Hour:
		return "1 day"
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", int64(d/time.Hour))
	}
	return d.String()
}

// Seconds says an interval: "30 s", "2 min".
func Seconds(sec int) string {
	if sec >= 60 && sec%60 == 0 {
		return fmt.Sprintf("%d min", sec/60)
	}
	return fmt.Sprintf("%d s", sec)
}

func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}
