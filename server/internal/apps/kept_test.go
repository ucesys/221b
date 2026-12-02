package apps

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/kube"
)

// shownOf is all that people, or agents, are shown of an application: its
// values, its parameters, its command's, and the values it deploys, which
// are none when a parameter does not fit.
func shownOf(t *testing.T, s Settings, people bool) string {
	t.Helper()
	mask := kube.MaskValues
	if people {
		mask = kube.ShowValues
	}
	var paths []string
	file, err := Values(s.Values(), nil)
	if err != nil {
		t.Fatal(err)
	}
	params, command := MaskParams(s.Values(), s.Params(), s.Command(), people)
	deployed, err := Values(s.Values(), append(append([]string{}, s.Params()...), s.Command()...))
	if err != nil {
		deployed = nil
	}
	b, err := json.Marshal([]any{mask(file, "", &paths), params, command, mask(deployed, "", &paths)})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// unsureOf are what hidden parameters set that is hidden only because what
// is beside it is not known, or is beside something hidden in a
// parameter: the release shows it if nothing there masks it.
func unsureOf(s Settings) string {
	doc, _ := s.compose()
	all := kube.NewMasking(doc)
	var out []string
	for _, p := range s.params {
		kube.Leaves(p.alone, func(place []string, v any) {
			if !all.Masks(kube.Spot{Place: place, Value: v, In: p.alone}, true) {
				out = append(out, fmt.Sprint(v))
			}
		})
	}
	return strings.Join(out, " ")
}

// chaos makes values, parameters and changes of them at random, of the
// names and flags that decide what is masked.
type chaos struct {
	*rand.Rand
	secret int
}

// chaosRuns is how many applications are tried; 160,000 were on December
// 1, 2026.
const chaosRuns = 250

var (
	chaosKeys  = []string{"name", "value", "password", "auth", "env", "args", "group", "existingSecret", "authorization", "mode", "host", "url", "users"}
	chaosNames = []string{"DB_PASSWORD", "API_TOKEN", "NOTE", "MODE", "--password", "--token", "--note", "", "x"}
)

func (c *chaos) pick(of []string) string { return of[c.Intn(len(of))] }

// word is a credential, which may read as a name, a part of an address,
// or be one found elsewhere again.
func (c *chaos) word() string {
	if c.secret == 0 || c.Intn(4) != 0 {
		c.secret++
	}
	w := fmt.Sprintf("zebraword%c", 'a'+rune((c.secret-1)%26))
	switch c.Intn(6) {
	case 0:
		return "https://" + w + ".example.com"
	case 1:
		return "postgres://app:" + w + "@db.example.com/app"
	}
	return w
}

func (c *chaos) value(depth int) any {
	switch n := c.Intn(10); {
	case depth > 0 && n < 4:
		out := map[string]any{}
		for range 1 + c.Intn(3) {
			k := c.pick(chaosKeys)
			out[k] = c.value(depth - 1)
			if k == "value" && c.Intn(3) > 0 {
				out["name"] = c.pick(chaosNames)
			}
		}
		return out
	case depth > 0 && n < 7:
		out := []any{}
		for range 1 + c.Intn(4) {
			if c.Intn(3) == 0 {
				out = append(out, c.pick(chaosNames), c.word())
			} else {
				out = append(out, c.value(depth-1))
			}
		}
		return out
	case n == 7:
		return c.pick(chaosNames)
	}
	return c.word()
}

func (c *chaos) place() string {
	k := c.pick(chaosKeys)
	for range c.Intn(3) {
		if c.Intn(3) == 0 {
			k += "[" + strconv.Itoa(c.Intn(3)) + "]"
		} else {
			k += "." + c.pick(chaosKeys)
		}
	}
	return k
}

func (c *chaos) params() []string {
	var out []string
	for range c.Intn(4) {
		p := c.place() + "=" + c.word()
		switch c.Intn(5) {
		case 0:
			p = c.place() + "=" + c.pick(chaosNames)
		case 1:
			p += "," + c.place() + "=" + c.pick(chaosNames)
		case 2:
			p = c.place() + "={" + c.pick(chaosNames) + "," + c.word() + "}"
		}
		out = append(out, p)
	}
	return out
}

// change changes what was shown, as someone who types there can.
func (c *chaos) change(v any, typed string) any {
	if c.Intn(8) == 0 {
		return []any{kube.MaskedValue, typed, c.pick(chaosNames), nil}[c.Intn(4)]
	}
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := map[string]any{}
		for _, k := range keys {
			switch c.Intn(12) {
			case 0:
			case 1:
				out[c.pick(chaosKeys)] = x[k]
			case 2:
				out[k] = x[k]
				out[c.pick(chaosKeys)] = x[k]
			case 3:
				out[k] = c.change(x[k], typed)
			default:
				out[k] = x[k]
				if _, text := x[k].(string); !text || k == "name" && c.Intn(2) == 0 {
					out[k] = c.change(x[k], typed)
				}
			}
		}
		return out
	case []any:
		out := slices.Clone(x)
		switch c.Intn(6) {
		case 0:
			c.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
		case 1:
			out = out[:c.Intn(len(out)+1)]
		case 2:
			out = append([]any{c.pick(chaosNames)}, out...)
		case 3:
			if len(out) > 0 {
				out[c.Intn(len(out))] = c.pick(chaosNames)
			}
		default:
			for i, e := range out {
				if _, text := e.(string); !text {
					out[i] = c.change(e, typed)
				}
			}
		}
		return out
	}
	return v
}

func (c *chaos) changeParams(shown []string, typed string) []string {
	out := slices.Clone(shown)
	for range c.Intn(3) {
		switch n := len(out); {
		case n == 0 || c.Intn(3) == 0:
			out = append(out, c.place()+"="+[]string{kube.MaskedValue, typed, c.pick(chaosNames), "null"}[c.Intn(4)])
		case c.Intn(3) == 0:
			out = slices.Delete(out, 0, 1)
		default:
			i, j := c.Intn(n), c.Intn(n)
			out[i], out[j] = out[j], out[i]
		}
	}
	return append([]string{}, out...)
}

// What nobody was shown stays so, whatever is saved over it; and whether a
// change is saved, and what its refusal says, does not depend on whether
// what is typed is a hidden value (check-27).
func TestNoChangeUncoversWhatIsKept(t *testing.T) {
	saved, refused, hiding := 0, 0, 0
	for seed := range int64(chaosRuns) {
		c := &chaos{Rand: rand.New(rand.NewSource(seed))}
		file, _ := c.value(4).(map[string]any)
		values, params, command := ValuesYAML(file), c.params(), c.params()
		was := Saved(values, params, command)
		shown := map[bool]string{false: shownOf(t, was, false), true: shownOf(t, was, true)}
		// What does not fit now may be shown when it does.
		if _, err := Values(values, append(append([]string{}, params...), command...)); err != nil {
			lenient, _ := was.compose()
			var paths []string
			b, _ := json.Marshal([]any{kube.MaskValues(lenient, "", &paths), kube.ShowValues(lenient, "", &paths)})
			shown[true] += string(b)
			shown[false] += string(b)
		}
		unsure := unsureOf(was)
		hidden := map[bool][]string{}
		for i := range min(c.secret, 26) {
			w := fmt.Sprintf("zebraword%c", 'a'+rune(i))
			if strings.Contains(unsure, w) {
				continue
			}
			for people, text := range shown {
				if !strings.Contains(text, w) {
					hidden[people] = append(hidden[people], w)
				}
			}
		}
		secrets := hidden[true]
		if len(secrets) == 0 {
			continue
		}
		hiding++
		people := seed%4 > 0
		attempt := func(typed string) (Settings, error) {
			c := &chaos{Rand: rand.New(rand.NewSource(seed + 1))}
			mask := kube.MaskValues
			if people {
				mask = kube.ShowValues
			}
			var newValues *string
			var newParams, newCommand []string
			shownParams, shownCommand := MaskParams(values, params, command, people)
			if c.Intn(3) > 0 {
				var paths []string
				view, _ := Values(values, nil)
				changed, _ := c.change(mask(view, "", &paths), typed).(map[string]any)
				text := ValuesYAML(changed)
				newValues = &text
			}
			if c.Intn(3) > 0 {
				newParams = c.changeParams(shownParams, typed)
			}
			if c.Intn(3) == 0 {
				newCommand = c.changeParams(shownCommand, typed)
			}
			return was.Change(newValues, newParams, newCommand)
		}
		next, err := attempt("tigerwordz")
		if err != nil {
			refused++
			if strings.Contains(err.Error(), "zebraword") {
				t.Fatalf("seed %d: the refusal says a value: %v", seed, err)
			}
		} else {
			saved++
			for _, to := range []bool{true, false} {
				// A person may type what only agents are not shown.
				is := shownOf(t, next, to)
				for _, w := range hidden[to] {
					if strings.Contains(is, w) && slices.Contains(hidden[people], w) {
						t.Fatalf("seed %d, to people %v: %s is uncovered\nvalues:\n%s\nparams: %q %q\nshown: %s\n\nafter:\n%s\nparams: %q %q\nshown: %s",
							seed, to, w, values, params, command, shown[to], next.Values(), next.Params(), next.Command(), is)
					}
				}
			}
		}
		for _, guess := range []string{secrets[0], secrets[len(secrets)-1], secrets[0][:6]} {
			_, other := attempt(guess)
			if fmt.Sprint(err) != fmt.Sprint(other) {
				t.Fatalf("seed %d: typing %q answers\n%v\nand another value\n%v\nvalues:\n%s\nparams: %q %q", seed, guess, other, err, values, params, command)
			}
		}
	}
	t.Logf("%d applications that hide something: %d changes saved, %d refused", hiding, saved, refused)
	if saved < chaosRuns/10 || refused < chaosRuns/10 {
		t.Errorf("too few to say: %d saved, %d refused", saved, refused)
	}
}

// Parameters are taken apart only where the parts set what the whole does.
func TestAParameterIsTakenApartAtItsCommas(t *testing.T) {
	for p, want := range map[string][]string{
		"a=1":                  {"a=1"},
		"a=1,b.c=2":            {"a=1", "b.c=2"},
		`a=1\,2,b=3`:           {`a=1\,2`, "b=3"},
		"a={1,2},b=3":          {"a={1,2}", "b=3"},
		`a={1\},2},b=3`:        {`a={1\},2}`, "b=3"},
		"a={1,2}b=3,c=4":       {"a={1,2}b=3", "c=4"},
		"a=x{1,2=3":            {"a=x{1", "2=3"},
		"a=1,":                 {"a=1,"},
		"a=1,word":             {"a=1,word"},
		"a=pass,word=x":        {"a=pass", "word=x"},
		"l[0].name=a,l[0].b=c": {"l[0].name=a", "l[0].b=c"},
		`a\,b=1,c=2`:           {`a\,b=1`, "c=2"},
	} {
		if got := splitParam(p); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", p, got, want)
		}
	}
}

// With so much that people see none of the settings, fewer of them, or
// another credential, uncovers none that was kept.
func TestSettingsHiddenForTheirNumberStayHidden(t *testing.T) {
	var b strings.Builder
	b.WriteString("auth:\n  group: admins\n  more:\n")
	for i := range 1001 {
		fmt.Fprintf(&b, "  - 192.0.2.%d\n", i%250)
	}
	const p = kube.MaskedValue
	many := b.String()
	if s, err := Saved(many, nil, nil).Change(ptr("auth:\n  group: "+p+"\n"), nil, nil); err == nil || !strings.Contains(err.Error(), "auth.group") {
		t.Errorf("kept with fewer settings: %q, %v", s.Values(), err)
	}
	if s, err := Saved(many, nil, nil).Change(ptr("auth:\n  group: "+p+"\npassword: admins\n"), nil, nil); err == nil {
		t.Errorf("kept for a typed credential: %q", s.Values())
	}
	var paths []string
	vals, _ := Values(many, nil)
	shown := ValuesYAML(kube.ShowValues(vals, "", &paths).(map[string]any))
	if strings.Contains(shown, "admins") {
		t.Fatal("the settings are shown")
	}
	s, err := Saved(many, nil, nil).Change(ptr(shown+"other: 1\n"), nil, nil)
	if err != nil || !strings.Contains(s.Values(), "admins") || strings.Contains(s.Values(), p) {
		t.Errorf("left alone: %v", err)
	}
}

func ptr(s string) *string { return &s }

// A refusal names at most ten fields.
func TestARefusalIsShort(t *testing.T) {
	var b strings.Builder
	for i := range 40 {
		fmt.Fprintf(&b, "note%02d: %s\n", i, kube.MaskedValue)
	}
	_, err := Saved("", nil, nil).Change(ptr(b.String()), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "note09, 30 more still hold the masked placeholder") || strings.Contains(err.Error(), "note10") {
		t.Errorf("%v", err)
	}
}
