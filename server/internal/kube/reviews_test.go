package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

// reviewServer answers access reviews by their namespace (odd ones are
// allowed) and records each question it was asked; it answers /version too.
func reviewServer(t *testing.T) (*httptest.Server, func() map[string]int) {
	t.Helper()
	var mu sync.Mutex
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.HasSuffix(r.URL.Path, "/subjectaccessreviews") {
			fmt.Fprint(w, `{"major":"1","minor":"34","gitVersion":"v1.34.0"}`)
			return
		}
		var rev authzv1.SubjectAccessReview
		if err := json.NewDecoder(r.Body).Decode(&rev); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a := rev.Spec.ResourceAttributes
		mu.Lock()
		asked[rev.Spec.User+" "+a.Verb+" "+a.Resource+" "+a.Namespace]++
		mu.Unlock()
		rev.TypeMeta = metav1.TypeMeta{Kind: "SubjectAccessReview", APIVersion: "authorization.k8s.io/v1"}
		rev.Status.Allowed = strings.HasSuffix(a.Namespace, "1")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(&rev)
	}))
	t.Cleanup(srv.Close)
	return srv, func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		out := make(map[string]int, len(asked))
		for k, n := range asked {
			out[k] = n
		}
		return out
	}
}

// askReviews asks one review for each of n namespaces, 16 at a time as a
// page does, and fails the test for an answer that is not Kubernetes' own.
func askReviews(t *testing.T, c *Cluster, p Person, n int) {
	t.Helper()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for i := range n {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			ns := fmt.Sprintf("ns-%d", i)
			ok, err := c.CanI(context.Background(), p, "list", "", "pods", ns)
			if err != nil {
				t.Errorf("%s: %v", ns, err)
			} else if ok != strings.HasSuffix(ns, "1") {
				t.Errorf("%s: %v, not what Kubernetes answered", ns, ok)
			}
		}()
	}
	wg.Wait()
}

// A page's access reviews do not wait for the limit the console's other
// reads share, and those do not wait behind them (check-22). The same
// 600 questions took over 10 seconds in that limit (50 a second after the
// first 100). Each one is still asked, for each person, every time.
func TestReviewsDoNotWaitForTheSharedLimit(t *testing.T) {
	srv, asked := reviewServer(t)
	// As clusters.RestConfig makes it.
	c, err := New(&rest.Config{Host: srv.URL, QPS: 50, Burst: 100}, Options{Name: "t", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	const n = 300
	start := time.Now()
	askReviews(t, c, Person{User: "ana"}, n)
	askReviews(t, c, Person{User: "ben"}, n)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("600 reviews took %s: they wait for the limit of the console's other reads", took)
	}
	got := asked()
	if len(got) != 2*n {
		t.Errorf("%d different questions asked, want each of the %d", len(got), 2*n)
	}
	// Asked again, every one is asked again: nothing here keeps an answer.
	askReviews(t, c, Person{User: "ana"}, n)
	for q, times := range asked() {
		want := 1
		if strings.HasPrefix(q, "ana ") {
			want = 2
		}
		if times != want {
			t.Errorf("%q was asked %d times, want %d", q, times, want)
		}
	}
	// The reviews took nothing from the limit of the reads: with it spent,
	// a read would wait about two seconds for each hundred of them.
	start = time.Now()
	for range 50 {
		if err := c.rest.Get().AbsPath("/version").Do(context.Background()).Error(); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("50 reads after the reviews took %s: they waited behind them", took)
	}
}
