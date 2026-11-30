package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	chart "helm.sh/helm/v4/pkg/chart/v2"

	"github.com/ucesys/221b/server/internal/apps/repotest"
)

// What an agent's proposal may contact is a whole source that is set up,
// never only its host, and only one apps.allowedHosts allows (owner-30).
func TestAKnownSourceIsAWholeOneThatIsSetUp(t *testing.T) {
	ctx := context.Background()
	r := NewRepos(RepoOptions{})
	for name, in := range map[string]RepositoryInput{
		"charts":   {Kind: KindHelm, URL: "https://charts.example.com/stable", Auth: AuthNone},
		"code":     {Kind: KindGit, URL: "https://git.example.com/ops/app"},
		"registry": {Kind: KindOCI, URL: "oci://registry.example.com/charts", Auth: AuthNone},
		"bare":     {Kind: KindOCI, URL: "oci://bare.example.com", Auth: AuthNone},
	} {
		if _, _, err := r.Save(ctx, name, in, "ann"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	git := func(repo string) Source {
		s, err := Normalize(Source{Repo: repo, Ref: "main"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	ref := func(s string) Source {
		src, err := ParseChartRef(s, "")
		if err != nil {
			t.Fatal(err)
		}
		return src
	}
	ownGit, ownOCI := git("https://github.com/acme/shop"), ref("oci://ghcr.io/acme/shop")
	cases := []struct {
		src   Source
		saved *Source
		want  bool
	}{
		{ref("charts/nginx"), nil, true},
		{git("https://git.example.com/ops/app.git/"), nil, true},
		{git("GIT.example.com/ops/app"), nil, true},
		{git("https://git.example.com/ops/other"), nil, false},
		{git("https://git.example.com/ops/app/more"), nil, false},
		{git("https://git.example.com:8443/ops/app"), nil, false},
		{git("https://git.example.com.evil.example/ops/app"), nil, false},
		{ref("oci://registry.example.com/charts/app"), nil, true},
		{ref("oci://registry.example.com/charts/team/app"), nil, true},
		{ref("oci://registry.example.com/charts-evil/app"), nil, false},
		{ref("oci://registry.example.com/other/app"), nil, false},
		// An address that is only a host covers none of what is on it.
		{ref("oci://bare.example.com/anyone/app"), nil, false},
		{ref("oci://bare.example.com/app"), nil, false},
		{ownGit, &ownGit, true},
		{git("https://github.com/acme/other"), &ownGit, false},
		{ownGit, nil, false},
		{ownOCI, &ownOCI, true},
		{ref("oci://ghcr.io/acme/other"), &ownOCI, false},
		{ref("oci://ghcr.io/acme/shop"), &ownGit, false},
	}
	for _, c := range cases {
		if _, got, err := r.Known(ctx, c.src, c.saved); err != nil || got != c.want {
			t.Errorf("%s (saved %v): %v %v", c.src, c.saved, got, err)
		}
	}
	// A repository the list does not have is not known, and without a
	// list only the application's own source is.
	if _, got, _ := r.Known(ctx, ref("other/nginx"), nil); got {
		t.Error("a repository not in the list is known")
	}
	var none *Repos
	if _, got, err := none.Known(ctx, ownGit, &ownGit); !got || err != nil {
		t.Errorf("own source without a list: %v %v", got, err)
	}
	if _, got, _ := none.Known(ctx, ownGit, nil); got {
		t.Error("known without a list")
	}
	// Set up, but on a host apps.allowedHosts does not list.
	allowHosts(t, "git.example.com")
	for _, c := range cases {
		want := c.want && strings.HasPrefix(c.src.Repo, "https://git.example.com/")
		if _, got, err := r.Known(ctx, c.src, c.saved); err != nil || got != want {
			t.Errorf("with a list of hosts, %s: %v %v", c.src, got, err)
		}
	}
}

// counted counts the requests that go out, by host.
type counted struct {
	http.RoundTripper
	n *atomic.Int32
}

func (c counted) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return c.RoundTripper.RoundTrip(r)
}

// A source that is set up sends the console nowhere else for an agent's
// proposal: not by a redirect, its index, nor its token service; the
// address it would have gone to is said without a query. A host that
// apps.allowedHosts lists by name may be gone to (owner-30).
func TestAKnownSourceSendsNoFetchElsewhere(t *testing.T) {
	f := repotest.New()
	t.Cleanup(f.Close)
	archive := f.Add("shop", "1.0.0", map[string]string{})
	var elsewhere atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		if strings.HasSuffix(r.URL.Path, ".tgz") {
			_, _ = w.Write(archive)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "t"})
	}))
	t.Cleanup(other.Close)
	sends := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/index/index.yaml":
			fmt.Fprintf(w, "entries:\n  shop:\n  - {name: shop, version: 1.0.0, urls: [\"%s/shop.tgz?sig=fake-signature\"]}\n", other.URL)
		case r.URL.Path == "/redirect/index.yaml":
			fmt.Fprint(w, "entries:\n  shop:\n  - {name: shop, version: 1.0.0, urls: [shop.tgz]}\n")
		case strings.HasPrefix(r.URL.Path, "/redirect/"), strings.HasSuffix(r.URL.Path, "/info/refs"):
			http.Redirect(w, r, other.URL+"/shop.tgz?sig=fake-signature", http.StatusFound)
		default:
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+other.URL+`/token",service="fake"`)
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(sends.Close)
	tr := sends.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.InsecureSkipVerify = true
	newRepos(t, f)
	r := NewRepos(RepoOptions{Client: &http.Client{Transport: allowedTransport{tr}}})
	was := client.Protocols["https"]
	client.InstallProtocol("https", githttp.NewClient(&http.Client{Transport: allowedTransport{tr}}))
	t.Cleanup(func() { client.InstallProtocol("https", was) })
	ctx := context.Background()
	for _, name := range []string{"index", "redirect"} {
		if _, _, err := r.Save(ctx, name, RepositoryInput{Kind: KindHelm, URL: sends.URL + "/" + name, Auth: AuthNone}, "ann"); err != nil {
			t.Fatal(err)
		}
	}
	host := strings.TrimPrefix(sends.URL, "https://")
	otherHost := strings.TrimPrefix(other.URL, "https://")
	sources := map[string]Source{
		"a Helm index's address":     {Kind: KindHelm, Repository: "index", Repo: sends.URL + "/index", Chart: "shop"},
		"a Helm archive's redirect":  {Kind: KindHelm, Repository: "redirect", Repo: sends.URL + "/redirect", Chart: "shop"},
		"a registry's token service": {Kind: KindOCI, Repo: "oci://" + host + "/charts", Chart: "shop", Ref: "1.0.0"},
		"a git redirect":             {Repo: sends.URL + "/ops/app", Ref: "main", RefKind: RefBranch},
	}
	for what, src := range sources {
		elsewhere.Store(0)
		lctx, refused := LimitFetch(ctx, src.Repo)
		if _, err := r.Fetch(lctx, src, GitAuth{}); err == nil || refused() != other.URL || elsewhere.Load() != 0 {
			t.Errorf("%s: %v, refused %q, %d requests elsewhere", what, err, refused(), elsewhere.Load())
		}
		// Anything else, a person's command or an approved change, goes on.
		if _, _ = r.Fetch(ctx, src, GitAuth{}); elsewhere.Load() == 0 {
			t.Errorf("%s: not followed without the limit", what)
		}
		// So does a fetch held to it, to a host listed by name.
		elsewhere.Store(0)
		allowHosts(t, host, otherHost)
		lctx, refused = LimitFetch(ctx, src.Repo)
		if _, _ = r.Fetch(lctx, src, GitAuth{}); refused() != "" || elsewhere.Load() == 0 {
			t.Errorf("%s: not followed to a listed host (%q)", what, refused())
		}
		allowHosts(t)
	}
	// Refused before its request, so before its name is looked up.
	var sent atomic.Int32
	lctx, refused := LimitFetch(ctx, "oci://registry.example.com/charts")
	c := &http.Client{Transport: allowedTransport{counted{http.DefaultTransport, &sent}}}
	for _, u := range []string{"https://elsewhere.example/x?sig=fake", "http://registry.example.com/x", "https://registry.example.com:8443/x"} {
		req, _ := http.NewRequestWithContext(lctx, http.MethodGet, u, nil)
		if _, err := c.Do(req); err == nil || !errors.As(err, new(Elsewhere)) {
			t.Errorf("%s: %v", u, err)
		}
	}
	if sent.Load() != 0 || refused() != "https://elsewhere.example" {
		t.Errorf("%d requests, refused %q", sent.Load(), refused())
	}
	if err := checkLimit(lctx, &url.URL{Scheme: "https", Host: "Registry.Example.com:443"}); err != nil {
		t.Errorf("its own host: %v", err)
	}
}

// Helm reads a values schema's remote references as it renders, whatever
// host they name. A render that must contact nothing finds them first, in
// subcharts too, and renders charts without any (owner-30).
func TestARenderAloneReadsNoRemoteSchema(t *testing.T) {
	var read atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		read.Add(1)
		_, _ = w.Write([]byte("true"))
	}))
	t.Cleanup(srv.Close)
	chartWith := func(schema string) *Checkout {
		co, err := unpackChart(repotest.ChartArchive("shop", "1.0.0", map[string]string{"values.yaml": "color: red\n", "templates/cm.yaml": cmTemplate, "values.schema.json": schema}), "shop", "1.0.0")
		if err != nil {
			t.Fatal(err)
		}
		return co
	}
	for schema, want := range map[string]string{
		`{"properties":{"color":{"$ref":"` + srv.URL + `/color.json?sig=fake"}}}`:                   srv.URL + "/color.json",
		`{"$id":"` + srv.URL + `/dir/values.json","properties":{"color":{"$ref":"c.json"}}}`:        srv.URL + "/dir/c.json",
		`{"$schema":"` + srv.URL + `/meta.json","type":"object"}`:                                   srv.URL + "/meta.json",
		`{"$ref":"urn:example:x","allOf":[{"$ref":"` + srv.URL + `/all.json"}]}`:                    srv.URL + "/all.json",
		`{"$schema":"http://json-schema.org/draft-07/schema#","type":"object"}`:                     "",
		`{"definitions":{"c":{"type":"string"}},"properties":{"color":{"$ref":"#/definitions/c"}}}`: "",
		`{"$ref":"urn:example:x"}`: "",
	} {
		ch, err := LoadChart(chartWith(schema), "")
		if err != nil {
			t.Fatal(err)
		}
		parent, err := LoadChart(chartWith(`{"type":"object"}`), "")
		if err != nil {
			t.Fatal(err)
		}
		parent.AddDependency(ch)
		for _, c := range []*struct {
			what string
			err  error
		}{{"the chart", renderAlone(ch)}, {"a subchart", renderAlone(parent)}} {
			var e Elsewhere
			if want == "" && c.err != nil || want != "" && (!errors.As(c.err, &e) || e.Address != want) {
				t.Errorf("%s, in %s: %v", schema, c.what, c.err)
			}
		}
	}
	if read.Load() != 0 {
		t.Errorf("%d schemas were read", read.Load())
	}
}

func renderAlone(ch *chart.Chart) error {
	_, err := RenderRelease(context.Background(), ch, map[string]any{}, ReleaseOptions{Name: "shop", Namespace: "web", Alone: true})
	return err
}
