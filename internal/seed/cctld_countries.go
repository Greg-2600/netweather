package seed

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
)

// cctldCountries maps an IDN country-code TLD label to the ISO 3166 alpha 2
// country it belongs to. Two-letter TLDs are their own country code. The table
// holds only the 61 IDN country-code TLDs from the IANA root zone database; an
// IDN generic TLD has no entry because it is not tied to a country.
//
// The data is embedded so a seed run is deterministic and offline. Regenerate
// it from the IANA root zone database when the delegation set changes.
//
//go:embed cctld_countries.json
var cctldCountriesFS embed.FS

// cctldCountryAliases carries the rare delegated label whose IANA country code
// is not the label itself. uk is the UK ccTLD but its ISO 3166 code is GB.
var cctldCountryAliases = map[string]string{
	"uk": "GB",
}

var cctldCountries = func() map[string]string {
	b, err := cctldCountriesFS.ReadFile("cctld_countries.json")
	if err != nil {
		panic(fmt.Sprintf("seed: embedded ccTLD countries: %v", err))
	}
	var countries map[string]string
	if err := json.Unmarshal(b, &countries); err != nil {
		panic(fmt.Sprintf("seed: decode ccTLD countries: %v", err))
	}
	return countries
}()

// CountryCode returns the ISO 3166 alpha 2 country for a ccTLD label. Most
// two-letter labels are already a country code; uk maps to GB because that is
// its IANA country. An IDN country-code label uses the embedded mapping. An
// IDN label outside that table is an IDN generic TLD, so it keeps the honest
// XN label rather than an invented country.
func CountryCode(tld string) string {
	label := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(tld), "."))
	if label == "" {
		return ""
	}
	if code, ok := cctldCountryAliases[label]; ok {
		return code
	}
	if strings.HasPrefix(label, "xn--") {
		if code, ok := cctldCountries[label]; ok {
			return code
		}
		return "XN"
	}
	if len(label) != 2 || label[0] < 'a' || label[0] > 'z' || label[1] < 'a' || label[1] > 'z' {
		return ""
	}
	return strings.ToUpper(label)
}
