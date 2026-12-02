package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/sessions"
	"github.com/ucesys/221b/server/internal/settings"
	"github.com/ucesys/221b/server/internal/sim"
	tb "github.com/ucesys/221b/server/internal/toolbox"
	"github.com/ucesys/221b/server/internal/watson"
)

// settingsIn keeps the settings in a document of a database.
type settingsIn struct{ kv.Backend }

func (s settingsIn) Kind() string { return "database" }
func (s settingsIn) Load(ctx context.Context) ([]byte, string, error) {
	b, v, err := s.LoadKey(ctx, settings.SettingsKey)
	if errors.Is(err, kv.ErrNotFound) {
		err = settings.ErrNotFound
	}
	return b, v, err
}
func (s settingsIn) Save(ctx context.Context, b []byte, version string) (string, error) {
	next, err := s.SaveKey(ctx, settings.SettingsKey, b, version)
	if errors.Is(err, kv.ErrConflict) {
		err = settings.ErrConflict
	}
	return next, err
}

// twoClusters is a console whose records are in a database, with this
// cluster (n1, n2) and the cluster dev (a simulator, its nodes cp-1…),
// where every node is paired. Each has a fleet gpu: a list.
type twoClusters struct {
	url   string
	srv   *httptest.Server
	ops   *http.Client
	m     *clusters.Manager
	audit *lockedBuffer
	opts  *Options
	kept  settingsIn
	store *automation.Store
	exec  *factsExec
	set   *settings.Service
}

func newTwoClusters(t *testing.T) twoClusters {
	t.Helper()
	ctx := context.Background()
	// Closed after the console, whose watches it would wait for.
	other := httptest.NewServer(sim.New(sim.Options{Nodes: 3, Pods: 20, Seed: 7}))
	t.Cleanup(other.Close)
	d := dbtest.Open(t)
	e := twoClusters{exec: &factsExec{}}
	e.store = automation.NewStore(&kv.Keyed{Keys: map[string]kv.Backend{
		automation.ProfilesKey: automation.NewProfilesPG(d), automation.VariablesKey: automation.NewVariablesPG(d)}, Rest: &kv.Memory{}}, nil)
	ssh := &pairedSSH{}
	ssh.pair("n1", "n2", "cp-1")
	quiet := quietLog()
	srv, ops, m, auditOut, local, store := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		cfg := tb.Default()
		cfg.SSH.Enabled = true
		e.kept = settingsIn{settings.NewPG(d)}
		e.set = settings.NewService(ctx, e.kept, settings.Default, quiet, nil)
		o.Settings = e.set
		o.Watson = watson.New(watson.Options{Audit: o.Audit, Logger: quiet})
		o.Automation, o.AutomationStore = automation.NewEngine(automation.Options{Store: e.store, Exec: e.exec}), e.store
		o.Sessions = sessions.New(sessions.Options{Config: cfg, Audit: o.Audit, Logger: quiet})
		o.SSH = ssh
		e.opts = o
	})
	e.srv, e.m, e.audit = srv, m, auditOut
	e.url, e.ops = srv.URL+"/api/v1", ops
	local.restCfg = &rest.Config{Host: other.URL}
	if err := m.SetLocal(ctx, clusters.Spec{Name: "Here", Env: clusters.EnvOther, Mode: clusters.ModeWrite}, local, store); err != nil {
		t.Fatal(err)
	}
	draft, _ := json.Marshal(map[string]any{"name": "dev", "env": "development", "server": other.URL, "ca": "system", "auth": "token", "mode": "write", "token": saToken(time.Now().Add(48 * time.Hour))})
	if r, b := e.send(t, http.MethodPost, "/clusters", string(draft)); r != http.StatusCreated {
		t.Fatalf("adding dev: %d %s", r, b)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if _, b := e.send(t, http.MethodGet, "/clusters/dev/snapshot", ""); strings.Contains(b, `"synced":true`) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("dev is not read")
		}
	}
	for base, node := range map[string]string{"": "n1", "/clusters/dev": "cp-1"} {
		if r, b := e.send(t, http.MethodPut, base+"/fleets", `{"fleets":[{"id":"gpu","name":"GPU","color":1,"labels":[],"taints":[],"kind":"nodes","nodes":["`+node+`"]}]}`); r != http.StatusOK {
			t.Fatalf("the fleet of %s: %d %s", node, r, b)
		}
	}
	for _, cluster := range []string{clusters.LocalID, "dev"} {
		if err := e.store.SetVariables(ctx, cluster, "gpu", automation.FleetVariables{Ceiling: automation.PrivilegeElevated, Values: map[string]string{"WHERE": cluster}}); err != nil {
			t.Fatal(err)
		}
		if err := e.store.SetVariables(ctx, cluster, "_all", automation.FleetVariables{Ceiling: automation.PrivilegeElevated}); err != nil {
			t.Fatal(err)
		}
	}
	approved(t, e.store, "fix", "#!/bin/sh\n# 221b:describe x\n# 221b:privilege elevated\necho hi\n")
	return e
}

func (e twoClusters) send(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	r, b := send(t, e.ops, method, e.url+path, body)
	return r.StatusCode, b
}

// readOnly makes a connection one that changes nothing.
func (e twoClusters) readOnly(t *testing.T, cluster string) {
	t.Helper()
	sum, _ := e.m.Summary(cluster)
	draft, _ := json.Marshal(map[string]any{"name": sum.Name, "env": sum.Env, "server": sum.Server, "ca": "system", "auth": "token", "mode": "read", "rowVersion": sum.EditVersion})
	if code, b := e.send(t, http.MethodPut, "/clusters/"+cluster, string(draft)); code != http.StatusOK {
		t.Fatalf("making %s read-only: %d %s", cluster, code, b)
	}
}

// run starts the script on a cluster's fleet with the profile root.
func (e twoClusters) run(t *testing.T, base, fleet string) (int, string) {
	t.Helper()
	return e.send(t, http.MethodPost, base+"/automation/runs", `{"script":"fix","version":1,"fleet":"`+fleet+`","config":"root","rollout":{"mode":"all"}}`)
}

const rootProfile = `"name":"root","kind":"ssh","privilege":"full"`

// A profile limited to one cluster's fleet runs on that fleet alone, also
// where another cluster has a fleet of the same id; when the fleet or the
// cluster is removed, it reaches nothing, and the page still has what the
// limit names (owner-56).
func TestAProfilesLimitIsOfOneClustersFleet(t *testing.T) {
	e := newTwoClusters(t)
	if code, b := e.send(t, http.MethodPut, "/automation/run-profiles/root", `{`+rootProfile+`,"limited":true,"fleets":[{"cluster":"dev","fleet":"gpu"}]}`); code != http.StatusOK {
		t.Fatalf("saving the profile: %d %s", code, b)
	}
	refused := func(when, base, fleet string) {
		t.Helper()
		if code, b := e.run(t, base, fleet); code != http.StatusBadRequest || !strings.Contains(b, "gpu of dev") {
			t.Errorf("%s, a run on %s of %q: %d %s", when, fleet, base, code, b)
		}
	}
	refused("limited to dev's", "", "gpu")
	refused("limited to dev's", "", "_all")
	refused("limited to dev's", "/clusters/dev", "_all")
	if got := e.exec.all(); len(got) != 0 {
		t.Fatalf("it ran: %v", got)
	}
	if code, b := e.run(t, "/clusters/dev", "gpu"); code != http.StatusOK {
		t.Fatalf("a run on dev's fleet: %d %s", code, b)
	}

	// dev's fleet is removed: the limit still names it, and saving the
	// profile with it is not refused.
	if code, b := e.send(t, http.MethodPut, "/clusters/dev/fleets", `{"fleets":[]}`); code != http.StatusOK {
		t.Fatal(code, b)
	}
	refused("dev's fleet removed", "", "gpu")
	if code, b := e.send(t, http.MethodPut, "/automation/run-profiles/root", `{`+rootProfile+`,"desc":"of dev","limited":true,"fleets":[{"cluster":"dev","fleet":"gpu"}]}`); code != http.StatusOK {
		t.Errorf("saving the profile with the removed fleet: %d %s", code, b)
	}
	if code, b := e.send(t, http.MethodDelete, "/clusters/dev", ""); code != http.StatusOK {
		t.Fatal(code, b)
	}
	refused("dev removed", "", "gpu")
	refused("dev removed", "", "_all")
	_, b := e.send(t, http.MethodGet, "/automation/run-profiles", "")
	var page struct {
		Profiles []automation.RunProfile `json:"profiles"`
		Clusters []profileCluster        `json:"clusters"`
	}
	if err := json.Unmarshal([]byte(b), &page); err != nil {
		t.Fatal(err)
	}
	root := page.Profiles[len(page.Profiles)-1]
	if root.ID != "root" || root.Desc != "of dev" || !root.Limited || !reflect.DeepEqual(root.Fleets, []automation.FleetRef{{Cluster: "dev", Fleet: "gpu"}}) {
		t.Errorf("the page's profile: %+v", root)
	}
	if want := []profileCluster{{ID: "local", Name: "Here", Fleets: []profileFleet{{ID: "gpu", Name: "GPU"}}}}; !reflect.DeepEqual(page.Clusters, want) {
		t.Errorf("the page's clusters: %+v", page.Clusters)
	}
}

// A save says whether the profile is limited, and lifts a limit only when
// it says so too (owner-56): a page of the release before, which leaves
// the list out for every fleet, and one opened before the profile was
// limited, change nothing.
func TestAProfilesLimitIsLiftedOnlyOnPurpose(t *testing.T) {
	e := newTwoClusters(t)
	ctx := context.Background()
	put := func(body string) (int, string) {
		t.Helper()
		return e.send(t, http.MethodPut, "/automation/run-profiles/root", `{`+rootProfile+body+`}`)
	}
	limit := func() string {
		t.Helper()
		p, ok, err := e.store.Profile(ctx, "root")
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return "none"
		}
		return p.Limit()
	}
	// The saves of the page of before and broken ones, on no profile and on
	// a limited one.
	try := func() {
		t.Helper()
		was := limit()
		for _, c := range []struct {
			body, want string
			code       int
		}{
			{``, "Reload it", 400},
			{`,"fleets":[]`, "Reload it", 400},
			{`,"fleets":["gpu"]`, "Reload it", 400},
			{`,"fleets":null,"lift":true`, "Reload it", 400},
			{`,"limited":null`, "Reload it", 400},
			{`,"limited":true`, "Pick at least one fleet", 400},
			{`,"limited":true,"fleets":[]`, "Pick at least one fleet", 400},
			{`,"limited":true,"fleets":["gpu"]`, "no fleet", 400},
			{`,"limited":true,"fleets":[{"cluster":"","fleet":"gpu"}]`, "no fleet", 400},
			{`,"limited":true,"fleets":[{"cluster":"local","fleet":"_all"}]`, "no fleet", 400},
			{`,"limited":true,"fleets":[{"cluster":"local","fleet":"web"}]`, "no fleet", 400},
			{`,"limited":true,"fleets":[{"cluster":"nowhere","fleet":"gpu"}]`, "no fleet", 400},
			{`,"limited":false,"fleets":[{"cluster":"local","fleet":"gpu"}]`, "is limited to them", 400},
			{`,"limited":false,"lift":true,"fleets":[{"cluster":"local","fleet":"gpu"}]`, "is limited to them", 400},
		} {
			if code, b := put(c.body); code != c.code || !strings.Contains(b, c.want) {
				t.Errorf("with the limit %q, %s: %d %s", was, c.body, code, b)
			}
		}
		if got := limit(); got != was {
			t.Errorf("the limit was %q and is %q", was, got)
		}
	}
	try()
	if code, b := put(`,"limited":false`); code != http.StatusOK || limit() != "every fleet" {
		t.Fatalf("a new profile of every fleet: %d %s", code, b)
	}
	if code, b := put(`,"limited":true,"fleets":[{"cluster":"local","fleet":"gpu"},{"cluster":"dev","fleet":"gpu"}]`); code != http.StatusOK || limit() != "gpu of dev, gpu of local" {
		t.Fatalf("limiting it: %d %s", code, b)
	}
	try()
	if code, b := put(`,"limited":false`); code != http.StatusConflict || !strings.Contains(b, "gpu of dev, gpu of local") || limit() != "gpu of dev, gpu of local" {
		t.Errorf("a save of a page opened before it was limited: %d %s; the limit is %s", code, b, limit())
	}
	if code, b := put(`,"limited":false,"lift":true`); code != http.StatusOK || limit() != "every fleet" {
		t.Errorf("lifting it: %d %s", code, b)
	}
}

// Two clusters with a fleet of one name: a change of one fleet, its
// removal, its variables, its ceiling and its hosts never touch the other,
// nor a profile's limit to the other (owner-56).
func TestAFleetOfOneClusterNeverTouchesAnothers(t *testing.T) {
	e := newTwoClusters(t)
	ctx := context.Background()
	if err := e.store.SetProfile(ctx, automation.RunProfile{ID: "here", Name: "here", Kind: automation.ProfileSSH, Privilege: automation.PrivilegeElevated,
		Fleets: []automation.FleetRef{{Cluster: clusters.LocalID, Fleet: "gpu"}}}, false); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		vars, err := e.store.Variables(ctx, clusters.LocalID)
		if err != nil {
			t.Fatal(err)
		}
		p, _, err := e.store.Profile(ctx, "here")
		if err != nil {
			t.Fatal(err)
		}
		// As another replica reads them.
		b, _ := json.Marshal(map[string]any{"fleets": e.set.Current().Fleets[clusters.LocalID], "variables": vars, "profile": p})
		return string(b)
	}
	want := state()
	for _, part := range []string{`"nodes":["n1"]`, `"WHERE":"local"`, `"ceiling":"full"`, `"cluster":"local"`} {
		if !strings.Contains(want, part) {
			t.Fatalf("the state has no %s: %s", part, want)
		}
	}
	for _, c := range []struct {
		what, fleets string
		vars         *automation.FleetVariables
	}{
		{what: "another list, name and color, with a host of the same name", fleets: `{"id":"gpu","name":"Cards","color":4,"desc":"x","labels":[],"taints":[],"kind":"nodes","nodes":["n1","cp-1"]}`},
		{what: "its variables and ceiling", vars: &automation.FleetVariables{Values: map[string]string{"WHERE": "elsewhere", "MORE": "1"}, Ceiling: automation.PrivilegeNobody, Nodes: map[string]map[string]string{"n1": {"WHERE": "node"}}}},
		{what: "its ceiling unset", vars: &automation.FleetVariables{}},
		{what: "labels for the list", fleets: `{"id":"gpu","name":"GPU","color":1,"labels":["gpu=yes"],"taints":[]}`},
		{what: "its removal", fleets: ``},
	} {
		if c.vars != nil {
			if err := e.store.SetVariables(ctx, "dev", "gpu", *c.vars); err != nil {
				t.Fatalf("%s: %v", c.what, err)
			}
		} else if code, b := e.send(t, http.MethodPut, "/clusters/dev/fleets", `{"fleets":[`+c.fleets+`]}`); code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.what, code, b)
		}
		if got := state(); got != want {
			t.Errorf("%s of dev's fleet changed this cluster's:\n%s\nwas\n%s", c.what, got, want)
		}
	}
	// The removal took dev's, and not the hosts of this one.
	if list := e.set.Current().Fleets["dev"]; len(list) != 0 {
		t.Errorf("dev's fleets: %+v", list)
	}
}

// A backup of before owner-56 names a limit's fleets by their ids alone,
// and none for every fleet. Each fleet is of the clusters that had it in
// the backup; one none had reaches nothing, which the restore says; and no
// restore lifts a limit there is here (owner-56).
func TestARestoreLiftsNoLimit(t *testing.T) {
	ctx := context.Background()
	const before = `"automation":{"runProfiles":[
		{"id":"gpus","name":"gpus","kind":"ssh","privilege":"full","fleets":["gpu"]},
		{"id":"lost","name":"lost","kind":"ssh","privilege":"full","fleets":["gone"]},
		{"id":"mine","name":"mine","kind":"ssh","privilege":"full"},
		{"id":"none","name":"none","kind":"ssh","privilege":"full"},
		{"id":"open","name":"open","kind":"ssh","privilege":"full"}]}`
	fleet := func(id string) string {
		return `{"id":"` + id + `","name":"` + id + `","color":0,"labels":["a=b"],"taints":[]}`
	}
	withSettings := `"settings":{"refreshSeconds":5,"fleets":{"local":[` + fleet("gpu") + `],"old":[` + fleet("web") + `,` + fleet("gpu") + `]}},` + before
	for name, c := range map[string]struct {
		parts, file string
		want        map[string]string
		notes       []string
	}{
		"with the settings": {"settings,automation", withSettings,
			map[string]string{"gpus": "gpu of local, gpu of old", "lost": "gone (of no cluster)", "mine": "gpu of local", "none": "no fleet", "open": "every fleet"},
			[]string{`lost: its limit names the fleet "gone"`, "mine: it reaches every fleet in this backup", "none: it reaches every fleet in this backup"}},
		"automation alone, of a file with the settings": {"automation", withSettings,
			map[string]string{"gpus": "gpu of local, gpu of old", "lost": "gone (of no cluster)", "mine": "gpu of local", "none": "no fleet", "open": "every fleet"}, nil},
		// dev has a fleet gpu here, and is not known to have had it there.
		"of a file with no settings": {"automation", before,
			map[string]string{"gpus": "gpu (of no cluster)", "lost": "gone (of no cluster)", "mine": "gpu of local", "none": "no fleet", "open": "every fleet"},
			[]string{`gpus: its limit names the fleet "gpu"`}},
	} {
		t.Run(name, func(t *testing.T) {
			var st *automation.Store
			srv, ops, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
				kept := &kv.Keyed{Keys: map[string]kv.Backend{automation.ProfilesKey: automation.NewProfilesPG(dbtest.Open(t))}, Rest: &kv.Memory{}}
				st = automation.NewStore(kept, nil)
				o.Automation, o.AutomationStore = automation.NewEngine(automation.Options{Store: st, Exec: noExec{}}), st
			})
			for id, fleets := range map[string][]automation.FleetRef{"mine": {{Cluster: "local", Fleet: "gpu"}}, "none": nil} {
				if err := st.SetProfile(ctx, automation.RunProfile{ID: id, Name: id, Kind: automation.ProfileSSH, Privilege: automation.PrivilegeElevated, Limited: true, Fleets: fleets}, false); err != nil {
					t.Fatal(err)
				}
			}
			restore := func(file, parts string) restoreReport {
				t.Helper()
				picked := map[string]bool{}
				for _, p := range strings.Split(parts, ",") {
					picked[p] = true
				}
				p, _ := json.Marshal(picked)
				r, b := send(t, ops, http.MethodPost, srv.URL+"/api/v1/admin/restore", `{"backup":`+file+`,"parts":`+string(p)+`}`)
				var rep restoreReport
				if err := json.Unmarshal([]byte(b), &rep); err != nil || r.StatusCode != http.StatusOK {
					t.Fatalf("the restore: %d %s", r.StatusCode, b)
				}
				return rep
			}
			limits := func() map[string]string {
				t.Helper()
				list, err := st.Profiles(ctx)
				if err != nil {
					t.Fatal(err)
				}
				out := map[string]string{}
				for _, p := range list {
					if !p.Builtin {
						out[p.ID] = p.Limit()
					}
				}
				return out
			}
			rep := restore(`{"format":"221b-backup/1","version":"0.13.2","taken":"2026-11-20T10:00:00Z","by":"ops",`+c.file+`}`, c.parts)
			if got := limits(); !reflect.DeepEqual(got, c.want) {
				t.Errorf("the limits are\n%v\nwant\n%v", got, c.want)
			}
			notes := strings.Join(rep.Notes, "\n")
			for _, n := range c.notes {
				if !strings.Contains(notes, n) {
					t.Errorf("the restore does not say %q:\n%s", n, notes)
				}
			}

			// A backup of now has the limits whole: restored over profiles
			// that are gone, they are as they were, one with no fleet too. A
			// fleet of no cluster is not given one that was made since.
			if r, b := send(t, ops, http.MethodPut, srv.URL+"/api/v1/fleets", `{"fleets":[`+fleet("gpu")+`,`+fleet("gone")+`]}`); r.StatusCode != http.StatusOK {
				t.Fatalf("the fleets: %d %s", r.StatusCode, b)
			}
			_, body := send(t, ops, http.MethodGet, srv.URL+"/api/v1/admin/backup", "")
			now := unzip(t, body)
			for id := range c.want {
				if err := st.DeleteProfile(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			restore(now, "automation")
			if got := limits(); !reflect.DeepEqual(got, c.want) {
				t.Errorf("after a backup of now was restored, the limits are\n%v\nwant\n%v", got, c.want)
			}
		})
	}
}

// A SuperAdmin's browser is told whether Automation is part of the
// console, for the page of its run profiles; nobody else's is (owner-56).
func TestAutomationIsToldToSuperAdmins(t *testing.T) {
	for _, c := range []struct {
		who  string
		on   bool
		told bool
	}{{"ops@corp.example", true, true}, {"ops@corp.example", false, false}, {"viewer@corp.example", true, false}} {
		srv, client, _, _, _, _ := multiSetupWith(t, c.who, nil, func(o *Options) {
			svc, err := auth.New(auth.Config{Mode: auth.ModeLocal, Automation: c.on, Admins: []string{"ops@corp.example"}, SessionIdle: time.Hour, SessionMax: time.Hour,
				Local: []auth.LocalUser{{Email: c.who, PasswordHash: testHash()}}}, nil, o.Audit, nil)
			if err != nil {
				t.Fatal(err)
			}
			o.Auth = svc
		})
		_, b := send(t, client, http.MethodGet, srv.URL+"/api/v1/me", "")
		var me auth.Me
		if err := json.Unmarshal([]byte(b), &me); err != nil || me.Automation != c.told {
			t.Errorf("%s, with Automation %v: %v %s", c.who, c.on, err, b)
		}
	}
}
