package sherlock

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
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

// sherlock#7: the chat template's enable_thinking, which vLLM and SGLang
// read, is not sent to the APIs known to refuse an argument they do not
// know (OpenAI's on any port, Azure's, Google's, Mistral's), and a server
// that refuses it anyway is asked again without it, once, and not sent
// it again.
func TestEnableThinkingGoesOnlyWhereItIsTaken(t *testing.T) {
	high := Request{OutputConfig: &OutputConfig{Effort: "high"}}
	for _, base := range []string{"https://api.openai.com:443/v1", "https://x.openai.azure.com/openai", "https://x.cognitiveservices.azure.com/openai",
		"https://x.services.ai.azure.com/models", "https://us-east5-aiplatform.googleapis.com/v1/projects/p/locations/l/endpoints/openapi", "https://api.mistral.ai/v1"} {
		if _, ok := openAIThinking(base, high); ok {
			t.Errorf("%s was sent enable_thinking", base)
		}
	}
	if _, ok := openAIThinking("https://vllm.example.com/v1", high); !ok {
		t.Fatal("an in-house vLLM was not sent enable_thinking")
	}
	var mu sync.Mutex
	var kwargs []bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		has := bytes.Contains(b, []byte("chat_template_kwargs"))
		mu.Lock()
		kwargs = append(kwargs, has)
		mu.Unlock()
		if has {
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"detail":[{"type":"extra_forbidden","loc":["body","chat_template_kwargs"],"msg":"Extra inputs are not permitted"}]}`))
			return
		}
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	t.Cleanup(srv.Close)
	c := &Client{Key: func() string { return "k" }, Provider: func() Provider { return Provider{Kind: KindOpenAI, Endpoint: srv.URL + "/v1"} }}
	req := Request{Model: "m", MaxTokens: 100, Messages: []Message{{Role: "user", Content: []Block{{Type: "text", Text: "hi"}}}}, OutputConfig: &OutputConfig{Effort: "high"}}
	for i := 0; i < 2; i++ {
		if _, err := c.Stream(context.Background(), req, nil); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(kwargs) != 3 || !kwargs[0] || kwargs[1] || kwargs[2] {
		t.Fatalf("chat_template_kwargs sent: %v", kwargs)
	}
}

// ai#3: a Claude model's listed price is found by the id a cloud or a
// gateway gives it.
func TestAListedModelIsFoundByItsCloudID(t *testing.T) {
	for _, id := range []string{"claude-opus-5-5", "us.anthropic.claude-opus-5-5-v1:0", "claude-opus-5-5@20261001", "anthropic/claude-opus-5-5"} {
		if m, ok := ListedModel(id); !ok || m.In != 4 || m.Out != 20 {
			t.Errorf("%s: %+v %v", id, m, ok)
		}
	}
	if m, ok := ListedModel("qwen3.8-27b"); ok || m.Out != dearest().Out {
		t.Fatalf("an unlisted model: %+v %v", m, ok)
	}
}

// heldChooser holds each pick until it is let go, as a slow classifier.
type heldChooser struct {
	entered chan struct{}
	release chan struct{}
}

func (h *heldChooser) Choose(context.Context, ChooseInput) Choice {
	h.entered <- struct{}{}
	<-h.release
	return Choice{Model: "claude-sonnet-5-5", Effort: "low", By: "classifier", Why: "the classifier said low"}
}

// sherlock#8: a conversation started over while Auto's classifier is
// asked is left empty: the stopped answer writes no effort message and
// no note into the new conversation.
func TestStartingOverDuringThePickLeavesTheNewConversationEmpty(t *testing.T) {
	w := newEffortWorld(t, Options{})
	h := &heldChooser{entered: make(chan struct{}), release: make(chan struct{})}
	w.set(Agent{ID: SherlockID, Name: "Sherlock", Model: "claude-sonnet-5-5", Auto: h})
	k := Key{Session: "s1", Cluster: "local"}
	c, err := w.s.Ask(Question{Key: k, Text: "Is pod web/api-0 ready?", Cluster: "prod", Tools: stubTools{}})
	if err != nil {
		t.Fatal(err)
	}
	<-h.entered
	w.s.Reset(k)
	close(h.release)
	w.s.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.history) != 0 || len(c.starts) != 0 {
		t.Fatalf("the new conversation's history: %+v", c.history)
	}
}

// sherlock#10: the last-round note is kept in the conversation's history
// as it was sent, so the next question replays the message the reply was
// signed over.
func TestTheLastRoundNoteIsKeptAsSent(t *testing.T) {
	w := newEffortWorld(t, Options{MaxRounds: 2})
	w.set(Agent{ID: SherlockID, Name: "Sherlock", Model: "claude-sonnet-5-5"})
	_, last := w.ask(t, `Why is web-1 failing? [[get_pod {"namespace":"shop","name":"web-1"}]]`)
	sent := last.Messages[len(last.Messages)-1]
	c := w.s.convs[Key{Session: "s1", Cluster: "local"}]
	c.mu.Lock()
	defer c.mu.Unlock()
	var kept *Message
	for i, m := range c.history {
		if len(m.Content) > 0 && m.Content[0].ToolUseID != "" && m.Content[0].ToolUseID == sent.Content[0].ToolUseID {
			kept = &c.history[i]
		}
	}
	if kept == nil {
		t.Fatalf("the last round's message is not in the history: %+v", c.history)
	}
	if n := len(kept.Content); n == 0 || kept.Content[n-1].Text != LastRoundNote || len(kept.Content) != len(sent.Content) {
		t.Fatalf("the last round's message kept: %+v, sent: %+v", kept.Content, sent.Content)
	}
}

// sherlock#11: a trim past MaxHistory drops the thinking of the turns it
// keeps, which was signed over the turns it cuts; their text and tool
// calls stay.
func TestATrimDropsTheThinkingItKeeps(t *testing.T) {
	s := New(Options{MaxHistory: 10})
	think := func(text string) Message {
		return Message{Role: "assistant", Content: []Block{{Type: "thinking", Thinking: "hm", Signature: "sig"}, {Type: "redacted_thinking", Data: "x"}, {Type: "text", Text: text}}}
	}
	c := &Conversation{
		history: []Message{
			{Role: "user", Content: []Block{{Type: "text", Text: "Q1 is long enough"}}}, think("A1"),
			{Role: "user", Content: []Block{{Type: "text", Text: "Q2"}}}, think("A2"),
			{Role: "assistant", Content: []Block{{Type: "thinking", Thinking: "only", Signature: "sig"}}},
		},
		starts: []int{0, 2},
	}
	s.trimLocked(c)
	if len(c.starts) != 1 || len(c.history) != 3 {
		t.Fatalf("not trimmed: %+v", c.history)
	}
	for _, m := range c.history {
		if len(m.Content) == 0 {
			t.Fatalf("an empty message: %+v", c.history)
		}
		for _, b := range m.Content {
			if b.Type == "thinking" || b.Type == "redacted_thinking" {
				t.Fatalf("thinking kept after the trim: %+v", c.history)
			}
		}
	}
	if c.history[1].Content[0].Text != "A2" {
		t.Fatalf("the answer's text: %+v", c.history[1])
	}
}

// sherlock#12: the diagnosis written before a view call stays the
// answer's lead when the answer ends another way than a round with no
// calls: at the round limit.
func TestTheLeadStaysWhenTheAnswerEndsAtTheRoundLimit(t *testing.T) {
	w := newEffortWorld(t, Options{MaxRounds: 3})
	w.set(Agent{ID: SherlockID, Name: "Sherlock", Model: "claude-sonnet-5-5"})
	diagnosis := "r620 is NotReady: its disk is full. Free the disk, then restart the kubelet."
	c, err := w.s.Ask(Question{Key: Key{Session: "s1", Cluster: "local"}, Cluster: "local", Tools: stubTools{}, ViewChanges: true,
		Text: `Why did r620 stop? [[get_pod {"name":"x"}]][[say {"text":"` + diagnosis + `"}]][[view_open {"tab":"nodes"}]][[say {"text":"Opened the nodes."}]][[view_open {"tab":"pods"}]]`})
	if err != nil {
		t.Fatal(err)
	}
	w.s.Wait()
	m := c.View().Messages
	if got := m[len(m)-1].Text; !strings.HasPrefix(got, diagnosis) {
		t.Fatalf("the answer at the round limit: %q", got)
	}
}

// sherlock#13: text before a read of the person's view (view_state) is
// thinking aloud, as before any read: it does not lead the answer.
func TestTextBeforeAViewStateReadIsNotTheLead(t *testing.T) {
	w := newEffortWorld(t, Options{})
	w.set(Agent{ID: SherlockID, Name: "Sherlock", Model: "claude-sonnet-5-5"})
	c, err := w.s.Ask(Question{Key: Key{Session: "s1", Cluster: "local"}, Cluster: "local", Tools: stubTools{}, ViewChanges: true,
		Text: `Which node is this? [[say {"text":"` + strings.Repeat("Let me check which node you have open, and what it shows. ", 20) + `"}]][[view_state {}]]`})
	if err != nil {
		t.Fatal(err)
	}
	w.s.Wait()
	m := c.View().Messages
	if got := m[len(m)-1].Text; strings.Contains(got, "Let me check") {
		t.Fatalf("the line before view_state leads the answer: %q", got)
	}
}

// sherlock#14: an answer records the effort its requests carried: the
// nearest level its model takes, none for a model that takes none.
func TestAnAnswerRecordsTheEffortSent(t *testing.T) {
	w := newEffortWorld(t, Options{})
	w.set(Agent{ID: SherlockID, Name: "Sherlock", Model: "claude-opus-4-6", Effort: "xhigh"})
	if a, last := w.ask(t, "Is pod web/api-0 ready?"); a.Effort != "high" || last.OutputConfig == nil || last.OutputConfig.Effort != "high" {
		t.Fatalf("xhigh on Opus 4.6: recorded %q", a.Effort)
	}
	w.set(Agent{ID: SherlockID, Name: "Sherlock", Model: "claude-haiku-4-5", Effort: "high"})
	if a, _ := w.ask(t, "And now?"); a.Effort != "" {
		t.Fatalf("high on Haiku 4.5, which takes none: recorded %q", a.Effort)
	}
	c := &Client{Provider: func() Provider { return Provider{Kind: KindBedrock, Region: "us-east-1"} }}
	if e := c.EffortSent("anthropic.claude-opus-5-5", "high"); e != "" {
		t.Fatalf("Bedrock: %q", e)
	}
	oa := &Client{Provider: func() Provider { return Provider{Kind: KindOpenAI} }}
	if e := oa.EffortSent("gpt-5", "high"); e != "" || CarriesEffort(oa.provider()) {
		t.Fatalf("OpenAI's API: %q", e)
	}
	vl := &Client{Provider: func() Provider { return Provider{Kind: KindOpenAI, Endpoint: "https://vllm.example.com/v1"} }}
	if e := vl.EffortSent("qwen", "low"); e != "low" || !CarriesEffort(vl.provider()) {
		t.Fatalf("vLLM: %q", e)
	}
}
