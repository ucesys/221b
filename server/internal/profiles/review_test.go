package profiles

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/stats"
)

// What a person reviews (MX-43): how many profiles of each kind the
// objects have, which kinds changed since the pass before and from what,
// which profiles are new, and which have too little history, each list
// cut with its count said.
func TestTheReviewOfTheProfiles(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := mk(t)
			made := func(name, kind string, at time.Time) stats.Profile {
				p := sample("", at)
				p.Object.Name, p.Kind = name, kind
				return p
			}
			write := func(list ...stats.Profile) {
				t.Helper()
				if err := s.Upsert(ctx, list); err != nil {
					t.Fatal(err)
				}
			}
			review := func(since time.Time, limit int) Review {
				t.Helper()
				r, err := s.Review(ctx, "c1", since, limit)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			names := func(list []Reviewed) string {
				out := ""
				for _, r := range list {
					out += fmt.Sprintf("%s:%s>%s ", r.Object.Name, r.KindBefore, r.Kind)
				}
				return out
			}
			second, third := t0.Add(24*time.Hour), t0.Add(48*time.Hour)
			write(made("a", stats.ProfileOscillating, t0), made("b", stats.ProfileTooLittleHistory, t0), made("c", stats.ProfileConstant, t0))
			if r := review(time.Time{}, 10); r.ChangedCount != 0 || r.NewCount != 0 || r.Profiles != 3 {
				t.Fatalf("with no pass to compare with: %+v", r)
			}
			if r := review(t0, 10); r.NewCount != 3 || r.ChangedCount != 0 {
				t.Fatalf("the first night: %+v", r)
			}
			node := made("w-01", stats.ProfileTrending, second)
			node.Object = firetest.Object{Cluster: "c1", Kind: "Node", Name: "w-01"}
			other := made("a", stats.ProfileNoisy, second)
			other.Object.Cluster = "c2"
			write(made("a", stats.ProfileTrending, second), made("b", stats.ProfileNoisy, second), made("c", stats.ProfileConstant, second), node, other)
			r := review(second, 10)
			if names(r.Changed) != "a:oscillating>trending b:too-little-history>noisy " || r.ChangedCount != 2 || names(r.New) != "w-01:>trending " || r.NewCount != 1 || r.TooLittleCount != 0 {
				t.Fatalf("the second night: %+v", r)
			}
			if fmt.Sprint(r.Kinds) != "[{Node trending 1} {StatefulSet constant 1} {StatefulSet noisy 1} {StatefulSet trending 1}]" || r.Profiles != 4 {
				t.Fatalf("the coverage: %v of %d", r.Kinds, r.Profiles)
			}
			if c := r.Changed[0]; c.Metric != "container_memory_working_set_bytes" || c.CatalogueKey != "workload.memory-floor" || c.Object.Namespace != "analytics" ||
				!c.HistoryStart.Equal(second.Add(-14*24*time.Hour)) || c.Excluded != 30*time.Minute {
				t.Fatalf("a row: %+v", c)
			}
			// A night on which a kind stays changes nothing, and the kind
			// before is still known.
			write(made("a", stats.ProfileTrending, third), made("b", stats.ProfileTooLittleHistory, third), made("d", stats.ProfileTooLittleHistory, third))
			r = review(third, 1)
			if names(r.Changed) != "b:noisy>too-little-history " || r.ChangedCount != 1 || names(r.TooLittle) != "b:noisy>too-little-history " || r.TooLittleCount != 2 || r.NewCount != 1 {
				t.Fatalf("the third night, cut to one row: %+v", r)
			}
			if r := review(second, 10); r.ChangedCount != 2 || r.Changed[0].KindBefore != stats.ProfileOscillating {
				t.Fatalf("since the second night: %+v", r.Changed)
			}
			list, err := s.Plain(ctx, "c1")
			if err != nil || len(list) != 5 || list[len(list)-1].Exclusions != nil || list[len(list)-1].Median == 0 {
				t.Fatalf("every profile: %+v %v", list, err)
			}
		})
	}
}

// The fast lane reads the constant series of the watched namespaces and
// nothing else.
func TestTheConstantSeriesAreReadAlone(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := mk(t)
			v := 0.0
			want := sample("", t0)
			want.WatchedFor, want.CatalogueKey, want.Metric, want.Kind, want.Constant = stats.WatchedNamespace, "", "drops_total", stats.ProfileConstant, &v
			moving := want
			moving.Metric, moving.Kind, moving.Constant = "jobs_total", stats.ProfileNoisy, nil
			catalogued := sample("", t0)
			catalogued.Kind, catalogued.Constant = stats.ProfileConstant, &v
			if err := s.Upsert(ctx, []stats.Profile{want, moving, catalogued}); err != nil {
				t.Fatal(err)
			}
			list, err := s.Constants(ctx, "c1")
			if err != nil || len(list) != 1 || list[0].Metric != "drops_total" || list[0].Constant == nil {
				t.Fatalf("%+v %v", list, err)
			}
		})
	}
}

// When each part was last asked is kept and replaced whole.
func TestThePartsAskedAreKept(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := mk(t)
			a := PartKey{WatchedFor: stats.WatchedCatalogue, CatalogueKey: "workload.cpu", Namespace: "analytics"}
			b := PartKey{WatchedFor: stats.WatchedSignature, Metric: `drops_total{job="x"}`}
			for _, want := range []map[PartKey]time.Time{{a: t0, b: t0.Add(time.Hour)}, {b: t0.Add(2 * time.Hour)}, {}} {
				if err := s.SetParts(ctx, "c1", want); err != nil {
					t.Fatal(err)
				}
				got, err := s.Parts(ctx, "c1")
				if err != nil || len(got) != len(want) {
					t.Fatalf("%v %v", got, err)
				}
				for k, at := range want {
					if !got[k].Equal(at) {
						t.Fatalf("%+v: %s, want %s", k, got[k], at)
					}
				}
			}
			if got, err := s.Parts(ctx, "c2"); err != nil || len(got) != 0 {
				t.Fatalf("another cluster's: %v %v", got, err)
			}
		})
	}
}
