package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/toolbox"
)

// castFake is a transcript's file on a volume that fails: full after room
// bytes (none when negative), stalled until block is closed, or failing
// to close.
type castFake struct {
	mu       sync.Mutex
	data     []byte
	room     int
	block    chan struct{}
	closeErr error
	closed   bool
}

func (f *castFake) Write(p []byte) (int, error) {
	f.mu.Lock()
	block := f.block
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.room >= 0 && len(p) > f.room {
		n := f.room
		f.data, f.room = append(f.data, p[:n]...), 0
		return n, &os.PathError{Op: "write", Path: "/var/lib/221b/transcripts/c1/x.cast", Err: syscall.ENOSPC}
	}
	if f.room >= 0 {
		f.room -= len(p)
	}
	f.data = append(f.data, p...)
	return len(p), nil
}

func (f *castFake) Truncate(size int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data = f.data[:min(int64(len(f.data)), size)]
	return nil
}

func (f *castFake) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return f.closeErr
}

func (f *castFake) set(fn func(f *castFake)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *castFake) text() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.data)
}

// onVolume has transcripts made on f.
func onVolume(m *Manager, f *castFake) {
	m.rec.create = func(_ string, _ *Session, start time.Time, r recording) (*transcript, error) {
		return startTranscript(f, 0, start, r), nil
	}
}

// shortWaits makes a volume's times short.
func shortWaits(m *Manager) {
	m.rec.openWithin, m.rec.stallAfter, m.rec.closeWithin = 100*time.Millisecond, 100*time.Millisecond, 100*time.Millisecond
}

func recordedSetup(t *testing.T) (*Manager, *clock, *auditBuf, *bytes.Buffer) {
	t.Helper()
	m, _, c, buf := setup(t)
	m.opts.Config.Transcripts, m.opts.Config.TranscriptDir = toolbox.TranscriptsPVC, t.TempDir()
	logs := &bytes.Buffer{}
	var mu sync.Mutex
	m.opts.Logger = slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logs.Write(p)
	}), nil))
	return m, c, buf, logs
}

type writerFunc func(p []byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

func openShell(t *testing.T, m *Manager) Session {
	t.Helper()
	s, err := m.Start(Cluster{ID: "c1"}, Request{Tool: toolbox.ToolShell, Namespace: "web", Pod: "api-1"}, alice(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	return waitState(t, m, s.ID, StateLive)
}

func waitUnrecorded(t *testing.T, m *Manager, id string) Session {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s, _ := m.Get(id); !s.Unrecorded.IsZero() {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the session is not marked unrecorded")
	return Session{}
}

// written waits until the session's transcript has written all it was
// given. Output is given to it before a viewer sees it (termWriter).
func written(t *testing.T, m *Manager, id string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		m.mu.Lock()
		cast := m.all[id].cast
		m.mu.Unlock()
		cast.mu.Lock()
		idle := len(cast.pending) == 0 && cast.writing.IsZero()
		cast.mu.Unlock()
		if idle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the transcript is still writing")
		}
	}
}

// works says the session's terminal takes keys and shows output.
func works(t *testing.T, m *Manager, id, words string) {
	t.Helper()
	v, _, err := m.Attach(id, alice(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Detach(id, v)
	done := make(chan error, 1)
	go func() { done <- m.Input(id, v, []byte(words)) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("typing: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("typing waits for the volume")
	}
	read(t, v, words)
}

// unrecordedEverywhere says the terminal, the lists, the record kept and
// the audit log all say the session is unrecorded, with why; and that
// none of them has the volume's paths or its error, which the log has.
func unrecordedEverywhere(t *testing.T, m *Manager, buf *auditBuf, id, why string, recorded bool) {
	t.Helper()
	s, _ := m.Get(id)
	if s.Unrecorded.IsZero() || s.UnrecordedWhy != why || s.Recorded != recorded || s.Incomplete() != recorded {
		t.Fatalf("the session: since %v, %q, recorded %v", s.Unrecorded, s.UnrecordedWhy, s.Recorded)
	}
	if list := m.List("c1", alice()); len(list) == 0 || list[0].Unrecorded.IsZero() || list[0].UnrecordedWhy != why {
		t.Errorf("the sessions list: %+v", list)
	}
	out := string(m.Output(id))
	if !strings.Contains(out, "[221B] This session is") || !strings.Contains(out, why) {
		t.Errorf("the terminal: %q", out)
	}
	if _, err := m.End(id, alice(), ""); err != nil && !errors.Is(err, ErrEnded) {
		t.Fatal(err)
	}
	var rec *Record
	for deadline := time.Now().Add(5 * time.Second); rec == nil && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		for _, r := range m.History("c1", alice()) {
			if r.ID == id {
				rec = &r
			}
		}
	}
	if rec == nil || !rec.Unrecorded.Equal(s.Unrecorded) || rec.UnrecordedWhy != why || rec.Recorded != recorded {
		t.Fatalf("its record: %+v", rec)
	}
	if m.Incomplete("c1", id) != recorded || m.Incomplete("c2", id) {
		t.Errorf("incomplete: %v", m.Incomplete("c1", id))
	}
	log := buf.text()
	transcript := "transcript=none"
	if recorded {
		transcript = "transcript=incomplete"
	}
	if n := strings.Count(log, `"`+ActionUnrecorded+`"`); n != 1 || !strings.Contains(log, transcript) || !strings.Contains(log, "unrecorded_since="+s.Unrecorded.UTC().Format(time.RFC3339)) || !strings.Contains(log, why) {
		t.Errorf("the audit log (%d): %s", n, log)
	}
	b, _ := json.Marshal(rec)
	for where, text := range map[string]string{"the audit log": log, "the record": string(b), "the terminal": out, "its notes": strings.Join(s.Notes, " ") + s.EndNote} {
		for _, secret := range []string{m.opts.Config.TranscriptDir, "/var/lib", ".cast", "no space", "not a directory", "stalled", "volume"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s says %q: %s", where, secret, text)
			}
		}
	}
}

// owner-29: a terminal whose transcript cannot be started opens, marked
// unrecorded everywhere, not Recorded.
func TestATerminalOpensWhenItsTranscriptCannotBeStarted(t *testing.T) {
	m, _, buf, logs := recordedSetup(t)
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m.opts.Config.TranscriptDir = notDir
	s := openShell(t, m)
	works(t, m, s.ID, "ls\n")
	unrecordedEverywhere(t, m, buf, s.ID, WhyNotStarted, false)
	if !strings.Contains(logs.String(), notDir) {
		t.Errorf("the server's log has no cause: %s", logs)
	}
	if s, _ := m.Get(s.ID); s.EndedBy != EndOwner {
		t.Errorf("it ended by %s", s.EndedBy)
	}
}

// owner-29: a volume that does not answer when the transcript is opened
// holds the terminal back no longer than openWithin.
func TestATerminalOpensWhenTheVolumeStalls(t *testing.T) {
	m, _, buf, _ := recordedSetup(t)
	shortWaits(m)
	answer := make(chan struct{})
	late := make(chan *castFake, 1)
	m.rec.create = func(_ string, _ *Session, start time.Time, r recording) (*transcript, error) {
		<-answer
		f := &castFake{room: -1}
		late <- f
		return startTranscript(f, 0, start, r), nil
	}
	s := openShell(t, m)
	works(t, m, s.ID, "ls\n")
	unrecordedEverywhere(t, m, buf, s.ID, WhyNotStarted, false)
	// The volume answers after all: what it opened is closed, not used.
	close(answer)
	f := <-late
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		closed, n := f.closed, len(f.data)
		f.mu.Unlock()
		if closed && n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("closed %v, %d bytes", closed, n)
		}
	}
}

// owner-29: a terminal whose transcript can no longer be written goes on,
// marked since when; what was recorded before is kept, in whole lines,
// and nothing is written after the gap, though the volume has room again.
func TestATerminalGoesOnWhenItsTranscriptCannotBeWritten(t *testing.T) {
	m, c, buf, logs := recordedSetup(t)
	f := &castFake{room: -1}
	onVolume(m, f)
	s := openShell(t, m)
	works(t, m, s.ID, "before\n")
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(f.text(), "before"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nothing was recorded")
		}
	}
	// The echo of "before" is still to be written when the line typed is
	// there: the volume fills only once it is, or it fails at its time.
	written(t, m, s.ID)
	if got, _ := m.Get(s.ID); !got.Recorded || !got.Unrecorded.IsZero() {
		t.Fatalf("recorded %v, unrecorded since %v", got.Recorded, got.Unrecorded)
	}
	c.add(time.Minute)
	failedAt := c.now()
	f.set(func(f *castFake) { f.room = 10 })
	v, _, err := m.Attach(s.ID, alice(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Input(s.ID, v, []byte("during\n")); err != nil {
		t.Fatal(err)
	}
	read(t, v, "This session is no longer recorded. "+WhyNotWritten)
	m.Detach(s.ID, v)
	if got := waitUnrecorded(t, m, s.ID); got.State != StateLive || !got.Unrecorded.Equal(failedAt) {
		t.Fatalf("%s, since %v, want %v", got.State, got.Unrecorded, failedAt)
	}
	f.set(func(f *castFake) { f.room = -1 })
	c.add(time.Minute)
	works(t, m, s.ID, "after\n")
	unrecordedEverywhere(t, m, buf, s.ID, WhyNotWritten, true)
	kept := f.text()
	if !strings.Contains(kept, "before") || strings.Contains(kept, "after") {
		t.Errorf("kept: %q", kept)
	}
	for _, line := range strings.Split(strings.TrimSuffix(kept, "\n"), "\n") {
		if !json.Valid([]byte(line)) {
			t.Errorf("a line cut short is kept: %q", line)
		}
	}
	if !strings.Contains(logs.String(), "no space left on device") {
		t.Errorf("the server's log has no cause: %s", logs)
	}
}

// noticeFirst notes, as the server logs that a session is not recorded,
// whether the session's terminal has the notice by then.
type noticeFirst struct {
	slog.Handler
	m    *Manager
	mu   sync.Mutex
	seen []bool
}

func (h *noticeFirst) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "a session is not recorded" {
		id := ""
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "session" {
				id = a.Value.String()
			}
			return true
		})
		has := strings.Contains(string(h.m.Output(id)), "[221B] This session is")
		h.mu.Lock()
		h.seen = append(h.seen, has)
		h.mu.Unlock()
	}
	return h.Handler.Handle(ctx, r)
}

func (h *noticeFirst) WithAttrs(as []slog.Attr) slog.Handler {
	return &noticeFirst{Handler: h.Handler.WithAttrs(as), m: h.m}
}

func (h *noticeFirst) WithGroup(name string) slog.Handler {
	return &noticeFirst{Handler: h.Handler.WithGroup(name), m: h.m}
}

// owner-29: a session is marked unrecorded and its terminal says so in one
// step. What reads the session in between, as the replay of a browser that
// attaches then, finds both, never the mark without the words; the log,
// written after, finds the notice there.
func TestTheTerminalSaysItIsUnrecordedAsItIsMarked(t *testing.T) {
	for name, fail := range map[string]func(t *testing.T, m *Manager){
		"not started": func(t *testing.T, m *Manager) {
			notDir := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(notDir, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			m.opts.Config.TranscriptDir = notDir
		},
		"not written": func(t *testing.T, m *Manager) { onVolume(m, &castFake{room: 0}) },
	} {
		t.Run(name, func(t *testing.T) {
			m, _, _, _ := recordedSetup(t)
			h := &noticeFirst{Handler: m.opts.Logger.Handler(), m: m}
			m.opts.Logger = slog.New(h)
			fail(t, m)
			s := openShell(t, m)
			works(t, m, s.ID, "ls\n")
			waitUnrecorded(t, m, s.ID)
			var seen []bool
			for deadline := time.Now().Add(5 * time.Second); len(seen) == 0 && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				h.mu.Lock()
				seen = append([]bool(nil), h.seen...)
				h.mu.Unlock()
			}
			if len(seen) != 1 || !seen[0] {
				t.Errorf("when the log said it, the terminal had the notice: %v", seen)
			}
		})
	}
}

// owner-29: a volume that stalls in the middle holds back neither the
// keys nor the output, and the session's end does not wait for it.
func TestATerminalGoesOnWhenTheVolumeStallsLater(t *testing.T) {
	m, _, buf, _ := recordedSetup(t)
	shortWaits(m)
	block := make(chan struct{})
	f := &castFake{room: -1, block: block}
	onVolume(m, f)
	s := openShell(t, m)
	works(t, m, s.ID, "one\n")
	waitUnrecorded(t, m, s.ID)
	works(t, m, s.ID, "two\n")
	was := time.Now()
	unrecordedEverywhere(t, m, buf, s.ID, WhyNotWritten, true)
	if took := time.Since(was); took > 3*time.Second {
		t.Errorf("the end took %s", took)
	}
	close(block)
}

// owner-29: what fails as the session ends is in its record too: the
// last of the transcript, and the file's close, as a volume over the
// network reports a write it lost.
func TestARecordingThatFailsAtTheEndIsMarked(t *testing.T) {
	for name, breaks := range map[string]func(f *castFake){
		"the close":            func(f *castFake) { f.closeErr = syscall.EIO },
		"the last of it, held": func(f *castFake) { f.block = make(chan struct{}) },
	} {
		t.Run(name, func(t *testing.T) {
			m, _, buf, _ := recordedSetup(t)
			shortWaits(m)
			m.rec.stallAfter = time.Hour // only the end notices
			f := &castFake{room: -1}
			breaks(f)
			onVolume(m, f)
			s := openShell(t, m)
			works(t, m, s.ID, "ls\n")
			if _, err := m.End(s.ID, alice(), ""); err != nil {
				t.Fatal(err)
			}
			waitState(t, m, s.ID, StateEnded)
			unrecordedEverywhere(t, m, buf, s.ID, WhyNotWritten, true)
			f.set(func(f *castFake) {
				if f.block != nil {
					close(f.block)
				}
			})
		})
	}
}

// owner-29: a recorded session that goes well is not marked, its file
// holds everything, and a terminal slower than nothing still ends whole.
func TestARecordedSessionIsWhole(t *testing.T) {
	m, _, buf, _ := recordedSetup(t)
	s := openShell(t, m)
	for range 50 {
		works(t, m, s.ID, "line\n")
	}
	if _, err := m.End(s.ID, alice(), ""); err != nil {
		t.Fatal(err)
	}
	got := waitState(t, m, s.ID, StateEnded)
	if !got.Recorded || !got.Unrecorded.IsZero() || got.Incomplete() || m.Incomplete("c1", s.ID) || strings.Contains(buf.text(), ActionUnrecorded) {
		t.Fatalf("recorded %v, unrecorded since %v", got.Recorded, got.Unrecorded)
	}
	b, err := os.ReadFile(TranscriptPath(m.opts.Config.TranscriptDir, "c1", s.ID))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Fatalf("not a line of asciicast: %q", line)
		}
	}
	if n := strings.Count(string(b), `"i","line\n"`); !strings.Contains(lines[0], `"version":2`) || n != 50 {
		t.Errorf("%d of 50 inputs recorded, the header %q", n, lines[0])
	}
}

// owner-29: more output than the volume can take counts as a failure,
// not as memory without end.
func TestATranscriptSlowerThanItsTerminalFails(t *testing.T) {
	block := make(chan struct{})
	tr := startTranscript(&castFake{room: -1, block: block}, 0, time.Now(), newRecording(time.Now))
	failed := make(chan error, 1)
	tr.onFailure(func(err error, _ time.Time) { failed <- err })
	chunk := bytes.Repeat([]byte("x"), 1<<20)
	for range 12 {
		tr.event("o", chunk)
	}
	select {
	case err := <-failed:
		if !errors.Is(err, errSlow) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it holds everything")
	}
	tr.mu.Lock()
	n := len(tr.pending)
	tr.mu.Unlock()
	if n != 0 {
		t.Errorf("%d bytes still wait", n)
	}
	close(block)
	<-tr.done
}

// owner-29: the mark is kept in the database, and a record without one
// has none.
func TestTheRecordingsMarkIsKept(t *testing.T) {
	d := dbtest.Open(t)
	h := &PGHistory{DB: d, Keep: 5}
	marked, whole := recordAt("00000000000000aa", 2), recordAt("00000000000000bb", 1)
	marked.Unrecorded, marked.UnrecordedWhy = time.Date(2026, 11, 18, 10, 2, 30, 0, time.UTC), WhyNotWritten
	h.Add(marked)
	h.Add(whole)
	other := &PGHistory{DB: d, Keep: 5}
	got := other.List()
	if len(got) != 2 || !got[0].Unrecorded.Equal(marked.Unrecorded) || got[0].UnrecordedWhy != WhyNotWritten || !got[1].Unrecorded.IsZero() || got[1].UnrecordedWhy != "" {
		t.Fatalf("kept: %+v", got)
	}
}
