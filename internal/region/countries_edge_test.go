// Tests for the generated country table in countries.go, exercised through
// the exported ForCountry lookup. They are deterministic and offline: no
// network, no fixtures, only the shipped table and its normalisation rules.

package region_test

import (
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/region"
)

// TestForCountryUnknownCodes covers codes the generated table does not know.
// An unmapped code is reported as Unknown; it is never guessed or folded into
// a real continent.
func TestForCountryUnknownCodes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		code string
	}{
		{"unassigned AA", "AA"},
		{"unassigned ZZ", "ZZ"},
		{"unassigned QQ", "QQ"},
		{"three letter code", "USA"},
		{"three letter iso alpha-3", "DEU"},
		{"single letter", "U"},
		{"digits only", "12"},
		{"digit in code", "U2"},
		{"punctuation inside", "U.S"},
		{"hyphen inside", "U-S"},
		{"nul byte", "\x00"},
		{"invalid utf-8 byte", string([]byte{0xff})},
		{"flag emoji is not a code", "\U0001f1fa\U0001f1f8"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := region.ForCountry(tc.code); got != region.Unknown {
				t.Errorf("ForCountry(%q) = %q, want %q", tc.code, got, region.Unknown)
			}
		})
	}
}

// TestForCountryCaseHandling checks that case never changes the answer: the
// lookup upper-cases before matching, so config and query strings in any case
// agree with the table.
func TestForCountryCaseHandling(t *testing.T) {
	t.Parallel()

	cases := []struct {
		code string
		want string
	}{
		{"US", region.NorthAmerica},
		{"us", region.NorthAmerica},
		{"Us", region.NorthAmerica},
		{"uS", region.NorthAmerica},
		{"DE", region.Europe},
		{"de", region.Europe},
		{"dE", region.Europe},
		{"JP", region.Asia},
		{"jp", region.Asia},
		{"Jp", region.Asia},
		{"BR", region.SouthAmerica},
		{"br", region.SouthAmerica},
		{"bR", region.SouthAmerica},
		{"ZA", region.Africa},
		{"za", region.Africa},
		{"zA", region.Africa},
		{"AU", region.Oceania},
		{"au", region.Oceania},
		{"aU", region.Oceania},
		{"AQ", region.Antarctica},
		{"aq", region.Antarctica},
		// ccTLD aliases follow the same rule.
		{"UK", region.Europe},
		{"uk", region.Europe},
		{"Uk", region.Europe},
		// Codes the table maps to Unknown stay Unknown in any case.
		{"XN", region.Unknown},
		{"xn", region.Unknown},
		{"SU", region.Unknown},
		{"su", region.Unknown},
	}
	for _, tc := range cases {
		if got := region.ForCountry(tc.code); got != tc.want {
			t.Errorf("ForCountry(%q) = %q, want %q", tc.code, got, tc.want)
		}
	}
}

// TestForCountryWhitespace covers surrounding whitespace normalisation and
// the boundary where whitespace is inside the code and must not be collapsed.
func TestForCountryWhitespace(t *testing.T) {
	t.Parallel()

	cases := []struct {
		code string
		want string
	}{
		{" US", region.NorthAmerica},
		{"US ", region.NorthAmerica},
		{"\tUS\n", region.NorthAmerica},
		{"\r\n BR \r\n", region.SouthAmerica},
		{"  \tDE\t  ", region.Europe},
		{"\u00a0JP\u00a0", region.Asia}, // NBSP trims like an ASCII space
		// Whitespace inside the code is not a separator to collapse.
		{"U S", region.Unknown},
		{"\tU\tS", region.Unknown},
		{"US JP", region.Unknown},
	}
	for _, tc := range cases {
		if got := region.ForCountry(tc.code); got != tc.want {
			t.Errorf("ForCountry(%q) = %q, want %q", tc.code, got, tc.want)
		}
	}
}

// TestForCountryEmptyInput checks that every empty-after-trim shape reports
// Unknown instead of panicking, matching, or returning an empty string.
func TestForCountryEmptyInput(t *testing.T) {
	t.Parallel()

	cases := []string{
		"",
		" ",
		"\t",
		"\n",
		"\r",
		"\v",
		"\f",
		"\r\n",
		" \t\n\r ",
		"\u0085", // NEL trims like an ASCII space
		"\u00a0", // NBSP trims like an ASCII space
	}
	for _, code := range cases {
		if got := region.ForCountry(code); got != region.Unknown {
			t.Errorf("ForCountry(%q) = %q, want %q", code, got, region.Unknown)
		}
	}
}

// TestForCountryEveryLetterPairIsAValidName walks the full aa-zz code space
// and checks the table never invents a label: every answer is one of the
// shipped region names, and case never changes it.
func TestForCountryEveryLetterPairIsAValidName(t *testing.T) {
	t.Parallel()

	known := make(map[string]bool, len(region.Names))
	for _, name := range region.Names {
		known[name] = true
	}
	for a := 'a'; a <= 'z'; a++ {
		for b := 'a'; b <= 'z'; b++ {
			lower := string([]rune{a, b})
			upper := strings.ToUpper(lower)
			gotLower := region.ForCountry(lower)
			gotUpper := region.ForCountry(upper)
			if !known[gotLower] {
				t.Fatalf("ForCountry(%q) = %q, which is not a region name", lower, gotLower)
			}
			if gotLower != gotUpper {
				t.Fatalf("ForCountry(%q) = %q but ForCountry(%q) = %q", lower, gotLower, upper, gotUpper)
			}
		}
	}
}
