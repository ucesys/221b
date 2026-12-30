package lestrade

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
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
