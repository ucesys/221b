package nodessh

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/sessions"
	"github.com/ucesys/221b/server/internal/toolbox"
)

// The chart passes networkPolicy.nodeCIDRs separated by commas; an
// address alone is itself, a CIDR with host bits is its network, and a
// word that is neither is refused, so nothing wrong is said of the list.
func TestTheNodeCIDRsAreRead(t *testing.T) {
	got, err := ParseNodeCIDRs("192.168.1.0/24, 10.0.0.5,192.168.2.7/16 fd00::/8")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"192.168.1.0/24", "10.0.0.5/32", "192.168.0.0/16", "fd00::/8"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got, err := ParseNodeCIDRs(""); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	if _, err := ParseNodeCIDRs("192.168.1.0/24,nodes"); err == nil || !strings.Contains(err.Error(), `"nodes" is not a CIDR`) {
		t.Fatalf("a word: %v", err)
	}
	svc := New(Options{NodeCIDRs: got[:1]})
	if fmt.Sprint(svc.NodeCIDRs()) != "[192.168.1.0/24]" || len(New(Options{}).NodeCIDRs()) != 0 {
		t.Fatalf("the page's list: %v", svc.NodeCIDRs())
	}
	// Nothing is outside an empty list; the 4-in-6 form of an address is the address.
	cidrs := got[:1]
	for a, out := range map[string]bool{"192.168.1.32": false, "192.168.2.1": true, "::ffff:192.168.1.32": false, "fd00::1": true} {
		if outside(cidrs, netip.MustParseAddr(a)) != out {
			t.Errorf("%s outside: want %v", a, out)
		}
		if outside(nil, netip.MustParseAddr(a)) {
			t.Errorf("%s is outside no list", a)
		}
	}
}

// closedPort is a port on 127.0.0.1 that nothing listens on.
func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

// A paired node whose address is outside networkPolicy.nodeCIDRs is said
// to be, with what to add, where the session showed a bare "dial tcp …:
// i/o timeout" (owner-1; seen for 192.168.1.32 on November 26, 2026). One
// inside the list, or with none listed, keeps the message of before.
func TestANodeOutsideTheNodeCIDRsSaysSo(t *testing.T) {
	ctx := context.Background()
	ca := NewCA(nil)
	if err := ca.Load(ctx); err != nil {
		t.Fatal(err)
	}
	caPub, _, _, _, _ := ssh.ParseAuthorizedKey([]byte(ca.PublicKey()))
	node := startNode(t, caPub, "ops")
	pairings := NewPairings(&kv.Memory{})
	at := func(cidrs string) *Service {
		list, err := ParseNodeCIDRs(cidrs)
		if err != nil {
			t.Fatal(err)
		}
		return New(Options{CA: ca, Pairings: pairings, NodeCIDRs: list, NodeAddr: func(string, string) (string, error) { return "127.0.0.1", nil }, CertTTL: time.Minute})
	}
	port := closedPort(t)
	req := sessions.Request{Tool: toolbox.ToolSSHPair, Node: "worker-1", LoginUser: "ops", Port: port}
	if err := at("").Done(ctx, "local", req, "221B-HOSTKEY "+node.hostKeyLine()+"\n221B-PAIRED ops\n", "Pat"); err != nil {
		t.Fatal(err)
	}
	owner := sessions.Who{User: "pat", Name: "Pat"}
	hint := "127.0.0.1 is outside networkPolicy.nodeCIDRs: add 127.0.0.1/32 to it, or the node's subnet"

	_, _, err := at("192.168.1.0/24, 10.0.0.0/8").Dial(ctx, "local", "worker-1", owner, "s1")
	if err == nil || err.Error() != fmt.Sprintf("connecting to 127.0.0.1:%d: %s", port, hint) {
		t.Fatalf("outside: %v", err)
	}
	// The dial's own error stays underneath.
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("the cause is lost: %v", err)
	}
	// Automation counts it as unreachable, saying the same.
	if _, err := at("10.0.0.0/8").Exec(ctx, "local", "worker-1", "test", "true", true, strings.NewReader(""), &strings.Builder{}); !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), hint) {
		t.Fatalf("Automation: %v", err)
	}
	for _, cidrs := range []string{"", "127.0.0.0/8", "10.0.0.0/8,127.0.0.1"} {
		_, _, err := at(cidrs).Dial(ctx, "local", "worker-1", owner, "s2")
		if err == nil || strings.Contains(err.Error(), "networkPolicy") || !strings.HasPrefix(err.Error(), fmt.Sprintf("connecting to 127.0.0.1:%d: dial tcp", port)) {
			t.Fatalf("%q: %v", cidrs, err)
		}
	}
}

// A host whose address is outside networkPolicy.nodeCIDRs is told so
// alone, naming the host's subnet; inside, it keeps where to look.
func TestAHostOutsideTheNodeCIDRsSaysSo(t *testing.T) {
	ctx := context.Background()
	port := closedPort(t)
	hosts := NewHosts(&kv.Memory{})
	at := func(cidrs string) *Service {
		list, err := ParseNodeCIDRs(cidrs)
		if err != nil {
			t.Fatal(err)
		}
		return New(Options{CA: NewCA(nil), Pairings: NewPairings(&kv.Memory{}), Hosts: hosts, NodeCIDRs: list, Handshake: time.Second})
	}
	if _, err := at("").AddHost(ctx, Host{Cluster: "local", Name: "r740b", Address: "127.0.0.1", Port: port, LoginUser: "root"}, "Pat"); err != nil {
		t.Fatal(err)
	}
	_, err := at("192.168.1.0/24").ScanHost(ctx, "local", "r740b")
	want := fmt.Sprintf("could not reach 127.0.0.1:%d: 127.0.0.1 is outside networkPolicy.nodeCIDRs: add 127.0.0.1/32 to it, or the host's subnet", port)
	if err == nil || err.Error() != want {
		t.Fatalf("outside: %v", err)
	}
	_, err = at("127.0.0.0/8").ScanHost(ctx, "local", "r740b")
	if want := fmt.Sprintf("could not reach 127.0.0.1:%d: it refused the connection. Check that sshd runs there", port); err == nil || !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "is outside") {
		t.Fatalf("inside: %v", err)
	}
}

// A host given by name is judged by the address it was dialled at.
func TestAHostByNameIsJudgedByItsAddress(t *testing.T) {
	cidrs, _ := ParseNodeCIDRs("192.168.1.0/24")
	dialErr := &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP("10.1.2.3"), Port: 22}, Err: errors.New("i/o timeout")}
	err := policyHint(cidrs, "backup.example:22", "host", dialErr)
	if err == nil || err.Error() != "10.1.2.3 is outside networkPolicy.nodeCIDRs: add 10.1.2.3/32 to it, or the host's subnet" || !errors.Is(err, dialErr) {
		t.Fatalf("by name: %v", err)
	}
	// A name that did not resolve has no address to judge.
	if err := policyHint(cidrs, "backup.example:22", "host", &net.DNSError{Err: "no such host", Name: "backup.example"}); err != nil {
		t.Fatalf("no address: %v", err)
	}
	// IPv6 is named with /128.
	if err := policyHint(cidrs, "[fd00::7]:22", "node", dialErr); err == nil || !strings.Contains(err.Error(), "add fd00::7/128 to it, or the node's subnet") {
		t.Fatalf("IPv6: %v", err)
	}
}
