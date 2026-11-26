package main

import (
	"log/slog"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/ucesys/221b/server/internal/config"
)

// The bundled database's volume is the size its claim has now (cmd-221b#13):
// expanded to 50Gi after the install, the console reads 50Gi at its next
// start, not the 10Gi the chart rendered. A claim that cannot be read, or
// reports no capacity, leaves the chart's size.
func TestTheDatabaseVolumeIsTheClaimsCapacity(t *testing.T) {
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "221b", Name: "data-k8s-console-221b-db-0"},
		Status: corev1.PersistentVolumeClaimStatus{Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("50Gi")}}}
	pending := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "221b", Name: "data-other-db-0"}}
	cs := fake.NewClientset(claim, pending)
	for name, want := range map[string]string{"data-k8s-console-221b-db-0": "50Gi", "data-other-db-0": "10Gi", "data-gone-db-0": "10Gi"} {
		w := &wiring{cfg: config.Config{DatabaseVolume: "10Gi", DatabaseVolumeClaim: name, ReleaseNamespace: "221b"}, log: slog.New(slog.DiscardHandler)}
		w.databaseVolume(t.Context(), cs)
		if w.cfg.DatabaseVolume != want {
			t.Errorf("claim %s: the volume is %s, want %s", name, w.cfg.DatabaseVolume, want)
		}
	}
}
