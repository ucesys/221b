package sim

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// A sink for the notification channels' messages (Phase 14 M2, MX-22): a
// webhook channel's address may be http://<simulator>/sim/webhook/<name>,
// and a test reads what the console told it.
//
//	POST /sim/webhook/{name}   keeps the body and answers 200, or the
//	                           status ?answer= names (a channel that refuses)
//	GET  /sim/webhook/{name}   {"messages": [...]}: what it kept, oldest
//	                           first, each with when, its content type, the
//	                           body as text and, when it is JSON, as JSON

// webhookMessage is one message a sink kept.
type webhookMessage struct {
	At          time.Time       `json:"at"`
	ContentType string          `json:"contentType"`
	Body        string          `json:"body"`
	JSON        json.RawMessage `json:"json,omitempty"`
}

// What a sink keeps: the newest messages of each name, each cut to its
// first bytes.
const (
	webhookKeep  = 100
	webhookBytes = 64 << 10
)

func webhookRoutes(m *http.ServeMux) {
	var mu sync.Mutex
	kept := map[string][]webhookMessage{}
	m.HandleFunc("POST /sim/webhook/{name}", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, webhookBytes))
		msg := webhookMessage{At: time.Now().UTC(), ContentType: r.Header.Get("Content-Type"), Body: string(b)}
		if json.Valid(b) {
			msg.JSON = json.RawMessage(b)
		}
		name := r.PathValue("name")
		mu.Lock()
		list := append(kept[name], msg)
		if len(list) > webhookKeep {
			list = list[len(list)-webhookKeep:]
		}
		kept[name] = list
		mu.Unlock()
		code := http.StatusOK
		if a, err := strconv.Atoi(r.URL.Query().Get("answer")); err == nil && a >= 200 && a <= 599 {
			code = a
		}
		w.WriteHeader(code)
	})
	m.HandleFunc("GET /sim/webhook/{name}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		list := append([]webhookMessage{}, kept[r.PathValue("name")]...)
		mu.Unlock()
		writeJSON(w, map[string]any{"messages": list})
	})
}
