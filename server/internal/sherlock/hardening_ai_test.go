package sherlock

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/fakeclaude"
)

// The hardening release 0.14.0, the AI theme: what the reviews of
// phase-13.1-ai found in the engine's side of Auto and the effort.

// effortWorld is an engine on a fake API whose Sherlock answers as agent
// says, and the last request the fake was sent.
type effortWorld struct {
	s     *Service
	fake  *fakeclaude.Fake
	mu    sync.Mutex
	agent Agent
}

func newEffortWorld(t *testing.T, o Options) *effortWorld {
	t.Helper()
	w := &effortWorld{fake: fakeclaude.New()}
	w.fake.Delay = 0
	srv := httptest.NewServer(w.fake)
	t.Cleanup(srv.Close)
	o.Client = &Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-test-0123456789" }}
	o.Agent = func(string, Question) (Agent, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.agent, nil
	}
	w.s = New(o)
	t.Cleanup(w.s.Wait)
	return w
}

func (w *effortWorld) set(a Agent) {
	w.mu.Lock()
	w.agent = a
	w.mu.Unlock()
}

// ask asks in one conversation and returns the answer and the last
// request sent for it.
func (w *effortWorld) ask(t *testing.T, text string) (*Msg, Request) {
	t.Helper()
	c, err := w.s.Ask(Question{Key: Key{Session: "s1", Cluster: "local"}, Text: text, Cluster: "prod", Tools: stubTools{}})
	if err != nil {
		t.Fatal(err)
	}
	w.s.Wait()
	v := c.View()
	a := v.Messages[len(v.Messages)-1]
	if a.Status != "done" {
		t.Fatalf("%q: %s %s", text, a.Status, a.Error)
	}
	var last Request
	reqs := w.fake.Requests()
	_ = json.Unmarshal(reqs[len(reqs)-1], &last)
	return a, last
}

// ai#4, sherlock#4: after the agent leaves Auto, its conversation runs at
// the effort now set, not at the last level Auto picked, which an effort
// message in the history kept in force; the model's default too.
func TestLeavingAutoLeavesNoEffortOfItsInForce(t *testing.T) {
	w := newEffortWorld(t, Options{})
	w.set(Agent{ID: SherlockID, Name: "Sherlock", Model: "claude-opus-5-5", Auto: &fixedChooser{}})
	if a, last := w.ask(t, "Is pod web/api-0 ready?"); a.Effort != "low" || EffortInForce(last) != "low" {
		t.Fatalf("under Auto: %q, in force %q", a.Effort, EffortInForce(last))
	}
	w.set(Agent{ID: SherlockID, Name: "Sherlock", Model: "claude-opus-5-5", Effort: "high"})
	if a, last := w.ask(t, "Is pod web/api-0 ready now?"); a.Effort != "high" || EffortInForce(last) != "high" {
		t.Fatalf("fixed at high: the answer says %q, the request runs at %q", a.Effort, EffortInForce(last))
	}
	w.set(Agent{ID: SherlockID, Name: "Sherlock", Model: "claude-opus-5-5"})
	if _, last := w.ask(t, "And now?"); EffortInForce(last) != DefaultEffortOf("claude-opus-5-5") || DefaultEffortOf("claude-opus-5-5") != "medium" {
		t.Fatalf("at the model's default the request runs at %q", EffortInForce(last))
	}
}

// sherlock#2, ai#4: a trim that cuts the only effort message of a
// conversation under Auto leaves the turn at the level Auto picked, not
// at the model's default.
func TestATrimKeepsTheEffortInForce(t *testing.T) {
	w := newEffortWorld(t, Options{MaxHistory: 10})
	w.set(Agent{ID: SherlockID, Name: "Sherlock", Model: "claude-sonnet-5-5", Auto: &fixedChooser{}})
	w.ask(t, "Is pod web/api-0 ready?")
	a, last := w.ask(t, "Is pod web/api-1 ready?")
	if a.Effort != "low" || EffortInForce(last) != "low" {
		t.Fatalf("after the trim the answer says %q, the request runs at %q", a.Effort, EffortInForce(last))
	}
}

// sherlock#6: Claude Fable 5 and Mythos 5 themselves take no change of
// effort mid-conversation (their .1 and .2 do): the effort is folded to
// the top level for them.
func TestBaseFableAndMythosTakeNoPerMessageEffort(t *testing.T) {
	for model, per := range map[string]bool{"claude-fable-5": false, "claude-mythos-5": false, "claude-fable-5-1": true,
		"claude-fable-5-2": true, "claude-mythos-5-1": true, "claude-mythos-5-2": true} {
		if PerMessageEffort(model) != per {
			t.Errorf("%s: per-message %v", model, !per)
		}
		if EffortFor(model, "xhigh") != "xhigh" {
			t.Errorf("%s takes no xhigh", model)
		}
	}
	req := claudeEffort(withEffortMsg("claude-fable-5", ""), true)
	if req.OutputConfig == nil || slices.ContainsFunc(req.Messages, IsEffortMessage) || slices.Contains(req.Betas, BetaMidConversationEffort) {
		t.Fatalf("Claude Fable 5's request: %+v", req)
	}
}

// sherlock#5: a provider's own anthropic-beta header is merged with the
// betas the request needs, not put in their place, and the log says the
// header sent.
func TestAProvidersBetaHeaderKeepsTheEffortsBeta(t *testing.T) {
	cp := &capture{}
	srv := httptest.NewServer(cp)
	t.Cleanup(srv.Close)
	for _, own := range []string{"context-1m-2025-08-07", "context-1m-2025-08-07, " + BetaMidConversationEffort} {
		var log bytes.Buffer
		c := &Client{Key: func() string { return "k" }, Logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})),
			Provider: func() Provider {
				return Provider{Kind: KindAnthropic, Endpoint: srv.URL, Headers: map[string]string{"Anthropic-Beta": own}}
			}}
		if _, err := c.Stream(context.Background(), withEffortMsg("claude-opus-5-5", ""), nil); err != nil {
			t.Fatal(err)
		}
		want := "context-1m-2025-08-07," + BetaMidConversationEffort
		if _, beta := cp.last(); beta != want {
			t.Fatalf("the provider's %q: anthropic-beta sent %q", own, beta)
		}
		if !strings.Contains(log.String(), "betas="+want) {
			t.Fatalf("the log: %s", log.String())
		}
	}
}

// sherlock-cut-4: a request's body is read for the log's effort only when
// the log takes Debug lines.
func TestTheEffortIsReadForTheLogOnlyAtDebug(t *testing.T) {
	cp := &capture{}
	srv := httptest.NewServer(cp)
	t.Cleanup(srv.Close)
	read := 0
	was := readSentEffort
	readSentEffort = func(b []byte) string { read++; return was(b) }
	t.Cleanup(func() { readSentEffort = was })
	for _, level := range []slog.Level{slog.LevelInfo, slog.LevelDebug} {
		read = 0
		c := &Client{BaseURL: srv.URL, Key: func() string { return "k" }, Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, &slog.HandlerOptions{Level: level}))}
		if _, err := c.Stream(context.Background(), withEffortMsg("claude-opus-5-5", ""), nil); err != nil {
			t.Fatal(err)
		}
		if want := map[slog.Level]int{slog.LevelInfo: 0, slog.LevelDebug: 1}[level]; read != want {
			t.Fatalf("at %v the body was read %d times for the log", level, read)
		}
	}
}

// sherlock-cut-2: one request outside a conversation (CompleteMeasured,
// a Wiki sync's call to Mycroft) is logged with its agent.
func TestACompletionIsLoggedWithItsAgent(t *testing.T) {
	var log bytes.Buffer
	w := newEffortWorld(t, Options{})
	w.s.opts.Client.Logger = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	w.set(Agent{ID: "mycroft", Name: "Mycroft", Model: "claude-opus-5-5"})
	if _, err := w.s.CompleteMeasured(context.Background(), "mycroft", audit.Who{}, "local", "a page", "Write a page.", "the sources"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "agent=mycroft") {
		t.Fatalf("the log: %s", log.String())
	}
}

// sherlock-cut-3: Auto's classifier's requests and the embeddings'
// requests are logged at Debug like the others, with no credential and
// no text.
func TestTheClassifiersAndEmbeddingsRequestsAreLogged(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusServiceUnavailable) }))
	t.Cleanup(srv.Close)
	var log bytes.Buffer
	c := &Client{Key: func() string { return "sk-test-classifier-0123456789" }, Logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Provider: func() Provider { return Provider{Kind: KindOpenAI, Endpoint: srv.URL + "/v1"} }}
	_, _, _ = c.ChooseOne(context.Background(), "qwen3.8-27b", "choose", "a secret question", []string{"low", "high"})
	_, _ = c.Embed(context.Background(), "embed-1", []string{"a secret passage"})
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "model=qwen3.8-27b") || !strings.Contains(lines[0], "classifier") ||
		!strings.Contains(lines[1], "model=embed-1") || !strings.Contains(lines[1], "embeddings") {
		t.Fatalf("the log:\n%s", log.String())
	}
	if strings.Contains(log.String(), "secret") {
		t.Fatalf("the log carries a text or the key:\n%s", log.String())
	}
}
