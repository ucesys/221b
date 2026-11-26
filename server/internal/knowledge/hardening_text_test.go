package knowledge

import (
	"strings"
	"testing"
	"time"
)

// within fails the test when f does not return within a few seconds.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s does not end", what)
	}
}

// knowledge-cut-19: text that is not UTF-8 (bytes that only continue a
// letter, with no space or full stop) is cut into chunks and sections all
// the same: the loops that cut on a letter's boundary never stop at 0.
func TestCuttingTextThatIsNotUTF8Ends(t *testing.T) {
	bad := strings.Repeat("\x80", 3*chunkSize)
	within(t, "cutting a paragraph of continuation bytes into chunks", func() {
		if got := chunks(bad); len(got) < 3 {
			t.Errorf("%d chunks", len(got))
		}
	})
	within(t, "cutting it into sections", func() {
		var out []section
		emitParts(nil, strings.Repeat("\x80", 3*sectionBytes), &out)
		if len(out) < 3 {
			t.Errorf("%d parts", len(out))
		}
	})
}
