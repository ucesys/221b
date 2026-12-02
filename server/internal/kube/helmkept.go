package kube

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Helm values that are kept without being shown (check-27). Someone who
// changes values keeps a masked one by leaving its placeholder, or by not
// sending it. It may be masked for what stands beside it, which they can
// change: so it is kept only where it is masked again by the same kind of
// rule, for people (ShowValues) and for agents (MaskValues) alike.

// why is what masks a value.
type why struct {
	// rule is "itself" for the keys above it or what it holds, whatever is
	// beside it; else the entries that name a credential and the flags
	// beside it, by how deep they are: "name 1,flag 3,".
	rule string
	// With no rule: elsewhere is for a setting that holds a credential
	// found elsewhere in the values, or one of too many settings; for
	// people alone. unknown is for a value whose rule may not be in these
	// values (Spot.Unknown).
	elsewhere, unknown bool
}

func (w why) masks() bool { return w.rule != "" || w.elsewhere || w.unknown }

// Masking says what masks each of the values it was made of.
type Masking struct {
	values map[string]any
	// agents and people are the masked copies.
	agents, people any
	// own are the credentials a people's setting is compared with, owners
	// where each is, and tooMany says there is too much for people to be
	// shown settings (walkShown).
	walked  bool
	own     []string
	owners  map[string][][]string
	tooMany bool
}

// NewMasking is for what is masked in values, for people and agents. What
// it needs is worked out when it is asked for, so one goroutine asks.
func NewMasking(values map[string]any) *Masking {
	return &Masking{values: values}
}

// Spot is a value in values: its place, and the values, or a part of
// them, it was given in.
type Spot struct {
	Place []string
	Value any
	// In says which of the parts of Place are keys and which are numbers
	// of a list.
	In map[string]any
	// Unknown says that what decides about the value may be elsewhere than
	// in the values: the name beside a value, or what is before it in its
	// list, that is not there counts as one that masks it.
	Unknown bool
	// Over says that the value is not in the values: another one is set at
	// its place.
	Over bool
}

// Masks says whether the value would be masked at its place.
func (m *Masking) Masks(s Spot, people bool) bool { return m.why(s, people).masks() }

// Hidden are the values masked for agents or for people.
func (m *Masking) Hidden() []Spot {
	var out []Spot
	Leaves(m.values, func(place []string, v any) {
		if hides(m.View(false), place, v) || hides(m.View(true), place, v) {
			out = append(out, Spot{Place: place, Value: v, In: m.values})
		}
	})
	return out
}

// Keeps says whether next, which holds the value m has at a place, masks
// it as m does. kept says whether next holds what m has at another place
// for the same reason: it was kept, never typed. What is typed decides
// nothing here, or the answer would say whether it is the hidden value, or
// a part of it.
func (m *Masking) Keeps(next *Masking, was, is Spot, kept func(place []string) bool) bool {
	_, _, before, missing := only(was.In, m.values, was.Place, was.Value, 0)
	_, _, after, still := only(is.In, next.values, is.Place, is.Value, 0)
	// With the same beside it, the rule is the same, but for a credential
	// elsewhere, which is only looked for where people see settings.
	same := before == after && (missing && was.Unknown) == (still && is.Unknown)
	for _, people := range []bool{false, true} {
		// The masked copies have the last word, where they have the value.
		if !was.Over && !is.Over && hides(m.View(people), was.Place, was.Value) && !hides(next.View(people), is.Place, is.Value) {
			return false
		}
		if same && (!people || !slices.ContainsFunc(was.Place, opens)) {
			continue
		}
		w := m.why(was, people)
		if !w.masks() {
			continue
		}
		n := next.why(is, people)
		if n.rule != w.rule || w.unknown && !n.unknown {
			return false
		}
		// With too many, people see no settings at all.
		next.walk()
		if w.elsewhere && !next.tooMany && (m.tooMany || !m.hiddenBy(was.Value, func(place []string) bool { return kept(place) && next.owns(place) })) {
			return false
		}
	}
	return true
}

// opens says whether people may see settings at or below a key of this
// name.
func opens(key string) bool { return key == existingSecret || opened(key) }

// walk works out own and tooMany. A value asked about need not be in the
// values, so they count also where nothing there is a setting.
func (m *Masking) walk() {
	if !m.walked {
		first := &masker{people: true}
		first.mask(m.values, "")
		m.own, m.walked = distinct(first.own), true
		m.tooMany = len(m.own) > maxKnown || first.opened > maxOpened
	}
}

// View is the values as people, or agents, see them.
func (m *Masking) View(people bool) any {
	var paths []string
	if people {
		if m.people == nil {
			m.people = ShowValues(m.values, "", &paths)
		}
		return m.people
	}
	if m.agents == nil {
		m.agents = MaskValues(m.values, "", &paths)
	}
	return m.agents
}

// why is what masks a value.
func (m *Masking) why(s Spot, people bool) why {
	bare, at, _, _ := only(s.In, nil, s.Place, s.Value, 0)
	if masksOnly(bare, at, s.Value, people) {
		return why{rule: "itself"}
	}
	near, at, beside, unknown := only(s.In, m.values, s.Place, s.Value, 0)
	if beside != "" && masksOnly(near, at, s.Value, people) {
		return why{rule: beside}
	}
	w := why{unknown: s.Unknown && unknown}
	// A setting that only people are shown.
	if text, ok := s.Value.(string); people && ok && m.why(s, false).rule != "" {
		m.walk()
		w.elsewhere = m.tooMany || holdsAny(text, m.own)
	}
	return w
}

// only is the values with nothing but the one at a place, whose keys are
// those of in, and where it then is. With values, the names and the flags
// that stand beside it in them and name a credential stay too: beside
// says which, and unknown that one may be missing.
func only(in, values any, place []string, v any, depth int) (out any, at []string, beside string, unknown bool) {
	if len(place) == 0 {
		return v, nil, "", false
	}
	part := place[0]
	if list, ok := in.([]any); ok {
		i, err := strconv.Atoi(part)
		if err != nil || i < 0 || i >= len(list) {
			return nil, []string{part}, "", false
		}
		there, _ := values.([]any)
		var next, before any
		if i < len(there) {
			next = there[i]
		}
		if i > 0 && i-1 < len(there) {
			before = there[i-1]
		}
		child, at, beside, unknown := only(list[i], next, place[1:], v, depth+1)
		if _, text := child.(string); text && len(place) == 1 && i > 0 && before == nil {
			unknown = true
		}
		if values != nil && secretFlag(before) {
			return []any{before, child}, append([]string{"1"}, at...), fmt.Sprintf("flag %d,", depth) + beside, unknown
		}
		return []any{child}, append([]string{"0"}, at...), beside, unknown
	}
	obj, _ := in.(map[string]any)
	there, _ := values.(map[string]any)
	child, at, beside, unknown := only(obj[part], there[part], place[1:], v, depth+1)
	one := map[string]any{part: child}
	if part == "value" {
		switch name := there["name"].(type) {
		case nil:
			unknown = true
		case string:
			if values != nil && credentialKey(name) {
				one["name"] = name
				beside = fmt.Sprintf("name %d,", depth) + beside
			}
		}
	}
	return one, append([]string{part}, at...), beside, unknown
}

// masksOnly says whether the value at a place is masked in values that
// only makes.
func masksOnly(values any, at []string, v any, people bool) bool {
	m := &masker{people: people}
	return hides(m.mask(values, ""), at, v)
}

// hides says whether the value v, at a place, is masked in a masked copy.
func hides(masked any, place []string, v any) bool {
	for _, part := range place {
		var ok bool
		if masked, ok = step(masked, part); !ok {
			return false
		}
	}
	return masked == any(MaskedValue) && v != any(MaskedValue)
}

// holdsAny says whether a setting holds a credential, as masker.shows
// has it.
func holdsAny(s string, known []string) bool {
	return slices.ContainsFunc(known, func(k string) bool { return s == k || replaceable(k) && strings.Contains(s, k) })
}

// hiddenBy says whether the value holds a credential found at a place
// that counts.
func (m *Masking) hiddenBy(v any, counts func(place []string) bool) bool {
	if m.owners == nil {
		m.owners = map[string][][]string{}
		Leaves(m.values, func(place []string, k any) {
			if hides(m.View(true), place, k) && m.owns(place) {
				m.owners[valueText(k)] = append(m.owners[valueText(k)], place)
			}
		})
	}
	s, _ := v.(string)
	for k, places := range m.owners {
		if holdsAny(s, []string{k}) && slices.ContainsFunc(places, counts) {
			return true
		}
	}
	return false
}

// owns says whether the value at a place is one that settings are
// compared with.
func (m *Masking) owns(place []string) bool {
	var v any = m.values
	for _, part := range place {
		var ok bool
		if v, ok = step(v, part); !ok {
			return false
		}
	}
	near, _, _, _ := only(m.values, m.values, place, v, 0)
	one := &masker{people: true}
	one.mask(near, "")
	return slices.Contains(one.own, valueText(v))
}

// valueText is a value as the masker keeps it.
func valueText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Leaves calls f with each value in values that holds no others, but for
// null, and its place; keys in order.
func Leaves(values any, f func(place []string, v any)) {
	var walk func(v any, at []string)
	walk = func(v any, at []string) {
		switch x := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				walk(x[k], append(at[:len(at):len(at)], k))
			}
		case []any:
			for i, e := range x {
				walk(e, append(at[:len(at):len(at)], strconv.Itoa(i)))
			}
		case nil:
		default:
			f(at, v)
		}
	}
	walk(values, nil)
}

// IsSecretFlag says whether an argument is a flag after which the next
// argument is masked.
func IsSecretFlag(v any) bool { return secretFlag(v) }
