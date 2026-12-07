package probe_test

import (
	"context"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Greg-2600/netweather/internal/probe"
)

// countingListener counts every byte moved over the connections it accepts, in
// both directions, so a test can compare the wire cost of two handshakes.
type countingListener struct {
	net.Listener
	bytes *atomic.Int64
}

func (l *countingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &countingConn{Conn: conn, bytes: l.bytes}, nil
}

type countingConn struct {
	net.Conn
	bytes *atomic.Int64
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.bytes.Add(int64(n))
	return n, err
}

func (c *countingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.bytes.Add(int64(n))
	return n, err
}

// countingTLSServer starts a loopback TLS server whose listener counts bytes.
func countingTLSServer(tb testing.TB) (*httptest.Server, *atomic.Int64) {
	tb.Helper()

	var wire atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// The headers-only probe reads at most 2 KiB, so this is the body cost
		// a status-only field target actually pays.
		_, _ = io.WriteString(w, strings.Repeat("x", 2048))
	}))
	srv.Listener = &countingListener{Listener: srv.Listener, bytes: &wire}
	srv.StartTLS()
	tb.Cleanup(srv.Close)
	return srv, &wire
}

// transportForTest is the production transport with the test server's
// certificate trusted and connection reuse disabled, so each request proves a
// fresh handshake rather than reusing the previous connection.
func transportForTest(srv *httptest.Server, cache bool) *http.Transport {
	tr := probe.TransportForDial(nil)
	tr.DisableKeepAlives = true
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	tr.TLSClientConfig.RootCAs = pool
	if !cache {
		tr.TLSClientConfig.ClientSessionCache = nil
	}
	return tr
}

// TestHTTPTransportResumesRepeatedSessions pins the byte reduction: a probe to
// a host that was probed before resumes the TLS session instead of paying for
// the full certificate chain again. The connection itself is not reused (the
// probe interval is longer than the idle timeout), so this is resumption, not
// keep-alive.
func TestHTTPTransportResumesRepeatedSessions(t *testing.T) {
	t.Parallel()

	srv, _ := countingTLSServer(t)
	client := &http.Client{Transport: transportForTest(srv, true)}

	resumed := make([]bool, 2)
	for i := range resumed {
		resp, err := client.Get(srv.URL)
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		resumed[i] = resp.TLS != nil && resp.TLS.DidResume
	}

	if resumed[0] {
		t.Fatal("the first connection resumed a session it could not have")
	}
	if !resumed[1] {
		t.Fatal("the second connection did not resume the cached TLS session")
	}
}

// BenchmarkHTTPProbeWireBytes reports the bytes moved for a probe on a fresh TCP
// connection, with and without the production session cache. It is hermetic:
// loopback TLS only, and the same Go TLS server for both cases.
func BenchmarkHTTPProbeWireBytes(b *testing.B) {
	srv, wire := countingTLSServer(b)

	for _, tc := range []struct {
		name  string
		cache bool
	}{
		{name: "session-cache", cache: true},
		{name: "no-cache", cache: false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			inst := probe.NewHTTPWithTransport(transportForTest(srv, tc.cache))

			// Warm one session so the measured probes can resume it.
			if got := inst.Do(probe.WithHeadersOnly(context.Background()), srv.URL); got.Failed() {
				b.Fatal(got)
			}

			wire.Store(0)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if got := inst.Do(probe.WithHeadersOnly(context.Background()), srv.URL); got.Failed() {
					b.Fatal(got)
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(wire.Load())/float64(b.N), "wire-B/op")
		})
	}
}
