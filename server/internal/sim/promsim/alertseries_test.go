package promsim

import (
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"
)

// alertSeriesAt is what ALERTS holds at a moment, as "alertname pod
// alertstate", sorted.
func alertSeriesAt(t *testing.T, base, selector string, at time.Time) []string {
	t.Helper()
	var out []string
	for _, s := range query(t, base, "ALERTS"+selector, at) {
		out = append(out, s.Metric["alertname"]+" "+s.Metric["pod"]+" "+s.Metric["alertstate"])
	}
	slices.Sort(out)
	return out
}

// TestAlertsSeriesOfARule: the store keeps ALERTS for a script's rule, as
// a real Prometheus writes it: pending from the first evaluation, firing
// once the rule's hold has passed, gone when the alert ends; and only once
// the clock reaches it (MX-27).
func TestAlertsSeriesOfARule(t *testing.T) {
	_, c, srv := newProm(t, Options{}, "leak-day")
	oom2 := zero.Add(-(time.Hour + 35*time.Minute))
	cases := []struct {
		at   time.Time
		want []string
	}{
		{oom2.Add(-time.Minute), nil},
		{oom2, []string{"ExecutorRestarting engine-executor-2 pending"}},
		{oom2.Add(90 * time.Second), []string{"ExecutorRestarting engine-executor-2 pending"}},
		{oom2.Add(2 * time.Minute), []string{"ExecutorRestarting engine-executor-2 firing"}},
		{oom2.Add(4 * time.Minute), []string{"ExecutorRestarting engine-executor-2 firing"}},
		// increase()[5m] holds the restart for five minutes, then it ends.
		{oom2.Add(6 * time.Minute), nil},
		{zero.Add(-time.Hour).Add(3 * time.Minute), []string{"ExecutorRestarting engine-executor-4 firing"}},
	}
	for _, tc := range cases {
		if got := alertSeriesAt(t, srv.URL, "", tc.at); !slices.Equal(got, tc.want) {
			t.Errorf("at %s: %v, want %v", tc.at.Sub(zero), got, tc.want)
		}
	}
	// The labels: the series' own, the rule's, alertname and alertstate.
	v := query(t, srv.URL, `ALERTS{alertstate="firing"}`, oom2.Add(3*time.Minute))
	if len(v) != 1 {
		t.Fatalf("%d firing", len(v))
	}
	for k, want := range map[string]string{"__name__": "ALERTS", "alertname": "ExecutorRestarting", "alertstate": "firing", "severity": "warning",
		"namespace": "analytics", "pod": "engine-executor-2", "container": "executor", "job": "kube-state-metrics"} {
		if v[0].Metric[k] != want {
			t.Errorf("%s=%q, want %q", k, v[0].Metric[k], want)
		}
	}
	if _, ok := v[0].Metric["summary"]; ok {
		t.Error("an annotation is a label")
	}
	// ALERTS_FOR_STATE says since when, while it is active.
	for _, at := range []time.Time{oom2, oom2.Add(3 * time.Minute)} {
		v := query(t, srv.URL, `ALERTS_FOR_STATE{alertname="ExecutorRestarting"}`, at)
		if len(v) != 1 || v[0].float(t) != float64(oom2.Unix()) || v[0].Metric["alertstate"] != "" || v[0].Metric["pod"] != "engine-executor-2" {
			t.Errorf("ALERTS_FOR_STATE at %s: %+v", at.Sub(oom2), v)
		}
	}
	if v := query(t, srv.URL, `ALERTS_FOR_STATE`, oom2.Add(6*time.Minute)); len(v) != 0 {
		t.Errorf("ALERTS_FOR_STATE after it ended: %+v", v)
	}
	// A range of ALERTS answers over the day: firing from two minutes after
	// a restart to four (Prometheus 3's ranges leave their start out).
	r := get(t, srv.URL, "/api/v1/query_range", url.Values{"query": {`ALERTS{alertstate="firing"}`},
		"start": {strconv.FormatInt(zero.Add(-24*time.Hour).Unix(), 10)}, "end": {strconv.FormatInt(zero.Unix(), 10)}, "step": {"30"}})
	var m struct {
		Result []struct {
			Metric map[string]string `json:"metric"`
			Values [][2]any          `json:"values"`
		} `json:"result"`
	}
	if err := json.Unmarshal(r.Data, &m); err != nil || r.Status != "success" {
		t.Fatal(r.Error, err)
	}
	if len(m.Result) != 2 {
		t.Fatalf("%d firing series over the day", len(m.Result))
	}
	for _, s := range m.Result {
		if n := len(s.Values); n != 5 {
			t.Errorf("%s fired for %d evaluations", s.Metric["pod"], n)
		}
	}
	// Nothing after the clock.
	c.set(oom2.Add(-time.Minute))
	if got := alertSeriesAt(t, srv.URL, "", oom2.Add(3*time.Minute)); got != nil {
		t.Errorf("ALERTS ahead of the clock: %v", got)
	}
	// The API's alerts say what ALERTS holds, at every moment around the
	// restart.
	for d := -time.Minute; d <= 7*time.Minute; d += 30 * time.Second {
		at := oom2.Add(d)
		c.set(at)
		var api []string
		for _, a := range alertsNow(t, srv.URL) {
			api = append(api, a.Labels["alertname"]+" "+a.Labels["pod"]+" "+a.State)
		}
		slices.Sort(api)
		if got := alertSeriesAt(t, srv.URL, "", at); !slices.Equal(got, api) {
			t.Errorf("at %s: ALERTS %v, the API %v", d, got, api)
		}
	}
}

// TestAScriptsRulesReadItsOwnSeries: fabric-drop's rule names every
// restart in analytics, and leak-day's executors restart there too; each
// scenario's rule fires on its own series alone, in ALERTS and in the API.
func TestAScriptsRulesReadItsOwnSeries(t *testing.T) {
	_, c, srv := newProm(t, Options{}, "fabric-drop", "leak-day")
	oom2 := zero.Add(-(time.Hour + 35*time.Minute))
	c.set(oom2.Add(3 * time.Minute))
	if got := alertSeriesAt(t, srv.URL, "", oom2.Add(3*time.Minute)); !slices.Equal(got, []string{"ExecutorRestarting engine-executor-2 firing"}) {
		t.Errorf("ALERTS %v", got)
	}
	if a := alertsNow(t, srv.URL); len(a) != 1 || a[0].Labels["alertname"] != "ExecutorRestarting" {
		t.Errorf("the API's alerts %+v", a)
	}
	// fabric-drop's own restart, executor-3 at thirteen minutes, fires its
	// rule at once (no hold).
	restart := zero.Add(13 * time.Minute)
	c.set(restart.Add(time.Minute))
	if got := alertSeriesAt(t, srv.URL, `{alertname="ExecutorRestarted"}`, restart.Add(time.Minute)); !slices.Equal(got, []string{"ExecutorRestarted executor-3 firing"}) {
		t.Errorf("fabric-drop's ALERTS %v", got)
	}
}
