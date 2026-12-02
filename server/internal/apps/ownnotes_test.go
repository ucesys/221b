package apps

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/chart/v2/loader"

	"github.com/ucesys/221b/server/internal/kube"
)

// consoleValues are the fields 221b sets under auth, with made-up values.
const consoleValues = `
clusterName: fake
auth:
  mode: ldap
  trustedProxies: ["10.42.0.0/16"]
  ldap:
    url: ldaps://ldap.corp.example:636
    bindDN: cn=svc-console,ou=services,dc=corp,dc=example
    existingSecret: console-ldap
    userSearch: {baseDN: "ou=people,dc=corp,dc=example", filter: "(sAMAccountName={username})", usernameAttr: sAMAccountName, emailAttr: mail, nameAttr: displayName}
    groupSearch: {baseDN: "ou=groups,dc=corp,dc=example", filter: "(member={dn})", nameAttr: cn}
    roles: {superAdmin: [{group: 221b-admins}]}
`

// People see every field of 221b's, and its own notes, rendered from the
// real chart with its defaults (owner-52). Notes that print a real short
// credential stay hidden, and everyone else's masking hides these whole.
func TestPeopleSeeTheConsolesOwnValuesAndNotes(t *testing.T) {
	ch, err := loader.Load("../../../deploy/helm/221b")
	if err != nil {
		t.Fatal(err)
	}
	vals, err := Values(consoleValues, nil)
	if err != nil {
		t.Fatal(err)
	}
	var masked []string
	if kube.ShowValues(vals, "", &masked); len(masked) > 0 {
		t.Errorf("hidden from people: %v", masked)
	}
	var before []string
	if kube.MaskValues(vals, "", &before); len(before) != 14 {
		t.Errorf("%d fields were masked before, not 14: %v", len(before), before)
	}
	out, err := renderHere(context.Background(), ch, vals, ReleaseOptions{Name: "console", Namespace: "fake", KubeVersion: "v1.33.0"})
	if err != nil {
		t.Fatal(err)
	}
	notes := kube.ShowNotes(out.Notes, vals, ch.Values, out.Manifest)
	t.Logf("people's notes:\n%s", notes)
	for _, want := range []string{"ldaps://ldap.corp.example:636", "every 2m", "from the Secret console-ldap"} {
		if !strings.Contains(notes, want) {
			t.Errorf("the notes lost %q", want)
		}
	}
	if got := kube.MaskNotes(out.Notes, vals, ch.Values, out.Manifest); got != kube.NotesHidden {
		t.Errorf("the notes of before changed:\n%s", got)
	}
	short := maps.Clone(vals)
	short["audit"] = map[string]any{"webhook": map[string]any{"token": "x7"}}
	if got := kube.ShowNotes(out.Notes+"\nx7\n", short, ch.Values, out.Manifest); got != kube.NotesHidden {
		t.Errorf("notes that print a short credential show:\n%s", got)
	}
}

// Every field of 221B's chart whose own name is a credential's stays
// masked, whatever stands in it, and so does a local account's hash.
func TestEveryCredentialOfTheOwnChartStaysMasked(t *testing.T) {
	ch, err := loader.Load("../../../deploy/helm/221b")
	if err != nil {
		t.Fatal(err)
	}
	secret := regexp.MustCompile(`(?i)(token|secret|password|key|hash)`)
	var filled []string
	var fill func(v any, path string) any
	fill = func(v any, path string) any {
		m, ok := v.(map[string]any)
		if !ok {
			return v
		}
		out := map[string]any{}
		for k, e := range m {
			p := path + "." + k
			if _, text := e.(string); text && secret.MatchString(k) && k != "existingSecret" {
				fake := "10.0." + fmt.Sprint(len(filled)/250) + "." + fmt.Sprint(len(filled)%250)
				filled = append(filled, p)
				out[k] = fake
				continue
			}
			out[k] = fill(e, p)
		}
		return out
	}
	vals, _ := fill(ch.Values, "").(map[string]any)
	auth := vals["auth"].(map[string]any)
	auth["local"] = map[string]any{"users": []any{map[string]any{"email": "a@corp.example", "passwordHash": "10.0.9.9"}}}
	var masked []string
	text := ValuesYAML(kube.ShowValues(vals, "", &masked).(map[string]any))
	t.Logf("filled %v", filled)
	for i, p := range filled {
		if strings.Contains(text, fmt.Sprintf("10.0.%d.%d\n", i/250, i%250)) {
			t.Errorf("%s shows", p)
		}
	}
	if strings.Contains(text, "10.0.9.9") || len(filled) < 8 {
		t.Errorf("the hash shows, or too few fields were tried: %v", filled)
	}
}
