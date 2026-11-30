// Package hidden holds values that must never be shown: a Secret's new
// values and a host's credential, from the request that brings them to the
// write or the sign-in that uses them (owner-45).
//
// A value is a byte buffer, never a string, so it can be cleared, and it
// prints, marshals and logs as "(hidden)" whatever prints it. A request is
// read into one buffer and each value is copied out of it once; nothing
// here answers, wraps or logs what it read. What Go's own libraries copy
// (TLS, the JSON and SSH clients) is beyond its reach.
package hidden

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"unicode/utf16"
	"unicode/utf8"
)

// text is what stands for a value wherever it is printed.
const text = "(hidden)"

// ErrInvalid is a body that is not what was asked for. It never says what
// the body holds, or where it went wrong.
var ErrInvalid = errors.New("the request is not valid")

// ErrTooLarge is a body over its limit.
var ErrTooLarge = errors.New("the request is too large")

// Bytes is one value.
type Bytes []byte

// Format prints a value as "(hidden)" under every verb, %x and %d too.
func (Bytes) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, text) }

func (Bytes) String() string               { return text }
func (Bytes) GoString() string             { return text }
func (Bytes) LogValue() slog.Value         { return slog.StringValue(text) }
func (Bytes) MarshalJSON() ([]byte, error) { return []byte(`"` + text + `"`), nil }
func (Bytes) MarshalText() ([]byte, error) { return []byte(text), nil }

// Clear overwrites the value and forgets it.
func (b *Bytes) Clear() {
	clear(*b)
	*b = nil
}

// Base64 turns the value, read as base64, into what it stands for.
func (b *Bytes) Base64() error {
	src := bytes.TrimSpace(*b)
	out := make([]byte, base64.StdEncoding.DecodedLen(len(src)))
	n, err := base64.StdEncoding.Decode(out, src)
	b.Clear()
	if err != nil {
		// Not the decoder's words: it says where, in the value.
		clear(out)
		return ErrInvalid
	}
	*b = out[:n]
	return nil
}

// UnmarshalJSON copies a JSON string's value into a buffer of its own. A
// name given twice keeps the last one, and the first is cleared.
func (b *Bytes) UnmarshalJSON(raw []byte) error {
	b.Clear()
	if len(raw) < 2 || raw[0] != '"' {
		return ErrInvalid
	}
	v, n, err := unquote(raw)
	if err != nil || n != len(raw) {
		clear(v)
		return ErrInvalid
	}
	*b = v
	return nil
}

// Map is values by name.
type Map map[string]Bytes

// Format prints how many values there are, and nothing of them.
func (m Map) Format(f fmt.State, _ rune)   { fmt.Fprintf(f, "%d values %s", len(m), text) }
func (m Map) String() string               { return fmt.Sprint(m) }
func (m Map) GoString() string             { return fmt.Sprint(m) }
func (m Map) LogValue() slog.Value         { return slog.StringValue(fmt.Sprint(m)) }
func (m Map) MarshalJSON() ([]byte, error) { return []byte(`"` + text + `"`), nil }

// Clear overwrites every value and forgets them.
func (m Map) Clear() {
	for k, v := range m {
		clear(v)
		delete(m, k)
	}
}

// Size is how many bytes the values hold.
func (m Map) Size() int {
	n := 0
	for k, v := range m {
		n += len(k) + len(v)
	}
	return n
}

// Names are the values' names, sorted.
func (m Map) Names() []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// UnmarshalJSON reads an object of strings. Anything else, or a name given
// twice, is refused, and what was read of it is cleared.
func (m *Map) UnmarshalJSON(raw []byte) (err error) {
	m.Clear()
	out := Map{}
	defer func() {
		if err != nil {
			out.Clear()
		}
	}()
	i := skip(raw, 0)
	if i < len(raw) && bytes.Equal(raw[i:], []byte("null")) {
		*m = nil
		return nil
	}
	if i >= len(raw) || raw[i] != '{' {
		return ErrInvalid
	}
	for i = skip(raw, i+1); ; {
		if i < len(raw) && raw[i] == '}' && len(out) == 0 {
			break
		}
		name, n, err := unquote(raw[i:])
		if err != nil {
			return ErrInvalid
		}
		i = skip(raw, i+n)
		if i >= len(raw) || raw[i] != ':' {
			return ErrInvalid
		}
		i = skip(raw, i+1)
		v, n, err := unquote(raw[i:])
		if err != nil {
			return ErrInvalid
		}
		key := string(name)
		if _, twice := out[key]; twice {
			clear(v)
			return ErrInvalid
		}
		out[key] = v
		i = skip(raw, i+n)
		if i < len(raw) && raw[i] == ',' {
			i = skip(raw, i+1)
			continue
		}
		break
	}
	if i >= len(raw) || raw[i] != '}' || skip(raw, i+1) != len(raw) {
		return ErrInvalid
	}
	*m = out
	return nil
}

// skip is where the next byte that is not JSON's white space is.
func skip(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

// unquote copies the JSON string b starts with, and says how long it is
// there, quotes included. The copy never grows, so nothing of it is left
// behind: a JSON string is never shorter than what it stands for. Text
// that is not Unicode (a byte that is no UTF-8, half a surrogate pair) is
// refused rather than replaced: the value would be another one.
func unquote(b []byte) (out []byte, n int, err error) {
	if len(b) == 0 || b[0] != '"' {
		return nil, 0, ErrInvalid
	}
	end := 1
	for ; end < len(b) && b[end] != '"'; end++ {
		if b[end] == '\\' {
			end++
		}
	}
	if end >= len(b) {
		return nil, 0, ErrInvalid
	}
	out = make([]byte, 0, end)
	fail := func() ([]byte, int, error) {
		clear(out)
		return nil, 0, ErrInvalid
	}
	for i := 1; i < end; {
		switch c := b[i]; {
		case c < 0x20:
			return fail()
		case c == '\\':
			r, w := escape(b[i:end])
			if w == 0 {
				return fail()
			}
			out = utf8.AppendRune(out, r)
			i += w
		case c < utf8.RuneSelf:
			out = append(out, c)
			i++
		default:
			r, w := utf8.DecodeRune(b[i:end])
			if r == utf8.RuneError && w == 1 {
				return fail()
			}
			out = append(out, b[i:i+w]...)
			i += w
		}
	}
	return out, end + 1, nil
}

// escape is the rune of the escape b starts with and how long it is, 0
// for one that is not valid.
func escape(b []byte) (rune, int) {
	if len(b) < 2 {
		return 0, 0
	}
	switch b[1] {
	case '"', '\\', '/':
		return rune(b[1]), 2
	case 'b':
		return '\b', 2
	case 'f':
		return '\f', 2
	case 'n':
		return '\n', 2
	case 'r':
		return '\r', 2
	case 't':
		return '\t', 2
	case 'u':
		r, ok := hex4(b)
		if !ok {
			return 0, 0
		}
		if !utf16.IsSurrogate(r) {
			return r, 6
		}
		low, ok := hex4(b[6:])
		if !ok {
			return 0, 0
		}
		if r = utf16.DecodeRune(r, low); r == utf8.RuneError {
			return 0, 0
		}
		return r, 12
	}
	return 0, 0
}

func hex4(b []byte) (rune, bool) {
	if len(b) < 6 || b[0] != '\\' || b[1] != 'u' {
		return 0, false
	}
	var r rune
	for _, c := range b[2:6] {
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return r, true
}

// Read reads a body of at most max bytes into one buffer, for the caller
// to clear. size is its length when it is known, else -1. A buffer it
// outgrows is cleared, and so is what was read of a body that failed.
func Read(r io.Reader, size, max int64) ([]byte, error) {
	if size > max {
		return nil, ErrTooLarge
	}
	// One more than it may hold, so one too long shows.
	buf := make([]byte, 0, min(max, max64(size, 4<<10))+1)
	for {
		if len(buf) == cap(buf) {
			next := make([]byte, len(buf), min(int64(2*cap(buf)), max+1))
			copy(next, buf)
			clear(buf)
			buf = next
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		switch {
		case int64(len(buf)) > max:
			clear(buf)
			return nil, ErrTooLarge
		case err == io.EOF:
			return buf, nil
		case err != nil:
			// Not the reader's words.
			clear(buf)
			return nil, ErrInvalid
		}
	}
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// name takes any JSON value and keeps nothing of it.
type name struct{}

func (*name) UnmarshalJSON([]byte) error { return nil }

// Decode reads body, a JSON object, into v, whose values are Bytes and
// Maps, then clears body. An object with a name that is not in names is
// refused, as is anything else that does not fit. It works on body
// itself: a json.Decoder would keep a copy of its own.
func Decode(body []byte, v any, names ...string) error {
	defer clear(body)
	var top map[string]name
	if json.Unmarshal(body, &top) != nil || top == nil {
		return ErrInvalid
	}
	for k := range top {
		if !slices.Contains(names, k) {
			return ErrInvalid
		}
	}
	if json.Unmarshal(body, v) != nil {
		return ErrInvalid
	}
	return nil
}
