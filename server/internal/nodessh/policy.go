package nodessh

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

// The console's network policy lets it open SSH connections only inside
// networkPolicy.nodeCIDRs when the chart lists any (SSH-09). A node or
// host outside them times out with a bare "dial tcp …: i/o timeout"
// (seen on 221b, November 26, 2026, for r740b at 192.168.1.32), so a
// connection that fails to such an address says so instead (owner-1).

// ParseNodeCIDRs reads the chart's networkPolicy.nodeCIDRs as the chart
// passes them (SSH_NODE_CIDRS): separated by commas or spaces. Empty is
// none, which the chart reads as every address. One that is not a CIDR
// (or an address, taken as itself alone) is an error, and then the
// console says nothing about the list rather than something wrong.
func ParseNodeCIDRs(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		p, err := netip.ParsePrefix(f)
		if err != nil {
			a, aerr := netip.ParseAddr(f)
			if aerr != nil {
				return nil, fmt.Errorf("networkPolicy.nodeCIDRs: %q is not a CIDR", f)
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// NodeCIDRs are the chart's networkPolicy.nodeCIDRs this console knows,
// for the page to mark the nodes outside them; empty when it lists none.
func (s *Service) NodeCIDRs() []string {
	out := make([]string, 0, len(s.opts.NodeCIDRs))
	for _, p := range s.opts.NodeCIDRs {
		out = append(out, p.String())
	}
	return out
}

// outside says whether an address is outside the CIDRs listed; with none
// listed nothing is outside.
func outside(cidrs []netip.Prefix, a netip.Addr) bool {
	if len(cidrs) == 0 || !a.IsValid() {
		return false
	}
	a = a.Unmap()
	for _, p := range cidrs {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// outsidePolicy is a connection that failed to an address outside
// networkPolicy.nodeCIDRs: it names the list and what to add to it. The
// dial's own error stays underneath, for errors.Is.
type outsidePolicy struct {
	addr netip.Addr
	// what is "node" or "host".
	what  string
	cause error
}

func (e outsidePolicy) Error() string {
	return fmt.Sprintf("%s is outside networkPolicy.nodeCIDRs: add %s to it, or the %s's subnet", e.addr, netip.PrefixFrom(e.addr, e.addr.BitLen()), e.what)
}

func (e outsidePolicy) Unwrap() error { return e.cause }

// policyHint is the dial's error with the hint, when the address it
// failed to (as given, or as its name resolved) is outside the CIDRs;
// else nil.
func policyHint(cidrs []netip.Prefix, hostPort, what string, err error) error {
	if len(cidrs) == 0 {
		return nil
	}
	var a netip.Addr
	host, _, _ := net.SplitHostPort(hostPort)
	if ip, perr := netip.ParseAddr(host); perr == nil {
		a = ip
	} else {
		// A host given by name: the address it was dialled at.
		var oe *net.OpError
		if errors.As(err, &oe) {
			if ta, ok := oe.Addr.(*net.TCPAddr); ok {
				a, _ = netip.AddrFromSlice(ta.IP)
			}
		}
	}
	a = a.Unmap()
	if !outside(cidrs, a) {
		return nil
	}
	return outsidePolicy{addr: a, what: what, cause: err}
}
