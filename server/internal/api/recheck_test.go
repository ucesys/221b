package api

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
)

// A stream goes on sending rows while the person's access is asked again:
// at 15,000 nodes the questions took up to 15 seconds, and the rows that
// changed meanwhile came late.
func TestAStreamSendsRowsWhileAccessIsAskedAgain(t *testing.T) {
	var slowly atomic.Bool
	srv, viewer, _, _, local, store := multiSetupWith(t, "viewer@corp.example", map[string]bool{})
	local.canI = func(string) error {
		if slowly.Load() {
			time.Sleep(3 * time.Second)
		}
		return nil
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/events?views=pods", nil)
	res, err := viewer.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	type event struct{ name, data string }
	got := make(chan event, 64)
	go func() {
		defer close(got)
		name := ""
		for br := bufio.NewReader(res.Body); ; {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			if n, ok := strings.CutPrefix(line, "event: "); ok {
				name = strings.TrimSpace(n)
			} else if d, ok := strings.CutPrefix(line, "data: "); ok {
				got <- event{name, d}
			}
		}
	}()
	select {
	case e := <-got:
		if e.name != "snapshot" || !strings.Contains(e.data, "web/shop") {
			t.Fatalf("first: %s %.200s", e.name, e.data)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no snapshot came")
	}
	// Kubernetes is slow to answer; the answers run out (400 ms) and are
	// asked again while a pod moves.
	slowly.Store(true)
	time.Sleep(700 * time.Millisecond)
	local.Put(samplePod("web", "shop", "n2"))
	moved := time.Now()
	store.Notify(kube.Change{Views: map[string][]string{live.ViewPods: {"web/shop"}}})
	store.Process()
	for {
		select {
		case e, ok := <-got:
			if !ok {
				t.Fatal("the stream ended")
			}
			if e.name == "access" && !strings.Contains(e.data, `"error":""`) {
				t.Fatalf("a slow question was told as a failure: %s", e.data)
			}
			if strings.Contains(e.data, "web/shop") && strings.Contains(e.data, `"n2"`) {
				if d := time.Since(moved); d > 1500*time.Millisecond {
					t.Fatalf("the move came %v late, after the questions", d)
				}
				return
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the move never came")
		}
	}
}

// A page opened when the person's answers are past half their age asks
// again at once, not a period later: a page opened just after another of
// theirs closed had little time left to ask before the answers ran out.
func TestAPageOpenedWithAgingAnswersAsksAgainAtOnce(t *testing.T) {
	var asked atomic.Int64
	srv, viewer, _, _, local, _ := multiSetupWith(t, "viewer@corp.example", map[string]bool{}, func(o *Options) { o.AccessRecheck = time.Hour })
	local.canI = func(string) error {
		asked.Add(1)
		return nil
	}
	open := func() func() {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/events?views=pods", nil)
		res, err := viewer.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		br := bufio.NewReader(res.Body)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				t.Fatal("no snapshot came")
			}
			if strings.HasPrefix(line, "event: snapshot") {
				break
			}
		}
		return func() { cancel(); res.Body.Close() }
	}
	open()()
	if asked.Load() == 0 {
		t.Fatal("the first page asked nothing")
	}
	// Past half their age (400 ms), not past it.
	time.Sleep(250 * time.Millisecond)
	before := asked.Load()
	done := open()
	defer done()
	for deadline := time.Now().Add(time.Second); asked.Load() == before; {
		if time.Now().After(deadline) {
			t.Fatal("the page waited a period to ask again")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
