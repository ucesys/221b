package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/home"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/views"
)

// --- Home's last 24 hours (HM-18 to HM-21) ---

func askDay(t *testing.T, c *http.Client, base, query string) homeDayAnswer {
	t.Helper()
	r, b := send(t, c, http.MethodGet, base+"/api/v1/home/day"+query, "")
	var out homeDayAnswer
	if err := json.Unmarshal([]byte(b), &out); r.StatusCode != http.StatusOK || err != nil {
		t.Fatalf("the day%s: %d %v %s", query, r.StatusCode, err, b)
	}
	return out
}

func lineKeys(a homeDayAnswer) []string {
	out := []string{}
	for _, l := range a.Lines {
		out = append(out, l.Key)
	}
	return out
}

// dayOf is a history of the last 25 hours, looked at each minute, in which
// some alerts were on: from and to are so long before now.
type wasOn struct {
	from, to time.Duration
	alert    alerthistory.Alert
}

func dayOf(t *testing.T, now time.Time, list ...wasOn) *alerthistory.Memory {
	t.Helper()
	m := alerthistory.NewMemorySince(now.Add(-25 * time.Hour))
	for at := now.Add(-25 * time.Hour); !at.After(now); at = at.Add(time.Minute) {
		var on []alerthistory.Alert
		for _, x := range list {
			if !at.Before(now.Add(-x.from)) && at.Before(now.Add(-x.to)) {
				on = append(on, x.alert)
			}
		}
		if err := m.Look(context.Background(), clusters.LocalID, at, func(open []alerthistory.Alert) alerthistory.Changes { return alerthistory.Compare(open, on) }); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func podAlert(ns, name, severity string) alerthistory.Alert {
	return alerthistory.Alert{Kind: views.AlertPod, ObjectKind: "Pod", Namespace: ns, Name: name, Severity: severity, Reason: "Error"}
}

// The bars are of the alerts the person may see: one of a namespace that is
// not theirs marks nothing (HM-18). A cluster's line has the changes of the
// day as the person's Timeline has them (HM-20), and one cluster has a line
// for each namespace with an alert or a change, the worst first, the rest
// counted (HM-21).
func TestHomesDayAsEachPersonMaySeeIt(t *testing.T) {
	now := time.Now().UTC()
	hist := dayOf(t, now,
		wasOn{9 * time.Hour, 8 * time.Hour, podAlert("web", "shop", views.SevPending)},
		wasOn{5 * time.Hour, 4 * time.Hour, podAlert("kube-system", "dns", views.SevFailed)},
		wasOn{3 * time.Hour, 2 * time.Hour, alerthistory.Alert{Kind: views.AlertNode, ObjectKind: "Node", Name: "n2", Severity: views.SevError, Reason: "Not ready"}},
		// A namespace deleted since is asked about too.
		wasOn{7 * time.Hour, 6 * time.Hour, podAlert("gone", "old", views.SevFailed)},
	)
	var w homeWorld
	w = newHomeWorld(t, map[string]bool{"pods/": true, "pods/kube-system": true, "pods/default": true, "pods/gone": true}, withAlertHistory(hist), func(o *Options) {
		o.Timeline = actsTimeline(time.Now, func() *source { return w.local }, func() time.Time { return now }, func(time.Time) {})
	})
	adam := signIn(t, w.srv, "adam")
	a := askDay(t, adam, w.srv.URL, "")
	if len(a.Lines) != 1 || a.Lines[0].Key != "local" || len(a.Lines[0].Bars) != 48 || len(a.Cut) != 0 || a.Gaps {
		t.Fatalf("the cluster's line: %+v", a)
	}
	// Of the four alerts Adam sees web's and the node's.
	if bars := a.Lines[0].Bars; !strings.Contains(bars, "w") || strings.Count(bars, "e") < 2 || strings.Count(bars, "e") > 3 || strings.Contains(bars, "-") {
		t.Errorf("the bars of who sees web alone: %s", bars)
	}
	if !a.From.Equal(alerthistory.BarsFrom(a.To)) || a.To.Before(now) {
		t.Errorf("from %s to %s", a.From, a.To)
	}

	// The namespaces: the node's own line, web with its warning, and the
	// changes, one of them in analytics, which Adam's Timeline shows him as
	// it shows his page.
	a = askDay(t, adam, w.srv.URL, "?by=namespaces")
	if got := lineKeys(a); slices.Contains(got, "kube-system") || slices.Contains(got, "gone") || got[0] != "" || !slices.Contains(got, "web") {
		t.Errorf("the namespaces of who sees web alone: %q", got)
	}
	b := w
	b = newHomeWorld(t, nil, withAlertHistory(hist), func(o *Options) {
		o.Timeline = actsTimeline(time.Now, func() *source { return b.local }, func() time.Time { return now }, func(time.Time) {})
	})
	b.local.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "analytics"}})
	b.crash("web", "shop")
	sam := signIn(t, b.srv, "sam")
	a = askDay(t, sam, b.srv.URL, "?by=namespaces&cluster=local")
	// web is failing now; then the day's errors, by name where they are as
	// many; analytics had a change alone.
	if got := lineKeys(a); got[0] != "web" || got[len(got)-1] != "analytics" || len(got) != 5 {
		t.Errorf("the order: %q", got)
	}
	for _, l := range a.Lines {
		if len(l.Bars) != 48 || l.Now == nil {
			t.Errorf("%q: %+v", l.Key, l)
			continue
		}
		switch l.Key {
		case "web":
			if l.Now.Errors != 1 || l.Now.Total != 1 || len(l.Changes) != 1 || l.Changes[0].Text != "shop deleted through Watson" || !strings.Contains(l.Changes[0].Full, "kubectl delete pod shop") {
				t.Errorf("web: %+v %+v", *l.Now, l.Changes)
			}
		case "":
			// The fake cluster's nodes say nothing of being ready.
			if *l.Now != (homeNow{Total: 2}) {
				t.Errorf("the nodes: %+v", *l.Now)
			}
		case "analytics":
			if strings.Trim(l.Bars, "o") != "" || len(l.Changes) != 1 {
				t.Errorf("analytics: %+v", l)
			}
		}
	}
	// default had nothing; the nodes have a line.
	if a.Rest == nil || *a.Rest != (homeRest{Namespaces: 1}) || a.Cluster != "local" {
		t.Errorf("the rest: %+v", a.Rest)
	}

	// The marks of a cluster's line are its Timeline's changes.
	line := askDay(t, sam, b.srv.URL, "").Lines[0]
	_, tl, body := askTimeline(t, sam, b.srv.URL+"/api/v1/observability/timeline?cluster=local&show=changes&from="+now.Add(-23*time.Hour).Format(time.RFC3339)+"&to="+now.Add(time.Minute).Format(time.RFC3339))
	var want, got []string
	for _, e := range tl.Events {
		if e.Kind == "change" {
			want = append(want, e.Text)
		}
	}
	for _, m := range line.Changes {
		got = append(got, m.Full)
	}
	slices.Sort(want)
	slices.Sort(got)
	if len(want) != 2 || !slices.Equal(want, got) {
		t.Errorf("the Timeline has %q, Home %q\n%s", want, got, body)
	}

	for q, code := range map[string]int{"?by=apples": http.StatusBadRequest, "?by=namespaces&cluster=nowhere": http.StatusNotFound} {
		if r, b := send(t, sam, http.MethodGet, b.srv.URL+"/api/v1/home/day"+q, ""); r.StatusCode != code {
			t.Errorf("%s: %d %s", q, r.StatusCode, b)
		}
	}
}

// A cluster that cannot be reached keeps the bars of when it was, for who
// sees all of the console; and a history that cannot be read is said, with
// no bar drawn as healthy.
func TestHomesDayOfWhatCannotBeRead(t *testing.T) {
	now := time.Now().UTC()
	w := newHomeWorld(t, webOnly, withAlertHistory(dayOf(t, now, wasOn{5 * time.Hour, 4 * time.Hour, podAlert("kube-system", "dns", views.SevFailed)})))
	sam, adam := signIn(t, w.srv, "sam"), signIn(t, w.srv, "adam")
	w.local.SetInfo(func(i *kube.Info) {
		i.State, i.Message, i.Since = kube.StateDisconnected, "connection refused", time.Now().UTC()
	})
	if l := askDay(t, sam, w.srv.URL, "").Lines[0]; !strings.Contains(l.Bars, "e") {
		t.Errorf("a lost cluster's day: %+v", l)
	}
	if l := askDay(t, adam, w.srv.URL, "").Lines[0]; strings.Contains(l.Bars, "e") {
		t.Errorf("kube-system is not Adam's: %+v", l)
	}
	if a := askDay(t, sam, w.srv.URL, "?by=namespaces"); a.Rest != nil || len(a.Lines) != 1 || a.Lines[0].Now != nil {
		t.Errorf("the namespaces of a lost cluster: %+v", a)
	}

	w = newHomeWorld(t, nil)
	a := askDay(t, signIn(t, w.srv, "sam"), w.srv.URL, "")
	if a.Lines[0].Bars != "" || len(a.Cut) != 1 || !strings.Contains(a.Cut[0], "history of alerts") {
		t.Errorf("with no history: %+v", a)
	}
}

// The clusters: the worst now first, then by environment, then by their
// day, then by name.
func TestHomesLinesAreInOrder(t *testing.T) {
	list := []homeLine{{Key: "b", env: home.Development}, {Key: "a", env: home.Development}, {Key: "prod", env: home.Production}, {Key: "bad", env: "other", rank: 2},
		{Key: "lost", env: "other", rank: 3}, {Key: "worse", env: home.Development, Bars: "owe"}, {Key: "warned", env: home.Staging, rank: 1}}
	sortLines(list)
	if got := fmt.Sprint(lineKeys(homeDayAnswer{Lines: list})); got != "[lost bad warned prod worse a b]" {
		t.Error(got)
	}
}
