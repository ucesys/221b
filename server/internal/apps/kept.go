package apps

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"helm.sh/helm/v4/pkg/strvals"

	"github.com/ucesys/221b/server/internal/kube"
)

// What an application keeps that nobody is shown (check-27). Its values
// and its parameters go out with their credentials masked, and a
// placeholder sent back, or a part that is not sent, keeps what is hidden.
// Every save and every Watson line that uses them goes through Settings:
// what is kept must be masked again, by the same rule (kube.Masking), in
// the values alone, which the editor shows, and in what would be deployed,
// the parameters over the values, which the release shows. A typed value
// is never compared with a hidden one.

// Settings are the values, the parameters and a command's parameters an
// application would be deployed with, and which of them were kept without
// being shown.
type Settings struct {
	// text is the values file, values what it says.
	text   string
	values map[string]any
	// masks is what masks them, when it was worked out.
	masks  *kube.Masking
	kept   map[string]bool
	params []setting
}

// setting is one key=value of a parameter, which can hold several.
type setting struct {
	text string
	// command says that it is of the command's parameters, and param which
	// parameter it is a part of.
	command bool
	param   int
	// id is the saved one this is, when its value is kept hidden.
	id string
	// alone is what it sets.
	alone map[string]any
}

// Saved are an application's settings as they are: all that is hidden is
// kept.
func Saved(values string, params, command []string) Settings {
	s := SavedOver(readable(values), params, command)
	s.text = values
	return s
}

// MaskParams are an application's parameters, and those of a command of
// it, with the hidden values masked, as people see them or as agents do.
func MaskParams(values string, params, command []string, people bool) (shown, shownCommand []string) {
	shown, shownCommand, _ = MaskParamsAt(values, params, command, people)
	return shown, shownCommand
}

// MaskParamsAt is MaskParams with the places of what it masked, by which
// people may ask to see one (RevealParam): the command's where there are
// command's parameters, the application's own otherwise. A place is a JSON
// pointer, as a masked value's is (kube.MaskedPlaces): which key=value of
// the parameters it is, from 0, and its key.
func MaskParamsAt(values string, params, command []string, people bool) (shown, shownCommand, places []string) {
	s := paramsOver(values, params, command)
	n := 0
	for i, hidden := range s.hidden(people) {
		if s.params[i].command != (command != nil) {
			if hidden {
				s.params[i].mask()
			}
			continue
		}
		if hidden {
			if at := paramPlace(n, keyOf(s.params[i].text)); len(at) <= kube.MaxPlace {
				places = append(places, at)
			}
			s.params[i].mask()
		}
		n++
	}
	return join(s.params, false), join(s.params, true), places
}

// RevealParam is what people see masked at a place MaskParamsAt gave, of
// an application's parameters, or of a command's when command is not nil:
// the text it sets, or what is written after its key when it sets more
// than one, or no text. Anywhere else it is kube.ErrNotMasked.
func RevealParam(values string, params, command []string, place string) (string, error) {
	s := paramsOver(values, params, command)
	n := 0
	for i, hidden := range s.hidden(true) {
		p := s.params[i]
		if p.command != (command != nil) {
			continue
		}
		if paramPlace(n, keyOf(p.text)) != place {
			n++
			continue
		}
		text := p.value()
		switch {
		case !hidden || text == kube.MaskedValue:
			return "", kube.ErrNotMasked
		case len(text) > kube.MaxRevealed:
			return "", kube.ErrTooLong
		}
		return text, nil
	}
	return "", kube.ErrNotMasked
}

// paramsOver are parameters, and a command's, over a values file, to be
// masked.
func paramsOver(values string, params, command []string) Settings {
	s := Settings{params: append(split(params, false), split(command, true)...)}
	if len(s.params) > 0 {
		s.values = readable(values)
	}
	return s
}

// paramPlace is the place of the n-th key=value of some parameters.
func paramPlace(n int, key string) string {
	return "/" + strconv.Itoa(n) + "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(key)
}

// mask puts the placeholder in the place of what a parameter sets.
func (p *setting) mask() { p.text = keyOf(p.text) + "=" + kube.MaskedValue }

// value is what a parameter sets: the text itself when it is one text, as
// the chart gets it, else what is written after its key.
func (p setting) value() string {
	var leaves []any
	kube.Leaves(p.alone, func(_ []string, v any) { leaves = append(leaves, v) })
	if len(leaves) == 1 {
		if text, ok := leaves[0].(string); ok {
			return text
		}
	}
	if _, after, ok := strings.Cut(p.text, "="); ok {
		return after
	}
	return p.text
}

// readable is what a values file says, and nothing when it cannot be read.
func readable(values string) map[string]any {
	vals, err := Values(values, nil)
	if err != nil {
		return map[string]any{}
	}
	return vals
}

// SavedOver is Saved for values read already: a second values file's too.
func SavedOver(values map[string]any, params, command []string) Settings {
	if values == nil {
		values = map[string]any{}
	}
	s := Settings{values: values, masks: kube.NewMasking(values), kept: map[string]bool{}, params: append(split(params, false), split(command, true)...)}
	for _, h := range s.masks.Hidden() {
		s.kept[placeKey(h.Place)] = true
	}
	for i, hidden := range s.hidden(false) {
		if hidden {
			s.params[i].id = strconv.Itoa(i)
		}
	}
	return s
}

// Values are the values file's text.
func (s Settings) Values() string { return s.text }

// Params are the parameters, and Command the command's.
func (s Settings) Params() []string  { return join(s.params, false) }
func (s Settings) Command() []string { return join(s.params, true) }

// Change is the settings with what was sent in their place, nil for what
// was not sent, and each placeholder put back; it is an error when one
// cannot be, or when something kept would no longer be masked as it was.
func (s Settings) Change(values *string, params, command []string) (Settings, error) {
	next := s
	var no refusals
	if values != nil {
		next.text, next.values, next.kept = *values, nil, map[string]bool{}
		sent, err := Values(*values, nil)
		if err != nil {
			return s, err
		}
		was := s.masks
		back := restorer{no: &no, kept: map[string][]string{}}
		next.values, _ = back.value(sent, view{s.values, was.View(false), was.View(true)}, true, nil, "").(map[string]any)
		if next.values == nil {
			next.values = map[string]any{}
		}
		if len(back.kept) > 0 {
			next.text = ValuesYAML(next.values)
		}
		for key := range back.kept {
			next.kept[key] = true
		}
		now := kube.NewMasking(next.values)
		next.masks = now
		for _, place := range back.kept {
			v := at(next.values, place)
			if !was.Keeps(now, kube.Spot{Place: place, Value: v, In: s.values}, kube.Spot{Place: place, Value: v, In: next.values},
				func(p []string) bool { return next.kept[placeKey(p)] }) {
				no.uncovered = append(no.uncovered, nameOf(next.values, place))
			}
		}
	}
	if params != nil || command != nil {
		next.params = nil
		for _, part := range []struct {
			command bool
			sent    []string
		}{{false, params}, {true, command}} {
			old := slices.DeleteFunc(slices.Clone(s.params), func(p setting) bool { return p.command != part.command })
			if part.sent == nil {
				next.params = append(next.params, old...)
				continue
			}
			next.params = append(next.params, restoreParams(split(part.sent, part.command), old, &no)...)
		}
	}
	if err := no.err(); err != nil {
		return s, err
	}
	if err := s.uncovers(next); err != nil {
		return s, err
	}
	return next, nil
}

// compose is what the settings deploy, and what of it was kept hidden: the
// place and where it was kept, "" for the values. Nothing is deployed with
// a parameter that does not fit.
func (s Settings) compose() (map[string]any, map[string]string) {
	doc, _ := copyValue(s.values).(map[string]any)
	marked, _ := copyValue(s.values).(map[string]any)
	if doc == nil {
		doc, marked = map[string]any{}, map[string]any{}
	}
	kube.Leaves(s.values, func(place []string, _ any) {
		if s.kept[placeKey(place)] {
			put(marked, place, keptFrom(""))
		}
	})
	for _, p := range s.params {
		fits := strvals.ParseInto(p.text, doc) == nil
		if strvals.ParseInto(p.text, marked) == nil && fits && p.id != "" {
			kube.Leaves(p.alone, func(place []string, _ any) { put(marked, place, keptFrom(p.id)) })
		}
	}
	marks := map[string]string{}
	kube.Leaves(marked, func(place []string, v any) {
		if from, ok := v.(keptFrom); ok {
			marks[placeKey(place)] = string(from)
		}
	})
	return doc, marks
}

// masking is what masks what compose gave.
func (s Settings) masking(doc map[string]any) *kube.Masking {
	if len(s.params) == 0 && s.masks != nil {
		return s.masks
	}
	return kube.NewMasking(doc)
}

// keptFrom stands for a kept value: which one it is.
type keptFrom string

// hidden says of each parameter whether its value is hidden from people,
// or from agents, who see no more than people: a part of it is masked by
// itself, or would be where it is set.
func (s Settings) hidden(people bool) []bool {
	out := make([]bool, len(s.params))
	if len(s.params) == 0 {
		return out
	}
	doc, _ := s.compose()
	all := kube.NewMasking(doc)
	for i, p := range s.params {
		out[i] = p.alone == nil || p.byItself(true) || !people && p.byItself(false)
		kube.Leaves(p.alone, func(place []string, v any) {
			spot := kube.Spot{Place: place, Value: v, In: p.alone, Unknown: true}
			out[i] = out[i] || all.Masks(spot, true) || !people && all.Masks(spot, false)
		})
	}
	return out
}

// byItself says whether a part of what a parameter sets is masked
// whatever is beside it.
func (p setting) byItself(people bool) bool {
	found := false
	alone := kube.NewMasking(p.alone)
	kube.Leaves(p.alone, func(place []string, v any) {
		found = found || alone.Masks(kube.Spot{Place: place, Value: v, In: p.alone}, people)
	})
	return found
}

// uncovers is an error when something next keeps of s would no longer be
// masked as it was: in what is deployed, or among the parameters.
func (s Settings) uncovers(next Settings) error {
	var no refusals
	was, marks := s.compose()
	is, kept := next.compose()
	wasMasking, isMasking := s.masking(was), next.masking(is)
	same := func(p []string) bool {
		key := placeKey(p)
		from, ok := marks[key]
		now, still := kept[key]
		return ok && still && from == now
	}
	kube.Leaves(is, func(place []string, v any) {
		key := placeKey(place)
		from, ok := kept[key]
		if !ok {
			return
		}
		before, in, held := wasMasking, was, same
		if old, ok := marks[key]; !ok || old != from {
			// Something was over it: what masked it is where it was kept.
			if from != "" {
				// Of a parameter, below.
				return
			}
			before, in, held = s.masks, s.values, func(p []string) bool {
				from, ok := kept[placeKey(p)]
				return ok && from == ""
			}
		}
		if !before.Keeps(isMasking, kube.Spot{Place: place, Value: v, In: in, Unknown: from != ""}, kube.Spot{Place: place, Value: v, In: is, Unknown: from != ""}, held) {
			no.uncovered = append(no.uncovered, nameOf(is, place))
		}
	})
	for _, p := range next.params {
		if p.id == "" || p.alone == nil || p.byItself(false) && p.byItself(true) {
			continue
		}
		kube.Leaves(p.alone, func(place []string, v any) {
			key := placeKey(place)
			spot := func(marks map[string]string) kube.Spot {
				from, ok := marks[key]
				return kube.Spot{Place: place, Value: v, In: p.alone, Unknown: true, Over: !ok || from != p.id}
			}
			if !wasMasking.Keeps(isMasking, spot(marks), spot(kept), same) {
				no.uncovered = append(no.uncovered, keyOf(p.text))
			}
		})
	}
	return no.err()
}

// refusals are the fields whose placeholder cannot be put back, by why.
type refusals struct{ missing, partial, moved, uncovered []string }

// err names the fields, never a value.
func (r refusals) err() error {
	var out []string
	say := func(fields []string, one, more, why string) {
		if len(fields) == 0 {
			return
		}
		slices.Sort(fields)
		fields = slices.Compact(fields)
		what := more
		if len(fields) == 1 {
			what = one
		}
		if n := len(fields); n > 10 {
			fields = append(fields[:10:10], fmt.Sprintf("%d more", n-10))
		}
		out = append(out, strings.Join(fields, ", ")+" "+what+why)
	}
	say(r.missing, "still holds", "still hold", " the masked placeholder, and the console keeps no value there: type the value")
	say(r.partial, "holds", "hold", " the masked placeholder and more: leave the placeholder alone to keep the value, or type all of it")
	say(r.moved, "is", "are", " in a list whose entries moved or went, so its masked value may be another entry's: put the entries back in their order, or type the value")
	say(r.uncovered, "is", "are", " masked because of what is beside it or elsewhere in the values, and would not be masked the same way after this change: type the value, or leave what it is masked for")
	if len(out) == 0 {
		return nil
	}
	return errors.New(strings.Join(out, ". "))
}

// restorer puts values back for placeholders, and keeps their places.
type restorer struct {
	no   *refusals
	kept map[string][]string
}

// view is a kept value, and how agents and people see it.
type view struct{ real, agents, people any }

// value is what was sent, with the placeholders replaced by what was kept
// there. There is nothing for one where nothing is masked.
func (r *restorer) value(sent any, old view, found bool, place []string, name string) any {
	switch x := sent.(type) {
	case string:
		switch {
		case !strings.Contains(x, kube.MaskedValue):
		case found && (old.people == any(x) && old.real == any(x)):
			// Kept as it is, and nothing is behind it.
		case x != kube.MaskedValue:
			r.no.partial = append(r.no.partial, name)
		case !found || old.agents != any(kube.MaskedValue) && old.people != any(kube.MaskedValue):
			r.no.missing = append(r.no.missing, name)
		default:
			r.kept[placeKey(place)] = place
			return old.real
		}
	case map[string]any:
		real, _ := old.real.(map[string]any)
		agents, _ := old.agents.(map[string]any)
		people, _ := old.people.(map[string]any)
		out := make(map[string]any, len(x))
		for k, v := range x {
			_, ok := real[k]
			out[k] = r.value(v, view{real[k], agents[k], people[k]}, ok, append(place[:len(place):len(place)], k), strings.TrimPrefix(name+"."+k, "."))
		}
		return out
	case []any:
		real, _ := old.real.([]any)
		agents, _ := old.agents.([]any)
		people, _ := old.people.([]any)
		moved := movedIn(x, agents, people)
		out := make([]any, len(x))
		for i, v := range x {
			item, ok, at := view{}, i < len(real), fmt.Sprintf("%s[%d]", name, i)
			if ok {
				item = view{real[i], agents[i], people[i]}
			}
			if ok && moved(i) {
				names := len(r.no.missing)
				out[i] = (&restorer{no: r.no, kept: map[string][]string{}}).value(v, view{}, false, nil, at)
				r.no.moved = append(r.no.moved, r.no.missing[names:]...)
				r.no.missing = r.no.missing[:names]
				continue
			}
			out[i] = r.value(v, item, ok, append(place[:len(place):len(place)], strconv.Itoa(i)), at)
		}
		return out
	}
	return sent
}

// movedIn says of an entry of a list as it was sent whether it may be
// another entry of the list as it was shown: it is not what is shown at
// its place, and it is what is shown at another, or the list is shorter.
// Only what is shown is compared. Where an entry holds no placeholder it
// makes no difference.
func movedIn(sent, agents, people []any) func(i int) bool {
	var shown map[string]bool
	return func(i int) bool {
		is := entry(sent, i)
		if i < len(agents) && (is == entry(agents, i) || is == entry(people, i)) {
			return false
		}
		if len(sent) < len(agents) {
			return true
		}
		if shown == nil {
			shown = map[string]bool{}
			for j := range agents {
				shown[entry(agents, j)], shown[entry(people, j)] = true, true
			}
		}
		return shown[is]
	}
}

// entry is an entry of a list as JSON, with the flag an argument follows.
func entry(list []any, i int) string {
	what := []any{list[i]}
	if i > 0 && kube.IsSecretFlag(list[i-1]) {
		what = append(what, list[i-1])
	}
	b, _ := json.Marshal(what)
	return string(b)
}

// restoreParams puts back what the placeholders in parameters hid. One is
// found by its key: the same one of those with it, where there are as many
// as before, or the only one that is hidden.
func restoreParams(sent, old []setting, no *refusals) []setting {
	by := map[string][]setting{}
	for _, p := range old {
		by[keyOf(p.text)] = append(by[keyOf(p.text)], p)
	}
	all, asked := map[string]int{}, map[string]int{}
	for _, p := range sent {
		all[keyOf(p.text)]++
		if p.text == keyOf(p.text)+"="+kube.MaskedValue {
			asked[keyOf(p.text)]++
		}
	}
	nth := map[string]int{}
	for i, p := range sent {
		key := keyOf(p.text)
		n := nth[key]
		nth[key]++
		if !strings.Contains(p.text, kube.MaskedValue) {
			continue
		}
		if p.text != key+"="+kube.MaskedValue {
			no.partial = append(no.partial, key)
			continue
		}
		was := by[key]
		hidden := slices.DeleteFunc(slices.Clone(was), func(p setting) bool { return p.id == "" })
		var from setting
		switch {
		case len(was) == all[key]:
			from = was[n]
		case len(hidden) == 1 && asked[key] == 1:
			from = hidden[0]
		}
		if from.id == "" {
			no.missing = append(no.missing, key)
			continue
		}
		sent[i].text, sent[i].alone, sent[i].id = from.text, from.alone, from.id
	}
	return sent
}

// split takes parameters apart, each into the key=value it holds.
func split(params []string, command bool) []setting {
	var out []setting
	for i, p := range params {
		for _, text := range splitParam(p) {
			out = append(out, setting{text: text, command: command, param: i, alone: alone(text)})
		}
	}
	return out
}

// join puts the parameters, or the command's, together again.
func join(settings []setting, command bool) []string {
	var out []string
	last := -1
	for _, p := range settings {
		switch {
		case p.command != command:
		case p.param == last:
			out[len(out)-1] += "," + p.text
		default:
			out, last = append(out, p.text), p.param
		}
	}
	return out
}

// alone is what a parameter sets by itself, nil when it cannot be read.
func alone(param string) map[string]any {
	out := map[string]any{}
	if strvals.ParseInto(param, out) != nil {
		return nil
	}
	return out
}

// splitParam splits a parameter at the commas between its key=value, and
// leaves one whole whose parts would not set what it sets.
func splitParam(p string) []string {
	if !strings.Contains(p, ",") {
		return []string{p}
	}
	var parts []string
	start, key, list := 0, true, false
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c == '\\':
			i++
		case key && c == '=':
			key = false
			list = i+1 < len(p) && p[i+1] == '{'
		case list && c == '}':
			list = false
		case !list && !key && c == ',':
			parts = append(parts, p[start:i])
			start, key = i+1, true
		}
	}
	if start < len(p) {
		parts = append(parts, p[start:])
	}
	one := map[string]any{}
	for _, part := range parts {
		if strvals.ParseInto(part, one) != nil {
			return []string{p}
		}
	}
	if strings.Join(parts, ",") != p || !reflect.DeepEqual(alone(p), one) {
		return []string{p}
	}
	return parts
}

// keyOf is a parameter's key: all before its first equals sign, and
// nothing that can be a part of its value.
func keyOf(param string) string {
	key, _, ok := strings.Cut(param, "=")
	if !ok {
		return "a parameter without ="
	}
	return key
}

// placeKey is a place as a key of a map.
func placeKey(place []string) string {
	b, _ := json.Marshal(place)
	return string(b)
}

// nameOf is a place as people read it: env[0].value.
func nameOf(values any, place []string) string {
	out := ""
	for _, part := range place {
		switch x := values.(type) {
		case []any:
			out += "[" + part + "]"
			values = at(x, []string{part})
		default:
			out = strings.TrimPrefix(out+"."+part, ".")
			values = at(x, []string{part})
		}
	}
	return out
}

// at is the value at a place, or nil.
func at(values any, place []string) any {
	for _, part := range place {
		switch x := values.(type) {
		case map[string]any:
			values = x[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			values = x[i]
		default:
			return nil
		}
	}
	return values
}

// put sets the value at a place that is there.
func put(values any, place []string, v any) {
	if len(place) == 0 {
		return
	}
	last := place[len(place)-1]
	switch x := at(values, place[:len(place)-1]).(type) {
	case map[string]any:
		x[last] = v
	case []any:
		if i, err := strconv.Atoi(last); err == nil && i >= 0 && i < len(x) {
			x[i] = v
		}
	}
}
