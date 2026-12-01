package live

import (
	"encoding/json"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/views"
)

func crashing(ns, name string) *corev1.Pod {
	p := pod(ns, name, "a")
	p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "app", RestartCount: 5, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}}
	return p
}

// countIn is the count a snapshot carries, and whether it carries one.
func countIn(t *testing.T, snap []byte) (AlertCount, bool) {
	t.Helper()
	var in struct {
		Alerts *AlertCount `json:"alerts"`
	}
	if err := json.Unmarshal(snap, &in); err != nil {
		t.Fatal(err)
	}
	if in.Alerts == nil {
		return AlertCount{}, false
	}
	return *in.Alerts, true
}

// ofRows counts the alerts a browser with the filter gets, as it would.
func ofRows(t *testing.T, s *Store, f Filter) AlertCount {
	t.Helper()
	var out AlertCount
	for _, raw := range decodeSnapshot(t, s.Snapshot([]string{ViewAlerts}, f)).Views[ViewAlerts].Rows {
		var r views.AlertRow
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		if r.Severity == views.SevRecovered {
			continue
		}
		out.Count++
		if r.Ack == nil && (r.Severity == views.SevFailed || r.Severity == views.SevError) {
			out.Failing = true
		}
	}
	return out
}

// A page that shows how many alerts there are gets that and no rows of
// them: of the alerts the person may see, as the rows would count, and
// again when it changes for them and not else (check-29).
func TestTheAlertsCountIsOfWhatThePersonMaySee(t *testing.T) {
	src := fake.New("a")
	for _, ns := range []string{"web", "kube-system"} {
		src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})
	}
	src.Put(crashing("web", "shop"))
	src.Put(crashing("kube-system", "dns"))
	s := New(src, Options{Cluster: "local"})
	mark := func(keys ...string) {
		s.Notify(kube.Change{Views: map[string][]string{ViewAlerts: keys}})
		s.Process()
	}
	f := &onlyNamespaces{in: map[string]bool{"web": true}}

	// Before the first list, the alerts are not known, and not said to be none.
	early, start, err := s.SubscribeCounting(nil, f)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Unsubscribe(early)
	if _, ok := countIn(t, start); ok {
		t.Fatalf("a count before the alerts are known: %s", start)
	}
	ch := listed()
	ch.Mark(ViewAlerts, kube.AllRows)
	s.Notify(ch)
	s.Process()
	var first []AlertCount
	for _, m := range take(t, early).meta {
		if m.Alerts != nil {
			first = append(first, *m.Alerts)
		}
	}
	if len(first) != 1 || first[0] != (AlertCount{Count: 1, Failing: true}) {
		t.Fatalf("once they are known: %+v", first)
	}

	all, startAll, err := s.SubscribeCounting(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Unsubscribe(all)
	some, startSome, err := s.SubscribeCounting([]string{ViewPods}, f)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Unsubscribe(some)
	rows, startRows, err := s.Subscribe([]string{ViewAlerts}, f)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Unsubscribe(rows)
	if c, _ := countIn(t, startAll); c != (AlertCount{Count: 2, Failing: true}) || c != ofRows(t, s, nil) {
		t.Fatalf("the console's count: %+v", c)
	}
	if c, _ := countIn(t, startSome); c != (AlertCount{Count: 1, Failing: true}) || c != ofRows(t, s, f) {
		t.Fatalf("the limited person's count: %+v", c)
	}
	if _, ok := countIn(t, startRows); ok {
		t.Fatal("a count beside the alerts")
	}
	for _, snap := range [][]byte{startAll, startSome} {
		if strings.Contains(string(snap), "CrashLoopBackOff\",\"events") || len(decodeSnapshot(t, snap).Views[ViewAlerts].Rows) != 0 {
			t.Fatalf("an alert's row came with the count: %s", snap)
		}
	}

	sent := func(sub *Sub) []AlertCount {
		t.Helper()
		var out []AlertCount
		got := take(t, sub)
		for _, r := range got.rows {
			if r.View == ViewAlerts && sub != rows {
				t.Fatalf("an alert's row came after the count: %+v", r)
			}
		}
		for _, m := range got.meta {
			if m.Alerts != nil {
				out = append(out, *m.Alerts)
			}
		}
		return out
	}
	expect := func(what string, sub *Sub, want ...AlertCount) {
		t.Helper()
		got := sent(sub)
		if len(got) != len(want) {
			t.Fatalf("%s: %+v, want %+v", what, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: %+v, want %+v", what, got, want)
			}
		}
	}
	sent(rows)

	// Another in a namespace the person may not see: theirs says nothing.
	src.Put(crashing("kube-system", "proxy"))
	mark("pod:kube-system/proxy")
	expect("a hidden alert, the console", all, AlertCount{Count: 3, Failing: true})
	expect("a hidden alert, the limited person", some)
	expect("a hidden alert, a page with the alerts", rows)

	// A change that leaves the count as it was is not sent.
	p := crashing("web", "shop")
	p.Status.ContainerStatuses[0].RestartCount = 6
	src.Put(p)
	mark("pod:web/shop")
	expect("more restarts, the console", all)
	expect("more restarts, the limited person", some)

	// It recovers: gone from both counts.
	src.Put(pod("web", "shop", "a"))
	mark("pod:web/shop")
	expect("recovered, the console", all, AlertCount{Count: 2, Failing: true})
	expect("recovered, the limited person", some, AlertCount{})
	if got := ofRows(t, s, f); got != (AlertCount{}) {
		t.Fatalf("by the rows: %+v", got)
	}

	// The person's access grows: the fresh snapshot counts what they see now.
	f.in["kube-system"] = true
	some.Resync()
	if c, ok := countIn(t, s.Restart(some)); !ok || c != (AlertCount{Count: 2, Failing: true}) || c != ofRows(t, s, f) {
		t.Fatalf("after their access grew: %+v", c)
	}
	// The count sent then is the one changes are told from.
	src.Put(pod("kube-system", "proxy", "a"))
	mark("pod:kube-system/proxy")
	expect("after the fresh snapshot", some, AlertCount{Count: 1, Failing: true})

	// A count of what they could see before does not come after the
	// snapshot of what they see now.
	src.Put(crashing("kube-system", "proxy"))
	mark("pod:kube-system/proxy")
	f.in["kube-system"] = false
	if c, ok := countIn(t, s.Restart(some)); !ok || c != (AlertCount{}) {
		t.Fatalf("after their access shrank: %+v", c)
	}
	expect("after that snapshot", some)
}

// Acknowledged, an alert still counts, and fails no more; a resolved one
// does not count (check-29, as badgeOf in web/src/lib/alerts.test.ts).
func TestTheAlertsCountFollowsAcknowledgements(t *testing.T) {
	for _, c := range []struct {
		rows []countedAlert
		want AlertCount
	}{
		{nil, AlertCount{}},
		{[]countedAlert{{Severity: views.SevFailed}}, AlertCount{1, true}},
		{[]countedAlert{{Severity: views.SevError}, {Severity: views.SevPending}}, AlertCount{2, true}},
		{[]countedAlert{{Severity: views.SevPending}, {Severity: views.SevWarning}}, AlertCount{2, false}},
		{[]countedAlert{{Severity: views.SevFailed, Ack: json.RawMessage(`{"by":"ann"}`)}}, AlertCount{1, false}},
		{[]countedAlert{{Severity: views.SevError, Ack: json.RawMessage("null")}}, AlertCount{1, true}},
	} {
		if got := alertCount(c.rows, nil); got != c.want {
			t.Errorf("%+v counts %+v, want %+v", c.rows, got, c.want)
		}
	}
}
