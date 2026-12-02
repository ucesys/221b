package kube

import (
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/ucesys/221b/server/internal/scrub"
)

// What people see of Helm values and release notes (owner-52). MaskValues
// and MaskNotes mask everything under auth, its settings too; they stay as
// they are, and are what Sherlock, the agents, the diffs and all else get.
// ShowValues and ShowNotes are for people alone, and show a little more:
//
//   - existingSecret, which names a Secret, whose value is a name;
//   - of an object under auth (opened), each value that is clearly a
//     setting (clearSetting), or that a known setting may have
//     (knownSetting).
//
// All else there stays masked: an unknown field, a list, a plain value. A
// field's own name masks it as before, and so does what its value holds,
// and nothing under such a name is opened again. They never mask what
// MaskValues shows.

// ShowValues is MaskValues as people see it.
func ShowValues(v any, path string, masked *[]string) any {
	m, out := walkShown(v, path)
	*masked = append(*masked, m.paths...)
	return out
}

// ShowNotes is MaskNotes as people see it: what ShowValues hides is masked
// in the notes, and what it shows is not.
func ShowNotes(notes string, config, defaults map[string]any, manifest string) string {
	return maskNotes(notes, config, defaults, manifest, func(v map[string]any) []string {
		m, _ := walkShown(v, "")
		return m.values
	})
}

const (
	// maxOpened is the most values ShowValues shows beyond MaskValues: what
	// holds more is masked as MaskValues masks it. Each is looked through
	// for every credential.
	maxOpened = 1000
	// maxSetting is the longest such value.
	maxSetting = 1 << 10
)

// walkShown masks values as people see them. They are walked twice: a
// value is not a setting when it holds a credential found elsewhere in
// them, a filter with the bind password in it say.
func walkShown(v any, path string) (*masker, any) {
	if mayShow(v) {
		first := &masker{people: true}
		first.mask(v, path)
		if own := distinct(first.own); len(own) <= maxKnown && first.opened <= maxOpened {
			m := &masker{people: true, known: own}
			return m, m.mask(v, path)
		}
	}
	strict := &masker{}
	return strict, strict.mask(v, path)
}

// mayShow says whether values have a field by which ShowValues may show
// more than MaskValues: most have none, and are masked once.
func mayShow(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if k == existingSecret || isObject(val) && opened(k) || mayShow(val) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(x, mayShow)
	}
	return false
}

// existingSecret is the field by which charts name a Secret that is there.
const existingSecret = "existingSecret"

// opened says whether ShowValues looks at the values of an object under
// this name: auth, authorization and authentication. Not at those of
// other names with auth in them (authKeys, basicAuth), nor of a
// credential's (authCertificates).
func opened(name string) bool {
	return (strings.EqualFold(name, "auth") || scrub.HoldsSettings(name)) && !helmCredential.MatchString(name)
}

// inOpened is where in an opened object a value is.
type inOpened struct {
	// settings: MaskValues shows this object's settings too, as it and
	// all that opened it are ones scrub.HoldsSettings; not below auth.
	settings bool
	// people: below users and the like, whose fields are people's names,
	// so that none is a known setting.
	people bool
}

func isObject(v any) bool {
	_, ok := v.(map[string]any)
	return ok
}

// peopleFields hold people or accounts by their names.
var peopleFields = words("users user accounts account logins login members people clients principals basic")

// maskOpened masks what is found under field in an opened object.
func (m *masker) maskOpened(field string, v any, path string, in inOpened) any {
	setting := in.settings && scrub.Setting(field)
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		name, _ := x["name"].(string)
		for k, val := range x {
			p := path + "." + k
			switch {
			case m.namesSecret(k, val):
				out[k] = m.mask(val, p)
			case isObject(val) && opened(k):
				below := in
				below.settings = in.settings && scrub.HoldsSettings(k)
				out[k] = m.maskOpened("", val, p, below)
			case credentialKey(k):
				out[k] = m.maskAll(val, p)
			case k == "value" && credentialKey(name):
				out[k] = m.maskAll(val, p)
			default:
				below := in
				below.people = in.people || peopleFields[strings.ToLower(k)]
				out[k] = m.maskOpened(k, val, p, below)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			p := indexed(path, i)
			if _, ok := val.(string); ok && i > 0 && secretFlag(x[i-1]) && !setting {
				out[i] = m.maskAll(val, p)
				continue
			}
			out[i] = m.maskOpened(field, val, p, in)
		}
		return out
	case string:
		if x == "" {
			return x
		}
		if !setting && m.shows(x, func() bool { return clearSetting(x) || !in.people && knownSetting(field, x) }) {
			return x
		}
	case nil, bool:
		return v
	}
	if setting {
		return m.mask(v, path)
	}
	return m.hideUnsure(path, v)
}

// shows says whether a value is shown that MaskValues would hide: is says
// what it is, and it holds nothing that looks like a credential, nor one
// found elsewhere.
func (m *masker) shows(s string, is func() bool) bool {
	if len(s) > maxSetting || !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) || !is() ||
		scrub.Text(s) != s || scrub.Credential(s) {
		return false
	}
	for _, k := range m.known {
		if s == k || replaceable(k) && strings.Contains(s, k) {
			return false
		}
	}
	m.opened++
	return true
}

// namesSecret says whether a field names an existing Secret rather than
// holding what is secret, and people see it: existingSecret: shop-db.
func (m *masker) namesSecret(key string, value any) bool {
	if !m.people || key != existingSecret {
		return false
	}
	s, ok := value.(string)
	return ok && m.shows(s, func() bool { return len(validation.IsDNS1123Subdomain(s)) == 0 && plainName(s) })
}

// clearSetting says whether a value is a setting whatever its field is
// called: an address with no credential, a DN, an LDAP filter, or
// addresses or ranges of a network.
func clearSetting(s string) bool {
	return isAddress(s) || isDN(s) || isFilter(s) || isNetwork(s)
}

// knownSetting says whether field is a known setting and the value one it
// may have. All but a group's name are words of a list: a password may
// stand under any name.
func knownSetting(field, s string) bool {
	field = strings.ToLower(field)
	switch {
	case knownWords[field] != nil:
		return knownWords[field][strings.ToLower(s)]
	case durations[field]:
		return len(s) <= 16 && duration.MatchString(s)
	case field == "group":
		return len(s) <= 64 && groupName.MatchString(s) && plainName(s)
	}
	return false
}

func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(s) {
		out[w] = true
	}
	return out
}

var (
	// ldapAttrs are the attributes a directory is searched by, in small
	// letters; none holds a credential.
	ldapAttrs = words("uid cn sn mail name member memberof memberuid uniquemember objectclass objectcategory " +
		"samaccountname userprincipalname useraccountcontrol grouptype displayname givenname ou dc o entrydn distinguishedname " +
		"entryuuid objectguid gidnumber uidnumber employeetype employeenumber title department email")
	claims = words("email sub name preferred_username username upn nickname groups roles group role realm_access.roles")

	knownWords = map[string]map[string]bool{
		"mode":          words("ldap oidc local none kubernetes oauth oauth2 saml basic internal external database github gitlab google webhook rbac"),
		"anonymousrole": words("viewer admin"),
		"usernameattr":  ldapAttrs, "emailattr": ldapAttrs, "nameattr": ldapAttrs,
		"usernameclaim": claims, "groupsclaim": claims,
	}
	durations = words("accessttl sessionidle sessionmax outagesession syncinterval")
	duration  = regexp.MustCompile(`^(?:[0-9]{1,6}(?:ms|s|m|h|d))+$`)
	groupName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]*$`)
)

// plainName says whether a name reads as one: it has a letter, a digit
// only beside another word (221b-admins; not hunter2), and nothing random.
func plainName(s string) bool {
	return strings.ContainsFunc(s, unicode.IsLetter) && !random(s) &&
		(!strings.ContainsAny(s, "0123456789") || strings.ContainsAny(strings.Trim(s, " ._-"), " ._-"))
}

// random says whether a text has a run of letters and digits that looks
// made up, as a key or a token is: a very long one, one that changes
// between letters and digits, or between small letters and capitals, again
// and again, or a hex one.
func random(s string) bool {
	for _, run := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		turns, capitals, digits, letters, hex := 0, 0, 0, 0, true
		var last rune
		for _, r := range run {
			if last != 0 && unicode.IsDigit(r) != unicode.IsDigit(last) {
				turns++
			}
			if unicode.IsLower(last) && unicode.IsUpper(r) {
				capitals++
			}
			if unicode.IsDigit(r) {
				digits++
			} else {
				letters++
				hex = hex && strings.ContainsRune("abcdefABCDEF", r)
			}
			last = r
		}
		n := digits + letters
		if n > 24 || n >= 6 && turns >= 4 || capitals >= 4 || hex && n >= 8 && digits > 0 && letters > 0 || digits > 10 {
			return true
		}
	}
	return false
}

var (
	addressSchemes = words("http https ldap ldaps")
	port           = regexp.MustCompile(`^[0-9]{0,5}$`)
	// pathWord is a part of an address's path: a word or a version. A
	// webhook's address has its key there.
	pathWord = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z._-]{0,19}|v[0-9](?:\.[0-9])?|)$`)
)

// isAddress says whether a value is an address that carries no
// credential: no user, no query, and a host and a path of plain words.
func isAddress(s string) bool {
	if strings.ContainsAny(s, "@%?#\\ ;,={}$") {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || !addressSchemes[strings.ToLower(u.Scheme)] || u.User != nil || u.Opaque != "" || !port.MatchString(u.Port()) {
		return false
	}
	host := u.Hostname()
	if _, err := netip.ParseAddr(host); err != nil && (len(validation.IsDNS1123Subdomain(strings.ToLower(host))) > 0 || random(host)) {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	for _, p := range parts {
		if !pathWord.MatchString(p) || random(p) {
			return false
		}
	}
	return len(parts) <= 6
}

// isNetwork says whether a value is network addresses or ranges, parted
// by commas.
func isNetwork(s string) bool {
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if strings.Contains(p, "%") {
			// A zone is any text.
			return false
		}
		if _, err := netip.ParsePrefix(p); err == nil {
			continue
		}
		if _, err := netip.ParseAddr(p); err != nil {
			return false
		}
	}
	return true
}

var (
	dnAttrs = words("cn ou dc o c l st uid")
	dnValue = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)
)

// isDN says whether a value is a distinguished name, of the attributes
// names are made of and plain values. One part alone is a DN when it is a
// tree's (dc=corp).
func isDN(s string) bool {
	parts := strings.Split(s, ",")
	for _, p := range parts {
		attr, val, ok := strings.Cut(strings.TrimSpace(p), "=")
		attr = strings.ToLower(attr)
		if !ok || !dnAttrs[attr] || !dnValue.MatchString(val) || random(val) || len(parts) == 1 && (attr != "dc" && attr != "o" || !plainName(val)) {
			return false
		}
	}
	return true
}

var (
	// filterItem is one comparison of a filter, without its parentheses.
	filterItem = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9-]*)(?::[0-9.]{1,40}:)?[~<>]?=([^()]*)$`)
	// filterBlank is where the program puts what was typed.
	filterBlank = regexp.MustCompile(`\{\{?[A-Za-z0-9_.]{1,32}\}?\}|%[su]`)
	filterValue = regexp.MustCompile(`^[A-Za-z0-9 ._*@-]{0,64}$`)
)

// isFilter says whether a value is an LDAP filter that compares only
// attributes a directory is searched by, with plain values.
func isFilter(s string) bool {
	rest, ok := readFilter(s, 0)
	return ok && rest == ""
}

// readFilter reads a filter at the start of s, and gives what follows it.
func readFilter(s string, depth int) (string, bool) {
	if depth > 8 || !strings.HasPrefix(s, "(") {
		return "", false
	}
	s = s[1:]
	if s != "" && strings.ContainsRune("&|!", rune(s[0])) {
		s = s[1:]
		for n := 0; ; n++ {
			if strings.HasPrefix(s, ")") {
				return s[1:], n > 0
			}
			var ok bool
			if s, ok = readFilter(s, depth+1); !ok {
				return "", false
			}
		}
	}
	item, rest, ok := strings.Cut(s, ")")
	if !ok {
		return "", false
	}
	m := filterItem.FindStringSubmatch(item)
	if m == nil || !ldapAttrs[strings.ToLower(m[1])] {
		return "", false
	}
	val := filterBlank.ReplaceAllString(m[2], "x")
	return rest, isDN(val) || filterValue.MatchString(val) && !random(val)
}
