package fakeinternet_test

import (
	"bytes"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/fakeinternet"
)

// socks.go is the fake internet's minimal SOCKS5 CONNECT forwarder: the real
// netx.Socks5 client negotiates against it in production-shaped tests. The
// scripted-conn coverage in coverage_errors_test.go drives the read-failure
// paths without a peer; these tests cover the protocol edges over real
// loopback sockets instead: greeting and auth method negotiation, unsupported
// request versions and commands, the domain, IPv4 and IPv6 address types end
// to end (including bytes echoed back through the forwarder), and truncated
// handshakes. Everything stays on 127.0.0.1 or ::1; no external network is
// touched.

// socksGreeting is the standard "version 5, one method: no auth" greeting.
var socksGreeting = []byte{5, 1, 0}

// socksNoAuthReply is the server's fixed greeting reply: no auth, always.
var socksNoAuthReply = []byte{5, 0}

// socksSuccessReply is the fixed 10-byte CONNECT success reply.
var socksSuccessReply = []byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}

// rejectReply builds the fixed 10-byte SOCKS5 failure reply with the given
// status code.
func rejectReply(code byte) []byte {
	return []byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0}
}

// startSOCKSInternet starts one fake internet with no fake hosts and returns
// its SOCKS5 listener's address.
func startSOCKSInternet(t *testing.T) string {
	t.Helper()
	inet, err := fakeinternet.Start(nil)
	if err != nil {
		t.Fatalf("start fake internet: %v", err)
	}
	t.Cleanup(func() { _ = inet.Close() })
	return inet.SOCKSAddr()
}

// dialSOCKS opens one loopback connection to the SOCKS5 forwarder with a
// deadline, so a stalled handshake fails the test instead of hanging.
func dialSOCKS(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial socks: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// readSOCKSReply reads exactly n bytes from the server and fails the test on
// any read error or short read.
func readSOCKSReply(t *testing.T, conn net.Conn, n int) []byte {
	t.Helper()
	got := make([]byte, n)
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read %d-byte reply: %v", n, err)
	}
	return got
}

// tcpConnOf returns conn as a *net.TCPConn so a test can half-close the
// write side; the dialer in these tests always produces one.
func tcpConnOf(t *testing.T, conn net.Conn) *net.TCPConn {
	t.Helper()
	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		t.Fatalf("conn type = %T, want *net.TCPConn", conn)
	}
	return tcpConn
}

// TestSOCKSGreetingChoosesNoAuth pins the greeting: whatever methods the
// client offers, the server answers with method 0 (no auth), because the
// fake forwarder exists for the local Tor sidecar profile.
func TestSOCKSGreetingChoosesNoAuth(t *testing.T) {
	t.Parallel()

	socksAddr := startSOCKSInternet(t)

	tests := []struct {
		name     string
		greeting []byte
	}{
		{name: "no auth only", greeting: []byte{5, 1, 0}},
		{name: "no auth alongside username-password", greeting: []byte{5, 2, 0, 2}},
		{name: "username-password only", greeting: []byte{5, 1, 2}},
		{name: "no methods offered", greeting: []byte{5, 0}},
		{name: "several methods offered", greeting: []byte{5, 3, 0, 1, 2}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			conn := dialSOCKS(t, socksAddr)
			if _, err := conn.Write(tc.greeting); err != nil {
				t.Fatalf("write greeting: %v", err)
			}
			got := readSOCKSReply(t, conn, len(socksNoAuthReply))
			if !bytes.Equal(got, socksNoAuthReply) {
				t.Fatalf("greeting reply = % x, want % x", got, socksNoAuthReply)
			}
		})
	}
}

// TestSOCKSTruncatedGreetingClosesConnection: a greeting that never arrives
// in full gets no reply at all; the server closes the connection instead.
func TestSOCKSTruncatedGreetingClosesConnection(t *testing.T) {
	t.Parallel()

	socksAddr := startSOCKSInternet(t)

	tests := []struct {
		name  string
		write []byte
	}{
		{name: "version byte only", write: []byte{5}},
		{name: "method count promises more bytes", write: []byte{5, 3, 'a'}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			conn := dialSOCKS(t, socksAddr)
			if _, err := conn.Write(tc.write); err != nil {
				t.Fatalf("write greeting: %v", err)
			}
			if err := tcpConnOf(t, conn).CloseWrite(); err != nil {
				t.Fatalf("close write side: %v", err)
			}

			got := make([]byte, 1)
			n, err := conn.Read(got)
			if n > 0 {
				t.Fatalf("server replied % x to a truncated greeting", got[:n])
			}
			if err == nil {
				t.Fatal("connection stayed open, want it closed")
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				t.Fatalf("read timed out waiting for close: %v", err)
			}
		})
	}
}

// TestSOCKSRequestHeaderRejections covers the request line: a wrong version,
// any command other than CONNECT, an empty domain name, and a request that
// never arrives are all refused without a connection attempt.
func TestSOCKSRequestHeaderRejections(t *testing.T) {
	t.Parallel()

	socksAddr := startSOCKSInternet(t)

	tests := []struct {
		name       string
		request    []byte // bytes after the greeting; empty means send nothing more
		closeWrite bool   // half-close after the greeting to truncate the request
		want       []byte
	}{
		{
			name:    "unsupported request version",
			request: []byte{4, 1, 0, 1},
			want:    rejectReply(7),
		},
		{
			name:    "bind command",
			request: []byte{5, 2, 0, 1},
			want:    rejectReply(7),
		},
		{
			name:    "udp associate command",
			request: []byte{5, 3, 0, 1},
			want:    rejectReply(7),
		},
		{
			name:    "empty domain name",
			request: []byte{5, 1, 0, 3, 0, 0x01, 0xbb},
			want:    rejectReply(5),
		},
		{
			name:       "truncated request header",
			closeWrite: true,
			want:       rejectReply(7),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			conn := dialSOCKS(t, socksAddr)
			out := append(append([]byte{}, socksGreeting...), tc.request...)
			if _, err := conn.Write(out); err != nil {
				t.Fatalf("write greeting and request: %v", err)
			}
			if got := readSOCKSReply(t, conn, len(socksNoAuthReply)); !bytes.Equal(got, socksNoAuthReply) {
				t.Fatalf("greeting reply = % x, want % x", got, socksNoAuthReply)
			}
			if tc.closeWrite {
				if err := tcpConnOf(t, conn).CloseWrite(); err != nil {
					t.Fatalf("close write side: %v", err)
				}
			}
			got := readSOCKSReply(t, conn, len(tc.want))
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("reply = % x, want % x", got, tc.want)
			}
		})
	}
}

// startEchoServer starts a listener that echoes every byte it receives back.
// The second return value reports whether it could start; a host without the
// address family simply cannot serve that case.
func startEchoServer(t *testing.T, network, address string) (string, bool) {
	t.Helper()
	ln, err := net.Listen(network, address)
	if err != nil {
		return "", false
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	return ln.Addr().String(), true
}

// TestSOCKSLoopbackTargetsEcho runs the CONNECT end to end for the IPv4 and
// IPv6 address types: a loopback target is dialled directly, the success
// reply is returned, and bytes written after it are echoed back through the
// forwarder.
func TestSOCKSLoopbackTargetsEcho(t *testing.T) {
	t.Parallel()

	v4Addr, v4OK := startEchoServer(t, "tcp", "127.0.0.1:0")
	if !v4OK {
		t.Fatal("cannot listen on 127.0.0.1:0")
	}
	v6Addr, _ := startEchoServer(t, "tcp", "[::1]:0")

	socksAddr := startSOCKSInternet(t)

	tests := []struct {
		name   string
		atyp   byte
		addr   []byte
		target string
	}{
		{
			name:   "IPv4 loopback",
			atyp:   1,
			addr:   net.IPv4(127, 0, 0, 1).To4(),
			target: v4Addr,
		},
		{
			name:   "IPv6 loopback",
			atyp:   4,
			addr:   net.ParseIP("::1").To16(),
			target: v6Addr,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.target == "" {
				t.Skip("no loopback listener available for this address family")
			}
			_, portText, err := net.SplitHostPort(tc.target)
			if err != nil {
				t.Fatalf("split target %q: %v", tc.target, err)
			}
			port, err := strconv.Atoi(portText)
			if err != nil {
				t.Fatalf("target port %q: %v", portText, err)
			}

			conn := dialSOCKS(t, socksAddr)
			if _, err := conn.Write(socksGreeting); err != nil {
				t.Fatalf("write greeting: %v", err)
			}
			if got := readSOCKSReply(t, conn, len(socksNoAuthReply)); !bytes.Equal(got, socksNoAuthReply) {
				t.Fatalf("greeting reply = % x, want % x", got, socksNoAuthReply)
			}

			request := []byte{5, 1, 0, tc.atyp}
			request = append(request, tc.addr...)
			request = append(request, byte(port>>8), byte(port))
			if _, err := conn.Write(request); err != nil {
				t.Fatalf("write request: %v", err)
			}
			if got := readSOCKSReply(t, conn, len(socksSuccessReply)); !bytes.Equal(got, socksSuccessReply) {
				t.Fatalf("connect reply = % x, want % x", got, socksSuccessReply)
			}

			const payload = "ping"
			if _, err := conn.Write([]byte(payload)); err != nil {
				t.Fatalf("write payload: %v", err)
			}
			if got := readSOCKSReply(t, conn, len(payload)); string(got) != payload {
				t.Fatalf("echo = %q, want %q", got, payload)
			}
		})
	}
}
