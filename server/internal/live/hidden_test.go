package live

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/nodes"
)

// A change of what a person may not see sends their browsers nothing at
// all, in any view: no row, no total, and no version that moved, which
// made the browser open its stream again (check-21).
func TestAChangeOfWhatIsHiddenSendsNothing(t *testing.T) {
	src := fake.New("a")
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "web"}})
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "other"}})
	labelled := func(name string) *corev1.Pod {
		p := pod("web", name, "a")
		p.Labels = map[string]string{"app": "db"}
		p.Spec.Volumes = []corev1.Volume{{Name: "d", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data"}}}}
		return p
	}
	src.Put(labelled("db-0"))
	src.Put(&networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: "np"}, Spec: networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "db"}}}})
	claim := func(class string) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: "data", UID: "uid-data"}, Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &class}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost}}
	}
	src.Put(claim("one"))
	s := New(src, Options{})
	views := []string{ViewPolicies, ViewPoliciesBrief, ViewStorage, ViewAlerts, ViewPods, "ns:web"}
	mark := func() {
		ch := listed()
		ch.Info = false
		for _, v := range views {
			// The cluster marks the brief rows as the whole ones.
			if v != ViewPoliciesBrief {
				ch.Mark(v, kube.AllRows)
			}
		}
		s.Notify(ch)
		s.Refresh(context.Background())
	}
	s.Notify(listed())
	s.Process()
	all, _, _ := s.Subscribe(views, &rightsTo{map[string]bool{"persistentvolumeclaims": true, "networkpolicies": true, "pods": true}})
	defer s.Unsubscribe(all)
	// Two browsers of one person, one opened later, share what is worked
	// out for them.
	f := &rightsTo{map[string]bool{"persistentvolumeclaims": true, "networkpolicies": true}}
	early, start, _ := s.Subscribe(views, f)
	defer s.Unsubscribe(early)
	versions := map[string]uint64{}
	for name, v := range decodeSnapshot(t, start).Views {
		versions[name] = v.Version
	}
	mark()
	take(t, all)
	take(t, early)

	same := func(what string, sub *Sub) {
		t.Helper()
		got := take(t, sub)
		if len(got.rows) != 0 || len(got.meta) != 0 {
			t.Errorf("%s: a hidden change sent %+v", what, got)
		}
		if len(got.refresh) != 1 {
			t.Fatalf("%s: %+v", what, got.refresh)
		}
		for name, v := range got.refresh[0].Versions {
			if v != versions[name] {
				t.Errorf("%s: after a hidden change %s is at %d, and the browser's rows at %d", what, name, v, versions[name])
			}
		}
	}
	// A pod the policy selects and the claim's, in the rows of six views.
	src.Put(labelled("db-1"))
	waiting := pod("other", "waits", "")
	src.Put(waiting)
	mark()
	got := take(t, all)
	seen := map[string]bool{}
	for _, r := range got.rows {
		seen[r.View] = len(r.Upserts) > 0
	}
	for _, v := range views {
		if !seen[v] {
			t.Errorf("with the right to list pods, %s did not change, so this checks nothing: %+v", v, got.rows)
		}
	}
	same("the browser that was open", early)
	late, start, _ := s.Subscribe(views, f)
	defer s.Unsubscribe(late)
	if strings.Contains(string(start), "db-1") || strings.Contains(string(start), "waits") {
		t.Errorf("the snapshot names a hidden pod: %s", start)
	}
	snap := decodeSnapshot(t, start)
	if snap.Unscheduled != 0 {
		t.Errorf("the snapshot counts %d pods of a hidden namespace that wait for a node", snap.Unscheduled)
	}
	for name, v := range snap.Views {
		if v.Version != versions[name] {
			t.Errorf("a new browser's %s is at version %d, so %d hidden changes came since %d", name, v.Version, v.Version-versions[name], versions[name])
		}
	}
	src.Delete("pods", "web", "db-1")
	src.Delete("pods", "other", "waits")
	mark()
	take(t, all)
	same("the browser that was open", early)
	same("the later one", late)

	// What they may see still comes, with the next version of each view.
	src.Put(claim("two"))
	mark()
	for _, sub := range []*Sub{early, late} {
		got := take(t, sub)
		changed := map[string]bool{}
		for _, r := range got.rows {
			changed[r.View] = true
			versions[r.View] = max(versions[r.View], r.Version)
			if want := got.refresh[0].Versions[r.View]; r.Version != want || len(r.Upserts) != 1 || !strings.Contains(string(r.Upserts[0]), "two") {
				t.Errorf("%s: %+v, and the refresh says %d", r.View, r, want)
			}
		}
		if len(changed) != 3 {
			t.Errorf("a change they may see came in %v", changed)
		}
		for name, v := range got.refresh[0].Versions {
			if v != versions[name] {
				t.Errorf("%s is at %d, its rows at %d", name, v, versions[name])
			}
		}
	}
}

// A row that only hidden things make is not there, and neither its coming
// nor its going is told; one that comes into view as what it says changes
// comes and goes whole (check-21).
func TestARowOfHiddenThingsAloneNeitherComesNorGoes(t *testing.T) {
	src := fake.New("a")
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "web"}})
	src.Put(&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: "data", UID: "uid-data"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}})
	user := pod("web", "db-0", "a")
	user.Spec.Volumes = []corev1.Volume{{Name: "d", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data"}}}}
	src.Put(user)
	event := func(name string, about types.UID, message string) *corev1.Event {
		return &corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: name}, Type: "Warning", Reason: "FailedMount", Message: message, InvolvedObject: corev1.ObjectReference{Namespace: "web", UID: about}}
	}
	s := New(src, Options{})
	s.Notify(listed())
	s.Process()
	sub, _, _ := s.Subscribe([]string{ViewAlerts}, &rightsTo{map[string]bool{"persistentvolumeclaims": true}})
	defer s.Unsubscribe(sub)
	whole, _, _ := s.Subscribe([]string{ViewAlerts}, &rightsTo{map[string]bool{"persistentvolumeclaims": true, "pods": true}})
	defer s.Unsubscribe(whole)
	step := func() (cut, all []Rows) {
		ch := kube.Change{}
		ch.Mark(ViewAlerts, "pvc:web/data")
		s.Notify(ch)
		s.Process()
		return take(t, sub).rows, take(t, whole).rows
	}
	src.Put(event("of-pod", user.UID, `volumes=[d]`))
	if cut, all := step(); len(cut) != 0 || len(all) != 1 || len(all[0].Upserts) != 1 {
		t.Fatalf("an alert of the pod's event alone: %+v, and with the right %+v", cut, all)
	}
	src.Delete("events", "web", "of-pod")
	if cut, all := step(); len(cut) != 0 || len(all) != 1 || len(all[0].Removes) != 1 {
		t.Fatalf("its going: %+v, and with the right %+v", cut, all)
	}
	src.Put(event("of-pod", user.UID, `volumes=[d]`))
	step()
	src.Put(event("of-claim", "uid-data", "its own"))
	if cut, all := step(); len(cut) != 1 || len(cut[0].Upserts) != 1 || strings.Contains(string(cut[0].Upserts[0]), "volumes=[d]") || len(all) != 1 {
		t.Fatalf("the claim's own event: %+v, and with the right %+v", cut, all)
	}
	src.Delete("events", "web", "of-claim")
	if cut, all := step(); len(cut) != 1 || len(cut[0].Upserts) != 0 || len(cut[0].Removes) != 1 || cut[0].Removes[0] != "pvc:web/data" || len(all) != 1 || len(all[0].Removes) != 0 {
		t.Fatalf("its going, with the pod's left: %+v, and with the right %+v", cut, all)
	}
}

// Every node's row changes with its usage, so one that names no pod is not
// decoded for a person (check-21).
func TestOnlyANodeThatNamesAPodIsDecoded(t *testing.T) {
	f := &onlyNamespaces{in: map[string]bool{"web": true}}
	// Decoding it would fail, and hide it.
	plain := []byte(`{"name":"n1","problems":[{"entries":[{"object":"disk"}]`)
	if got := Redact(ViewNodes, plain, f); string(got) != string(plain) {
		t.Errorf("decoded: %s", got)
	}
	named, err := json.Marshal(nodes.Row{Name: "n1", Problems: []nodes.Problem{{Title: "Pods", Pods: true, Entries: []nodes.Entry{{Object: "pod web/shop"}, {Object: "pod other/hush"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(Redact(ViewNodes, named, f)); strings.Contains(got, "hush") || !strings.Contains(got, "web/shop") {
		t.Errorf("%s", got)
	}
}
