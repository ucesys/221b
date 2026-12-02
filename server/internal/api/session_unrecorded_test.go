package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/sessions"
	tb "github.com/ucesys/221b/server/internal/toolbox"
	"github.com/ucesys/221b/server/internal/watson"
)

// owner-29: a session that goes on without its transcript says since when
// and why, in what the sessions list and its pane read; one recorded
// throughout says neither.
func TestASessionSaysItIsNotRecorded(t *testing.T) {
	srv := &Server{opts: Options{Sessions: sessions.New(sessions.Options{Config: tb.Default()})}}
	view := func(ss sessions.Session) map[string]any {
		t.Helper()
		b, err := json.Marshal(srv.sessionViewOf(httptest.NewRequest("GET", "/", nil), ss, sessions.Who{User: "ann"}))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	at := time.Date(2026, 11, 30, 10, 42, 0, 0, time.UTC)
	got := view(sessions.Session{ID: "s1", Recorded: true, Unrecorded: at, UnrecordedWhy: sessions.WhyNotWritten})
	if got["recorded"] != true || got["unrecorded"] != "2026-11-30T10:42:00Z" || got["unrecordedWhy"] != sessions.WhyNotWritten {
		t.Fatalf("unrecorded: %v", got)
	}
	got = view(sessions.Session{ID: "s2", Recorded: true})
	if _, ok := got["unrecorded"]; ok || got["unrecordedWhy"] != nil {
		t.Fatalf("recorded: %v", got)
	}
}

// owner-29: the history says it as well, and the transcript of a part of
// a session is downloaded as incomplete, which the audit log says too.
func TestAnIncompleteTranscriptSaysSo(t *testing.T) {
	cfg := tb.Default()
	cfg.Transcripts, cfg.TranscriptDir = tb.TranscriptsPVC, t.TempDir()
	history := &sessions.MemoryHistory{}
	srv, ops, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Watson = watson.New(watson.Options{Audit: o.Audit, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
		o.Sessions = sessions.New(sessions.Options{Config: cfg, History: history, Audit: o.Audit, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	})
	at := time.Date(2026, 11, 30, 10, 42, 0, 0, time.UTC)
	for id, since := range map[string]time.Time{"part": at, "whole": {}} {
		p := sessions.TranscriptPath(cfg.TranscriptDir, clusters.LocalID, id)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{\"version\":2}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r := sessions.Record{ID: id, Cluster: clusters.LocalID, OwnerUser: "someone", Recorded: true, Unrecorded: since}
		if !since.IsZero() {
			r.UnrecordedWhy = sessions.WhyNotWritten
		}
		history.Add(r)
	}
	for id, name := range map[string]string{"part": `"session-part-incomplete.cast"`, "whole": `"session-whole.cast"`} {
		r, body := send(t, ops, http.MethodGet, srv.URL+"/api/v1/sessions/"+id+"/transcript", "")
		if r.StatusCode != http.StatusOK || !strings.Contains(body, `"version":2`) || !strings.Contains(r.Header.Get("Content-Disposition"), name) {
			t.Errorf("%s: %d %v", id, r.StatusCode, r.Header)
		}
	}
	_, body := send(t, ops, http.MethodGet, srv.URL+"/api/v1/sessions?history=1", "")
	if strings.Count(body, `"unrecorded":"2026-11-30T10:42:00Z"`) != 1 || strings.Count(body, `"unrecordedWhy"`) != 1 {
		t.Errorf("the history: %s", body)
	}
}
