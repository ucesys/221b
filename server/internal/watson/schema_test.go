package watson

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/apps/appstest"
)

// subchartSchema are a subchart's files, with a values schema.
func subchartSchema(schema string) map[string]string {
	return map[string]string{
		"charts/web/charts/sub/Chart.yaml":         "apiVersion: v2\nname: sub\nversion: 1.0.0\n",
		"charts/web/charts/sub/values.yaml":        "color: red\n",
		"charts/web/charts/sub/values.schema.json": schema,
	}
}

// Every way a chart renders reads no schema from outside it, the chart's
// or a subchart's: a card's impact and fingerprint whoever asks, a dry run,
// an install, an upgrade, with --install too, and the render the Apps
// page compares. Each says the schema's address, and changes nothing
// (check-15).
func TestNoWayAChartRendersReadsASchemaFromOutside(t *testing.T) {
	var read atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		read.Add(1)
		_, _ = w.Write([]byte("true"))
	}))
	t.Cleanup(srv.Close)
	address := srv.URL + "/image.json"
	ctx := context.Background()
	for what, files := range map[string]map[string]string{
		"ref":      {"charts/web/values.schema.json": `{"properties":{"image":{"$ref":"` + address + `"}}}`},
		"schema":   {"charts/web/values.schema.json": `{"$schema":"` + address + `"}`},
		"subchart": subchartSchema(`{"properties":{"color":{"$ref":"` + address + `"}}}`),
	} {
		t.Run(what, func(t *testing.T) {
			svc, cl, _ := pinSetup(t, Options{})
			tg, _ := simTarget(t)
			tg.Cluster, tg.Apps = "local", appstest.Store(t)
			run := func(line string) (string, int) {
				t.Helper()
				c, err := Parse(line)
				if err != nil {
					t.Fatal(err)
				}
				var out bytes.Buffer
				code := runHelm(ctx, c, tg, &out, &out)
				return out.String(), code
			}
			refused := func(how, said string, ok bool) {
				t.Helper()
				if ok || !strings.Contains(said, address) || read.Load() != 0 {
					t.Errorf("%s: went on %v, read %d times: %s", how, ok, read.Load(), said)
				}
				read.Store(0)
			}
			repo := gitChart(t, files)
			from := " --git " + repo + " --path charts/web --ref master -n web"
			install := "helm install hello" + from

			asked, err := svc.InspectAsked(ctx, cl, install)
			if err == nil {
				t.Errorf("asked for: %+v", asked)
			}
			refused("the impact asked for", errText(err), err == nil)
			person := alice().Person
			got, err := svc.Inspect(ctx, cl, install, nil)
			refused("the impact", strings.Join(got.Impact, "\n")+errText(err), false)
			got, err = svc.Inspect(ctx, cl, install, &person)
			refused("the impact as a person", strings.Join(got.Impact, "\n")+errText(err), false)
			if _, err := svc.Fingerprint(ctx, cl, install); read.Load() != 0 {
				t.Errorf("the fingerprint: read %d times: %v", read.Load(), err)
			}
			read.Store(0)
			it := card(t, svc, cl, manager(alice()), install)
			said := strings.Join(it.Plan.Impact, "\n")
			for _, l := range it.Plan.DryRun {
				said += "\n" + l.T
			}
			refused("a card", said, false)

			for _, line := range []string{install + " --dry-run=client", install + " --dry-run=server", install, "helm upgrade hello --install" + from} {
				out, code := run(line)
				refused(line, out, code == 0)
			}
			if out, code := run("helm history hello -n web"); code == 0 {
				t.Errorf("a release was made: %s", out)
			}

			// The same over a release that is there.
			if out, code := run("helm install there --git " + gitChart(t) + " --path charts/web --ref master -n web --set replicas=2"); code != 0 {
				t.Fatal(out)
			}
			read.Store(0)
			for _, line := range []string{"helm upgrade there" + from, "helm upgrade there --set replicas=3" + from, "helm upgrade there --dry-run=client" + from, "helm upgrade there --install" + from} {
				out, code := run(line)
				refused(line, out, code == 0)
			}
			if out, _ := run("helm history there -n web"); strings.Contains(out, "\n2 ") || strings.Contains(out, "\n2\t") {
				t.Errorf("the release changed: %s", out)
			}
			src := apps.Source{Repo: repo, Path: "charts/web", Ref: "master", RefKind: apps.RefBranch}
			co, err := apps.Fetch(ctx, src, apps.GitAuth{})
			if err != nil {
				t.Fatal(err)
			}
			ch, vals, err := apps.Compose(co, src, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = svc.RenderUpgrade(ctx, Cluster{ID: "local", Config: tg.Config}, Who{}, "web", "there", ch, vals)
			refused("the Apps page's render", errText(err), err == nil)
		})
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// The values are still checked against the chart's own schema and its
// subcharts', in every way a chart deploys: also those an upgrade given
// none takes from the release.
func TestTheValuesAreCheckedAgainstTheChartsOwnSchema(t *testing.T) {
	run := appLines(t, appstest.Store(t))
	files := subchartSchema(`{"properties":{"color":{"enum":["red","blue"]}}}`)
	files["charts/web/values.schema.json"] = `{"$schema":"http://json-schema.org/draft-07/schema#","$id":"https://schemas.example/values.json","definitions":{"few":{"type":"integer","maximum":3}},"properties":{"replicas":{"$ref":"#/definitions/few"}}}`
	repo := gitChart(t, files)
	from := " --git " + repo + " --path charts/web --ref master -n web"
	for _, line := range []string{
		"helm install hello --set replicas=4" + from,
		"helm install hello --set sub.color=green" + from,
		"helm install hello --dry-run=client --set replicas=4" + from,
		"helm upgrade hello --install --set sub.color=green" + from,
	} {
		if out, code := run(line); code == 0 || !strings.Contains(out, "values don't meet the specifications of the schema(s)") {
			t.Errorf("%s: %d %s", line, code, out)
		}
	}
	if out, code := run("helm history hello -n web"); code == 0 {
		t.Fatalf("a release was made: %s", out)
	}
	if out, code := run("helm install hello --set replicas=2 --set sub.color=blue" + from); code != 0 {
		t.Fatal(out)
	}
	for _, line := range []string{"helm upgrade hello --set replicas=4" + from, "helm upgrade hello --dry-run=client --set sub.color=green" + from} {
		if out, code := run(line); code == 0 || !strings.Contains(out, "values don't meet the specifications of the schema(s)") {
			t.Errorf("%s: %d %s", line, code, out)
		}
	}
	// Given no values, the upgrade keeps the release's, which the next
	// chart's schema may not allow.
	if out, code := run("helm upgrade hello" + from); code != 0 || !strings.Contains(out, "REVISION: 2") {
		t.Fatalf("an upgrade without values: %d %s", code, out)
	}
	if out, code := run("helm get values hello -n web"); code != 0 || !strings.Contains(out, "replicas: 2") || !strings.Contains(out, "color: blue") {
		t.Fatalf("the values after it: %d %s", code, out)
	}
	moveBranch(t, repo, "charts/web/values.schema.json", `{"properties":{"replicas":{"maximum":1}}}`)
	for _, line := range []string{"helm upgrade hello" + from, "helm upgrade hello --dry-run=client" + from} {
		if out, code := run(line); code == 0 || !strings.Contains(out, "values don't meet the specifications of the schema(s)") {
			t.Errorf("%s, with the release's values: %d %s", line, code, out)
		}
	}
}
