package scrub

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"

	"sigs.k8s.io/yaml"
)

// Names with "auth" in them: TS_AUTHKEY, authToken and an Authorization
// header hold secrets; author, authority and --authorization-mode do not.
// Any such name holds one unless it is known not to (check-2).

// notAuth are words that hold no secret whatever stands beside them.
var notAuth = map[string]bool{"author": true, "authors": true, "authored": true, "coauthor": true, "coauthors": true,
	"authority": true, "authorities": true}

// authState are words that say how a request was judged. They hold no
// secret at a name's end or before a setting's words
// (cacheAuthorizedTTL), but authorized_keys may.
var authState = map[string]bool{"authorized": true, "unauthorized": true, "authenticated": true, "unauthenticated": true}

// authSettings are words that name a secret at a name's end (an
// Authorization header) and Kubernetes' settings before a setting's words
// (authorization-mode). An object under one holds such settings, or
// secrets.
var authSettings = map[string]bool{"authorization": true, "authentication": true}

// settingEnds are the last words of a setting that is no secret, and
// settingWords those that may stand before them.
var (
	settingEnds = map[string]bool{"mode": true, "modes": true, "type": true, "enabled": true, "disabled": true,
		"policy": true, "policies": true, "version": true, "ttl": true, "file": true, "path": true, "paths": true,
		"lookup": true, "failure": true, "ref": true, "refs": true}
	settingWords = map[string]bool{"webhook": true, "cache": true, "authorized": true, "unauthorized": true, "config": true,
		"always": true, "allow": true, "skip": true, "tolerate": true, "anonymous": true, "x509": true, "client": true, "ca": true}
)

// authFlags are Kubernetes' flags that give a file, and whose names do
// not say so.
var authFlags = map[string]bool{"authorization-config": true, "authentication-config": true,
	"authorization-kubeconfig": true, "authentication-kubeconfig": true}

// authGroups are Kubernetes' API groups and the prefixes of its
// annotations, as in rbac.authorization.kubernetes.io/autoupdate.
var authGroups = regexp.MustCompile(`(?i)\b(?:authorization|authentication)\.(?:k8s|kubernetes)\.io\b`)

// authName says whether a name holds a secret for the "auth" in it.
func authName(name string) bool {
	if !hasAuth(name) || authFlags[strings.TrimLeft(name, "-")] {
		return false
	}
	rest := []byte(authGroups.ReplaceAllString(name, "."))
	words := nameWords(string(rest))
	for i, w := range words {
		after := words[i+1:]
		if notAuth[w.text] || authState[w.text] && (len(after) == 0 || setting(after)) || authSettings[w.text] && setting(after) {
			for j := w.start; j < w.end; j++ {
				rest[j] = '.'
			}
		}
	}
	return hasAuth(string(rest))
}

func hasAuth(name string) bool { return strings.Contains(strings.ToLower(name), "auth") }

// HoldsSettings says whether an object under this name may hold
// Kubernetes' authorization or authentication settings, as a kubelet's
// authorization: {mode: Webhook} does. What of it is no Setting is still
// secret, and so is a value that is no object: the name is a secret's
// (SecretName).
func HoldsSettings(name string) bool {
	w := nameWords(name)
	return len(w) > 0 && authSettings[w[len(w)-1].text] && !secretName.MatchString(name)
}

// Setting says whether a field of an object that HoldsSettings is a
// setting, whose value is no secret: mode, cacheAuthorizedTTL,
// clientCAFile.
func Setting(field string) bool { return setting(nameWords(field)) }

func setting(words []nameWord) bool {
	for i, w := range words {
		if !settingEnds[w.text] && (i == len(words)-1 || !settingWords[w.text]) {
			return false
		}
	}
	return len(words) > 0
}

// nameWord is a word of a name, in small letters, and where it stands.
type nameWord struct {
	text       string
	start, end int
}

// nameWords are the words of a name, however they are told apart:
// authorization-mode, AUTHORIZATION_MODE, authorizationMode and
// cacheAuthorizedTTL alike. A digit belongs to the word before it.
func nameWords(name string) []nameWord {
	var out []nameWord
	start := -1
	end := func(i int) {
		if start >= 0 {
			out = append(out, nameWord{strings.ToLower(name[start:i]), start, i})
		}
		start = -1
	}
	upper := func(i int) bool { return i >= 0 && i < len(name) && name[i] >= 'A' && name[i] <= 'Z' }
	lower := func(i int) bool { return i < len(name) && name[i] >= 'a' && name[i] <= 'z' }
	for i := 0; i < len(name); i++ {
		digit := name[i] >= '0' && name[i] <= '9'
		switch {
		case !upper(i) && !lower(i) && !digit && name[i] < 0x80:
			end(i)
			continue
		case upper(i) && (!upper(i-1) || lower(i+1)):
			// A capital starts a word, but within a run of them (TTL)
			// only the last before a small letter (CAFile) does.
			end(i)
		}
		if start < 0 {
			start = i
		}
	}
	end(len(name))
	return out
}

// settingsObject is the start of an object, or of a JSON list, on the
// line of its name, as text: authorization: {. objectStart is that start
// in a value.
var settingsObject = regexp.MustCompile(`((?:\\*["'])?([A-Za-z0-9_.-]*(?i:authorization|authentication))(?:\\*["'])?[ \t]*[:=][ \t]*)(?:\{|\[\\*["{\]])`)

var objectStart = regexp.MustCompile(`^(?:\{|\[\\*["{\]])`)

// scrubSettings redacts such an object whole, unless it is JSON or YAML
// in which all that could be a secret is a setting (or already redacted).
// One with no end, cut short or too long, goes to its line's end. The scrubbers leave
// what it keeps to their rules for the fields inside.
func scrubSettings(s string) string {
	var b strings.Builder
	last := 0
	// Text may hold many objects that never end: what is read in vain is
	// bounded, and once that is spent each goes to its line's end.
	vain := 4*len(s) + maxObject
	for pos := 0; pos < len(s); {
		m := settingsObject.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		key, name, open := s[pos+m[2]:pos+m[3]], s[pos+m[4]:pos+m[5]], pos+m[3]
		pos = open + 1
		if !HoldsSettings(name) {
			continue
		}
		limit := min(len(s), open+maxObject, open+vain)
		end := objectEnd(s, open, limit)
		if end > 0 && onlySettings(s[open:end]) {
			pos = end
			continue
		}
		if end < 0 {
			vain -= limit - open
			end = len(s)
			if i := strings.IndexAny(s[open:], "\r\n"); i >= 0 {
				end = open + i
			}
		}
		b.WriteString(s[last:open])
		b.WriteString(redactValue(key, s[open:end]))
		last, pos = end, end
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// maxObject bounds an object scrubSettings reads.
const maxObject = 8 << 10

// objectEnd is where the object that starts at open ends, or -1 when it
// does not before limit. A brace
// in a string does not count; a string ends at a quote with as many
// backslashes before it as it began with, so an object inside a JSON
// string is read too, up to that string's end.
func objectEnd(s string, open, limit int) int {
	depth, slashes := 0, 0
	quote, escaped := byte(0), 0 // the string's quote and its backslashes
	for i := open; i < min(len(s), limit); i++ {
		c := s[i]
		switch {
		case c == '\\':
			slashes++
			continue
		case quote != 0 && c == quote && slashes < escaped:
			return -1
		case quote != 0:
			if c == quote && slashes == escaped {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote, escaped = c, slashes
		case c == '{' || c == '[':
			depth++
		case c == '}' || c == ']':
			if depth--; depth == 0 {
				return i + 1
			}
		}
		slashes = 0
	}
	return -1
}

// onlySettings says whether an object, as text, holds nothing scrubValue
// would redact under a name that HoldsSettings. In YAML, {abc} is a field
// without a value, and that may be a secret.
func onlySettings(object string) bool {
	// Inside a JSON string, its quotes have backslashes.
	if i := strings.IndexByte(object, '"'); i > 0 {
		n := i
		for n > 0 && object[n-1] == '\\' {
			n--
		}
		object = strings.ReplaceAll(object, object[n:i+1], `"`)
	}
	var v, was any
	if json.Unmarshal([]byte(object), &v) == nil {
		_ = json.Unmarshal([]byte(object), &was)
	} else if yaml.Unmarshal([]byte(object), &v) != nil || yaml.Unmarshal([]byte(object), &was) != nil || hasNull(v) {
		return false
	}
	return reflect.DeepEqual(scrubValue(v, "authorization", inNone), was)
}

func hasNull(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case []any:
		for _, e := range x {
			if hasNull(e) {
				return true
			}
		}
	case map[string]any:
		for _, e := range x {
			if hasNull(e) {
				return true
			}
		}
	}
	return false
}
