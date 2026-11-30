package nodessh

import (
	"context"
	"reflect"
	"testing"

	"github.com/ucesys/221b/server/internal/kv"
)

// Reach lists the paired nodes and hosts with why the console connects to
// each or not, and contacts none (owner-44): not a host that is not paired,
// a key that changed, another authority, and an address outside the
// chart's networkPolicy.nodeCIDRs, for a node and a host alike.
func TestReachSaysWhyNothingIsConnectedTo(t *testing.T) {
	ctx := context.Background()
	ca := NewCA(nil)
	if err := ca.Load(ctx); err != nil {
		t.Fatal(err)
	}
	b := &kv.Memory{}
	cidrs, err := ParseNodeCIDRs("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Options{CA: ca, Pairings: NewPairings(b), Hosts: NewHosts(b), NodeCIDRs: cidrs,
		IsNode: func(_, name string) bool { return name == "n1" || name == "n2" || name == "far" },
		NodeAddr: func(_, name string) (string, error) {
			return map[string]string{"n1": "10.0.0.1", "n2": "10.0.0.2", "far": "192.168.1.32"}[name], nil
		}})
	for _, h := range []Host{
		{Name: "box", Address: "10.0.0.9", State: HostPaired},
		{Name: "pending", Address: "10.0.0.10", State: HostPending},
		{Name: "changed", Address: "10.0.0.11", State: HostPaired, Mismatch: "SHA256:other"},
		{Name: "away", Address: "192.168.1.40", State: HostPaired},
		{Name: "named", Address: "box.example", State: HostPaired},
	} {
		h.Cluster, h.Port, h.LoginUser = "local", 22, "root"
		if err := s.opts.Hosts.change(ctx, func(m map[string]Host) error { m[key("local", h.Name)] = h; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	for node, finger := range map[string]string{"n1": ca.Fingerprint(), "n2": "SHA256:another", "far": "", "box": ca.Fingerprint(), "pending": ca.Fingerprint(), "changed": ca.Fingerprint(), "away": "", "named": ""} {
		if err := s.opts.Pairings.Set(ctx, Pairing{Cluster: "local", Node: node, LoginUser: "root", Port: 22, CAFinger: finger}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.opts.Pairings.Set(ctx, Pairing{Cluster: "edge", Node: "other", LoginUser: "root", Port: 22}); err != nil {
		t.Fatal(err)
	}
	list, err := s.Reach(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Reach{}
	for _, r := range list {
		got[r.Name] = r
	}
	want := map[string]Reach{
		"n1":      {Name: "n1"},
		"n2":      {Name: "n2", Why: "paired with another authority: pair it again"},
		"far":     {Name: "far", Why: "192.168.1.32 is outside networkPolicy.nodeCIDRs: add 192.168.1.32/32 to it, or the node's subnet"},
		"box":     {Name: "box", Host: true},
		"changed": {Name: "changed", Host: true, Why: "its host key changed: check it and trust it again from the Nodes tab"},
		"away":    {Name: "away", Host: true, Why: "192.168.1.40 is outside networkPolicy.nodeCIDRs: add 192.168.1.40/32 to it, or the host's subnet"},
		"named":   {Name: "named", Host: true},
	}
	if !reflect.DeepEqual(got, want) || len(list) != len(want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	for _, c := range []struct {
		h    *Host
		p    *Pairing
		want string
	}{
		{nil, nil, "not paired for SSH: pair it from its Tools menu"},
		{&Host{State: HostPaired}, nil, "a host not paired yet: pair it from the Nodes tab"},
		{&Host{State: HostPending}, &Pairing{}, "a host not paired yet: pair it from the Nodes tab"},
		{nil, &Pairing{CAFinger: "SHA256:a"}, ""},
	} {
		if got := WhyNot(c.h, c.p, ""); got != c.want {
			t.Errorf("%+v %+v: %q", c.h, c.p, got)
		}
	}
}
