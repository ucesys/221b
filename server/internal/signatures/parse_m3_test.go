package signatures

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
)

// heldForm is a signature whose condition must hold for ten minutes: the
// steady lane's (decision 32 of the M3 contract).
const heldForm = `id: node.disk-latency
title: A node's disk is slow
applies_to: Node
detector: rate(node_disk_io_time_seconds_total[5m]) > 0.9
fires: after 10m
hold: 1h
predicts: its pods' writes time out
outcome: node-not-ready
within: 1h
severity: warning
`

// fires: takes at once, or after a time from 1 minute to 1 hour, which
// the version keeps as FiresAfter and its firing test holds (HeldFor).
func TestFiresAfterATime(t *testing.T) {
	v, errs := Parse(heldForm)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if v.FiresAfter != 10*time.Minute || v.Fires != "after 10m" || v.Spec().HeldFor != 10*time.Minute {
		t.Fatalf("after 10m: %q %s %+v", v.Fires, v.FiresAfter, v.Spec())
	}
	for in, want := range map[string]time.Duration{"after 1m": time.Minute, "AFTER 1h": time.Hour, "after 90 seconds": 90 * time.Second, "after  15 minutes": 15 * time.Minute, "at once": 0, "At Once": 0} {
		v, errs := Parse(strings.Replace(heldForm, "fires: after 10m", "fires: "+in, 1))
		if len(errs) > 0 || v.FiresAfter != want {
			t.Errorf("fires: %s gives %s %v", in, v.FiresAfter, errs)
		}
	}
	for _, in := range []string{"after 30s", "after 2h", "after", "after soon", "later", "after 0m"} {
		_, errs := Parse(strings.Replace(heldForm, "fires: after 10m", "fires: "+in, 1))
		if len(errs) != 1 || errs[0].Field != "fires" || errs[0].Line != 5 {
			t.Errorf("fires: %s: %+v", in, errs)
		}
	}
	// target-not-scraped fires at once.
	_, errs = Parse(strings.Replace(BuiltinTargetForm, "fires: at once", "fires: after 5m", 1))
	if len(errs) != 1 || !strings.Contains(errs[0].Message, "fires at once") {
		t.Errorf("target-not-scraped held: %+v", errs)
	}
}

// profileForm is a signature whose detector is a profile test (decision
// 33 of the M3 contract): it names the metric the test reads, and its
// objects by applies_to.
const profileForm = `id: engine.memory-leak
title: The executors' memory floor rises
applies_to: StatefulSet in analytics
detector: rising-floor
metric: container_memory_working_set_bytes
hold: 2h
predicts: the executors run out of memory
outcome: oom-killed
within: 12h
severity: warning
`

// Each profile test's name is a detector, with the metric it reads; a
// name of none is refused with the tests there are, and so is one with no
// metric, a condition, or a time to hold.
func TestAProfileTestIsADetector(t *testing.T) {
	for _, d := range firetest.ProfileTestDetectors {
		v, errs := Parse(strings.Replace(profileForm, "detector: rising-floor", "detector: "+d, 1))
		if len(errs) > 0 || v.Detector != d || v.Metric != "container_memory_working_set_bytes" || v.Condition != "" || v.AppliesKind != "StatefulSet" || v.AppliesNamespace != "analytics" {
			t.Errorf("%s: %+v %+v", d, v, errs)
		}
	}
	if v, errs := Parse(strings.Replace(profileForm, "detector: rising-floor", "detector: Rising-Floor", 1)); len(errs) > 0 || v.Detector != firetest.DetectorRisingFloor {
		t.Errorf("a name in capitals: %+v %v", v, errs)
	}
	// rising-flor is no test, and is not read as rising minus flor.
	_, errs := Parse(strings.Replace(profileForm, "detector: rising-floor", "detector: rising-flor", 1))
	if len(errs) != 1 || errs[0].Field != "detector" || errs[0].Line != 4 {
		t.Fatalf("an unknown test: %+v", errs)
	}
	for _, d := range firetest.ProfileTestDetectors {
		if !strings.Contains(errs[0].Message, d) {
			t.Errorf("the error names no %s: %s", d, errs[0].Message)
		}
	}
	if !strings.Contains(errs[0].Message, "invariant-break") || !strings.Contains(errs[0].Message, "PromQL condition") {
		t.Errorf("the error does not say what else a detector is: %s", errs[0].Message)
	}
	// A missing detector says which there are, too.
	if _, errs := Parse(strings.Replace(profileForm, "detector: rising-floor\n", "", 1)); len(errs) != 1 || !strings.Contains(errs[0].Message, "trend-to-limit") {
		t.Errorf("no detector: %+v", errs)
	}
	// It reads a metric.
	_, errs = Parse(strings.Replace(profileForm, "metric: container_memory_working_set_bytes\n", "", 1))
	if len(errs) != 1 || errs[0].Field != "metric" || !strings.Contains(errs[0].Message, "rising-floor") {
		t.Errorf("no metric: %+v", errs)
	}
	// It takes no condition, and holds its own judgement.
	if _, errs := Parse(strings.Replace(profileForm, "hold: 2h", "hold: 2h\ncondition: up == 0", 1)); len(errs) != 1 || errs[0].Field != "condition" {
		t.Errorf("a condition: %+v", errs)
	}
	if _, errs := Parse(strings.Replace(profileForm, "hold: 2h", "hold: 2h\nfires: after 10m", 1)); len(errs) != 1 || errs[0].Field != "fires" {
		t.Errorf("held: %+v", errs)
	}
	// A condition still reads as one, and M2's names as before.
	if v, errs := Parse(strings.Replace(heldForm, "rate(node_disk_io_time_seconds_total[5m]) > 0.9", "node_load1 - node_load5 > 2", 1)); len(errs) > 0 || v.Detector != firetest.DetectorQuery {
		t.Errorf("a condition with a dash: %+v %v", v, errs)
	}
}

// Both stores keep how long a version's condition must hold
// (fires_after_seconds), and a version that fires at once keeps none.
func TestFiresAfterIsKept(t *testing.T) {
	for name, open := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			svc := New(Options{Store: st, Now: func() time.Time { return t0 }})
			e, err := svc.Create(ctx, "", heldForm, "ada")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Save(ctx, e.Signature.ID, strings.Replace(heldForm, "fires: after 10m", "fires: at once", 1), "ada"); err != nil {
				t.Fatal(err)
			}
			p, err := svc.Create(ctx, "", profileForm, "ada")
			if err != nil {
				t.Fatal(err)
			}
			got, err := st.Get(ctx, e.Signature.ID)
			if err != nil {
				t.Fatal(err)
			}
			if v := got.Versions[0]; v.FiresAfter != 10*time.Minute || v.Fires != "after 10m" {
				t.Errorf("version 1: %q %s", v.Fires, v.FiresAfter)
			}
			if v := got.Versions[1]; v.FiresAfter != 0 || v.Fires != FiresAtOnce {
				t.Errorf("version 2: %q %s", v.Fires, v.FiresAfter)
			}
			if got, err := st.Get(ctx, p.Signature.ID); err != nil || got.Newest().Detector != firetest.DetectorRisingFloor || got.Newest().Metric != "container_memory_working_set_bytes" {
				t.Errorf("a profile test: %v %+v", err, got.Newest())
			}
		})
	}
}
