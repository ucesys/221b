package api

import (
	"context"
	"net/http"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// The states of a part of Home: read, not part of the console or not set
// up (off), or not read (failed).
const (
	homeReady  = "ready"
	homeOff    = "off"
	homeFailed = "failed"
)

// homeSpend is today's spend: the agents' for a SuperAdmin, who sees it on
// Administration › AI › Limits, and the jobs' for who sees AIOps › Jobs.
type homeSpend struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
	// Day is the day counted, in UTC, as the ledger counts it.
	Day     string   `json:"day"`
	AIUSD   *float64 `json:"aiUSD,omitempty"`
	AIAsked int      `json:"aiAsked,omitempty"`
	JobsUSD *float64 `json:"jobsUSD,omitempty"`
	// Jobs is how many jobs spent anything today.
	Jobs int `json:"jobs,omitempty"`
}

// homeSpend is today's spend, as far as the person sees it: the agents'
// for a SuperAdmin, the jobs' for who sees AIOps › Jobs; nil for whoever
// sees neither.
func (s *Server) homeSpend(r *http.Request) *homeSpend {
	ctx := r.Context()
	out := &homeSpend{State: homeReady, Day: s.opts.Now().UTC().Format(time.DateOnly)}
	seesAI := s.opts.AI != nil && s.isSuperAdmin(r)
	seesJobs := false
	if s.opts.Jobs != nil {
		if c, ok := s.jobsCaller(r); ok {
			seesJobs = s.opts.Jobs.MayRead(ctx, c)
		}
	}
	if !seesAI && !seesJobs {
		if s.opts.AI == nil && s.opts.Jobs == nil && s.isSuperAdmin(r) {
			return &homeSpend{State: homeOff, Day: out.Day, Message: "No AI provider is part of this console, so nothing is spent."}
		}
		return nil
	}
	if seesAI {
		if sp, ok := s.opts.AI.Spend(ctx); ok {
			usd := sp.DayUSD
			if sp.Day != out.Day {
				usd = 0
			} else {
				out.AIAsked = sp.DayAsked
			}
			out.AIUSD = &usd
		}
	}
	if seesJobs {
		usd, n, err := s.opts.Jobs.SpentToday(ctx)
		if err != nil {
			out.Message = "What the jobs spent cannot be read: " + err.Error()
		} else {
			out.JobsUSD, out.Jobs = &usd, n
		}
	}
	if out.AIUSD == nil && out.JobsUSD == nil {
		if out.Message == "" {
			out.State, out.Message = homeOff, "No AI provider is set up, so nothing is spent."
		} else {
			out.State = homeFailed
		}
	}
	return out
}

// noMetrics says why nothing watches for anomalies: the console reads no
// metrics, or no cluster has a metrics source; "" when one has.
func (s *Server) noMetrics(ctx context.Context, ids []string) string {
	m := s.opts.Metrics
	switch {
	case m == nil:
		return "This console reads no metrics, so nothing watches for anomalies."
	case !m.Enabled():
		return "Metrics are off, so nothing watches for anomalies: " + metrics.ErrDisabled.Error() + "."
	}
	for _, id := range ids {
		if src, _, err := m.Effective(ctx, id); err != nil || src.Kind != metrics.KindNone && src.Kind != "" {
			return ""
		}
	}
	return "No cluster has a metrics source yet, so nothing watches for anomalies: set one on Administration › Observability."
}
