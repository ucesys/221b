package promsim

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/common/model"
)

// A script's Helm releases (Phase 14 M3, MX-16): a line
//
//	release analytics/engine revision=41 at=-8h50m chart=engine version=4.1.0
//
// says that the scenario's cluster has a revision of a Helm release,
// deployed at an offset from the zero. The simulator makes its release
// Secrets (type helm.sh/release.v1) in the simulated cluster when the
// scenario starts, the newest revision deployed and the older ones
// superseded, so that the Timeline can read the revision from the cache as
// it does on a real cluster. The store itself serves nothing of them.

// Release is one revision of a Helm release a scenario names.
type Release struct {
	Namespace, Name string
	Revision        int
	// At is when it was deployed: the scenario's zero plus the offset.
	At time.Time
	// Chart and Version are its chart's name and version.
	Chart, Version string
}

// releaseLine is a release line as the script writes it.
type releaseLine struct {
	namespace, name string
	revision        int
	at              time.Duration
	chart, version  string
}

func parseRelease(s string) (releaseLine, error) {
	words := strings.Fields(s)
	if len(words) == 0 {
		return releaseLine{}, errors.New("a release needs <namespace>/<name>")
	}
	ns, name, ok := strings.Cut(words[0], "/")
	if !ok || !k8sName(ns) || !k8sName(name) {
		return releaseLine{}, fmt.Errorf("%q is not <namespace>/<name>", words[0])
	}
	r := releaseLine{namespace: ns, name: name}
	seen := map[string]bool{}
	for _, w := range words[1:] {
		k, v, ok := strings.Cut(w, "=")
		if !ok || v == "" {
			return releaseLine{}, fmt.Errorf("%q is not key=value", w)
		}
		seen[k] = true
		switch k {
		case "revision":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return releaseLine{}, fmt.Errorf("revision %q is not a whole number from 1", v)
			}
			r.revision = n
		case "at":
			neg := strings.HasPrefix(v, "-")
			d, err := model.ParseDuration(strings.TrimPrefix(v, "-"))
			if err != nil {
				return releaseLine{}, fmt.Errorf("at %q: %w", v, err)
			}
			r.at = time.Duration(d)
			if neg {
				r.at = -r.at
			}
		case "chart":
			if !k8sName(v) {
				return releaseLine{}, fmt.Errorf("chart %q is not a chart's name", v)
			}
			r.chart = v
		case "version":
			r.version = v
		default:
			return releaseLine{}, fmt.Errorf("unknown key %q of a release", k)
		}
	}
	for _, k := range []string{"revision", "at", "chart", "version"} {
		if !seen[k] {
			return releaseLine{}, fmt.Errorf("a release needs %s=", k)
		}
	}
	return r, nil
}

// k8sName is a name Kubernetes takes for a namespace or a release: lower
// case letters, digits and dashes.
func k8sName(s string) bool {
	if s == "" || len(s) > 53 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// ScenarioReleases are the Helm releases a running scenario names, each
// revision at its moment, by namespace, name and revision.
func (p *Prometheus) ScenarioReleases(name string) []Release {
	p.mu.RLock()
	defer p.mu.RUnlock()
	sc := p.loaded[name]
	if sc == nil {
		return nil
	}
	out := make([]Release, 0, len(sc.releases))
	for _, r := range sc.releases {
		out = append(out, Release{Namespace: r.namespace, Name: r.name, Revision: r.revision, At: sc.zero.Add(r.at).UTC(), Chart: r.chart, Version: r.version})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Revision < b.Revision
	})
	return out
}

// OnLoad has f told the name of each scenario loaded from now on (Start,
// Load), once its series are in the store: the simulator makes its Helm
// releases then.
func (p *Prometheus) OnLoad(f func(name string)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onLoad = append(p.onLoad, f)
}

func (p *Prometheus) told(name string) {
	p.mu.RLock()
	fs := append([]func(string){}, p.onLoad...)
	p.mu.RUnlock()
	for _, f := range fs {
		f(name)
	}
}
