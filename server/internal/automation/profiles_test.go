package automation

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kv"
)

// A profile limited to one cluster's fleet reaches that cluster's alone,
// whatever other cluster has a fleet of the same id, and a limited profile
// with no fleet, or with one of no cluster, reaches nothing (owner-56).
func TestALimitIsOfOneClustersFleet(t *testing.T) {
	profile := func(limited bool, fleets ...FleetRef) RunProfile {
		return RunProfile{ID: "p", Name: "p", Kind: ProfileSSH, Privilege: PrivilegeElevated, Limited: limited, Fleets: fleets}
	}
	for name, c := range map[string]struct {
		p    RunProfile
		want []string
	}{
		"every fleet":                {profile(false), []string{"prod/gpu", "staging/gpu", "prod/web", "prod/_all", "prod/_cluster", "new/gpu"}},
		"one cluster's fleet":        {profile(true, FleetRef{"prod", "gpu"}), []string{"prod/gpu"}},
		"fleets, limited not said":   {profile(false, FleetRef{"prod", "gpu"}), []string{"prod/gpu"}},
		"limited, and no fleet":      {profile(true), nil},
		"limited, an empty list":     {profile(true, []FleetRef{}...), nil},
		"a fleet of no cluster":      {profile(true, FleetRef{"", "gpu"}), nil},
		"all nodes is not a fleet":   {profile(true, FleetRef{"prod", "_all"}, FleetRef{"", "_all"}), nil},
		"the cluster is not a fleet": {profile(true, FleetRef{"prod", "_cluster"}), nil},
	} {
		var got []string
		for _, at := range []string{"prod/gpu", "staging/gpu", "prod/web", "prod/_all", "prod/_cluster", "new/gpu", "/gpu", "/_all"} {
			cluster, fleet, _ := strings.Cut(at, "/")
			if c.p.Reaches(cluster, fleet) && cluster != "" {
				got = append(got, at)
			} else if c.p.Reaches(cluster, fleet) && !c.p.EveryFleet() {
				t.Errorf("%s reaches %q of no cluster", name, fleet)
			}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s reaches %q, want %q", name, got, c.want)
		}
	}

	// A run asks of its own cluster.
	list := append(builtinProfiles(), profile(true, FleetRef{"prod", "gpu"}))
	full, elevated := Header{Privilege: PrivilegeElevated}, FleetVariables{Ceiling: PrivilegeElevated}
	if _, err := ForRun(list, "p", full, false, "prod", "gpu", elevated); err != nil {
		t.Error(err)
	}
	for _, at := range [][2]string{{"staging", "gpu"}, {"", "gpu"}, {"prod", "web"}, {"prod", "_all"}} {
		if _, err := ForRun(list, "p", full, false, at[0], at[1], elevated); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "gpu of prod") {
			t.Errorf("a run on %v: %v", at, err)
		}
	}
}

// What a backup of before owner-56 says of a profile is read without
// losing its limit: fleets by their ids alone are fleets of no cluster,
// and Carry gives them the clusters that have them.
func TestALimitOfBeforeIsReadAndCarried(t *testing.T) {
	var list []RunProfile
	if err := json.Unmarshal([]byte(`[{"id":"gpus","name":"gpus","kind":"ssh","privilege":"full","fleets":["gpu","gone"]},
		{"id":"any","name":"any","kind":"ssh","privilege":"full"},
		{"id":"new","name":"new","kind":"ssh","privilege":"full","limited":true,"fleets":[{"cluster":"prod","fleet":"web"}]},
		{"id":"none","name":"none","kind":"ssh","privilege":"full","limited":true}]`), &list); err != nil {
		t.Fatal(err)
	}
	if list[0].EveryFleet() || list[0].Reaches("prod", "gpu") || !list[1].EveryFleet() || !list[2].Reaches("prod", "web") || list[3].EveryFleet() {
		t.Fatalf("read as %+v", list)
	}
	with := func(fleet string) []string {
		return map[string][]string{"gpu": {"staging", "prod"}, "web": {"staging"}}[fleet]
	}
	var left []string
	for i := range list {
		left = append(left, list[i].Carry(with)...)
	}
	if !slices.Equal(left, []string{"gone"}) {
		t.Errorf("no cluster has %q", left)
	}
	for i, want := range []string{"gone (of no cluster), gpu of prod, gpu of staging", "every fleet", "web of prod", "no fleet"} {
		if got := list[i].Limit(); got != want || list[i].Limited != (want != "every fleet") {
			t.Errorf("%s is carried as %s (limited %v), want %s", list[i].ID, got, list[i].Limited, want)
		}
	}
	for _, bad := range []string{`{"cluster":"prod","fleet":"web","all":true}`, `7`, `["web"]`} {
		var f FleetRef
		if err := json.Unmarshal([]byte(bad), &f); err == nil {
			t.Errorf("%s is read as %+v", bad, f)
		}
	}
}

// Neither store lifts a limit on a save that does not say so, nor on a
// restore (owner-56): the documents', whose profiles may be of before, and
// the database's.
func TestNoSaveLiftsALimitUnsaid(t *testing.T) {
	ctx := context.Background()
	documents := &kv.Memory{}
	if _, err := documents.SaveKey(ctx, ProfilesKey, []byte(`[{"id":"p","name":"p","kind":"ssh","privilege":"full","fleets":["gpu"]}]`), ""); err != nil {
		t.Fatal(err)
	}
	inDatabase := NewProfilesPG(dbtest.Open(t))
	if _, err := inDatabase.SaveKey(ctx, ProfilesKey, []byte(`[{"id":"p","name":"p","kind":"ssh","privilege":"full","fleets":["gpu"]}]`), ""); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string]kv.Backend{"documents": documents, "database": inDatabase} {
		t.Run(name, func(t *testing.T) {
			st := NewStore(b, nil)
			limit := func() string {
				t.Helper()
				p, ok, err := st.Profile(ctx, "p")
				if err != nil || !ok {
					t.Fatal(ok, err)
				}
				return p.Limit()
			}
			if got := limit(); got != "gpu (of no cluster)" {
				t.Fatalf("a limit of before is read as %s", got)
			}
			open := RunProfile{ID: "p", Name: "open", Kind: ProfileSSH, Privilege: PrivilegeNobody}
			if err := st.SetProfile(ctx, open, false); !errors.Is(err, ErrLimited) {
				t.Errorf("a save lifted the limit: %v", err)
			}
			if kept, err := st.RestoreProfile(ctx, open); err != nil || !kept {
				t.Errorf("a restore of a profile of every fleet: kept %v, %v", kept, err)
			}
			if p, _, _ := st.Profile(ctx, "p"); p.Name != "open" || p.Limit() != "gpu (of no cluster)" || !p.Limited {
				t.Errorf("after the restore: %+v", p)
			}
			// A limit can be changed, emptied too, and then it reaches
			// nothing, and is no easier to lift.
			limited := open
			limited.Limited = true
			for _, fleets := range [][]FleetRef{{{"prod", "gpu"}, {"dev", "web"}, {"prod", "gpu"}}, nil} {
				limited.Fleets = fleets
				if kept, err := st.RestoreProfile(ctx, limited); err != nil || kept {
					t.Errorf("a restore of another limit: kept %v, %v", kept, err)
				}
				if err := st.SetProfile(ctx, open, false); !errors.Is(err, ErrLimited) {
					t.Errorf("a save lifted the limit to %v: %v", fleets, err)
				}
				// Another profile's save leaves it as it is.
				if err := st.SetProfile(ctx, RunProfile{ID: "other", Name: "other", Kind: ProfileSSH, Privilege: PrivilegeNobody}, false); err != nil {
					t.Error(err)
				}
				want := "no fleet"
				if len(fleets) > 0 {
					want = "web of dev, gpu of prod"
				}
				if got := limit(); got != want {
					t.Errorf("the limit is %s, want %s", got, want)
				}
			}
			if err := st.SetProfile(ctx, open, true); err != nil || limit() != "every fleet" {
				t.Errorf("a limit the person lifts: %s, %v", limit(), err)
			}
			if err := st.SetProfile(ctx, RunProfile{ID: "p", Name: "p", Kind: ProfileSSH, Privilege: PrivilegeNobody, Fleets: []FleetRef{{"prod", ""}}}, true); !errors.Is(err, ErrInvalid) {
				t.Errorf("a fleet with no id: %v", err)
			}
		})
	}
}

// A replica of the release before reads run_profile_fleets, where no row
// is every fleet. What this release saves there keeps it from using a
// limited profile at all, and from naming another cluster's fleet
// (owner-56).
func TestAnOlderReplicaReadsNoLimitAsWider(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	st := NewStore(NewProfilesPG(d), nil)
	for id, p := range map[string]RunProfile{
		"open": {}, "gpus": {Limited: true, Fleets: []FleetRef{{"prod", "gpu"}, {"", "gone"}}}, "none": {Limited: true},
	} {
		p.ID, p.Name, p.Kind, p.Privilege = id, id, ProfileSSH, PrivilegeElevated
		if err := st.SetProfile(ctx, p, false); err != nil {
			t.Fatal(err)
		}
	}
	older := func() map[string][]string {
		out := map[string][]string{}
		for _, id := range []string{"open", "gpus", "none"} {
			var fleets []string
			if err := d.Do(ctx, func(q db.Querier) error {
				return q.QueryRow(ctx, "SELECT coalesce(array_agg(fleet_key ORDER BY fleet_key), '{}') FROM run_profile_fleets WHERE run_profile_id = $1", id).Scan(&fleets)
			}); err != nil {
				t.Fatal(err)
			}
			out[id] = fleets
		}
		return out
	}
	if got, want := older(), map[string][]string{"open": {}, "gpus": {"/gone", "prod/gpu"}, "none": {"/"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("the older replica reads %q, want %q", got, want)
	}
	if err := st.SetProfile(ctx, RunProfile{ID: "gpus", Name: "gpus", Kind: ProfileSSH, Privilege: PrivilegeElevated}, true); err != nil {
		t.Fatal(err)
	}
	if got := older()["gpus"]; len(got) != 0 {
		t.Errorf("of a limit that was lifted the older replica reads %q", got)
	}
}
