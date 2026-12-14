package sherlock

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// scriptedRound is one reply of a scripted model: its text, then its tool
// calls, all in one round.
type scriptedRound struct {
	text  string
	tools []string
}

// scriptedModel answers each request with the next of its rounds, streamed
// as the Messages API streams them; past the last it repeats the last.
func scriptedModel(t *testing.T, rounds ...scriptedRound) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	n := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		k := n
		if n < len(rounds)-1 {
			n++
		}
		mu.Unlock()
		rd := rounds[k]
		w.Header().Set("Content-Type", "text/event-stream")
		ev := func(v map[string]any) {
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", v["type"], b)
		}
		ev(map[string]any{"type": "message_start", "message": map[string]any{"usage": map[string]any{"input_tokens": 10}}})
		i := 0
		if rd.text != "" {
			ev(map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "text", "text": ""}})
			ev(map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "text_delta", "text": rd.text}})
			ev(map[string]any{"type": "content_block_stop", "index": i})
			i++
		}
		for j, name := range rd.tools {
			ev(map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d_%d", k, j), "name": name, "input": map[string]any{}}})
			ev(map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "input_json_delta", "partial_json": "{}"}})
			ev(map[string]any{"type": "content_block_stop", "index": i})
			i++
		}
		stop := "end_turn"
		if len(rd.tools) > 0 {
			stop = "tool_use"
		}
		ev(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{"output_tokens": 5}})
		ev(map[string]any{"type": "message_stop"})
	}))
}

// The answer written in a round that also changes the view stays the
// answer, though the round reads the cluster too (MX-15's run of
// December 14, 2026): the model wrote the pod's metrics, then in the same
// round read once more and opened the Pods tab; with no console window it
// said only that, as a correction. The answer was that line alone.
func TestTheAnswerBeforeAViewChangeIsKeptThoughTheRoundAlsoReads(t *testing.T) {
	answer := "analytics/executor-3 exposes fabric_connection_drops_total, a counter of the connections to peer executors dropped on the fabric network, and up. I've opened the Pods tab on it."
	correction := "Correction: I couldn't open the Pods tab because no console window is open."
	srv := scriptedModel(t,
		scriptedRound{tools: []string{"get_pod"}},
		scriptedRound{text: answer, tools: []string{"get_pod", "view_open", "view_search"}},
		scriptedRound{text: correction},
	)
	defer srv.Close()
	s := New(Options{Client: &Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-test-0123456789" }}})
	k := Key{Session: "s1", Cluster: "local"}
	if _, err := s.Ask(Question{Key: k, Text: "Which metrics does analytics/executor-3 expose?", Cluster: "local", Tools: stubTools{}, ViewChanges: true}); err != nil {
		t.Fatal(err)
	}
	s.Wait()
	m := s.Conversation(k).View().Messages
	got := m[len(m)-1]
	if got.Status != "done" || !strings.HasPrefix(got.Text, answer) || !strings.Contains(got.Text, correction) {
		t.Fatalf("the answer is %q (note %q)", got.Text, got.Note)
	}
}

// Text before a round that reads and changes nothing of the view is still
// a note, never the answer.
func TestTextBeforeReadsAndAViewReadIsNotTheLead(t *testing.T) {
	note := "Let me read the pod and what the person has on screen, then the node it runs on."
	srv := scriptedModel(t,
		scriptedRound{text: note, tools: []string{"get_pod", "view_state"}},
		scriptedRound{text: "Fine."},
	)
	defer srv.Close()
	s := New(Options{Client: &Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-test-0123456789" }}})
	k := Key{Session: "s1", Cluster: "local"}
	if _, err := s.Ask(Question{Key: k, Text: "Is executor-3 well?", Cluster: "local", Tools: stubTools{}, ViewChanges: true}); err != nil {
		t.Fatal(err)
	}
	s.Wait()
	m := s.Conversation(k).View().Messages
	if got := m[len(m)-1]; got.Text != "Fine." {
		t.Fatalf("the answer is %q", got.Text)
	}
}
