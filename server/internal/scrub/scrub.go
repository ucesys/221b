// Package scrub removes what looks like a credential from text: tool
// results before they leave for the Claude API, and every audit record.
package scrub

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"sigs.k8s.io/yaml"
)

// Redacted is what a scrubbed value is replaced with.
const Redacted = "[REDACTED]"

// secretWords are what mark a name as holding a secret, in any case, for
// the patterns below and SecretName alike.
const secretWords = `password|passwd|passphrase|passcode|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|dsn|connection[_-]?string|conn[_-]?str|cookie|key[_-]?data`

const (
	nameChars = `[A-Za-z0-9_.-]*`
	// secretKey is a name that may hold a secret, in text. "pass" counts
	// only as a word of its own (db_pass, smtpPass, DB_PASS), so that
	// passed and passive do not. "auth" counts anywhere, and what matches
	// is asked of SecretName, which knows the names with "auth" in them
	// that hold none (authName).
	secretKey = `(?:(?i:` + nameChars + `(?:` + secretWords + `|auth)` + nameChars + `)|` + nameChars + `(?:[Pp]ass(?:[_.A-Z-]` + nameChars + `)?|PASS(?:[_.-]` + nameChars + `)?))`
	// secretValue is a value after such a name: quoted, quoted inside a
	// JSON string, or up to the next separator.
	secretValue = `(?:\\+".*?\\+"(?:\s*[,}\]]|\s*$)|"[^"]*"|'[^']*'|[^\s,;&}\]]+)`
	// pairValue is secretValue for a key=value pair: a list of plain
	// values whole, and not an object or a list of them ({" or [{), nor a
	// bare value that ends in : (a child key).
	pairValue = `(?:\\+".*?\\+"(?:\s*[,}\]]|\s*$)|"[^"]*"|'[^']*'|\[[^\[\]{}\n]*\]|[{\[][^"'{\[\s\\,;&}\]][^\s,;&}\]]*|[^\s,;&}\]{\[](?:[^\s,;&}\]]*[^\s,;&}\]:])?)`
)

// tokenLead is what may stand before a token: the text's start, a
// character that is not a word's, or an escape or a percent-encoded
// character (\x22, \u0022, %22, %3D), after which \b would not hold.
const tokenLead = `(^|[^A-Za-z0-9_]|\\x[0-9A-Fa-f]{2}|\\u00[0-9A-Fa-f]{2}|%[0-9A-Fa-f]{2})`

// skLead is tokenLead for sk-, which is also a word of names: not after
// - or . either.
const skLead = `(^|[^A-Za-z0-9_.-]|\\x[0-9A-Fa-f]{2}|\\u00[0-9A-Fa-f]{2}|%[0-9A-Fa-f]{2})`

// The shapes of real credentials, whatever words stand around them. Text
// removes them with the rest; Credential looks for them alone.
var (
	// PEM and PGP private keys.
	rePEM = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?(-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|$)`)
	// A private key's PEM block with key material after its header, for
	// Credential: on the next line, after armour headers (PGP's Version:,
	// an encrypted key's Proc-Type:), also in a JSON string's \n, or on the
	// same line. rePEM takes a header alone, as Text should.
	rePrivateKey = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----(?:[ \t]*(?:\r?\n|\\(?:r\\)?n)(?:[ \t]*[A-Za-z][A-Za-z-]*:[^\r\n\\]*(?:\r?\n|\\(?:r\\)?n))*(?:\s|\\(?:r\\)?n)*([A-Za-z0-9+/]{6,})|[ \t]+([A-Za-z0-9+/]{20,}))`)
	// A PEM block in base64 ("-----BEGIN" is LS0tLS1CRUdJTi), as a
	// kubeconfig's client-key-data holds one; base64PrivateKey says
	// whether it is a private key's.
	reBase64PEM = regexp.MustCompile(`LS0tLS1CRUdJTi[A-Za-z0-9+/]{16,}={0,2}`)
	// JSON Web Tokens, wherever they are: also right after an escape or a
	// percent-encoded character (\x22eyJ…, %3DeyJ…), so with no \b.
	reJWT = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{0,}`)
	// Tokens of well-known formats: AWS access keys, GitHub, Slack, OpenAI
	// and Anthropic API keys, Google API keys, GitLab. Each starts after
	// tokenLead, which Text keeps, and runs as far as its characters go:
	// one that ends in - has no \b after it.
	tokenShapes = []*regexp.Regexp{
		regexp.MustCompile(tokenLead + `(?:AKIA|ASIA)[A-Z0-9]{16}\b`),
		regexp.MustCompile(tokenLead + `gh[pousr]_[A-Za-z0-9]{30,}\b`),
		regexp.MustCompile(tokenLead + `github_pat_[A-Za-z0-9_]{40,}\b`),
		regexp.MustCompile(tokenLead + `xox[abposr]-[A-Za-z0-9-]{10,}`),
		// Not inside a name: payments-sk-worker-7f9c8d6b5-x2v7q is a pod.
		regexp.MustCompile(skLead + `sk-[A-Za-z0-9_-]{20,}`),
		regexp.MustCompile(tokenLead + `AIza[0-9A-Za-z_-]{35}\b`),
		regexp.MustCompile(tokenLead + `glpat-[A-Za-z0-9_-]{20,}`),
	}
	// A bearer token written out, on the scheme's line.
	reBearer = regexp.MustCompile(`(?i)\bbearer[ \t]+([A-Za-z0-9\-._~+/]{20,}=*)`)
	// An HTTP Basic value: user:password in base64.
	reBasic = regexp.MustCompile(`(?i)\bbasic[ \t]+([A-Za-z0-9+/]{4,}={0,2})`)
	// A password in an address: scheme://user:password@host. The password
	// runs to the last @, as in Text, so it may hold @ itself, and the user
	// may hold @ too.
	reURLPassword = regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/]*:([^\s"'<>]+)@`)
	// What such a match takes for a password when the address has no user
	// but a port: the port, then its path or query up to an @ further on
	// (an image digest, PromQL's @, an e-mail address in the query).
	rePortPath = regexp.MustCompile(`^[0-9]+[/?#]`)
	// A token shape's fixed start, before the part that is the secret.
	reTokenPrefix = regexp.MustCompile(`^(?:AKIA|ASIA|gh[pousr]_|github_pat_|xox[abposr]-|sk-|AIza|glpat-)`)
	// "your" as a word of a token's body: sk-your-api-key-goes-here.
	reYourWord = regexp.MustCompile(`(?i)(?:^|[-_])your(?:[-_]|$)`)
	reDigit    = regexp.MustCompile(`[0-9]`)
	reLetter   = regexp.MustCompile(`[A-Za-z]`)
	// What stands in for a password: $VAR, ${VAR}, $(command), <password>,
	// {{ .x }}, [REDACTED], a format verb (%s, %(password)s) or %VAR%, ***,
	// xxx or …, a variable's name in capitals (YOUR_DB_PASSWORD,
	// GITHUB_TOKEN, PAT), or a word for what goes there (password,
	// your_password, password_here, changeme, REPLACE_ME). A word with more
	// after it (Passw0rd, password2024, ADMIN_PASS_2024) is a password, and
	// so is a value that only starts with $ or % (a percent-encoded
	// character). placeholder removes backslashes first.
	rePlaceholder = regexp.MustCompile(`(?i)^(?:\$\{[^}]*\}|\$\(.*|\$[A-Za-z_][A-Za-z0-9_]*|<.*>|\{.*\}|\[.*\]|%(?:\[[0-9]+\])?[-+# 0]*[0-9]*(?:\.[0-9]+)?[a-z]|%\([A-Za-z_][A-Za-z0-9_]*\)[a-z]|%[A-Za-z_][A-Za-z0-9_]*%|\*+|x+|\.+|…+|` +
		`(?-i:(?:[A-Z][A-Z0-9]*_)*(?:PASSWORD|PASSWD|PASS|PWD|TOKEN|SECRET|KEY|PAT)(?:_[A-Z][A-Z0-9]*)*)|` +
		`(?:your|my|the)?[_-]?(?:pass(?:word|wd)?|pwd|secret|token|change[_-]?me|replace[_-]?me|example|redacted)(?:[_-]?here)?)$`)
)

// Credential says whether text carries a real credential's shape: a
// private key's PEM block with key material in it, a JSON Web Token, a
// token of a well-known format (not one of X's, nor one written for
// "your" key), a bearer token written out (twenty characters or more,
// letters and digits; not a JWT's header cut short, nor a placeholder),
// an HTTP Basic value whose user:password has a password that is not a
// placeholder, a password in an address that is not one, or a literal
// value after a key, flag or header that names a secret (DB_PASSWORD=,
// --password, --from-literal, mysql -p, curl -u, Cookie:, Authorization:)
// when it is no placeholder, has ten characters or more and holds a
// letter and a digit or a symbol. Words such as password or token, and a
// key=value pair whose value is a word, are not enough: Text removes those
// from what tools return, erring towards too much, while Credential is
// for what a model wrote, such as an answer, where prose about a password
// is no leak.
func Credential(s string) bool {
	for _, m := range rePrivateKey.FindAllStringSubmatch(s, -1) {
		if keyMaterial(m[1] + m[2]) {
			return true
		}
	}
	if reJWT.MatchString(s) {
		return true
	}
	for _, m := range reBase64PEM.FindAllString(s, -1) {
		if base64PrivateKey(m) {
			return true
		}
	}
	for _, re := range tokenShapes {
		for _, m := range re.FindAllStringSubmatch(s, -1) {
			if !elided(reTokenPrefix.ReplaceAllString(m[0][len(m[1]):], "")) {
				return true
			}
		}
	}
	for _, m := range reBearer.FindAllStringSubmatch(s, -1) {
		// A whole JWT is reJWT's to judge; its header alone, cut short,
		// is what goes where one does (the console's own token field
		// shows eyJhbGciOiJSUzI1NiIs…).
		if strings.HasPrefix(m[1], "eyJ") || elided(m[1]) || placeholder(m[1]) {
			continue
		}
		if reDigit.MatchString(m[1]) && reLetter.MatchString(m[1]) {
			return true
		}
	}
	for _, m := range reBasic.FindAllStringSubmatch(s, -1) {
		if basicPassword(m[1]) {
			return true
		}
	}
	if urlPassword(s) {
		return true
	}
	for _, r := range valueRules {
		// Each search goes on from where the value started, not from the
		// match's end: a key's value may be the start of the next pair
		// ({"msg":"{\"api_key\":…), and matches would not overlap.
		for pos := 0; pos < len(s); {
			m := r.re.FindStringSubmatchIndex(s[pos:])
			if m == nil {
				break
			}
			name := ""
			if r.name > 0 {
				name = s[pos+m[2*r.name] : pos+m[2*r.name+1]]
			}
			if (r.name == 0 || secretKeyName(name)) && realValue(s[pos+m[2*r.value]:pos+m[2*r.value+1]]) {
				return true
			}
			pos += max(m[2*r.value], 1)
		}
	}
	for _, m := range reAuthorization.FindAllStringSubmatch(s, -1) {
		// Bearer and Basic are judged above.
		if scheme := strings.ToLower(m[1]); scheme != "bearer" && scheme != "basic" && realValue(m[2]) {
			return true
		}
	}
	for _, m := range reCookie.FindAllStringSubmatch(s, -1) {
		for _, c := range strings.Split(m[1], ";") {
			if _, v, ok := strings.Cut(c, "="); ok && realValue(strings.TrimSpace(v)) {
				return true
			}
		}
	}
	return false
}

// credValue is a value as Credential reads it: quoted, quoted inside a
// JSON string, or up to the next separator, on the line it starts on.
const credValue = `(\\*"[^"\n]*?\\*"|'[^'\n]*'|[^\s,;&}\]"'\x60]+)`

// valueRules find a value by what stands before it: a key, a flag, a
// command's option. name is the submatch that must be a secret's name
// (secretKeyName), 0 for none; value is the value's.
var valueRules = []struct {
	re          *regexp.Regexp
	name, value int
}{
	// key=value and key: value, also quoted and inside a JSON string.
	{regexp.MustCompile(`(?:^|[^A-Za-z0-9_.-])\\*["']?([A-Za-z0-9_.-]+)\\*["']?[ \t]*[:=][ \t]*` + credValue), 1, 2},
	// A flag and its value apart.
	{regexp.MustCompile(`(?:^|[\s"'\[,(])(-{1,2}[A-Za-z0-9][A-Za-z0-9_.-]*)[ \t]+` + credValue), 1, 2},
	// An environment variable's name and value: YAML on two lines, or JSON.
	{regexp.MustCompile(`\\*["']?\bname\\*["']?[ \t]*:[ \t]*\\*["']?([A-Za-z0-9_.-]+)\\*["']?[ \t]*(?:,|\r?\n)[ \t]*(?:-[ \t]+)?\\*["']?value\\*["']?[ \t]*:[ \t]*` + credValue), 1, 2},
	// A registry login's -p.
	{regexp.MustCompile(`\b(?:docker|podman|nerdctl|buildah|skopeo|oras|helm)\b[^\n]*?\slogin\b[^\n]*?\s-p[ \t]+` + credValue), 0, 1},
	// A MySQL client's password, joined to its -p.
	{regexp.MustCompile(`\b(?:mysql|mysqldump|mysqladmin|mysqlsh|mariadb|mariadb-dump)\b[^\n]*?\s-p([^\s"'-]\S*)`), 0, 1},
	// A Secret's literal value, whatever its key is called.
	{regexp.MustCompile(`--from-literal[= ]\\*["']?[^=\s"'\\]+=` + credValue), 0, 1},
	// user:password after -u or --user (curl, wget, httpie's -a).
	{regexp.MustCompile(`(?:^|[\s"'])(?:-u|-a|--user|--proxy-user|--auth)[ \t=]*\\*["']?[^\s:"'\\]*:` + credValue), 0, 1},
}

var (
	// An unquoted value that is code: sys.argv[1], os.getenv(…).
	reCode = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*[\[(]`)
	// An Authorization header: its scheme, if any, and its value.
	reAuthorization = regexp.MustCompile(`(?i)\b(?:proxy-)?authorization\\*["']?[ \t]*[:=][ \t]*\\*["']?(?:(bearer|basic|token|apikey|api-key|key|digest|negotiate)[ \t]+)?([^\s"'\\,]+)`)
	// A Cookie or Set-Cookie header's pairs.
	reCookie = regexp.MustCompile(`(?i)\b(?:set-)?cookie\\*["']?[ \t]*:[ \t]*([^\r\n"]+)`)
	// The names of the words a secret's name ends in; pass and pwd also
	// need to stand as a word of their own (bypass and compass do not).
	reSecretEnd = regexp.MustCompile(`(?i)(?:password|passwd|passphrase|passcode|secret|token|api[_.-]?key|access[_.-]?key|secret[_.-]?key|private[_.-]?key|credential|(?:^|[_.-])(?:pass|pwd)|[a-z0-9](?-i:Pass|Pwd)|(?-i:^[A-Z0-9_.-]*(?:PASS|PWD)))$`)
)

// secretKeyName says whether the name of a key or a flag ends in a word
// that names a secret (db_password, client_secret, --token, smtpPass),
// where one that ends otherwise (secretName, tokenPath, --password-stdin)
// names something else, and an existing secret's name is a reference.
func secretKeyName(name string) bool {
	name = strings.TrimLeft(name, "-")
	return reSecretEnd.MatchString(name) && !strings.HasPrefix(strings.ToLower(name), "existing")
}

// realValue says whether a value Credential found by its key is a secret:
// not a placeholder nor code, ten characters or more, with a letter and a digit or
// a symbol such as ! or base64's = (token: abc123def and password:
// required-for-login are not).
func realValue(v string) bool {
	v = strings.ReplaceAll(v, `\`, "")
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		v = v[1 : len(v)-1]
	} else if reCode.MatchString(v) {
		return false
	}
	v = strings.TrimRight(v, ".,;:)")
	return utf8.RuneCountInString(v) >= 10 && reLetter.MatchString(v) && (reDigit.MatchString(v) || strings.ContainsAny(v, "!#%^&*+=?~")) && !placeholder(v)
}

// urlPassword says whether text holds an address with a password that is
// not a placeholder. A port and its path are no password, but an address
// inside that path (a redirect's target) may hold one.
func urlPassword(s string) bool {
	for _, m := range reURLPassword.FindAllStringSubmatch(s, -1) {
		if rePortPath.MatchString(m[1]) {
			if urlPassword(m[1] + "@") {
				return true
			}
			continue
		}
		if !placeholder(m[1]) {
			return true
		}
	}
	return false
}

// elided says whether a token's body stands in for one: all X's, or
// written for a person to fill in ("your" as a word of it).
func elided(body string) bool {
	return strings.Trim(body, "xX") == "" || reYourWord.MatchString(body)
}

// base64PrivateKey says whether a PEM block in base64 is a private key's:
// its first line, decoded, is a PRIVATE KEY header.
func base64PrivateKey(m string) bool {
	head := m[:min(len(m), 80)&^3]
	b, err := base64.StdEncoding.DecodeString(head)
	if err != nil {
		return false
	}
	line, _, _ := strings.Cut(string(b), "\n")
	return strings.Contains(line, "PRIVATE KEY")
}

// keyMaterial says whether what follows a private key's header is base64
// rather than a word: it holds a digit, + or /, or a capital letter after
// a small one's start (MIIEow), where "followed", "Followed" and
// "REDACTED" do not.
func keyMaterial(m string) bool {
	if strings.ContainsAny(m, "0123456789+/") {
		return true
	}
	return strings.ContainsFunc(m[1:], unicode.IsUpper) && strings.ContainsFunc(m, unicode.IsLower)
}

// placeholder says whether a value stands in for a password, escaped or
// not: a heredoc's \${DB_PASSWORD} and Markdown's \*\*\* are placeholders.
func placeholder(v string) bool {
	return rePlaceholder.MatchString(strings.ReplaceAll(v, `\`, ""))
}

// basicPassword says whether an HTTP Basic value decodes to user:password
// with a password that is not a placeholder.
func basicPassword(v string) bool {
	b, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		if b, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(v, "=")); err != nil {
			return false
		}
	}
	if !utf8.Valid(b) || strings.ContainsFunc(string(b), func(r rune) bool { return !unicode.IsPrint(r) }) {
		return false
	}
	_, pw, ok := strings.Cut(string(b), ":")
	return ok && pw != "" && !placeholder(pw)
}

// scrubbers find what looks like a credential in text that leaves for the
// Claude API (P5-03): log lines above all, but every tool result passes
// through them. They err towards removing too much.
var scrubbers = append([]scrubber{
	// PEM and PGP private keys in base64 (Text removes the PEM blocks
	// themselves first).
	{re: reBase64PEM, check: base64PrivateKey},
	// Authorization and cookie headers, and bearer tokens.
	// Also as a JSON pair, and with the value on the header's line.
	{re: regexp.MustCompile(`(?i)(\\*["']?\b((?:proxy-)?authorization|(?:set-)?cookie)\\*["']?[ \t]*[:=][ \t]*)(?:\\*"[^"\n]*?\\*"|'[^'\n]*'|[^\r\n]+)`), keep: 1, name: 2, objects: true},
	// Or on the line below it, when that is no field of its own.
	{re: regexp.MustCompile(`(?i)(\\*["']?\b((?:proxy-)?authorization|(?:set-)?cookie)\\*["']?[ \t]*[:=][ \t]*\r?\n[ \t]+)[^\s#{\[][^\r\n]*`), keep: 1, name: 2, notField: true},
	{re: regexp.MustCompile(`(?i)(\b(?:bearer|basic|token)\s+)[A-Za-z0-9\-._~+/]{8,}=*`), keep: 1},
	// JSON Web Tokens, wherever they are.
	{re: reJWT},
	// Credentials in URLs: scheme://user:password@host. The password runs
	// to the last @ of the address, so it may hold / or @ itself, and the
	// user may hold @ too (an e-mail address as an SMTP login).
	{re: regexp.MustCompile(`(\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/]*:)[^\s"'<>]*(@)`), keep: -1},
	// An environment variable's name and value, as text: JSON or YAML.
	{re: regexp.MustCompile(`(?m)(\\*["']?\bname\\*["']?\s*[:=]\s*\\*["']?(` + secretKey + `)\\*["']?\s*,?\s*(?:-\s+)?\\*["']?value\\*["']?\s*[:=]\s*)` + secretValue), keep: 1, name: 2},
	// A command-line flag followed by its value.
	{re: regexp.MustCompile(`(?m)((?:^|[\s"'\[,])-{1,2}(` + secretKey + `)["']?(?:\s*,\s*|\s+))` + secretValue), keep: 1, name: 2},
	// A MySQL client's password, joined to its -p.
	{re: regexp.MustCompile(`(?m)(\b(?:mysql|mysqldump|mysqladmin|mysqlsh|mariadb|mariadb-dump)\b[^\n]*?\s-p)(?:"[^"]*"|'[^']*'|[^\s"'-]\S*)`), keep: 1},
	// A Secret's literal value, whatever its key is called.
	{re: regexp.MustCompile(`(--from-literal[= ]\\*["']?[^=\s"'\\]+=)` + secretValue), keep: 1},
	// curl's user:password.
	{re: regexp.MustCompile(`(\bcurl\b[^\n]*?\s(?:-u\s*|--user[=\s]\s*)\\*["']?[^\s:"'\\]*:)` + secretValue), keep: 1},
	// key=value and key: value pairs whose key names a secret, also inside
	// a JSON string. The value is on the key's line, and is no object and
	// no key of its own: under a secret-named parent (auth: in a chart's
	// values, {"auth": {"password": …}}) the child pairs are matched on
	// their own. A list of plain values is taken whole.
	{re: regexp.MustCompile(`(?m)((?:\\*["'])?(` + secretKey + `)(?:\\*["'])?[ \t]*[:=][ \t]*)` + pairValue), keep: 1, name: 2, objects: true, exempt: true},
	// A YAML plain value on the line below its key.
	{re: regexp.MustCompile(`(?m)((?:\\*["'])?(` + secretKey + `)(?:\\*["'])?[ \t]*:[ \t]*\r?\n[ \t]+)(?:"[^"\n]*"|'[^'\n]*'|[^\s:#,;&}\]{\["'][^\s:,;&}\]]*)[ \t]*\r?$`), keep: 1, name: 2},
}, tokenScrubbers()...)

// scrubber is one of scrubbers.
type scrubber struct {
	re    *regexp.Regexp
	keep  int               // the submatch to keep in front of the redaction, 0 for none, -1 for the first in front and the second after
	check func(string) bool // for keep 0: whether a match is a credential, nil for always
	// exempt: a JSON pair of notSecretFields whose value is of the kind
	// that field holds stays (exemptPair), as JSON left it.
	exempt bool
	// name: the submatch that is the name the value stands under, 0 for
	// none. A name that SecretName does not take keeps its value, and the
	// search goes on from there.
	name int
	// objects: an object or a JSON list under a name that HoldsSettings
	// stays, as scrubSettings left it.
	objects bool
	// notField: a value that is a field or an item of a list stays.
	notField bool
}

// field is a line that is a YAML field or an item of a list.
var field = regexp.MustCompile(`^(?:-(?:\s|$)|["']?[A-Za-z0-9_./-]+["']?:(?:\s|$))`)

// keeps says whether a match keeps its value: name is what the value
// stands under, v the value.
func (sc scrubber) keeps(name, v string) bool {
	return !SecretName(name) || sc.notField && field.MatchString(v) || sc.objects && HoldsSettings(name) && objectStart.MatchString(v)
}

// replace redacts the values of sc's matches behind the submatch it keeps.
func (sc scrubber) replace(s string) string {
	var b strings.Builder
	last := 0
	for pos := 0; pos < len(s); {
		m := sc.re.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		start, value, end := pos+m[2*sc.keep], pos+m[2*sc.keep+1], pos+m[1]
		key, v := s[start:value], s[value:end]
		if sc.name > 0 && sc.keeps(s[pos+m[2*sc.name]:pos+m[2*sc.name+1]], v) {
			// The value may be another name, or hold one.
			pos = value
			continue
		}
		pos = end
		// A value that is itself already redacted stays as it is, so
		// scrubbing again changes nothing; one that holds a redaction and
		// more (a DSN whose URL password went first) is redacted whole.
		if onlyRedacted(v) || sc.exempt && exemptPair(key, v) {
			continue
		}
		b.WriteString(s[last:value])
		b.WriteString(redactValue(key, v))
		last = end
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// tokenScrubbers are the well-known token shapes, each, keeping what
// stands before the token.
func tokenScrubbers() []scrubber {
	out := make([]scrubber, len(tokenShapes))
	for i, re := range tokenShapes {
		out[i] = scrubber{re: re, keep: -1}
	}
	return out
}

// blockKey is a YAML key that names a secret and whose value is the block
// on the lines below it.
var blockKey = regexp.MustCompile(`(?m)^([ \t]*(?:-[ \t]+)?["']?(` + secretKey + `)["']?[ \t]*:)[ \t]*[|>][-+0-9]*[ \t]*\r?$`)

// scrubBlocks removes the blocks of such keys: every line under the key
// that is indented further, and the blank ones between them.
func scrubBlocks(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range blockKey.FindAllStringSubmatchIndex(s, -1) {
		if m[0] < last || !SecretName(s[m[4]:m[5]]) {
			continue
		}
		line := s[m[0]:m[1]]
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		b.WriteString(s[last:m[0]])
		b.WriteString(s[m[2]:m[3]] + " " + Redacted)
		last = m[1]
		for last < len(s) {
			next, _, _ := strings.Cut(s[last+1:], "\n")
			trimmed := strings.TrimLeft(next, " \t")
			if strings.TrimSpace(next) != "" && len(next)-len(trimmed) <= indent {
				break
			}
			last += 1 + len(next)
		}
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// Scrub removes what looks like a credential from text.
func Text(s string) string {
	if s == "" {
		return s
	}
	// PEM and PGP private keys go first, whole: a block key's scrub stops at
	// a line indented less than the key, which a key's body may be.
	s = scrubSettings(scrubBlocks(rePEM.ReplaceAllString(s, Redacted)))
	for _, sc := range scrubbers {
		switch {
		case sc.keep == 0 && sc.check != nil:
			s = sc.re.ReplaceAllStringFunc(s, func(m string) string {
				if sc.check(m) {
					return Redacted
				}
				return m
			})
		case sc.keep == 0:
			s = sc.re.ReplaceAllString(s, Redacted)
		case sc.keep == -1:
			s = sc.re.ReplaceAllString(s, "${1}"+Redacted+"${2}")
		default:
			s = sc.replace(s)
		}
	}
	return s
}

// onlyRedacted says whether a value is a redaction and nothing else:
// quoted or not, also cut at its "]" by a value that ends there.
func onlyRedacted(v string) bool {
	return strings.TrimRight(strings.Trim(v, `\"' `), "]") == Redacted[:len(Redacted)-1]
}

// redactValue is what a value becomes: a quoted one keeps its quotes (and
// what a JSON string's match took after them), and one after a JSON key
// is quoted, so JSON stays JSON.
func redactValue(key, v string) string {
	open := len(v) - len(strings.TrimLeft(v, `\`))
	if open < len(v) && (v[open] == '"' || v[open] == '\'') {
		if i := strings.LastIndexByte(v, v[open]); i > open {
			j := i
			for j > open+1 && v[j-1] == '\\' {
				j--
			}
			return v[:open+1] + Redacted + v[j:]
		}
	}
	if q := jsonQuote(key); q != "" {
		return q + Redacted + q
	}
	return Redacted
}

// jsonQuote is the quote a JSON key ends in, with the backslashes before
// it inside a JSON string, or "" for a key that is not quoted.
func jsonQuote(key string) string {
	k := strings.TrimRight(key, " \t:=,")
	if !strings.HasSuffix(k, `"`) {
		return ""
	}
	return k[len(strings.TrimRight(k[:len(k)-1], `\`)):]
}

var reJSONScalar = regexp.MustCompile(`^(?:-?[0-9]+(?:\.[0-9]+)?(?:[eE][-+]?[0-9]+)?|true|false|null)$`)

// exemptPair says whether a JSON pair is one of notSecretFields with a
// value of the kind it holds: a count or a flag for any of them, a
// string for the names secretName and authMethod, a list for secretRefs.
// A string under secret or secretsRead is still redacted.
func exemptPair(key, v string) bool {
	name := strings.Trim(strings.TrimRight(key, " \t:="), `\"'`)
	if jsonQuote(key) == "" || !notSecretFields[name] {
		return false
	}
	v = strings.TrimSpace(v)
	switch {
	case reJSONScalar.MatchString(v):
		return true
	case strings.HasPrefix(strings.TrimLeft(v, `\`), `"`):
		return name == "secretName" || name == "authMethod"
	case strings.HasPrefix(v, "["):
		return name == "secretRefs"
	}
	return false
}

// Known also removes values known to be secret, wherever they appear:
// the API key itself, for one.
func Known(s string, known []string) string {
	for _, k := range known {
		if len(k) >= 6 {
			s = strings.ReplaceAll(s, k, Redacted)
		}
	}
	return Text(s)
}

// secretName matches names that look like they hold a secret, but for
// those with "auth" in them (authName).
var secretName = regexp.MustCompile(`(?i:` + secretWords + `)|[Pp]ass(?:$|[^a-z])|PASS(?:$|[^A-Z])`)

// SecretName says whether a name looks like it holds a secret: an
// environment variable's, a field's, a Helm value's.
func SecretName(name string) bool { return secretName.MatchString(name) || authName(name) }

// secretFlag is a command-line argument that names a secret and leaves its
// value to the next argument.
var secretFlag = regexp.MustCompile(`^-{1,2}` + secretKey + `$`)

// joinedPassword is a short -p with its value joined to it, as the MySQL
// clients take it. Arguments may stand apart from the command they are for,
// so no client is asked for here.
var joinedPassword = regexp.MustCompile(`^-p[^-=\s]`)

// userFlag is a flag whose next argument is user:password (curl, wget),
// and joinedUser one with user:password joined to it.
var (
	userFlag   = regexp.MustCompile(`^(?:-u|--user|--proxy-user|-U)$`)
	joinedUser = regexp.MustCompile(`^((?:-u|--user=|--proxy-user=|-U)[^:]*:).+`)
)

// notSecretFields are fields of the console's own rows whose names look
// secret but whose values are not: counts, flags and references.
var notSecretFields = map[string]bool{"secretsRead": true, "tokens": true, "secretRefs": true, "secrets": true, "secretName": true, "secretKeyRef": true, "secret": true, "authMethod": true}

// refFields are the fields of an object under a secret-named field that
// say what it refers to, not what it holds: imagePullSecrets' name,
// secretRef's name and optional.
var refFields = map[string]bool{"name": true, "namespace": true, "key": true, "path": true, "optional": true, "kind": true, "apiVersion": true}

// JSON scrubs a JSON document value by value: every string is
// scrubbed as text, a string field whose name looks secret is redacted, so
// is every string of an object or list under one (but for refFields, and
// the settings under one that HoldsSettings), and so is the value of a {"name": …, "value": …} pair (an environment
// variable) whose name does, and the argument after a flag that does. A
// string that is itself JSON, such as a last-applied annotation, is
// scrubbed the same way. Invalid JSON is scrubbed as text.
func JSON(b []byte) []byte {
	var v any
	if err := jsonUnmarshal(b, &v); err != nil {
		return []byte(Text(string(b)))
	}
	v = scrubValue(v, "", inNone)
	out, err := jsonMarshal(v)
	if err != nil {
		return []byte(Text(string(b)))
	}
	return out
}

// YAML scrubs a YAML document as JSON does a JSON one, so an
// object reads the same to the model in either form. Text that is not YAML
// is scrubbed as text.
func YAML(b []byte) []byte {
	j, err := yaml.YAMLToJSON(b)
	if err != nil {
		return []byte(Text(string(b)))
	}
	out, err := yaml.JSONToYAML(JSON(j))
	if err != nil {
		return []byte(Text(string(b)))
	}
	return out
}

// What an object above a value says of it.
const (
	inNone     = iota
	inSettings // one is under a name that HoldsSettings: every string goes but those of refFields and Setting
	inSecret   // one is under another secret's name: every string goes but those of refFields
)

// scrubValue scrubs a value found under field, with what the objects
// above it say of it.
func scrubValue(v any, field string, in int) any {
	secret := field != "" && SecretName(field) && !notSecretFields[field]
	switch x := v.(type) {
	case string:
		if x != "" && (secret || in == inSecret && !refFields[field] || in == inSettings && !refFields[field] && !Setting(field)) {
			return Redacted
		}
		return scrubString(x)
	case []any:
		scrubArgs(x)
		for i := range x {
			x[i] = scrubValue(x[i], field, in)
		}
		return x
	case map[string]any:
		if name, ok := x["name"].(string); ok && SecretName(name) {
			if _, ok := x["value"].(string); ok && x["value"] != "" {
				x["value"] = Redacted
			}
		}
		switch {
		case secret && HoldsSettings(field):
			in = max(in, inSettings)
		case secret:
			in = inSecret
		}
		for k, e := range x {
			x[k] = scrubValue(e, k, in)
		}
		return x
	}
	return v
}

// scrubString scrubs a string, value by value when it is itself JSON.
func scrubString(s string) string {
	if t := strings.TrimSpace(s); len(t) > 1 && (t[0] == '{' || t[0] == '[') && json.Valid([]byte(t)) {
		var v any
		if jsonUnmarshal([]byte(t), &v) == nil {
			if out, err := jsonMarshal(scrubValue(v, "", inNone)); err == nil {
				return string(out)
			}
		}
	}
	return Text(s)
}

// scrubArgs redacts what a list of command-line arguments gives away: the
// argument after a flag that names a secret, a joined -p, the password of
// user:password after -u or --user, and the value of --from-literal's
// key=value, apart from the flag or joined to it.
func scrubArgs(list []any) {
	for i, e := range list {
		s, ok := e.(string)
		if !ok {
			continue
		}
		if joinedPassword.MatchString(s) {
			list[i] = Redacted
		}
		if m := joinedUser.FindStringSubmatch(s); m != nil {
			list[i] = m[1] + Redacted
		}
		next, ok := "", i+1 < len(list)
		if ok {
			next, ok = list[i+1].(string)
		}
		if !ok {
			continue
		}
		switch {
		case secretFlag.MatchString(s) && SecretName(s):
			list[i+1] = Redacted
		case userFlag.MatchString(s):
			if u, _, ok := strings.Cut(next, ":"); ok {
				list[i+1] = u + ":" + Redacted
			}
		case s == "--from-literal":
			if k, _, ok := strings.Cut(next, "="); ok {
				list[i+1] = k + "=" + Redacted
			}
		}
	}
}
