package seed_test

import (
	"encoding/json"
	"io"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/seed"
)

// The ccTLD seed data (cctld_countries.go and cctld_names.go) is embedded from
// two JSON files so a seed run is deterministic and offline. These tests pin
// the lookup edges (known, unknown, upper and lower case, empty), the shape
// and uniqueness of the embedded entries, and the consistency between the two
// tables through the public API. No network and no clock are involved.

const (
	cctldCountriesFile = "cctld_countries.json"
	cctldNamesFile     = "cctld_names.json"
)

// loadCctldTable reads one of the embedded ccTLD data files. The test binary
// runs with the package directory as its working directory, so the bytes on
// disk here are exactly the bytes the go:embed directive ships.
func loadCctldTable(t *testing.T, file string) map[string]string {
	t.Helper()

	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	var table map[string]string
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatalf("decode %s: %v", file, err)
	}
	return table
}

// cctldJSONKeyCounts scans a flat JSON object token by token and counts every
// key occurrence. encoding/json silently collapses duplicate keys into the
// last value, so decoding into a map alone cannot prove the entries are
// unique; the token scan can.
func cctldJSONKeyCounts(t *testing.T, file string) map[string]int {
	t.Helper()

	f, err := os.Open(file)
	if err != nil {
		t.Fatalf("open %s: %v", file, err)
	}
	defer func() { _ = f.Close() }()

	counts := make(map[string]int)
	dec := json.NewDecoder(f)
	tok, err := dec.Token()
	if err != nil {
		t.Fatalf("read first token of %s: %v", file, err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		t.Fatalf("%s is not a JSON object (first token %v)", file, tok)
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read token from %s: %v", file, err)
		}
		if delim, ok := tok.(json.Delim); ok && delim == '}' {
			break
		}
		key, ok := tok.(string)
		if !ok {
			t.Fatalf("%s has a non-string key: %v", file, tok)
		}
		counts[key]++
		var value any
		if err := dec.Decode(&value); err != nil {
			t.Fatalf("read value of %q in %s: %v", key, file, err)
		}
	}
	return counts
}

// isCctldLabel reports whether label is a well-formed root-zone TLD label:
// lower-case ASCII, no dots or whitespace, either two letters or an IDN
// A-label.
func isCctldLabel(label string) bool {
	if label == "" || label != strings.TrimSpace(label) || strings.ContainsAny(label, " \t.") {
		return false
	}
	if strings.HasPrefix(label, "xn--") {
		return len(label) > len("xn--")
	}
	return len(label) == 2 &&
		label[0] >= 'a' && label[0] <= 'z' &&
		label[1] >= 'a' && label[1] <= 'z'
}

// sortedKeys returns the map keys in lexical order so failures are stable.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestCountryCodeLookups(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		want string
	}{
		// Empty input stays empty.
		{"", ""},
		{"   ", ""},
		// Known two-letter ccTLDs: lower and upper case agree, and the result
		// is the ISO 3166 alpha 2 code.
		{"ad", "AD"},
		{"AD", "AD"},
		{"Ad", "AD"},
		{"de", "DE"},
		{"np", "NP"},
		// One trailing root dot is trimmed before the lookup.
		{"np.", "NP"},
		// uk is the UK ccTLD but its IANA country code is GB.
		{"uk", "GB"},
		{"UK", "GB"},
		{"Uk.", "GB"},
		// IDN country-code labels resolve through the embedded table;
		// A-labels are case-insensitive.
		{"xn--p1ai", "RU"},
		{"XN--P1AI", "RU"},
		{"xn--wgbh1c", "EG"},
		// IDN labels outside the table are generic TLDs and keep the honest
		// XN rather than an invented country.
		{"xn--11b4c3d", "XN"},
		{"xn--not-delegated", "XN"},
		// An unknown but well-formed two-letter label keeps the honest
		// upper-case code: a newly delegated ccTLD still probes.
		{"zz", "ZZ"},
		// Labels that are not ccTLD-shaped have no country code.
		{"x", ""},
		{"abc", ""},
		{"com", ""},
		{"example.test", ""},
		{"12", ""},
		{"n-p", ""},
	}
	for _, c := range cases {
		if got := seed.CountryCode(c.in); got != c.want {
			t.Errorf("CountryCode(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCountryNameLookups(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		want string
	}{
		// Empty input has no name; the upper-case fallback of "" is "".
		{"", ""},
		// Known labels: the stored display name wins regardless of case or a
		// trailing root dot.
		{"np", "Nepal"},
		{"NP", "Nepal"},
		{"Np.", "Nepal"},
		{"uz", "Uzbekistan"},
		{"ad", "Andorra"},
		{"gb", "United Kingdom"},
		{"uk", "United Kingdom"},
		// IDN labels use the IANA translation form.
		{"xn--p1ai", "Russia (рф)"},
		{"XN--WGBH1C", "Egypt (مصر)"},
		// Unknown labels fall back to the upper-case label so a newly
		// delegated TLD still produces a usable target.
		{"zz", "ZZ"},
		{"com", "COM"},
		{"xn--not-delegated", "XN--NOT-DELEGATED"},
	}
	for _, c := range cases {
		if got := seed.CountryName(c.in); got != c.want {
			t.Errorf("CountryName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCountryAnchorNameLookups(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		want string
	}{
		// Empty input: the fallback name is empty, so the anchor keeps the
		// bare suffix. Documents the current shape.
		{"", " ccTLD"},
		// Known country labels anchor with the full name.
		{"np", "Nepal ccTLD"},
		{"NP", "Nepal ccTLD"},
		{"np.", "Nepal ccTLD"},
		{"uk", "United Kingdom ccTLD"},
		{"xn--p1ai", "Russia (рф) ccTLD"},
		// An IDN generic TLD is not a country anchor.
		{"xn--1qqw23a", "Foshan (佛山) generic TLD"},
		// Unknown labels fall back to the upper-case label with the ccTLD
		// suffix.
		{"zz", "ZZ ccTLD"},
	}
	for _, c := range cases {
		if got := seed.CountryAnchorName(c.in); got != c.want {
			t.Errorf("CountryAnchorName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCctldTableEntriesAreUniqueAndWellFormed(t *testing.T) {
	t.Parallel()

	// encoding/json silently collapses duplicate keys, so scan the raw files
	// token by token: every entry in both tables must appear exactly once.
	for _, file := range []string{cctldCountriesFile, cctldNamesFile} {
		counts := cctldJSONKeyCounts(t, file)
		if len(counts) == 0 {
			t.Errorf("%s has no entries", file)
			continue
		}
		for _, key := range sortedKeys(counts) {
			if counts[key] > 1 {
				t.Errorf("%s repeats label %q %d times", file, key, counts[key])
			}
		}
	}

	// The countries table holds exactly the 61 IDN country-code TLDs from the
	// IANA root zone database the fixtures record, each mapped to an ISO
	// 3166 alpha 2 code.
	countries := loadCctldTable(t, cctldCountriesFile)
	if len(countries) != 61 {
		t.Errorf("cctld_countries.json has %d entries, want 61", len(countries))
	}
	fixture := readTLDFixture(t, "testdata/idn_cctlds.txt")
	inFixture := make(map[string]bool, len(fixture))
	for _, tld := range fixture {
		inFixture[tld] = true
	}
	for _, label := range sortedKeys(countries) {
		if !inFixture[label] {
			t.Errorf("cctld_countries.json label %q is not in testdata/idn_cctlds.txt", label)
		}
		if !strings.HasPrefix(label, "xn--") || len(label) == len("xn--") {
			t.Errorf("cctld_countries.json label %q is not an xn-- IDN label", label)
		}
		if code := countries[label]; len(code) != 2 ||
			code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
			t.Errorf("cctld_countries.json label %q maps to %q, want an ISO 3166 alpha 2 code", label, code)
		}
	}
	for _, tld := range fixture {
		if _, ok := countries[tld]; !ok {
			t.Errorf("cctld_countries.json is missing IDN ccTLD %q", tld)
		}
	}

	// The names table: lower-case labels without dots or whitespace, either a
	// two-letter ccTLD or an IDN label, and a non-empty display name (an empty
	// name would be treated as missing by CountryName).
	names := loadCctldTable(t, cctldNamesFile)
	if len(names) == 0 {
		t.Fatal("cctld_names.json has no entries")
	}
	for _, label := range sortedKeys(names) {
		if !isCctldLabel(label) {
			t.Errorf("cctld_names.json label %q is not a two-letter or xn-- label", label)
		}
		if name := names[label]; name == "" {
			t.Errorf("cctld_names.json label %q has an empty display name", label)
		}
	}
}

func TestCctldTablesAreConsistent(t *testing.T) {
	t.Parallel()

	countries := loadCctldTable(t, cctldCountriesFile)
	names := loadCctldTable(t, cctldNamesFile)

	// Every IDN country label has a display name, resolves to its table code
	// through the public lookup, and anchors as a country (never generic).
	for _, label := range sortedKeys(countries) {
		wantCode := countries[label]
		name, ok := names[label]
		if !ok {
			t.Errorf("country label %q has no entry in cctld_names.json", label)
			continue
		}
		if got := seed.CountryCode(label); got != wantCode {
			t.Errorf("CountryCode(%q) = %q, want %q", label, got, wantCode)
		}
		if upper := strings.ToUpper(label); seed.CountryCode(upper) != wantCode {
			t.Errorf("CountryCode(%q) = %q, want %q (A-labels fold to lower case)",
				upper, seed.CountryCode(upper), wantCode)
		}
		if got := seed.CountryName(label); got != name {
			t.Errorf("CountryName(%q) = %q, want %q", label, got, name)
		}
		if got, want := seed.CountryAnchorName(label), name+" ccTLD"; got != want {
			t.Errorf("CountryAnchorName(%q) = %q, want %q", label, got, want)
		}
	}

	// Every names label resolves through the public lookups: its own name, a
	// country code that matches the countries table rules, and an anchor that
	// says ccTLD for countries and generic TLD for IDN labels outside it.
	for _, label := range sortedKeys(names) {
		name := names[label]
		if got := seed.CountryName(label); got != name {
			t.Errorf("CountryName(%q) = %q, want the stored name %q", label, got, name)
		}
		if _, isCountry := countries[label]; isCountry {
			continue
		}
		if len(label) == 2 {
			// Two-letter labels are their own country code; uk is the one
			// alias (its ISO 3166 code is GB).
			want := strings.ToUpper(label)
			if label == "uk" {
				want = "GB"
			}
			if got := seed.CountryCode(label); got != want {
				t.Errorf("CountryCode(%q) = %q, want %q", label, got, want)
			}
			if got, wantAnchor := seed.CountryAnchorName(label), name+" ccTLD"; got != wantAnchor {
				t.Errorf("CountryAnchorName(%q) = %q, want %q", label, got, wantAnchor)
			}
			continue
		}
		// An IDN label without a country entry is a generic TLD: it must keep
		// the honest XN code and must not be named as a country anchor.
		if got := seed.CountryCode(label); got != "XN" {
			t.Errorf("CountryCode(%q) = %q, want XN", label, got)
		}
		if got := seed.CountryAnchorName(label); !strings.HasSuffix(got, " generic TLD") {
			t.Errorf("CountryAnchorName(%q) = %q, want a generic TLD name", label, got)
		}
	}
}
