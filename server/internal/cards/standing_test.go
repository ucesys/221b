package cards

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/kv"
)

func restartClass() Standing {
	return Standing{Name: "Restart crash-looping pods in development", On: true, Agent: "troubleshooter", Clusters: []string{"dev-1"}, Actions: []string{"kubectl rollout restart", "kubectl delete pod"}, Condition: ConditionAlert, PerHour: 3}
}

// A standing approval approves the narrow class it names, outside
// production, at most so many an hour; the rest wait for a person, and
// the audit log says which were approved by it.
func TestAStandingApprovalApprovesItsClassWithinItsRate(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.fire("pod:shop/web-7f9", true)
	root := Person{Key: "root", Name: "Root"}
	if _, err := w.st.SaveStanding(ctx, Standing{Name: "prod", On: true, Clusters: []string{"prod-1"}, Actions: []string{"kubectl rollout restart"}, PerHour: 3}, root, RunAs{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("on production: %v", err)
	}
	if _, err := w.st.SaveStanding(ctx, Standing{Name: "all", On: true, Clusters: []string{"dev-1"}, Actions: []string{"kubectl"}, PerHour: 3}, root, RunAs{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("the whole of kubectl: %v", err)
	}
	st, err := w.st.SaveStanding(ctx, restartClass(), root, RunAs{User: "221b-local:root", Groups: []string{"221b:superadmins"}})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 0; i < 4; i++ {
		id, err := w.st.Propose(ctx, restart("dev-1", ""))
		if err != nil {
			t.Fatal(err)
		}
		w.st.Wait()
		ids = append(ids, id)
	}
	for i, id := range ids[:3] {
		c := waitState(t, w.st, id, Applied)
		if c.Standing != st.ID || c.Approvals[0].Standing != st.ID || !strings.Contains(c.Approvals[0].By.Name, "standing approval") {
			t.Fatalf("card %d: %+v", i, c)
		}
	}
	fourth := waitState(t, w.st, ids[3], Queued)
	if !strings.Contains(fourth.History[len(fourth.History)-1].What, "approved 3 this hour already") {
		t.Fatalf("the fourth: %+v", fourth.History)
	}
	// An hour on, there is room again.
	w.clock.add(time.Hour)
	id, _ := w.st.Propose(ctx, restart("dev-1", ""))
	waitState(t, w.st, id, Applied)
	if log := w.audit.String(); strings.Count(log, "by a standing approval") != 4 || !strings.Contains(log, `"cards.standing"`) {
		t.Fatalf("audit: %s", log)
	}
	// What it does not cover waits: another command, another namespace,
	// production, a person's own chat.
	other := restart("dev-1", "")
	other.Actions[0].Args["command"] = "kubectl scale deployment web --replicas=0 -n shop"
	w.clock.add(time.Hour)
	if id, _ := w.st.Propose(ctx, other); waitState(t, w.st, id, Queued).Standing != "" {
		t.Fatal("covered another command")
	}
	prod := restart("prod-1", "")
	if id, _ := w.st.Propose(ctx, prod); waitState(t, w.st, id, Queued).Standing != "" {
		t.Fatal("covered production")
	}
	// A cluster made production since is never covered.
	w.mu.Lock()
	w.prod["dev-1"] = true
	w.mu.Unlock()
	if id, _ := w.st.Propose(ctx, restart("dev-1", "")); waitState(t, w.st, id, Queued).Standing != "" {
		t.Fatal("covered a cluster now production")
	}
}

// What a class covers, word by word.
func TestWhatAStandingApprovalCovers(t *testing.T) {
	st := restartClass()
	st.Namespaces = []string{"shop"}
	for line, want := range map[string]bool{
		"kubectl rollout restart deployment web -n shop":            true,
		"kubectl -n shop rollout restart deployment web":            true,
		"kubectl delete pod web-7f9 --namespace=shop":               true,
		"kubectl rollout restart deployment web -n payments":        false,
		"kubectl rollout undo deployment web -n shop":               false,
		"kubectl delete deployment web -n shop":                     false,
		"helm rollback shop 3 -n shop":                              false,
		"kubectl rollout restart deployment web":                    false,
		"kubectl rollout restart deployment web -n shop -l app=web": true,
		// As Watson reads the line (cards#1): the last -n counts, a
		// value flag's value is no word of the class, and a line Watson
		// refuses is covered by nothing.
		"kubectl rollout restart deployment/web -n shop -n payments": false,
		"kubectl -n payments rollout restart deployment web -n shop": true,
		`kubectl delete -n shop -n\ pod namespace payments`:          false,
		"kubectl delete -l pod namespace payments -n shop":           false,
		"kubectl delete -lpod namespace payments -n shop":            false,
		"kubectl rollout restart deployment web -n shop --force":     false,
		"kubectl delete pod web-7f9 -nshop":                          true,
	} {
		a := Action{Kind: KindKubectl, Args: map[string]any{"command": line}}
		if strings.HasPrefix(line, "helm") {
			a.Kind = KindHelm
		}
		if got := st.covers(a); got != want {
			t.Errorf("%s: %v", line, got)
		}
	}
	// Limited to namespaces, it covers nothing outside every namespace:
	// a namespace, a node (cards#1).
	wide := Standing{On: true, Clusters: []string{"dev-1"}, Actions: []string{"kubectl delete", "kubectl drain", "kubectl label"}, Namespaces: []string{"shop"}, PerHour: 1}
	for line, want := range map[string]bool{
		"kubectl delete pod web-7f9 -n shop":                                 true,
		"kubectl delete namespace payments -n shop":                          false,
		"kubectl delete ns shop -n shop":                                     false,
		"kubectl drain node-3 --ignore-daemonsets -n shop":                   false,
		"kubectl label nodes node-3 pool=gpu -n shop":                        false,
		"kubectl label node/node-3 pool=gpu -n shop":                         false,
		"kubectl label deployment web tier=front -n shop":                    true,
		"kubectl label clusterroles.rbac.authorization.k8s.io x a=b -n shop": false,
	} {
		if got := wide.covers(Action{Kind: KindKubectl, Args: map[string]any{"command": line}}); got != want {
			t.Errorf("%s: %v", line, got)
		}
	}
	// Every target is checked, and only kinds known to be in a namespace
	// are covered, however kubectl lets them be spelled (check-3).
	wide.Actions = append(wide.Actions, "kubectl annotate", "kubectl taint", "kubectl cordon", "kubectl patch")
	for line, want := range map[string]bool{
		"kubectl label pod/a pod/b x=1 -n shop":                      true,
		"kubectl label pod/a namespace/b x=1 -n shop":                false,
		"kubectl annotate pod/a node/b x=1 -n shop":                  false,
		"kubectl annotate pod/a widget/b x=1 -n shop":                false,
		"kubectl label pods,services a x=1 -n shop":                  true,
		"kubectl label pods,nodes a x=1 -n shop":                     false,
		"kubectl label pods,nodes -l app=a x=1 -n shop":              false,
		"kubectl annotate po,ns shop x=1 -n shop":                    false,
		"kubectl annotate pods,widgets a x=1 -n shop":                false,
		"kubectl label pods, a x=1 -n shop":                          false,
		"kubectl label pod/a b x=1 -n shop":                          false,
		"kubectl label pod namespace/b x=1 -n shop":                  false,
		"kubectl label pods,nodes/a x=1 -n shop":                     false,
		"kubectl label x=1 pod/a namespace/b -n shop":                false,
		"kubectl delete pod/a namespace/b -n shop":                   false,
		"kubectl label all -l app=a x=1 -n shop":                     false,
		"kubectl label cm web x=1 -n shop":                           true,
		"kubectl label HPA web x=1 -n shop":                          true,
		"kubectl label deployments.apps web x=1 -n shop":             true,
		"kubectl label deploy.apps/web x=1 -n shop":                  true,
		"kubectl label Deployment.v1.apps web x=1 -n shop":           true,
		"kubectl label ingresses.v1.networking.k8s.io/w x=1 -n shop": true,
		"kubectl label hpa.v2.autoscaling web x=1 -n shop":           true,
		"kubectl label pods.v1. a x=1 -n shop":                       true,
		"kubectl label secrets. a x=1 -n shop":                       true,
		"kubectl annotate events.events.k8s.io a x=1 -n shop":        true,
		// A custom kind is not known to be in a namespace, whatever its
		// name, nor is one that only another group or version has.
		"kubectl label widgets.example.com a x=1 -n shop":                                                        false,
		"kubectl label pods.example.com a x=1 -n shop":                                                           false,
		"kubectl label deployments.apps.example.com/web x=1 -n shop":                                             false,
		"kubectl label deployments.v1.apps.example.com/web x=1 -n shop":                                          false,
		"kubectl label pods.v1alpha1. a x=1 -n shop":                                                             false,
		"kubectl label deployments.v1. web x=1 -n shop":                                                          false,
		"kubectl label deployments.v1 web x=1 -n shop":                                                           false,
		"kubectl label pods.apps a x=1 -n shop":                                                                  false,
		"kubectl label deployments.app web x=1 -n shop":                                                          false,
		"kubectl delete pods.v1alpha1. a -n shop":                                                                false,
		"kubectl label csr a x=1 -n shop":                                                                        false,
		"kubectl label validatingadmissionpolicies a x=1 -n shop":                                                false,
		"kubectl label flowschemas.flowcontrol.apiserver.k8s.io a x=1 -n shop":                                   false,
		"kubectl taint nodes node-3 a=b:NoSchedule -n shop":                                                      false,
		"kubectl cordon pod -n shop":                                                                             false,
		"kubectl label prioritylevelconfigurations,configmaps a x=1 -n shop":                                     false,
		`kubectl label 'pod/a' "namespace"/b x=1 -n shop`:                                                        false,
		`kubectl patch pvc data -n shop --type merge -p '{"spec":{"resources":{"requests":{"storage":"2Gi"}}}}'`: true,
	} {
		if got := wide.covers(Action{Kind: KindKubectl, Args: map[string]any{"command": line}}); got != want {
			t.Errorf("%s: %v", line, got)
		}
	}
	// With no namespaces set, it covers any kind of its class.
	wide.Namespaces = nil
	if !wide.covers(Action{Kind: KindKubectl, Args: map[string]any{"command": "kubectl label pod/a widget/b node/c x=1 -n shop"}}) {
		t.Error("without namespaces, a custom kind is not covered")
	}
	if ok, _ := st.Matches(Card{Proposal: Proposal{Agent: "auditor", Cluster: "dev-1", Condition: Condition{Kind: ConditionAlert}}}, ClusterInfo{}); ok {
		t.Error("covered another agent")
	}
}

// microseconds keeps the standing approvals' times as the database does,
// to the microsecond (approval_policies.applied_times).
type microseconds struct{ kv.Backend }

func (m microseconds) SaveKey(ctx context.Context, key string, b []byte, version string) (string, error) {
	if key == StandingKey {
		var rec standingRecord
		if err := json.Unmarshal(b, &rec); err == nil {
			for i := range rec.Standing {
				for j, t := range rec.Standing[i].Applied {
					rec.Standing[i].Applied[j] = t.Truncate(time.Microsecond)
				}
			}
			b, _ = json.Marshal(rec)
		}
	}
	return m.Backend.SaveKey(ctx, key, b, version)
}

// A standing approval that took its slot and then did not approve gives
// the slot back, also where its times are kept to the microsecond
// (cards#5).
func TestAStandingApprovalThatFailsGivesItsSlotBack(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	if os.Getenv("TEST_STORE") != "database" {
		w.backend = microseconds{w.backend}
		w.st = w.open()
	}
	w.clock.add(123456789 * time.Nanosecond)
	w.fire("pod:shop/web-7f9", true)
	class := restartClass()
	class.PerHour = 1
	if _, err := w.st.SaveStanding(ctx, class, Person{Key: "root", Name: "Root"}, RunAs{User: "root"}); err != nil {
		t.Fatal(err)
	}
	// What the first acts on could not be read: its re-check fails.
	w.exec.mu.Lock()
	w.exec.unread = errors.New("forbidden")
	w.exec.mu.Unlock()
	first, err := w.st.Propose(ctx, restart("dev-1", ""))
	if err != nil {
		t.Fatal(err)
	}
	w.st.Wait()
	waitState(t, w.st, first, Queued)
	w.exec.mu.Lock()
	w.exec.unread = nil
	w.exec.mu.Unlock()
	w.clock.add(time.Minute + 987654321*time.Nanosecond)
	second, err := w.st.Propose(ctx, restart("dev-1", ""))
	if err != nil {
		t.Fatal(err)
	}
	w.st.Wait()
	c := waitState(t, w.st, second, Applied)
	if c.Standing == "" {
		t.Fatalf("not by the standing approval: %+v", c)
	}
	list, _ := w.st.Standings(ctx)
	if len(list) != 1 || len(list[0].Applied) != 1 {
		t.Fatalf("its slots: %+v", list)
	}
}

// Slow notification channels do not use up a standing approval's time:
// each has its own (cards-cut-7). The channel answers in no less than 2
// seconds, so it takes all of its second; the standing approval then needs
// its own, to read and write its slot in the database: 100 ms was not
// always enough in CI, where the tests' databases being made force a
// checkpoint every few hundred milliseconds (December 22, 2026). With one
// time for both, this fails.
func TestSlowChannelsLeaveTheStandingApprovalItsTime(t *testing.T) {
	defer func(d time.Duration) { announceWithin = d }(announceWithin)
	announceWithin = time.Second
	ctx := context.Background()
	w := newWorld(t)
	w.fire("pod:shop/web-7f9", true)
	// The condition is checked as a cluster read is: not past its context.
	w.st.SetCondition(func(ctx context.Context, _ string, c Condition) (bool, string, error) {
		if err := ctx.Err(); err != nil {
			return false, "", err
		}
		return true, "", nil
	})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer slow.Close()
	w.st.opts.Secrets = &backup.MemorySecret{}
	in := NotifyInput{Channels: []ChannelInput{{Channel: Channel{Kind: ChannelWebhook, Name: "slow", On: true}, URL: slow.URL}}}
	if _, err := w.st.SaveNotifications(ctx, in, Person{Key: "root", Name: "Root"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.SaveStanding(ctx, restartClass(), Person{Key: "root", Name: "Root"}, RunAs{User: "root"}); err != nil {
		t.Fatal(err)
	}
	id, err := w.st.Propose(ctx, restart("dev-1", ""))
	if err != nil {
		t.Fatal(err)
	}
	w.st.Wait()
	if c := waitState(t, w.st, id, Applied); c.Standing == "" {
		t.Fatalf("not by the standing approval: %+v", c)
	}
}

// flipsOff runs off once, right after the standing approvals are next
// read: someone turns one off just as a card arrives.
type flipsOff struct {
	kv.Backend
	armed atomic.Bool
	off   func()
}

func (f *flipsOff) LoadKey(ctx context.Context, key string) ([]byte, string, error) {
	b, v, err := f.Backend.LoadKey(ctx, key)
	if key == StandingKey && err == nil && f.armed.CompareAndSwap(true, false) {
		f.off()
	}
	return b, v, err
}

// A standing approval turned off just as a card arrives does not approve
// it: whether it covers the card is decided again as its slot is taken
// (cards-cut-9).
func TestAStandingApprovalTurnedOffDoesNotApprove(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.fire("pod:shop/web-7f9", true)
	flip := &flipsOff{}
	if k, ok := w.backend.(*kv.Keyed); ok {
		flip.Backend = k.Keys[StandingKey]
		k.Keys[StandingKey] = flip
	} else {
		flip.Backend = w.backend
		w.backend = flip
	}
	w.st = w.open()
	root := Person{Key: "root", Name: "Root"}
	st, err := w.st.SaveStanding(ctx, restartClass(), root, RunAs{User: "root"})
	if err != nil {
		t.Fatal(err)
	}
	flip.off = func() {
		st.On = false
		if _, err := w.st.SaveStanding(ctx, st, root, RunAs{User: "root"}); err != nil {
			t.Error(err)
		}
	}
	flip.armed.Store(true)
	id, err := w.st.Propose(ctx, restart("dev-1", ""))
	if err != nil {
		t.Fatal(err)
	}
	w.st.Wait()
	if c := waitState(t, w.st, id, Queued); c.Standing != "" || len(c.Approvals) != 0 {
		t.Fatalf("approved by an approval turned off: %+v", c.Approvals)
	}
	if list, _ := w.st.Standings(ctx); len(list) != 1 || list[0].On || len(list[0].Applied) != 0 {
		t.Fatalf("the approval: %+v", list)
	}
}

// A restored standing approval comes back switched off, running as
// nobody: a backup file can be edited, and what it says a SuperAdmin set
// is not taken on its word. A SuperAdmin turns it on again, and it then
// runs as them (cards-cut-10).
func TestARestoredStandingApprovalComesBackOff(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	if _, err := w.st.SaveStanding(ctx, restartClass(), Person{Key: "root", Name: "Root"}, RunAs{User: "221b-local:root", Groups: []string{"221b:superadmins"}}); err != nil {
		t.Fatal(err)
	}
	b, err := w.st.Export(ctx, (&backup.Env{}).Seal)
	if err != nil {
		t.Fatal(err)
	}
	b.Standing[0].RunAs = RunAs{User: "admin", Groups: []string{"system:masters"}}
	b.Standing[0].Clusters = append(b.Standing[0].Clusters, "prod-1")
	fresh := newWorld(t)
	_, notes, err := fresh.st.Import(ctx, b, (&backup.Env{}).Open)
	if err != nil {
		t.Fatal(err)
	}
	list, _ := fresh.st.Standings(ctx)
	if len(list) != 1 || list[0].On || list[0].RunAs.User != "" || len(list[0].RunAs.Groups) != 0 {
		t.Fatalf("restored as %+v", list)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "switched off") || !strings.Contains(notes[0], list[0].Name) {
		t.Fatalf("notes: %v", notes)
	}
	// Turned on again, it is checked as any is: not on production.
	again := list[0]
	again.On = true
	if _, err := fresh.st.SaveStanding(ctx, again, Person{Key: "sam", Name: "Sam"}, RunAs{User: "sam"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("turned on with a production cluster: %v", err)
	}
}
