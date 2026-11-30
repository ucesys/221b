package views_test

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/views"
)

// owner-49: an event's row has its type as its status, as Kubernetes gives
// it, and its reason apart; only a Warning is amber.
func TestAnEventsRowHasItsTypeAndItsReason(t *testing.T) {
	src := source()
	for name, typ := range map[string]string{"normal": corev1.EventTypeNormal, "later": "Notice", "empty": ""} {
		src.Put(&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "shop"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-abc-1"}, Type: typ, Reason: "Pulled", Message: "the image is there", LastTimestamp: ts(time.Minute)})
	}
	want := map[string]struct{ status, tone, typ, reason string }{
		"web.1":  {"Warning", "warn", "Warning", "SyncLoadBalancerFailed"},
		"normal": {"Normal", "muted", "Normal", "Pulled"},
		"later":  {"Notice", "muted", "Notice", "Pulled"},
		"empty":  {"—", "muted", "", "Pulled"},
	}
	seen := 0
	for _, r := range views.BuildObjectRows(src, "shop", now) {
		if r.Kind != "Event" {
			if r.Event != nil {
				t.Errorf("%s has an event's columns", r.Key)
			}
			continue
		}
		w, ok := want[r.Name]
		if !ok {
			continue
		}
		seen++
		if r.Event == nil {
			t.Fatalf("%s has no type or reason", r.Name)
		}
		if r.Status != w.status || r.Tone != w.tone || r.Event.Type != w.typ || r.Event.Reason != w.reason {
			t.Errorf("%s: status %q tone %q type %q reason %q, want %+v", r.Name, r.Status, r.Tone, r.Event.Type, r.Event.Reason, w)
		}
	}
	if seen != len(want) {
		t.Errorf("%d events listed, want %d", seen, len(want))
	}
}
