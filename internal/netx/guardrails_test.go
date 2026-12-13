package netx_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/netx"
)

// TestSocks5RejectsProxyWithoutHost pins the empty-host half of the proxy
// address check. A valid port with no host is still unusable, and the failure
// must name the missing host rather than reaching the SOCKS library.
func TestSocks5RejectsProxyWithoutHost(t *testing.T) {
	t.Parallel()

	if _, err := netx.Socks5(":9050"); err == nil || !strings.Contains(err.Error(), "has no host") {
		t.Fatalf("Socks5(:9050) error = %v, want the missing-host error", err)
	}
}

// TestCheckHostPropagatesResolverFailure pins the error path before the
// address filter. A resolver failure is a visibility failure, not an empty
// answer, so it must be returned as-is rather than becoming "all answers
// blocked" or a nil list.
func TestCheckHostPropagatesResolverFailure(t *testing.T) {
	t.Parallel()

	res := &fakeResolver{err: errors.New("resolver down")}
	d := &netx.Dialer{Policy: netx.DefaultPolicy(), Resolver: res}

	allowed, err := d.CheckHost(context.Background(), "example.com")
	if err == nil || !strings.Contains(err.Error(), "resolver down") {
		t.Fatalf("CheckHost error = %v, want the resolver failure", err)
	}
	if allowed != nil {
		t.Fatalf("CheckHost returned %v with a failed resolver", allowed)
	}
	if res.calls != 1 {
		t.Fatalf("resolver calls = %d, want 1", res.calls)
	}
}

// TestTrustedPeerRejectsUnparseablePeer pins the parse failure in the trusted
// prefix check. A malformed peer address must never be trusted, and ClientIP
// must fall back to it verbatim instead of choosing a forwarded entry.
func TestTrustedPeerRejectsUnparseablePeer(t *testing.T) {
	t.Parallel()

	trusted := prefixes(t, "10.0.0.0/8")
	if netx.TrustedPeer("not-an-ip:443", trusted) {
		t.Fatal("an unparseable peer address was trusted")
	}
	if got := netx.ClientIP("not-an-ip:443", "198.51.100.7", trusted); got != "not-an-ip" {
		t.Fatalf("ClientIP = %q, want the unparseable peer", got)
	}
}
