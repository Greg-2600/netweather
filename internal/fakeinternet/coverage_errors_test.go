package fakeinternet_test

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/fakeinternet"
	"golang.org/x/net/dns/dnsmessage"
)

// scriptedConn feeds fixed bytes to a handler and records writes, so the
// protocol error paths run without a network or a real peer.
type scriptedConn struct {
	chunks    [][]byte
	writes    int
	failWrite int
}

func (c *scriptedConn) Read(p []byte) (int, error) {
	for len(c.chunks) > 0 && len(c.chunks[0]) == 0 {
		c.chunks = c.chunks[1:]
	}
	if len(c.chunks) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.chunks[0])
	c.chunks[0] = c.chunks[0][n:]
	return n, nil
}

func (c *scriptedConn) Write(p []byte) (int, error) {
	c.writes++
	if c.writes == c.failWrite {
		return 0, errors.New("scripted write failure")
	}
	return len(p), nil
}

func (c *scriptedConn) Close() error        { return nil }
func (c *scriptedConn) LocalAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

func (c *scriptedConn) RemoteAddr() net.Addr             { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (c *scriptedConn) SetDeadline(time.Time) error      { return nil }
func (c *scriptedConn) SetReadDeadline(time.Time) error  { return nil }
func (c *scriptedConn) SetWriteDeadline(time.Time) error { return nil }

func TestLoadScenariosMissingFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "absent.yaml")
	_, err := fakeinternet.LoadScenarios(path)
	if err == nil {
		t.Fatal("a missing scenarios file was accepted")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error = %v, want it to wrap os.ErrNotExist", err)
	}
}

func TestHandleSOCKSErrorPaths(t *testing.T) {
	t.Parallel()

	greeting := []byte{5, 1, 0}
	tests := []struct {
		name      string
		chunks    [][]byte
		failWrite int
	}{
		{
			name:   "methods read fails",
			chunks: [][]byte{{5, 2}},
		},
		{
			name:      "greeting write fails",
			chunks:    [][]byte{greeting},
			failWrite: 1,
		},
		{
			name:   "ipv4 address read fails",
			chunks: [][]byte{greeting, {5, 1, 0, 1, 127}},
		},
		{
			name:   "domain length read fails",
			chunks: [][]byte{greeting, {5, 1, 0, 3}},
		},
		{
			name:   "domain bytes read fails",
			chunks: [][]byte{greeting, {5, 1, 0, 3, 4, 'a', 'b'}},
		},
		{
			name:   "ipv6 address read fails",
			chunks: [][]byte{greeting, {5, 1, 0, 4, 0, 0}},
		},
		{
			name:   "port read fails",
			chunks: [][]byte{greeting, {5, 1, 0, 3, 1, 'a'}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			inet := fakeinternet.NewTestInternet(nil, nil)
			conn := &scriptedConn{chunks: tc.chunks, failWrite: tc.failWrite}
			fakeinternet.HandleSOCKS(inet, conn)

			if tc.failWrite == 1 && conn.writes != 1 {
				t.Fatalf("writes = %d, want the greeting write attempted once", conn.writes)
			}
		})
	}
}

func TestHandleSOCKSReplyWriteFails(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	accepted := make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			_ = conn.Close()
		}
		close(accepted)
	}()

	inet := fakeinternet.NewTestInternet(
		map[string]fakeinternet.Scenario{"ok.test": {Host: "ok.test"}}, ln)
	conn := &scriptedConn{
		chunks: [][]byte{
			{5, 1, 0},
			{5, 1, 0, 3, 7, 'o', 'k', '.', 't', 'e', 's', 't', 0x01, 0xbb},
		},
		failWrite: 2,
	}
	fakeinternet.HandleSOCKS(inet, conn)

	select {
	case <-accepted:
	case <-time.After(3 * time.Second):
		t.Fatal("the SOCKS connector did not reach the mapped listener")
	}
	if conn.writes != 2 {
		t.Fatalf("writes = %d, want the success reply attempted once", conn.writes)
	}
}

func TestStartWithoutScenariosRejectsUnknownSNI(t *testing.T) {
	t.Parallel()

	inet, err := fakeinternet.Start(nil)
	if err != nil {
		t.Fatalf("start fake internet: %v", err)
	}
	t.Cleanup(func() { _ = inet.Close() })

	dialer := &net.Dialer{Timeout: 3 * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp", inet.HTTPSAddr(), &tls.Config{
		ServerName:         "missing.test",
		InsecureSkipVerify: true, // the server, not the client, must reject this
		MinVersion:         tls.VersionTLS12,
	})
	if err == nil {
		_ = conn.Close()
		t.Fatal("a TLS handshake with no matching certificate succeeded")
	}
}

// stubPacketConn drives the DNS loop with one query and a failing write.
type stubPacketConn struct {
	reads [][]byte
}

func (c *stubPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	if len(c.reads) == 0 {
		return 0, nil, io.EOF
	}
	n := copy(p, c.reads[0])
	c.reads = c.reads[1:]
	return n, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5353}, nil
}

func (c *stubPacketConn) WriteTo([]byte, net.Addr) (int, error) {
	return 0, errors.New("scripted write failure")
}

func (c *stubPacketConn) Close() error                     { return nil }
func (c *stubPacketConn) LocalAddr() net.Addr              { return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (c *stubPacketConn) SetDeadline(time.Time) error      { return nil }
func (c *stubPacketConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stubPacketConn) SetWriteDeadline(time.Time) error { return nil }

func TestServeDNSStopsWhenTheReplyCannotBeWritten(t *testing.T) {
	t.Parallel()

	inet := fakeinternet.NewTestInternet(
		map[string]fakeinternet.Scenario{"ok.test": {Host: "ok.test"}}, nil)
	conn := &stubPacketConn{reads: [][]byte{dnsQuery(t, "ok.test.", dnsmessage.TypeA)}}

	done := make(chan struct{})
	go func() {
		fakeinternet.ServeDNS(inet, conn)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("serveDNS kept looping after the reply write failed")
	}
}
