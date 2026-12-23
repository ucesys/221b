package sim

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// releaseOf decodes a Helm release Secret of the simulated cluster.
func releaseOf(t *testing.T, s *Sim, ns, name string) (*corev1.Secret, *kube.HelmRelease) {
	t.Helper()
	s.mu.Lock()
	sec, _ := s.objects["secrets"][ns+"/"+name].(*corev1.Secret)
	s.mu.Unlock()
	if sec == nil {
		t.Fatalf("no Secret %s/%s", ns, name)
	}
	if sec.Type != kube.HelmSecretType {
		t.Fatalf("%s is of type %s", name, sec.Type)
	}
	r, err := kube.DecodeHelmRelease(sec.Data["release"])
	if err != nil {
		t.Fatal(err)
	}
	return sec, r
}

// TestAScenariosHelmReleases: leak-day's release lines become the Helm
// release Secrets of the simulated cluster, as Helm keeps them, whether
// the scenario runs at the start or is started later (MX-16).
func TestAScenariosHelmReleases(t *testing.T) {
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
	check := func(t *testing.T, s *Sim, zero time.Time) {
		t.Helper()
		sec, r := releaseOf(t, s, "analytics", "sh.helm.release.v1.engine.v41")
		at := zero.Add(-(8*time.Hour + 50*time.Minute))
		if r.Name != "engine" || r.Revision != 41 || r.Status != "deployed" || r.Chart != "engine" || r.Version != "4.1.0" || r.Deployed == nil || !r.Deployed.Equal(at) {
			t.Fatalf("revision 41: %+v", r)
		}
		if sec.Labels["owner"] != "helm" || sec.Labels["name"] != "engine" || sec.Labels["version"] != "41" || sec.Labels["status"] != "deployed" || !sec.CreationTimestamp.Time.Equal(at) {
			t.Fatalf("revision 41's labels %v, made %v", sec.Labels, sec.CreationTimestamp)
		}
		if len(r.Resources) != 1 || r.Resources[0] != (kube.ReleaseResource{Kind: "StatefulSet", Name: "engine-executor", Namespace: "analytics"}) {
			t.Fatalf("revision 41 makes %+v", r.Resources)
		}
		if _, ok := sec.Labels["modifiedAt"]; ok {
			t.Fatal("the deployed revision was modified")
		}
		oldSec, old := releaseOf(t, s, "analytics", "sh.helm.release.v1.engine.v40")
		if old.Status != "superseded" || old.Revision != 40 || !old.Deployed.Equal(zero.Add(-6*24*time.Hour)) {
			t.Fatalf("revision 40: %+v", old)
		}
		// Helm's labels: made when deployed, modified when superseded.
		if oldSec.Labels["createdAt"] != strconv.FormatInt(old.Deployed.Unix(), 10) || oldSec.Labels["modifiedAt"] != strconv.FormatInt(at.Unix(), 10) {
			t.Fatalf("revision 40's labels %v", oldSec.Labels)
		}
	}
	t.Run("running at the start", func(t *testing.T) {
		p, err := promsim.New(promsim.Options{Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Start("leak-day", now); err != nil {
			t.Fatal(err)
		}
		s, _ := newServer(t, Options{Nodes: 4, Pods: 20, Prometheus: p, Now: func() time.Time { return now }})
		check(t, s, now)
	})
	t.Run("started later", func(t *testing.T) {
		s, p, base := newPromSim(t, Options{Nodes: 4, Pods: 20})
		s.mu.Lock()
		n := len(s.objects["secrets"])
		s.mu.Unlock()
		if code, body := fetch(t, "POST", base+"/sim/prometheus/scenarios/leak-day?at=-1h", nil); code != http.StatusNoContent {
			t.Fatalf("start: %d %s", code, body)
		}
		check(t, s, p.Now().Add(-time.Hour))
		// Started again, it replaces them.
		if code, _ := fetch(t, "POST", base+"/sim/prometheus/scenarios/leak-day", nil); code != http.StatusNoContent {
			t.Fatal("start again")
		}
		check(t, s, p.Now())
		s.mu.Lock()
		defer s.mu.Unlock()
		if got := len(s.objects["secrets"]) - n; got != 2 {
			t.Fatalf("%d Secrets added", got)
		}
	})
}
