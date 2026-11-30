package hidden

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"testing/iotest"
)

const planted = "planted-value-1"

// A value is never in what prints, marshals or logs it, whatever does.
func TestAValueIsNeverPrinted(t *testing.T) {
	type credential struct {
		User     string
		Password Bytes
		Set      Map
	}
	c := credential{User: "ops", Password: Bytes(planted), Set: Map{"token": Bytes(planted)}}
	var log bytes.Buffer
	for _, h := range []slog.Handler{slog.NewTextHandler(&log, nil), slog.NewJSONHandler(&log, nil)} {
		slog.New(h).Info("x", "value", c.Password, "values", c.Set, "all", c, "pointer", &c)
	}
	outs := []string{log.String()}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
		for _, v := range []any{c, &c, c.Password, &c.Password, c.Set, &c.Set, []Bytes{c.Password}, map[string]any{"a": c.Password}} {
			outs = append(outs, fmt.Sprintf(verb, v))
		}
	}
	for _, v := range []any{c, &c, c.Password, c.Set, map[string]Bytes{"a": c.Password}} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		outs = append(outs, string(b))
	}
	bad := []string{planted, fmt.Sprintf("%x", planted), fmt.Sprintf("%X", planted), strings.Trim(fmt.Sprint([]byte(planted)), "[]"), "cGxhbnRlZC12YWx1ZS0x"}
	for _, out := range outs {
		for _, b := range bad {
			if strings.Contains(out, b) {
				t.Fatalf("%q shows the value", out)
			}
		}
	}
}

// A value reads as encoding/json reads it, and what that would replace is
// refused.
func TestAValueReadsAsJSONSaysIt(t *testing.T) {
	for _, in := range []string{`""`, `"a"`, `"a\"b\\c\/d\b\f\n\r\t"`, `"Aé€"`, `"😀 é€😀"`, `"-----BEGIN KEY-----\nAAAA\n-----END KEY-----\n"`, `"\u0000"`} {
		var want string
		if err := json.Unmarshal([]byte(in), &want); err != nil {
			t.Fatal(err)
		}
		var got Bytes
		if err := json.Unmarshal([]byte(in), &got); err != nil || string([]byte(got)) != want {
			t.Errorf("%s: %q, want %q (%v)", in, []byte(got), want, err)
		}
		var m Map
		if err := json.Unmarshal([]byte(`{ "k" : `+in+` , "é" : "2" }`), &m); err != nil || string([]byte(m["k"])) != want || string([]byte(m["é"])) != "2" {
			t.Errorf("%s in a map: %q (%v)", in, []byte(m["k"]), err)
		}
	}
	for _, in := range []string{`"\ud83d"`, `"\ud83dx"`, `"\ude00\ud83d"`, "\"\xff\"", `1`, `true`, `null`, `["a"]`, `{}`} {
		var got Bytes
		if err := got.UnmarshalJSON([]byte(in)); !errors.Is(err, ErrInvalid) || got != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
	var m Map
	for _, in := range []string{`{"a":1}`, `{"a":{"b":"c"}}`, `["a"]`, `"a"`, `{"a":"1","a":"2"}`, `{"a":null}`} {
		if err := json.Unmarshal([]byte(in), &m); err == nil || len(m) != 0 {
			t.Errorf("%s: %v", in, err)
		}
	}
	for _, in := range []string{`{}`, ` { } `, `null`} {
		if err := json.Unmarshal([]byte(in), &m); err != nil || len(m) != 0 {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func FuzzAValueReadsAsJSONSaysIt(f *testing.F) {
	for _, s := range []string{"a", "\"\\\n", "é€😀", "\x00\x1f", "\xff"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		raw, err := json.Marshal(s)
		if err != nil {
			t.Skip()
		}
		var want string
		if err := json.Unmarshal(raw, &want); err != nil {
			t.Fatal(err)
		}
		var got Bytes
		if err := got.UnmarshalJSON(raw); err != nil || string([]byte(got)) != want {
			t.Fatalf("%q: %v", raw, err)
		}
		// Whatever it is given, it ends, and never reads past its end.
		_ = new(Bytes).UnmarshalJSON([]byte(s))
		_ = new(Map).UnmarshalJSON([]byte(s))
	})
}

// The buffers are cleared: the body once it is read or refused, a value
// that is replaced or cleared, and a buffer a body outgrew.
func TestTheBuffersAreCleared(t *testing.T) {
	zero := func(what string, b []byte) {
		t.Helper()
		if len(b) == 0 || !bytes.Equal(b, make([]byte, len(b))) {
			t.Errorf("%s is not cleared: %q", what, b)
		}
	}
	type in struct {
		User     string `json:"user"`
		Password Bytes  `json:"password"`
		Set      Map    `json:"set"`
	}
	for _, body := range []string{
		`{"user":"a","password":"` + planted + `","set":{"k":"` + planted + `"}}`,
		`{"user":"a","pasword":"` + planted + `"}`,
		`{"user":"a","password":"` + planted + `"`,
		`["` + planted + `"]`,
		`{"password":["` + planted + `"]}`,
		`null`,
	} {
		b := []byte(body)
		var v in
		err := Decode(b, &v, "user", "password", "set")
		zero(body, b)
		if err != nil && (err != ErrInvalid || strings.Contains(err.Error(), "planted")) {
			t.Errorf("%s: %v", body, err)
		}
		if ok := err == nil; ok != strings.Contains(body, `"set"`) {
			t.Errorf("%s: %v", body, err)
		}
		if err == nil {
			p, k := v.Password, v.Set["k"]
			if string([]byte(p)) != planted || string([]byte(k)) != planted {
				t.Fatalf("read %q %q", []byte(p), []byte(k))
			}
			v.Password.Clear()
			v.Set.Clear()
			zero("a value", p)
			zero("a map's value", k)
			if v.Password != nil || len(v.Set) != 0 {
				t.Error("a cleared value is still there")
			}
		}
	}
	first := Bytes(planted)
	kept := first
	if err := first.UnmarshalJSON([]byte(`"other"`)); err != nil {
		t.Fatal(err)
	}
	zero("a value given twice", kept)

	// A reader that keeps what it was given shows the outgrown buffers.
	body := strings.Repeat(planted, 1000)
	k := &keeper{r: strings.NewReader(body)}
	got, err := Read(k, -1, 1<<20)
	if err != nil || string(got) != body || len(k.seen) < 2 {
		t.Fatalf("read %d bytes into %d buffers: %v", len(got), len(k.seen), err)
	}
	zero("the first buffer", k.seen[0])
}

type keeper struct {
	r    io.Reader
	seen [][]byte
}

func (k *keeper) Read(p []byte) (int, error) {
	n, err := k.r.Read(p)
	if len(k.seen) == 0 || &k.seen[len(k.seen)-1][0] != &p[0] {
		k.seen = append(k.seen, p[:n:n])
	}
	return n, err
}

func TestAValueInBase64(t *testing.T) {
	for in, want := range map[string]string{"cGxhbnRlZC12YWx1ZS0x": planted, " cGxhbnRlZC12\nYWx1ZS0x \n": planted, "": "", "AAEC/w==": "\x00\x01\x02\xff"} {
		b := Bytes(in)
		was := b
		if err := b.Base64(); err != nil || string([]byte(b)) != want {
			t.Errorf("%q: %q %v", in, []byte(b), err)
		}
		if bytes.ContainsFunc(was, func(r rune) bool { return r != 0 }) {
			t.Errorf("%q is not cleared", in)
		}
	}
	b := Bytes(planted)
	if err := b.Base64(); err != ErrInvalid || b != nil {
		t.Errorf("not base64: %v", err)
	}
}

func TestReadIsBounded(t *testing.T) {
	for _, size := range []int64{-1, 0, 10} {
		if b, err := Read(strings.NewReader("0123456789"), size, 10); err != nil || string(b) != "0123456789" {
			t.Errorf("size %d: %q %v", size, b, err)
		}
		if _, err := Read(strings.NewReader("0123456789a"), size, 10); !errors.Is(err, ErrTooLarge) {
			t.Errorf("size %d, too long: %v", size, err)
		}
	}
	if _, err := Read(strings.NewReader(""), 11, 10); !errors.Is(err, ErrTooLarge) {
		t.Errorf("said to be too long: %v", err)
	}
	if b, err := Read(iotest.OneByteReader(strings.NewReader(planted)), -1, 100); err != nil || string(b) != planted {
		t.Errorf("a byte at a time: %q %v", b, err)
	}
	if _, err := Read(io.MultiReader(strings.NewReader(planted), iotest.ErrReader(errors.New(planted))), -1, 100); err != ErrInvalid {
		t.Errorf("a failed read: %v", err)
	}
}
