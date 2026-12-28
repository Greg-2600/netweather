package main

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/netx"
)

// TestOutboundDialsGoThroughNetx enforces THREAT_MODEL.md's first invariant:
// production code does not open an outbound connection with a direct net.Dial
// call. The guarded dialer resolves, checks the address and port, and dials the
// checked IP; a direct dial bypasses all of that.
//
// Test files are excluded because a test may make a raw connection to prove a
// fixture is reachable, and internal/netx is the one package that is allowed to
// dial.
func TestOutboundDialsGoThroughNetx(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	dialRE := regexp.MustCompile(`\bnet\.Dial(?:Timeout|IP|TCP|UDP|Unix)?\(`)
	var offenders []string

	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == "netx" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			raw, err := os.ReadFile(path) // #nosec G304 -- repo source chosen above.
			if err != nil {
				return err
			}
			if dialRE.Match(raw) {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				offenders = append(offenders, rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	sort.Strings(offenders)
	if len(offenders) > 0 {
		t.Fatalf("direct net.Dial calls outside internal/netx: %s", strings.Join(offenders, ", "))
	}
}

// The tests below cover the dial guard edge cases from #392: IPv6 loopback and
// link-local addresses, empty or malformed hosts, invalid ports, and the exact
// boundaries of the private CIDR ranges in the internal/netx policy table.
// They are offline by construction: the resolver is a fake and the last hop is
// a spy, so a guarded dial can never reach the network.

// guardResolver is a deterministic offline stand-in for the netx resolver
// seam. Unknown hosts resolve to no addresses, which the guard must refuse
// without dialing. lookups records every host presented for resolution.
type guardResolver struct {
	addrs   map[string][]netip.Addr
	err     error
	calls   int
	lookups []string
}

func (r *guardResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.calls++
	r.lookups = append(r.lookups, host)
	if r.err != nil {
		return nil, r.err
	}
	return r.addrs[host], nil
}

// guardDialSpy stands in for the dialer's last hop. It records every address
// the guard passes and never opens a socket.
type guardDialSpy struct {
	seen []string
}

func (s *guardDialSpy) dial(_ context.Context, _, address string) (net.Conn, error) {
	s.seen = append(s.seen, address)
	return nil, nil
}

// guardDialer builds a dialer with the production policy over the offline seams.
func guardDialer(addrs map[string][]netip.Addr, spy *guardDialSpy) (*netx.Dialer, *guardResolver) {
	res := &guardResolver{addrs: addrs}
	return &netx.Dialer{Policy: netx.DefaultPolicy(), Resolver: res, Dial: spy.dial}, res
}

// TestDialGuardBlocksIPv6LoopbackAndLinkLocal pins the IPv6 half of the SSRF
// table (THREAT_MODEL.md §5.2): the loopback and link-local prefixes, their
// IPv4-mapped forms (which must be unmapped before the table), and the exact
// top edge of fe80::/10. The dial path must refuse the same literals without
// resolving or dialing, and CheckHost must drop loopback and link-local
// answers instead of returning them.
func TestDialGuardBlocksIPv6LoopbackAndLinkLocal(t *testing.T) {
	t.Parallel()

	t.Run("policy", func(t *testing.T) {
		t.Parallel()

		blocked := []struct {
			addr   string
			reason string
		}{
			{"::", "unspecified"},
			{"::1", "loopback"},
			{"::ffff:127.0.0.1", "loopback"}, // unmapped before the table
			{"fe80::1", "link-local"},
			{"febf:ffff:ffff:ffff:ffff:ffff:ffff:ffff", "link-local"}, // top of fe80::/10
			{"::ffff:169.254.169.254", "link-local"},                  // unmapped link-local
		}
		for _, tc := range blocked {
			err := netx.DefaultPolicy().CheckAddr(netip.MustParseAddr(tc.addr))
			if !errors.Is(err, netx.ErrBlocked) {
				t.Errorf("CheckAddr(%s) = %v, want ErrBlocked", tc.addr, err)
				continue
			}
			var blockedErr *netx.BlockedError
			if !errors.As(err, &blockedErr) {
				t.Errorf("CheckAddr(%s): error is not a BlockedError", tc.addr)
				continue
			}
			if blockedErr.Reason != tc.reason {
				t.Errorf("CheckAddr(%s): reason = %q, want %q", tc.addr, blockedErr.Reason, tc.reason)
			}
		}

		allowed := []string{
			"::2",                  // first address after loopback
			"fec0::1",              // just outside fe80::/10; deprecated site-local space is not in the table
			"2606:4700:4700::1111", // public control
		}
		for _, addr := range allowed {
			if err := netx.DefaultPolicy().CheckAddr(netip.MustParseAddr(addr)); err != nil {
				t.Errorf("CheckAddr(%s) = %v, want allowed", addr, err)
			}
		}
	})

	t.Run("dial path", func(t *testing.T) {
		t.Parallel()

		for _, address := range []string{
			"[::1]:443",
			"[fe80::1]:80",
			"[::ffff:127.0.0.1]:443",
			"[::ffff:169.254.169.254]:80",
		} {
			spy := &guardDialSpy{}
			d, res := guardDialer(nil, spy)

			_, err := d.DialContext(context.Background(), "tcp", address)
			if !errors.Is(err, netx.ErrBlocked) {
				t.Errorf("%s: error = %v, want ErrBlocked", address, err)
			}
			if len(spy.seen) != 0 {
				t.Errorf("%s: dial happened despite the block", address)
			}
			if res.calls != 0 {
				t.Errorf("%s: resolver ran for a literal address", address)
			}
		}
	})

	t.Run("public IPv6 dial control", func(t *testing.T) {
		t.Parallel()

		spy := &guardDialSpy{}
		d, _ := guardDialer(nil, spy)

		if _, err := d.DialContext(context.Background(), "tcp", "[2606:4700:4700::1111]:443"); err != nil {
			t.Fatalf("DialContext: %v", err)
		}
		if len(spy.seen) != 1 || spy.seen[0] != "[2606:4700:4700::1111]:443" {
			t.Fatalf("dialed %v, want [2606:4700:4700::1111]:443", spy.seen)
		}
	})

	t.Run("check host filters loopback and link-local answers", func(t *testing.T) {
		t.Parallel()

		spy := &guardDialSpy{}
		d, _ := guardDialer(map[string][]netip.Addr{
			"internal.example": {
				netip.MustParseAddr("::1"),
				netip.MustParseAddr("fe80::1"),
				netip.MustParseAddr("127.0.0.1"),
			},
		}, spy)

		allowed, err := d.CheckHost(context.Background(), "internal.example")
		if !errors.Is(err, netx.ErrBlocked) {
			t.Fatalf("CheckHost error = %v, want ErrBlocked when every answer is loopback or link-local", err)
		}
		if allowed != nil {
			t.Fatalf("CheckHost returned %v with no permitted answers", allowed)
		}
		if len(spy.seen) != 0 {
			t.Fatalf("CheckHost dialed: %v", spy.seen)
		}
	})
}

// TestDialGuardRejectsEmptyAndMalformedHosts runs host strings that must die
// at the address gate: an empty host, an unbracketed IPv6 with a port, an
// unclosed bracket, a bracketed host with no port, extra colons, and a URL
// where host:port belongs. None may reach the resolver or the dialer, and
// none may be reported as a policy refusal: malformed is a parse failure, not
// a blocked destination. An empty host passes SplitHostPort, so it must fail
// closed at resolution instead.
func TestDialGuardRejectsEmptyAndMalformedHosts(t *testing.T) {
	t.Parallel()

	for _, address := range []string{
		"",
		"::1:443",
		"[::1",
		"[::1]",
		"example.com:443:443",
		"http://example.com:443",
	} {
		spy := &guardDialSpy{}
		d, res := guardDialer(nil, spy)

		_, err := d.DialContext(context.Background(), "tcp", address)
		if err == nil {
			t.Errorf("%q: accepted a malformed address", address)
			continue
		}
		if errors.Is(err, netx.ErrBlocked) || errors.Is(err, netx.ErrBlockedPort) {
			t.Errorf("%q: malformed address reported as a policy refusal: %v", address, err)
		}
		if res.calls != 0 {
			t.Errorf("%q: resolver ran for a malformed address", address)
		}
		if len(spy.seen) != 0 {
			t.Errorf("%q: dial happened for a malformed address", address)
		}
	}

	spy := &guardDialSpy{}
	d, res := guardDialer(nil, spy)

	if _, err := d.DialContext(context.Background(), "tcp", ":443"); err == nil ||
		!strings.Contains(err.Error(), "no addresses") {
		t.Fatalf("DialContext(:443) error = %v, want a no-addresses error", err)
	}
	if len(res.lookups) != 1 || res.lookups[0] != "" {
		t.Fatalf("lookups = %q, want one empty-host lookup", res.lookups)
	}
	if len(spy.seen) != 0 {
		t.Fatalf("dial happened for an empty host: %v", spy.seen)
	}

	spy = &guardDialSpy{}
	d, res = guardDialer(nil, spy)

	if _, err := d.CheckHost(context.Background(), ""); err == nil {
		t.Fatal("CheckHost accepted an empty host")
	}
	if len(res.lookups) != 1 || res.lookups[0] != "" {
		t.Fatalf("lookups = %q, want one empty-host lookup", res.lookups)
	}
}

// TestDialGuardRejectsInvalidPorts checks the port gate on both sides: a port
// that is not a decimal number must fail parsing before the policy runs, and
// a numeric port outside the allowlist must be refused as a blocked port.
// Neither may reach the resolver or the dialer, and a parse failure must not
// be dressed up as a policy refusal.
func TestDialGuardRejectsInvalidPorts(t *testing.T) {
	t.Parallel()

	for _, address := range []string{
		"example.com:",                     // empty
		"example.com:80x",                  // trailing junk
		"example.com:0x50",                 // hex, not decimal
		"example.com:44 3",                 // interior space
		"example.com:99999999999999999999", // overflows int
	} {
		spy := &guardDialSpy{}
		d, res := guardDialer(nil, spy)

		_, err := d.DialContext(context.Background(), "tcp", address)
		if err == nil {
			t.Errorf("%q: accepted an unparseable port", address)
			continue
		}
		if errors.Is(err, netx.ErrBlockedPort) {
			t.Errorf("%q: port parse failure reported as a blocked port: %v", address, err)
		}
		if res.calls != 0 {
			t.Errorf("%q: resolver ran before port validation", address)
		}
		if len(spy.seen) != 0 {
			t.Errorf("%q: dial happened for an unparseable port", address)
		}
	}

	for _, address := range []string{
		"example.com:0",     // zero is not a service port here
		"example.com:-1",    // negative
		"example.com:22",    // SSH is excluded by design
		"example.com:3306",  // MySQL is not a probe target
		"example.com:8080",  // not in the allowlist
		"example.com:65536", // beyond the port space
	} {
		spy := &guardDialSpy{}
		d, res := guardDialer(map[string][]netip.Addr{
			"example.com": {netip.MustParseAddr("93.184.216.34")},
		}, spy)

		_, err := d.DialContext(context.Background(), "tcp", address)
		if !errors.Is(err, netx.ErrBlockedPort) {
			t.Errorf("%s: error = %v, want ErrBlockedPort", address, err)
		}
		if res.calls != 0 {
			t.Errorf("%s: resolver ran for a blocked port", address)
		}
		if len(spy.seen) != 0 {
			t.Errorf("%s: dial happened for a blocked port", address)
		}
	}
}

// TestDialGuardPrivateCIDRBoundaries walks the private and adjacent
// special-use prefixes at both edges: the first and last address of each
// range must be blocked with the documented reason, and the addresses just
// outside must pass. The dial path enforces the same table, so representative
// edges go through DialContext as well.
func TestDialGuardPrivateCIDRBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		addr    string
		blocked bool
		reason  string
	}{
		// 0.0.0.0/8 "this host on this network"
		{"1.0.0.0", false, ""},
		{"0.255.255.255", true, "unspecified"},
		// 10.0.0.0/8 private
		{"9.255.255.255", false, ""},
		{"10.0.0.0", true, "private"},
		{"10.255.255.255", true, "private"},
		{"11.0.0.0", false, ""},
		// 100.64.0.0/10 carrier-grade NAT
		{"100.63.255.255", false, ""},
		{"100.64.0.0", true, "cgnat"},
		{"100.127.255.255", true, "cgnat"},
		{"100.128.0.0", false, ""},
		// 127.0.0.0/8 loopback
		{"126.255.255.255", false, ""},
		{"127.0.0.1", true, "loopback"},
		{"127.255.255.255", true, "loopback"},
		{"128.0.0.0", false, ""},
		// 169.254.0.0/16 link-local
		{"169.253.255.255", false, ""},
		{"169.254.0.0", true, "link-local"},
		{"169.254.255.255", true, "link-local"},
		{"169.255.0.0", false, ""},
		// 172.16.0.0/12 private
		{"172.15.255.255", false, ""},
		{"172.16.0.0", true, "private"},
		{"172.31.255.255", true, "private"},
		{"172.32.0.0", false, ""},
		// 192.168.0.0/16 private
		{"192.167.255.255", false, ""},
		{"192.168.0.0", true, "private"},
		{"192.168.255.255", true, "private"},
		{"192.169.0.0", false, ""},
		// 224.0.0.0/4 multicast, then 240.0.0.0/4 reserved
		{"223.255.255.255", false, ""},
		{"224.0.0.0", true, "multicast"},
		{"239.255.255.255", true, "multicast"},
		{"240.0.0.0", true, "reserved"},
		// fc00::/7 unique-local
		{"fbff:ffff:ffff:ffff:ffff:ffff:ffff:ffff", false, ""},
		{"fc00::", true, "private"},
		{"fdff:ffff:ffff:ffff:ffff:ffff:ffff:ffff", true, "private"},
		{"fe00::", false, ""},
	}

	for _, tc := range cases {
		err := netx.DefaultPolicy().CheckAddr(netip.MustParseAddr(tc.addr))
		if tc.blocked {
			if !errors.Is(err, netx.ErrBlocked) {
				t.Errorf("CheckAddr(%s) = %v, want ErrBlocked", tc.addr, err)
				continue
			}
			var blockedErr *netx.BlockedError
			if !errors.As(err, &blockedErr) {
				t.Errorf("CheckAddr(%s): error is not a BlockedError", tc.addr)
				continue
			}
			if blockedErr.Reason != tc.reason {
				t.Errorf("CheckAddr(%s): reason = %q, want %q", tc.addr, blockedErr.Reason, tc.reason)
			}
			continue
		}
		if err != nil {
			t.Errorf("CheckAddr(%s) = %v, want allowed", tc.addr, err)
		}
	}

	// The dial path refuses the last address of each private range.
	for _, address := range []string{
		"10.255.255.255:443",
		"172.31.255.255:80",
		"192.168.255.255:443",
		"100.127.255.255:53",
	} {
		spy := &guardDialSpy{}
		d, res := guardDialer(nil, spy)

		if _, err := d.DialContext(context.Background(), "tcp", address); !errors.Is(err, netx.ErrBlocked) {
			t.Errorf("%s: error = %v, want ErrBlocked", address, err)
		}
		if res.calls != 0 || len(spy.seen) != 0 {
			t.Errorf("%s: guard advanced past the address check", address)
		}
	}

	// ... and dials the addresses just outside it, verbatim.
	for _, address := range []string{
		"9.255.255.255:443",
		"11.0.0.0:443",
		"172.15.255.255:80",
		"172.32.0.0:443",
		"192.167.255.255:443",
		"192.169.0.0:443",
		"100.63.255.255:53",
		"100.128.0.0:53",
	} {
		spy := &guardDialSpy{}
		d, _ := guardDialer(nil, spy)

		if _, err := d.DialContext(context.Background(), "tcp", address); err != nil {
			t.Errorf("%s: DialContext = %v, want the dial to proceed", address, err)
			continue
		}
		if len(spy.seen) != 1 || spy.seen[0] != address {
			t.Errorf("%s: dialed %v, want the literal itself", address, spy.seen)
		}
	}
}
