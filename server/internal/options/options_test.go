package options_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/options"
)

var sam = options.Author{Subject: "sam", Name: "Sam", SuperAdmin: true}

// open is a registry as a replica has it, with the sign-in's options.
func open(d *db.DB) (*options.Registry, *bytes.Buffer) {
	var out bytes.Buffer
	reg := options.NewRegistry(d, audit.New(audit.Options{Out: &out}))
	reg.Add(auth.OptionGroup, nil)
	return reg, &out
}

func limit(t *testing.T, reg *options.Registry) int {
	t.Helper()
	n, err := reg.Int(context.Background(), auth.SyncTimeoutOption)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func edit(value string, version int) options.Edit {
	return options.Edit{Set: auth.SyncTimeoutOption, Values: map[string]json.RawMessage{auth.SyncTimeoutOption: json.RawMessage(value)},
		Versions: map[string]int{auth.SyncTimeoutOption: version}}
}

func row(t *testing.T, d *db.DB, id string) (value string, version int, by string) {
	t.Helper()
	if err := d.Pool().QueryRow(context.Background(), "SELECT coalesce(value::text, 'null'), version, updated_by FROM options WHERE option_id = $1", id).Scan(&value, &version, &by); err != nil {
		t.Fatal(err)
	}
	return value, version, by
}

// An option with no row is its default; a change is a row over its
// version, read by every replica at once; set back, it is the default
// again, with who set it back (owner-39).
func TestAnOptionIsItsRowOrItsDefault(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	reg, out := open(d)
	other, _ := open(d)
	if n := limit(t, reg); n != 5 {
		t.Fatalf("with no row the limit is %d minutes, want 5", n)
	}
	if err := reg.Save(ctx, sam, edit("12", 0)); err != nil {
		t.Fatal(err)
	}
	if n := limit(t, other); n != 12 {
		t.Fatalf("another replica reads %d minutes, want 12", n)
	}
	if v, n, by := row(t, d, auth.SyncTimeoutOption); v != "12" || n != 1 || by != "Sam" {
		t.Fatalf("the row is %s at version %d by %q", v, n, by)
	}
	if !strings.Contains(out.String(), `"action":"options.update"`) || !strings.Contains(out.String(), "5 minutes → 12 minutes") || !strings.Contains(out.String(), `"Sam"`) {
		t.Errorf("the audit log says %s", out)
	}
	// Set back over its version, its version goes on: an edit made over the
	// first version is still refused.
	if err := reg.Save(ctx, sam, options.Edit{Set: auth.SyncTimeoutOption, Reset: []string{auth.SyncTimeoutOption}, Versions: map[string]int{auth.SyncTimeoutOption: 1}}); err != nil {
		t.Fatal(err)
	}
	if v, n, by := row(t, d, auth.SyncTimeoutOption); v != "null" || n != 2 || by != "Sam" || limit(t, other) != 5 {
		t.Fatalf("set back: the row is %s at version %d by %q, the limit %d", v, n, by, limit(t, other))
	}
	for _, over := range []int{0, 1} {
		if err := reg.Save(ctx, sam, edit("9", over)); !errors.Is(err, options.ErrChanged) {
			t.Fatalf("a save over version %d of 2: %v", over, err)
		}
	}
	if err := reg.Save(ctx, sam, edit("9", 2)); err != nil || limit(t, reg) != 9 {
		t.Fatalf("a save over the version there is: %v, the limit %d", err, limit(t, reg))
	}
}

// Who may change an option and what it is held to is the same whoever
// asks; nothing refused is kept.
func TestWhatAnOptionRefuses(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	reg, out := open(d)
	for value, want := range map[string]string{
		"0": "Time limit of a directory sync is 1 to 30 minutes", "31": "1 to 30 minutes", "-5": "1 to 30 minutes", "1e9": "1 to 30 minutes",
		"2.5": "a whole number", `"12"`: "a whole number", "true": "a whole number", "null": "has no value", "{}": "a whole number", "": "has no value",
	} {
		err := reg.Save(ctx, sam, edit(value, 0))
		if !errors.Is(err, options.ErrInvalid) || !strings.Contains(fmt.Sprint(err), want) {
			t.Errorf("%s: %v, want %q", value, err, want)
		}
	}
	for _, by := range []options.Author{{}, {Name: "Vera"}} {
		if err := reg.Save(ctx, by, edit("12", 0)); !errors.Is(err, options.ErrDenied) {
			t.Errorf("%q changed an option: %v", by.Name, err)
		}
	}
	for name, e := range map[string]options.Edit{
		"an unknown set":           {Set: "ldap.none", Reset: []string{"ldap.none"}},
		"nothing":                  {Set: auth.SyncTimeoutOption, Versions: map[string]int{auth.SyncTimeoutOption: 0}},
		"another set's option":     {Set: auth.SyncTimeoutOption, Values: map[string]json.RawMessage{"watson.two_person": json.RawMessage("true")}},
		"a reset of another set's": {Set: auth.SyncTimeoutOption, Reset: []string{"watson.two_person"}},
		"no version":               {Set: auth.SyncTimeoutOption, Reset: []string{auth.SyncTimeoutOption}, Versions: map[string]int{}},
		"set and reset": {Set: auth.SyncTimeoutOption, Values: map[string]json.RawMessage{auth.SyncTimeoutOption: json.RawMessage("7")},
			Reset: []string{auth.SyncTimeoutOption}, Versions: map[string]int{auth.SyncTimeoutOption: 0}},
	} {
		if err := reg.Save(ctx, sam, e); !errors.Is(err, options.ErrInvalid) && !errors.Is(err, options.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var n int
	if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM options").Scan(&n); err != nil || n != 0 || out.Len() != 0 {
		t.Errorf("%d rows kept and %q said of what was refused: %v", n, out, err)
	}
	// Both ends of the range are taken.
	for i, value := range []string{"1", "30"} {
		if err := reg.Save(ctx, sam, edit(value, i)); err != nil {
			t.Errorf("%s minutes: %v", value, err)
		}
	}
}

// A saved value this console refuses (edited in the database, or by
// another release) is not used and stops nothing: the default is, until
// somebody changes the option.
func TestABadValueIsTheDefault(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	reg, _ := open(d)
	for _, bad := range []string{"99", "0", `"five"`, "{}", "[1]", "null", "2.5"} {
		if _, err := d.Pool().Exec(ctx, `INSERT INTO options (option_id, value) VALUES ($1, $2::jsonb)
			ON CONFLICT (option_id) DO UPDATE SET value = excluded.value, version = 1`, auth.SyncTimeoutOption, bad); err != nil {
			t.Fatal(err)
		}
		if n := limit(t, reg); n != 5 {
			t.Errorf("a saved %s is %d minutes, want the default, 5", bad, n)
		}
	}
	// The default itself can be saved over it.
	if err := reg.Save(ctx, sam, edit("5", 1)); err != nil {
		t.Fatal(err)
	}
	if v, n, _ := row(t, d, auth.SyncTimeoutOption); v != "5" || n != 2 {
		t.Errorf("after saving 5 over it: %s at version %d", v, n)
	}
}

// Of people who save over one version at once, one is saved and the rest
// are told to reload, the first save of all too.
func TestTwoPeopleSavingAtOnce(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	for version := range 2 {
		var wg sync.WaitGroup
		errs := make([]error, 6)
		for i := range errs {
			reg, _ := open(d)
			wg.Go(func() { errs[i] = reg.Save(ctx, sam, edit(fmt.Sprint(10+version*10+i), version)) })
		}
		wg.Wait()
		saved := 0
		for _, err := range errs {
			switch {
			case err == nil:
				saved++
			case !errors.Is(err, options.ErrChanged):
				t.Errorf("version %d: %v", version, err)
			}
		}
		if _, n, _ := row(t, d, auth.SyncTimeoutOption); saved != 1 || n != version+1 {
			t.Errorf("over version %d: %d of 6 saved, the row at version %d", version, saved, n)
		}
	}
}

// A backup holds the options that have a value of their own; a restore
// changes them as a person does, says what it could not, and leaves what
// the backup has nothing of.
func TestOptionsInABackup(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	reg, _ := open(d)
	if out, err := reg.Export(ctx); err != nil || out != nil {
		t.Fatalf("a console with no option changed exports %v: %v", out, err)
	}
	if err := reg.Save(ctx, sam, edit("12", 0)); err != nil {
		t.Fatal(err)
	}
	file, err := reg.Export(ctx)
	if err != nil || len(file) != 1 || string(file[auth.SyncTimeoutOption]) != "12" {
		t.Fatalf("the backup holds %v: %v", file, err)
	}
	there, out := open(dbtest.Open(t))
	var notes []string
	note := func(format string, a ...any) { notes = append(notes, fmt.Sprintf(format, a...)) }
	if n := there.Import(ctx, sam, file, note); n != 1 || len(notes) != 0 || limit(t, there) != 12 || !strings.Contains(out.String(), "options.update") {
		t.Fatalf("restored %d, noted %v, the limit is %d, the audit log %s", n, notes, limit(t, there), out)
	}
	if n := there.Import(ctx, sam, map[string]json.RawMessage{}, note); n != 0 || len(notes) != 0 || limit(t, there) != 12 {
		t.Errorf("a backup with no options: restored %d, noted %v, the limit is %d", n, notes, limit(t, there))
	}
	n := there.Import(ctx, sam, map[string]json.RawMessage{auth.SyncTimeoutOption: json.RawMessage("99"), "other.option": json.RawMessage("1")}, note)
	if n != 0 || len(notes) != 2 || !strings.Contains(notes[0], "1 to 30 minutes") || !strings.Contains(notes[1], "other.option") || limit(t, there) != 12 {
		t.Errorf("a backup with a bad value and an unknown option: restored %d, noted %q, the limit is %d", n, notes, limit(t, there))
	}
	if n := there.Import(ctx, options.Author{Name: "Vera"}, file, note); n != 0 || len(notes) != 3 {
		t.Errorf("restored %d options for who may not change them: %q", n, notes)
	}
}
