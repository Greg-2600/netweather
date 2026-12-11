package seed_test

import (
	"os"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/region"
	"github.com/Greg-2600/netweather/internal/schedule"
	"github.com/Greg-2600/netweather/internal/seed"
)

func TestParseCountryAnchors(t *testing.T) {
	t.Parallel()

	// A root zone is a master file: comments, directives, tabs, and optional
	// TTL/class fields. Only ccTLD NS delegations are countries.
	zone := `; IANA root zone fixture
$TTL 172800
$ORIGIN .
.			172800	IN	NS	a.root-servers.net.
ad.			172800	IN	NS	ns2.nic.ad.
ad.			172800	IN	NS	ns1.nic.ad.
ae.			172800	IN	NS	ns4.aedns.ae.
ae.			172800	IN	NS	ns3.aedns.ae.
ae.			172800	IN	NS	ns2.aedns.ae.
ae.			172800	IN	NS	ns1.aedns.ae.
com.			172800	IN	NS	a.gtld-servers.net.
uk.			172800	IN	NS	nsb.nic.uk.
uk.			172800	IN	NS	nsa.nic.uk.
example.com.		172800	IN	NS	ns1.example.com.
xn--p1ai.		172800	IN	NS	ns1.nic.xn--p1ai.
`

	got := seed.ParseCountryAnchors(zone)
	want := []struct {
		tld         string
		host        string
		country     string
		nameservers []string
	}{
		{"ad", "ns1.nic.ad", "AD", []string{"ns2.nic.ad"}},
		{"ae", "ns1.aedns.ae", "AE", []string{"ns2.aedns.ae", "ns3.aedns.ae"}},
		{"uk", "nsa.nic.uk", "GB", []string{"nsb.nic.uk"}},
		{"xn--p1ai", "ns1.nic.xn--p1ai", "RU", nil},
	}
	if len(got) != len(want) {
		t.Fatalf("anchors = %+v, want %d", got, len(want))
	}
	for i, w := range want {
		e := got[i]
		if e.ID != "cctld-"+w.tld || e.Host != w.host || e.Query != w.tld {
			t.Errorf("anchor %d = %+v, want tld %q host %q", i, e, w.tld, w.host)
		}
		if e.Country != w.country {
			t.Errorf("anchor %d country = %q, want %q", i, e.Country, w.country)
		}
		if strings.Join(e.Nameservers, ",") != strings.Join(w.nameservers, ",") {
			t.Errorf("anchor %d nameservers = %v, want %v", i, e.Nameservers, w.nameservers)
		}
		if e.Port != 53 || e.Probe != "dns" || e.Class != "country" || e.Tier != schedule.TierAnchor {
			t.Errorf("anchor %d = %+v, want a DNS country anchor", i, e)
		}
	}

	// The nameserver choice is deterministic, not file order: ns1 before ns2
	// and nsa before nsb.
	if got[0].Host != "ns1.nic.ad" || got[2].Host != "nsa.nic.uk" {
		t.Fatalf("nameserver choice is not deterministic: %+v", got)
	}
}

func TestCountryAnchorNamesAreExpanded(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"np":          "Nepal ccTLD",
		"uz":          "Uzbekistan ccTLD",
		"gb":          "United Kingdom ccTLD",
		"kp":          "North Korea ccTLD",
		"xn--wgbh1c":  "Egypt (مصر) ccTLD",
		"xn--1qqw23a": "Foshan (佛山) generic TLD",
		"zz":          "ZZ ccTLD", // newly delegated labels fall back to the code
	}
	for tld, want := range cases {
		if got := seed.CountryAnchorName(tld); got != want {
			t.Errorf("CountryAnchorName(%q) = %q, want %q", tld, got, want)
		}
	}

	// The seed itself uses the expanded names, not the opaque two-letter codes.
	zone := "np.\t172800\tIN\tNS\tns1.nic.np.\n"
	got := seed.ParseCountryAnchors(zone)
	if len(got) != 1 || got[0].Name != "Nepal ccTLD" {
		t.Fatalf("seed name = %+v, want Nepal ccTLD", got)
	}
}

func TestParseCountryAnchorsSkipsNonCountries(t *testing.T) {
	t.Parallel()

	zone := `; directives, generic and infrastructure delegations
$TTL 172800 IN NS a.root-servers.net.
.			172800	IN	NS	a.root-servers.net.
com.			172800	IN	NS	a.gtld-servers.net.
arpa.			172800	IN	NS	a.root-servers.net.
a1.			172800	IN	NS	a.root-servers.net.
a.root-servers.net.	172800	IN	A	198.41.0.4
`
	if got := seed.ParseCountryAnchors(zone); len(got) != 0 {
		t.Fatalf("anchors = %+v, want none", got)
	}

	// A malformed NS line without a dotted nameserver is not a target.
	bad := "ad.\t172800\tIN\tNS\tbroken\n"
	if got := seed.ParseCountryAnchors(bad); len(got) != 0 {
		t.Fatalf("anchors = %+v, want none for a bad NS", got)
	}
}

func TestParseCountryAnchorsRejectsMalformedNameservers(t *testing.T) {
	t.Parallel()

	// The root zone is external input. A nameserver that is not a hostname is
	// skipped rather than handed to the scheduler (THREAT_MODEL.md T33).
	cases := []string{
		"ns_bad.nic.ad",                      // underscore
		"-ns.nic.ad",                         // leading hyphen
		"ns-.nic.ad",                         // trailing hyphen
		"ns..nic.ad",                         // empty label
		"ns.nic.ad..",                        // empty label after trimming one dot
		"ns .nic.ad",                         // whitespace split makes this unusable too
		strings.Repeat("a", 64) + ".nic.ad",  // label over 63
		strings.Repeat("a.", 127) + "nic.ad", // over 253 overall
	}
	for _, ns := range cases {
		zone := "ad.\t172800\tIN\tNS\t" + ns + "\n"
		if got := seed.ParseCountryAnchors(zone); len(got) != 0 {
			t.Errorf("nameserver %q produced %+v", ns, got)
		}
	}

	// A well-formed one still parses, so the filter is not a blanket refusal.
	if got := seed.ParseCountryAnchors("ad.\t172800\tIN\tNS\tns1.nic.ad.\n"); len(got) != 1 {
		t.Fatalf("a valid nameserver was rejected: %+v", got)
	}
}

func TestParseCountryAnchorsRejectsMalformedTLDLabels(t *testing.T) {
	t.Parallel()

	// The owner name is external input too. A TLD that is not a valid label,
	// or whose generated cctld-<label> id would exceed the seed id limit, is
	// skipped instead of becoming an entry that Validate later rejects.
	cases := []string{
		"xn--.",                                // no IDN suffix
		"xn--bad_.",                            // underscore
		"xn--a-.",                              // trailing hyphen
		"xn--" + strings.Repeat("a", 60) + ".", // label over 63
		"xn--" + strings.Repeat("a", 54) + ".", // id over 63
	}
	for _, tld := range cases {
		zone := tld + "\t172800\tIN\tNS\tns1.example.test.\n"
		if got := seed.ParseCountryAnchors(zone); len(got) != 0 {
			t.Errorf("TLD %q produced %+v", tld, got)
		}
	}

	// A well-formed IDN label still parses.
	if got := seed.ParseCountryAnchors("xn--p1ai.\t172800\tIN\tNS\tns1.nic.xn--p1ai.\n"); len(got) != 1 {
		t.Fatalf("a valid IDN TLD was rejected: %+v", got)
	}
}

func readTLDFixture(t *testing.T, path string) []string {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var tlds []string
	for _, line := range strings.Split(string(raw), "\n") {
		if tld := strings.TrimSpace(line); tld != "" {
			tlds = append(tlds, tld)
		}
	}
	return tlds
}

func TestCountryCode(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"":             "",
		"ad":           "AD",
		"UK":           "GB",
		"xn--p1ai":     "RU",
		"xn--wgbh1c":   "EG",
		"xn--11b4c3d":  "XN",
		"xn--unknown":  "XN",
		"com":          "",
		"example.test": "",
	}
	for tld, want := range cases {
		if got := seed.CountryCode(tld); got != want {
			t.Errorf("CountryCode(%q) = %q, want %q", tld, got, want)
		}
	}
}

func TestIDNCountryCodeMap(t *testing.T) {
	t.Parallel()

	// Only the 61 IDN country-code TLDs from the IANA root zone database are
	// countries. Every one must map to a real ISO country that region knows.
	ccTLDs := readTLDFixture(t, "testdata/idn_cctlds.txt")
	if len(ccTLDs) != 61 {
		t.Fatalf("IDN ccTLD fixture has %d labels, want 61", len(ccTLDs))
	}
	isCountryCode := make(map[string]bool, len(ccTLDs))
	for _, tld := range ccTLDs {
		isCountryCode[tld] = true
		code := seed.CountryCode(tld)
		if code == "" || code == "XN" {
			t.Errorf("CountryCode(%q) = %q, want a real country", tld, code)
			continue
		}
		if len(code) != 2 || code != strings.ToUpper(code) {
			t.Errorf("CountryCode(%q) = %q, want a two-letter upper-case code", tld, code)
		}
		if region.ForCountry(code) == region.Unknown {
			t.Errorf("CountryCode(%q) = %q, which region does not know", tld, code)
		}
	}

	// The other IDN labels in the root zone are generic TLDs. They must keep
	// XN: a mapping for any of them would invent a country.
	all := readTLDFixture(t, "testdata/xn_tlds.txt")
	if len(all) != 151 {
		t.Fatalf("root zone IDN fixture has %d labels, want 151", len(all))
	}
	for _, tld := range all {
		if isCountryCode[tld] {
			continue
		}
		if code := seed.CountryCode(tld); code != "XN" {
			t.Errorf("IDN generic TLD %q maps to %q, want XN", tld, code)
		}
	}
}

func TestParseCountryAnchorsIDNLabels(t *testing.T) {
	t.Parallel()

	ccTLDs := readTLDFixture(t, "testdata/idn_cctlds.txt")
	isCountryCode := make(map[string]bool, len(ccTLDs))
	for _, tld := range ccTLDs {
		isCountryCode[tld] = true
	}
	all := readTLDFixture(t, "testdata/xn_tlds.txt")

	var zone strings.Builder
	for _, tld := range all {
		zone.WriteString(tld + ".\t172800\tIN\tNS\tns1.example.test.\n")
	}
	anchors := seed.ParseCountryAnchors(zone.String())
	if len(anchors) != len(all) {
		t.Fatalf("anchors = %d, want %d", len(anchors), len(all))
	}
	byQuery := make(map[string]seed.Entry, len(anchors))
	for _, a := range anchors {
		byQuery[a.Query] = a
	}
	for _, tld := range all {
		a, ok := byQuery[tld]
		if !ok {
			t.Errorf("no generated anchor for %q", tld)
			continue
		}
		if isCountryCode[tld] {
			if a.Country == "" || a.Country == "XN" {
				t.Errorf("IDN ccTLD anchor %q keeps country %q", tld, a.Country)
			}
			if !strings.HasSuffix(a.Name, " ccTLD") {
				t.Errorf("IDN ccTLD anchor %q name = %q, want a ccTLD name", tld, a.Name)
			}
			continue
		}
		if a.Country != "XN" {
			t.Errorf("IDN generic anchor %q country = %q, want XN", tld, a.Country)
		}
		if strings.Contains(a.Name, "ccTLD") {
			t.Errorf("IDN generic anchor %q name = %q, want no ccTLD", tld, a.Name)
		}
		if !strings.HasSuffix(a.Name, " generic TLD") {
			t.Errorf("IDN generic anchor %q name = %q, want a generic TLD name", tld, a.Name)
		}
	}
}
