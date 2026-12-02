package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
)

// timedDir says how long each sync was given.
type timedDir struct {
	auth.Directory
	given chan time.Duration
}

func (d timedDir) Members(ctx context.Context, _ []string) ([]auth.Person, error) {
	end, _ := ctx.Deadline()
	d.given <- time.Until(end)
	return nil, nil
}

// A directory sync is given the option's time limit, read again at each
// sync, and five minutes where nothing says otherwise (owner-39; two
// before, which a large directory ran out of).
func TestADirectorySyncIsGivenItsTimeLimit(t *testing.T) {
	near := func(got, want time.Duration) bool { return got <= want && got > want-30*time.Second }
	given := make(chan time.Duration, 1)
	e, _ := ldapEnvWith(t, func(c *auth.Config) { c.Directory = timedDir{c.Directory, given} })
	e.svc.SyncDirectoryAsync()
	if got := <-given; !near(got, 5*time.Minute) {
		t.Errorf("by default a sync is given %s, want 5 minutes", got)
	}
	minutes := 12
	e, _ = ldapEnvWith(t, func(c *auth.Config) {
		c.Directory = timedDir{c.Directory, given}
		c.SyncTimeout = func(context.Context) time.Duration { return time.Duration(minutes) * time.Minute }
	})
	e.svc.SyncDirectoryAsync()
	if got := <-given; !near(got, 12*time.Minute) {
		t.Errorf("with the limit at 12 minutes a sync is given %s", got)
	}
	// The next sync takes a change: nothing is restarted.
	minutes = 30
	next := func() time.Duration {
		for range 200 {
			e.svc.SyncDirectoryAsync()
			select {
			case got := <-given:
				return got
			case <-time.After(10 * time.Millisecond):
			}
		}
		t.Fatal("no other sync ran")
		return 0
	}
	if got := next(); !near(got, 30*time.Minute) {
		t.Errorf("after a change to 30 minutes the next sync is given %s", got)
	}
}
