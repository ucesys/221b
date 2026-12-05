package sherlock

import (
	"errors"
	"time"
)

// --- Sherlock answers with a chart (Phase 14, M1; MX-09, MX-15) ---
//
// A metric tool that reads a query over a window (query_metrics) gives
// its result a reference to the chart of that call: the query as the
// tool was asked it, the query as the tool ran it (narrowed to the
// asker), the window and its step, and a short title in the tool's own
// words. The answer keeps the first MaxCharts of them, as it keeps its
// references, and counts the rest. It never keeps the samples: a browser
// draws a chart by asking the console for its series, which reads them
// again as the reader, never as the asker (docs/observability.md,
// "Charts"; a shared conversation is read by many, SR-19).

// MaxCharts is how many charts an answer draws; the queries after them
// are counted (Msg.ChartsLeft), and the answer says in words what they
// showed.
const MaxCharts = 4

// ChartRef is the chart of one metric query over a window.
type ChartRef struct {
	// Title and About are the tool's own words: the metric, and the object
	// or namespace the query is about ("pod shop/api-0", "namespace
	// shop"; "" when it names neither).
	Title string `json:"title"`
	About string `json:"about,omitempty"`
	// Query is the query as the model wrote it, as the steps show it.
	Query string `json:"query"`
	// Start, End and StepSeconds are the window the tool read.
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	StepSeconds int       `json:"stepSeconds"`
	// Unit is what its values are, from the metric's name (the drawers'
	// units: vcpu, bytes, bytes-per-s, per-s, seconds, ratio); "" when it
	// cannot be told.
	Unit string `json:"unit,omitempty"`
	// Object is the one object the query names, when it names one: a
	// pod, a node, a claim or a workload.
	Object *Ref `json:"object,omitempty"`
	// Run is the query as the tool ran it, narrowed to the asker. It is
	// kept with the answer and never sent to a browser (View leaves it
	// out): the namespaces in it are what the asker may see.
	Run string `json:"run,omitempty"`
}

// ErrNoChart is a chart an answer does not hold.
var ErrNoChart = errors.New("this answer has no such chart")

// Chart is the chart of an answer of the conversation, by the answer's
// id and the chart's place in it (0 the first), with its Run.
func (c *Conversation) Chart(msg, index int) (ChartRef, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range c.msgs {
		if m.ID != msg {
			continue
		}
		if m.Role != "sherlock" || index < 0 || index >= len(m.Charts) || m.Charts[index].Run == "" {
			return ChartRef{}, ErrNoChart
		}
		return m.Charts[index], nil
	}
	return ChartRef{}, ErrNoChart
}

// keepChart adds a tool's chart to the answer: one of the first
// MaxCharts, or counted. The caller holds the conversation's lock.
func keepChart(ans *Msg, ch *ChartRef) {
	if ch == nil || ch.Run == "" {
		return
	}
	if len(ans.Charts) >= MaxCharts {
		ans.ChartsLeft++
		return
	}
	cp := *ch
	if ch.Object != nil {
		o := *ch.Object
		cp.Object = &o
	}
	ans.Charts = append(ans.Charts, cp)
}

// viewCharts are an answer's charts as a browser gets them: without the
// query as it ran.
func viewCharts(in []ChartRef) []ChartRef {
	if in == nil {
		return nil
	}
	out := make([]ChartRef, len(in))
	for i, ch := range in {
		ch.Run = ""
		if ch.Object != nil {
			o := *ch.Object
			ch.Object = &o
		}
		out[i] = ch
	}
	return out
}

// keptCharts are an answer's charts as they are kept: whole, the query as
// it ran included, for drawing them again after a restart.
func keptCharts(in []ChartRef) []ChartRef {
	if in == nil {
		return nil
	}
	out := make([]ChartRef, len(in))
	for i, ch := range in {
		if ch.Object != nil {
			o := *ch.Object
			ch.Object = &o
		}
		out[i] = ch
	}
	return out
}
