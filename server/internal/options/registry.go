package options

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/db"
)

// ActionOptions is the audit log's action of a change of an option that
// no page but All options has; the others have their page's own.
const ActionOptions = "options.update"

// Saver saves an edit of a group's set the way its own page does: the one
// save path of the set, with the same checks, audit record and effects.
type Saver func(ctx context.Context, by Author, e Edit) error

// Registry is every option of the console: each group with the save path
// of its options.
type Registry struct {
	d     *db.DB
	audit *audit.Log

	mu     sync.Mutex
	groups []bound
	items  map[string]func(ctx context.Context) []ChoiceOf
}

type bound struct {
	g        *Group
	save     Saver
	refusals []error
}

// NewRegistry is an empty registry over d.
func NewRegistry(d *db.DB, log *audit.Log) *Registry {
	return &Registry{d: d, audit: log, items: map[string]func(ctx context.Context) []ChoiceOf{}}
}

// Add adds a group with its save path; nil is the registry's own, for
// options that stand alone and that a service reads by their id. refusals
// are the errors the service refuses a value with.
func (r *Registry) Add(g *Group, save Saver, refusals ...error) {
	if save == nil {
		save = func(ctx context.Context, by Author, e Edit) error { return r.savePlain(ctx, g, by, e) }
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.groups = append(r.groups, bound{g, save, refusals})
}

// SetItems says what the options of From name choose from.
func (r *Registry) SetItems(name string, list func(ctx context.Context) []ChoiceOf) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items[name] = list
}

func (r *Registry) all() []bound {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.groups)
}

// Groups are the groups, in order.
func (r *Registry) Groups() []*Group {
	var out []*Group
	for _, b := range r.all() {
		out = append(out, b.g)
	}
	return out
}

// find is the group and the set of that id.
func (r *Registry) find(set string) (bound, Set, bool) {
	for _, b := range r.all() {
		if s, ok := b.g.Set(set); ok {
			return b, s, true
		}
	}
	return bound{}, Set{}, false
}

func (r *Registry) option(id string) (Option, bool) {
	for _, b := range r.all() {
		if o, _, ok := b.g.Option(id); ok {
			return o, true
		}
	}
	return Option{}, false
}

// Value is an option's value in effect now, as the database has it: every
// replica takes a change at its next read. An option that cannot be read is
// an error, with the default.
func (r *Registry) Value(ctx context.Context, id string) (json.RawMessage, error) {
	o, ok := r.option(id)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrNotFound, id)
	}
	var rows map[string]Row
	if err := r.d.Do(ctx, func(q db.Querier) (err error) {
		rows, err = loadRows(ctx, q, []string{id}, false)
		return err
	}); err != nil {
		return o.DefaultValue(), err
	}
	v, _ := o.value(rows[id])
	return v, nil
}

// Int is Value of a whole number.
func (r *Registry) Int(ctx context.Context, id string) (int, error) {
	raw, err := r.Value(ctx, id)
	if raw == nil {
		return 0, err
	}
	var v float64
	if jerr := json.Unmarshal(raw, &v); jerr != nil {
		return 0, jerr
	}
	return int(v), err
}

// Bool is Value of a switch.
func (r *Registry) Bool(ctx context.Context, id string) (bool, error) {
	raw, err := r.Value(ctx, id)
	if raw == nil {
		return false, err
	}
	var v bool
	if jerr := json.Unmarshal(raw, &v); jerr != nil {
		return false, jerr
	}
	return v, err
}

// Save makes an edit of a set, through the set's own save path. Only a
// SuperAdmin may, and only over the versions the edit was made over.
func (r *Registry) Save(ctx context.Context, by Author, e Edit) error {
	if !by.SuperAdmin {
		return fmt.Errorf("%w: only a SuperAdmin changes options", ErrDenied)
	}
	b, set, ok := r.find(e.Set)
	if !ok {
		return fmt.Errorf("%w: %q", ErrNotFound, e.Set)
	}
	if err := e.check(set); err != nil {
		return err
	}
	ctx = e.With(WithAuthor(ctx, by), b.g)
	err := b.save(ctx, by, e)
	for _, refused := range b.refusals {
		if errors.Is(err, refused) {
			return Refuse(err)
		}
	}
	return err
}

// savePlain saves options that stand alone, and records it.
func (r *Registry) savePlain(ctx context.Context, g *Group, by Author, e Edit) error {
	set, _ := g.Set(e.Set)
	next := map[string]json.RawMessage{}
	for id, v := range e.Values {
		next[id] = v
	}
	for _, id := range e.Reset {
		o, _, _ := g.Option(id)
		next[id] = o.DefaultValue()
	}
	var was map[string]Row
	var changed []string
	if err := r.d.Tx(ctx, func(tx pgx.Tx) (err error) {
		if was, err = loadRows(ctx, tx, g.ids(), true); err != nil {
			return err
		}
		changed, err = g.save(ctx, tx, was, next)
		return err
	}); err != nil {
		return err
	}
	var parts []string
	for _, id := range changed {
		o, _, _ := g.Option(id)
		before, _ := o.value(was[id])
		word := ""
		if e.resets(id) {
			word = " (its default)"
		}
		parts = append(parts, fmt.Sprintf("%s (%s) %s → %s%s", o.Name, id, o.words(before), o.words(next[id]), word))
	}
	detail := set.Title() + ": no change"
	if len(parts) > 0 {
		detail = strings.Join(parts, ", ")
	}
	if r.audit != nil {
		r.audit.Record(audit.Event{Time: time.Now().UTC(), Action: ActionOptions, Who: audit.Who{Subject: by.Subject, Email: by.Email, Name: by.Name},
			Target: e.Set, From: by.From, Outcome: audit.OutcomeOK, Detail: detail})
	}
	return nil
}

// words is a value as the audit log says it.
func (o Option) words(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if s == "" {
			return "none"
		}
		return s
	}
	return string(canon(raw)) + unitOf(o.Unit)
}

// Tidy saves again, through its set's own save path, each option that was
// saved with a user or a password in it (Option.Clean), without them.
func (r *Registry) Tidy(ctx context.Context) error {
	by := Author{Name: "221B"}
	for _, b := range r.all() {
		for _, set := range b.g.Sets {
			for _, o := range set.Options {
				if o.Clean == nil {
					continue
				}
				var rows map[string]Row
				if err := r.d.Do(ctx, func(q db.Querier) (err error) {
					rows, err = loadRows(ctx, q, []string{o.ID}, false)
					return err
				}); err != nil {
					return err
				}
				row := rows[o.ID]
				clean := o.clean(row.Value)
				if row.Value == nil || same(clean, row.Value) {
					continue
				}
				versions := map[string]int{}
				if err := r.d.Do(ctx, func(q db.Querier) error {
					all, err := loadRows(ctx, q, setIDs(set), false)
					for _, o := range set.Options {
						versions[o.ID] = all[o.ID].Version
					}
					return err
				}); err != nil {
					return err
				}
				if versions[o.ID] != row.Version {
					// Someone saved it meanwhile, which takes none.
					continue
				}
				e := Edit{Set: set.ID, Values: map[string]json.RawMessage{o.ID: clean}, Versions: versions}
				if err := b.save(e.With(ctx, b.g), by, e); err != nil && !errors.Is(err, ErrChanged) {
					return err
				} else if err == nil && r.audit != nil {
					r.audit.Record(audit.Event{Time: time.Now().UTC(), Action: ActionOptions, Who: audit.Who{Name: by.Name}, Target: set.ID, Outcome: audit.OutcomeOK,
						Detail: o.Name + " (" + o.ID + "): saved without the user or password it had"})
				}
			}
		}
	}
	return nil
}

func setIDs(s Set) []string {
	ids := make([]string, len(s.Options))
	for i, o := range s.Options {
		ids[i] = o.ID
	}
	return ids
}

// ---------- backups and restores ----------

// Export is every option that has a value of its own, by its id, for a
// backup; nil when none has.
func (r *Registry) Export(ctx context.Context) (map[string]json.RawMessage, error) {
	var ids []string
	for _, b := range r.all() {
		ids = append(ids, b.g.ids()...)
	}
	var rows map[string]Row
	if err := r.d.Do(ctx, func(q db.Querier) (err error) {
		rows, err = loadRows(ctx, q, ids, false)
		return err
	}); err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	for id, row := range rows {
		if row.Value != nil {
			o, _ := r.option(id)
			out[id] = o.clean(row.Value)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// Import restores a backup's options through the save path of each set,
// as if the restoring person had changed them in All options: a set the
// backup has a value of becomes what it is there (an option of it without a
// value there goes back to its default), and a set it has none of stays as
// it is here. What is refused is said (note) and stays as it is, the rest
// is restored; it returns how many options were.
func (r *Registry) Import(ctx context.Context, by Author, in map[string]json.RawMessage, note func(format string, a ...any)) int {
	n, known := 0, map[string]bool{}
	for _, b := range r.all() {
		for _, set := range b.g.Sets {
			e := Edit{Set: set.ID, Values: map[string]json.RawMessage{}}
			for _, o := range set.Options {
				if v, ok := in[o.ID]; ok {
					known[o.ID] = true
					e.Values[o.ID] = v
				} else {
					e.Reset = append(e.Reset, o.ID)
				}
			}
			switch {
			case len(e.Values) == 0:
				continue
			case set.Keep != "":
				note("%s: %s", set.Title(), set.Keep)
				continue
			}
			if err := r.Save(ctx, by, e); err != nil {
				if errors.Is(err, db.ErrUnavailable) {
					note("options: %v", err)
					return n
				}
				note("%s was not restored: %v", set.Title(), err)
				continue
			}
			n += len(e.Values)
		}
	}
	var unknown []string
	for id := range in {
		if !known[id] {
			unknown = append(unknown, id)
		}
	}
	if sort.Strings(unknown); len(unknown) > 0 {
		note("this console has no such options, and left them out: %s", strings.Join(unknown, ", "))
	}
	return n
}
