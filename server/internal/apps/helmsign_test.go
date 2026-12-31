package apps

import (
	"context"
	"testing"

	"github.com/ucesys/221b/server/internal/apps/repotest"
)

// CR-04: a Helm repository's credential signs only the files under its
// endpoint; another path of the same host is asked without it.
func TestAHelmCredentialSignsOnlyUnderItsEndpoint(t *testing.T) {
	f := repotest.New()
	defer f.Close()
	r := newRepos(t, f)
	ctx := context.Background()
	repo, secret, err := r.Signed(ctx, Repository{Name: "shop-charts", Kind: KindHelm, URL: f.URL + "/charts", Credential: userPass(t, r, f.URL+"/charts", "reader", "s3cret")})
	if err != nil || secret != "s3cret" {
		t.Fatalf("%v", err)
	}
	for _, p := range []string{"/charts/index.yaml", "/elsewhere/x.tgz", "/charts/../elsewhere/y.tgz"} {
		_, _ = r.helmGet(ctx, repo, secret, f.URL+p, maxSmall)
	}
	if got := f.Auth["/charts/index.yaml"]; got != repotest.BasicAuth("reader", "s3cret") {
		t.Fatalf("under the endpoint: %q", got)
	}
	if _, asked := f.Auth["/elsewhere/x.tgz"]; !asked {
		t.Fatal("not asked")
	}
	for p, got := range f.Auth {
		if p != "/charts/index.yaml" && got != "" {
			t.Fatalf("%s was sent %q", p, got)
		}
	}
}

// A redirect is followed with the credential only where the request itself
// would have been signed: not to another path of the host, another port,
// or a name under it. The file is still fetched.
func TestARedirectTakesTheCredentialOnlyUnderItsEndpoint(t *testing.T) {
	other := repotest.New()
	defer other.Close()
	f := repotest.New()
	defer f.Close()
	f.Redirects = map[string]string{
		"/charts/here.yaml":        "/charts/index.yaml",
		"/charts/out.yaml":         "/elsewhere/index.yaml",
		"/charts/port.yaml":        other.URL + "/charts/index.yaml",
		"/v2/org/app/tags/list":    "/v2/org/moved/tags/list",
		"/v2/org/blob/blobs/x":     "/v2/private/app/blobs/x",
		"/v2/org/download/blobs/x": other.URL + "/v2/org/app/blobs/x",
	}
	r := newRepos(t, f)
	ctx := context.Background()
	repo, secret, err := r.Signed(ctx, Repository{Name: "shop-charts", Kind: KindHelm, URL: f.URL + "/charts", Credential: userPass(t, r, f.URL+"/charts", "reader", "s3cret")})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/charts/here.yaml", "/charts/out.yaml", "/charts/port.yaml"} {
		_, _ = r.helmGet(ctx, repo, secret, f.URL+p, maxSmall)
	}
	basic := repotest.BasicAuth("reader", "s3cret")
	if f.Auth["/charts/out.yaml"] != basic || f.Auth["/charts/index.yaml"] != basic {
		t.Fatalf("under the endpoint: %v", f.Auth)
	}
	unsigned := func(what string, f *repotest.Registry, p string) {
		t.Helper()
		if got, asked := f.Auth[p]; !asked || got != "" {
			t.Errorf("%s: asked %v, with %q", what, asked, got)
		}
	}
	unsigned("another path", f, "/elsewhere/index.yaml")
	unsigned("another port", other, "/charts/index.yaml")

	// A registry's credential covers the repositories under its path, which
	// the API has under /v2.
	repo, secret, err = r.Signed(ctx, Repository{Name: "org", Kind: KindOCI, URL: "oci://" + f.Host() + "/org", Credential: userPass(t, r, "oci://"+f.Host()+"/org", "robot", "pat-123")})
	if err != nil {
		t.Fatal(err)
	}
	repo.Auth = AuthToken // sent as Bearer from the first request
	for _, p := range []string{"/v2/org/app/tags/list", "/v2/org/blob/blobs/x", "/v2/org/download/blobs/x"} {
		_, _ = r.ociGet(ctx, f.Host(), p, "", "", repo, secret, maxSmall)
	}
	if got := f.Auth["/v2/org/moved/tags/list"]; got != "Bearer pat-123" {
		t.Errorf("a repository under the endpoint: %q", got)
	}
	unsigned("a repository outside it", f, "/v2/private/app/blobs/x")
	unsigned("another registry", other, "/v2/org/app/blobs/x")
}
