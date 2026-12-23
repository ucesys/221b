package sherlock

import (
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/fakeclaude"
)

// A conversation read (as the browser polls it) or swept while its answer
// finishes is safe: the time it was last used is written under the
// conversation's own lock on every path. Run with -race, as make test-go
// does; before the fix the answer's end wrote it under the conversation's
// lock and Conversation under the service's alone.
func TestAConversationReadWhileItsAnswerEnds(t *testing.T) {
	fake := fakeclaude.New()
	fake.Delay = 0
	srv := httptest.NewServer(fake)
	defer srv.Close()
	s := New(Options{Client: &Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-test-0123456789" }}, Idle: time.Hour})
	k := Key{Session: "s1", Cluster: "local"}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				s.Conversation(k)
				s.Sweep(nil)
			}
		}
	}()
	for i := 0; i < 5; i++ {
		if _, err := s.Ask(Question{Key: k, Text: "Why is web/api-0 failing?", Cluster: "prod", Tools: stubTools{}}); err != nil {
			close(stop)
			wg.Wait()
			t.Fatal(err)
		}
		s.Wait()
	}
	close(stop)
	wg.Wait()
	if v := s.Conversation(k).View(); len(v.Messages) != 10 || v.Busy {
		t.Fatalf("after five answers: %d messages, busy %v", len(v.Messages), v.Busy)
	}
}
