package vantagegeo_test

import (
	"testing"

	"github.com/Greg-2600/netweather/internal/vantagegeo"
)

func TestFromVantage(t *testing.T) {
	cases := map[string]string{
		"tor-de":      vantagegeo.Europe,
		"tor-jp":      vantagegeo.Asia,
		"tor-au":      vantagegeo.Oceania,
		"tor-sg":      vantagegeo.Asia,
		"tor-cl":      vantagegeo.SouthAmerica,
		"tor-mx":      vantagegeo.NorthAmerica,
		"tor-za":      vantagegeo.Africa,
		"local":       vantagegeo.Unknown,
		"tor":         vantagegeo.Unknown,
		"tor-us-west": vantagegeo.Unknown,
		"":            vantagegeo.Unknown,
		"tor-qq":      vantagegeo.Unknown,
	}
	for id, want := range cases {
		if got := vantagegeo.FromVantage(id); got != want {
			t.Errorf("FromVantage(%q) = %q, want %q", id, got, want)
		}
	}
	if got := vantagegeo.Country("tor-de"); got != "DE" {
		t.Errorf("Country(tor-de) = %q", got)
	}
	for _, id := range []string{"local", "tor", "tor-qq"} {
		if got := vantagegeo.Country(id); got != "" {
			t.Errorf("Country(%q) = %q, want empty", id, got)
		}
	}
}

func TestFromVantageNormalizesCaseAndSpace(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"TOR-DE":   vantagegeo.Europe,
		" Tor-Jp ": vantagegeo.Asia,
		"tor-AU":   vantagegeo.Oceania,
		"de":       vantagegeo.Europe,
		"  de  ":   vantagegeo.Europe,
		"tor-":     vantagegeo.Unknown,
		"tor-d":    vantagegeo.Unknown,
		"tor-usa":  vantagegeo.Unknown,
		"zz":       vantagegeo.Unknown,
		"   ":      vantagegeo.Unknown,
		"not-a-cc": vantagegeo.Unknown,
	}
	for id, want := range cases {
		if got := vantagegeo.FromVantage(id); got != want {
			t.Errorf("FromVantage(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestCountryOnlyReportsVerifiedTorCodes(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"tor-de":   "DE",
		"TOR-JP":   "JP",
		" Tor-Au ": "AU",
		"tor-za":   "ZA",
		// A bare country code is not a verified vantage label.
		"de": "",
		// Malformed suffixes are rejected before the continent lookup.
		"tor-":    "",
		"tor-d":   "",
		"tor-usa": "",
		"tor-1a":  "",
		"tor-qq":  "",
		// Unpinned and blank ids carry no country.
		"local": "",
		"tor":   "",
		"":      "",
		"   ":   "",
	}
	for id, want := range cases {
		if got := vantagegeo.Country(id); got != want {
			t.Errorf("Country(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestEdgeCasesAndMalformations(t *testing.T) {
	t.Parallel()

	// Additional boundary values, extreme malformations, whitespace padding,
	// unicode/non-ASCII inputs, length boundaries, and unusual formatting.
	fromVantageCases := map[string]string{
		"\t\n":             vantagegeo.Unknown,
		"tor-de\n":         vantagegeo.Europe,  // TrimSpace handles newline on id
		"tor-d e":          vantagegeo.Unknown, // Space inside cc
		"tor-12":           vantagegeo.Unknown, // Digits
		"tor-🇺🇸":           vantagegeo.Unknown, // Unicode flag emojis
		"tor-abcdef":       vantagegeo.Unknown, // Long suffix
		"TOR-US-WEST-EAST": vantagegeo.Unknown, // Multiple components
		"-de":              vantagegeo.Unknown, // Missing prefix
		"tor--de":          vantagegeo.Unknown, // Double hyphen
		"tOr-fR":           vantagegeo.Europe,  // Mixed case prefix
	}
	for id, want := range fromVantageCases {
		if got := vantagegeo.FromVantage(id); got != want {
			t.Errorf("FromVantage(%q) = %q, want %q", id, got, want)
		}
	}

	countryCases := map[string]string{
		"\t\n":       "",
		"tor-de\n":   "DE",
		"tor-d e":    "",
		"tor-12":     "",
		"tor-🇺🇸":     "",
		"tor-abcdef": "",
		"-de":        "",
		"tor--de":    "",
		"tOr-fR":     "FR",
	}
	for id, want := range countryCases {
		if got := vantagegeo.Country(id); got != want {
			t.Errorf("Country(%q) = %q, want %q", id, got, want)
		}
	}
}
