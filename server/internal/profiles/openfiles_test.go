package profiles

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- A workload's sockets and open files (MX-80; the owner, December 21,
// 2026) ---

// The two checks are the workloads' last, read from cAdvisor's series:
// sockets with no limit, open files with their limit, process_open_fds
// and process_max_fds where cAdvisor's are missing. Both selectors of
// open files are narrowed to the object and read over a step.
func TestSocketsAndOpenFilesAreInTheCatalogueMX80(t *testing.T) {
	sockets, ok := ItemOf("workload.sockets")
	if !ok || sockets.Metric != "container_sockets" || sockets.Unit != "count" || sockets.LimitQuery != "" || sockets.ObjectKind != ObjectWorkload {
		t.Fatalf("workload.sockets: %+v", sockets)
	}
	files, ok := ItemOf("workload.open-files")
	if !ok || files.Metric != "container_file_descriptors" || files.Unit != "count" || !files.Runs(stats.FindingTrendToLimit) {
		t.Fatalf("workload.open-files: %+v", files)
	}
	for _, name := range []string{"container_file_descriptors", "process_open_fds"} {
		if !strings.Contains(files.Query, name) {
			t.Errorf("open files do not read %s: %s", name, files.Query)
		}
	}
	for _, name := range []string{`container_ulimits_soft{namespace=$namespace,ulimit="max_open_files"`, "process_max_fds"} {
		if !strings.Contains(files.LimitQuery, name) {
			t.Errorf("their limit does not read %s: %s", name, files.LimitQuery)
		}
	}
	list := Catalogue()
	if n := len(list); list[n-2].Key != "workload.sockets" || list[n-1].Key != "workload.open-files" {
		t.Errorf("not the workloads' last: %s, %s", list[n-2].Key, list[n-1].Key)
	}
	obj := firetest.Object{Cluster: "c1", Kind: "Deployment", Namespace: "orders", Name: "api"}
	q := ObjectQuery(files, obj, "")
	if n := strings.Count(q, `pod=~"api-`); n != 2 {
		t.Errorf("%d of its two selectors narrowed to the object: %s", n, q)
	}
	over, err := Over(Fill(files.Query, "orders"), "min_over_time", 30*time.Minute)
	if err != nil || strings.Count(over, "min_over_time(") != 2 {
		t.Errorf("read over a step: %s %v", over, err)
	}
}

// On the simulated Prometheus: a pod with both cAdvisor's open files and
// its application's is read from cAdvisor's, one whose cAdvisor's read 0
// and one with only its application's from process_open_fds, each with
// its limit; a workload with neither has no profile of them, and the pass
// says nothing of it. Every pod's sockets are profiled, with no limit.
func TestSocketsAndOpenFilesAreProfiledMX80(t *testing.T) {
	c := &clock{t: t0.Add(time.Hour)}
	p, err := promsim.New(promsim.Options{Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	pod := func(name, workload string) string {
		return `  kube_pod_info{namespace="orders", pod="` + name + `", node="w-01", created_by_kind="StatefulSet", created_by_name="` + workload + `", job="kube-state-metrics"} 1x360
  container_sockets{namespace="orders", pod="` + name + `", container="app", job="kubelet"} 40+0x360
`
	}
	script := "history 2h\nload 30s\n" + pod("both-0", "both") + pod("zero-0", "zero") + pod("app-0", "app") + pod("none-0", "none") +
		`  container_file_descriptors{namespace="orders", pod="both-0", container="app", job="kubelet"} 300+0x360
  container_ulimits_soft{namespace="orders", pod="both-0", container="app", ulimit="max_open_files", job="kubelet"} 1048576+0x360
  container_ulimits_soft{namespace="orders", pod="both-0", container="sidecar", ulimit="max_open_files", job="kubelet"} 1024+0x360
  process_open_fds{namespace="orders", pod="both-0", job="app"} 999+0x360
  container_file_descriptors{namespace="orders", pod="zero-0", container="app", job="kubelet"} 0+0x360
  process_open_fds{namespace="orders", pod="zero-0", job="app"} 50+0x360
  process_max_fds{namespace="orders", pod="zero-0", job="app"} 4096+0x360
  process_open_fds{namespace="orders", pod="app-0", job="app"} 120+0x360
  process_max_fds{namespace="orders", pod="app-0", job="app"} 1024+0x360
`
	if err := p.Load("files", script, t0); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	sc, _ := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{})
	q := firetest.Bind(metrics.NewClient(tr, metrics.Limits{}, nil, nil, c.now), sc)
	s := NewMemory()
	got, err := passer(s, c, q, &classified{}, PassOptions{Catalogue: itemsOf("workload.sockets", "workload.open-files")}).Run(context.Background(), "c1")
	if err != nil || got.State != PassDone || got.Profiled != 7 || got.Error != "" {
		t.Fatalf("the pass: %+v %v", got, err)
	}
	of := func(name string) firetest.Object {
		return firetest.Object{Cluster: "c1", Kind: "StatefulSet", Namespace: "orders", Name: name}
	}
	for _, c := range []struct {
		workload    string
		files       float64
		limit       float64
		hasFiles    bool
		description string
	}{
		{"both", 300, 1048576, true, "cAdvisor's, with the highest of its containers' limits"},
		{"zero", 50, 4096, true, "its application's, as cAdvisor's read 0"},
		{"app", 120, 1024, true, "its application's alone"},
		{"none", 0, 0, false, "neither"},
	} {
		so, ok, _ := s.Profile(context.Background(), "c1", "workload.sockets", "container_sockets", of(c.workload))
		if !ok || so.Median != 40 || so.Limit != nil {
			t.Errorf("%s's sockets: %v %+v", c.workload, ok, so)
		}
		fi, ok, _ := s.Profile(context.Background(), "c1", "workload.open-files", "container_file_descriptors", of(c.workload))
		if ok != c.hasFiles {
			t.Errorf("%s (%s): a profile of open files %v", c.workload, c.description, ok)
			continue
		}
		if ok && (fi.Median != c.files || fi.Limit == nil || fi.Limit.Value != c.limit) {
			t.Errorf("%s (%s): %v open files, limit %+v", c.workload, c.description, fi.Median, fi.Limit)
		}
	}
}
