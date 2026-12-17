package profiles

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/stats"
)

// A workload is constant by its own samples (MX-50, the owner, December 17,
// 2026): one whose restarts stay at 0 is constant beside one whose restarts
// do not, and one of whose pods restart while their median stays at 0 is
// not. Before, the samples were weighed over the whole part and, when they
// were not one, nothing changed: both were constant.
func TestAWorkloadIsConstantByItsOwnSamples(t *testing.T) {
	c := &clock{t: t0}
	pods := slices.Concat(made("shop", "StatefulSet", "db", 3, 1, t0), made("shop", "StatefulSet", "flat", 3, 1, t0))
	gens := madeSeries(pods, t0, Step)
	varies := false
	for i, g := range gens {
		if g.Labels["__name__"] != "kube_pod_container_status_restarts_total" {
			continue
		}
		if strings.HasPrefix(g.Labels["pod"], "flat-") {
			gens[i].Value = func(t time.Time) (float64, bool) { return 0, true }
			continue
		}
		v, _ := g.Value(t0.Add(-time.Hour))
		w, _ := g.Value(t0.Add(-3 * 24 * time.Hour))
		varies = varies || v != w
	}
	if !varies {
		t.Fatal("no restarts of db vary: the test would show nothing")
	}
	for name, small := range map[string]bool{"one answer": true, "in pieces": false} {
		capped, whole := madeStore(gens)
		q := capped
		if !small {
			q = whole
		}
		_, list := passOver(t, c, q, PassOptions{Catalogue: itemsOf("workload.restarts")}, nil)
		kinds := map[string]string{}
		for _, p := range list {
			kinds[p.Object.Name] = p.Kind
		}
		if kinds["flat"] != stats.ProfileConstant || kinds["db"] == stats.ProfileConstant {
			t.Errorf("%s: kinds %v, want flat constant and db not", name, kinds)
		}
		for _, p := range list {
			if p.Object.Name == "flat" && (p.Constant == nil || *p.Constant != 0) {
				t.Errorf("%s: flat's constant %v", name, p.Constant)
			}
		}
	}
}
