package apps

import (
	"bytes"
	"context"
	"net/url"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	chart "helm.sh/helm/v4/pkg/chart/v2"
)

// --- What is contacted for an agent's proposal (owner-30) ---
//
// An agent can name any address in a helm install or upgrade it proposes.
// Until someone who may approve the change asks for its impact, the
// console contacts only a source that is set up (Repos.Known), and no
// other place that source sends it to (LimitFetch, remoteSchema). It
// looks up no name of any other either.

// Elsewhere is something not fetched because it would contact an address
// that is not set up.
type Elsewhere struct {
	// Address is the source's, or where one that is set up would have
	// sent the console: then without a path's query, which can hold a
	// credential.
	Address string
}

func (e Elsewhere) Error() string {
	return "it would contact " + e.Address + ", which is not set up in 221B"
}

// Address is the whole of where a source is fetched from.
func (s Source) Address() string {
	if s.Kind == KindOCI {
		return s.ChartRef()
	}
	return s.Repo
}

// Known says whether a source is one set up in 221B whose host
// apps.allowedHosts allows: saved, the source of the application the chart
// is for (nil for none), or a repository Administration › Settings ›
// Repositories lists. The whole address counts, not only its host: a git
// repository's; a Helm repository's; an application's OCI chart's with the
// chart; or an OCI registry's when it has a path, and what is under it.
// src is as Normalize leaves it, and is returned with the address Fetch
// takes. Nothing is contacted.
func (r *Repos) Known(ctx context.Context, src Source, saved *Source) (Source, bool, error) {
	var err error
	if !src.FromRepository() {
		src, err = r.gitSource(ctx, src)
	} else if r != nil {
		src, err = r.Resolve(ctx, src)
	}
	if err != nil {
		return src, false, err
	}
	known, err := r.known(ctx, src, saved)
	return src, known, err
}

func (r *Repos) known(ctx context.Context, src Source, saved *Source) (bool, error) {
	u, err := url.Parse(strings.Replace(src.Repo, "oci://", "https://", 1))
	if err != nil || checkAllowed(u) != nil || u.Hostname() != "" && refusedName(u.Hostname()) && !AllowLocalRepos {
		return false, nil
	}
	if saved != nil && src.Kind != KindHelm && SameRepo(src, *saved) && (src.Kind != KindOCI || src.ChartRef() == saved.ChartRef()) {
		return true, nil
	}
	if r == nil {
		return false, nil
	}
	switch src.Kind {
	case KindHelm:
		// Resolve found it in the list, by its name.
		return true, nil
	case KindOCI:
		list, err := r.List(ctx)
		for _, repo := range list {
			_, p, _ := strings.Cut(strings.TrimPrefix(repo.URL, "oci://"), "/")
			if repo.Kind == KindOCI && p != "" && (src.Repo == repo.URL || strings.HasPrefix(src.Repo, repo.URL+"/")) {
				return true, err
			}
		}
		return false, err
	}
	list, err := r.MatchGit(ctx, src.Repo)
	return len(list) > 0, err
}

// fetchLimit holds a fetch to its source's host.
type fetchLimit struct {
	host    string
	mu      sync.Mutex
	refused string
}

type fetchLimitKey struct{}

// LimitFetch holds the requests made with the context it returns to a
// source's own host and port, and to those apps.allowedHosts lists by
// name: not to where else a redirect, a Helm repository's index or a
// registry's token service sends the console. The function it returns
// says which address was refused, or "".
func LimitFetch(ctx context.Context, source string) (context.Context, func() string) {
	l := &fetchLimit{}
	if u, err := url.Parse(strings.Replace(source, "oci://", "https://", 1)); err == nil {
		l.host = hostPort(u)
	}
	return context.WithValue(ctx, fetchLimitKey{}, l), func() string {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.refused
	}
}

// checkLimit refuses an address outside the context's limit, before its
// name is looked up.
func checkLimit(ctx context.Context, u *url.URL) error {
	l, ok := ctx.Value(fetchLimitKey{}).(*fetchLimit)
	if !ok || hostPort(u) == l.host || hostListed(u.Hostname(), portOf(u)) {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.refused == "" {
		l.refused = u.Scheme + "://" + u.Host
	}
	return Elsewhere{Address: l.refused}
}

func hostPort(u *url.URL) string {
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), ".")) + ":" + portOf(u)
}

// remoteSchema is the first address, outside the chart, that Helm would
// read to check a chart's or a subchart's values against its
// values.schema.json ($ref, $schema), or "". It compiles the schemas as
// Helm does, with nothing read.
func remoteSchema(ch *chart.Chart) string {
	if len(ch.Schema) > 0 {
		if addr := schemaReads(ch.Schema); addr != "" {
			return addr
		}
	}
	for _, d := range ch.Dependencies() {
		if addr := remoteSchema(d); addr != "" {
			return addr
		}
	}
	return ""
}

func schemaReads(b []byte) (addr string) {
	l := &noteLoader{}
	defer func() {
		_ = recover()
		addr = l.first
	}()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(l)
	const name = "file:///values.schema.json"
	if c.AddResource(name, doc) == nil {
		_, _ = c.Compile(name)
	}
	return
}

// noteLoader keeps the first address a schema needs, and stands in for
// each with a schema that allows anything, as Helm does for a urn: one,
// which reads nothing.
type noteLoader struct{ first string }

func (l *noteLoader) Load(address string) (any, error) {
	if l.first == "" && !strings.HasPrefix(address, "urn:") {
		l.first = address
		if u, err := url.Parse(address); err == nil {
			u.User, u.RawQuery, u.Fragment = nil, "", ""
			l.first = u.String()
		}
	}
	return true, nil
}
