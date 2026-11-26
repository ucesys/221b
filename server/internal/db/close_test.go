package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// A start that fails after the database opened ends at once: Close does
// not wait for the listener, which runs on the start's context and holds a
// direct connection until that ends (db#9). Before, Close blocked in the
// direct pool's Close until the startup probe killed the console, about
// 7.5 minutes later, with the start's error not printed.
func TestCloseDoesNotWaitForTheListener(t *testing.T) {
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	// The listener's context, ended only after the test (so a Close that
	// waits for it fails the test rather than hanging it).
	lctx, lcancel := context.WithCancel(context.Background())
	t.Cleanup(lcancel)
	listening := make(chan struct{}, 1)
	d.Subscribe("anything", func() {
		select {
		case listening <- struct{}{}:
		default:
		}
	})
	go d.Listen(lctx)
	go d.Watch(lctx, time.Hour)
	select {
	case <-listening:
	case <-time.After(10 * time.Second):
		t.Fatal("the listener did not start")
	}
	closed := make(chan struct{})
	go func() {
		d.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close waits for the listener, whose context has not ended")
	}
}
