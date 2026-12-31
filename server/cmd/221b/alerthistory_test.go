package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/options"
)

// The days of the history are the option as it stands, 90 as built in,
// in All options.
func TestTheDaysOfTheHistoryOfAlertsAreTheOption(t *testing.T) {
	ctx := context.Background()
	w := &wiring{log: slog.New(slog.DiscardHandler), database: dbtest.Open(t)}
	w.wireAlertHistory()
	if days, err := w.alertHistoryDays(ctx); err != nil || days != 90 {
		t.Fatalf("as built in: %d %v", days, err)
	}
	if err := w.options().Save(ctx, options.Author{Name: "Sam", SuperAdmin: true}, options.Edit{Set: alerthistory.DaysOption,
		Values: map[string]json.RawMessage{alerthistory.DaysOption: json.RawMessage("30")}, Versions: map[string]int{alerthistory.DaysOption: 0}}); err != nil {
		t.Fatal(err)
	}
	if days, err := w.alertHistoryDays(ctx); err != nil || days != 30 {
		t.Errorf("set to 30: %d %v", days, err)
	}
	for _, v := range []string{"0", "3651", `"ninety"`} {
		if err := w.options().Save(ctx, options.Author{Name: "Sam", SuperAdmin: true}, options.Edit{Set: alerthistory.DaysOption,
			Values: map[string]json.RawMessage{alerthistory.DaysOption: json.RawMessage(v)}, Versions: map[string]int{alerthistory.DaysOption: 1}}); err == nil {
			t.Errorf("%s days were taken", v)
		}
	}
	found := false
	for _, g := range w.options().Groups() {
		if _, _, ok := g.Option(alerthistory.DaysOption); ok {
			found = true
		}
	}
	if !found || !slices.Contains(w.inDatabase, "observability") {
		t.Errorf("in All options %v, domains %v", found, w.inDatabase)
	}
}

// MX-35, the hand-over's three: the history is kept by a console where no
// alert job is on; an alert that appears and clears leaves one row with
// both times; and a restart of the console goes on with an alert still
// there in its row, without ending it and opening it again.
func TestTheHistoryOfAlertsIsKeptWithoutAnAlertJobAndOverARestart(t *testing.T) {
	cfg := dbtest.Config(t)
	c := newSimCluster(t)
	o := consoleOptions{database: &cfg, alertEvery: 200 * time.Millisecond}
	con := c.start(t, o)
	if con.url == "" {
		t.Fatalf("the console did not start:\n%s", con.logs.String())
	}
	ctx := context.Background()
	list, err := con.w.jobsW.svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range list {
		if j.On && j.When.Event == jobs.EventAlert {
			t.Fatalf("an alert job is on: %s", j.ID)
		}
	}
	pods, err := c.cs.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var ns, name string
	for _, p := range pods.Items {
		if p.Namespace != "kube-system" && p.Spec.NodeName != "" {
			ns, name = p.Namespace, p.Name
			break
		}
	}
	if name == "" {
		t.Fatal("no pod to crash")
	}
	d := dbtest.OpenConfig(t, cfg)
	sim := func(what string) {
		t.Helper()
		resp, err := http.Post(c.url+"/sim/pods/"+ns+"/"+name+"/"+what, "application/json", strings.NewReader("{}"))
		if err != nil || resp.StatusCode/100 != 2 {
			t.Fatalf("%s: %v %v", what, err, resp)
		}
		resp.Body.Close()
	}
	// rows are the pod's rows in the history, every one.
	rows := func() map[string]alerthistory.Alert {
		out := map[string]alerthistory.Alert{}
		r, err := d.Pool().Query(ctx, `SELECT alert_history_id::text, cluster_id, severity, reason, began_at, ended_at, seen_at FROM alert_history
			WHERE alert_kind = 'pod' AND object_namespace = $1 AND object_name = $2`, ns, name)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		for r.Next() {
			var a alerthistory.Alert
			if err := r.Scan(&a.ID, &a.Cluster, &a.Severity, &a.Reason, &a.Began, &a.Ended, &a.Seen); err != nil {
				t.Fatal(err)
			}
			out[a.ID] = a
		}
		return out
	}
	waitFor := func(what string, ok func(map[string]alerthistory.Alert) bool) map[string]alerthistory.Alert {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			if r := rows(); ok(r) {
				return r
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %+v", what, rows())
			}
		}
	}
	one := func(want func(alerthistory.Alert) bool) func(map[string]alerthistory.Alert) bool {
		return func(r map[string]alerthistory.Alert) bool {
			for _, a := range r {
				return len(r) == 1 && want(a)
			}
			return false
		}
	}

	sim("crash")
	waitFor("the crash's alert begins", one(func(a alerthistory.Alert) bool {
		return a.Cluster == "local" && a.Ended == nil && a.Severity == "failed" && a.Reason == "CrashLoopBackOff"
	}))
	sim("heal")
	waitFor("it ends", one(func(a alerthistory.Alert) bool { return a.Ended != nil && a.Ended.After(a.Began) }))

	// It crashes again: a second row. The console restarts while the pod
	// still crashes: the row goes on.
	sim("crash")
	open := waitFor("a second alert begins", func(r map[string]alerthistory.Alert) bool {
		n := 0
		for _, a := range r {
			if a.Ended == nil {
				n++
			}
		}
		return len(r) == 2 && n == 1
	})
	var id string
	for _, a := range open {
		if a.Ended == nil {
			id = a.ID
		}
	}
	if err := con.stop(); err != nil {
		t.Fatal(err)
	}
	again := c.start(t, o)
	if again.url == "" {
		t.Fatalf("the console did not start again:\n%s", again.logs.String())
	}
	// The new console's recorder looks once it leads and its cluster is
	// listed, which a busy machine took more than 2 seconds for (CI,
	// December 22, 2026): the row goes on once it has looked, and still
	// after many looks more, never ended and opened again.
	goesOn := func(r map[string]alerthistory.Alert) bool {
		return len(r) == 2 && r[id].Ended == nil && r[id].Seen.After(open[id].Seen)
	}
	seen := waitFor("after the restart the alert goes on in its row "+id, goesOn)[id].Seen
	time.Sleep(2 * time.Second)
	if after := rows(); !goesOn(after) || !after[id].Seen.After(seen) {
		t.Errorf("after the restart's looks the alert did not go on in its row %s: %+v", id, after)
	}
}

// When an alert began is the history's, by its cluster, kind and object
// (PT-26).
func TestTheHistorySaysWhenAnAlertBegan(t *testing.T) {
	began := time.Date(2026, 12, 30, 6, 33, 0, 0, time.UTC)
	repo := beganRepo{list: []alerthistory.Alert{
		{Cluster: "dev", Kind: "pod", Namespace: "web", Name: "api-0", Began: began.Add(-time.Hour)},
		{Cluster: "dev", Kind: "pod", Namespace: "shop", Name: "api-0", Began: began},
	}}
	of := alertBeganOf(repo, time.Now)
	if at, ok := of(t.Context(), jobs.Alert{Cluster: "dev", Kind: "pod", Namespace: "shop", Name: "api-0"}); !ok || !at.Equal(began) {
		t.Errorf("%v %v", at, ok)
	}
	if _, ok := of(t.Context(), jobs.Alert{Cluster: "dev", Kind: "node", Name: "api-0"}); ok {
		t.Error("another object's")
	}
	repo.err = errors.New("no database")
	if _, ok := alertBeganOf(repo, time.Now)(t.Context(), jobs.Alert{Cluster: "dev", Kind: "pod", Namespace: "shop", Name: "api-0"}); ok {
		t.Error("known with no history to read")
	}
}

type beganRepo struct {
	alerthistory.Repo
	list []alerthistory.Alert
	err  error
}

func (r beganRepo) Active(context.Context, []string, time.Time) ([]alerthistory.Alert, error) {
	return r.list, r.err
}

// HM-19: the recorder passes over a cluster whose connection was lost: the
// console still has the rows it last read, which say nothing of now. The
// alerts are not marked seen, nor the cluster watched, until it is back.
func TestALostClusterIsNotWatched(t *testing.T) {
	cfg := dbtest.Config(t)
	c := newSimCluster(t)
	con := c.start(t, consoleOptions{database: &cfg, alertEvery: 100 * time.Millisecond})
	if con.url == "" {
		t.Fatalf("the console did not start:\n%s", con.logs.String())
	}
	down := func(on string) {
		t.Helper()
		resp, err := http.Post(c.url+"/sim/down?on="+on, "application/json", strings.NewReader("{}"))
		if err != nil || resp.StatusCode/100 != 2 {
			t.Fatalf("down %s: %v %v", on, err, resp)
		}
		resp.Body.Close()
	}
	d := dbtest.OpenConfig(t, cfg)
	seen := func() (watched, alert time.Time) {
		t.Helper()
		if err := d.Pool().QueryRow(context.Background(), `SELECT coalesce((SELECT max(seen_at) FROM cluster_watches WHERE cluster_id = 'local'), 'epoch'),
			coalesce((SELECT max(seen_at) FROM alert_history WHERE cluster_id = 'local' AND ended_at IS NULL), 'epoch')`).Scan(&watched, &alert); err != nil {
			t.Fatal(err)
		}
		return watched, alert
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(60 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	state := func() string {
		sum, _ := con.w.manager.Summary("local")
		return sum.State
	}
	until("the cluster is never watched", func() bool { w, a := seen(); return w.Unix() > 0 && a.Unix() > 0 })
	down("true")
	t.Cleanup(func() { http.Post(c.url+"/sim/down?on=false", "application/json", strings.NewReader("{}")) })
	until("the loss is never noticed", func() bool { return state() != kube.StateConnected })
	time.Sleep(300 * time.Millisecond) // a look that had begun
	w1, a1 := seen()
	time.Sleep(time.Second) // ten looks
	if w2, a2 := seen(); !w2.Equal(w1) || !a2.Equal(a1) {
		t.Errorf("a lost cluster was watched on: %s to %s, its alerts %s to %s", w1, w2, a1, a2)
	}
	down("false")
	until("it is not watched again", func() bool { w, _ := seen(); return w.After(w1) })
}
