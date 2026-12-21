package selfcheck_test

import (
	"testing"

	"github.com/Greg-2600/netweather/internal/selfcheck"
)

// TestRedactEgressValueEmptyInput pins the empty-value guard: an empty
// egress value stays empty instead of being turned into a marker.
func TestRedactEgressValueEmptyInput(t *testing.T) {
	t.Parallel()

	if got := selfcheck.RedactEgressValue(""); got != "" {
		t.Fatalf("RedactEgressValue(%q) = %q, want %q", "", got, "")
	}
}

// TestRedactEgressValueRedactsAddresses pins the display transform for the
// shapes an egress probe stores: an "address,ASN,country" tuple and a bare
// address, in both IPv4 and IPv6 form. Only the address is hidden; the ASN
// and country pass through because VANTAGE_CHANGED still needs the tuple.
func TestRedactEgressValueRedactsAddresses(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "ipv4 tuple keeps asn and country", in: "203.0.113.9,AS7922,US", want: "[redacted],AS7922,US"},
		{name: "ipv6 tuple keeps asn and country", in: "2001:db8::1,AS64500,DE", want: "[redacted],AS64500,DE"},
		{name: "bare ipv4 address", in: "203.0.113.9", want: "[redacted]"},
		{name: "bare ipv6 address", in: "2001:db8::1", want: "[redacted]"},
		{name: "spaces around the address are trimmed", in: " 203.0.113.9 ,AS7922,US", want: "[redacted],AS7922,US"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := selfcheck.RedactEgressValue(tc.in); got != tc.want {
				t.Errorf("RedactEgressValue(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestRedactEgressValuePassesThroughNonAddresses pins the safety rule from
// redact.go: anything that does not begin with a parseable address is
// returned unchanged, so a probe detail string or an older value shape is
// never mangled.
func TestRedactEgressValuePassesThroughNonAddresses(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
	}{
		{name: "probe detail text", in: "unavailable: dial tcp: timeout"},
		{name: "hostname instead of address", in: "speed.example,AS7922,US"},
		{name: "empty leading field", in: ",AS7922,US"},
		{name: "address only in a later field", in: "AS7922,203.0.113.9"},
		{name: "comma only", in: ","},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := selfcheck.RedactEgressValue(tc.in); got != tc.in {
				t.Errorf("RedactEgressValue(%q) = %q, want it unchanged", tc.in, got)
			}
		})
	}
}

// TestRedactEgressValueRepeatedSecrets pins what happens when the same
// address shows up more than once or the transform is applied repeatedly:
// only the leading tuple position is transformed, repeated calls are
// deterministic, and re-redacting an already-redacted value is stable.
func TestRedactEgressValueRepeatedSecrets(t *testing.T) {
	t.Parallel()

	t.Run("same address twice only redacts the first field", func(t *testing.T) {
		t.Parallel()

		in := "203.0.113.9,AS7922,203.0.113.9"
		want := "[redacted],AS7922,203.0.113.9"
		if got := selfcheck.RedactEgressValue(in); got != want {
			t.Errorf("RedactEgressValue(%q) = %q, want %q", in, got, want)
		}
	})

	t.Run("repeated calls give the same answer", func(t *testing.T) {
		t.Parallel()

		in := "203.0.113.9,AS7922,US"
		first := selfcheck.RedactEgressValue(in)
		for i := range 3 {
			if got := selfcheck.RedactEgressValue(in); got != first {
				t.Fatalf("call %d = %q, want %q", i+1, got, first)
			}
		}
	})

	t.Run("redacting an already-redacted value is stable", func(t *testing.T) {
		t.Parallel()

		once := selfcheck.RedactEgressValue("203.0.113.9,AS7922,US")
		if once != "[redacted],AS7922,US" {
			t.Fatalf("first redaction = %q", once)
		}
		if twice := selfcheck.RedactEgressValue(once); twice != once {
			t.Fatalf("second redaction = %q, want %q", twice, once)
		}
	})
}
