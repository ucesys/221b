package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/ucesys/221b/server/internal/home"
	"github.com/ucesys/221b/server/internal/learning"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- What the console learned from its cases (Phase 14 M4, MX-29 to
// MX-31) ---
//
// An anomaly's drawer names the completed cases it resembles, to those who
// read the cases. The suggested signatures and the ones that score poorly
// are rows of AIOps › Inbox for a SuperAdmin, read with the signatures:
// Promote and Dismiss are changes of state like any other. What the
// Capacity review found stands under Home's Coming up.

// similarCase is a completed case an anomaly resembles.
type similarCase struct {
	Case     string        `json:"case"`
	Title    string        `json:"title"`
	Cause    string        `json:"cause,omitempty"`
	Fix      string        `json:"fix,omitempty"`
	ClosedAt time.Time     `json:"closedAt"`
	Score    float64       `json:"score"`
	Shared   []sharedShift `json:"shared"`
}

// sharedShift is a metric that moved the same way in both.
type sharedShift struct {
	Check string `json:"check"`
	Title string `json:"title"`
}

// similarCases are the completed cases an anomaly resembles, for those who
// read the cases (CU-11); none for anyone else.
func (s *Server) similarCases(r *http.Request, a lestrade.Anomaly) ([]similarCase, error) {
	if s.opts.Learning == nil || s.opts.Casework == nil {
		return nil, nil
	}
	if c, ok := s.caseworkCaller(r); !ok || !c.MayRead() {
		return nil, nil
	}
	list, err := s.opts.Learning.SimilarTo(r.Context(), a.ID)
	if err != nil {
		return nil, err
	}
	var out []similarCase
	for _, x := range list {
		c := similarCase{Case: x.Case.Key, Title: x.Case.Title, ClosedAt: x.Case.Closed, Score: x.Score, Shared: []sharedShift{}}
		if x.Case.RCA != nil {
			c.Cause, c.Fix = x.Case.RCA.Cause, x.Case.RCA.Fix
		}
		for _, k := range x.Shared {
			c.Shared = append(c.Shared, sharedShift{Check: k, Title: itemTitle(k)})
		}
		out = append(out, c)
	}
	return out, nil
}

// lessSensitive is a check less sensitive on a workload, as Administration
// › Observability › Detection lists it and an anomaly's drawer says it.
type lessSensitive struct {
	Cluster     string    `json:"cluster"`
	ClusterName string    `json:"clusterName"`
	Check       string    `json:"check"`
	Title       string    `json:"title"`
	Kind        string    `json:"kind"`
	Namespace   string    `json:"namespace,omitempty"`
	Name        string    `json:"name"`
	Dismissed   int       `json:"dismissed"`
	Of          int       `json:"of"`
	Last        time.Time `json:"last"`
	// Least is the least move that is raised now, in words ("1.2 GiB").
	Least string `json:"least"`
	// Waits says an anomaly of the check is open there: it holds once that
	// one ends.
	Waits bool `json:"waits"`
}

func (s *Server) lessSensitiveView(x lestrade.LessSensitive, clusterName string) lessSensitive {
	return lessSensitive{Cluster: x.Cluster, ClusterName: clusterName, Check: x.Check, Title: itemTitle(x.Check), Kind: x.Object.Kind,
		Namespace: x.Object.Namespace, Name: x.Object.Name, Dismissed: x.Dismissed, Of: x.Of, Last: x.Last, Least: stats.Value(x.Least, itemUnit(x.Check), x.Metric), Waits: x.Open}
}

// lessSensitiveOf is an anomaly's check on its workload, when it is less
// sensitive there; nil otherwise, or when it cannot be read.
func (s *Server) lessSensitiveOf(r *http.Request, a lestrade.Anomaly) *lessSensitive {
	store, ok := s.opts.Observations.Anomalies.(lestrade.TriageStore)
	if !ok || a.Kind != lestrade.AlertKindAnomaly {
		return nil
	}
	list, err := store.LessSensitive(r.Context(), a.Cluster, s.opts.Now().UTC().Add(-lestrade.LessSensitiveWithin))
	if err != nil {
		s.opts.Logger.Warn("what people dismissed cannot be read", "anomaly", a.ID, "err", err)
		return nil
	}
	for _, x := range list {
		if x.Concerns(a) {
			v := s.lessSensitiveView(x, "")
			return &v
		}
	}
	return nil
}

// getLessSensitive lists the checks less sensitive on a workload, of every
// cluster, for a SuperAdmin.
func (s *Server) getLessSensitive(w http.ResponseWriter, r *http.Request) {
	if !s.isSuperAdmin(r) {
		jsonError(w, http.StatusForbidden, "Only a SuperAdmin reads which checks are less sensitive.")
		return
	}
	out := []lessSensitive{}
	if store, ok := s.opts.Observations.Anomalies.(lestrade.TriageStore); ok {
		for _, c := range s.metricClusters() {
			list, err := store.LessSensitive(r.Context(), c.ID, s.opts.Now().UTC().Add(-lestrade.LessSensitiveWithin))
			if err != nil {
				jsonError(w, http.StatusBadGateway, "What people dismissed could not be read: "+err.Error())
				return
			}
			for _, x := range list {
				out = append(out, s.lessSensitiveView(x, c.Name))
			}
		}
	}
	b, _ := json.Marshal(map[string]any{"checks": out})
	writeJSON(w, r, b)
}

func itemUnit(check string) string {
	for _, it := range profiles.Catalogue() {
		if it.Key == check {
			return string(it.Unit)
		}
	}
	return ""
}

func itemTitle(check string) string {
	for _, it := range profiles.Catalogue() {
		if it.Key == check {
			return it.Title
		}
	}
	return check
}

// capacityKept is how old a review may be for Home to say what it found: a
// week and a day, so that a job turned off says nothing for long.
const capacityKept = 8 * 24 * time.Hour

// homeCapacity are the limits the last Capacity reviews found on the
// clusters, on objects the person may see.
func (s *Server) homeCapacity(r *http.Request, conns []homeConn, now time.Time) ([]homeDue, error) {
	var ids []string
	names := map[string]string{}
	for _, c := range conns {
		ids = append(ids, c.id)
		names[c.id] = firstOf(c.name, c.id)
	}
	list, err := s.opts.Learning.Capacity(r.Context(), ids)
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(list, func(f learning.CapacityFinding) bool {
		return f.Kind != learning.CapacityTrend || now.Sub(f.Found) > capacityKept || !f.From.After(now)
	})
	spaces := map[string][]string{}
	for _, f := range list {
		if ns := f.Object.Namespace; !slices.Contains(spaces[f.Cluster], ns) && ns != "" {
			spaces[f.Cluster] = append(spaces[f.Cluster], ns)
		}
	}
	scopes := map[string]alertsScope{}
	var out []homeDue
	for _, f := range list {
		sc, ok := scopes[f.Cluster]
		if !ok {
			sc = s.scopeOf(r, f.Cluster, spaces[f.Cluster])
			scopes[f.Cluster] = sc
		}
		if !sc.shown || !sc.seesObserved(r.Context(), f.Object) {
			continue
		}
		o := home.Object{Kind: f.Object.Kind, Namespace: f.Object.Namespace, Name: f.Object.Name}
		out = append(out, homeDue{At: f.From, Text: f.Object.Name + " reaches its limit", Note: f.Pace(), Cluster: f.Cluster, ClusterName: names[f.Cluster],
			Kind: "object", ID: f.Check + "|" + o.Kind + "/" + o.Namespace + "/" + o.Name, Object: &o})
	}
	return out, nil
}

// notRaised leaves out what an open trend says already: Lestrade raises a
// limit within a day, and reads it again every half hour.
func notRaised(list []homeDue, things []home.Thing) []homeDue {
	return slices.DeleteFunc(slices.Clone(list), func(d homeDue) bool {
		return slices.ContainsFunc(things, func(t home.Thing) bool {
			return t.Expect != nil && t.Cluster == d.Cluster && d.Object != nil && (slices.Contains(t.Objects, *d.Object) || slices.Contains(t.Workloads, *d.Object))
		})
	})
}

// postSignatureScore records that a SuperAdmin looked at a signature that
// scores poorly and keeps it as it is; it is offered again after five more
// firings that were not followed.
func (s *Server) postSignatureScore(w http.ResponseWriter, r *http.Request) {
	if !s.maySignatures(w, r) {
		return
	}
	var in struct{}
	if !readSignatureBody(w, r, &in) {
		return
	}
	e, err := s.opts.Signatures.KeepScore(r.Context(), r.PathValue("signatureId"), repoBy(r))
	if err != nil {
		signatureStoreError(w, err)
		return
	}
	s.record(r, signatures.ActionScore, e.Signature.Check, "kept as it is, with its score")
	s.writeSignature(w, r, http.StatusOK, e)
}
