package issues

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kv"
)

// casesRead is how many rows of cases a plan read, from EXPLAIN (ANALYZE,
// FORMAT JSON): each node over the table, what it returned and what its
// filter removed.
func casesRead(plan []byte) int {
	var doc []struct {
		Plan json.RawMessage `json:"Plan"`
	}
	if json.Unmarshal(plan, &doc) != nil || len(doc) == 0 {
		return -1
	}
	var walk func(raw json.RawMessage) int
	walk = func(raw json.RawMessage) int {
		var n struct {
			Relation string            `json:"Relation Name"`
			Rows     float64           `json:"Actual Rows"`
			Removed  float64           `json:"Rows Removed by Filter"`
			Loops    float64           `json:"Actual Loops"`
			Plans    []json.RawMessage `json:"Plans"`
		}
		_ = json.Unmarshal(raw, &n)
		out := 0
		if n.Relation == "cases" {
			out += int((n.Rows + n.Removed) * max(n.Loops, 1))
		}
		for _, p := range n.Plans {
			out += walk(p)
		}
		return out
	}
	return walk(doc[0].Plan)
}

// Making a case reads no other case's row (issues#13): what keyLinksTo
// runs when a case's row is made looks rows up by an index, so a console
// with many cases makes one as fast as one with few. The links of a case
// merged into one restored after it are keyed at the end of the restore.
func TestMakingACaseReadsNoOtherCase(t *testing.T) {
	d := dbtest.Open(t)
	if _, err := d.Pool().Exec(ctx, "INSERT INTO cases (case_id, object_name, case_number) SELECT gen_random_uuid(), g::text, g FROM generate_series(100, 600) g"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, "ANALYZE cases"); err != nil {
		t.Fatal(err)
	}
	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, k := range keyLinks {
		var arg any = 42
		if k.byName {
			arg = "C-42"
		}
		var plan []byte
		if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+k.sql, "00000000-0000-0000-0000-000000000042", arg).Scan(&plan); err != nil {
			t.Fatalf("%s: %v", k.sql, err)
		}
		if n := casesRead(plan); n != 0 {
			t.Errorf("%s reads %d rows of cases", k.sql, n)
		}
	}
	// A restore that makes a merged case before the case it was merged
	// into keys the merge once the target is made.
	set := NewSetPG(d)
	f := newFixture(t, Options{Backend: &kv.Keyed{Keys: map[string]kv.Backend{IndexKey: set, KnownKey: set, ConfigKey: set}, Rest: &kv.Memory{}}, Cases: NewCasesPG(d, nil)})
	at := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	object := func(c Case) map[string]map[string]string {
		b, _ := json.Marshal(c)
		return map[string]map[string]string{strconv.Itoa(c.Number): {CaseKey: string(b)}}
	}
	merged := Case{Number: 7, Reporter: Person{ID: "ann"}, Status: StatusClosed, Outcome: OutcomeDuplicate, DuplicateOf: 8, MergedInto: 8, Created: at, Updated: at, StatusAt: at}
	target := Case{Number: 8, Reporter: Person{ID: "ann"}, Status: StatusNew, Created: at, Updated: at, StatusAt: at}
	for _, o := range []map[string]map[string]string{object(merged), object(target)} {
		if _, _, err := f.s.ImportCases(ctx, o, operator.Person); err != nil {
			t.Fatal(err)
		}
	}
	var keyed bool
	if err := d.Pool().QueryRow(ctx, "SELECT merged_into_case_id IS NOT NULL FROM cases WHERE object_name = '7'").Scan(&keyed); err != nil || !keyed {
		t.Errorf("the merge is not keyed once its target is restored: %v %v", keyed, err)
	}
}
