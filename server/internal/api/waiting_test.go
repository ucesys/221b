package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/cards"
)

// waitWorld is a feed of two sources the test changes.
type waitWorld struct {
	mu    sync.Mutex
	ids   map[string]string
	fails map[string]bool
	reads map[string]int
	moved chan string
}

func (w *waitWorld) set(name, ids string, fails bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ids[name], w.fails[name] = ids, fails
}

func (w *waitWorld) count(name string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reads[name]
}

func (w *waitWorld) feed() *waitFeed {
	f := &waitFeed{settle: 5 * time.Millisecond, log: quietLog(), subs: map[chan struct{}]struct{}{},
		moved: func() (<-chan string, func()) { return w.moved, func() {} }}
	for name, topic := range map[string]string{"cards": "doc/cards", "commands": ""} {
		f.sources = append(f.sources, waitSource{name: name, topic: topic, read: func(context.Context) ([]string, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.reads[name]++
			if w.fails[name] {
				return nil, errors.New("away")
			}
			return strings.Fields(w.ids[name]), nil
		}})
	}
	return f
}

func told(ch <-chan struct{}, within time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(within):
		return false
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

// The pages are told when what waits changes, and not when a notice comes
// of something else; nothing is read while no page listens.
func TestPagesAreToldWhatWaitsChangedIN13(t *testing.T) {
	w := &waitWorld{ids: map[string]string{"cards": "PC-1"}, fails: map[string]bool{}, reads: map[string]int{}, moved: make(chan string, 8)}
	f := w.feed()
	f.noticed("cards")
	time.Sleep(30 * time.Millisecond)
	if n := w.count("cards"); n != 0 {
		t.Fatalf("read %d times with no page open", n)
	}
	a, b := f.subscribe(), f.subscribe()
	eventually(t, "the first look", func() bool { return w.count("cards") == 1 && w.count("commands") == 1 })
	f.noticed("cards")
	eventually(t, "a look after a notice", func() bool { return w.count("cards") == 2 })
	if told(a, 50*time.Millisecond) {
		t.Fatal("told of a notice that changed nothing")
	}
	w.set("cards", "PC-1 PC-2", false)
	f.noticed("cards")
	if !told(a, 5*time.Second) || !told(b, 5*time.Second) {
		t.Fatal("not told of a new card")
	}
	// A command, which no notice tells of; the cards are left alone.
	cards := w.count("cards")
	w.set("commands", "w1", false)
	w.moved <- "w1"
	if !told(a, 5*time.Second) || !told(b, 5*time.Second) {
		t.Fatal("not told of a command")
	}
	if n := w.count("cards"); n != cards {
		t.Fatalf("the cards were read %d times for a command", n-cards)
	}
	// One that could not be read is told once it can be.
	w.set("cards", "PC-2", true)
	f.noticed("cards")
	eventually(t, "a failed look", func() bool { return w.count("cards") > cards })
	if told(a, 50*time.Millisecond) {
		t.Fatal("told of a look that failed")
	}
	w.set("cards", "PC-2", false)
	w.moved <- "w1"
	if !told(a, 5*time.Second) {
		t.Fatal("not told once it could be read again")
	}
	f.unsubscribe(a)
	f.unsubscribe(b)
	f.mu.Lock()
	running := f.stop != nil
	f.mu.Unlock()
	if running {
		t.Fatal("it still looks with no page open")
	}
	// Opened again, it is told again: nothing of the time before is left.
	c := f.subscribe()
	defer f.unsubscribe(c)
	n := w.count("cards")
	eventually(t, "the first look of a page opened again", func() bool { return w.count("cards") > n })
	w.set("cards", "PC-9", false)
	f.noticed("cards")
	if !told(c, 5*time.Second) {
		t.Fatal("a page opened again was not told")
	}
}

// Someone who may approve hears of a new proposed change on the stream
// their page holds; someone who may not hears nothing.
func TestTheLiveStreamSaysThatSomethingWaitsIN13(t *testing.T) {
	srv, st, _, _ := cardsSetup(t)
	stream := func(user string) *bufio.Reader {
		c := signIn(t, srv, user)
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/events?views=", nil)
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		r := bufio.NewReader(resp.Body)
		for {
			if ev, _ := readEvent(t, r); ev == "snapshot" {
				return r
			}
		}
	}
	adam, vera := stream("adam"), stream("vera")
	hears := func(r *bufio.Reader) <-chan struct{} {
		ch := make(chan struct{}, 1)
		go func() {
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if line == "event: waiting\n" {
					ch <- struct{}{}
					return
				}
			}
		}()
		return ch
	}
	a, v := hears(adam), hears(vera)
	// The first look may come after the first card, which is then nothing
	// new: another card follows until one is told.
	heard := false
	for i := 0; i < 5 && !heard; i++ {
		p := agentProposal("dev-1", cards.KindKubectl)
		p.Actions[0].Args["command"] = fmt.Sprintf("kubectl rollout restart deployment web-%d -n shop", i)
		if _, err := st.Propose(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		heard = told(a, waitEvery+2*time.Second)
	}
	if !heard {
		t.Fatal("who may approve was not told")
	}
	if told(v, waitEvery) {
		t.Fatal("a Viewer was told")
	}
}
