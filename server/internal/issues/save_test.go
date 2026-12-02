package issues

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kv"
)

// openWithKnown is a change that opens a case and saves the known issues
// with it, as every routing of a run's findings does.
func openWithKnown(tx *Tx) error {
	_, err := tx.Open(operator, Opening{Source: CaseManual, Title: "the shop is slow", Cluster: "prod"})
	tx.KnownIssues()
	return err
}

// everyLineHasItsCase fails when a line of the index has no case object.
func everyLineHasItsCase(t *testing.T, f *fixture) []Line {
	t.Helper()
	// Past what the service keeps of its last read.
	f.clock.add(time.Minute)
	lines, err := f.s.Index(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		if _, err := f.s.Report(ctx, operator, l.Number); err != nil {
			t.Errorf("C-%d is listed and cannot be read: %v", l.Number, err)
		}
	}
	return lines
}

// failOnce fails the next save of one key with err.
type failOnce struct {
	*kv.Memory
	key  string
	err  error
	fail bool
}

func (f *failOnce) SaveKey(ctx context.Context, key string, b []byte, version string) (string, error) {
	if f.fail && key == f.key {
		f.fail = false
		return "", f.err
	}
	return f.Memory.SaveKey(ctx, key, b, version)
}

// A known-issues or settings save that fails after the index's leaves no
// case the index lists without its object (issues#7): the known issues
// are fitted to their limit before anything is written, so ErrFull writes
// nothing; and once the index is saved, the cases it numbers are kept.
func TestAFailedKnownIssuesSaveLeavesNoListedCaseWithoutItsObject(t *testing.T) {
	// The known issues over their limit: nothing is written.
	f := newFixture(t, Options{Backend: &kv.Memory{}, Cases: &kv.MemoryObjects{}, Limits: Limits{KnownBytes: 8}})
	if err := f.s.Batch(ctx, openWithKnown); !errors.Is(err, ErrFull) {
		t.Fatalf("over the known issues' limit: %v", err)
	}
	if lines := everyLineHasItsCase(t, f); len(lines) != 0 {
		t.Errorf("a refused change listed %d cases", len(lines))
	}
	// The known issues' save fails after the index's: the case stays.
	store := &failOnce{Memory: &kv.Memory{}, key: KnownKey, err: errors.New("the API server is away")}
	f = newFixture(t, Options{Backend: store, Cases: &kv.MemoryObjects{}})
	store.fail = true
	if err := f.s.Batch(ctx, openWithKnown); err == nil {
		t.Fatal("the failed save said nothing")
	}
	lines := everyLineHasItsCase(t, f)
	if len(lines) != 1 {
		t.Fatalf("listed %d", len(lines))
	}
	if err := f.s.Batch(ctx, func(tx *Tx) error {
		r, err := tx.Case(lines[0].Number)
		if err == nil {
			r.Title = "the shop is very slow"
		}
		return err
	}); err != nil {
		t.Errorf("a later change of the case: %v", err)
	}
}

// ctxObjects is a store of case objects that, as the database does,
// refuses work on a context that is done.
type ctxObjects struct{ *kv.MemoryObjects }

func (o ctxObjects) Delete(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.MemoryObjects.Delete(ctx, name)
}

// cancelAt cancels the change's context at the save of one key, as a
// SIGTERM or a client that hangs up does.
type cancelAt struct {
	*kv.Memory
	cancel func()
}

func (c *cancelAt) SaveKey(ctx context.Context, key string, b []byte, version string) (string, error) {
	if c.cancel != nil && key == IndexKey {
		c.cancel()
		c.cancel = nil
		return "", ctx.Err()
	}
	return c.Memory.SaveKey(ctx, key, b, version)
}

// A save cancelled by its context still deletes the object it made
// (issues#9): the clean-up does not run on the dead context, so the next
// case takes the number, and no object is left behind it.
func TestACancelledSaveLeavesNoObject(t *testing.T) {
	objs := ctxObjects{&kv.MemoryObjects{}}
	store := &cancelAt{Memory: &kv.Memory{}}
	f := newFixture(t, Options{Backend: store, Cases: objs})
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	store.cancel = cancel
	if _, err := f.s.Submit(c, alice, Submission{Text: "the shop is down"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("the cancelled submit: %v", err)
	}
	if names, _ := objs.List(ctx); len(names) != 0 {
		t.Fatalf("left behind: %v", names)
	}
	r, err := f.s.Submit(ctx, alice, Submission{Text: "the shop is down"})
	if err != nil || r.Report.Number != 1 {
		t.Fatalf("the next: C-%d, %v", r.Report.Number, err)
	}
}

// A case row a failed save left behind does not stop case creation, in
// this process or any other (issues#10): the database's index numbers the
// next case past the highest case it holds, whatever the counter says.
func TestALeftOverCaseRowIsSkippedByEveryProcess(t *testing.T) {
	d := dbtest.Open(t)
	objs := NewCasesPG(d, nil)
	raw, _ := json.Marshal(Case{Number: 1, Title: "left behind", Source: CaseManual, Status: StatusNew})
	if _, err := objs.Save(ctx, "1", CaseKey, raw, ""); err != nil {
		t.Fatal(err)
	}
	set := NewSetPG(d)
	f := newFixture(t, Options{Backend: &kv.Keyed{Keys: map[string]kv.Backend{IndexKey: set, KnownKey: set, ConfigKey: set}, Rest: &kv.Memory{}}, Cases: objs})
	r, err := f.s.Submit(ctx, alice, Submission{Text: "the shop is down"})
	if err != nil || r.Report.Number != 2 {
		t.Fatalf("past a left-over row: C-%d, %v", r.Report.Number, err)
	}
}

// otherWriter changes a case another process just made, and saves the
// index, between that process's save of the case and of its counter: a
// leader handover.
type otherWriter struct {
	kv.Backend
	mu   sync.Mutex
	once func()
}

func (o *otherWriter) SaveKey(ctx context.Context, key string, b []byte, version string) (string, error) {
	o.mu.Lock()
	f := o.once
	if key == IndexKey {
		o.once = nil
	} else {
		f = nil
	}
	o.mu.Unlock()
	if f != nil {
		f()
	}
	return o.Backend.SaveKey(ctx, key, b, version)
}

// The clean-up of a failed save never deletes a case row another process
// changed since (issues#8): the change is kept, and the retry numbers its
// own case past it.
func TestTheCleanUpKeepsACaseAnotherProcessChanged(t *testing.T) {
	d := dbtest.Open(t)
	objs := NewCasesPG(d, nil)
	set := NewSetPG(d)
	store := &otherWriter{Backend: &kv.Keyed{Keys: map[string]kv.Backend{IndexKey: set, KnownKey: set, ConfigKey: set}, Rest: &kv.Memory{}}}
	f := newFixture(t, Options{Backend: store, Cases: objs})
	store.once = func() {
		keys, version, err := objs.Load(ctx, "1")
		if err != nil {
			t.Errorf("the other process reads C-1: %v", err)
			return
		}
		var r Case
		_ = json.Unmarshal(keys[CaseKey], &r)
		AttachSignal(&r, Signal{Cluster: "prod", Key: "pod:shop/web-1", Why: "same node"}, time.Now())
		b, _ := json.Marshal(r)
		if _, err := objs.Save(ctx, "1", CaseKey, b, version); err != nil {
			t.Errorf("the other process saves C-1: %v", err)
		}
		// Its save of the set moves the set's version on.
		doc, v, err := set.LoadKey(ctx, IndexKey)
		if err == nil {
			_, err = set.SaveKey(ctx, IndexKey, doc, v)
		}
		if err != nil {
			t.Errorf("the other process saves the index: %v", err)
		}
	}
	// The retry numbers the report past the case kept: C-2.
	if r, err := f.s.Submit(ctx, alice, Submission{Text: "the shop is down"}); err != nil || r.Report.Number != 2 {
		t.Fatalf("the retry: C-%d, %v", r.Report.Number, err)
	}
	keys, _, err := objs.Load(ctx, "1")
	if err != nil {
		t.Fatalf("C-1 was deleted: %v", err)
	}
	var r Case
	_ = json.Unmarshal(keys[CaseKey], &r)
	if !r.HasSignal("prod", "pod:shop/web-1") {
		t.Errorf("the other process's change was lost: %+v", r.Signals)
	}
}

// A new case's row and the counter that numbers it are one write (issues#8,
// #10): a save whose counter another process moved meanwhile writes
// nothing, so nothing is left to clean up, and its retry opens the one
// case. Before, the row was committed first; here its clean-up cannot
// delete it (the database refuses), and the retry opened a second case
// for the same report.
func TestANewCaseAndItsCounterAreOneWrite(t *testing.T) {
	d := dbtest.Open(t)
	if _, err := d.Pool().Exec(ctx, `CREATE FUNCTION refuse_case_delete() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'the clean-up cannot delete'; END $$;
		CREATE TRIGGER refuse_case_delete BEFORE DELETE ON cases FOR EACH ROW EXECUTE FUNCTION refuse_case_delete();`); err != nil {
		t.Fatal(err)
	}
	objs := NewCasesPG(d, nil)
	set := NewSetPG(d)
	objs.Set = set
	f := newFixture(t, Options{Backend: &kv.Keyed{Keys: map[string]kv.Backend{IndexKey: set, KnownKey: set, ConfigKey: set}, Rest: &kv.Memory{}}, Cases: objs})
	// The service reads the documents; another process saves them since,
	// as a leader handover's writer does.
	if _, err := f.s.Index(ctx); err != nil {
		t.Fatal(err)
	}
	doc, v, err := set.LoadKey(ctx, IndexKey)
	if err != nil && !errors.Is(err, kv.ErrNotFound) {
		t.Fatal(err)
	}
	if doc == nil {
		doc = []byte(`{}`)
	}
	if _, err := set.SaveKey(ctx, IndexKey, doc, v); err != nil {
		t.Fatal(err)
	}
	r, err := f.s.Submit(ctx, alice, Submission{Text: "the shop is down"})
	if err != nil || r.Report.Number != 1 {
		t.Fatalf("the submission: C-%d, %v", r.Report.Number, err)
	}
	var n int
	if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM cases").Scan(&n); err != nil || n != 1 {
		t.Fatalf("one submission made %d cases: %v", n, err)
	}
}
