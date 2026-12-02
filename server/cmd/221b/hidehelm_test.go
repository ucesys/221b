package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/sherlocktools"
)

// The option that hides Helm settings from Sherlock and the agents is on
// until it is turned off, takes a change at the next read, on every
// replica, with its audit record, and is on whenever it cannot be read
// (owner-52).
func TestHelmSettingsAreHiddenFromAIUnlessTheOptionSaysOtherwise(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	const id = sherlocktools.HideHelmOption
	var out, logs bytes.Buffer
	replica := func() (*wiring, func(context.Context) bool) {
		w := &wiring{database: d, auditLog: audit.New(audit.Options{Out: &out}), log: slog.New(slog.NewTextHandler(&logs, nil))}
		return w, w.hideHelmSettings()
	}
	w, hides := replica()
	_, other := replica()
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
	if id != "sherlock.hide_helm_settings" {
		t.Errorf("the option is %s", id)
	}
	says("with no row", true)
	save("false", 0)
	says("turned off", false)
	if a := out.String(); !strings.Contains(a, options.ActionOptions) || !strings.Contains(a, id) || !strings.Contains(a, "Sam") {
		t.Errorf("the change is not in the audit log: %s", a)
	}
	save("true", 1)
	says("turned on again", true)
	save("false", 2)
	// A value this console refuses, and one set back, are the default.
	for _, bad := range []string{`'"no"'`, `'0'`, "NULL"} {
		if err := d.Do(ctx, func(q db.Querier) error {
			_, err := q.Exec(ctx, "UPDATE options SET value = "+bad+" WHERE option_id = $1", id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		says("with "+bad+" saved", true)
	}
	save("false", 3)
	says("turned off once more", false)
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if !hides(gone) {
		t.Error("the settings show to agents when the option cannot be read in time")
	}
	if strings.Contains(logs.String(), "hidden from Sherlock and the agents cannot be read") {
		t.Errorf("a request that ended is logged: %s", logs.String())
	}
	d.Close()
	for range 3 {
		says("with the database away", true)
	}
	if n := strings.Count(logs.String(), "hidden from Sherlock and the agents cannot be read"); n != 2 {
		t.Errorf("the outage is said %d times by two replicas: %s", n, logs.String())
	}
}
