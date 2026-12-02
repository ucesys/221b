package sessions

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/toolbox"
)

// dialed is an SSH service whose connection is term.
type dialed struct {
	noSSH
	term Term
}

func (d dialed) Dial(context.Context, string, string, Who, string) (Term, string, error) {
	return d.term, "", nil
}

// refusing has the option on while what it gives says so.
func refusing(m *Manager) *atomic.Bool {
	on := &atomic.Bool{}
	on.Store(true)
	m.opts.RefuseUnrecorded = func(context.Context) bool { return on.Load() }
	return on
}

var errVolume = errors.New("open /var/lib/221b/transcripts/c1/x.cast: no space left on device")

// With the option on, no kind of terminal that is recorded opens when its
// transcript cannot be started: no shell runs, what was made for it goes,
// and the audit log says it was refused and why (check-26).
func TestNoKindOfTerminalOpensUnrecordedWhereThatIsRefused(t *testing.T) {
	kinds := map[string]Request{
		toolbox.ToolShell:          {Namespace: "web", Pod: "api-1"},
		toolbox.ToolDebugContainer: {Namespace: "web", Pod: "api-1", Image: "general", Profile: toolbox.ProfileGeneral},
		toolbox.ToolDebugPod:       {Namespace: "web", Image: "general"},
		toolbox.ToolNodeShell:      {Node: "worker-3", Profile: toolbox.ProfileGeneral},
		toolbox.ToolSSH:            {Node: "worker-3"},
	}
	for _, tool := range []string{toolbox.ToolShell, toolbox.ToolCommand, toolbox.ToolForward, toolbox.ToolDebugContainer, toolbox.ToolDebugPod, toolbox.ToolNodeShell,
		toolbox.ToolNodeCommand, toolbox.ToolSSHPair, toolbox.ToolSSHUnpair, toolbox.ToolSSH} {
		if _, ok := kinds[tool]; ok != Interactive(tool) {
			t.Errorf("%s: recorded %v, tested here %v", tool, Interactive(tool), ok)
		}
	}
	for tool, req := range kinds {
		t.Run(tool, func(t *testing.T) {
			m, _, buf, logs := recordedSetup(t)
			f := newFake()
			m.opts.Backend = func(Cluster, kube.Person) (Backend, error) { return f, nil }
			term := &fakeTerm{}
			m.opts.SSH = dialed{term: term}
			m.rec.create = func(string, *Session, time.Time, recording) (*transcript, error) { return nil, errVolume }
			refusing(m)
			req.Tool = tool
			s, err := m.Start(Cluster{ID: "c1"}, req, alice(), "", "")
			if err != nil {
				t.Fatal(err)
			}
			got := waitState(t, m, s.ID, StateEnded)
			if got.EndedBy != EndFailed || got.EndNote != RefusedStart || got.Recorded || !got.Unrecorded.IsZero() || !got.Started.IsZero() {
				t.Errorf("ended by %s (%s), recorded %v, unrecorded %v, started %v", got.EndedBy, got.EndNote, got.Recorded, got.Unrecorded, got.Started)
			}
			if v, _, err := m.Attach(s.ID, alice(), false); err == nil && m.Input(s.ID, v, []byte("id\n")) == nil {
				t.Error("it takes keys")
			}
			for deadline := time.Now().Add(5 * time.Second); len(m.History("c1", alice())) == 0 && time.Now().Before(deadline); {
				time.Sleep(5 * time.Millisecond)
			}
			f.mu.Lock()
			for _, e := range f.execs {
				if !strings.Contains(strings.Join(e, " "), s.ID) {
					t.Errorf("a shell ran: %v", e)
				}
			}
			removed := len(f.deleted)
			f.mu.Unlock()
			if made := tool == toolbox.ToolDebugPod || tool == toolbox.ToolNodeShell; made != (removed == 1) {
				t.Errorf("%d objects removed", removed)
			}
			if (tool == toolbox.ToolSSH) != term.closed.Load() {
				t.Errorf("the connection: closed %v", term.closed.Load())
			}
			actions := buf.actions()
			if !slices.Equal(actions, []string{ActionRequest, ActionRefuse, ActionEnd}) {
				t.Errorf("the audit log has %v", actions)
			}
			if log := buf.text(); !strings.Contains(log, RefusedStart) || !strings.Contains(log, `"outcome":"denied"`) || !strings.Contains(log, RefuseOption) || strings.Contains(log, "/var/lib") {
				t.Errorf("the audit log: %s", log)
			}
			if !strings.Contains(logs.String(), errVolume.Error()) {
				t.Errorf("the server's log has no cause: %s", logs)
			}
		})
	}
}

// The same when the volume does not answer.
func TestATerminalIsRefusedWhenTheVolumeStalls(t *testing.T) {
	m, _, buf, _ := recordedSetup(t)
	shortWaits(m)
	refusing(m)
	answer := make(chan struct{})
	defer close(answer)
	m.rec.create = func(string, *Session, time.Time, recording) (*transcript, error) {
		<-answer
		return nil, errVolume
	}
	s, err := m.Start(Cluster{ID: "c1"}, Request{Tool: toolbox.ToolShell, Namespace: "web", Pod: "api-1"}, alice(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := waitState(t, m, s.ID, StateEnded); got.EndNote != RefusedStart || slices.Contains(buf.actions(), ActionOpen) {
		t.Errorf("ended: %s, %v", got.EndNote, buf.actions())
	}
}

// With the option on, a terminal whose recording stops while it is open
// ends: what was recorded is kept, marked incomplete, and takes no more
// keys. One that goes on unrecorded since before is left (check-26).
func TestATerminalEndsWhenItsRecordingStopsWhereThatIsRefused(t *testing.T) {
	m, _, buf, logs := recordedSetup(t)
	on := refusing(m)
	on.Store(false)
	asked := make(chan bool, 8)
	m.opts.RefuseUnrecorded = func(context.Context) bool {
		v := on.Load()
		asked <- v
		return v
	}
	before := &castFake{room: -1}
	onVolume(m, before)
	left := openShell(t, m)
	before.set(func(f *castFake) { f.room = 0 })
	works(t, m, left.ID, "one\n")
	waitUnrecorded(t, m, left.ID)
	// It is asked once the failure is marked: the change is after that.
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the option was not asked")
	}

	on.Store(true)
	f := &castFake{room: -1}
	onVolume(m, f)
	s := openShell(t, m)
	works(t, m, s.ID, "kept\n")
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(f.text(), "kept"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nothing was recorded")
		}
	}
	f.set(func(f *castFake) { f.room = 0 })
	v, _, err := m.Attach(s.ID, alice(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Input(s.ID, v, []byte("lost\n")); err != nil {
		t.Fatal(err)
	}
	got := waitState(t, m, s.ID, StateEnded)
	select {
	case <-v.Done():
	case <-time.After(5 * time.Second):
		t.Error("its browser is not told that it ended")
	}
	if got.EndedBy != EndFailed || got.EndNote != RefusedGoOn || !got.Incomplete() || got.UnrecordedWhy != WhyNotWritten {
		t.Errorf("ended by %s (%s), incomplete %v, %s", got.EndedBy, got.EndNote, got.Incomplete(), got.UnrecordedWhy)
	}
	if err := m.Input(s.ID, v, []byte("after\n")); err == nil {
		t.Error("it takes keys")
	}
	for deadline := time.Now().Add(5 * time.Second); len(m.History("c1", alice())) == 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if list := m.History("c1", alice()); len(list) != 1 || list[0].ID != s.ID || !list[0].Recorded || list[0].Unrecorded.IsZero() {
		t.Errorf("its record: %+v", list)
	}
	if text := f.text(); !strings.Contains(text, "kept") || strings.Contains(text, "lost") {
		t.Errorf("its transcript: %q", text)
	}
	actions := buf.actions()
	if n := len(actions); n < 3 || !slices.Equal(actions[n-3:], []string{ActionUnrecorded, ActionRefuse, ActionEnd}) {
		t.Errorf("the audit log has %v", actions)
	}
	if log := buf.text(); !strings.Contains(log, RefusedGoOn) || strings.Contains(log, "/var/lib") || !strings.Contains(logs.String(), "no space left on device") {
		t.Errorf("the audit log: %s", log)
	}
	// The one from before is open, and works.
	if got, _ := m.Get(left.ID); got.State != StateLive {
		t.Errorf("the one from before is %s (%s)", got.State, got.EndNote)
	}
	works(t, m, left.ID, "two\n")
}

// With the option on, all else is as it was: a terminal that is recorded,
// what is never recorded, a console that keeps no transcripts, and a
// recording that fails as its session ends.
func TestRefusingUnrecordedTerminalsRefusesNoOthers(t *testing.T) {
	m, _, buf, _ := recordedSetup(t)
	refusing(m)
	f := &castFake{room: -1, closeErr: errVolume}
	onVolume(m, f)
	s := openShell(t, m)
	works(t, m, s.ID, "hello\n")
	if _, err := m.End(s.ID, alice(), ""); err != nil {
		t.Fatal(err)
	}
	if got := waitUnrecorded(t, m, s.ID); got.EndedBy != EndOwner || got.EndNote != "" {
		t.Errorf("ended by %s (%s)", got.EndedBy, got.EndNote)
	}
	m.rec.create = func(string, *Session, time.Time, recording) (*transcript, error) { return nil, errVolume }
	c, _ := m.Start(Cluster{ID: "c1"}, Request{Tool: toolbox.ToolCommand, Namespace: "web", Pod: "api-1", Command: "ls"}, alice(), "", "")
	if got := waitState(t, m, c.ID, StateEnded); got.EndedBy != EndFinished {
		t.Errorf("a command ended by %s (%s)", got.EndedBy, got.EndNote)
	}
	m.opts.Config.Transcripts = toolbox.TranscriptsNone
	works(t, m, openShell(t, m).ID, "ls\n")
	if slices.Contains(buf.actions(), ActionRefuse) {
		t.Errorf("the audit log has %v", buf.actions())
	}
}
