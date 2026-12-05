package firetest

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// Bind is the Querier of a cluster's client bound to a scoper: every query
// asked through it is narrowed by s and bounded by c's limits, as any other
// (MX-06, MX-07). The console's own work binds the scoper of
// promscope.Grant{All: true, Nodes: true, Volumes: true} on the cluster's
// store; nothing else should be bound here.
func Bind(c *metrics.Client, s metrics.Scoper) Querier { return bound{c: c, s: s} }

type bound struct {
	c *metrics.Client
	s metrics.Scoper
}

func (b bound) Query(ctx context.Context, query string, at time.Time) (metrics.Result, error) {
	return b.c.Query(ctx, b.s, query, at)
}

func (b bound) QueryRange(ctx context.Context, query string, r metrics.Range) (metrics.Result, error) {
	return b.c.QueryRange(ctx, b.s, query, r)
}
