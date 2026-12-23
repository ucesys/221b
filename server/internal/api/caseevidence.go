package api

import (
	"encoding/json"
	"net/http"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/metrics"
)

// --- A case's evidence snapshot (Phase 14 M3, MX-28) ---
//
//	GET /api/v1/aiops/cases/{id}/evidence
//
// The charts a case keeps of the series that explain it, which it shows
// after the store has forgotten the data: for whoever may read the case,
// each line filtered to what the reader may see of the chart's cluster
// now, through their own scoper, as the drawers' charts are; a line left
// out is said on its chart. It asks no store and changes nothing.

func (s *Server) caseEvidenceRoutes() {
	s.handle("GET "+casework.Prefix+"/{id}/evidence", "case-evidence", s.getCaseEvidence)
}

// caseEvidenceView is the answer.
type caseEvidenceView struct {
	Charts []casework.EvidenceView `json:"charts"`
}

func (s *Server) getCaseEvidence(w http.ResponseWriter, r *http.Request) {
	c, ok := s.caseworkCaller(r)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "sign in first")
		return
	}
	if !c.Approver && !c.Read {
		jsonError(w, http.StatusForbidden, "Cases are for the people who work them, the console-wide roles and those who may edit jobs.")
		return
	}
	_, charts, err := s.opts.Casework.EvidenceOf(r.Context(), c, r.PathValue("id"))
	if err != nil {
		caseworkFail(w, err)
		return
	}
	// Each chart is read as the reader may see its own cluster now; a
	// cluster whose rights cannot be asked gives its charts no line.
	scopers := map[string]metrics.Scoper{}
	whys := map[string]string{}
	out := caseEvidenceView{Charts: []casework.EvidenceView{}}
	for _, ch := range charts {
		sc, seen := scopers[ch.Cluster]
		if !seen {
			var err error
			sc, err = s.metricsScoper(r, ch.Cluster)
			if err != nil {
				sc, whys[ch.Cluster] = nil, err.Error()
				if mr, ok := metricsRefusalOf(err); ok {
					whys[ch.Cluster] = mr.Message
				}
			}
			scopers[ch.Cluster] = sc
		}
		out.Charts = append(out.Charts, casework.FilterEvidence(r.Context(), sc, whys[ch.Cluster], []issues.EvidenceChart{ch})...)
	}
	b, _ := json.Marshal(out)
	writeJSON(w, r, b)
}
