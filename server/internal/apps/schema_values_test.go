package apps

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/common/util"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
)

// parentChart is a chart whose subchart sub is there under two names, the
// second only when it is on, with values and globals of both, and values
// it takes from the first.
func parentChart(t *testing.T, schema, subSchema string) *chart.Chart {
	t.Helper()
	sub := schemaChart(t, "sub", subSchema)
	sub.Values["exports"] = map[string]any{"shared": map[string]any{"port": float64(80)}}
	sub.Values["list"] = []any{"a", map[string]any{"b": true}}
	ch := schemaChart(t, "shop", schema, sub)
	ch.Values = map[string]any{"color": "red", "global": map[string]any{"zone": "a"}, "second": map[string]any{"enabled": false}, "first": map[string]any{"size": float64(1)}, "gone": "x", "list": []any{map[string]any{"a": "b"}}}
	ch.Metadata.Dependencies = []*chart.Dependency{
		{Name: "sub", Version: "1.x", Alias: "first", Tags: []string{"front"}, ImportValues: []any{"shared", map[string]any{"child": "exports", "parent": "all"}}},
		{Name: "sub", Version: "1.x", Alias: "second", Condition: "second.enabled"},
	}
	return ch
}

// sorted is an error's lines in order: the library lists what does not
// meet a schema in no fixed one.
func sorted(err error) string {
	if err == nil {
		return ""
	}
	lines := strings.Split(err.Error(), "\n")
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// The console's check of the values says what Helm's own does, word for
// word: for subcharts under another name, on and off, values taken from
// them, globals, values set to null, and schemas that are not valid. It
// leaves the chart and the values as they were (check-15).
func TestTheValuesAreCheckedAsHelmDoes(t *testing.T) {
	const closed = `{"type":"object","properties":{"color":{"enum":["red","blue"]},"size":{"type":"number","maximum":2},"global":{"properties":{"zone":{"const":"a"}}},"list":{"maxItems":2}}}`
	const parent = `{"type":"object","required":["color","port","all","gone"],"properties":{"port":{"const":80},"all":{"required":["shared"]},"list":{"items":{"type":"object"}}}}`
	met, unmet := 0, 0
	for _, schemas := range [][2]string{
		{parent, closed},
		{"", closed},
		{closed, ""},
		{`{"$schema":"http://json-schema.org/draft-07/schema#","definitions":{"c":{"type":"string"}},"properties":{"color":{"$ref":"#/definitions/c"}}}`, closed},
		{`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"https://schemas.example/values.json","$defs":{"c":{"$id":"c.json","type":"string"}},"properties":{"color":{"$ref":"https://schemas.example/c.json"}}}`, ""},
		{`{"$ref":"urn:example:x","properties":{"color":{"const":"red"}}}`, ""},
		{`{"type":"nothing"}`, closed},
		{`{"properties":{"color":{"pattern":"("}}}`, ""},
		{`{"$ref":"#/nowhere"}`, ""},
		{`not a schema`, "{"},
		{`false`, "true"},
	} {
		for _, values := range []string{
			"",
			"color: 5\n",
			"gone: null\n",
			"port: 90\n",
			"list: [1, 2, 3]\n",
			"global: {zone: b}\n",
			"first: {color: green, size: 3}\n",
			"second: {color: green}\n",
			"second: {enabled: true, color: green}\n",
			"tags: {front: false}\nfirst: {color: green}\n",
			"first: null\n",
			"first: text\n",
		} {
			vals, err := Values(values, nil)
			if err != nil {
				t.Fatal(err)
			}
			helms := parentChart(t, schemas[0], schemas[1])
			err = chartutil.ProcessDependencies(helms, vals)
			if err == nil {
				_, err = util.ToRenderValues(helms, vals, common.ReleaseOptions{}, nil)
			}
			ours := parentChart(t, schemas[0], schemas[1])
			got := CheckValues(ours, vals)
			if sorted(got) != sorted(err) {
				t.Errorf("%v with %q:\n%v\nHelm says:\n%v", schemas, values, got, err)
			}
			if err == nil {
				met++
			} else {
				unmet++
			}
			if want := parentChart(t, schemas[0], schemas[1]); !reflect.DeepEqual(toWireValues(ours), toWireValues(want)) {
				t.Errorf("%v with %q: the chart changed", schemas, values)
			}
			if again, _ := Values(values, nil); !reflect.DeepEqual(vals, again) {
				t.Errorf("%q: the values changed: %v", values, vals)
			}
		}
	}
	if met < 20 || unmet < 20 {
		t.Errorf("%d met their schemas, %d did not", met, unmet)
	}
}

func toWireValues(ch *chart.Chart) wireChart {
	w := toWire(copyForValues(ch))
	w.SchemaModTime = ch.SchemaModTime
	return w
}

// Only the subcharts that are on are checked, as by Helm: one that is off
// and needs a schema from outside holds nobody back, but an agent's
// proposal (owner-30).
func TestASubchartThatIsOffIsNotChecked(t *testing.T) {
	addr, read := schemaServer(t)
	schema := `{"$ref":"` + addr + `/x.json"}`
	build := func() *chart.Chart {
		ch := parentChart(t, "", "")
		ch.AddDependency(schemaChart(t, "extra", schema))
		ch.Metadata.Dependencies = append(ch.Metadata.Dependencies, &chart.Dependency{Name: "extra", Version: "1.x", Condition: "extra.enabled"})
		ch.Values["extra"] = map[string]any{"enabled": false}
		return ch
	}
	if err := CheckValues(build(), nil); err != nil {
		t.Error(err)
	}
	if _, err := Render(context.Background(), build(), nil, "shop", "web", ""); err != nil {
		t.Error(err)
	}
	if err := renderAlone(build()); err == nil || !strings.Contains(err.Error(), addr+"/x.json") {
		t.Errorf("for an agent: %v", err)
	}
	on := map[string]any{"extra": map[string]any{"enabled": true}}
	if _, err := Render(context.Background(), build(), on, "shop", "web", ""); err == nil || !strings.Contains(err.Error(), "of chart extra needs the schema at "+addr+"/x.json") {
		t.Errorf("when it is on: %v", err)
	}
	if read.Load() != 0 {
		t.Errorf("read %d times", read.Load())
	}
}

// An upgrade takes the values, and refuses, as Helm's own does, whatever
// state the release is in.
func TestAnUpgradeTakesTheReleasesValuesAsHelmDoes(t *testing.T) {
	type rev struct {
		status rcommon.Status
		config map[string]any
	}
	a, b := map[string]any{"color": "blue"}, map[string]any{"color": "green"}
	for _, revs := range [][]rev{
		nil,
		{{rcommon.StatusDeployed, a}},
		{{rcommon.StatusDeployed, nil}},
		{{rcommon.StatusSuperseded, b}, {rcommon.StatusDeployed, a}},
		{{rcommon.StatusDeployed, a}, {rcommon.StatusFailed, b}},
		{{rcommon.StatusFailed, b}},
		{{rcommon.StatusSuperseded, b}},
		{{rcommon.StatusUninstalled, b}},
		{{rcommon.StatusDeployed, a}, {rcommon.StatusPendingUpgrade, b}},
		{{rcommon.StatusPendingInstall, b}},
	} {
		for _, vals := range []map[string]any{nil, {}, {"size": float64(2)}} {
			run := func(upgrade func(*action.Configuration, *action.Upgrade, *chart.Chart) (any, error)) (map[string]any, error) {
				cfg := action.NewConfiguration()
				cfg.Releases = storage.Init(driver.NewMemory())
				cfg.KubeClient = &kubefake.PrintingKubeClient{Out: io.Discard}
				cfg.SetLogger(slog.NewTextHandler(io.Discard, nil))
				cfg.Capabilities = common.DefaultCapabilities.Copy()
				ch := schemaChart(t, "shop", "")
				for i, r := range revs {
					if err := cfg.Releases.Create(&release.Release{Name: "shop", Namespace: "default", Version: i + 1, Config: r.config, Chart: ch, Info: &release.Info{Status: r.status}}); err != nil {
						t.Fatal(err)
					}
				}
				u := action.NewUpgrade(cfg)
				u.Namespace, u.DryRunStrategy, u.DisableOpenAPIValidation = "default", action.DryRunClient, true
				got, err := upgrade(cfg, u, ch)
				if err != nil {
					return nil, err
				}
				rel, err := V1(got)
				if err != nil {
					t.Fatal(err)
				}
				return rel.Config, nil
			}
			want, wantErr := run(func(_ *action.Configuration, u *action.Upgrade, ch *chart.Chart) (any, error) {
				return u.RunWithContext(context.Background(), "shop", ch, vals)
			})
			got, err := run(func(cfg *action.Configuration, u *action.Upgrade, ch *chart.Chart) (any, error) {
				return Upgrade(context.Background(), cfg, u, "shop", ch, vals)
			})
			if sorted(err) != sorted(wantErr) || len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
				t.Errorf("%v with %v: %v %v, Helm: %v %v", revs, vals, got, err, want, wantErr)
			}
		}
	}
}

// Nothing else in the console has Helm install, upgrade, render or check a
// chart: it would read the chart's schemas with Helm's loader, or check no
// values at all.
func TestOnlyInstallAndUpgradeRunHelmsOwn(t *testing.T) {
	direct := regexp.MustCompile(`\.RunWithContext\(|\b[iu]\.Run\([^)]*,|SkipSchemaValidation|action\.NewLint|chart/v2/lint|ValidateAgainst|ToRenderValues|helm/v4/pkg/cmd"`)
	var found []string
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(b), `"helm.sh/helm/v4/`) {
			return err
		}
		for _, line := range strings.Split(string(b), "\n") {
			if code, _, _ := strings.Cut(line, "//"); direct.MatchString(code) {
				found = append(found, filepath.Base(path)+": "+strings.TrimSpace(line))
			}
		}
		return nil
	})
	slices.Sort(found)
	want := []string{
		"schema.go: i.SkipSchemaValidation = true",
		"schema.go: return i.RunWithContext(ctx, ch, vals)",
		"schema.go: return u.RunWithContext(ctx, name, ch, vals)",
		"schema.go: u.SkipSchemaValidation = true",
	}
	if err != nil || !slices.Equal(found, want) {
		t.Errorf("%v: go through apps.Install, apps.Upgrade or apps.Render:\n%s", err, strings.Join(found, "\n"))
	}
}
