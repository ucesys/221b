package sherlock

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// An API that stops sending ends the answer, before it began or within it;
// one that sends something all the while may take many times as long.
func TestAnAnswerEndsWhenNothingIsSent(t *testing.T) {
	const quiet = 400 * time.Millisecond
	for what, c := range map[string]struct {
		begins bool
		events int
		stops  bool
	}{
		"nothing at all":       {false, 0, true},
		"stops within":         {true, 2, true},
		"slow, but never ends": {true, 12, false},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			over := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ev := func(name, data string) {
					fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
					w.(http.Flusher).Flush()
				}
				if c.begins {
					w.Header().Set("Content-Type", "text/event-stream")
					ev("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":1}}}`)
					ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
				}
				for range c.events {
					ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"a"}}`)
					time.Sleep(quiet / 4)
				}
				if c.stops {
					select {
					case <-over:
					case <-r.Context().Done():
					}
					return
				}
				ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`)
				ev("message_stop", `{"type":"message_stop"}`)
			}))
			defer srv.Close()
			defer close(over)
			cl := &Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-test-key-0123456789" }, Quiet: quiet}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			resp, err := cl.Stream(ctx, Request{Model: "claude-opus-5-5", MaxTokens: 10, Messages: []Message{{Role: "user", Content: []Block{{Type: "text", Text: "hi"}}}}}, nil)
			if c.stops && (err == nil || !strings.Contains(err.Error(), "sent nothing for 400ms")) {
				t.Errorf("it ends with %v", err)
			}
			if !c.stops && (err != nil || resp.Content[0].Text != strings.Repeat("a", c.events)) {
				t.Errorf("it ends with %+v (%v)", resp, err)
			}
		})
	}
	if d := NewHTTPClient().Timeout; d < 30*time.Minute {
		t.Errorf("a long answer is cut after %s, however it streams", d)
	}
}
