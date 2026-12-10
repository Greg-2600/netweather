package fakeinternet_test

import (
	"context"
	"net"
	"net/http"
	"testing"

	"github.com/Greg-2600/netweather/internal/fakeinternet"
	"github.com/Greg-2600/netweather/internal/probe"
)

func TestDialContextRejectsBadAddresses(t *testing.T) {
	t.Parallel()

	inet := startInternet(t)

	for _, address := range []string{
		"not-a-host-port",
		"ok.test:not-a-port",
		"elsewhere.test:443",
		"ok.test:8080",
	} {
		address := address
		t.Run(address, func(t *testing.T) {
			t.Parallel()

			conn, err := inet.DialContext(context.Background(), "tcp", address)
			if err == nil {
				_ = conn.Close()
				t.Fatalf("DialContext(%q) succeeded, want an error", address)
			}
		})
	}
}

func TestHandleHTTPSEdgeCases(t *testing.T) {
	t.Parallel()

	scenarios := []fakeinternet.Scenario{{
		Host:  "handled.test",
		TLS:   "valid",
		Delay: "2ms",
		HTTP: []fakeinternet.Response{
			{Path: "/redirect", Status: http.StatusFound, Location: "https://handled.test/ok"},
			{Path: "", Body: "default"},
		},
	}}
	inet, err := fakeinternet.Start(scenarios)
	if err != nil {
		t.Fatalf("start fake internet: %v", err)
	}
	t.Cleanup(func() { _ = inet.Close() })

	client := &http.Client{
		Transport: inet.Transport(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	t.Run("location header and explicit status", func(t *testing.T) {
		resp, err := client.Get("https://handled.test/redirect")
		if err != nil {
			t.Fatalf("get redirect: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusFound {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusFound)
		}
		if got := resp.Header.Get("Location"); got != "https://handled.test/ok" {
			t.Fatalf("Location = %q", got)
		}
	})

	t.Run("zero status defaults to 200", func(t *testing.T) {
		resp, err := client.Get("https://handled.test/")
		if err != nil {
			t.Fatalf("get default: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
		}
	})

	t.Run("unknown Host header is 404", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, "https://handled.test/", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Host = "missing.test"

		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("get unknown host: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusNotFound)
		}
	})

	t.Run("Host header with a port is matched by host", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, "https://handled.test/", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Host = "handled.test:443"

		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("get host with port: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
		}
	})
}

func TestServeDNSKeepsServingAfterAMalformedQuery(t *testing.T) {
	t.Parallel()

	inet := startInternet(t)

	conn, err := net.Dial("udp", inet.DNSAddr())
	if err != nil {
		t.Fatalf("dial dns: %v", err)
	}
	if _, err := conn.Write([]byte{0x00}); err != nil {
		_ = conn.Close()
		t.Fatalf("write malformed query: %v", err)
	}
	_ = conn.Close()

	// The responder must not exit on the unparseable datagram.
	dns := probe.NewDNS(inet.DialContext)
	res := dns.Do(context.Background(), inet.DNSAddr(), "ok.test")
	if res.Failed() {
		t.Fatalf("query after malformed packet: %s: %v", res.ErrorClass, res.Err)
	}
	if len(res.Addresses) != 1 {
		t.Fatalf("addresses = %v", res.Addresses)
	}
}
