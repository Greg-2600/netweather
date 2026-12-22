package region_test

import (
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/region"
)

func TestForCountryWhitespaceBoundaryAndMalformedCodes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		code string
		want string
	}{
		{"\tus\n", region.NorthAmerica},
		{" \t\n ", region.Unknown},
		{"U", region.Unknown},
		{"U S", region.Unknown},
		{"U-S", region.Unknown},
		{"U1", region.Unknown},
		{string([]byte{0xff}), region.Unknown},
	}
	for _, tc := range cases {
		if got := region.ForCountry(tc.code); got != tc.want {
			t.Errorf("ForCountry(%q) = %q, want %q", tc.code, got, tc.want)
		}
	}
}

func TestNormaliseCanonicalNamesWithWhitespaceAndCase(t *testing.T) {
	t.Parallel()

	for _, name := range region.Names {
		raw := "\t" + strings.ToUpper(name) + "\n"
		if got := region.Normalise(raw); got != name {
			t.Errorf("Normalise(%q) = %q, want %q", raw, got, name)
		}
	}
}

func TestNormaliseRejectsWhitespaceOnlyAndMalformedFilters(t *testing.T) {
	t.Parallel()

	cases := []string{
		" \t\n ",
		"north--america",
		"-europe",
		"europe-",
		"north_america",
		"Europe,Asia",
		string([]byte{0xff}),
	}
	for _, raw := range cases {
		if got := region.Normalise(raw); got != "" {
			t.Errorf("Normalise(%q) = %q, want empty string", raw, got)
		}
	}
}
