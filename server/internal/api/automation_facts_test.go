package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/sessions"
	tb "github.com/ucesys/221b/server/internal/toolbox"
)

// What a node's drawer says of its facts (owner-44): whether the node is
// paired and may be read, and when the job Node facts reads it. Turning
// the job on is a SuperAdmin's, whoever may edit jobs; another page of the
// facts (no node named) is as before, and nothing is contacted.
func TestTheFactsSayWhoIsPairedAndWhenTheJobRuns(t *testing.T) {
	ctx := context.Background()
	ca := nodessh.NewCA(nil)
	if err := ca.Load(ctx); err != nil {
		t.Fatal(err)
	}
	pairings := nodessh.NewPairings(&kv.Memory{})
	for node, finger := range map[string]string{"n1": ca.Fingerprint(), "n2": "SHA256:another"} {
		if err := pairings.Set(ctx, nodessh.Pairing{Cluster: "local", Node: node, LoginUser: "root", Port: 22, CAFinger: finger}); err != nil {
			t.Fatal(err)
		}
	}
	svc := nodessh.New(nodessh.Options{CA: ca, Pairings: pairings, Hosts: nodessh.NewHosts(&kv.Memory{})})
	if _, err := svc.AddHost(ctx, nodessh.Host{Cluster: "local", Name: "box", Address: "10.0.0.9", Port: 22, LoginUser: "root"}, "Pat"); err != nil {
		t.Fatal(err)
	}
	st := automation.NewStore(&kv.Memory{}, nil)
	eng := automation.NewEngine(automation.Options{Store: st, Exec: noExec{}})
	kinds := jobs.NewRegistry()
	kinds.Register(automation.FactsJob{Engine: eng, Targets: func(context.Context, string) ([]automation.FactsTarget, error) { return nil, nil }}.Kind())
	js := jobs.New(jobs.Options{Kinds: kinds, Logger: slog.New(slog.DiscardHandler),
		Clusters: func() []jobs.Cluster { return []jobs.Cluster{{ID: "local"}, {ID: "edge"}} }})
	t.Cleanup(js.Stop)
	var cfg tb.Config
	get := func(t *testing.T, c *http.Client, url string) (int, factsAnswer) {
		t.Helper()
		r, err := c.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var a factsAnswer
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &a)
		return r.StatusCode, a
	}
	setup := func(t *testing.T, who string) (string, *http.Client) {
		srv, c, _, _, _, _ := multiSetupWith(t, who, nil, func(o *Options) {
			o.Automation, o.AutomationStore, o.Jobs = eng, st, js
			o.SSH, o.Hosts = svc, svc
			o.Sessions = sessions.New(sessions.Options{Config: cfg, Logger: slog.New(slog.DiscardHandler)})
		})
		return srv.URL, c
	}
	cfg = tb.Default()
	cfg.SSH.Enabled = true
	url, c := setup(t, "ops@corp.example")
	facts := url + "/api/v1/automation/facts"
	for node, want := range map[string]factsSSH{
		"n1":   {Paired: true},
		"n2":   {Paired: true, Why: "paired with another authority: pair it again"},
		"n3":   {Why: "not paired for SSH: pair it from its Tools menu"},
		"box":  {Host: true, Why: "a host not paired yet: pair it from the Nodes tab"},
		"none": {Why: "not paired for SSH: pair it from its Tools menu"},
	} {
		if code, a := get(t, c, facts+"?node="+node); code != http.StatusOK || a.SSH == nil || *a.SSH != want || a.Job == nil || a.Job.On || !a.Job.Covers || !a.Job.Next.IsZero() {
			t.Errorf("%s: %d %+v %+v", node, code, a.SSH, a.Job)
		}
	}
	if code, a := get(t, c, facts); code != http.StatusOK || a.SSH != nil || len(a.Keys) == 0 {
		t.Errorf("no node named: %d %+v", code, a)
	}
	yes := true
	if _, err := js.Update(ctx, automation.KindFacts, jobs.Change{On: &yes, Clusters: &[]string{"edge"}}, jobs.Person{Name: "Ada", SuperAdmin: true}); err != nil {
		t.Fatal(err)
	}
	if _, a := get(t, c, facts+"?node=n1"); a.Job == nil || !a.Job.On || a.Job.Covers || !a.Job.Next.After(time.Now()) {
		t.Errorf("on, for another cluster: %+v", a.Job)
	}
	// The job's route takes the session's role, not a claim: ops is a
	// SuperAdmin; a Viewer named as a job editor pauses it and no more.
	if _, err := js.SaveSettings(ctx, jobs.Settings{Editors: []string{"viewer"}}, jobs.Person{Name: "Ada"}); err != nil {
		t.Fatal(err)
	}
	if r, b := send(t, c, http.MethodPut, url+"/api/v1/jobs/node-facts", `{"clusters":[]}`); r.StatusCode != http.StatusOK {
		t.Errorf("a SuperAdmin: %d %s", r.StatusCode, b)
	}
	// SSH off here: it says so, whoever is paired.
	cfg.SSH.Enabled = false
	url, c = setup(t, "ops@corp.example")
	if code, a := get(t, c, url+"/api/v1/automation/facts?node=n1"); code != http.StatusOK || a.SSH == nil || a.SSH.Paired || a.SSH.Off != "Automation runs over SSH, which is off on this console (toolbox.ssh.enabled)." {
		t.Errorf("SSH off: %d %+v", code, a.SSH)
	}
	url, c = setup(t, "viewer@corp.example")
	if code, _ := get(t, c, url+"/api/v1/automation/facts?node=n1"); code != http.StatusForbidden {
		t.Errorf("a Viewer reads the facts: %d", code)
	}
}
