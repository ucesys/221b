package apps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	chart "helm.sh/helm/v4/pkg/chart/v2"

	"github.com/ucesys/221b/server/internal/apps/repotest"
)

// schemaServer serves schemas any value meets, and counts its requests;
// /moved.json sends on to another.
func schemaServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if r.URL.Path == "/moved.json" {
			http.Redirect(w, r, "/color.json", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("true"))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &n
}

// schemaChart is a chart with a values schema ("" for none) and the
// subcharts given.
func schemaChart(t *testing.T, name, schema string, deps ...*chart.Chart) *chart.Chart {
	t.Helper()
	files := map[string]string{"values.yaml": "color: red\n", "templates/cm.yaml": cmTemplate}
	if schema != "" {
		files["values.schema.json"] = schema
	}
	co, err := unpackChart(repotest.ChartArchive(name, "1.0.0", files), name, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := LoadChart(co, "")
	if err != nil {
		t.Fatal(err)
	}
	ch.AddDependency(deps...)
	return ch
}

// No render reads a schema from outside the chart, whoever it is for: it
// is refused with the schema's address, without a credential in it. Not
// from the web, a host apps.allowedHosts lists included, through a
// redirect, nor from the console's own files; a subchart's neither
// (check-15).
func TestNoRenderReadsASchemaFromOutsideTheChart(t *testing.T) {
	addr, read := schemaServer(t)
	allowHosts(t, strings.TrimPrefix(addr, "http://"), "127.0.0.1")
	local := filepath.Join(t.TempDir(), "color.json")
	if err := os.WriteFile(local, []byte("true"), 0o600); err != nil {
		t.Fatal(err)
	}
	withUser := strings.Replace(addr, "http://", "http://reader:fake-password@", 1)
	for schema, want := range map[string]string{
		`{"properties":{"color":{"$ref":"` + withUser + `/color.json?sig=fake-signature"}}}`: addr + "/color.json",
		`{"properties":{"color":{"$ref":"` + addr + `/moved.json"}}}`:                        addr + "/moved.json",
		`{"$schema":"` + addr + `/meta.json","type":"object"}`:                               addr + "/meta.json",
		`{"$id":"` + addr + `/dir/values.json","properties":{"color":{"$ref":"c.json"}}}`:    addr + "/dir/c.json",
		`{"properties":{"color":{"$ref":"file://` + local + `"}}}`:                           "file://" + local,
	} {
		for where, build := range map[string]func() *chart.Chart{
			"the chart":  func() *chart.Chart { return schemaChart(t, "shop", schema) },
			"a subchart": func() *chart.Chart { return schemaChart(t, "shop", "", schemaChart(t, "sub", schema)) },
			"a subchart's subchart": func() *chart.Chart {
				return schemaChart(t, "shop", "{}", schemaChart(t, "sub", "", schemaChart(t, "subsub", schema)))
			},
		} {
			for what, o := range map[string]ReleaseOptions{
				"an install": {Name: "shop", Namespace: "web"},
				"an upgrade": {Name: "shop", Namespace: "web", Upgrade: true, Revision: 2, Previous: map[string]any{"color": "blue"}},
			} {
				read.Store(0)
				_, err := RenderRelease(context.Background(), build(), nil, o)
				if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "fake-") || read.Load() != 0 {
					t.Errorf("%s of %s, %s: read %d times: %v", what, where, schema, read.Load(), err)
				}
			}
		}
	}
}

// What a schema's reference means can depend on the order the library
// takes its parts in, which changes from one time to the next: here b's is
// inside the schema once a's is followed, and outside it before. So
// looking for such references first and letting Helm read the schema then
// is not enough, for an agent's change neither (check-15, owner-30).
func TestAReferenceThatChangesPlaceIsNeverRead(t *testing.T) {
	addr, read := schemaServer(t)
	schema := fmt.Sprintf(`{"properties":{"a":{"$ref":"#/hidden"},"b":{"allOf":[{"$ref":"%s/b.json"}]}},"hidden":{"$id":"%s/b.json","type":"object"}}`, addr, addr)
	for _, alone := range []bool{false, true} {
		read.Store(0)
		for range 60 {
			_, err := renderHere(context.Background(), schemaChart(t, "shop", schema), map[string]any{}, ReleaseOptions{Name: "shop", Namespace: "web", Alone: alone})
			if err != nil && (!strings.Contains(err.Error(), addr+"/b.json") || alone != errors.As(err, new(Elsewhere))) {
				t.Fatalf("alone %v: %v", alone, err)
			}
		}
		if read.Load() != 0 {
			t.Errorf("alone %v: read %d times", alone, read.Load())
		}
	}
}
