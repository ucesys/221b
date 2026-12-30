package lestrade

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/ai"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/stats"
)

// A list cut for length says how many lines it lost, and is not given as
// one with nothing in it: Wiggins was told that nothing had changed when
// the rollout before the trouble was the oldest line, and the first to go
// (PT-03). The last few changes stay while any line but an early warning's
// can go.
func TestACutPacketSaysWhatItLeftOutPT03(t *testing.T) {
	parts := func() packetParts {
		p := packetParts{anomaly: "check: workload.memory-floor\n", dated: map[string][]packetLine{}, matches: map[string][]string{}}
		for i := range chartPoints {
			p.chart.points = append(p.chart.points, metrics.Point{T: t0.Add(time.Duration(i) * time.Minute), V: float64(i)})
		}
		p.dated["changes"] = []packetLine{{at: t0, text: "rollout of Deployment query-engine"}}
		for i := range 40 {
			at := t0.Add(time.Duration(i+1) * time.Minute)
			p.dated["events"] = append(p.dated["events"], packetLine{at: at, text: fmt.Sprintf("event %02d %s", i, strings.Repeat("x", 200))})
		}
		return p
	}
	got := fitPacket(parts(), 1000)
	if changes := quoted(got.text, "changes"); !strings.Contains(changes, "rollout of Deployment query-engine") {
		t.Errorf("the change before the trouble was cut:\n%s", changes)
	}
	kept := got.lines["events"]
	if kept == 0 || kept >= packetLines {
		t.Fatalf("%d events kept: the test proves nothing", kept)
	}
	if events, want := quoted(got.text, "events"), fmt.Sprintf("(%d older left out for length)", 40-kept); !strings.Contains(events, want) {
		t.Errorf("the events do not say %q:\n%s", want, events)
	}
	// With no room for one line of a list, it still says there were some.
	for _, budget := range []int{600, 400, 300} {
		text := fitPacket(parts(), budget).text
		for list, none := range map[string]string{"changes": "None found", "events": "None"} {
			if got := strings.TrimSpace(quoted(text, list)); strings.HasPrefix(got, none) {
				t.Errorf("at %d tokens <%s> says %q of a list that was cut", budget, list, got)
			}
		}
	}
	// Whole, it says nothing was left out.
	{
		p := parts()
		p.dated["events"] = p.dated["events"][:3]
		if text := fitPacket(p, PacketTokens).text; strings.Contains(text, "left out for length") {
			t.Errorf("nothing was left out:\n%s", text)
		}
	}
}

// The anomaly's values, its limit and its chart are written in the unit its
// sentence uses, which a light model need not convert to compare them
// (PT-17; MX-80).
func TestThePacketWritesValuesAsTheSentenceDoesPT17(t *testing.T) {
	m := newM3(t, t0, nil, nil)
	a := Anomaly{Cluster: "c1", Check: "workload.memory-floor", Object: leakEngine, Sentence: "Memory rose to 3.17 GiB.",
		Finding: stats.Finding{Kind: stats.FindingLevelShift, Metric: "container_memory_working_set_bytes", Value: 3.17 * (1 << 30), Baseline: 1 << 30, Limit: &stats.Limit{Value: 4 << 30, Text: "its memory limit"}}}
	got := m.w.anomalyPart(context.Background(), &a, Harm{Read: true})
	for _, want := range []string{"value now: 3.17 GiB; usual level: 1 GiB", "limit: 4 GiB (its memory limit)"} {
		if !strings.Contains(got, want) {
			t.Errorf("the finding lacks %q:\n%s", want, got)
		}
	}
	p := packetParts{anomaly: got, dated: map[string][]packetLine{}, matches: map[string][]string{}}
	p.chart.points, p.chart.say = []metrics.Point{{T: t0, V: 2 << 30}}, saying(&a)
	if chart := quoted(renderPacket(p), "chart"); !strings.Contains(chart, " 2 GiB") {
		t.Errorf("the chart: %s", chart)
	}
	plain := Anomaly{Cluster: "c1", Check: "app.metric", Object: leakEngine, Finding: stats.Finding{Metric: "queue_depth", Value: 12}}
	if got := saying(&plain)(12); got != "12" {
		t.Errorf("a value of no known unit: %q", got)
	}
}

// The test cases that ship for Wiggins ask as the job does: the task's
// words, and the answer's form in force. One kept the form of an earlier
// release, so it tested a question nobody asks (PT-17).
func TestTheShippedCasesAskAsTheJobDoesPT17(t *testing.T) {
	before, after, _ := strings.Cut(triageTask("lab", "local", "PACKET"), "PACKET")
	n := 0
	for _, c := range ai.BaseTests() {
		if c.Agent != ai.Wiggins {
			continue
		}
		n++
		if !strings.HasPrefix(c.Question, before) || !strings.HasSuffix(c.Question, after) {
			t.Errorf("%s does not ask as the job does; it ends:\n%s\nwant:\n%s", c.ID, c.Question[max(0, len(c.Question)-len(after)):], after)
		}
	}
	if n < 2 {
		t.Errorf("%d cases for Wiggins", n)
	}
}
