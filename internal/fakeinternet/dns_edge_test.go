package fakeinternet_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/fakeinternet"
	"github.com/Greg-2600/netweather/internal/probe"
	"golang.org/x/net/dns/dnsmessage"
)

// Edge tests for the fake resolver in dns.go (issue #465): record-type
// answers, NXDOMAIN and empty-name handling, malformed and truncated queries,
// and name case. Everything here is offline and deterministic: the pure
// answerDNS cases need no listener at all, and the wire cases talk to the
// in-process responder on 127.0.0.1 only.

// dnsQueryID packs an A or other query for name/qtype with a caller-chosen
// message ID, so a test can prove the responder echoes the ID instead of
// answering with a constant.
func dnsQueryID(t *testing.T, name string, qtype dnsmessage.Type, id uint16) []byte {
	t.Helper()

	n, err := dnsmessage.NewName(name)
	if err != nil {
		t.Fatalf("new name %q: %v", name, err)
	}
	msg := dnsmessage.Message{
		Header: dnsmessage.Header{ID: id, RecursionDesired: true},
		Questions: []dnsmessage.Question{{
			Name: n, Type: qtype, Class: dnsmessage.ClassINET,
		}},
	}
	raw, err := msg.Pack()
	if err != nil {
		t.Fatalf("pack query %q: %v", name, err)
	}
	return raw
}

func TestAnswerDNSEdgeQueries(t *testing.T) {
	t.Parallel()

	inet := fakeinternet.NewTestInternet(map[string]fakeinternet.Scenario{
		"ok.test":     {Host: "ok.test"},
		"custom.test": {Host: "custom.test", A: []string{"192.0.2.5"}},
		"bad.test":    {Host: "bad.test", A: []string{"not-an-ip"}},
		"v6.test":     {Host: "v6.test", AAAAOnly: true},
	}, nil)

	tests := []struct {
		name      string
		qname     string
		qtype     dnsmessage.Type
		id        uint16
		wantRCode dnsmessage.RCode
		wantA     netip.Addr // invalid means no A answer is expected
	}{
		{
			name:      "A answer is loopback with the query echoed",
			qname:     "ok.test.",
			qtype:     dnsmessage.TypeA,
			id:        0xBEEF,
			wantRCode: dnsmessage.RCodeSuccess,
			wantA:     netip.MustParseAddr("127.0.0.1"),
		},
		{
			name:      "A answer carries the scenario address",
			qname:     "custom.test.",
			qtype:     dnsmessage.TypeA,
			id:        7,
			wantRCode: dnsmessage.RCodeSuccess,
			wantA:     netip.MustParseAddr("192.0.2.5"),
		},
		{
			name:      "A answer with an unparseable address is SERVFAIL",
			qname:     "bad.test.",
			qtype:     dnsmessage.TypeA,
			id:        7,
			wantRCode: dnsmessage.RCodeServerFailure,
		},
		{
			name:      "AAAA query is NODATA for a host that has A records",
			qname:     "custom.test.",
			qtype:     dnsmessage.TypeAAAA,
			id:        7,
			wantRCode: dnsmessage.RCodeSuccess,
		},
		{
			name:      "AAAA query is NODATA for an AAAA-only host",
			qname:     "v6.test.",
			qtype:     dnsmessage.TypeAAAA,
			id:        7,
			wantRCode: dnsmessage.RCodeSuccess,
		},
		{
			name:      "MX query is NODATA",
			qname:     "ok.test.",
			qtype:     dnsmessage.TypeMX,
			id:        7,
			wantRCode: dnsmessage.RCodeSuccess,
		},
		{
			name:      "CNAME query is NODATA",
			qname:     "ok.test.",
			qtype:     dnsmessage.TypeCNAME,
			id:        7,
			wantRCode: dnsmessage.RCodeSuccess,
		},
		{
			name:      "unknown host is NXDOMAIN",
			qname:     "absent.test.",
			qtype:     dnsmessage.TypeA,
			id:        7,
			wantRCode: dnsmessage.RCodeNameError,
		},
		{
			name:  "root name is NXDOMAIN",
			qname: ".",
			qtype: dnsmessage.TypeA,
			id:    7,
			// LoadScenarios refuses an empty host, so the empty name can
			// never be in the table and must degrade to NXDOMAIN.
			wantRCode: dnsmessage.RCodeNameError,
		},
		{
			name:  "mixed-case qname misses because matching is verbatim",
			qname: "OK.TEST.",
			qtype: dnsmessage.TypeA,
			id:    7,
			// The responder looks the wire qname up as-is; real clients are
			// safe because probe.DNS lower-cases the name before the wire
			// (see TestDNSProbeNormalisesTheQNameCase).
			wantRCode: dnsmessage.RCodeNameError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reply := fakeinternet.AnswerDNS(inet, dnsQueryID(t, tc.qname, tc.qtype, tc.id))
			if reply == nil {
				t.Fatal("answerDNS() = nil, want a reply")
			}

			var got dnsmessage.Message
			if err := got.Unpack(reply); err != nil {
				t.Fatalf("unpack reply: %v", err)
			}
			if got.ID != tc.id {
				t.Fatalf("ID = %d, want the query ID %d echoed", got.ID, tc.id)
			}
			if !got.Response || !got.RecursionAvailable {
				t.Fatalf("header flags = response %v, recursion available %v, want both true",
					got.Response, got.RecursionAvailable)
			}
			if len(got.Questions) != 1 {
				t.Fatalf("questions = %d, want the question echoed", len(got.Questions))
			}
			if q := got.Questions[0]; q.Name.String() != tc.qname || q.Type != tc.qtype {
				t.Fatalf("question = %q/%v, want %q/%v", q.Name.String(), q.Type, tc.qname, tc.qtype)
			}

			if got.RCode != tc.wantRCode {
				t.Fatalf("RCode = %v, want %v", got.RCode, tc.wantRCode)
			}
			if tc.wantA.IsValid() {
				if len(got.Answers) != 1 {
					t.Fatalf("answers = %d, want 1", len(got.Answers))
				}
				answer := got.Answers[0]
				if answer.Header.Name.String() != tc.qname {
					t.Fatalf("answer name = %q, want the queried %q", answer.Header.Name.String(), tc.qname)
				}
				if answer.Header.Type != dnsmessage.TypeA || answer.Header.Class != dnsmessage.ClassINET {
					t.Fatalf("answer type/class = %v/%v, want A/INET", answer.Header.Type, answer.Header.Class)
				}
				if answer.Header.TTL != 60 {
					t.Fatalf("answer TTL = %d, want 60", answer.Header.TTL)
				}
				a, ok := answer.Body.(*dnsmessage.AResource)
				if !ok {
					t.Fatalf("answer body = %T, want *dnsmessage.AResource", answer.Body)
				}
				if addr := netip.AddrFrom4(a.A); addr != tc.wantA {
					t.Fatalf("answer = %v, want %v", addr, tc.wantA)
				}
				return
			}
			if len(got.Answers) != 0 {
				t.Fatalf("answers = %d, want none (NODATA or error)", len(got.Answers))
			}
		})
	}
}

func TestAnswerDNSDropsMalformedAndTruncatedQueries(t *testing.T) {
	t.Parallel()

	inet := fakeinternet.NewTestInternet(map[string]fakeinternet.Scenario{
		"ok.test": {Host: "ok.test"},
	}, nil)

	// A valid query for ok.test, cut at points inside the name, the qtype,
	// and the qclass. answerDNS must drop every one instead of answering or
	// panicking.
	full := dnsQueryID(t, "ok.test.", dnsmessage.TypeA, 7)
	tests := []struct {
		name  string
		query []byte
	}{
		{name: "empty datagram", query: nil},
		{name: "single stray byte", query: []byte{0x00}},
		{name: "header without questions", query: packQuery(t, dnsmessage.Message{
			Header: dnsmessage.Header{ID: 9},
		})},
		{name: "truncated inside the qname", query: full[:14]},
		{name: "truncated before the name terminator", query: full[:20]},
		{name: "truncated before the qclass", query: full[:23]},
		{name: "truncated by one byte", query: full[:len(full)-1]},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if reply := fakeinternet.AnswerDNS(inet, tc.query); reply != nil {
				t.Fatalf("answerDNS(%x) = %x, want it dropped", tc.query, reply)
			}
		})
	}
}

func TestServeDNSAnswersEdgeQueriesOnLoopback(t *testing.T) {
	t.Parallel()

	inet := startInternet(t)

	conn, err := net.Dial("udp", inet.DNSAddr())
	if err != nil {
		t.Fatalf("dial dns: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	query := func(t *testing.T, name string, qtype dnsmessage.Type, id uint16) {
		t.Helper()
		if _, err := conn.Write(dnsQueryID(t, name, qtype, id)); err != nil {
			t.Fatalf("write query %q: %v", name, err)
		}
	}
	readReply := func(t *testing.T) dnsmessage.Message {
		t.Helper()
		buf := make([]byte, 1500)
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatalf("read reply: %v", err)
		}
		var msg dnsmessage.Message
		if err := msg.Unpack(buf[:n]); err != nil {
			t.Fatalf("unpack reply: %v", err)
		}
		return msg
	}

	// The subtests below share one UDP connection, so they run in sequence:
	// in parallel they would race for each other's replies.
	t.Run("a valid query is answered over the wire", func(t *testing.T) {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		query(t, "ok.test.", dnsmessage.TypeA, 0xABCD)

		got := readReply(t)
		if got.ID != 0xABCD {
			t.Fatalf("ID = %d, want the query ID echoed", got.ID)
		}
		if got.RCode != dnsmessage.RCodeSuccess || len(got.Answers) != 1 {
			t.Fatalf("rcode/answers = %v/%d, want success with one answer", got.RCode, len(got.Answers))
		}
		a, ok := got.Answers[0].Body.(*dnsmessage.AResource)
		if !ok {
			t.Fatalf("answer body = %T, want *dnsmessage.AResource", got.Answers[0].Body)
		}
		if addr := netip.AddrFrom4(a.A); addr != netip.MustParseAddr("127.0.0.1") {
			t.Fatalf("answer = %v, want the loopback listener", addr)
		}
	})

	t.Run("a mixed-case qname misses the table", func(t *testing.T) {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		query(t, "OK.TEST.", dnsmessage.TypeA, 7)

		// The scenario table is lower case and the responder matches the
		// wire qname verbatim, so this is an NXDOMAIN, not an answer.
		got := readReply(t)
		if got.RCode != dnsmessage.RCodeNameError {
			t.Fatalf("RCode = %v, want NXDOMAIN", got.RCode)
		}
	})

	t.Run("the root name is NXDOMAIN", func(t *testing.T) {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		query(t, ".", dnsmessage.TypeA, 7)

		got := readReply(t)
		if got.RCode != dnsmessage.RCodeNameError {
			t.Fatalf("RCode = %v, want NXDOMAIN", got.RCode)
		}
	})

	t.Run("a truncated datagram gets no reply and the server survives", func(t *testing.T) {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		full := dnsQueryID(t, "ok.test.", dnsmessage.TypeA, 7)
		if _, err := conn.Write(full[:14]); err != nil {
			t.Fatalf("write truncated query: %v", err)
		}

		// The responder drops the unparseable datagram without answering.
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		buf := make([]byte, 1500)
		_, err := conn.Read(buf)
		if err == nil {
			t.Fatal("the responder answered a truncated query, want silence")
		}
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("read after truncated query = %v, want a deadline timeout", err)
		}

		// It must keep serving after the dropped datagram.
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		query(t, "ok.test.", dnsmessage.TypeA, 8)
		got := readReply(t)
		if got.RCode != dnsmessage.RCodeSuccess || len(got.Answers) != 1 {
			t.Fatalf("rcode/answers = %v/%d, want success with one answer after the drop",
				got.RCode, len(got.Answers))
		}
	})
}

func TestDNSProbeNormalisesTheQNameCase(t *testing.T) {
	t.Parallel()

	inet := startInternet(t)
	dns := probe.NewDNS(inet.DialContext)

	// The probe lower-cases the qname before it goes on the wire, so a
	// mixed-case target name still resolves against the fake table.
	res := dns.Do(context.Background(), inet.DNSAddr(), "OK.TEST")
	if res.Failed() {
		t.Fatalf("OK.TEST: %s: %v", res.ErrorClass, res.Err)
	}
	if len(res.Addresses) != 1 || res.Addresses[0].String() != "127.0.0.1" {
		t.Fatalf("addresses = %v, want the fake listener", res.Addresses)
	}

	// The fake resolver never answers AAAA, so Do6 is NODATA for every name.
	res = dns.Do6(context.Background(), inet.DNSAddr(), "ok.test")
	if res.ErrorClass != "dns_nodata" {
		t.Fatalf("AAAA class = %q, want dns_nodata (%v)", res.ErrorClass, res.Err)
	}
}
