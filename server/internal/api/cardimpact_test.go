package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/watson"
)

type countedGit struct{ n atomic.Int32 }

func (c *countedGit) RoundTrip(*http.Request) (*http.Response, error) {
	c.n.Add(1)
	return nil, errors.New("no network here")
}

// An agent's helm install from a git address that is not set up: the
// proposal shows the address and contacts nothing, nor do Approve and
// Check again. Someone who may approve it has its impact worked out,
// which contacts it; a Viewer does not. No chart, and it still waits
// (owner-30).
func TestAnAgentsHelmInstallWaitsForItsImpact(t *testing.T) {
	git := &countedGit{}
	was := client.Protocols["https"]
	client.InstallProtocol("https", githttp.NewClient(&http.Client{Transport: git}))
	t.Cleanup(func() { client.InstallProtocol("https", was) })
	simSrv := httptest.NewServer(sim.New(sim.Options{Nodes: 3, Pods: 20, Seed: 7}))
	t.Cleanup(simSrv.Close)
	var st *cards.Store
	repos := apps.NewRepos(apps.RepoOptions{})
	srv, ops, m, auditOut, local, store := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Watson = watson.New(watson.Options{Audit: o.Audit, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), CheckEvery: 50 * time.Millisecond, Repos: repos})
		st = cards.New(cards.Options{Audit: o.Audit, Logger: quietLog(), Cluster: func(id string) (cards.ClusterInfo, bool) {
			return cards.ClusterInfo{Name: "Here"}, id == clusters.LocalID
		}})
		o.Cards = st
	})
	t.Cleanup(st.Wait)
	local.restCfg = &rest.Config{Host: simSrv.URL}
	if err := m.SetLocal(context.Background(), clusters.Spec{Name: "Here", Env: clusters.EnvDevelopment, Mode: clusters.ModeWrite, Server: simSrv.URL, Auth: clusters.AuthInCluster, CA: clusters.CAPEM}, local, store); err != nil {
		t.Fatal(err)
	}
	const address = "https://git.unknown.example/x/y"
	id, err := st.Propose(context.Background(), cards.Proposal{Agent: "troubleshooter", Source: cards.Source{Kind: cards.SourceAlert, Label: "An alert"}, Cluster: clusters.LocalID, Title: "Install shop",
		Actions: []cards.Action{{Kind: cards.KindHelm, Args: map[string]any{"command": "helm install shop --git " + address + " --ref main -n web"}}}})
	if err != nil {
		t.Fatal(err)
	}
	base := srv.URL + "/api/v1/aiops/proposals/" + id
	waits := func(when string) {
		t.Helper()
		r, b := send(t, ops, http.MethodGet, base, "")
		var v proposalView
		if err := json.Unmarshal([]byte(b), &v); err != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", when, r.StatusCode, b)
		}
		if v.State != cards.Queued || !v.CanApprove || len(v.Plans) != 1 || v.Plans[0].Unfetched != address || v.Plans[0].Fingerprint != "" || v.Plans[0].Targets[0] != "release web/shop" {
			t.Fatalf("%s: %s", when, b)
		}
	}
	waits("proposed")
	if r, b := send(t, ops, http.MethodPost, base+"/approve", `{}`); r.StatusCode != http.StatusConflict || !strings.Contains(b, address) {
		t.Fatalf("approve: %d %s", r.StatusCode, b)
	}
	if r, b := send(t, ops, http.MethodPost, base+"/recheck", ""); r.StatusCode != http.StatusOK || !strings.Contains(b, "not worked out yet") {
		t.Fatalf("check again: %d %s", r.StatusCode, b)
	}
	viewer := signIn(t, srv, "viewer@corp.example")
	if r, b := send(t, viewer, http.MethodPost, base+"/impact", ""); r.StatusCode != http.StatusForbidden {
		t.Fatalf("a Viewer: %d %s", r.StatusCode, b)
	}
	waits("after them")
	if n := git.n.Load(); n != 0 {
		t.Fatalf("contacted %d times before anyone asked", n)
	}
	if r, b := send(t, ops, http.MethodPost, base+"/impact", ""); r.StatusCode != http.StatusConflict || !strings.Contains(b, "could not be worked out") || git.n.Load() == 0 {
		t.Fatalf("asked for: %d %s (contacted %d times)", r.StatusCode, b, git.n.Load())
	}
	waits("without a chart")
	if log := auditOut.String(); !strings.Contains(log, `"cards.impact"`) {
		t.Error("the audit log does not say the impact was asked for")
	}
}
