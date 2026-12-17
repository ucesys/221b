package signatures

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
)

// awayStore is a store whose backtests cannot be started: the database is
// away.
type awayStore struct{ *Memory }

func (awayStore) StartBacktest(context.Context, Backtest) (Backtest, error) {
	return Backtest{}, fmt.Errorf("starting a backtest: %w", db.ErrUnavailable)
}

// The built-ins' backtests that the database's absence stops are said in
// one line, not one for each signature and cluster: in the cluster test of
// an outage they were three of its lines, and the outage's lines are
// counted (cmd/221b's TestTheLogSaysAnOutageOnce).
func TestTheBuiltinsNotBacktestedWithTheDatabaseAwayAreSaidOnce(t *testing.T) {
	ctx := context.Background()
	st := NewMemory()
	made := New(Options{Store: st, Now: func() time.Time { return t0 }})
	if err := made.EnsureBuiltin(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := st.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var checks []string
	for _, e := range list {
		checks = append(checks, e.Signature.Check)
	}
	var out bytes.Buffer
	bind := func(*metrics.Client, metrics.Scoper) firetest.Querier { return nopQuerier{} }
	outcomes := func(firetest.Querier, time.Duration) firetest.Outcomes { return noOutcomes{} }
	fake := &fakeBacktest{}
	svc := New(Options{Store: awayStore{st}, Now: func() time.Time { return t0 }, Backtest: fake.run, Bind: bind, Outcomes: outcomes,
		Logger: slog.New(slog.NewTextHandler(&out, nil))})
	svc.reach = func(context.Context, string) (Reach, error) {
		return Reach{Scrape: 30 * time.Second, Keeps: 3 * 24 * time.Hour}, nil
	}
	svc.backtestBuiltins(ctx, checks, []string{"c1", "c2"})
	if n := strings.Count(out.String(), "\n"); n != 1 || !strings.Contains(out.String(), "built-in signatures were not backtested") || !strings.Contains(out.String(), fmt.Sprintf("count=%d", 2*len(checks))) {
		t.Errorf("%d lines for %d signatures on 2 clusters:\n%s", n, len(checks), out.String())
	}
}
