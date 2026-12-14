package stats

import (
	"encoding/json"

	"github.com/ucesys/221b/server/internal/firetest"
)

// findingJSON is a finding as the agents read it: the design's shape
// (docs/observability.md, "What a finding looks like"), every value in
// words a person can check on a chart.
type findingJSON struct {
	Object         string `json:"object"`
	Metric         string `json:"metric"`
	Kind           string `json:"kind"`
	Check          string `json:"check,omitempty"`
	Window         string `json:"window,omitempty"`
	Onset          string `json:"onset,omitempty"`
	Detail         string `json:"detail,omitempty"`
	Limit          string `json:"limit,omitempty"`
	ReachesLimitIn string `json:"reachesLimitIn,omitempty"`
	Peers          string `json:"peers,omitempty"`
	CoincidesWith  string `json:"coincidesWith,omitempty"`
	Profile        string `json:"profile,omitempty"`
	Basis          string `json:"basis,omitempty"`
}

// MarshalJSON writes a finding in the design's shape: object, metric,
// kind, check, window, onset, detail, limit, reachesLimitIn ("5 to 7
// hours"), peers, coincidesWith, profile and basis. The metric is the
// series as the catalogue writes it, else its name.
func (f Finding) MarshalJSON() ([]byte, error) {
	out := findingJSON{
		Object: ObjectWords(f.Object), Metric: f.Query, Kind: f.Kind, Check: f.Check,
		Detail: f.Detail, CoincidesWith: f.CoincidesWith, Profile: f.Profile, Basis: f.Basis,
	}
	if out.Metric == "" {
		out.Metric = f.Metric
	}
	if !f.Window.From.IsZero() && !f.Window.To.IsZero() {
		out.Window = moment(f.Window.From) + " to " + moment(f.Window.To)
	}
	if !f.Onset.IsZero() {
		out.Onset = moment(f.Onset)
	}
	if f.Limit != nil {
		out.Limit = f.Limit.Text
		if out.Limit == "" {
			out.Limit = value(f.Limit.Value, unitOf(f.Metric))
		}
	}
	if f.Arrives != nil && !f.Window.To.IsZero() {
		if !f.Arrives.To.After(f.Window.To) {
			out.ReachesLimitIn = "now"
		} else {
			out.ReachesLimitIn = between(f.Arrives.From.Sub(f.Window.To), f.Arrives.To.Sub(f.Window.To))
		}
	}
	if f.Peers != nil {
		out.Peers = f.Peers.Words
	}
	return json.Marshal(out)
}

// ObjectWords writes an object as a finding names it:
// namespace/Kind/name, or Kind/name for one of no namespace
// (analytics/StatefulSet/engine-executor, Node/w-07).
func ObjectWords(o firetest.Object) string {
	s := o.Name
	if o.Kind != "" {
		s = o.Kind + "/" + s
	}
	if o.Namespace != "" {
		s = o.Namespace + "/" + s
	}
	return s
}
