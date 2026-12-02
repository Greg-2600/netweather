package region //nolint:testpackage // white-box test iterates the unexported byCountry map

import (
	"testing"

	flagassets "github.com/Greg-2600/netweather/internal/web/flags"
)

// flagAllowlist names the codes in the shipped region map that flag-icons 7.6.0
// does not provide. They get no flag rather than a guessed or substituted
// image: AC is Ascension Island, SU is the legacy Soviet Union ccTLD, UK is the
// United Kingdom ccTLD alias for GB, and XN is an IDN ccTLD pseudo-code. The
// shipped field-trial config uses AC and UK, so those two tiles show the code
// as text without a picture.
var flagAllowlist = map[string]string{
	"AC": "Ascension Island has no flag-icons file",
	"SU": "legacy Soviet Union ccTLD has no flag-icons file",
	"UK": "United Kingdom ccTLD alias; flag-icons carries gb instead",
	"XN": "IDN ccTLD pseudo-code has no flag-icons file",
}

// TestRegionCodesHaveFlags keeps the country data and the bundled artwork in
// step. A new region code without an embedded SVG fails here unless it is
// deliberately added to the allowlist above with a reason.
func TestRegionCodesHaveFlags(t *testing.T) {
	t.Parallel()

	for code := range byCountry {
		if flagassets.Code(code) != "" {
			continue
		}
		if _, ok := flagAllowlist[code]; !ok {
			t.Errorf("region code %q has no embedded flag and is not allowlisted", code)
		}
	}
	for code := range flagAllowlist {
		if _, ok := byCountry[code]; !ok {
			t.Errorf("allowlisted flag code %q is no longer in the region map", code)
		}
		if flagassets.Code(code) != "" {
			t.Errorf("allowlisted flag code %q now has an embedded flag; remove the allowlist entry", code)
		}
	}
}
