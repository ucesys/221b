package watson

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"github.com/ucesys/221b/server/internal/apps"
)

// noNetwork counts what tries to leave: each request of the clients that
// fetch charts, and each name looked up.
func noNetwork(t *testing.T) (*http.Client, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	refuse := roundTrip(func(r *http.Request) (*http.Response, error) {
		n.Add(1)
		return nil, errors.New("no network here: " + r.URL.Host)
	})
	was := client.Protocols["https"]
	client.InstallProtocol("https", githttp.NewClient(&http.Client{Transport: refuse}))
	resolver := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		n.Add(1)
		return nil, errors.New("no names here")
	}}
	t.Cleanup(func() {
		client.InstallProtocol("https", was)
		net.DefaultResolver = resolver
	})
	return &http.Client{Transport: refuse}, &n
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// For an agent's card that nobody asked about, a chart's source that is
// not set up is not contacted, nor is its name looked up, and the
// inspection says its address; one that is set up is fetched. Asked for,
// any source is, and one that gives no chart is an error (owner-30).
func TestAnAgentsCardContactsOnlyASourceThatIsSetUp(t *testing.T) {
	http, n := noNetwork(t)
	repos := apps.NewRepos(apps.RepoOptions{Client: http})
	svc, cl, store := pinSetup(t, Options{Repos: repos})
	ctx := context.Background()
	for name, in := range map[string]apps.RepositoryInput{
		"charts":   {Kind: apps.KindHelm, URL: "https://charts.example.com/stable", Auth: apps.AuthNone},
		"code":     {Kind: apps.KindGit, URL: "https://git.example.com/ops/app"},
		"registry": {Kind: apps.KindOCI, URL: "oci://registry.example.com/charts", Auth: apps.AuthNone},
	} {
		if _, _, err := repos.Save(ctx, name, in, "ann"); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Save(ctx, apps.Record{Cluster: "local", Namespace: "web", Name: "own", Source: apps.Source{Repo: "https://git.example.net/acme/own", Ref: "main", RefKind: apps.RefBranch}}, nil); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 0 {
		t.Fatalf("setting up contacted something %d times", n.Load())
	}
	for line, address := range map[string]string{
		"helm install hello --git https://git.unknown.example/x/y --ref main -n web":      "https://git.unknown.example/x/y",
		"helm install hello --git https://git.example.com/ops/other --ref main -n web":    "https://git.example.com/ops/other",
		"helm upgrade hello --install oci://registry.unknown.example/data-x/app -n web":   "oci://registry.unknown.example/data-x/app",
		"helm upgrade hello oci://registry.example.com/other/app --version 1.0.0 -n web":  "oci://registry.example.com/other/app",
		"helm upgrade own --git https://git.example.net/acme/other --ref main -n web":     "https://git.example.net/acme/other",
		"helm upgrade hello --git https://git.example.net/acme/own --ref main -n web":     "https://git.example.net/acme/own",
		"helm upgrade own --git https://git.example.net/acme/own --ref main -n shop":      "https://git.example.net/acme/own",
		"helm install hello --git https://git.example.com/ops/app --ref main -n web":      "",
		"helm install hello --git code --ref main -n web":                                 "",
		"helm install hello charts/nginx -n web":                                          "",
		"helm install hello oci://registry.example.com/charts/app --version 1.0.0 -n web": "",
		"helm upgrade own --git https://git.example.net/acme/own --ref v2 --tag -n web":   "",
		"helm upgrade own --app -n web":                                                   "",
		"helm upgrade own --git https://git.example.net/acme/own --ref v2 --app -n web":   "",
	} {
		n.Store(0)
		got, err := svc.InspectKnown(ctx, cl, line)
		var e apps.Elsewhere
		switch {
		case address == "" && (err != nil || n.Load() == 0):
			t.Errorf("%s: not fetched (%d): %v", line, n.Load(), err)
		case address != "" && (!errors.As(err, &e) || e.Address != address || n.Load() != 0 || got.Fingerprint != ""):
			t.Errorf("%s: %+v %v, contacted %d times", line, got, err, n.Load())
		}
		if address == "" {
			continue
		}
		// Asked for, it is contacted, and no chart is no impact.
		if got, err := svc.InspectAsked(ctx, cl, line); err == nil || got.Fingerprint != "" || n.Load() == 0 || errors.As(err, &e) || !strings.Contains(err.Error(), "could not fetch the chart") {
			t.Errorf("%s, asked for: %+v %v, contacted %d times", line, got, err, n.Load())
		}
	}
	// What fetches nothing is read as before.
	n.Store(0)
	for _, line := range []string{"kubectl cordon worker-001", "helm uninstall hello -n web"} {
		if got, err := svc.InspectKnown(ctx, cl, line); err != nil || got.Fingerprint == "" || n.Load() != 0 {
			t.Errorf("%s: %+v %v (%d)", line, got, err, n.Load())
		}
	}
	// Set up, on a host apps.allowedHosts does not list: nothing either.
	if err := apps.SetAllowedHosts([]string{"git.example.com"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = apps.SetAllowedHosts(nil) })
	if _, err := svc.InspectKnown(ctx, cl, "helm install hello charts/nginx -n web"); !errors.As(err, new(apps.Elsewhere)) || n.Load() != 0 {
		t.Errorf("a host that is not allowed: %v (%d)", err, n.Load())
	}
}

// The three ways of reading a card that has its chart agree on its
// fingerprint, so a check at its approval compares like with like. A
// chart whose schema is elsewhere waits until it is asked for.
func TestACardReadsTheSameWhoeverAsked(t *testing.T) {
	repos := apps.NewRepos(apps.RepoOptions{})
	svc, cl, _ := pinSetup(t, Options{Repos: repos})
	ctx := context.Background()
	repo := gitChart(t)
	if _, _, err := repos.Save(ctx, "code", apps.RepositoryInput{Kind: apps.KindGit, URL: repo}, "ann"); err != nil {
		t.Fatal(err)
	}
	line := "helm install hello --git code --path charts/web --ref master -n web"
	known, err := svc.InspectKnown(ctx, cl, line)
	if err != nil || known.Fingerprint == "" || !strings.Contains(strings.Join(known.Impact, "\n"), "Installs chart web") {
		t.Fatalf("%+v %v", known, err)
	}
	asked, err := svc.InspectAsked(ctx, cl, line)
	if err != nil || asked.Fingerprint != known.Fingerprint {
		t.Fatalf("%+v %v", asked, err)
	}
	if got, err := svc.Inspect(ctx, cl, line, nil); err != nil || got.Fingerprint != known.Fingerprint {
		t.Fatalf("%+v %v", got, err)
	}
	moveBranch(t, repo, "charts/web/values.schema.json", `{"$ref":"http://schemas.unknown.example/x.json"}`)
	var e apps.Elsewhere
	if _, err := svc.InspectKnown(ctx, cl, line); !errors.As(err, &e) || e.Address != "http://schemas.unknown.example/x.json" {
		t.Fatalf("a schema elsewhere: %v", err)
	}
}
