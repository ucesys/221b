package live_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/sim"
)

// A large cluster's rows are built several at once from the cache its
// watches fill (each): for the race detector, with the real cache, every
// view open, and changes coming in all the while (check-23).
func TestALargeClustersRowsAreBuiltWhileItChanges(t *testing.T) {
	srv := httptest.NewServer(sim.New(sim.Options{Nodes: 1100, Pods: 2500, Seed: 7, Metrics: true, Problems: true}))
	t.Cleanup(srv.Close)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	cl, err := kube.New(&rest.Config{Host: srv.URL}, kube.Options{Name: "sim", Mode: kube.ModeURL, HealthInterval: time.Second, SecretsRead: true, Logger: quiet})
	if err != nil {
		t.Fatal(err)
	}
	s := live.New(cl, live.Options{Logger: quiet, Recompute: time.Nanosecond})
	cl.OnChange(s.Notify)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go cl.Run(ctx)
	for deadline := time.Now().Add(60 * time.Second); !cl.Info().Complete; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the cluster was not listed in a minute")
		}
	}
	for _, views := range [][]string{
		{live.ViewNodes, live.ViewPods, live.ViewNamespaces, live.ViewServices},
		{live.ViewFleets, live.ViewAccess, live.ViewAlerts, live.ViewHelm, live.ViewStorage},
	} {
		sub, _, err := s.Subscribe(views, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Unsubscribe(sub)
	}
	for i := range 3 {
		changed := make(chan error, 1)
		go func() {
			resp, err := http.Post(fmt.Sprintf("%s/sim/churn?pods=%d", srv.URL, 200+i), "", nil)
			if err == nil {
				resp.Body.Close()
			}
			changed <- err
		}()
		s.Refresh(ctx) // every row of every view, as nothing is new enough
		if err := <-changed; err != nil {
			t.Fatal(err)
		}
	}
	stats, _, _ := s.Stats()
	var got []string
	for _, v := range stats {
		if v.Name == live.ViewNodes && v.Rows != 1100 || v.Name == live.ViewPods && v.Rows < 2500 {
			t.Errorf("%s has %d rows", v.Name, v.Rows)
		}
		got = append(got, v.Name)
	}
	if !strings.Contains(strings.Join(got, " "), "nodes") {
		t.Errorf("views %v", got)
	}
}
