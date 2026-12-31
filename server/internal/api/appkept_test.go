package api

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kube"
)

// placeholderYAML is the placeholder in the tests below, as it is in YAML.
const placeholderYAML = `•••••• (hidden by 221B)`

// keptApp is an application saved as it is, and ways to read it and to
// change it as its page does.
type keptApp struct {
	t     *testing.T
	c     *http.Client
	url   string
	store apps.Store
}

// fakeSecrets are the credentials of the tests: none may be in an answer.
var fakeSecrets = []string{"FAKE-one-9q8w7e", "FAKE-two-5t4r3e", "fakewordy", "FAKE-three-1z2x3c"}

func keepApp(t *testing.T, rec apps.Record) *keptApp {
	t.Helper()
	srv, c, store := adoptSetup(t)
	return (&keptApp{c: c, url: srv.URL + "/api/v1/apps/web/shop", store: store}).with(t, rec)
}

// with is the same console, with the application as rec has it.
func (a *keptApp) with(t *testing.T, rec apps.Record) *keptApp {
	t.Helper()
	rec.Cluster, rec.Namespace, rec.Name = clusters.LocalID, "web", "shop"
	rec.Source = apps.Source{Repo: "https://git.invalid/example/shop", Ref: "main", RefKind: apps.RefBranch}
	if err := a.store.Delete(context.Background(), rec.Cluster, rec.Namespace, rec.Name); err != nil {
		t.Fatal(err)
	}
	if err := a.store.Save(context.Background(), rec, nil); err != nil {
		t.Fatal(err)
	}
	return &keptApp{t: t, c: a.c, url: a.url, store: a.store}
}

// send makes a request, and fails when its answer holds a credential.
func (a *keptApp) send(method, path string, body any) (int, string) {
	a.t.Helper()
	text := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			a.t.Fatal(err)
		}
		text = string(b)
	}
	resp, answer := send(a.t, a.c, method, a.url+path, text)
	for _, s := range fakeSecrets {
		if strings.Contains(answer, s) {
			a.t.Errorf("%s %s answers %s with a credential: %s", method, path, resp.Status, answer)
		}
	}
	return resp.StatusCode, answer
}

func (a *keptApp) view() appView {
	a.t.Helper()
	code, body := a.send(http.MethodGet, "", nil)
	var v appView
	if err := json.Unmarshal([]byte(body), &v); code != http.StatusOK || err != nil {
		a.t.Fatalf("%d %v %s", code, err, body)
	}
	return v
}

func (a *keptApp) record() apps.Record {
	a.t.Helper()
	rec, _, err := a.store.Get(context.Background(), clusters.LocalID, "web", "shop")
	if err != nil {
		a.t.Fatal(err)
	}
	return rec
}

// refused says the change was refused for the field, and nothing was saved.
func (a *keptApp) refused(method, path string, body any, field string) {
	a.t.Helper()
	before := a.record()
	code, answer := a.send(method, path, body)
	if code != http.StatusBadRequest || !strings.Contains(answer, field) {
		a.t.Errorf("not refused for %s: %d %s", field, code, answer)
	}
	if after := a.record(); !reflect.DeepEqual(before, after) {
		a.t.Errorf("a refused change was saved (%s)", field)
	}
	a.view()
}

// A placeholder sent back is put back only where what is saved masks it
// again by the same rule (check-27).
func TestAMaskedValueIsNotUncoveredByAChangeBesideIt(t *testing.T) {
	const env = "env:\n- name: DB_PASSWORD\n  value: FAKE-one-9q8w7e\n- name: MODE\n  value: fast\n"
	const args = "args:\n- --password\n- FAKE-one-9q8w7e\n- --host\n- db.example.com\n"
	const users = "users:\n- name: bob\n  password: FAKE-one-9q8w7e\n- name: alice\n  password: FAKE-two-5t4r3e\n"
	const p = placeholderYAML
	all := keepApp(t, apps.Record{})
	for name, tc := range map[string]struct{ kept, sent, field string }{
		"a changed name":            {env, "env:\n- name: NOTE\n  value: " + p + "\n- name: MODE\n  value: fast\n", "env[0].value"},
		"a name taken away":         {env, "env:\n- value: " + p + "\n- name: MODE\n  value: fast\n", "env[0].value"},
		"a name that is no text":    {env, "env:\n- name: 5\n  value: " + p + "\n- name: MODE\n  value: fast\n", "env[0].value"},
		"a changed name of a map":   {"extra:\n  name: api-token\n  value:\n    text: FAKE-one-9q8w7e\n", "extra:\n  name: note\n  value:\n    text: " + p + "\n", "extra.value.text"},
		"a changed flag":            {args, "args:\n- --note\n- " + p + "\n- --host\n- db.example.com\n", "args[1]"},
		"a flag joined":             {args, "args:\n- --password=\n- " + p + "\n- --host\n- db.example.com\n", "args[1]"},
		"another order of flags":    {args, "args:\n- --host\n- " + p + "\n- --password\n- db.example.com\n", "args[1]"},
		"a list that got shorter":   {args, "args:\n- --host\n- " + p + "\n", "args[1]"},
		"another order of entries":  {env, "env:\n- name: MODE\n  value: " + p + "\n- name: DB_PASSWORD\n  value: " + p + "\n", "env[0].value"},
		"swapped entries":           {users, "users:\n- name: alice\n  password: " + p + "\n- name: bob\n  password: " + p + "\n", "users[0].password"},
		"an entry before removed":   {users, "users:\n- name: alice\n  password: " + p + "\n", "users[0].password"},
		"an entry put before":       {users, "users:\n- name: eve\n  password: new-one\n- name: bob\n  password: " + p + "\n- name: alice\n  password: " + p + "\n", "users[1].password"},
		"an entry copied":           {users, "users:\n- name: bob\n  password: " + p + "\n- name: bob\n  password: " + p + "\n", "users[1].password"},
		"a flag's pair removed":     {"args: [--token, FAKE-one-9q8w7e, --password, FAKE-two-5t4r3e]\n", "args: [--password, '" + p + "']\n", "args[1]"},
		"moved to another key":      {"password: FAKE-one-9q8w7e\nnote: shown\n", "note: " + p + "\n", "note"},
		"moved to a new key":        {"password: FAKE-one-9q8w7e\n", "note: " + p + "\n", "note"},
		"copied to a shown one":     {"password: FAKE-one-9q8w7e\nnote: shown\n", "password: " + p + "\nnote: " + p + "\n", "note"},
		"for a whole object":        {"db:\n  password: FAKE-one-9q8w7e\n", "db: " + p + "\n", "db"},
		"for a whole list":          {"args: [--password, FAKE-one-9q8w7e]\n", "args: " + p + "\n", "args"},
		"a list read as a map":      {"args: [--password, FAKE-one-9q8w7e]\n", "args:\n  \"1\": " + p + "\n", "args.1"},
		"in a longer text":          {"password: FAKE-one-9q8w7e\n", "password: x" + p + "\n", "password"},
		"with a line end":           {"password: FAKE-one-9q8w7e\n", "password: |\n  " + p + "\n", "password"},
		"written with escapes":      {"password: FAKE-one-9q8w7e\n", "note: \"\\u2022\\u2022\\u2022\\u2022\\u2022\\u2022 (hidden by 221B)\"\n", "note"},
		"its credential taken away": {"auth:\n  group: fakewordy\ndb:\n  password: fakewordy\n", "auth:\n  group: " + p + "\ndb: {}\n", "auth.group"},
		// Never because a typed credential is the hidden one, or a part of
		// it: saved or refused would say so.
		"its credential guessed":          {"auth:\n  group: fakewordy\ndb:\n  password: fakewordy\n", "auth:\n  group: " + p + "\ndb:\n  password: fakewordy\n", "auth.group"},
		"a part of it guessed":            {"auth:\n  group: fakewordy\ndb:\n  password: fakewordy\n", "auth:\n  group: " + p + "\ndb:\n  password: fake\n", "auth.group"},
		"an existing Secret's name":       {"existingSecret: fakewordy\ndb:\n  password: fakewordy\n", "existingSecret: " + p + "\n", "existingSecret"},
		"its credential shown under auth": {"auth:\n  group: fakewordy\n  env:\n  - name: DB_PASSWORD\n    value: fakewordy\n", "auth:\n  group: " + p + "\n  env:\n  - name: NOTE\n    value: " + p + "\n", "auth.group"},
		// Masked again, but by another rule: the next change would be free
		// to take that one away.
		"a name, for a flag": {"extra: {name: DB_PASSWORD, value: [one, FAKE-one-9q8w7e]}\n", "extra: {name: NOTE, value: [--password, '" + p + "']}\n", "extra.value[1]"},
		"a name, for a guessed credential": {"auth:\n  env:\n  - name: DB_PASSWORD\n    value: https://fakewordy.example.com\n",
			"auth:\n  env:\n  - name: NOTE\n    value: " + p + "\ndb:\n  password: fakewordy\n", "auth.env[0].value"},
		"a name under auth": {"auth:\n  env:\n  - name: DB_PASSWORD\n    value: https://fakewordy.example.com\n", "auth:\n  env:\n  - name: NOTE\n    value: " + p + "\n", "auth.env[0].value"},
	} {
		t.Run(name, func(t *testing.T) {
			a := all.with(t, apps.Record{Values: tc.kept})
			if v := a.view(); !strings.Contains(v.Values, p) {
				t.Fatalf("nothing is masked: %s", v.Values)
			}
			a.refused(http.MethodPut, "", map[string]any{"values": tc.sent}, tc.field)
			a.refused(http.MethodPut, "", map[string]any{"values": tc.sent, "params": []string{}, "upgrade": true}, tc.field)
		})
	}
}

// An ordinary edit saves, and every masked value left alone stays.
func TestAnEditThatLeavesMaskedValuesAloneSaves(t *testing.T) {
	const p = placeholderYAML
	all := keepApp(t, apps.Record{})
	for name, tc := range map[string]struct{ kept, sent, want string }{
		"another value": {"db: {password: FAKE-one-9q8w7e, host: a}\n", "db: {password: " + p + ", host: b}\n", "db: {password: FAKE-one-9q8w7e, host: b}\n"},
		"an entry's name, for another credential": {"env: [{name: DB_PASSWORD, value: FAKE-one-9q8w7e}]\n", "env: [{name: PG_PASSWORD, value: " + p + "}]\n", "env: [{name: PG_PASSWORD, value: FAKE-one-9q8w7e}]\n"},
		"an entry after":         {"env: [{name: DB_PASSWORD, value: FAKE-one-9q8w7e}]\n", "env: [{name: DB_PASSWORD, value: " + p + "}, {name: A, value: b}]\n", "env: [{name: DB_PASSWORD, value: FAKE-one-9q8w7e}, {name: A, value: b}]\n"},
		"the last entry removed": {"env: [{name: DB_PASSWORD, value: FAKE-one-9q8w7e}, {name: A, value: b}]\n", "env: [{name: DB_PASSWORD, value: " + p + "}]\n", "env: [{name: DB_PASSWORD, value: FAKE-one-9q8w7e}]\n"},
		"beside it in a list":    {"users: [{name: bob, password: FAKE-one-9q8w7e}]\n", "users: [{name: rob, password: " + p + ", admin: true}]\n", "users: [{name: rob, password: FAKE-one-9q8w7e, admin: true}]\n"},
		"a name that is not why": {"credentials: [{name: api-token, value: FAKE-one-9q8w7e}]\n", "credentials: [{name: note, value: " + p + "}]\n", "credentials: [{name: note, value: FAKE-one-9q8w7e}]\n"},
		"a value masked for what it holds": {"env: [{name: DB_URL, value: 'postgres://app:FAKE-one-9q8w7e@db.example.com/app'}]\n", "env: [{name: DATABASE, value: " + p + "}]\n",
			"env: [{name: DATABASE, value: 'postgres://app:FAKE-one-9q8w7e@db.example.com/app'}]\n"},
		"a number, a list":       {"tokens: [123456789, FAKE-one-9q8w7e]\nreplicas: 2\n", "tokens: ['" + p + "', " + p + "]\nreplicas: 3\n", "tokens: [123456789, FAKE-one-9q8w7e]\nreplicas: 3\n"},
		"a masked value typed":   {"args: [--password, FAKE-one-9q8w7e]\n", "args: [--note, hello]\n", "args: [--note, hello]\n"},
		"one typed, one kept":    {"a: {password: FAKE-one-9q8w7e}\nb: {password: FAKE-two-5t4r3e}\n", "a: {password: typed}\nb: {password: " + p + "}\n", "a: {password: typed}\nb: {password: FAKE-two-5t4r3e}\n"},
		"a hidden setting kept":  {"auth: {group: fakewordy}\ndb: {password: fakewordy}\nsize: 1\n", "auth: {group: " + p + "}\ndb: {password: " + p + "}\nsize: 2\n", "auth: {group: fakewordy}\ndb: {password: fakewordy}\nsize: 2\n"},
		"a hidden setting typed": {"auth: {group: fakewordy}\ndb: {password: fakewordy}\n", "auth: {group: admins}\ndb: {}\n", "auth: {group: admins}\ndb: {}\n"},
		"what only people see masked": {"authorization: {name: DB_PASSWORD, value: {mode: fakewordy}}\nsize: 1\n", "authorization: {name: DB_PASSWORD, value: {mode: " + p + "}}\nsize: 2\n",
			"authorization: {name: DB_PASSWORD, value: {mode: fakewordy}}\nsize: 2\n"},
		// What agents, and pages of before owner-52, see masked.
		"what only agents see masked": {"auth: {group: admins, x: FAKE-one-9q8w7e}\n", "auth: {group: " + p + ", x: " + p + "}\n", "auth: {group: admins, x: FAKE-one-9q8w7e}\n"},
	} {
		t.Run(name, func(t *testing.T) {
			a := all.with(t, apps.Record{Values: tc.kept})
			// As it is first: the page saves what it shows.
			v := a.view()
			if code, body := a.send(http.MethodPut, "", map[string]any{"values": v.Values, "params": []string{}}); code != http.StatusOK {
				t.Fatalf("as it is shown: %d %s", code, body)
			}
			code, body := a.send(http.MethodPut, "", map[string]any{"values": tc.sent, "params": []string{}})
			if code != http.StatusOK {
				t.Fatalf("%d %s", code, body)
			}
			got, err := apps.Values(a.record().Values, nil)
			if err != nil {
				t.Fatal(err)
			}
			want, _ := apps.Values(tc.want, nil)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("saved\n%v, want\n%v", got, want)
			}
		})
	}
}

// Adopting a release keeps the values that are not typed: what is typed
// cannot uncover one, with a placeholder or without (check-27).
func TestAdoptingAReleaseUncoversNothing(t *testing.T) {
	release := map[string]any{"extra": map[string]any{"name": "DB_PASSWORD", "value": "FAKE-one-9q8w7e"}}
	for _, typed := range []string{"extra:\n  name: NOTE\n", "extra:\n  name: NOTE\n  value: " + placeholderYAML + "\n"} {
		if _, err := adopt(release, typed); err == nil || !strings.Contains(err.Error(), "extra.value") || strings.Contains(err.Error(), "FAKE-") {
			t.Errorf("%q: %v", typed, err)
		}
	}
	for typed, want := range map[string]string{
		"extra:\n  other: 1\n":                           "extra: {name: DB_PASSWORD, value: FAKE-one-9q8w7e, other: 1}",
		"extra:\n  name: NOTE\n  value: hello\n":         "extra: {name: NOTE, value: hello}",
		"extra:\n  value: " + placeholderYAML + "\na: 1": "extra: {name: DB_PASSWORD, value: FAKE-one-9q8w7e}\na: 1",
	} {
		v, err := adopt(release, typed)
		if err != nil {
			t.Errorf("%q: %v", typed, err)
			continue
		}
		got, _ := apps.Values(v, nil)
		exp, _ := apps.Values(want, nil)
		if !reflect.DeepEqual(got, exp) {
			t.Errorf("%q: %v", typed, got)
		}
	}
}

// adopt saves values typed for a release that is adopted.
func adopt(release map[string]any, typed string) (string, error) {
	sent, err := adoptedValues(release, typed)
	if err != nil {
		return "", err
	}
	next, err := apps.Saved(apps.ValuesYAML(release), nil, nil).Change(&sent, nil, nil)
	return next.Values(), err
}

// Parameters are masked as values are, and the rest of them show
// (check-27).
func TestParametersAreMasked(t *testing.T) {
	a := keepApp(t, apps.Record{
		Values: "env:\n- name: API_TOKEN\n- name: MODE\nargs: [--password, x]\n",
		Params: []string{
			"image.tag=v1.2.0", "db.password=FAKE-one-9q8w7e", "env[0].value=FAKE-two-5t4r3e", "env[1].value=fast",
			"args[1]=FAKE-one-9q8w7e", "replicas=2,api.token=FAKE-two-5t4r3e,note=a\\,b", "list={--password,FAKE-one-9q8w7e}",
			"url=postgres://app:FAKE-one-9q8w7e@db.example.com/app", "more[0].value=fakewordy", "more2[1]=fakewordy",
			"later[0].value=FAKE-one-9q8w7e", "later[0].name=DB_PASSWORD",
			"db.password=FAKE-three-1z2x3c", "auth.mode=ldap",
		},
		Commands: []apps.Command{{Name: "rotate", Params: []string{"db.password=FAKE-two-5t4r3e", "replicas=3", "env[0].value=FAKE-one-9q8w7e", "env[1].value=slow"}}},
	})
	const p = kube.MaskedValue
	want := []string{
		"image.tag=v1.2.0", "db.password=" + p, "env[0].value=" + p, "env[1].value=fast",
		"args[1]=" + p, "replicas=2,api.token=" + p + ",note=a\\,b", "list=" + p,
		"url=" + p, "more[0].value=" + p, "more2[1]=" + p,
		"later[0].value=" + p, "later[0].name=DB_PASSWORD",
		"db.password=" + p, "auth.mode=ldap",
	}
	cmd := []string{"db.password=" + p, "replicas=3", "env[0].value=" + p, "env[1].value=slow"}
	before := a.record()
	v := a.view()
	if !reflect.DeepEqual(v.Params, want) || len(v.Commands) != 1 || !reflect.DeepEqual(v.Commands[0].Params, cmd) {
		t.Fatalf("shown %q %q", v.Params, v.Commands)
	}
	if _, body := send(t, a.c, http.MethodGet, strings.TrimSuffix(a.url, "/web/shop"), ""); strings.Contains(body, "FAKE-") || strings.Contains(body, "fakewordy") || !strings.Contains(body, "image.tag=v1.2.0") {
		t.Fatalf("the list: %s", body)
	}
	// Saved as they are shown, they stay.
	if code, body := a.send(http.MethodPut, "", map[string]any{"values": v.Values, "params": v.Params}); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := a.send(http.MethodPut, "/commands/rotate", map[string]any{"name": "turn", "params": v.Commands[0].Params}); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	if after := a.record(); !reflect.DeepEqual(after.Params, before.Params) || after.Commands[0].Name != "turn" || !reflect.DeepEqual(after.Commands[0].Params, before.Commands[0].Params) {
		t.Fatalf("saved %q %q", after.Params, after.Commands)
	}
	// Other edits: a masked one kept beside them, moved, and one typed.
	next := []string{"image.tag=v2", "note=x\\,y,api.token=" + p + ",replicas=5", "db.host=b", "env[0].value=" + p, "args[1]=typed"}
	if code, body := a.send(http.MethodPut, "", map[string]any{"params": next}); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	next[1], next[3] = "note=x\\,y,api.token=FAKE-two-5t4r3e,replicas=5", "env[0].value=FAKE-two-5t4r3e"
	if after := a.record(); !reflect.DeepEqual(after.Params, next) {
		t.Fatalf("saved %q", after.Params)
	}
}

// A masked parameter is put back by its key, where it is masked again by
// the same rule, and no change of the rest uncovers it, or a masked value
// it stands beside (check-27).
func TestAParameterUncoversNothing(t *testing.T) {
	const p = kube.MaskedValue
	const envFile = "env:\n- name: DB_PASSWORD\n  value: " + p + "\n"
	const extra = "extra:\n  name: DB_PASSWORD\n  value: FAKE-one-9q8w7e\n"
	type body = map[string]any
	all := keepApp(t, apps.Record{})
	for name, tc := range map[string]struct {
		rec   apps.Record
		path  string
		body  body
		field string
	}{
		"another key":                        {apps.Record{Params: []string{"db.password=FAKE-one-9q8w7e"}}, "", body{"params": []string{"note=" + p}}, "note"},
		"a shown one":                        {apps.Record{Params: []string{"db.password=FAKE-one-9q8w7e", "note=x"}}, "", body{"params": []string{"db.password=" + p, "note=" + p}}, "note"},
		"in a longer text":                   {apps.Record{Params: []string{"db.password=FAKE-one-9q8w7e"}}, "", body{"params": []string{"db.password=a" + p}}, "db.password"},
		"copied":                             {apps.Record{Params: []string{"db.password=FAKE-one-9q8w7e"}}, "", body{"params": []string{"db.password=" + p, "db.password=" + p}}, "db.password"},
		"a key of two parts":                 {apps.Record{Params: []string{"db.password=FAKE-one-9q8w7e,note=x"}}, "", body{"params": []string{"db.password=x,note=" + p}}, "note"},
		"its name, in a parameter":           {apps.Record{Params: []string{"env[0].name=DB_PASSWORD", "env[0].value=FAKE-one-9q8w7e"}}, "", body{"params": []string{"env[0].name=NOTE", "env[0].value=" + p}}, "env[0].value"},
		"its name, later":                    {apps.Record{Params: []string{"env[0].name=DB_PASSWORD", "env[0].value=FAKE-one-9q8w7e"}}, "", body{"params": []string{"env[0].name=DB_PASSWORD", "env[0].value=" + p, "env[0].name=NOTE"}}, "env[0].value"},
		"its name, in the values":            {apps.Record{Values: "env: [{name: DB_PASSWORD}]\n", Params: []string{"env[0].value=FAKE-one-9q8w7e"}}, "", body{"values": "env: [{name: NOTE}]\n"}, "env[0].value"},
		"its name, not known":                {apps.Record{Params: []string{"env[0].value=FAKE-one-9q8w7e"}}, "", body{"params": []string{"env[0].value=" + p, "env[0].name=NOTE"}}, "env[0].value"},
		"its name, not known, under another": {apps.Record{Params: []string{"env[0].value=FAKE-one-9q8w7e"}}, "", body{"params": []string{"env[0].value=" + p, "env[0].name=NOTE", "env[0].value=typed"}}, "env[0].value"},
		"its flag":                           {apps.Record{Params: []string{"args[0]=--password", "args[1]=FAKE-one-9q8w7e"}}, "", body{"params": []string{"args[0]=--note", "args[1]=" + p}}, "args[1]"},
		"a value's name":                     {apps.Record{Values: extra}, "", body{"params": []string{"extra.name=NOTE"}}, "extra.value"},
		"a value's name, both sent":          {apps.Record{Values: "env:\n- name: DB_PASSWORD\n  value: FAKE-one-9q8w7e\n"}, "", body{"values": envFile, "params": []string{"env[0].name=NOTE"}}, "env[0].value"},
		"a value's name, nulled":             {apps.Record{Values: extra}, "", body{"params": []string{"extra.name=null"}}, "extra.value"},
		"a value's flag":                     {apps.Record{Values: "args: [--password, FAKE-one-9q8w7e]\n"}, "", body{"params": []string{"args[0]=--note"}}, "args[1]"},
		"a value's name, then no longer over it": {apps.Record{Values: extra, Params: []string{"extra.name=NOTE", "extra.value=public"}}, "",
			body{"params": []string{"extra.name=NOTE"}}, "extra.value"},
		"a setting's credential in a parameter": {apps.Record{Params: []string{"auth.group=fakewordy", "db.password=fakewordy"}}, "", body{"params": []string{"auth.group=" + p}}, "auth.group"},
		"the same, guessed":                     {apps.Record{Params: []string{"auth.group=fakewordy", "db.password=fakewordy"}}, "", body{"params": []string{"auth.group=" + p, "db.password=fakewordy"}}, "auth.group"},
		"a new command":                         {apps.Record{Values: extra}, "/commands/x", body{"params": []string{"extra.name=NOTE"}}, "extra.value"},
		"a new command's placeholder":           {apps.Record{Params: []string{"db.password=FAKE-one-9q8w7e"}}, "/commands/x", body{"params": []string{"db.password=" + p}}, "db.password"},
		"a command's parameter": {apps.Record{Commands: []apps.Command{{Name: "x", Params: []string{"e.name=API_TOKEN", "e.value=FAKE-one-9q8w7e"}}}}, "/commands/x",
			body{"params": []string{"e.name=NOTE", "e.value=" + p}}, "e.value"},
		"a command's, by the values": {apps.Record{Values: "e: {name: API_TOKEN}\n", Commands: []apps.Command{{Name: "x", Params: []string{"e.value=FAKE-one-9q8w7e"}}}}, "",
			body{"values": "e: {name: NOTE}\n"}, "e.value"},
		"another command's": {apps.Record{Commands: []apps.Command{{Name: "x", Params: []string{"db.password=FAKE-one-9q8w7e"}}, {Name: "y", Params: []string{"a=b"}}}}, "/commands/y",
			body{"params": []string{"db.password=" + p}}, "db.password"},
	} {
		t.Run(name, func(t *testing.T) {
			a := all.with(t, tc.rec)
			a.refused(http.MethodPut, tc.path, tc.body, tc.field)
		})
	}
}

// A parameter that does not fit the values is refused by its key: its
// value may be a password (check-27).
func TestARefusedParameterIsNotQuoted(t *testing.T) {
	const p = kube.MaskedValue
	a := keepApp(t, apps.Record{Values: "size: 1\n", Params: []string{"db.password=FAKE-one-9q8w7e"}})
	a.refused(http.MethodPut, "", map[string]any{"values": "db: text\n", "params": []string{"db.password=" + p}}, "db.password")
	a.refused(http.MethodPut, "", map[string]any{"values": "db: text\n", "params": []string{"db.password=FAKE-two-5t4r3e"}}, "db.password")
	a.refused(http.MethodPut, "", map[string]any{"values": "", "params": []string{"a.password={FAKE-two-5t4r3e"}}, "a.password")
	a.refused(http.MethodPut, "/commands/x", map[string]any{"params": []string{"a.password={FAKE-two-5t4r3e"}}, "a.password")
}

// Values and parameters kept before that were uncovered already do not
// stop an ordinary edit.
func TestWhatWasUncoveredBeforeDoesNotStopASave(t *testing.T) {
	rec := apps.Record{Values: "extra:\n  name: DB_PASSWORD\n  value: was-uncovered\nsize: 1\n", Params: []string{"extra.name=NOTE"}}
	a := keepApp(t, rec)
	v := a.view()
	if code, body := a.send(http.MethodPut, "", map[string]any{"values": strings.Replace(v.Values, "size: 1", "size: 2", 1), "params": v.Params}); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	if got := a.record(); !strings.Contains(got.Values, "was-uncovered") || !strings.Contains(got.Values, "size: 2") {
		t.Fatalf("saved %q", got.Values)
	}
	// A parameter that did not fit: the others still show, and it can be
	// mended with the masked ones left alone.
	a = a.with(t, apps.Record{Values: "db: text\n", Params: []string{"db.host=x", "image.tag=v1", "api.token=FAKE-one-9q8w7e"}})
	v = a.view()
	if want := []string{"db.host=x", "image.tag=v1", "api.token=" + kube.MaskedValue}; !reflect.DeepEqual(v.Params, want) {
		t.Fatalf("shown %q", v.Params)
	}
	if code, body := a.send(http.MethodPut, "", map[string]any{"values": v.Values, "params": v.Params[1:]}); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
}

// A command's card says which of its parameters are masked, and whose
// they are, not their values (check-27).
func TestACommandsCardShowsNoMaskedParameter(t *testing.T) {
	a := keepApp(t, apps.Record{Commands: []apps.Command{
		{Name: "Rotate it", Params: []string{"db.password=FAKE-one-9q8w7e", "replicas=3"}},
		{Name: "plain", Params: []string{"replicas=4"}},
	}})
	code, body := a.send(http.MethodPost, "/commands/Rotate%20it/run", nil)
	if code != http.StatusAccepted || !strings.Contains(body, `--app --command 'Rotate it' --set 'db.password=`+kube.MaskedValue+`' --set 'replicas=3'`) {
		t.Fatalf("%d %s", code, body)
	}
	code, body = a.send(http.MethodPost, "/commands/plain/run", nil)
	if code != http.StatusAccepted || strings.Contains(body, "--command") || !strings.Contains(body, `--app --set 'replicas=4'`) {
		t.Fatalf("%d %s", code, body)
	}
}

// restoreMasked saves a values file alone over the one kept.
func restoreMasked(text, kept string) (string, error) {
	next, err := apps.Saved(kept, nil, nil).Change(&text, nil, nil)
	return next.Values(), err
}

// A save whose checks of the saved commands go on past the limit is
// refused, and nothing is saved (check-31); within it, it is not.
func TestASaveWhoseChecksTakeTooLongIsRefused(t *testing.T) {
	rec := apps.Record{Values: "db:\n  password: FAKE-one-9q8w7e\n", Commands: []apps.Command{{Name: "one"}, {Name: "two"}}}
	values := "db:\n  password: '" + placeholderYAML + "'\nreplicas: 2\n"
	was := settingsCheckFor
	t.Cleanup(func() { settingsCheckFor = was })
	settingsCheckFor = 0
	next := rec
	if err := changeSettings(&next, &values, nil); err == nil || !strings.Contains(err.Error(), "2 saved commands") || next.Values != rec.Values {
		t.Fatalf("over the limit: %v; %s", err, next.Values)
	}
	settingsCheckFor = was
	if err := changeSettings(&next, &values, nil); err != nil || !strings.Contains(next.Values, "FAKE-one-9q8w7e") || !strings.Contains(next.Values, "replicas: 2") {
		t.Fatalf("within it: %v; %s", err, next.Values)
	}
}
