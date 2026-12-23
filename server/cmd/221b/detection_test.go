package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/stats"
)

// The detection's thresholds are the options as they stand (MX-60 to
// MX-65): the owner's as built in, in All options once, saved together
// within their bounds, and read again within half a minute of a save.
func TestTheDetectionsThresholdsAreTheOptions(t *testing.T) {
	ctx := context.Background()
	w := &wiring{log: slog.New(slog.DiscardHandler), database: dbtest.Open(t)}
	read := w.detectionThresholds()
	if th, err := read(ctx); err != nil || th != stats.DefaultThresholds() {
		t.Fatalf("as built in: %+v %v", th, err)
	}
	values := map[string]string{
		lestrade.OptionClimbHours: "8", lestrade.OptionDipPercent: "2.5", lestrade.OptionLeakMediumHours: "24", lestrade.OptionTogetherPercent: "15",
		lestrade.OptionMinVCPU: "0.25", lestrade.OptionMinMiB: "128", lestrade.OptionMinThreads: "50", lestrade.OptionMinSockets: "80",
		lestrade.OptionMinFiles: "200", lestrade.OptionMinVolumePercent: "10",
		lestrade.OptionHoldOffHours: "0", lestrade.OptionProfileDays: "14",
	}
	save := func(values map[string]string, version int) error {
		e := options.Edit{Set: lestrade.DetectionOptionSet, Values: map[string]json.RawMessage{}, Versions: map[string]int{}}
		for _, o := range lestrade.DetectionOptionGroup.Options() {
			e.Versions[o.ID] = version
			if v, ok := values[o.ID]; ok {
				e.Values[o.ID] = json.RawMessage(v)
			}
		}
		return w.options().Save(ctx, options.Author{Name: "Sam", SuperAdmin: true}, e)
	}
	if err := save(values, 0); err != nil {
		t.Fatal(err)
	}
	for id, v := range map[string]string{lestrade.OptionClimbHours: "0", lestrade.OptionDipPercent: "51", lestrade.OptionMinVCPU: "-1",
		lestrade.OptionHoldOffHours: "73", lestrade.OptionProfileDays: "0", lestrade.OptionMinMiB: "1.5", lestrade.OptionMinSockets: "-1",
		lestrade.OptionMinFiles: "100001"} {
		if err := save(map[string]string{id: v}, 1); err == nil {
			t.Errorf("%s = %s was taken", id, v)
		}
	}
	// Read again: the first answer stands for half a minute.
	if th, _ := read(ctx); th != stats.DefaultThresholds() {
		t.Errorf("a save was read within the half minute: %+v", th)
	}
	want := stats.Thresholds{ClimbFor: 8 * time.Hour, DipShare: 0.025, LeakMediumAfter: 24 * time.Hour, TogetherShare: 0.15, MinVCPU: 0.25,
		MinBytes: 128 << 20, MinThreads: 50, MinSockets: 80, MinFiles: 200, MinVolumeShare: 0.10, HoldOff: 0, ProfileDays: 14}
	if th, err := w.detectionThresholds()(ctx); err != nil || th != want {
		t.Errorf("as saved: %+v %v", th, err)
	}
	n := 0
	for _, g := range w.options().Groups() {
		if g == lestrade.DetectionOptionGroup {
			n++
		}
	}
	if n != 1 {
		t.Errorf("in All options %d times", n)
	}
	// Each of the defaults is the owner's, and has a page.
	for _, o := range lestrade.DetectionOptionGroup.Options() {
		if o.Description == "" || o.Unit == "" || !o.Bounded {
			t.Errorf("%s says too little: %+v", o.ID, o)
		}
	}
	if s, ok := lestrade.DetectionOptionGroup.Set(lestrade.DetectionOptionSet); !ok || s.Link != "#/admin/observability/detection" {
		t.Errorf("the set's page: %+v", s)
	}
}
