package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/sessions"
)

// Whether a terminal that cannot be recorded is refused is the option as
// it stands, off by default (check-26).
func TestTheRecordingOptionIsReadAsOneFails(t *testing.T) {
	ctx := context.Background()
	w := &wiring{log: slog.New(slog.DiscardHandler), database: dbtest.Open(t)}
	refuse := w.refuseUnrecorded(ctx)
	if refuse(ctx) {
		t.Error("it is on by default")
	}
	for i, v := range []string{"true", "false", "true"} {
		if err := w.options().Save(ctx, options.Author{Name: "Sam", SuperAdmin: true}, options.Edit{Set: sessions.RefuseOption,
			Values: map[string]json.RawMessage{sessions.RefuseOption: json.RawMessage(v)}, Versions: map[string]int{sessions.RefuseOption: i}}); err != nil {
			t.Fatal(err)
		}
		if refuse(ctx) != (v == "true") {
			t.Errorf("set to %s: %v", v, !(v == "true"))
		}
	}
}

// A value that cannot be read is the last one read, and the one for that
// when none was; that is said once, and once when it is read again.
func TestTheLastValueReadIsUsed(t *testing.T) {
	ctx := context.Background()
	value, away := false, errors.New("the database is away")
	err := away
	var said []string
	read := lastBool(true, func(context.Context) (bool, error) { return value, err }, func(used bool, err error) {
		b, _ := json.Marshal([]bool{used, err != nil})
		said = append(said, string(b))
	})
	want := func(v bool, what string) {
		t.Helper()
		for range 2 {
			if read(ctx) != v {
				t.Errorf("%s: %v", what, !v)
			}
		}
	}
	want(true, "never read")
	err = nil
	want(false, "off")
	err = away
	want(false, "away, off when last read")
	err, value = nil, true
	want(true, "on")
	err, value = away, false
	want(true, "away, on when last read")
	if b, _ := json.Marshal(said); string(b) != `["[true,true]","[false,false]","[false,true]","[true,false]","[true,true]"]` {
		t.Errorf("said %s", b)
	}
	// The console stopping is no outage.
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	err = nil
	read(ctx)
	n := len(said)
	err = away
	if !read(stopped) && value || len(said) != n {
		t.Errorf("as the console stops: said %v", said[n:])
	}
}
