//nolint:testpackage // white-box tests drive the raw ICMP transport through an in-memory conn.
package probe

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

type scriptedTraceConn struct {
	reply       []byte
	peer        net.Addr
	ttl         int
	setErr      error
	writeErr    error
	readErr     error
	deadlineErr error
	closeErr    error
	wrote       []byte
	addr        net.Addr
	deadline    time.Time
	closed      bool
}

func (f *scriptedTraceConn) SetTTL(ttl int) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.ttl = ttl
	return nil
}

func (f *scriptedTraceConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	f.wrote = append([]byte(nil), b...)
	f.addr = addr
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return len(b), nil
}

func (f *scriptedTraceConn) ReadFrom(b []byte) (int, net.Addr, error) {
	if f.readErr != nil {
		return 0, nil, f.readErr
	}
	peer := f.peer
	if peer == nil {
		peer = &net.IPAddr{IP: net.IPv4(10, 0, 0, 1)}
	}
	return copy(b, f.reply), peer, nil
}

func (f *scriptedTraceConn) SetReadDeadline(t time.Time) error {
	f.deadline = t
	return f.deadlineErr
}

func (f *scriptedTraceConn) Close() error {
	f.closed = true
	return f.closeErr
}

func echoBytes(t *testing.T, typ ipv4.ICMPType, id, seq int) []byte {
	t.Helper()

	payload, err := (&icmp.Message{
		Type: typ,
		Body: &icmp.Echo{ID: id, Seq: seq, Data: []byte("netweather")},
	}).Marshal(nil)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

// quotedEcho builds the original datagram an ICMP time-exceeded quotes: a
// 20-byte IPv4 header followed by the first eight bytes of our echo request.
func quotedEcho(t *testing.T, id, seq int) []byte {
	t.Helper()

	echo := echoBytes(t, ipv4.ICMPTypeEcho, id, seq)
	if len(echo) < 8 {
		t.Fatalf("echo request is only %d bytes", len(echo))
	}
	quoted := make([]byte, 20, 20+len(echo))
	quoted[0] = 0x45 // IPv4, IHL 5
	binary.BigEndian.PutUint16(quoted[2:4], uint16(len(quoted)+len(echo)))
	return append(quoted, echo[:8]...)
}

func timeExceeded(t *testing.T, quoted []byte) []byte {
	t.Helper()

	payload, err := (&icmp.Message{
		Type: ipv4.ICMPTypeTimeExceeded,
		Body: &icmp.TimeExceeded{Data: quoted},
	}).Marshal(nil)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestICMPTraceSendsAndReadsItsOwnHops(t *testing.T) {
	t.Parallel()

	dst := netip.MustParseAddr("192.0.2.9")
	replyFrom := netip.MustParseAddr("10.0.0.1")
	fake := &scriptedTraceConn{
		reply: timeExceeded(t, quotedEcho(t, 42, 3)),
		peer:  &net.IPAddr{IP: net.IP(replyFrom.AsSlice())},
	}
	trace := &icmpTrace{conn: fake}

	if err := trace.SetTTL(3); err != nil {
		t.Fatalf("SetTTL: %v", err)
	}
	if fake.ttl != 3 {
		t.Fatalf("ttl = %d, want 3", fake.ttl)
	}

	if err := trace.SendEcho(dst, 42, 3); err != nil {
		t.Fatalf("SendEcho: %v", err)
	}
	sent, err := icmp.ParseMessage(1, fake.wrote)
	if err != nil {
		t.Fatalf("sent payload is not ICMP: %v", err)
	}
	if sent.Type != ipv4.ICMPTypeEcho {
		t.Fatalf("sent type = %v, want echo request", sent.Type)
	}
	echo, ok := sent.Body.(*icmp.Echo)
	if !ok || echo.ID != 42 || echo.Seq != 3 || string(echo.Data) != "netweather" {
		t.Fatalf("sent echo = %+v", sent.Body)
	}
	if ip, ok := fake.addr.(*net.IPAddr); !ok || !ip.IP.Equal(net.IP(dst.AsSlice())) {
		t.Fatalf("sent to %v, want %s", fake.addr, dst)
	}

	deadline := time.Now().Add(time.Second)
	from, msg, err := trace.Recv(deadline)
	if err != nil {
		t.Fatalf("Recv time-exceeded: %v", err)
	}
	if from != replyFrom || msg.Kind != "time_exceeded" {
		t.Fatalf("hop = (%s, %+v)", from, msg)
	}
	if !fake.deadline.Equal(deadline) {
		t.Fatalf("read deadline = %v, want %v", fake.deadline, deadline)
	}

	fake.reply = echoBytes(t, ipv4.ICMPTypeEchoReply, 42, 3)
	fake.peer = &net.IPAddr{IP: net.IP(dst.AsSlice())}
	from, msg, err = trace.Recv(deadline)
	if err != nil {
		t.Fatalf("Recv echo-reply: %v", err)
	}
	if from != dst || msg.Kind != "echo_reply" || msg.ID != 42 || msg.Seq != 3 {
		t.Fatalf("reply = (%s, %+v)", from, msg)
	}

	if err := trace.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !fake.closed {
		t.Fatal("Close did not close the conn")
	}
}

func TestICMPTraceIgnoresRepliesFromOtherProbes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		reply []byte
	}{
		{"another id", timeExceeded(t, quotedEcho(t, 7, 3))},
		{"another seq", timeExceeded(t, quotedEcho(t, 42, 2))},
		{"truncated quote", timeExceeded(t, []byte{0x45, 0x00})},
		{"unparseable", []byte{0x00}},
		{"another echo reply", echoBytes(t, ipv4.ICMPTypeEchoReply, 7, 3)},
		{"unrelated type", echoBytes(t, ipv4.ICMPTypeDestinationUnreachable, 42, 3)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			trace := &icmpTrace{conn: &scriptedTraceConn{reply: tc.reply}}
			if err := trace.SendEcho(netip.MustParseAddr("192.0.2.9"), 42, 3); err != nil {
				t.Fatal(err)
			}
			_, msg, err := trace.Recv(time.Now().Add(time.Second))
			if err != nil {
				t.Fatalf("Recv: %v", err)
			}
			if msg.Kind != "other" {
				t.Fatalf("message = %+v, want kind other", msg)
			}
		})
	}
}

func TestICMPTraceReportsSocketErrors(t *testing.T) {
	t.Parallel()

	want := errors.New("socket failed")
	trace := &icmpTrace{conn: &scriptedTraceConn{setErr: want}}
	if err := trace.SetTTL(4); !errors.Is(err, want) || !strings.Contains(err.Error(), "trace set ttl 4") {
		t.Fatalf("SetTTL error = %v", err)
	}

	trace = &icmpTrace{conn: &scriptedTraceConn{writeErr: want}}
	if err := trace.SendEcho(netip.MustParseAddr("192.0.2.9"), 42, 3); !errors.Is(err, want) || !strings.Contains(err.Error(), "trace send echo") {
		t.Fatalf("SendEcho error = %v", err)
	}

	trace = &icmpTrace{conn: &scriptedTraceConn{deadlineErr: want}}
	if _, _, err := trace.Recv(time.Now().Add(time.Second)); !errors.Is(err, want) {
		t.Fatalf("Recv deadline error = %v", err)
	}

	trace = &icmpTrace{conn: &scriptedTraceConn{readErr: want}}
	if _, _, err := trace.Recv(time.Now().Add(time.Second)); !errors.Is(err, want) {
		t.Fatalf("Recv read error = %v", err)
	}

	trace = &icmpTrace{conn: &scriptedTraceConn{closeErr: want}}
	if err := trace.Close(); !errors.Is(err, want) {
		t.Fatalf("Close error = %v", err)
	}
}

func TestQuotedEchoMatchesRejectsMalformedQuotes(t *testing.T) {
	t.Parallel()

	for _, quoted := range [][]byte{
		nil,
		{0x45},
		{0x44, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		quotedEcho(t, 42, 3)[:24],
	} {
		if quotedEchoMatches(quoted, 42, 3) {
			t.Fatalf("accepted a malformed quote: %x", quoted)
		}
	}

	// A quoted datagram carrying something other than an echo is not ours.
	quoted := make([]byte, 20)
	quoted[0] = 0x45
	quoted = append(quoted, echoBytes(t, ipv4.ICMPTypeEchoReply, 42, 3)[:8]...)
	if quotedEchoMatches(quoted, 42, 3) {
		t.Fatal("accepted a quoted echo reply as an echo request")
	}
}
