package sessions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
)

// A transcript that cannot be kept never stops a terminal (owner-29),
// unless RefuseOption is on (check-26): the session opens, or goes on, unrecorded, and says so at once in the
// terminal, on its pane and in the lists, and in the audit log with when
// and why. What was recorded before is kept, marked incomplete. A volume
// that does not answer counts as one that fails: a transcript is opened
// within openWithin and written apart from the terminal, each write
// within stallAfter.

// Why a session is not recorded, as everyone who may see it reads it: the
// error itself, which names the volume's paths, is in the server's log.
const (
	WhyNotStarted = "Its transcript could not be started."
	WhyNotWritten = "Its transcript could not be written."
)

// What a refused terminal says, as its end (check-26).
const (
	RefusedStart = "Not opened: its transcript could not be started, and 221B is set to refuse a terminal that is not recorded."
	RefusedGoOn  = "Ended: its transcript could no longer be written, and 221B is set to refuse a terminal that is not recorded."
)

// recording is how a manager keeps its transcripts: how one is made, and
// how long a volume has to open it, to take a write of it, and to take
// the last of it as its session ends. Tests make volumes that fail.
type recording struct {
	create                              func(dir string, s *Session, start time.Time, r recording) (*transcript, error)
	now                                 func() time.Time
	openWithin, stallAfter, closeWithin time.Duration
}

func newRecording(now func() time.Time) recording {
	return recording{create: newTranscript, now: now, openWithin: 5 * time.Second, stallAfter: 10 * time.Second, closeWithin: 3 * time.Second}
}

// maxPending bounds what waits to be written, in bytes: a volume slower
// than the terminal.
const maxPending = 8 << 20

var (
	errStalled = errors.New("the volume did not answer in time")
	errSlow    = errors.New("the volume is slower than the terminal")
)

// castFile is what a transcript is written to: an *os.File.
type castFile interface {
	io.WriteCloser
	Truncate(size int64) error
}

// transcript writes a terminal session as asciicast v2 (TB-54): a header,
// then one line per output, input or resize, with the seconds since the
// start. The lines are written by a goroutine of its own, so that a
// volume that stalls holds back neither the output nor the keys. It stops
// at the first failure, whole lines only, so nothing follows a gap.
type transcript struct {
	f     castFile
	start time.Time
	r     recording
	// onFail is told once of the first failure.
	onFail func(error, time.Time)

	mu      sync.Mutex
	pending []byte
	// since is when the first line of pending happened, writing that of
	// the lines being written; zero for none.
	since, writing time.Time
	// size is what the file holds: whole lines.
	size int64
	// err is the first failure, at what it lost first.
	err     error
	at      time.Time
	closing bool
	wake    chan struct{}
	done    chan struct{}
}

// TranscriptPath is where a session's transcript is kept.
func TranscriptPath(dir, cluster, id string) string {
	return filepath.Join(dir, filepath.Base(cluster), filepath.Base(id)+".cast")
}

// open makes a session's transcript within openWithin: one made later is
// closed and removed.
func (r recording) open(dir string, s *Session, start time.Time) (*transcript, error) {
	type opened struct {
		t   *transcript
		err error
	}
	got := make(chan opened, 1)
	go func() {
		t, err := r.create(dir, s, start, r)
		got <- opened{t, err}
	}()
	late := time.NewTimer(r.openWithin)
	defer late.Stop()
	select {
	case o := <-got:
		return o.t, o.err
	case <-late.C:
		go func() {
			if o := <-got; o.t != nil {
				_, _ = o.t.close()
				_ = os.Remove(TranscriptPath(dir, s.Cluster, s.ID))
			}
		}()
		return nil, errStalled
	}
}

func newTranscript(dir string, s *Session, start time.Time, r recording) (*transcript, error) {
	p := TranscriptPath(dir, s.Cluster, s.ID)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	header, err := json.Marshal(map[string]any{"version": 2, "width": 120, "height": 30, "timestamp": start.Unix(), "title": s.Req.Summary(),
		"env": map[string]string{"SESSION": s.ID, "USER": s.Owner.Name, "APPROVER": s.Approver}})
	if err == nil {
		_, err = f.Write(append(header, '\n'))
	}
	if err != nil {
		// Nothing was recorded: no transcript is kept.
		f.Close()
		_ = os.Remove(p)
		return nil, err
	}
	return startTranscript(f, int64(len(header)+1), start, r), nil
}

// startTranscript writes to f, which holds size bytes.
func startTranscript(f castFile, size int64, start time.Time, r recording) *transcript {
	t := &transcript{f: f, size: size, start: start, r: r, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go t.run()
	return t
}

// onFailure sets who is told of the first failure, at once when it has
// failed already.
func (t *transcript) onFailure(f func(error, time.Time)) {
	t.mu.Lock()
	t.onFail = f
	err, at := t.err, t.at
	t.mu.Unlock()
	if err != nil {
		go f(err, at)
	}
}

// fail keeps the first failure and tells onFail, outside the lock.
func (t *transcript) fail(err error, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.failLocked(err, at)
}

func (t *transcript) failLocked(err error, at time.Time) {
	if t.err != nil {
		return
	}
	t.err, t.at, t.pending = err, at, nil
	t.poke()
	if t.onFail != nil {
		go t.onFail(err, at)
	}
}

// run writes what is pending until the transcript closes or fails.
func (t *transcript) run() {
	defer close(t.done)
	for {
		t.mu.Lock()
		b, since, size, failed, closing := t.pending, t.since, t.size, t.err != nil, t.closing
		t.pending, t.writing = nil, time.Time{}
		if len(b) > 0 {
			t.writing = since
		}
		t.mu.Unlock()
		switch {
		case failed:
			t.f.Close()
			return
		case len(b) > 0:
			stalled := time.AfterFunc(t.r.stallAfter, func() { t.fail(errStalled, since) })
			n, err := t.f.Write(b)
			stalled.Stop()
			if err == nil && n < len(b) {
				err = io.ErrShortWrite
			}
			if err != nil {
				// The lines written whole are kept, not a part of one.
				whole := int64(bytes.LastIndexByte(b[:max(0, min(n, len(b)))], '\n') + 1)
				_ = t.f.Truncate(size + whole)
				t.fail(err, since)
				continue
			}
			t.mu.Lock()
			t.size = size + int64(n)
			t.mu.Unlock()
		case closing:
			if err := t.f.Close(); err != nil {
				t.fail(err, t.r.now())
			}
			return
		default:
			<-t.wake
		}
	}
}

func (t *transcript) poke() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// oldestLocked is when the first line that may not be in the file
// happened; now for none.
func (t *transcript) oldestLocked() time.Time {
	switch {
	case !t.writing.IsZero():
		return t.writing
	case len(t.pending) > 0:
		return t.since
	}
	return t.r.now()
}

func (t *transcript) event(kind string, b []byte) { t.line(kind, string(b)) }

func (t *transcript) resize(sz Size) { t.line("r", jsonSize(sz)) }

func (t *transcript) line(kind, data string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil || t.closing {
		return
	}
	line, err := json.Marshal([]any{time.Since(t.start).Seconds(), kind, data})
	if err != nil {
		return
	}
	if len(t.pending) == 0 {
		t.since = t.r.now()
	}
	if len(t.pending)+len(line) > maxPending {
		t.failLocked(errSlow, t.oldestLocked())
	} else {
		t.pending = append(append(t.pending, line...), '\n')
	}
	t.poke()
}

// jsonSize is asciicast's resize data: COLSxROWS.
func jsonSize(sz Size) string { return fmt.Sprintf("%dx%d", sz.Cols, sz.Rows) }

// close writes what is pending and closes the file, within closeWithin.
// It gives the first failure and since when the session is not recorded;
// no error for a transcript that is whole.
func (t *transcript) close() (time.Time, error) {
	t.mu.Lock()
	t.closing = true
	failed := t.err != nil
	t.mu.Unlock()
	t.poke()
	if !failed {
		late := time.NewTimer(t.r.closeWithin)
		defer late.Stop()
		select {
		case <-t.done:
		case <-late.C:
			t.mu.Lock()
			t.failLocked(errStalled, t.oldestLocked())
			t.mu.Unlock()
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.at, t.err
}

// ---------- unrecorded sessions ----------

// Incomplete says a transcript was kept of a part of the session.
func (s *Session) Incomplete() bool { return s.Recorded && !s.Unrecorded.IsZero() }

// unrecorded says that a session is not recorded since at: once, and at
// once, in its state (its pane and the lists), the audit log, and the
// terminal.
func (m *Manager) unrecorded(s *Session, why string, at time.Time, cause error) {
	m.mu.Lock()
	notice, viewers := m.unrecordedLocked(s, why, at)
	m.mu.Unlock()
	if notice != nil {
		m.sayUnrecorded(s, why, cause, notice, viewers)
	}
}

// refuse ends a terminal whose recording failed, with what it made
// removed as at any end (check-26). One that ended meanwhile is left as it
// is.
func (m *Manager) refuse(s *Session, why string, cause error) {
	m.mu.Lock()
	ended := s.State == StateEnded
	m.mu.Unlock()
	if ended {
		return
	}
	m.opts.Logger.Warn("a terminal that cannot be recorded is refused", "session", s.ID, "why", why, "err", cause)
	m.record(ActionRefuse, s, s.Owner, audit.OutcomeDenied, fmt.Sprintf("option=%s why=%q", RefuseOption, why))
	m.end(s, EndFailed, why, Who{})
}

// unrecordedLocked marks a session, audits it and puts the notice in its
// terminal's replay, in one step: whatever reads the session meanwhile
// finds the mark with the words, never the mark alone. It returns the
// notice and the viewers to give it to (sayUnrecorded, off the lock); no
// notice when it was marked before.
func (m *Manager) unrecordedLocked(s *Session, why string, at time.Time) (notice []byte, viewers []*Viewer) {
	if !s.Unrecorded.IsZero() {
		return nil, nil
	}
	s.Unrecorded, s.UnrecordedWhy, s.cast = at, why, nil
	m.changedLocked(s)
	kept := "none"
	if s.Recorded {
		kept = "incomplete"
	}
	m.record(ActionUnrecorded, s, s.Owner, audit.OutcomeFailed, fmt.Sprintf("unrecorded_since=%s transcript=%s why=%q", at.UTC().Format(time.RFC3339), kept, why))
	text := "This session is not recorded. " + why
	if why == WhyNotWritten {
		text = "This session is no longer recorded. " + why + " What was recorded before is kept, incomplete."
	}
	notice = []byte("\r\n\x1b[1;33m[221B] " + text + "\x1b[0m\r\n")
	s.ring.Write(notice)
	for v := range s.viewers {
		viewers = append(viewers, v)
	}
	return notice, viewers
}

// sayUnrecorded gives the notice unrecordedLocked put in the replay to
// those attached, with the cause in the server's log alone.
func (m *Manager) sayUnrecorded(s *Session, why string, cause error, notice []byte, viewers []*Viewer) {
	m.opts.Logger.Warn("a session is not recorded", "session", s.ID, "why", why, "err", cause)
	m.deliver(s, viewers, notice)
}

// say shows the console's own words in a terminal, to those attached and
// in the replay. It is no activity.
func (m *Manager) say(s *Session, text string) {
	b := []byte(text)
	m.mu.Lock()
	s.ring.Write(b)
	viewers := make([]*Viewer, 0, len(s.viewers))
	for v := range s.viewers {
		viewers = append(viewers, v)
	}
	m.mu.Unlock()
	m.deliver(s, viewers, b)
}
