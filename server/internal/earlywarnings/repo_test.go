package earlywarnings

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// Both repositories keep the same promises; each test runs against each.
func repos() map[string]func(t *testing.T) (Repo, *db.DB) {
	return map[string]func(t *testing.T) (Repo, *db.DB){
		"memory": func(*testing.T) (Repo, *db.DB) { return NewMemory(), nil },
		"pg": func(t *testing.T) (Repo, *db.DB) {
			d := dbtest.Open(t)
			return NewPG(d), d
		},
	}
}

var first = time.Date(2026, 12, 5, 9, 30, 0, 0, time.UTC)

func names(list []Namespace, cluster string) []string {
	return ByCluster(list)[cluster]
}

// A cluster's list is kept in its order; saved again, a namespace kept
// keeps when it was added and by whom, one added is added now, one left
// out goes, and a moved one takes its new place; an empty list empties
// it; the other clusters' lists are untouched.
func TestRepoKeepsEachClustersNamespacesInOrder(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			r, _ := open(t)
			ctx := context.Background()
			if got, err := r.Watched(ctx); err != nil || len(got) != 0 {
				t.Fatalf("none yet: %v %v", got, err)
			}
			if err := r.SetWatched(ctx, "lakehouse-prod", []string{"analytics", "ingest"}, "ann@corp.example", first); err != nil {
				t.Fatal(err)
			}
			if err := r.SetWatched(ctx, "edge-01", []string{"analytics"}, "bob@corp.example", first); err != nil {
				t.Fatal(err)
			}
			later := first.Add(time.Hour)
			if err := r.SetWatched(ctx, "lakehouse-prod", []string{"stream", "analytics"}, "cy@corp.example", later); err != nil {
				t.Fatal(err)
			}
			got, err := r.Watched(ctx)
			if err != nil {
				t.Fatal(err)
			}
			want := []Namespace{
				{Cluster: "edge-01", Name: "analytics", Position: 0, AddedAt: first, AddedBy: "bob@corp.example"},
				{Cluster: "lakehouse-prod", Name: "stream", Position: 0, AddedAt: later, AddedBy: "cy@corp.example"},
				{Cluster: "lakehouse-prod", Name: "analytics", Position: 1, AddedAt: first, AddedBy: "ann@corp.example"},
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got  %+v\nwant %+v", got, want)
			}
			if err := r.SetWatched(ctx, "lakehouse-prod", nil, "cy@corp.example", later); err != nil {
				t.Fatal(err)
			}
			got, _ = r.Watched(ctx)
			if names(got, "lakehouse-prod") != nil || !reflect.DeepEqual(names(got, "edge-01"), []string{"analytics"}) {
				t.Fatalf("after emptying one: %+v", got)
			}
		})
	}
}

// The signatures in pilot or live are read with the channels their version
// in effect names; a draft, a test or a retired one is not, nor a channel
// only an older version names.
func TestRepoReadsTheSignaturesThatNameChannels(t *testing.T) {
	r, d := repos()["pg"](t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool().Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec("INSERT INTO notification_channels (notification_channel_id, kind, name) VALUES ('n1', 'slack', 'ops'), ('n2', 'webhook', 'pager')")
	sig := func(check, state string, channels ...string) {
		s, v := db.NewID(), db.NewID()
		exec("INSERT INTO signatures (signature_id, check_name, state, state_changed_at, created_at) VALUES ($1, $2, $3, now(), now())", s, check, state)
		old := db.NewID()
		exec("INSERT INTO signature_versions (signature_version_id, signature_id, version_number, detector, created_at) VALUES ($1, $2, 1, 'invariant-break', now())", old, s)
		exec("INSERT INTO signature_version_channels (signature_version_id, notification_channel_id) VALUES ($1, 'n2')", old)
		exec("INSERT INTO signature_versions (signature_version_id, signature_id, version_number, detector, created_at) VALUES ($1, $2, 2, 'invariant-break', now())", v, s)
		exec("UPDATE signatures SET live_signature_version_id = $2 WHERE signature_id = $1", s, v)
		for _, c := range channels {
			exec("INSERT INTO signature_version_channels (signature_version_id, notification_channel_id) VALUES ($1, $2)", v, c)
		}
	}
	sig("engine.fabric-drop", "live", "n1")
	sig("kafka.under-replicated", "live")
	sig("disk.errors", "pilot", "n2", "n1")
	sig("net.retransmits", "draft", "n1")
	sig("old.rule", "retired", "n1")
	got, err := r.Signatures(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var short []string
	for _, s := range got {
		if s.SignatureID == "" {
			t.Errorf("%s has no id", s.Check)
		}
		short = append(short, s.Check+" "+s.State+" "+strings.Join(s.Channels, ","))
	}
	want := []string{"disk.errors pilot n1,n2", "engine.fabric-drop live n1", "kafka.under-replicated live "}
	if !reflect.DeepEqual(short, want) {
		t.Fatalf("got  %q\nwant %q", short, want)
	}
}

// A list is a namespace's names, each once, at most MaxNamespaces.
func TestCheckNamespaces(t *testing.T) {
	got, err := CheckNamespaces([]string{" analytics ", "ingest-2"})
	if err != nil || !reflect.DeepEqual(got, []string{"analytics", "ingest-2"}) {
		t.Fatalf("%v %v", got, err)
	}
	long := make([]string, MaxNamespaces+1)
	for i := range long {
		long[i] = "ns-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	for _, bad := range [][]string{{"Analytics"}, {""}, {"a_b"}, {"-a"}, {strings.Repeat("a", 64)}, {"a", "a"}, long} {
		if _, err := CheckNamespaces(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
