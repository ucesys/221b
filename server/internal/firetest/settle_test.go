package firetest_test

import (
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/planned"
)

// A cluster's cache is what Finder reads for the outcomes still there.
var _ firetest.Cache = (*kube.Cluster)(nil)

// The backtest's settle time, after a change of the past, is the watch's
// (planned.Settle), and its grouping the watch's two minutes.
func TestTheBacktestSettlesAsTheWatch(t *testing.T) {
	if firetest.SettleTime() != planned.Settle {
		t.Fatalf("the backtest settles %s after a change, the watch %s", firetest.SettleTime(), planned.Settle)
	}
	if firetest.GroupWithin != 2*time.Minute {
		t.Fatalf("grouping within %s", firetest.GroupWithin)
	}
}
