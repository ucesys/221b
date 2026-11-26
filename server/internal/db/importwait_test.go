package db_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// Two replicas that start together never take a copy under way for one
// made (db#7): the second waits for the first, and says "copied before"
// only once the first has committed it. Before, it got the same answer at
// once, and copied what hangs from the record set against rows not
// committed yet: the waiting changes' conversations were recorded as
// copied with nothing copied, and lost.
func TestACopyUnderWayIsWaitedFor(t *testing.T) {
	cfg := dbtest.Config(t)
	a := dbtest.OpenConfig(t, cfg)
	if _, err := a.Migrate(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	b := dbtest.OpenConfig(t, cfg)
	ctx := ctxT(t)
	inside, finish := make(chan struct{}), make(chan struct{})
	var once sync.Once
	end := func() { once.Do(func() { close(finish) }) }
	// A test that fails lets the first copy end, so the handles close.
	t.Cleanup(end)
	firstDone := make(chan error, 1)
	go func() {
		_, err := a.ImportOnce(ctx, "cards.json", "configmap", func(ctx context.Context, tx pgx.Tx) (int, error) {
			close(inside)
			<-finish
			return 3, nil
		})
		firstDone <- err
	}()
	<-inside
	answered := make(chan bool, 1)
	go func() {
		ran, err := b.ImportOnce(ctx, "cards.json", "configmap", func(ctx context.Context, tx pgx.Tx) (int, error) {
			t.Error("the second replica copied too")
			return 0, nil
		})
		if err != nil {
			t.Errorf("the second replica: %v", err)
		}
		answered <- ran
	}()
	select {
	case <-answered:
		t.Fatal("the second replica answered while the first was copying")
	case <-time.After(time.Second):
	}
	end()
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	select {
	case ran := <-answered:
		if ran {
			t.Error("the second replica says it copied")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the second replica still waits after the first copied")
	}
	// A wait that runs out of time is an error, never "copied before".
	inside2, finish2 := make(chan struct{}), make(chan struct{})
	var once2 sync.Once
	end2 := func() { once2.Do(func() { close(finish2) }) }
	t.Cleanup(end2)
	go func() {
		_, _ = a.ImportOnce(ctx, "cards-chat.json", "configmap", func(ctx context.Context, tx pgx.Tx) (int, error) {
			close(inside2)
			<-finish2
			return 1, nil
		})
	}()
	<-inside2
	short, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if ran, err := b.ImportOnce(short, "cards-chat.json", "configmap", func(ctx context.Context, tx pgx.Tx) (int, error) { return 0, nil }); err == nil {
		t.Errorf("a wait that ran out of time answered ran=%v and no error", ran)
	}
	end2()
}
