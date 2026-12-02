package options

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Author is who changes options, as the pages and the audit log name them.
type Author struct {
	Subject string
	Email   string
	Name    string
	// From is the address they come from.
	From string
	// SuperAdmin says they may change every option.
	SuperAdmin bool
}

// Label names the author beside what they changed.
func (a Author) Label() string {
	switch {
	case a.Name != "":
		return a.Name
	case a.Email != "":
		return a.Email
	}
	return a.Subject
}

type authorKey struct{}

// WithAuthor says who a request is from. Every option changed in it names
// them, and is refused when they may not change it. Without one the
// console itself is saving.
func WithAuthor(ctx context.Context, a Author) context.Context {
	return context.WithValue(ctx, authorKey{}, a)
}

// AuthorOf is who a request is from, and whether it is a person's.
func AuthorOf(ctx context.Context) (Author, bool) {
	a, ok := ctx.Value(authorKey{}).(Author)
	return a, ok
}

// Edit is a change of a set's options, as All options or a restore makes
// it: what is set, what is set back to its default, and the version of
// each of the set's options it was made over.
type Edit struct {
	Set    string                     `json:"-"`
	Values map[string]json.RawMessage `json:"values,omitempty"`
	Reset  []string                   `json:"reset,omitempty"`
	// Versions has every option of the set (0: it has no row); nil is a
	// restore's, which is made over whatever is there.
	Versions map[string]int `json:"versions"`
}

func (e *Edit) resets(id string) bool { return e != nil && slices.Contains(e.Reset, id) }

func (e *Edit) sets(id string) bool {
	if e == nil {
		return false
	}
	_, ok := e.Values[id]
	return ok
}

type editKey struct{}

type groupEdit struct {
	group string
	edit  Edit
}

// With makes the saves of ctx the edit's: they are made over its versions,
// and set back what it resets. It is for a service's save of a whole
// document (Saver); what the document gives is then what the edit gives.
func (e Edit) With(ctx context.Context, g *Group) context.Context {
	return context.WithValue(ctx, editKey{}, groupEdit{group: g.ID, edit: e})
}

func editOf(ctx context.Context, g *Group) *Edit {
	if x, ok := ctx.Value(editKey{}).(groupEdit); ok && x.group == g.ID {
		return &x.edit
	}
	return nil
}

func errChanged(s Set) error { return fmt.Errorf("%s: %w", s.Title(), ErrChanged) }

func errDenied(s Set) error {
	return fmt.Errorf("%w: only a SuperAdmin changes %s", ErrDenied, s.Title())
}

// check holds an edit to its set: options of it alone, each set or reset
// and not both, and a version for every one when it has versions. A
// value's type is checked here; its range and choices where the service
// checks them for its own page, so both say the same.
func (e Edit) check(s Set) error {
	in := func(id string) (Option, bool) {
		for _, o := range s.Options {
			if o.ID == id {
				return o, true
			}
		}
		return Option{}, false
	}
	if len(e.Values) == 0 && len(e.Reset) == 0 {
		return invalid("nothing to change: give values, or what to reset")
	}
	for id, v := range e.Values {
		o, ok := in(id)
		if !ok {
			return invalid("%q is not one of %s", id, s.Title())
		}
		if e.resets(id) {
			return invalid("%s is both set and reset", o.Name)
		}
		if err := o.checkType(v); err != nil {
			return err
		}
	}
	for _, id := range e.Reset {
		if _, ok := in(id); !ok {
			return invalid("%q is not one of %s", id, s.Title())
		}
	}
	if e.Versions != nil {
		for _, o := range s.Options {
			if _, ok := e.Versions[o.ID]; !ok {
				return invalid("give the version of %s you change", o.ID)
			}
		}
	}
	return nil
}

// refusal is a service's own refusal of a value: it says what the service
// said, and is ErrInvalid.
type refusal struct{ error }

func (r refusal) Unwrap() error        { return r.error }
func (r refusal) Is(target error) bool { return target == ErrInvalid }

// Refuse marks err as the refusal of a value, as a service that checks it
// says it to its own page.
func Refuse(err error) error {
	if err == nil || errors.Is(err, ErrInvalid) {
		return err
	}
	return refusal{err}
}
