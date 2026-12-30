package prompttest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

// Case holds a test case that ships (server/internal/ai/tests/base.json) to
// what its job asks: question is the job's own task over the case's sample.
// A form or a task that changes would otherwise leave a case that asks what
// nobody asks any more. With -update the case's question is written anew.
func Case(t testing.TB, id, question string) {
	t.Helper()
	path := filepath.Join(Dir(), "..", "..", "tests", "base.json")
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if os.IsPermission(err) && !*update {
		f, err = os.Open(path)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Packages are tested side by side, and each may write its own cases.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	at := caseAt(b, id)
	if at == nil {
		t.Fatalf("no test case %s ships: add it to %s with an empty question, and run go test with -update", id, path)
	}
	var was string
	if err := json.Unmarshal(b[at[0]:at[1]], &was); err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	if was == question {
		return
	}
	if !*update {
		t.Errorf("%s does not ask as its job does: run go test with -update and read the diff\n%s", id, firstDiff(was, question))
		return
	}
	var text bytes.Buffer
	enc := json.NewEncoder(&text)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(question); err != nil {
		t.Fatal(err)
	}
	out := string(b[:at[0]]) + strings.TrimSpace(text.String()) + string(b[at[1]:])
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
}

// caseAt is where the question of the case id is in the file, as a JSON
// string; nil when there is no such case.
func caseAt(b []byte, id string) []int {
	m := regexp.MustCompile(`(?s)"id": "` + regexp.QuoteMeta(id) + `",.*?"question": ("(?:[^"\\]|\\.)*")`).FindSubmatchIndex(b)
	if m == nil {
		return nil
	}
	return m[2:4]
}
