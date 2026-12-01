package kube

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func fromYAML(t *testing.T, text string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := yaml.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("%v:\n%s", err, text)
	}
	return v
}

// maskedBoth are values masked for people and as before, as text, and
// what was masked for people.
func maskedBoth(t *testing.T, vals map[string]any) (people, before string, paths []string) {
	t.Helper()
	var was []string
	p, err := ToYAML(ShowValues(vals, "", &paths))
	if err != nil {
		t.Fatal(err)
	}
	b, err := ToYAML(MaskValues(vals, "", &was))
	if err != nil {
		t.Fatal(err)
	}
	return p, b, paths
}

// The rule of owner-52, field by field, with made-up values: what people
// see shown, and what stays masked. What is shown here was masked before,
// and still is for everyone else.
func TestWhatPeopleSeeOfHelmValues(t *testing.T) {
	const hash = "pbkdf2-sha256$600000$ZmFrZXNhbHQ$ZmFrZWhhc2hmYWtlaGFzaA"
	for _, c := range []struct{ name, yaml, value string }{
		// A console's fields: a mode, a directory, its searches, its groups
		// and its proxies.
		{"show the mode", "auth: {mode: ldap}", "ldap"},
		{"show a proxy's range", `auth: {trustedProxies: ["10.42.0.0/16"]}`, "10.42.0.0/16"},
		{"show the directory's address", "auth: {ldap: {url: 'ldaps://ldap.corp.example:636'}}", "ldaps://ldap.corp.example:636"},
		{"show the bind DN", "auth: {ldap: {bindDN: 'cn=svc-console,ou=service accounts,dc=corp,dc=example'}}", "cn=svc-console,ou=service accounts,dc=corp,dc=example"},
		{"show the Secret's name", "auth: {ldap: {existingSecret: console-ldap}}", "console-ldap"},
		{"show the users' base DN", "auth: {ldap: {userSearch: {baseDN: 'ou=people,dc=corp,dc=example'}}}", "ou=people,dc=corp,dc=example"},
		{"show the users' filter", "auth: {ldap: {userSearch: {filter: '(&(objectClass=person)(uid={username}))'}}}", "(&(objectClass=person)(uid={username}))"},
		{"show the name attribute", "auth: {ldap: {userSearch: {usernameAttr: sAMAccountName}}}", "sAMAccountName"},
		{"show the email attribute", "auth: {ldap: {userSearch: {emailAttr: mail}}}", ": mail"},
		{"show the display attribute", "auth: {ldap: {userSearch: {nameAttr: displayName}}}", "displayName"},
		{"show the groups' base DN", "auth: {ldap: {groupSearch: {baseDN: 'ou=groups,dc=corp,dc=example'}}}", "ou=groups,dc=corp,dc=example"},
		{"show the groups' filter", "auth: {ldap: {groupSearch: {filter: '(member={dn})'}}}", "(member={dn})"},
		{"show the groups' attribute", "auth: {ldap: {groupSearch: {nameAttr: cn}}}", "cn"},
		{"show a role's group", "auth: {ldap: {roles: {superAdmin: [{group: 221b-admins}]}}}", "221b-admins"},
		// The same, elsewhere or written another way.
		{"show a duration", "auth: {kubernetes: {accessTTL: 2m}}", "2m"},
		{"show the anonymous role", "auth: {anonymousRole: viewer}", "viewer"},
		{"show the claim", "auth: {oidc: {groupsClaim: groups}}", ": groups"},
		{"show the issuer", "auth: {oidc: {issuer: 'https://idp.corp.example/realms/main'}}", "https://idp.corp.example/realms/main"},
		{"show a group by its DN", "auth: {ldap: {roles: {admin: [{group: 'CN=Ops Admins,OU=Groups,DC=corp,DC=example'}]}}}", "CN=Ops Admins,OU=Groups,DC=corp,DC=example"},
		{"show a one-part base DN", "auth: {ldap: {userSearch: {baseDN: dc=corp}}}", "dc=corp"},
		{"show a filter by a group", "auth: {filter: '(&(uid=%s)(!(memberOf=cn=left,dc=corp,dc=example)))'}", "(&(uid=%s)(!(memberOf=cn=left,dc=corp,dc=example)))"},
		{"show a filter with a rule", "auth: {filter: '(!(userAccountControl:1.2.840.113556.1.4.803:=2))'}", "(!(userAccountControl:1.2.840.113556.1.4.803:=2))"},
		{"show existingSecret beside a password", "redis: {existingSecret: shop-redis, password: Summer2026}", "shop-redis"},
		{"show a setting of authentication", "authentication: {issuer: 'https://idp.corp.example'}", "https://idp.corp.example"},
		{"show an IPv6 range", "auth: {trustedProxies: ['fd00::/8']}", "fd00::/8"},
		{"show what is nested in another auth", "auth: {authorization: {url: 'https://opa.corp.example'}}", "https://opa.corp.example"},

		// The credentials of 221B's own chart.
		{"setupToken", "auth: {setupToken: fake-setup}", "fake-setup"},
		{"setupToken in letters", "auth: {setupToken: ldap}", "ldap"},
		{"the OIDC client secret", "auth: {oidc: {clientSecret: fakeclient}}", "fakeclient"},
		{"a local account's hash", "auth: {local: {users: [{email: a@corp.example, passwordHash: '" + hash + "'}]}}", hash},
		{"the audit webhook's token", "audit: {webhook: {token: fakehook}}", "fakehook"},
		{"the issue reports' token", "issues: {webhook: {token: fakeissue}}", "fakeissue"},
		{"an API key", "sherlock: {apiKey: fakeapikey}", "fakeapikey"},
		{"the database's password", "database: {external: {password: fakedb}}", "fakedb"},
		{"what is under passwordSecret", "database: {external: {passwordSecret: {name: fake-db-secret}}}", "fake-db-secret"},
		{"what is under credentialsSecret", "backup: {s3: {credentialsSecret: fake-s3-secret}}", "fake-s3-secret"},

		// The shapes of other charts.
		{"auth.username", "auth: {username: shopuser, password: Summer2026}", "shopuser"},
		{"auth.password", "auth: {username: shopuser, password: Summer2026}", "Summer2026"},
		{"auth.rootPassword", "auth: {rootPassword: hunter2}", "hunter2"},
		{"auth.database", "auth: {database: shopdb}", "shopdb"},
		{"users as a map", "auth: {users: {alice: Summer2026}}", "Summer2026"},
		{"users as a map of words", "auth: {users: {alice: swordfish}}", "swordfish"},
		{"a user called as a setting is", "auth: {users: {mode: ldap}}", "ldap"},
		{"an account called group", "auth: {accounts: {group: sword-fish}}", "sword-fish"},
		{"users as a list", "auth: {users: ['alice:Summer2026']}", "alice:Summer2026"},
		{"users as a string", "auth: {users: 'alice:hunter2,bob:changeme'}", "hunter2"},
		{"people straight under auth", "auth: {alice: hunter2}", "hunter2"},
		{"auth as a list", "auth: [fake-in-list]", "fake-in-list"},
		{"auth as a value", "auth: fakeplain", "fakeplain"},
		{"auth as an address", "auth: 'https://corp.example'", "https://corp.example"},
		{"a password beside existingSecret", "auth: {existingSecret: shop-db, password: swordfish}", "swordfish"},
		{"existingSecret that is a password", "auth: {existingSecret: hunter2}", "hunter2"},
		{"existingSecret that is no name", "auth: {existingSecret: 'Xk9$vQ2!mZp7Lw'}", "Xk9$vQ2!mZp7Lw"},
		{"existingSecret that is a made-up key", "existingSecret: a1b2c3d4e5f6a7b8", "a1b2c3d4e5f6a7b8"},
		{"existingSecret that is an object", "existingSecret: {name: fake-object}", "fake-object"},
		{"existingSecret under credentials", "credentials: {existingSecret: fake-under}", "fake-under"},
		{"existingSecretPasswordKey", "existingSecretPasswordKey: fake-key-name", "fake-key-name"},
		{"base64", "auth: {data: ZmFrZS1wYXNzd29yZA==}", "ZmFrZS1wYXNzd29yZA=="},
		{"a hex key", "auth: {seed: 5f4dcc3b5aa765d61d8327deb882cf99}", "5f4dcc3b5aa765d61d8327deb882cf99"},
		{"a short value", "auth: {pin: x1}", "x1"},
		{"a number", "auth: {pin: 987654}", "987654"},
		{"a symbol-laden value", "auth: {mode: 'Xk9$vQ2!mZp7Lw'}", "Xk9$vQ2!mZp7Lw"},
		{"a password as the mode", "auth: {mode: Summer2026}", "Summer2026"},
		{"a word as the mode", "auth: {mode: swordfish}", "swordfish"},
		{"a word as an attribute", "auth: {nameAttr: swordfish}", "swordfish"},
		{"a password as a group", "auth: {group: Summer2026}", "Summer2026"},
		{"a made-up group", "auth: {group: ops a1b2c3d4e5}", "a1b2c3d4e5"},
		{"a word as a duration", "auth: {accessTTL: swordfish}", "swordfish"},
		{"a duration under another name", "auth: {alice: 2m}", "2m"},
		{"an address with a password", "auth: {url: 'ldaps://svc:hunter2@ldap.corp.example'}", "hunter2"},
		{"an address with a user", "auth: {url: 'https://hunter2@corp.example'}", "hunter2"},
		{"an address with a query", "auth: {url: 'https://corp.example/in?key=hunter2'}", "hunter2"},
		{"an address with a fragment", "auth: {url: 'https://corp.example/#hunter2'}", "hunter2"},
		{"a webhook's address", "auth: {url: 'https://hooks.corp.example/services/T0FAKE00/B0FAKE00/fAkEfAkE'}", "fAkEfAkE"},
		{"a made-up host", "auth: {url: 'https://e0a1b2c3d4.corp.example'}", "e0a1b2c3d4"},
		{"a database's address", "auth: {url: 'postgres://db.corp.example/fakedb'}", "fakedb"},
		{"a host and a port alone", "auth: {login: 'alice:12345'}", "alice:12345"},
		{"a DN with a password in it", "auth: {bindDN: 'cn=svc,password=hunter2,dc=example'}", "hunter2"},
		{"a DN with more behind it", "auth: {bindDN: 'cn=svc,dc=example:hunter2'}", "hunter2"},
		{"a DN with a made-up part", "auth: {bindDN: 'cn=a1b2c3d4e5f6,dc=example'}", "a1b2c3d4e5f6"},
		{"one part that is no tree", "auth: {bindDN: cn=hunter2}", "hunter2"},
		{"a filter by a password", "auth: {filter: '(&(uid={0})(userPassword=hunter2))'}", "hunter2"},
		{"a filter by an unknown attribute", "auth: {filter: '(pin=12345)'}", "12345"},
		{"a filter with a password in it", "auth: {filter: '(uid=svc:hunter2)'}", "hunter2"},
		{"a filter that does not end", "auth: {filter: '(uid=hunter2'}", "hunter2"},
		{"a filter with more behind it", "auth: {filter: '(uid={0}) hunter2'}", "hunter2"},
		{"a range with more behind it", "auth: {range: '10.0.0.0/8 hunter2'}", "hunter2"},
		{"an address with a zone", "auth: {range: 'fe80::1%hunter2'}", "hunter2"},
		{"a filter with a password of elsewhere", "auth: {filter: '(uid=swordfish)', password: swordfish}", "swordfish"},
		{"a group that is a password of elsewhere", "auth: {group: sword-fish}\ndb: {password: sword-fish}", "sword-fish"},
		{"a DN with a short password of elsewhere", "auth: {nameAttr: cn}\ndb: {password: cn}", "cn"},
		{"a pair in a list", "auth: {env: [{name: DB_PASSWORD, value: 10.1.2.3}]}", "10.1.2.3"},
		{"a pair of another name in a list", "auth: {env: [{name: GREETING, value: swordfish}]}", "swordfish"},
		{"a pair outside auth", "env: [{name: API_TOKEN, value: swordfish}]", "swordfish"},
		{"a flag's value", "auth: {args: [--password, 10.1.2.3]}", "10.1.2.3"},
		{"a flag's value outside auth", "args: [--db-password, swordfish]", "swordfish"},
		{"a flag joined to its value", "args: ['--password=swordfish']", "swordfish"},
		{"a private key", "auth: {note: \"-----BEGIN PRIVATE KEY-----\\nMIIFAKE\\n-----END PRIVATE KEY-----\"}", "MIIFAKE"},
		{"a known token", "auth: {mode: ghp_FAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKE}", "ghp_FAKEFAKE"},
		{"two lines", "auth: {url: \"https://corp.example\\nhunter2\"}", "hunter2"},
		{"a nested mode below auth", "auth: {authorization: {mode: swordfish}}", "swordfish"},
		{"a name in auth's family", "authKeys: {prod: 'https://corp.example/fake'}", "https://corp.example/fake"},
		{"basicAuth", "basicAuth: {mode: ldap}", "ldap"},
		{"below a secret's name", "auth: {secrets: {url: 'https://corp.example'}}", "https://corp.example"},
		{"below a certificate's name", "auth: {privateAuth: {url: 'https://corp.example'}}", "https://corp.example"},
		{"a claim that is none", "auth: {usernameClaim: swordfish}", "swordfish"},
	} {
		t.Run(c.name, func(t *testing.T) {
			people, before, _ := maskedBoth(t, fromYAML(t, c.yaml))
			show := strings.HasPrefix(c.name, "show ")
			if strings.Contains(people, c.value) != show {
				t.Errorf("people see, want %v of %q:\n%s", show, c.value, people)
			}
			if strings.Contains(before, c.value) {
				t.Errorf("the masking of before shows %q:\n%s", c.value, before)
			}
		})
	}
}

// leaves are the paths of a value's leaves, with what is there.
func leaves(v any, at string, out map[string]any) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			leaves(e, at+"/"+k, out)
		}
	case []any:
		for i, e := range x {
			leaves(e, fmt.Sprintf("%s/%d", at, i), out)
		}
	default:
		out[at] = v
	}
}

// Whatever the values, people's masking masks nothing that MaskValues
// shows, so that nothing hidden from people reaches an agent, and the
// values themselves are not changed.
func TestPeoplesMaskingOnlyEverShowsMore(t *testing.T) {
	names := []string{"auth", "Auth", "authorization", "authentication", "kubeletAuthorization", "password", "existingSecret", "mode", "type", "group",
		"users", "url", "filter", "bindDN", "nameAttr", "secrets", "name", "value", "args", "env", "accessTTL", "cert", "basicAuth", "x"}
	values := []any{"ldap", "Webhook", "hunter2", "https://corp.example", "cn=a,dc=b", "(uid={0})", "10.0.0.0/8", "2m", "cn", "shop-db", "--password", "--x",
		"DB_PASSWORD", "", true, nil, float64(12345), "https://a:hunter2@corp.example", "ops-admins"}
	r := rand.New(rand.NewSource(52))
	var gen func(depth int) any
	gen = func(depth int) any {
		switch n := r.Intn(10); {
		case depth > 0 && n < 5:
			m := map[string]any{}
			for range 1 + r.Intn(4) {
				m[names[r.Intn(len(names))]] = gen(depth - 1)
			}
			return m
		case depth > 0 && n < 7:
			l := make([]any, 1+r.Intn(3))
			for i := range l {
				l[i] = gen(depth - 1)
			}
			return l
		}
		return values[r.Intn(len(values))]
	}
	more := 0
	for range 3000 {
		v := map[string]any{"a": gen(5), names[r.Intn(len(names))]: gen(5)}
		was, _ := json.Marshal(v)
		var a, b []string
		people, before, real := map[string]any{}, map[string]any{}, map[string]any{}
		leaves(ShowValues(v, "", &a), "", people)
		leaves(MaskValues(v, "", &b), "", before)
		leaves(v, "", real)
		for at, p := range people {
			if p == MaskedValue && before[at] != MaskedValue {
				t.Fatalf("%s is masked for people alone in %s", at, was)
			}
			if p != MaskedValue && p != real[at] {
				t.Fatalf("%s changed in %s", at, was)
			}
			if p != before[at] {
				more++
			}
		}
		if now, _ := json.Marshal(v); string(now) != string(was) {
			t.Fatal("the values changed")
		}
		slices.Sort(b)
		for _, p := range a {
			if !slices.Contains(b, p) {
				t.Fatalf("the path %s is listed for people alone: %s", p, was)
			}
		}
	}
	if more == 0 {
		t.Fatal("nothing was shown: the test tests nothing")
	}
}

// Values that would open very many settings, or hold very many
// credentials, are masked as before.
func TestTooManyToLookThroughAreMaskedAsBefore(t *testing.T) {
	many, secrets := map[string]any{}, map[string]any{}
	for i := range maxOpened + 1 {
		many[fmt.Sprintf("n%d", i)] = "10.0.0.0/8"
		secrets[fmt.Sprintf("n%d", i)] = fmt.Sprintf("fake-%d", i)
	}
	for name, v := range map[string]map[string]any{"settings": {"auth": many}, "credentials": {"auth": map[string]any{"mode": "ldap"}, "passwords": secrets}} {
		if people, before, _ := maskedBoth(t, v); people != before {
			t.Errorf("many %s are not masked as before", name)
		}
	}
	long := "https://corp.example/" + strings.Repeat("a/", 4) + strings.Repeat("b", maxSetting)
	if people, _, _ := maskedBoth(t, map[string]any{"auth": map[string]any{"url": long}}); strings.Contains(people, "https") {
		t.Error("a very long value shows")
	}
}

// What the cache keeps: the values and the notes as before in the fields
// everyone reads, and people's beside them, neither with a credential.
func TestTheCacheKeepsPeoplesViewApart(t *testing.T) {
	rec := HelmRecord{Name: "shop", Namespace: "web", Version: 1}
	rec.Config = fromYAML(t, "auth: {mode: ldap, bindPassword: hunter2fake, ldap: {url: 'ldaps://ldap.corp.example'}}")
	rec.Chart.Values = fromYAML(t, "auth: {kubernetes: {accessTTL: 2m}, adminPassword: fakedefault}")
	rec.Info.Notes = "Sign in through ldaps://ldap.corp.example, read again every 2m.\nhunter2fake fakedefault " +
		base64.StdEncoding.EncodeToString([]byte("hunter2fake"))
	r, err := DecodeHelmRelease(EncodeHelmRelease(rec))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(r.Values), "ldap.corp") || r.Notes != NotesHidden || len(r.Masked) != 3 {
		t.Errorf("what everyone reads changed: %s %v\n%s", r.Values, r.Masked, r.Notes)
	}
	if r.Shown == nil {
		t.Fatal("people's view is not kept")
	}
	if v := string(r.Shown.Values); !strings.Contains(v, `"mode":"ldap"`) || !strings.Contains(v, "ldap.corp") || strings.Contains(v, "hunter2") || !slices.Equal(r.Shown.Masked, []string{"auth.bindPassword"}) {
		t.Errorf("people's values: %s %v", v, r.Shown.Masked)
	}
	if n := r.Shown.Notes; !strings.Contains(n, "ldaps://ldap.corp.example, read again every 2m.") || strings.Contains(n, "hunter2") || strings.Contains(n, "fakedefault") ||
		strings.Contains(n, base64.StdEncoding.EncodeToString([]byte("hunter2fake"))) {
		t.Errorf("people's notes: %s", n)
	}
	if b, _ := json.Marshal(r); strings.Contains(string(b), "ldap.corp") {
		t.Errorf("a release written as JSON has people's view: %s", b)
	}
	// Nothing to show beyond it: nothing is kept twice.
	rec.Config, rec.Chart.Values = fromYAML(t, "db: {password: hunter2fake}"), nil
	if r, err = DecodeHelmRelease(EncodeHelmRelease(rec)); err != nil || r.Shown != nil {
		t.Errorf("kept twice: %+v %v", r, err)
	}
}

// Notes that print a real credential too short to replace stay hidden for
// people too, and so do those that print a short value under auth that is
// no known setting.
func TestNotesThatPrintAShortCredentialStayHiddenForPeople(t *testing.T) {
	for name, config := range map[string]string{
		"a short password":            "auth: {password: x1}",
		"a short unknown value":       "auth: {alice: x1}",
		"a short password of no auth": "db: {password: x1}",
	} {
		if got := ShowNotes("Sign in with x1 now.", fromYAML(t, config), nil, ""); got != NotesHidden {
			t.Errorf("%s: %q", name, got)
		}
	}
	defaults := fromYAML(t, "auth: {kubernetes: {accessTTL: 2m}}")
	if got := ShowNotes("Read again every 2m.", nil, defaults, ""); got != "Read again every 2m." {
		t.Errorf("a known setting hides them: %q", got)
	}
	if got := ShowNotes("Read again every 2m.", fromYAML(t, "db: {password: 2m}"), defaults, ""); got != NotesHidden {
		t.Errorf("a password like the setting shows: %q", got)
	}
	if got := ShowNotes("Read again every 2m.", nil, defaults, "kind: Secret\nstringData: {key: 2m}\n"); got != NotesHidden {
		t.Errorf("a Secret's value like the setting shows: %q", got)
	}
}
