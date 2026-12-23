package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/profiles"
)

// The limits of the profiles' nightly pass are the options as they stand
// (MX-43), in All options, saved together.
func TestTheLimitsOfTheNightlyPassAreTheOptions(t *testing.T) {
	ctx := context.Background()
	w := &wiring{log: slog.New(slog.DiscardHandler), database: dbtest.Open(t)}
	limits := w.profileLimits()
	if l, err := limits(ctx); err != nil || l != (profiles.Limits{PerCluster: 20_000, Budget: time.Hour}) {
		t.Fatalf("as built in: %+v %v", l, err)
	}
	save := func(perCluster, minutes string, version int) error {
		return w.options().Save(ctx, options.Author{Name: "Sam", SuperAdmin: true}, options.Edit{Set: profiles.OptionSet,
			Values:   map[string]json.RawMessage{profiles.OptionPerCluster: json.RawMessage(perCluster), profiles.OptionPassMinutes: json.RawMessage(minutes)},
			Versions: map[string]int{profiles.OptionPerCluster: version, profiles.OptionPassMinutes: version}})
	}
	if err := save("100000", "300", 0); err != nil {
		t.Fatal(err)
	}
	for _, v := range [][2]string{{"99", "60"}, {"100001", "60"}, {"500", "4"}, {"500", "301"}} {
		if err := save(v[0], v[1], 1); err == nil {
			t.Errorf("%s profiles and %s minutes were taken", v[0], v[1])
		}
	}
	// Wired twice, by the watch and by the API, the group is there once.
	if l, err := w.profileLimits()(ctx); err != nil || l != (profiles.Limits{PerCluster: 100_000, Budget: 5 * time.Hour}) {
		t.Errorf("as saved: %+v %v", l, err)
	}
	n := 0
	for _, g := range w.options().Groups() {
		if g == profiles.OptionGroup {
			n++
		}
	}
	if n != 1 {
		t.Errorf("in All options %d times", n)
	}
}
