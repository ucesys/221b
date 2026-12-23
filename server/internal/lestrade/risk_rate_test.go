package lestrade

import "github.com/ucesys/221b/server/internal/stats"

// rate is RateRisk at t0, as the risk's tests ask it.
func rate(f stats.Finding, p *stats.Profile, h Harm, th stats.Thresholds) Risk {
	return RateRisk(f, p, h, th, t0)
}
