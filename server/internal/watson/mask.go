package watson

import (
	"regexp"
	"slices"
	"strings"
)

// Hidden is what stands for a parameter's value where a command is
// recorded (DB-74).
const Hidden = "***"

// The flags whose value is a parameter, key=value: helm's --set and its
// kinds, and kubectl's --from-literal. Of each the key stays and the value
// is hidden. --set-literal and --from-literal take one key=value each,
// whatever the value holds; the others take a list, a=b,c=d.
var paramFlags = map[string]bool{"--set": false, "--set-string": false, "--set-json": false, "--set-literal": true, "--from-literal": true}

// The flags whose whole value is a secret.
var secretFlags = map[string]bool{"--password": true, "--token": true, "--kube-token": true}

// MaskLine is a command as it is recorded, in the audit log and the
// console's log (DB-74): the value of every parameter hidden, its name
// kept, so the record still says which command ran with which parameters.
// A parameter is what helm's --set, --set-string, --set-json and
// --set-literal and kubectl's --from-literal take, key=value, written
// apart from the flag or after an =; a list (a=b,c=d) hides each value.
// --set-file, -f and --values name a file, whose path stays; the release,
// the chart and the other words are not parameters, and stay. The value
// of --password, --token and --kube-token is hidden whole. kubectl label
// and annotate on a Secret hide the value of every label and annotation
// they set, and of their selector, the key kept: one can hold what the
// Secret holds (MX-54), as the Timeline says them (MX-49).
// A line with nothing to hide is returned as it is; one that cannot be
// read as words (a quote not closed) is cut before its first such flag.
func MaskLine(line string) string {
	// A comment is not part of the command, and can follow a flag whose
	// value it swallowed (--token #value): its text is hidden.
	if bare := stripComment(line); bare != line {
		if strings.TrimSpace(bare) == "" {
			return "# " + Hidden
		}
		return strings.TrimRight(MaskLine(bare), " ") + " # " + Hidden
	}
	words, err := split(line)
	if err != nil {
		return cutAtParams(line)
	}
	changed := false
	plain := make([]bool, len(words))
	// kubectl patch's patch can hold anything it sets, a Secret's data
	// included: hidden, unless it is the claim size Watson patches.
	patchLine := words[0] == "kubectl" && slices.Contains(words, "patch")
	onSecret := setsOnSecret(line, words)
	for i := 0; i < len(words); i++ {
		w := words[i]
		if onSecret && i > 0 && !strings.HasPrefix(w, "-") && strings.Contains(w, "=") {
			// A label or an annotation the command sets.
			if m := maskOne(w); m != w {
				words[i], plain[i], changed = quoteHidden(m), true, true
			}
			continue
		}
		name, value, joined := strings.Cut(w, "=")
		literal, param := paramFlags[name]
		selector := onSecret && name == "--selector"
		if onSecret && !strings.HasPrefix(w, "--") {
			// -l, alone or after other one-letter flags, its value apart,
			// after an = or right behind it (-lkey=value).
			if at := shortSelector(w); at > 0 {
				selector = true
				if rest := w[at:]; rest == "" {
					name, joined = w, false
				} else {
					masked := maskSelector(strings.TrimPrefix(rest, "="))
					if masked != strings.TrimPrefix(rest, "=") {
						if rest[0] == '=' {
							at++
						}
						words[i], plain[i], changed = w[:at]+quoteHidden(masked), true, true
					}
					continue
				}
			}
		}
		secret := secretFlags[name]
		if patchLine && (name == "--patch" || name == "-p") {
			v := value
			if !joined && i+1 < len(words) {
				v = words[i+1]
			}
			if _, err := ClaimSize(v); err != nil && v != Hidden {
				secret = true
			}
		}
		if !param && !secret && !selector {
			continue
		}
		if !joined {
			if i+1 >= len(words) {
				continue
			}
			i++
			value = words[i]
		}
		masked := Hidden
		switch {
		case selector:
			// The selector names the labels' values.
			masked = maskSelector(value)
		case param:
			masked = maskParams(value, literal)
		}
		if masked == value {
			continue
		}
		changed = true
		if joined {
			// The flag stays as typed, the value in quotes after it.
			words[i] = name + "=" + quoteHidden(masked)
			plain[i] = true
		} else {
			words[i] = quoteHidden(masked)
			plain[i] = true
		}
	}
	if !changed {
		return line
	}
	for i, w := range words {
		if !plain[i] {
			words[i] = shellQuote(w)
		}
	}
	return strings.Join(words, " ")
}

// setsOnSecret says a line is kubectl label or annotate on a Secret: its
// TYPE, or one of its TYPE/NAME, is a Secret. A line Watson cannot parse is
// one when it names label or annotate and a Secret anywhere, so that what
// it would set stays hidden.
func setsOnSecret(line string, words []string) bool {
	isSecret := func(t string) bool {
		t, _, _ = strings.Cut(strings.ToLower(t), ".")
		return t == "secret" || t == "secrets"
	}
	c, err := Parse(line)
	if err != nil {
		return namesSecretLabels(words)
	}
	if c.Tool != "kubectl" || len(c.Verb) == 0 || c.Verb[0] != "label" && c.Verb[0] != "annotate" || len(c.Positionals) == 0 {
		return false
	}
	for _, p := range c.Positionals {
		if t, _, ok := strings.Cut(p, "/"); ok && isSecret(t) {
			return true
		}
	}
	return slices.ContainsFunc(strings.Split(c.Positionals[0], ","), isSecret)
}

// namesSecretLabels says whether words name label or annotate and a Secret
// anywhere, whatever is before or between them.
func namesSecretLabels(words []string) bool {
	return (slices.Contains(words, "label") || slices.Contains(words, "annotate")) &&
		slices.ContainsFunc(words, func(w string) bool { return strings.Contains(strings.ToLower(w), "secret") })
}

// shortSelector is where the value of -l starts in a word of one-letter
// flags (-l, -lkey=value, -Al), right after the l; 0 when it has no -l. A
// flag that takes a value takes the rest of the word (-nlab is -n lab).
func shortSelector(w string) int {
	if len(w) < 2 || w[0] != '-' {
		return 0
	}
	for i := 1; i < len(w); i++ {
		switch w[i] {
		case 'l':
			return i + 1
		case 'A', 'R':
		default:
			return 0
		}
	}
	return 0
}

// The terms of a selector that name no value: a key alone, or !key; and
// the start of one that names a set of them.
var (
	selectorKey = regexp.MustCompile(`^\s*!?\s*[A-Za-z0-9._/-]+\s*$`)
	selectorSet = regexp.MustCompile(`^(\s*[A-Za-z0-9._/-]+\s+(?:in|notin)\s*\()`)
)

// maskSelector hides the values a label selector names, its keys kept:
// key=value, key==value, key!=value, and key in (a, b) and notin whole. A
// term that is none of these is hidden whole.
func maskSelector(v string) string {
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '(':
			depth++
		case ')':
			depth = max(0, depth-1)
		case ',':
			if depth == 0 {
				parts = append(parts, v[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, v[start:])
	for i, p := range parts {
		switch set := selectorSet.FindString(p); {
		case set != "":
			parts[i] = set + Hidden + ")"
		case strings.Contains(p, "="):
			key, value, _ := strings.Cut(p, "=")
			if !selectorKey.MatchString(strings.TrimSuffix(key, "!")) {
				parts[i] = Hidden
			} else if strings.TrimPrefix(value, "=") != "" {
				parts[i] = key + "=" + Hidden
			}
		case p == "" || selectorKey.MatchString(p):
		default:
			parts[i] = Hidden
		}
	}
	return strings.Join(parts, ",")
}

// quoteHidden writes a value with its parameters hidden in single quotes,
// as the API writes a saved command's parameters.
func quoteHidden(v string) string {
	if strings.Contains(v, "'") {
		return shellQuote(v)
	}
	return "'" + v + "'"
}

// maskParams hides the values of key=value parameters: one when literal,
// else a list split at the commas helm splits at (not inside {…} or [...],
// nor after a backslash).
func maskParams(v string, literal bool) string {
	if literal {
		return maskOne(v)
	}
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '\\':
			i++
		case '{', '[':
			depth++
		case '}', ']':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, v[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, v[start:])
	for i, p := range parts {
		parts[i] = maskOne(p)
	}
	return strings.Join(parts, ",")
}

// maskOne hides the value of one key=value; a key alone stays.
func maskOne(p string) string {
	for i := 0; i < len(p); i++ {
		if p[i] == '\\' {
			i++
			continue
		}
		if p[i] == '=' {
			if i+1 == len(p) {
				return p
			}
			return p[:i+1] + Hidden
		}
	}
	return p
}

// cutAtParams is a line that cannot be read as words, cut before the first
// flag whose value would be hidden, or before the first label, annotation
// or selector of a kubectl label or annotate that names a Secret.
func cutAtParams(line string) string {
	cut := -1
	for f := range paramFlags {
		if i := strings.Index(line, f); i >= 0 && (cut < 0 || i < cut) {
			cut = i
		}
	}
	for f := range secretFlags {
		if i := strings.Index(line, f); i >= 0 && (cut < 0 || i < cut) {
			cut = i
		}
	}
	if words := strings.Fields(line); namesSecretLabels(words) {
		at := 0
		for _, w := range words {
			at += strings.Index(line[at:], w)
			if strings.Contains(w, "=") || strings.HasPrefix(w, "--selector") || shortSelector(w) > 0 {
				if cut < 0 || at < cut {
					cut = at
				}
				break
			}
			at += len(w)
		}
	}
	if cut < 0 {
		return line
	}
	return strings.TrimRight(line[:cut], " ") + " " + Hidden
}

// shellQuote writes a word so that split reads it back: as it is when it
// holds nothing split acts on, else in single quotes, or double quotes
// when it holds a single quote.
func shellQuote(w string) string {
	safe := w != ""
	for i := 0; i < len(w) && safe; i++ {
		c := w[i]
		safe = c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_./:=@,+%*", c) >= 0
	}
	switch {
	case safe:
		return w
	case !strings.Contains(w, "'"):
		return "'" + w + "'"
	default:
		return `"` + strings.ReplaceAll(strings.ReplaceAll(w, `\`, `\\`), `"`, `\"`) + `"`
	}
}
