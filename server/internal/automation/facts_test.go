package automation

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// A read that fails keeps the facts read before and when they were read,
// with why it failed beside them, for Refresh and for a script's own read
// alike; it used to replace them (owner-44). A script still gets only what
// the node says now. A read that works clears the failure.
func TestAFailedReadKeepsTheFacts(t *testing.T) {
	ctx := context.Background()
	answer := func(_, _, stdin string, out io.Writer) (int, error) {
		if stdin == FactsScript {
			_, _ = io.WriteString(out, "os.family=debian\n")
		}
		return 0, nil
	}
	refuse := func(_, _, stdin string, _ io.Writer) (int, error) {
		if stdin == FactsScript {
			return -1, errors.New("connection refused")
		}
		return 0, nil
	}
	x := &stubExec{run: answer}
	e, st := stubEngine(x, nil, nil)
	if _, err := e.CollectFacts(ctx, "local", []string{"a"}, Who{Name: "Ann"}); err != nil {
		t.Fatal(err)
	}
	was, err := st.Facts(ctx, "local")
	if err != nil || len(was) != 1 || was[0].Error != "" {
		t.Fatalf("%+v %v", was, err)
	}
	kept := func(how string, got NodeFacts) {
		t.Helper()
		if got.Facts["os.family"] != "debian" || !got.At.Equal(was[0].At) || got.Error != "connection refused" {
			t.Errorf("after %s failed: %+v, read before: %+v", how, got, was[0])
		}
	}
	x.run = refuse
	got, err := e.CollectFacts(ctx, "local", []string{"a"}, Who{Name: "Ann"})
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	kept("Refresh, as answered", got[0])
	now, _ := st.Facts(ctx, "local")
	kept("Refresh", now[0])

	x.run = answer
	if _, err := e.CollectFacts(ctx, "local", []string{"a"}, Who{Name: "Ann"}); err != nil {
		t.Fatal(err)
	}
	if was, _ = st.Facts(ctx, "local"); was[0].Error != "" || was[0].Facts["os.family"] != "debian" {
		t.Fatalf("after a read that worked: %+v", was[0])
	}
	x.run, x.calls = refuse, nil
	v := approvedText("#!/bin/sh\n# 221b:describe x\n# 221b:privilege none\n# 221b:facts os.family\necho $FACT_OS_FAMILY\n")
	r, err := e.Start(ctx, Spec{Script: "s", Version: v, Cluster: "local", Nodes: []string{"a"}, Rollout: Rollout{Mode: RolloutAll}})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, r.ID)
	now, _ = st.Facts(ctx, "local")
	kept("a script's read", now[0])
	if len(x.calls) != 2 || strings.Contains(x.calls[1], "FACT_OS_FAMILY") {
		t.Errorf("the script was given older facts: %v", x.calls)
	}
}

// Reads of one node may overlap, each kept when its batch ends: what is
// kept is the newest read that worked, and the newest failure after it.
func TestOverlappingReadsKeepTheNewest(t *testing.T) {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	worked := func(min int, v string) NodeFacts {
		return NodeFacts{Cluster: "c", Node: "n", At: at.Add(time.Duration(min) * time.Minute), Facts: map[string]string{"os.name": v}}
	}
	failed := func(min int, why string) NodeFacts {
		return NodeFacts{Cluster: "c", Node: "n", FailedAt: at.Add(time.Duration(min) * time.Minute), Error: why}
	}
	for _, c := range []struct {
		name  string
		reads []NodeFacts
		facts string
		why   string
	}{
		{"never read, then failed", []NodeFacts{failed(1, "x")}, "", "x"},
		{"worked, then failed", []NodeFacts{worked(1, "one"), failed(2, "x")}, "one", "x"},
		{"failed, then failed again", []NodeFacts{worked(1, "one"), failed(2, "x"), failed(3, "y")}, "one", "y"},
		{"failed, then worked", []NodeFacts{worked(1, "one"), failed(2, "x"), worked(3, "two")}, "two", ""},
		{"an older failure kept last", []NodeFacts{worked(3, "two"), failed(2, "x")}, "two", ""},
		{"an older answer kept last", []NodeFacts{worked(3, "two"), worked(2, "one")}, "two", ""},
		{"an answer between, kept last", []NodeFacts{worked(1, "one"), failed(3, "x"), worked(2, "two")}, "two", "x"},
	} {
		var k NodeFacts
		for _, r := range c.reads {
			k = k.with(r)
		}
		if k.Facts["os.name"] != c.facts || k.Error != c.why || (c.why == "") != k.FailedAt.IsZero() || (c.facts == "") != k.At.IsZero() || k.Node != "n" {
			t.Errorf("%s: %+v", c.name, k)
		}
	}
}
