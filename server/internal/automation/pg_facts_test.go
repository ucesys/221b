package automation

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// The store keeps the nodes' facts in the database as in a ConfigMap, and
// another replica's store reads the same.
func TestFactsInTheDatabase(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 18, 11, 0, 0, 0, time.UTC)
	st := NewStore(NewFactsPG(d), nil)
	list := []NodeFacts{
		{Cluster: "c1", Node: "worker-1", At: at, Facts: map[string]string{"os.name": "Ubuntu 24.04", "cpu.count": "16", "net.eth0.mtu": "9000"}},
		{Cluster: "c1", Node: "backup-1", FailedAt: at.Add(time.Minute), Error: "ssh: connection refused"},
	}
	if _, err := st.saveFacts(ctx, list); err != nil {
		t.Fatal(err)
	}
	list[0].Facts["cpu.count"], list[0].At = "32", at.Add(time.Hour)
	if _, err := st.saveFacts(ctx, list[:1]); err != nil {
		t.Fatal(err)
	}
	// A read that fails later stays beside the facts (owner-44).
	failed := NodeFacts{Cluster: "c1", Node: "worker-1", FailedAt: at.Add(2 * time.Hour), Error: "timed out"}
	if _, err := st.saveFacts(ctx, []NodeFacts{failed}); err != nil {
		t.Fatal(err)
	}
	list[0].Error, list[0].FailedAt = failed.Error, failed.FailedAt
	var got map[string]NodeFacts
	if _, err := NewStore(NewFactsPG(d), nil).load(ctx, FactsKey, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]NodeFacts{factKey("c1", "worker-1"): list[0], factKey("c1", "backup-1"): list[1]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

// A replica of the release before, during a rolling update, keeps its own
// form of a read in the same row: what it wrote reads here as it meant it,
// and it can read what this release writes (owner-44).
func TestFactsWrittenByTheReleaseBefore(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC)
	st := NewStore(NewFactsPG(d), nil)
	facts := map[string]string{"os.name": "Ubuntu 24.04"}
	// This release: facts, then a failure beside them.
	for _, f := range []NodeFacts{{Cluster: "c1", Node: "n", At: at, Facts: facts}, {Cluster: "c1", Node: "n", FailedAt: at.Add(time.Minute), Error: "refused"}} {
		if _, err := st.saveFacts(ctx, []NodeFacts{f}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() NodeFacts {
		t.Helper()
		list, err := NewStore(NewFactsPG(d), nil).Facts(ctx, "c1")
		if err != nil || len(list) != 1 {
			t.Fatalf("%+v %v", list, err)
		}
		return list[0]
	}
	// The columns the release before reads: the facts, when they were
	// read, and why the last read failed.
	var readAt *time.Time
	var problem string
	var n int
	if err := d.Pool().QueryRow(ctx, "SELECT read_at, error, (SELECT count(*) FROM jsonb_object_keys(facts)) FROM host_facts").Scan(&readAt, &problem, &n); err != nil ||
		readAt == nil || !readAt.Equal(at) || problem != "refused" || n != 1 {
		t.Fatalf("what the release before reads: %v %q %d %v", readAt, problem, n, err)
	}
	// Its failed read: no facts, its time in read_at, failed_at as it was.
	write := func(facts any, min int, problem string) {
		t.Helper()
		if _, err := d.Pool().Exec(ctx, "UPDATE host_facts SET facts = $1, read_at = $2, error = $3", facts, at.Add(time.Duration(min)*time.Minute), problem); err != nil {
			t.Fatal(err)
		}
	}
	write(nil, 5, "timed out")
	if got := read(); got.Facts != nil || !got.At.IsZero() || got.Error != "timed out" || !got.FailedAt.Equal(at.Add(5*time.Minute)) {
		t.Errorf("its failed read: %+v", got)
	}
	// Its read that worked: the older failure is over.
	write([]byte(`{"os.name": "Debian 13"}`), 6, "")
	if got := read(); got.Facts["os.name"] != "Debian 13" || !got.At.Equal(at.Add(6*time.Minute)) || got.Error != "" || !got.FailedAt.IsZero() {
		t.Errorf("its read that worked: %+v", got)
	}
}
