package api

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/apps/appstest"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/fleets"
	"github.com/ucesys/221b/server/internal/settings"
)

const copyOfGPU = `{"fleet":{"id":"ignored","name":"Cards","color":3,"desc":"the cards","labels":["gpu=yes"],"taints":["gpu=true:NoSchedule"],"deploy":"fleet=gpu"},"from":{"cluster":"local","fleet":"GPU"}}`

// A copy is a new fleet of the cluster it goes to, beside the ones there
// now, with what a fleet's definition has and nothing else: no ceiling, no
// variables, no limit of a run profile. Nothing changes on the cluster it
// comes from, and later changes of either leave the other as it is
// (owner-57).
func TestAFleetIsCopiedToAnotherCluster(t *testing.T) {
	e := newTwoClusters(t)
	ctx := context.Background()
	if err := e.store.SetProfile(ctx, automation.RunProfile{ID: "here", Name: "here", Kind: automation.ProfileSSH, Privilege: automation.PrivilegeElevated,
		Fleets: []automation.FleetRef{{Cluster: clusters.LocalID, Fleet: "gpu"}}}, false); err != nil {
		t.Fatal(err)
	}
	state := func(cluster string) string {
		t.Helper()
		vars, err := e.store.Variables(ctx, cluster)
		if err != nil {
			t.Fatal(err)
		}
		profiles, err := e.store.Profiles(ctx)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(map[string]any{"fleets": e.set.Current().Fleets[cluster], "variables": vars, "profiles": profiles})
		return string(b)
	}
	here, there := state(clusters.LocalID), e.set.Current().Fleets["dev"]
	code, b := e.send(t, http.MethodPost, "/clusters/dev/fleets/copy", copyOfGPU)
	var ans struct {
		Fleets []fleets.Fleet `json:"fleets"`
		Added  fleets.Fleet   `json:"added"`
	}
	if err := json.Unmarshal([]byte(b), &ans); err != nil || code != http.StatusOK {
		t.Fatalf("the copy: %d %s", code, b)
	}
	want := fleets.Fleet{ID: "cards", Name: "Cards", Color: 3, Desc: "the cards", Labels: []string{"gpu=yes"}, Taints: []string{"gpu=true:NoSchedule"}, Deploy: "fleet=gpu"}
	if got, _ := json.Marshal(ans.Added); string(got) != mustJSON(want) {
		t.Errorf("the copy is %s, want %s", got, mustJSON(want))
	}
	if got := mustJSON(e.set.Current().Fleets["dev"]); got != mustJSON(append(slices.Clone(there), want)) || got != mustJSON(ans.Fleets) {
		t.Errorf("dev's fleets are %s, and the answer %s", got, mustJSON(ans.Fleets))
	}
	if got := state(clusters.LocalID); got != here {
		t.Errorf("the copy changed the cluster it is of:\n%s\nwas\n%s", got, here)
	}
	vars, _ := e.store.Variables(ctx, "dev")
	if v := vars["cards"]; v.CeilingOrDefault() != automation.PrivilegeNobody || len(v.Values) != 0 || v.RebootMinutes != 0 {
		t.Errorf("the copy has %+v", v)
	}
	if !strings.Contains(e.audit.String(), `"action":"fleets.update"`) || !strings.Contains(e.audit.String(), `added the fleet \"Cards\" (cards), copied from the fleet \"GPU\" of cluster \"local\", as the person says`) {
		t.Errorf("the audit log does not say what it was copied from:\n%s", e.audit.String())
	}

	// A change of the copy, and of the one it is of, stays where it is made.
	if code, b := e.send(t, http.MethodPut, "/clusters/dev/fleets", `{"fleets":[{"id":"cards","name":"Cards","color":1,"labels":["a=b"],"taints":[]}]}`); code != http.StatusOK {
		t.Fatal(code, b)
	}
	if err := e.store.SetVariables(ctx, "dev", "cards", automation.FleetVariables{Ceiling: automation.PrivilegeElevated}); err != nil {
		t.Fatal(err)
	}
	if got := state(clusters.LocalID); got != here {
		t.Errorf("a change of the copy changed the fleet it is of:\n%s\nwas\n%s", got, here)
	}
	dev := state("dev")
	if code, b := e.send(t, http.MethodPut, "/fleets", `{"fleets":[]}`); code != http.StatusOK {
		t.Fatal(code, b)
	}
	if got := state("dev"); got != dev {
		t.Errorf("the removal of the fleet it is of changed the copy:\n%s\nwas\n%s", got, dev)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// What is refused: anyone but a SuperAdmin, a cluster that is not there, a
// copy to the fleet's own cluster, one that does not say what it is of,
// and the checks of every fleet: a name that a fleet there has is never
// replaced (owner-57). None of them changes a fleet. A connection that is
// read-only takes one, as it takes any save of its fleets: no node
// changes.
func TestACopyIsHeldToItsClustersRules(t *testing.T) {
	e := newTwoClusters(t)
	viewer := signIn(t, e.srv, "viewer@corp.example")
	all := func() string { return mustJSON(e.set.Current().Fleets) }
	was := all()
	if r, b := send(t, viewer, http.MethodPost, e.url+"/clusters/dev/fleets/copy", copyOfGPU); r.StatusCode != http.StatusForbidden {
		t.Errorf("a Viewer copied a fleet: %d %s", r.StatusCode, b)
	}
	replace := func(a, b string) string {
		t.Helper()
		if !strings.Contains(copyOfGPU, a) {
			t.Fatalf("the copy has no %s", a)
		}
		return strings.Replace(copyOfGPU, a, b, 1)
	}
	for name, c := range map[string]struct {
		path, body, want string
		code             int
	}{
		"no such cluster":       {"/clusters/nowhere", copyOfGPU, "no cluster", 404},
		"its own cluster":       {"", copyOfGPU, "another cluster than its own", 400},
		"nothing it is of":      {"/clusters/dev", replace(`"from":{"cluster":"local","fleet":"GPU"}`, `"from":{}`), "say which cluster", 400},
		"no fleet it is of":     {"/clusters/dev", replace(`,"fleet":"GPU"`, ``), "say which cluster", 400},
		"the same name":         {"/clusters/dev", replace(`"Cards"`, `"gpu"`), "Another fleet is already called", 400},
		"the same name, spaced": {"/clusters/dev", replace(`"Cards"`, `" GPU "`), "Another fleet is already called", 400},
		"no name":               {"/clusters/dev", replace(`"Cards"`, `" "`), "Give the fleet a name.", 400},
		"no requirement":        {"/clusters/dev", replace(`"labels":["gpu=yes"],"taints":["gpu=true:NoSchedule"]`, `"labels":[],"taints":[]`), "Pick at least one label or taint.", 400},
		"a ceiling":             {"/clusters/dev", replace(`"color":3`, `"ceiling":"full"`), "unknown field", 400},
		"variables":             {"/clusters/dev", replace(`"from"`, `"variables":{},"from"`), "unknown field", 400},
		"not json":              {"/clusters/dev", `copy it`, "", 400},
	} {
		if code, b := e.send(t, http.MethodPost, c.path+"/fleets/copy", c.body); code != c.code || !strings.Contains(b, c.want) {
			t.Errorf("%s: %d %s", name, code, b)
		}
	}
	if got := all(); got != was {
		t.Errorf("a refused copy changed the fleets:\n%s\nwas\n%s", got, was)
	}

	// A list, with the hosts picked there.
	e.readOnly(t, "dev")
	if code, b := e.send(t, http.MethodPost, "/clusters/dev/fleets/copy", `{"fleet":{"name":"List","color":0,"labels":[],"taints":[],"kind":"nodes","nodes":["cp-1"]},"from":{"cluster":"local","fleet":"GPU"}}`); code != http.StatusOK || !strings.Contains(b, `"nodes":["cp-1"]`) {
		t.Errorf("a list copied to a read-only connection: %d %s", code, b)
	}
}

// A copy takes up nothing that was left under its id by a fleet that was
// removed: a ceiling and variables, a change or a run that waits, a run
// profile's limit, an application. Where that cannot be known, its id is
// one nothing can name (owner-57).
func TestACopyTakesUpNothingLeftThere(t *testing.T) {
	e := newTwoClusters(t)
	ctx := context.Background()
	who := automation.Who{Name: "Ann", User: "ann"}
	appStore := appstest.Store(t)
	e.opts.Apps = appStore
	for _, err := range []error{
		e.store.SetVariables(ctx, "dev", "cards", automation.FleetVariables{Ceiling: automation.PrivilegeElevated}),
		e.store.SetProfile(ctx, automation.RunProfile{ID: "p", Name: "p", Kind: automation.ProfileSSH, Privilege: automation.PrivilegeElevated,
			Fleets: []automation.FleetRef{{Cluster: "dev", Fleet: "cards-2"}, {Cluster: clusters.LocalID, Fleet: "cards-6"}}}, false),
		func() error {
			_, err := e.store.NewChange(ctx, automation.VariableChange{Cluster: "dev", Fleet: "cards-3", By: who, State: automation.ChangeWaiting, After: automation.FleetVariables{Ceiling: automation.PrivilegeElevated}})
			return err
		}(),
		func() error {
			_, err := e.store.NewWaitingRun(ctx, automation.WaitingRun{Cluster: "dev", Fleet: "cards-4", Script: "fix", Version: 1, By: who})
			return err
		}(),
		appStore.Save(ctx, apps.Record{Cluster: "dev", Namespace: "web", Name: "shop", Fleet: "cards-5"}, nil),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	added := func() string {
		t.Helper()
		_, f, err := e.set.AddFleet(ctx, "dev", fleets.Fleet{Name: "Cards", Labels: []string{"gpu=yes"}}, (&Server{opts: *e.opts}).copyID(ctx, "dev"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.set.UpdateFleets(ctx, "dev", nil); err != nil {
			t.Fatal(err)
		}
		return f.ID
	}
	// cards-6 is in the limit of another cluster's fleet.
	if id := added(); id != "cards-6" {
		t.Errorf("the copy's id is %s", id)
	}
	e.opts.AutomationStore = nil
	if a, b := added(), added(); !regexp.MustCompile(`^cards-[a-z2-7]{10}$`).MatchString(a) || a == b {
		t.Errorf("with Automation off the copies' ids are %s and %s", a, b)
	}
}

// Copies and saves at once lose none of each other's fleets, and two
// copies of one name are one (owner-57).
func TestACopyKeepsTheFleetsSavedMeanwhile(t *testing.T) {
	e := newTwoClusters(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	ok := make(chan string, 20)
	for _, name := range []string{"a", "b", "c", "d", "same", "same", "same"} {
		wg.Go(func() {
			r, _ := send(t, e.ops, http.MethodPost, e.url+"/clusters/dev/fleets/copy", `{"fleet":{"name":"`+name+`","labels":["x=`+name+`"],"taints":[]},"from":{"cluster":"local","fleet":"GPU"}}`)
			if r.StatusCode == http.StatusOK {
				ok <- name
			}
		})
	}
	wg.Wait()
	close(ok)
	var copied, got []string
	for name := range ok {
		copied = append(copied, name)
	}
	for _, f := range settings.NewService(ctx, e.kept, settings.Default, quietLog(), nil).Current().Fleets["dev"] {
		got = append(got, f.Name)
	}
	slices.Sort(copied)
	slices.Sort(got)
	if want := []string{"GPU", "a", "b", "c", "d", "same"}; !slices.Equal(got, want) || !slices.Equal(copied, want[1:]) {
		t.Errorf("dev's fleets are %q, of the copies %q", got, copied)
	}
}
