package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/sherlocktools"
)

// The option that hides application metrics from Sherlock and the agents
// (MX-08) is off until it is turned on, beside Hide Helm settings from AI
// in one group of All options, takes a change at the next call, on every
// replica, with its audit record, and hides them whenever it cannot be
// read.
func TestApplicationMetricsAreReadByAIUnlessTheOptionHidesThem(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	const id = sherlocktools.HideAppMetricsOption
	var out, logs bytes.Buffer
	replica := func() (*wiring, func(context.Context) bool) {
		w := &wiring{database: d, auditLog: audit.New(audit.Options{Out: &out}), log: slog.New(slog.NewTextHandler(&logs, nil))}
		// The console adds both, as cmd/221b/api.go does.
		w.hideHelmSettings()
		return w, w.hideAppMetrics()
	}
	w, hides := replica()
	_, other := replica()
	groups := 0
	for _, g := range w.options().Groups() {
		if g == sherlocktools.OptionGroup {
			groups++
		}
	}
	if groups != 1 {
		t.Errorf("What Sherlock and the agents read is in All options %d times", groups)
	}
	var names []string
	for _, o := range sherlocktools.OptionGroup.Options() {
		names = append(names, o.Name)
	}
	if strings.Join(names, ", ") != "Hide Helm settings from AI, Hide application metrics from AI" {
		t.Errorf("the group's options: %v", names)
	}
	says := func(when string, want bool) {
		t.Helper()
		if a, b := hides(ctx), other(ctx); a != want || b != want {
			t.Errorf("%s: hidden is %v here and %v elsewhere, not %v", when, a, b, want)
		}
	}
	save := func(value string, version int) {
		t.Helper()
		if err := w.options().Save(ctx, options.Author{Subject: "sam", Name: "Sam", SuperAdmin: true},
			options.Edit{Set: id, Values: map[string]json.RawMessage{id: json.RawMessage(value)}, Versions: map[string]int{id: version}}); err != nil {
			t.Fatal(err)
		}
	}
	if id != "sherlock.hide_app_metrics" {
		t.Errorf("the option is %s", id)
	}
	says("with no row", false)
	save("true", 0)
	says("turned on", true)
	if a := out.String(); !strings.Contains(a, options.ActionOptions) || !strings.Contains(a, id) || !strings.Contains(a, "Sam") {
		t.Errorf("the change is not in the audit log: %s", a)
	}
	save("false", 1)
	says("turned off again", false)
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if !hides(gone) {
		t.Error("application metrics are read when the option cannot be read in time")
	}
	d.Close()
	for range 3 {
		says("with the database away", true)
	}
	if n := strings.Count(logs.String(), "application metrics are hidden from Sherlock and the agents cannot be read"); n != 2 {
		t.Errorf("the outage is said %d times by two replicas: %s", n, logs.String())
	}
}
