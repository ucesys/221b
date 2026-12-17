package casework

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/jobs"
)

// awayRuns is a runner whose kept runs cannot be read while the database
// is away.
type awayRuns struct {
	Runner
	away bool
}

func (a *awayRuns) FoundRuns(context.Context) ([]jobs.Run, error) {
	if a.away {
		return nil, fmt.Errorf("reading the runs: %w", db.ErrUnavailable)
	}
	return nil, nil
}

// A recount the database's absence stops is said once, not at every tick
// and housekeeping (DB-15), and once when it works again.
func TestARecountWithTheDatabaseAwayIsSaidOnce(t *testing.T) {
	ctx := context.Background()
	w := setup(t)
	var out bytes.Buffer
	w.svc.o.Logger = slog.New(slog.NewTextHandler(&out, nil))
	runs := &awayRuns{Runner: w.svc.o.Jobs, away: true}
	w.svc.o.Jobs = runs
	for range 3 {
		w.svc.Rules().recountOnce(ctx)
		w.svc.Housekeep(ctx)
	}
	if n := strings.Count(out.String(), "could not be counted"); n != 1 {
		t.Errorf("said %d times:\n%s", n, out.String())
	}
	runs.away = false
	w.svc.Rules().recountOnce(ctx)
	if n := strings.Count(out.String(), "is counted again"); n != 1 {
		t.Errorf("working again said %d times:\n%s", n, out.String())
	}
}
