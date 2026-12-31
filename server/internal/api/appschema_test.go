package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/apps/appstest"
	"github.com/ucesys/221b/server/internal/apps/repotest"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/watson"
)

// The Apps page's comparison with the source, as an upgrade and as an
// install when there is no release, and the one a saved source gets, read
// no schema from outside the chart, and say its address (check-15).
func TestTheAppsPageReadsNoSchemaFromOutside(t *testing.T) {
	apps.AllowLocalRepos.Store(true)
	t.Cleanup(func() { apps.AllowLocalRepos.Store(false) })
	var read atomic.Int32
	schemas := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		read.Add(1)
		_, _ = w.Write([]byte("true"))
	}))
	t.Cleanup(schemas.Close)
	address := schemas.URL + "/color.json"
	f := repotest.New()
	t.Cleanup(f.Close)
	f.Add("shop", "1.0.0", map[string]string{"values.yaml": "color: blue\n", "values.schema.json": `{"properties":{"color":{"$ref":"` + address + `"}}}`,
		"templates/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-cm\n"})
	repos := apps.NewRepos(apps.RepoOptions{Client: f.Client()})
	store := appstest.Store(t)
	simSrv := httptest.NewServer(sim.New(sim.Options{Nodes: 3, Pods: 12, Seed: 7}))
	t.Cleanup(simSrv.Close)
	srv, c, m, _, local, liveStore := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Apps, o.Repos = store, repos
		o.Watson = watson.New(watson.Options{Audit: o.Audit, Logger: quietLog(), CheckEvery: 50 * time.Millisecond, Apps: store, Repos: repos})
	})
	ctx := context.Background()
	local.restCfg = &rest.Config{Host: simSrv.URL}
	if err := m.SetLocal(ctx, clusters.Spec{Name: "Here", Env: clusters.EnvOther, Mode: clusters.ModeWrite, Server: simSrv.URL, Auth: clusters.AuthInCluster, CA: clusters.CAPEM}, local, liveStore); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repos.Save(ctx, "charts", apps.RepositoryInput{Kind: apps.KindHelm, URL: f.URL + "/charts", Auth: apps.AuthNone}, "ann"); err != nil {
		t.Fatal(err)
	}
	source := apps.Source{Kind: apps.KindHelm, Repository: "charts", Repo: f.URL + "/charts", Chart: "shop", Ref: "1.0.0"}
	for _, name := range []string{"none", "there"} {
		if err := store.Save(ctx, apps.Record{Cluster: clusters.LocalID, Namespace: "web", Name: name, Source: source}, nil); err != nil {
			t.Fatal(err)
		}
	}
	rel := &release.Release{Name: "there", Namespace: "web", Version: 1, Manifest: "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: there-cm\n",
		Chart: &chart.Chart{Metadata: &chart.Metadata{Name: "shop", Version: "1.0.0"}}, Info: &release.Info{Status: rcommon.StatusDeployed}}
	cs := kubernetes.NewForConfigOrDie(&rest.Config{Host: simSrv.URL, ContentConfig: rest.ContentConfig{ContentType: "application/json"}})
	if err := driver.NewSecrets(cs.CoreV1().Secrets("web")).Create("sh.helm.release.v1.there.v1", rel); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"none/diff?from=source&to=source", "there/diff?to=source", "there/diff?from=source&to=1"} {
		resp, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/apps/web/"+path, "")
		if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "needs the schema at "+address) || read.Load() != 0 {
			t.Errorf("%s: %s %s, read %d times", path, resp.Status, body, read.Load())
		}
		read.Store(0)
	}
	resp, body := send(t, c, http.MethodPut, srv.URL+"/api/v1/apps/web/there", `{"source":{"kind":"helm","repository":"charts","chart":"shop","ref":"1.0.0"}}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "the chart could not be rendered") || !strings.Contains(body, address) || read.Load() != 0 {
		t.Errorf("a saved source: %s %s, read %d times", resp.Status, body, read.Load())
	}
}
