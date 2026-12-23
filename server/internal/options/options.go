// Package options is the console's options: what an administrator chooses
// in the console, each a row of the table options, each declared once, in
// code (owner-39, owner-40, owner-41; DB-101).
//
// A declaration (Option) says what an option is: its id, its kind, its
// default, the range or the choices it is held to, and what it does.
// Options that depend on each other are a Set, saved and reset together,
// all or none. A Group is the sets one service keeps: the service declares
// them beside the code that reads them, and the Registry is every group,
// for All options, the backups and the restores.
//
// A row that is missing, or whose value is null (the option was set back),
// is the default. A value this console refuses is logged and the default
// used, so that it never stops a start (Group.warn). A row's version counts
// its writes: a save is made only over the version it read.
//
// What is not an option: a secret, which stays in its Secret; what is
// needed before the database opens, or what Kubernetes itself applies,
// which stay Helm values; and a counter, a flag, a note or a record, which
// stay where they are (the table settings, or a table of their own).
package options

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Kind is what an option's value is.
type Kind string

const (
	// Bool is true or false: a switch.
	Bool Kind = "bool"
	// Int is a whole number, and Number any number.
	Int    Kind = "int"
	Number Kind = "number"
	// Text is one line of text, and Lines any text.
	Text  Kind = "text"
	Lines Kind = "lines"
	// Choice is one of the choices, or of the items of From.
	Choice Kind = "choice"
	// Choices is a list of the choices, each once.
	Choices Kind = "choices"
	// Items is the items of From that are on: each item's id to true.
	Items Kind = "items"
)

// Choice is a value a person may choose, and what it is called.
type ChoiceOf struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Option is an option as it is declared.
type Option struct {
	// ID is its key in the table: "ldap.sync_timeout".
	ID string
	// Name is what people read, and Description what it does.
	Name        string
	Description string
	Kind        Kind
	// Default is what a missing row means; never nil.
	Default any
	// Bounded says a number is Min to Max.
	Bounded  bool
	Min, Max float64
	// Unit is what a number counts: "minutes".
	Unit string
	// MaxLen is how many characters a text has at most, or how many
	// entries a list or a map; 0 is DefaultMaxLen.
	MaxLen  int
	Choices []ChoiceOf
	// From names the items a Choice or Items chooses from (Registry.Items):
	// the clusters, the providers. The service that keeps the option checks
	// them; here any name is taken.
	From string

	// Path is its place in the document the service reads and saves,
	// dotted: "retention.count" ("" for an option read by its id).
	Path string
	// Unset is a value that means the default where the service saves it: a
	// number of days of 0. It is never kept; nil is none.
	Unset any
	// LeftOut is what a document that leaves the option out says, when it
	// is not the default: a text left out when it is empty.
	LeftOut any
	// Clean takes the user and password out of a saved text: they are
	// never read, shown or exported, and a text with them is refused where
	// it is saved. Nil for an option that can hold none (check-18).
	Clean func(string) string
	// Retired are the values Choices once had: one saved is left out of
	// the list where it is read, and the rest of the list stands.
	Retired []string
	// Sparse says the document leaves the option out where it is the
	// default (a pointer that is nil); the others are always in it.
	Sparse bool
}

// DefaultMaxLen bounds a text, a list or a map that says nothing else.
const DefaultMaxLen = 8 << 10

// Set is options saved and reset together, all or none.
type Set struct {
	// ID is the set's key in the API: "ldap.sync_timeout" for a set of one
	// option, "backup.schedule".
	ID string
	// Name is the form's, for a set of several options; a set of one is
	// called what its option is.
	Name string
	// Page is the option's own page, as people read it, and Link its
	// address; "" when All options is the only one.
	Page, Link string
	// Needs says what else is entered on its own page, where All options
	// cannot take it: a password or a key.
	Needs string
	// Warn says what a save sets off that is long or paid: All options asks
	// first.
	Warn string
	// Keep says why a restore leaves the set as it is here; "" when it
	// restores it.
	Keep    string
	Options []Option
}

// Title is what the set is called.
func (s Set) Title() string {
	if s.Name == "" && len(s.Options) == 1 {
		return s.Options[0].Name
	}
	return s.Name
}

// Group is the sets one service keeps, declared beside it.
type Group struct {
	// ID is the group's: "ldap". Name is its heading in All options.
	ID, Name string
	Sets     []Set
	// Scope is the document of the table settings that holds what else the
	// service keeps with its options (Read, Write); "" for options read by
	// their ids. Prefix goes before each option's Path in it: "settings.".
	// State are the dotted paths of what else this console keeps there;
	// what it does not know stays as it is.
	Scope  string
	Prefix string
	State  []string
}

// Options are the group's options, in order.
func (g *Group) Options() []Option {
	var out []Option
	for _, s := range g.Sets {
		out = append(out, s.Options...)
	}
	return out
}

// ids are the ids of the group's options.
func (g *Group) ids() []string {
	var out []string
	for _, s := range g.Sets {
		for _, o := range s.Options {
			out = append(out, o.ID)
		}
	}
	return out
}

// Option finds an option of the group and the set it is in.
func (g *Group) Option(id string) (Option, Set, bool) {
	for _, s := range g.Sets {
		for _, o := range s.Options {
			if o.ID == id {
				return o, s, true
			}
		}
	}
	return Option{}, Set{}, false
}

// Set finds a set of the group.
func (g *Group) Set(id string) (Set, bool) {
	for _, s := range g.Sets {
		if s.ID == id {
			return s, true
		}
	}
	return Set{}, false
}

// WithDefault is the group with another default for an option: what the
// console was started with (a Helm value that is the option's default).
func (g *Group) WithDefault(id string, v any) *Group {
	out := *g
	out.Sets = slices.Clone(g.Sets)
	for i := range out.Sets {
		out.Sets[i].Options = slices.Clone(out.Sets[i].Options)
		for j := range out.Sets[i].Options {
			if out.Sets[i].Options[j].ID == id {
				out.Sets[i].Options[j].Default = v
			}
		}
	}
	return &out
}

// Errors the API turns into answers.
var (
	// ErrInvalid is a value the option is not held to; the message says why.
	ErrInvalid = errors.New("not valid")
	// ErrDenied refuses a change to who may not make it.
	ErrDenied = errors.New("not allowed")
	// ErrNotFound is an option or a set there is not.
	ErrNotFound = errors.New("no such option")
	// ErrChanged refuses a save over a newer version.
	ErrChanged = errors.New("changed since it was read; reload and try again")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

func rawOf(v any) json.RawMessage {
	if r, ok := v.(json.RawMessage); ok {
		return r
	}
	b, _ := json.Marshal(v)
	return b
}

// Default is the option's default as JSON.
func (o Option) DefaultValue() json.RawMessage { return rawOf(o.Default) }

// clean is a value without what Clean takes out of it, or the choices
// that are retired.
func (o Option) clean(raw json.RawMessage) json.RawMessage {
	if len(o.Retired) > 0 {
		var list []string
		if raw == nil || json.Unmarshal(raw, &list) != nil || !slices.ContainsFunc(list, func(v string) bool { return slices.Contains(o.Retired, v) }) {
			return raw
		}
		return rawOf(append([]string{}, slices.DeleteFunc(list, func(v string) bool { return slices.Contains(o.Retired, v) })...))
	}
	var was string
	if o.Clean == nil || raw == nil || json.Unmarshal(raw, &was) != nil {
		return raw
	}
	if now := o.Clean(was); now != was {
		return rawOf(now)
	}
	return raw
}

func (o Option) maxLen() int {
	if o.MaxLen > 0 {
		return o.MaxLen
	}
	return DefaultMaxLen
}

// number is a bound as people read it.
func number(v float64) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	whole, frac, dot := strings.Cut(s, ".")
	for i := len(whole) - 3; i > 0 && whole[i-1] != '-'; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if dot {
		return whole + "." + frac
	}
	return whole
}

// Check says what is wrong with a value: its type, then the range or the
// choices it is held to. What depends on other options, or on what is in
// the console, is the service's to check.
func (o Option) Check(raw json.RawMessage) error {
	if err := o.checkType(raw); err != nil {
		return err
	}
	switch o.Kind {
	case Int, Number:
		var v float64
		_ = json.Unmarshal(raw, &v)
		if math.IsNaN(v) || math.IsInf(v, 0) || o.Bounded && (v < o.Min || v > o.Max) {
			return invalid("%s is %s to %s%s", o.Name, number(o.Min), number(o.Max), unitOf(o.Unit))
		}
	case Text, Lines:
		var v string
		_ = json.Unmarshal(raw, &v)
		if utf8.RuneCountInString(v) > o.maxLen() {
			return invalid("%s is at most %d characters", o.Name, o.maxLen())
		}
		if o.Kind == Text && strings.ContainsAny(v, "\r\n\x00") {
			return invalid("%s is one line", o.Name)
		}
	case Choice:
		var v string
		_ = json.Unmarshal(raw, &v)
		if o.From == "" && !o.chooses(v) {
			return invalid("%s is %s", o.Name, o.choiceWords())
		}
		if utf8.RuneCountInString(v) > o.maxLen() {
			return invalid("%s is at most %d characters", o.Name, o.maxLen())
		}
	case Choices:
		var list []string
		_ = json.Unmarshal(raw, &list)
		for i, v := range list {
			if !o.chooses(v) || slices.Contains(list[:i], v) {
				return invalid("%s is a list, each once, of %s", o.Name, o.choiceWords())
			}
		}
	case Items:
		var m map[string]bool
		_ = json.Unmarshal(raw, &m)
		if len(m) > o.maxLen() {
			return invalid("%s has at most %d entries", o.Name, o.maxLen())
		}
	}
	return nil
}

func unitOf(u string) string {
	if u == "" {
		return ""
	}
	return " " + u
}

func (o Option) chooses(v string) bool {
	return slices.ContainsFunc(o.Choices, func(c ChoiceOf) bool { return c.Value == v })
}

func (o Option) choiceWords() string {
	words := make([]string, len(o.Choices))
	for i, c := range o.Choices {
		words[i] = strconv.Quote(c.Value)
	}
	return strings.Join(words, ", ")
}

// checkType says whether a value is of the option's kind.
func (o Option) checkType(raw json.RawMessage) error {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return invalid("%s has no value", o.Name)
	}
	var err error
	what := ""
	switch o.Kind {
	case Bool:
		what, err = "true or false", json.Unmarshal(raw, new(bool))
	case Int:
		// A whole number however it is written: PostgreSQL gives 5 back as
		// it was written.
		var v float64
		what = "a whole number"
		if err = json.Unmarshal(raw, &v); err == nil && (v != math.Trunc(v) || math.Abs(v) > 1<<53) {
			err = errors.New("not whole")
		}
	case Number:
		what, err = "a number", json.Unmarshal(raw, new(float64))
	case Text, Lines, Choice:
		what, err = "a text", json.Unmarshal(raw, new(string))
	case Choices:
		what, err = "a list of texts", json.Unmarshal(raw, new([]string))
	case Items:
		what, err = "each item's id with true or false", json.Unmarshal(raw, new(map[string]bool))
	default:
		return fmt.Errorf("the option %s is of no kind there is, %q", o.ID, o.Kind)
	}
	if err != nil {
		return invalid("%s is %s", o.Name, what)
	}
	return nil
}

// same says two values are one value: the numbers by what they are, the
// maps whatever their order, and no list as an empty one.
func same(a, b json.RawMessage) bool { return bytes.Equal(canon(a), canon(b)) }

func canon(raw json.RawMessage) []byte {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return raw
	}
	b, _ := json.Marshal(v)
	return b
}
