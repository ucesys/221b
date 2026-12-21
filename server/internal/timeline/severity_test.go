package timeline

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/clusteralerts"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/views"
)

// --- Alerts and cases marked (MX-74), and each line's severity (MX-75) ---

// withCases is the design's day with two cases opened on the executors,
// C-12 at 16:40 (a P1) and C-13 at 17:10 (a P3).
func withCases(d *day) {
	d.svc.o.Cases = func(_ context.Context, _ string, _ []firetest.Object, _, to time.Time) ([]stats.Span, error) {
		return []stats.Span{
			{From: zero.Add(-80 * time.Minute), To: to, Reason: stats.SpanCase, Ref: "C-12"},
			{From: zero.Add(-50 * time.Minute), To: to, Reason: stats.SpanCase, Ref: "C-13"},
		}, nil
	}
}

// TestAlertsAndCasesAreMarkedMX74: an alert of the history, the cluster's
// own Prometheus alert and a case are marks on the chart, as the changes
// and what Kubernetes saw are, so that their lines are numbered too.
func TestAlertsAndCasesAreMarkedMX74(t *testing.T) {
	d := newDay(t)
	withCases(d)
	ans, err := d.svc.Build(context.Background(), Viewer{Querier: d.as(t, consoleGrant), May: everyone}, Request{Cluster: cluster, Object: engine, From: zero.Add(-9 * time.Hour), To: zero})
	if err != nil {
		t.Fatal(err)
	}
	var marks []string
	for _, m := range ans.Marks {
		marks = append(marks, m.At.Format("15:04")+" "+m.Kind+" "+m.Text)
	}
	for _, want := range []string{
		"16:27 alert Alert: engine-executor-2, OOMKilled",
		"16:27 cluster-alert Prometheus alert ExecutorRestarting firing on engine-executor-2",
		"16:40 case Case C-12 opened",
		"17:10 case Case C-13 opened",
	} {
		if !slices.Contains(marks, want) {
			t.Errorf("no mark %q in\n%s", want, strings.Join(marks, "\n"))
		}
	}
	// Each mark is a line of the table; a metric moment is none.
	for _, m := range ans.Marks {
		if m.Kind == KindMetric || !slices.ContainsFunc(ans.Events, func(e Event) bool { return e.At.Equal(m.At) && e.Kind == m.Kind && e.Text == m.Text }) {
			t.Errorf("mark %s %s", m.Kind, m.Text)
		}
	}
}

// TestEachLineHasItsSeverityMX75: one scale for every line, with the word
// it was read from; changes, metric moments and Kubernetes' other lines
// have none.
func TestEachLineHasItsSeverityMX75(t *testing.T) {
	d := newDay(t)
	withCases(d)
	d.svc.o.Priorities = func(_ context.Context, c string) (map[string]int, error) {
		if c != cluster {
			t.Errorf("priorities of %s", c)
		}
		return map[string]int{"C-12": 1, "C-13": 3}, nil
	}
	d.anomalies.list[0].Risk = lestrade.Risk{Level: lestrade.RiskHigh, Reason: "On course to its limit within a day."}
	ans, err := d.svc.Build(context.Background(), Viewer{Querier: d.as(t, consoleGrant), May: everyone}, Request{Cluster: cluster, Object: engine, From: zero.Add(-9 * time.Hour), To: zero})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range ans.Events {
		got = append(got, fmt.Sprintf("%s %s %s: %s (%s)", e.At.Format("15:04"), e.Kind, e.Text, e.Severity, e.SeverityWord))
	}
	want := []string{
		"09:10 change Helm release engine revision 41 deployed (chart engine 4.1.0):  ()",
		"09:12 metric Memory floor of StatefulSet engine-executor starts rising, on all 6 replicas:  ()",
		"11:10 trend Trend A-12 raised: reaches the 8 GiB limit in 5 to 7 hours: high (high risk)",
		"16:25 kubernetes engine-executor-2 restarted, reason OOMKilled: high (OOMKilled)",
		"16:27 alert Alert: engine-executor-2, OOMKilled: high (OOMKilled (Kubernetes))",
		"16:27 cluster-alert Prometheus alert ExecutorRestarting firing on engine-executor-2: medium (warning (Prometheus))",
		"16:40 case Case C-12 opened: high (P1)",
		"17:00 kubernetes engine-executor-4 restarted, reason OOMKilled: high (OOMKilled)",
		"17:02 cluster-alert Prometheus alert ExecutorRestarting firing on engine-executor-4: medium (warning (Prometheus))",
		"17:10 case Case C-13 opened: low (P3)",
	}
	// The latency's moment, at 16:25 or 16:26, has none.
	got = slices.DeleteFunc(got, func(l string) bool {
		if strings.Contains(l, "p99") {
			if !strings.HasSuffix(l, ":  ()") {
				t.Errorf("the latency's moment: %s", l)
			}
			return true
		}
		return false
	})
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A node not ready is high; under pressure it has none.
	at := zero.Add(-30 * time.Minute)
	pts := []metrics.Point{{T: at, V: 1}, {T: at.Add(30 * time.Second), V: 1}}
	q := canned{"kube_node_status_condition": {
		{Labels: map[string]string{"node": "w-07", "condition": "Ready"}, Points: pts},
		{Labels: map[string]string{"node": "w-08", "condition": "MemoryPressure"}, Points: pts},
	}}
	svc := New(Options{Store: func(context.Context, string) (time.Duration, clusteralerts.Store) {
		return 30 * time.Second, clusteralerts.Store{}
	}})
	nodes, err := svc.Build(context.Background(), Viewer{Querier: q, May: everyone}, Request{Cluster: cluster, From: zero.Add(-time.Hour), To: zero, Show: ShowKubernetes})
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, e := range nodes.Events {
		got = append(got, e.Text+": "+e.Severity+" ("+e.SeverityWord+")")
	}
	if want := []string{"Node w-07 not ready: high (NotReady)", "Node w-08 MemoryPressure:  ()"}; !slices.Equal(got, want) {
		t.Errorf("the nodes: %v", got)
	}
}

// The scale, word by word.
func TestTheSeverityScaleMX75(t *testing.T) {
	for _, tc := range []struct {
		got        [2]string
		sev, words string
	}{
		{pair(storeAlertSeverity("critical", clusteralerts.SeverityError)), SeverityHigh, "critical (Prometheus)"},
		{pair(storeAlertSeverity("error", clusteralerts.SeverityError)), SeverityHigh, "error (Prometheus)"},
		{pair(storeAlertSeverity("warning", clusteralerts.SeverityWarning)), SeverityMedium, "warning (Prometheus)"},
		{pair(storeAlertSeverity("info", clusteralerts.SeverityWarning)), SeverityLow, "info (Prometheus)"},
		{pair(storeAlertSeverity("page", clusteralerts.SeverityWarning)), SeverityMedium, "page (Prometheus)"},
		{pair(storeAlertSeverity("", clusteralerts.SeverityWarning)), SeverityMedium, "no severity (Prometheus)"},
		{pair(alertSeverity(views.SevFailed, "CrashLoopBackOff")), SeverityHigh, "failed (Kubernetes)"},
		{pair(alertSeverity(views.SevError, "")), SeverityHigh, "error (Kubernetes)"},
		{pair(alertSeverity(views.SevWarning, "")), SeverityMedium, "warning (Kubernetes)"},
		{pair(alertSeverity(views.SevPending, "")), SeverityMedium, "pending (Kubernetes)"},
		{pair(alertSeverity(views.SevRecovered, "OOMKilled")), SeverityHigh, "OOMKilled (Kubernetes)"},
		{pair(riskSeverity(lestrade.RiskMedium, "warning")), SeverityMedium, "medium risk"},
		{pair(riskSeverity(lestrade.RiskLow, "error")), SeverityLow, "low risk"},
		{pair(riskSeverity("", "error")), SeverityHigh, "error"},
		{pair(signatureSeverity("warning")), SeverityMedium, "warning"},
		{pair(prioritySeverity(0)), SeverityHigh, "P0"},
		{pair(prioritySeverity(1)), SeverityHigh, "P1"},
		{pair(prioritySeverity(2)), SeverityMedium, "P2"},
		{pair(prioritySeverity(3)), SeverityLow, "P3"},
	} {
		if tc.got != [2]string{tc.sev, tc.words} {
			t.Errorf("%v, want %s (%s)", tc.got, tc.sev, tc.words)
		}
	}
}

func pair(a, b string) [2]string { return [2]string{a, b} }
