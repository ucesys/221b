package sherlock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/fakeclaude"
	"github.com/ucesys/221b/server/internal/scrub"
)

func TestScrub(t *testing.T) {
	for _, c := range []struct{ in, gone, kept string }{
		{"connecting to postgres://orders:LogPlanted-9f3K2xQ@db.internal:5432/orders", "LogPlanted-9f3K2xQ", "@db.internal:5432"},
		{"with api_key=LogPlantedKey-77QzXwv4 and more", "LogPlantedKey-77QzXwv4", "api_key="},
		{"Authorization: Bearer abcdefghijklmnop.qrstuv", "abcdefghijklmnop", "Authorization: "},
		{"token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl here", "eyJhbGciOiJIUzI1NiJ9", "here"},
		{"-----BEGIN RSA PRIVATE KEY-----\nMIIEow\n-----END RSA PRIVATE KEY-----\nafter", "MIIEow", "after"},
		{`{"password": "hunter2", "user": "bob"}`, "hunter2", `"user": "bob"`},
		{"AWS key AKIAABCDEFGHIJKLMNOP used", "AKIAABCDEFGHIJKLMNOP", "used"},
		{"github token ghp_abcdefghijklmnopqrstuvwxyz0123456789", "ghp_abcdefghij", "github"},
		{"GET /api/v1/orders 200 3ms", "", "GET /api/v1/orders 200 3ms"},
	} {
		out := scrub.Text(c.in)
		if c.gone != "" && strings.Contains(out, c.gone) {
			t.Errorf("%q kept %q: %q", c.in, c.gone, out)
		}
		if !strings.Contains(out, c.kept) {
			t.Errorf("%q lost %q: %q", c.in, c.kept, out)
		}
	}
	// A JSON row: an environment variable named like a secret loses its
	// value; the rest stays readable.
	out := string(scrub.JSON([]byte(`{"name":"web","env":[{"name":"DB_PASSWORD","value":"hunter2"},{"name":"MODE","value":"prod"}],"secretsRead":true,"tokens":[{"name":"t"}]}`)))
	if strings.Contains(out, "hunter2") || !strings.Contains(out, `"value":"prod"`) || !strings.Contains(out, `"secretsRead":true`) || !strings.Contains(out, `"tokens":[{"name":"t"}]`) {
		t.Fatalf("ScrubJSON: %s", out)
	}
	if got := scrub.Known("the key sk-ant-xyz123456 is here", []string{"sk-ant-xyz123456"}); strings.Contains(got, "sk-ant-xyz123456") {
		t.Fatalf("ScrubKnown: %s", got)
	}
}

func TestCite(t *testing.T) {
	known := Known{}
	known.Add(Ref{Kind: "Pod", Namespace: "web", Name: "api-0"}, Ref{Kind: "Node", Name: "worker-1"})
	text, refs := Cite("See [api-0](221b://pod/web/api-0) on [worker-1](221b://Node/worker-1), not [ghost](221b://Pod/x/ghost) or [bad](221b://Pod/) and [api again](221b://Pod/web/api-0).", known)
	want := "See [api-0](221b://Pod/web/api-0) on [worker-1](221b://Node/worker-1), not ghost or bad and [api again](221b://Pod/web/api-0)."
	if text != want {
		t.Fatalf("Cite:\n got %s\nwant %s", text, want)
	}
	if len(refs) != 2 || refs[0].Kind != "Pod" || refs[1].Name != "worker-1" {
		t.Fatalf("refs: %+v", refs)
	}
}

func TestCostAndCaps(t *testing.T) {
	m, ok := ModelOf("claude-opus-5-5")
	if !ok {
		t.Fatal("the default model is not listed")
	}
	// 1M in at $4, 100k cache read at a twentieth, 50k cache write at 1.25×, 100k out at $20.
	if got := m.Cost(Usage{InputTokens: 1_000_000, CacheReadInputTokens: 100_000, CacheCreationInputTokens: 50_000, OutputTokens: 100_000}); got != 4+0.02+0.25+2 {
		t.Fatalf("cost %v", got)
	}
	h, _ := ModelOf("claude-haiku-5-5")
	if got := h.Cost(Usage{InputTokens: 200_000, OutputTokens: 1000}); got != 0.1+0.0025 {
		t.Fatalf("long-prompt price %v", got)
	}
	// The price of a cache read is each model's own: 1M in, 1M read from the
	// cache, 1M out.
	for id, want := range map[string]float64{"claude-opus-5-5": 4 + 0.20 + 20, "claude-sonnet-5-5": 2 + 0.10 + 10, "claude-fable-5-1": 10 + 0.25 + 50,
		"claude-opus-5-6": 4 + 0.20 + 20, "claude-sonnet-5-6": 2 + 0.10 + 10, "claude-fable-5-2": 8 + 0.20 + 40} {
		n, ok := ListedModel("global.anthropic." + id)
		if got := n.Cost(Usage{InputTokens: 1_000_000, CacheReadInputTokens: 1_000_000, OutputTokens: 1_000_000}); !ok || got != want {
			t.Errorf("%s: listed %v, cost %v, want %v", id, ok, got, want)
		}
	}
	// At a price of the administrator's, a cache read is a tenth again.
	if got := (Settings{Model: "claude-opus-5-6", PriceIn: 1, PriceOut: 2}).Price().Cost(Usage{CacheReadInputTokens: 1_000_000}); got != 0.1 {
		t.Errorf("a cache read at a set price: %v", got)
	}
	other, ok := ModelOf("claude-someday-9")
	if ok || other.Out < m.Out {
		t.Fatalf("an unknown model is priced at the dearest: %+v", other)
	}
	// Its cache reads too: at a tenth of the input's price, no model's share.
	if got := other.Cost(Usage{CacheReadInputTokens: 1_000_000}); got != 1 {
		t.Errorf("a cache read of an unknown model: %v", got)
	}
	now := time.Date(2026, 10, 14, 23, 0, 0, 0, time.UTC)
	l := NewLedger(nil, func() time.Time { return now }, nil)
	caps := Caps{DailyUSD: 1, MonthlyUSD: 1.5}
	l.Add(context.Background(), 0.9, true)
	if err := caps.Check(l.Now(context.Background())); err != nil {
		t.Fatal(err)
	}
	l.Add(context.Background(), 0.2, false)
	var ce *ErrCap
	if err := caps.Check(l.Now(context.Background())); !errors.As(err, &ce) || ce.Which != "daily" || !strings.Contains(err.Error(), "tomorrow") {
		t.Fatalf("daily cap: %v", err)
	}
	now = now.Add(2 * time.Hour) // the next day, same month
	s := l.Now(context.Background())
	if s.DayUSD != 0 || s.MonthUSD < 1.09 || s.MonthAsked != 1 {
		t.Fatalf("rolled over: %+v", s)
	}
	l.Add(context.Background(), 0.5, true)
	if err := caps.Check(l.Now(context.Background())); !errors.As(err, &ce) || ce.Which != "monthly" {
		t.Fatalf("monthly cap: %v", err)
	}
	// Saved and read back.
	if err := l.Save(context.Background()); err != nil {
		t.Fatal(err)
	}
	l2 := NewLedger(l.backend, func() time.Time { return now }, nil)
	if got := l2.Now(context.Background()); got.MonthUSD != l.Now(context.Background()).MonthUSD {
		t.Fatalf("read back %+v", got)
	}
}

func TestClientStreams(t *testing.T) {
	fake := fakeclaude.New()
	fake.Delay = 0
	var overloaded atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if overloaded.Add(-1) >= 0 {
			w.WriteHeader(529)
			w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`))
			return
		}
		fake.ServeHTTP(w, r)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-test-0123456789" }, Retries: 2, Backoff: time.Millisecond}
	req := Request{Model: DefaultModel, MaxTokens: 100, Messages: []Message{{Role: "user", Content: []Block{{Type: "text", Text: "Tell me about pod web/api-0"}}}}}
	var tools []string
	overloaded.Store(1)
	resp, err := c.Stream(context.Background(), req, func(d Delta) {
		if d.Tool != "" {
			tools = append(tools, d.Tool)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != "tool_use" || len(tools) != 1 || tools[0] != "get_pod" {
		t.Fatalf("response %+v tools %v", resp, tools)
	}
	var in map[string]string
	for _, b := range resp.Content {
		if b.Type == "tool_use" {
			_ = json.Unmarshal(b.Input, &in)
		}
	}
	if in["namespace"] != "web" || in["name"] != "api-0" || resp.Usage.InputTokens == 0 {
		t.Fatalf("tool input %v usage %+v", in, resp.Usage)
	}
	// The thinking the model keeps to itself comes back with the tool
	// result exactly as it was sent: an empty thinking with its signature,
	// and the redacted data.
	if len(resp.Content) != 4 || resp.Content[0].Type != "thinking" || resp.Content[0].Signature == "" || resp.Content[1].Type != "redacted_thinking" || resp.Content[1].Data == "" {
		t.Fatalf("content %+v", resp.Content)
	}
	sent, _ := json.Marshal(resp.Content[:2])
	want := `[{"type":"thinking","thinking":"","signature":"` + resp.Content[0].Signature + `"},{"type":"redacted_thinking","data":"` + resp.Content[1].Data + `"}]`
	if string(sent) != want {
		t.Fatalf("thinking sent back as %s", sent)
	}
	var id string
	for _, b := range resp.Content {
		if b.Type == "tool_use" {
			id = b.ID
		}
	}
	next := req
	next.Messages = append(next.Messages, Message{Role: "assistant", Content: resp.Content}, Message{Role: "user", Content: []Block{{Type: "tool_result", ToolUseID: id, Content: `{"name":"api-0","namespace":"web","phase":"Running"}`}}})
	if resp, err := c.Stream(context.Background(), next, nil); err != nil || resp.StopReason != "end_turn" {
		t.Fatalf("after the tool: %+v %v", resp, err)
	}
	// Without its thinking, the API refuses the turn, as the real one does.
	next.Messages[1].Content = append([]Block{{Type: "thinking", Signature: "x"}}, resp.Content[1:]...)
	if _, err := c.Stream(context.Background(), next, nil); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("a changed thinking block: %v", err)
	}
	// A refused key is an API error, not retried.
	bad := &Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-invalid-0123456789" }, Retries: 2, Backoff: time.Millisecond}
	_, err = bad.Stream(context.Background(), req, nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 401 || !strings.Contains(explain(err), "The Claude API refused the credential") {
		t.Fatalf("bad key: %v", err)
	}
}

// A toolbox for the conversation tests.
type stubTools struct{}

func (stubTools) Defs() []ToolDef {
	return []ToolDef{{Name: "get_pod", Description: "a pod", InputSchema: json.RawMessage(`{"type":"object"}`)}}
}
func (stubTools) Label(name string, _ json.RawMessage) string { return "Read the pod" }
func (stubTools) Run(_ context.Context, name string, in json.RawMessage) ToolResult {
	return ToolResult{Text: `{"status":"CrashLoopBackOff","node":"worker-1","events":[{"reason":"BackOff","message":"Back-off restarting"}]}`, Refs: []Ref{{Kind: "Pod", Namespace: "web", Name: "api-0"}, {Kind: "Node", Name: "worker-1"}}}
}

func TestConversation(t *testing.T) {
	fake := fakeclaude.New()
	fake.Delay = 0
	srv := httptest.NewServer(fake)
	defer srv.Close()
	s := New(Options{Client: &Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-test-0123456789" }}})
	k := Key{Session: "s1", Cluster: "local"}
	c, err := s.Ask(Question{Key: k, Text: "Why is web/api-0 failing?", Cluster: "prod", Tools: stubTools{}})
	if err != nil {
		t.Fatal(err)
	}
	s.Wait()
	v := c.View()
	if len(v.Messages) != 2 || v.Busy {
		t.Fatalf("view %+v", v)
	}
	a := v.Messages[1]
	if a.Status != "done" || !strings.Contains(a.Text, "CrashLoopBackOff") || !strings.Contains(a.Text, "[worker-1](221b://Node/worker-1)") || len(a.Refs) != 2 || a.Steps[0].Status != "done" {
		t.Fatalf("answer %+v", a)
	}
	// The second question carries the first exchange, as the API expects.
	if _, err := s.Ask(Question{Key: k, Text: "And pod web/api-0 again?", Tools: stubTools{}}); err != nil {
		t.Fatal(err)
	}
	s.Wait()
	reqs := fake.Requests()
	var last Request
	_ = json.Unmarshal(reqs[len(reqs)-1], &last)
	if len(last.Messages) != 7 || last.Messages[0].Role != "user" || last.System[0].CacheControl == nil {
		t.Fatalf("history sent: %d messages", len(last.Messages))
	}
	// Stopped part way, the history is repaired and the next answer works.
	if _, err := s.Ask(Question{Key: k, Text: "Answer slowly", Tools: stubTools{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(Question{Key: k, Text: "Again", Tools: stubTools{}}); !errors.Is(err, ErrBusy) {
		t.Fatalf("busy: %v", err)
	}
	time.Sleep(600 * time.Millisecond)
	if !s.Stop(k) {
		t.Fatal("nothing to stop")
	}
	s.Wait()
	v = s.Conversation(k).View()
	if st := v.Messages[len(v.Messages)-1].Status; st != "stopped" {
		t.Fatalf("status %s", st)
	}
	if _, err := s.Ask(Question{Key: k, Text: "Tell me about pod web/api-0", Tools: stubTools{}}); err != nil {
		t.Fatal(err)
	}
	s.Wait()
	v = s.Conversation(k).View()
	if st := v.Messages[len(v.Messages)-1].Status; st != "done" {
		t.Fatalf("after a stop: %s %s", st, v.Messages[len(v.Messages)-1].Error)
	}
	// It shows its last questions only.
	s.opts.MaxQuestions = 2
	if _, err := s.Ask(Question{Key: k, Text: "Is pod web/api-0 ready?", Tools: stubTools{}}); err != nil {
		t.Fatal(err)
	}
	s.Wait()
	v = s.Conversation(k).View()
	if len(v.Messages) != 4 || v.Messages[0].Text != "Tell me about pod web/api-0" || v.Messages[2].Text != "Is pod web/api-0 ready?" {
		t.Fatalf("after the cap: %d messages, first %q", len(v.Messages), v.Messages[0].Text)
	}
	// New chat starts over.
	s.Reset(k)
	if v := s.Conversation(k).View(); len(v.Messages) != 0 {
		t.Fatalf("after reset: %+v", v)
	}
	// An idle conversation, or one of a session that ended, is forgotten.
	s.Sweep(func(string) bool { return false })
	if s.Count() != 0 {
		t.Fatalf("after sweep: %d", s.Count())
	}
}

func TestKeys(t *testing.T) {
	k := NewKeys(nil, "", nil)
	if err := k.Set(context.Background(), "short", "me"); err == nil {
		t.Fatal("a short key was taken")
	}
	if err := k.Set(context.Background(), "sk-ant-a-good-key-0123456789", "me"); err != nil {
		t.Fatal(err)
	}
	if k.Key() != "sk-ant-a-good-key-0123456789" || !k.Info().Set || k.Info().SetBy != "me" {
		t.Fatalf("info %+v", k.Info())
	}
	b, _ := json.Marshal(k.Info())
	if strings.Contains(string(b), "good-key") {
		t.Fatalf("the info carries the key: %s", b)
	}
	fixed := NewKeys(nil, "sk-ant-from-the-chart-0123", nil)
	if err := fixed.Set(context.Background(), "sk-ant-a-good-key-0123456789", "me"); !errors.Is(err, ErrFixed) || fixed.Info().Source != "chart" {
		t.Fatalf("fixed: %v %+v", err, fixed.Info())
	}
}

// The prompt is how Sherlock works, the same for every cluster; then the
// cluster's own platform; then the time. The first two are cached, so a
// question a minute later, or about another cluster of the same console,
// reuses what it can.
func TestThePromptIsCoreClusterAndTime(t *testing.T) {
	now := time.Date(2026, 10, 22, 9, 30, 0, 0, time.UTC)
	rke2 := systemPrompt(Question{Cluster: "local", Platform: "This cluster: \"local\", RKE2, Kubernetes v1.31.14+rke2r1.\n\nRKE2:\n- rke2-server", ViewChanges: true}, now)
	eks := systemPrompt(Question{Cluster: "prod", Platform: "This cluster: \"prod\", Amazon EKS.", ViewChanges: true}, now.Add(time.Minute))
	if len(rke2) != 3 || rke2[0].CacheControl == nil || rke2[1].CacheControl == nil || rke2[2].CacheControl != nil {
		t.Fatalf("blocks: %+v", rke2)
	}
	if rke2[0].Text != eks[0].Text {
		t.Error("the core differs between clusters, so it is not cached across them")
	}
	if !strings.Contains(rke2[1].Text, "rke2-server") || strings.Contains(eks[1].Text, "rke2") {
		t.Errorf("cluster blocks: %q, %q", rke2[1].Text, eks[1].Text)
	}
	if rke2[2].Text != "It is Thursday 22 October 2026, 09:30 UTC." {
		t.Errorf("time: %q", rke2[2].Text)
	}
	for _, s := range []string{"rke2", "RKE2", "EKS", "Debian"} {
		if strings.Contains(rke2[0].Text, s) {
			t.Errorf("the core names %s", s)
		}
	}
	// Without a platform, the cluster's name and version.
	plain := systemPrompt(Question{Cluster: "lab", Version: "v1.34.1"}, now)
	if plain[1].Text != "This cluster: \"lab\", Kubernetes v1.34.1." || strings.Contains(plain[0].Text, "view_* tools") {
		t.Errorf("plain: %q", plain[1].Text)
	}
}

// One custom price leaves the other at the highest listed one, as the
// setting says; neither counts for nothing.
func TestOneCustomPriceLeavesTheOtherAtTheHighest(t *testing.T) {
	dear := dearest()
	for _, tc := range []struct {
		set     Settings
		in, out float64
	}{
		{Settings{Model: "gateway", PriceIn: 3}, 3, dear.Out},
		{Settings{Model: "gateway", PriceOut: 7}, dear.In, 7},
		{Settings{Model: "claude-haiku-5-5", PriceIn: 3}, 3, dear.Out},
		{Settings{Model: "gateway", PriceIn: 3, PriceOut: 7}, 3, 7},
		{Settings{Model: "gateway"}, dear.In, dear.Out},
	} {
		m := tc.set.Price()
		if m.In != tc.in || m.Out != tc.out {
			t.Errorf("%+v: in %v out %v, want %v %v", tc.set, m.In, m.Out, tc.in, tc.out)
		}
		if tc.set.PriceIn > 0 && m.LongAbove != 0 {
			t.Errorf("%+v: a custom price keeps the long-prompt price", tc.set)
		}
	}
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// A console that stops waits for an answer in progress; one that takes
// too long is stopped, and still saves its spend and its audit record
// before Drain returns.
func TestStoppingTheConsoleWaitsForAnswers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		within time.Duration
		status string
	}{
		{"it finishes in time", time.Minute, "done"},
		{"it does not", 100 * time.Millisecond, "stopped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := fakeclaude.New()
			fake.Delay = 0
			srv := httptest.NewServer(fake)
			defer srv.Close()
			buf := &lockedBuf{}
			s := New(Options{Client: &Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-test-0123456789" }}, Audit: audit.New(audit.Options{Out: buf})})
			k := Key{Session: "s1", Cluster: "local"}
			if _, err := s.Ask(Question{Key: k, Text: "Answer slowly", Tools: stubTools{}}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), tc.within)
			defer cancel()
			s.Drain(ctx, 10*time.Second)
			v := s.Conversation(k).View()
			if got := v.Messages[len(v.Messages)-1]; got.Status != tc.status {
				t.Fatalf("status %s, want %s", got.Status, tc.status)
			}
			if !strings.Contains(buf.String(), "sherlock") {
				t.Fatalf("no audit record: %s", buf.String())
			}
		})
	}
}

// The rule that text from the cluster is data holds with view changes on or
// off, and with the administrators' own instructions.
func TestClusterTextIsDataInEveryPrompt(t *testing.T) {
	for name, q := range map[string]Question{
		"view changes on":           {Cluster: "lab", ViewChanges: true},
		"view changes off":          {Cluster: "lab"},
		"their own instructions":    {Cluster: "lab", Instructions: "Answer in French."},
		"instructions that have it": {Cluster: "lab", Instructions: "Answer in French.\n" + clusterTextRule},
	} {
		core, _ := PromptText(q, time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC))
		if n := strings.Count(core, clusterTextRule); n != 1 {
			t.Errorf("%s: the rule is there %d times:\n%s", name, n, core)
		}
	}
}
