package options

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// A service keeps its options beside what is not one: a counter, a note, a
// record. Before 0.14.0 both were one document, a scope of the table
// settings; now each option is its row of options and only the rest is in
// the scope (owner-40). Read and Write put the two together and take them
// apart, so that the service reads and saves its document as before.
//
// While a release updates, a replica of the release before still reads
// and saves whole documents. So that it reads no default in an option's
// place, a save writes the options' values into the document too; nothing
// of this release reads them there. So that none of its saves is lost, a
// trigger carries the options a save of it changed to their rows. A step
// of a later release drops the trigger and takes the copies out.

// keptMark tells the trigger that a save of a document is this release's,
// whose options are in their rows already. It lasts for the transaction,
// and is taken off again after each save.
const keptMark = "b221.options_kept"

// at is a value's place in a document, by its dotted path.
func (g *Group) at(o Option) []string { return strings.Split(g.Prefix+o.Path, ".") }

type tree = map[string]any

func parse(raw []byte) (tree, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	// A number stays as it was written.
	dec.UseNumber()
	var t tree
	if err := dec.Decode(&t); err != nil {
		return nil, err
	}
	if t == nil {
		t = tree{}
	}
	return t, nil
}

func treeOf(v any) (tree, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return parse(b)
}

func get(t tree, path []string) (any, bool) {
	for _, k := range path[:len(path)-1] {
		next, ok := t[k].(tree)
		if !ok {
			return nil, false
		}
		t = next
	}
	v, ok := t[path[len(path)-1]]
	return v, ok && v != nil
}

func set(t tree, path []string, v any) {
	for _, k := range path[:len(path)-1] {
		next, ok := t[k].(tree)
		if !ok {
			next = tree{}
			t[k] = next
		}
		t = next
	}
	t[path[len(path)-1]] = v
}

// unset takes a value out, and with it an object it leaves empty.
func unset(t tree, path []string) {
	if len(path) == 1 {
		delete(t, path[0])
		return
	}
	next, ok := t[path[0]].(tree)
	if !ok {
		return
	}
	unset(next, path[1:])
	if len(next) == 0 {
		delete(t, path[0])
	}
}

// loadDoc is a scope's document; none is an empty one.
func loadDoc(ctx context.Context, q db.Querier, scope string) (tree, bool, error) {
	b, _, err := db.LoadScope(ctx, q, scope)
	if errors.Is(err, db.ErrNotFound) || err == nil && b == nil {
		return tree{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	t, err := parse(b)
	if err != nil {
		return nil, false, fmt.Errorf("the settings document %s cannot be read: %w", scope, err)
	}
	return t, true, nil
}

// Read reads the group's document into v, which holds the defaults: what
// is not an option from its scope, and each option from its row alone. It
// says whether anything was ever saved.
func (g *Group) Read(ctx context.Context, q db.Querier, v any) (bool, error) {
	doc, found, err := loadDoc(ctx, q, g.Scope)
	if err != nil {
		return false, err
	}
	rows, err := loadRows(ctx, q, g.ids(), false)
	if err != nil {
		return false, err
	}
	for _, o := range g.Options() {
		// The copy for the release before counts for nothing here.
		unset(doc, g.at(o))
		found = found || rows[o.ID].Value != nil
	}
	if !found {
		return false, nil
	}
	// The objects an option left out when it is the default is in are whole
	// or not there: a clock chosen has its date too.
	whole := map[string]bool{}
	for _, o := range g.Options() {
		if _, ok := o.value(rows[o.ID]); ok {
			if i := strings.LastIndex(o.Path, "."); i > 0 {
				whole[o.Path[:i]] = true
			}
		}
	}
	for _, o := range g.Options() {
		value, ok := o.value(rows[o.ID])
		if i := strings.LastIndex(o.Path, "."); o.Sparse && !ok && (i < 0 || !whole[o.Path[:i]]) {
			continue
		}
		if v := string(canon(value)); !ok && (v == "[]" || v == "{}") {
			// None is an empty list or map.
			continue
		}
		var x any
		if err := json.Unmarshal(value, &x); err != nil {
			return false, err
		}
		set(doc, g.at(o), x)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return false, err
	}
	return found, json.Unmarshal(b, v)
}

// Editing says a save of ctx is an edit of this group's options: it is
// made even where the document reads the same (an option set back).
func (g *Group) Editing(ctx context.Context) bool { return editOf(ctx, g) != nil }

// Lock takes the turn of the group's writers in tx: the document's row
// first and the options' after, as a save of the release before takes
// them (the trigger), so that the two never wait for each other. What is
// read after it is what a write in tx is made over.
func (g *Group) Lock(ctx context.Context, tx pgx.Tx) error {
	_, err := g.lock(ctx, tx)
	return err
}

func (g *Group) lock(ctx context.Context, tx pgx.Tx) (map[string]Row, error) {
	if err := db.LockName(ctx, tx, "options/"+g.ID); err != nil {
		return nil, err
	}
	if err := g.lockDoc(ctx, tx); err != nil {
		return nil, err
	}
	return loadRows(ctx, tx, g.ids(), true)
}

// lockDoc locks the document's row. Where there is none, there is no row to
// lock, and a replica of the release before, which takes no other turn,
// could save the document for the first time between what is read in tx
// and what is written: its save would be written over (check-19). So the
// row is made, and taken out at once. PostgreSQL has any other transaction
// that adds that row wait for this one, and nothing is left: to a reader,
// the document is still not there. When another transaction has added it
// meanwhile, its row is locked.
func (g *Group) lockDoc(ctx context.Context, tx pgx.Tx) error {
	for {
		var found int
		err := tx.QueryRow(ctx, "SELECT 1 FROM settings WHERE scope = $1 FOR UPDATE", g.Scope).Scan(&found)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// Marked as this release's, so the trigger carries nothing of it.
		if err := setMark(ctx, tx, "yes"); err != nil {
			return err
		}
		_, err = db.SaveScope(ctx, tx, g.Scope, []byte("{}"), 0, "")
		made := err == nil
		if made {
			_, err = tx.Exec(ctx, "DELETE FROM settings WHERE scope = $1", g.Scope)
		}
		if err != nil && !errors.Is(err, db.ErrConflict) {
			return err
		}
		if err := setMark(ctx, tx, ""); err != nil {
			return err
		}
		if made {
			return nil
		}
	}
}

func setMark(ctx context.Context, tx pgx.Tx, to string) error {
	_, err := tx.Exec(ctx, "SELECT set_config($1, $2, true)", keptMark, to)
	return err
}

// Write saves the group's document, inside tx: each option that differs
// in next from what it has, to its row (save), and the rest to its scope,
// beside what the scope holds that this console does not know. next is
// the whole document, as the service has it.
func (g *Group) Write(ctx context.Context, tx pgx.Tx, next any) error {
	rows, err := g.lock(ctx, tx)
	if err != nil {
		return err
	}
	whole, err := treeOf(next)
	if err != nil {
		return err
	}
	values := map[string]json.RawMessage{}
	for _, o := range g.Options() {
		v, ok := get(whole, g.at(o))
		switch {
		case ok:
			values[o.ID] = rawOf(v)
		case o.LeftOut != nil:
			values[o.ID] = rawOf(o.LeftOut)
		default:
			values[o.ID] = o.DefaultValue()
		}
	}
	if _, err := g.save(ctx, tx, rows, values); err != nil {
		return err
	}
	// The document: this console's fields as next has them, the others as
	// they are.
	doc, _, err := loadDoc(ctx, tx, g.Scope)
	if err != nil {
		return err
	}
	paths := make([][]string, 0, len(g.State)+len(values))
	for _, s := range g.State {
		paths = append(paths, strings.Split(s, "."))
	}
	for _, o := range g.Options() {
		paths = append(paths, g.at(o))
	}
	for _, p := range paths {
		if v, ok := get(whole, p); ok {
			set(doc, p, v)
		} else {
			unset(doc, p)
		}
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := setMark(ctx, tx, "yes"); err != nil {
		return err
	}
	by, _ := AuthorOf(ctx)
	if _, err := db.SaveScope(ctx, tx, g.Scope, b, db.AnyVersion, by.Label()); err != nil {
		return err
	}
	return setMark(ctx, tx, "")
}

// Patch is cur, a service's document, with what the edit of ctx gives:
// what it sets, and the default of what it resets. The service then
// checks and saves it as it does its own page's.
func Patch[T any](g *Group, cur T, e Edit) (T, error) {
	var next T
	t, err := treeOf(cur)
	if err != nil {
		return next, err
	}
	put := func(id string, raw json.RawMessage) error {
		o, _, ok := g.Option(id)
		if !ok {
			return fmt.Errorf("%w: %q", ErrNotFound, id)
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return invalid("%s cannot be read", o.Name)
		}
		set(t, strings.Split(o.Path, "."), v)
		return nil
	}
	for id, raw := range e.Values {
		if err := put(id, raw); err != nil {
			return next, err
		}
	}
	for _, id := range e.Reset {
		o, _, _ := g.Option(id)
		if err := put(id, o.DefaultValue()); err != nil {
			return next, err
		}
	}
	// The others of its set that the document leaves out where they are the
	// default: a clock chosen has its date too.
	s, _ := g.Set(e.Set)
	for _, o := range s.Options {
		if _, ok := get(t, strings.Split(o.Path, ".")); !ok && o.Sparse {
			if err := put(o.ID, o.DefaultValue()); err != nil {
				return next, err
			}
		}
	}
	b, err := json.Marshal(t)
	if err != nil {
		return next, err
	}
	// Into a copy of what is there, so what no option is stays.
	err = json.Unmarshal(b, &next)
	return next, err
}
