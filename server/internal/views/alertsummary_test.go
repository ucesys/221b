package views_test

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/views"
)

// What an alert says in one line, which the alert jobs start on and the
// history keeps (MX-35), and the object's UID, which tells the history
// one object from another of its name.
func TestAnAlertSaysWhatItIsInOneLine(t *testing.T) {
	src := source()
	pull := pod("shop", "web-abc-4", "worker-1")
	pull.Status.Conditions[0].Status = corev1.ConditionFalse
	pull.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "main", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: `Back-off pulling image "registry.example/nope:1"`}}}}
	src.Put(pull)
	src.Put(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-2", UID: "uid-worker-2"},
		Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{
			{Type: corev1.NodeReady, Status: corev1.ConditionTrue, LastTransitionTime: ts(48 * time.Hour)},
			{Type: corev1.NodeDiskPressure, Status: corev1.ConditionTrue, Reason: "KubeletHasDiskPressure", Message: "kubelet has disk pressure", LastTransitionTime: ts(20 * time.Minute)},
		}},
	})
	src.Put(&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "lost", Namespace: "shop", UID: "uid-pvc-lost"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost}})
	src.Put(warning("uid-pvc-lost", "PersistentVolumeClaim", "shop", "lost", "ClaimLost", "the volume "+strings.Repeat("é", 400)+" is gone", 1, time.Minute, time.Minute))
	got := alerts(t, src)
	cases := []struct{ key, uid, reason, message string }{
		{"pod:shop/web-abc-4", "uid-web-abc-4", "ImagePullBackOff", `Back-off pulling image "registry.example/nope:1"`},
		{"pod:shop/web-abc-2", "uid-web-abc-2", "CrashLoopBackOff", "back-off 5m0s restarting failed container"},
		{"node:worker-2", "uid-worker-2", "Disk pressure", ""},
		{"pvc:shop/lost", "uid-pvc-lost", "ClaimLost", ""},
	}
	for _, c := range cases {
		a, ok := got[c.key]
		if !ok {
			t.Errorf("%s has no alert", c.key)
			continue
		}
		reason, message := views.AlertSummary(a)
		if a.UID != c.uid || reason != c.reason || (c.message != "" && message != c.message) || message == "" {
			t.Errorf("%s: uid %q, %q: %q", c.key, a.UID, reason, message)
		}
		if len(message) > views.MaxAlertMessage || !utf8.ValidString(message) {
			t.Errorf("%s: a message of %d bytes, valid %v", c.key, len(message), utf8.ValidString(message))
		}
	}
	if _, message := views.AlertSummary(got["pvc:shop/lost"]); len(message) < views.MaxAlertMessage-1 {
		t.Errorf("a long message is cut to %d bytes", len(message))
	}
}

// A claim's alert that stands, or says what it says, by the pods that
// mount the claim is marked so: someone who may not list them would not
// see it (check-21). A lost claim is an alert of its own.
func TestAClaimsAlertSaysWhenItComesFromItsPods(t *testing.T) {
	src := source()
	src.Put(&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "grafana", Namespace: "shop", UID: "uid-pvc-grafana"}, Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "pvc-1234"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}})
	user := pod("shop", "grafana-0", "worker-1")
	user.Spec.Volumes = []corev1.Volume{{Name: "storage", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "grafana"}}}}
	user.Status.Phase = corev1.PodPending
	user.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "main", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}}}
	src.Put(user)
	src.Put(warning("uid-grafana-0", "Pod", "shop", "grafana-0", "FailedAttachVolume", `Multi-Attach error for volume "pvc-1234"`, 1, 14*time.Minute, 14*time.Minute))
	src.Put(&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "lost", Namespace: "shop", UID: "uid-pvc-lost"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost}})
	got := alerts(t, src)
	for key, want := range map[string]bool{"pvc:shop/grafana": true, "pvc:shop/lost": false, "pod:shop/grafana-0": false, "pod:shop/web-abc-2": false} {
		a, ok := got[key]
		if !ok {
			t.Errorf("%s has no alert", key)
			continue
		}
		if views.AlertFromPods(a) != want {
			t.Errorf("%s: from its pods %v, want %v", key, !want, want)
		}
		if key == "pvc:shop/grafana" && (len(a.Users) != 1 || a.Hidden != nil) {
			t.Errorf("asking changed the row: %+v", a)
		}
	}
}

func TestSeveritiesAreRanked(t *testing.T) {
	for sev, want := range map[string]int{views.SevFailed: 2, views.SevError: 2, views.SevPending: 1, views.SevWarning: 1, views.SevRecovered: 0, "": 0} {
		if got := views.AlertRank(sev); got != want {
			t.Errorf("%q ranks %d, want %d", sev, got, want)
		}
	}
}
