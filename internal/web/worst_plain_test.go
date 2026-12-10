package web //nolint:testpackage // white-box tests pin the list's wording and flags

import (
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
)

func TestTilePlainReasonMapsCommonCodesAndFallback(t *testing.T) {
	cases := []struct {
		name   string
		target board.Target
		want   string
	}{
		{"http timeout", board.Target{State: board.StateDown, ErrorClass: "http_timeout"}, "Request timed out"},
		{"cert expired", board.Target{State: board.StateDown, ErrorClass: "tls_cert_expired"}, "Certificate expired"},
		{"cert untrusted", board.Target{State: board.StateDegraded, ErrorClass: "tls_cert_untrusted"}, "Certificate not trusted"},
		{"cert mismatch", board.Target{State: board.StateDown, ErrorClass: "tls_cert_mismatch"}, "Certificate name mismatch"},
		{"dns timeout", board.Target{State: board.StateDown, ErrorClass: "dns_timeout"}, "DNS lookup timed out"},
		{"dns servfail", board.Target{State: board.StateDown, ErrorClass: "dns_servfail"}, "DNS server error"},
		{"dns refused", board.Target{State: board.StateDown, ErrorClass: "dns_refused"}, "DNS query refused"},
		{"dns nxdomain", board.Target{State: board.StateDown, ErrorClass: "dns_nxdomain"}, "Domain does not exist"},
		{"tcp timeout", board.Target{State: board.StateDown, ErrorClass: "tcp_timeout"}, "Connection timed out"},
		{"tcp refused", board.Target{State: board.StateDown, ErrorClass: "tcp_refused"}, "Connection refused"},
		{"bot challenge detail", board.Target{State: board.StateBlocked, Detail: "challenge: header:x-amzn-waf-action"}, "Bot check page returned"},
		{"bot challenge class", board.Target{State: board.StateBlocked, ErrorClass: "challenge: body:just a moment"}, "Bot check page returned"},
		{"fallback words", board.Target{State: board.StateDown, ErrorClass: "weird_failure_mode"}, "weird failure mode"},
		{"repeats status", board.Target{State: board.StateBlocked, ErrorClass: "blocked"}, ""},
		{"http status only", board.Target{State: board.StateDown, HTTPStatus: 451}, "HTTP 451"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tilePlainReason(tc.target); got != tc.want {
				t.Fatalf("tilePlainReason(%+v) = %q, want %q", tc.target, got, tc.want)
			}
		})
	}
}

func TestDurationLabelNamesTheState(t *testing.T) {
	cases := []struct {
		state    board.State
		duration string
		want     string
	}{
		{board.StateDown, "10d 20h", "down for 10d 20h"},
		{board.StateDegraded, "5d 18h", "degraded for 5d 18h"},
		{board.StateBlocked, "6d 0h", "blocked for 6d 0h"},
		{board.StateUnknown, "2h 05m", "for 2h 05m"},
		{board.StateUp, "2h 05m", "for 2h 05m"},
		{board.StateDown, "—", ""},
	}
	for _, tc := range cases {
		if got := durationLabel(tc.state, tc.duration); got != tc.want {
			t.Fatalf("durationLabel(%q, %q) = %q, want %q", tc.state, tc.duration, got, tc.want)
		}
	}
}

func TestDisplayFlagUsesStateForUSHubTargets(t *testing.T) {
	sf := board.Target{
		Name: "San Francisco, CA hub — city portal", Sector: "us/hub",
		Host: "www.sf.gov", Country: "unknown",
	}
	if got := displayFlag(sf); got != "us-ca" {
		t.Fatalf("displayFlag(SF hub) = %q, want us-ca", got)
	}
	if got := displayCode(sf); got != "CA" {
		t.Fatalf("displayCode(SF hub) = %q, want CA", got)
	}

	de := board.Target{Name: "German", Sector: "gov", Country: "DE"}
	if got := displayFlag(de); got != "de" {
		t.Fatalf("displayFlag(DE) = %q, want de", got)
	}
	if got := displayCode(de); got != "DE" {
		t.Fatalf("displayCode(DE) = %q, want DE", got)
	}

	malformed := board.Target{Name: "Not a hub", Sector: "us/hub", Country: "US"}
	if got := displayFlag(malformed); got != "us" {
		t.Fatalf("displayFlag(malformed hub) = %q, want the country fallback us", got)
	}
}
