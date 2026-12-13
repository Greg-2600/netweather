package shipped_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	shipped "github.com/Greg-2600/netweather/config"
	"github.com/Greg-2600/netweather/internal/config"
)

func targetByID(t *testing.T, f *config.File, id string) *config.Target {
	t.Helper()
	for i := range f.Targets {
		if f.Targets[i].ID == id {
			return &f.Targets[i]
		}
	}
	t.Fatalf("%s is missing from the field-trial fleet", id)
	return nil
}

func TestFieldtrialCorridorsUseAtlasAnchors(t *testing.T) {
	t.Parallel()

	f, err := shipped.FieldtrialFile()
	if err != nil {
		t.Fatalf("FieldtrialFile: %v", err)
	}
	for _, c := range f.Corridors {
		if len(c.Endpoints) != 2 {
			t.Fatalf("%s has %d endpoints, want near and far", c.ID, len(c.Endpoints))
		}
		for i, endpoint := range c.Endpoints {
			if !strings.Contains(endpoint, ".anchors.atlas.ripe.net:443") {
				t.Fatalf("%s endpoint %d = %q, want a RIPE Atlas anchor on 443", c.ID, i, endpoint)
			}
		}
		if !strings.HasPrefix(c.Via, "tor:") || len(c.Via) != len("tor:CC") {
			t.Fatalf("%s via = %q, want a Tor exit country", c.ID, c.Via)
		}
	}
}

func TestFieldtrialFileIsTheFullFleet(t *testing.T) {
	t.Parallel()

	f, err := shipped.FieldtrialFile()
	if err != nil {
		t.Fatalf("FieldtrialFile: %v", err)
	}
	if len(f.Targets) != 1002 {
		t.Fatalf("targets = %d, want the 1002-target fleet", len(f.Targets))
	}
	if len(f.Corridors) != 10 {
		t.Fatalf("corridors = %d, want the ten field-trial corridors", len(f.Corridors))
	}
	for _, target := range f.Targets {
		if target.ID == "" || target.Class == "" || target.Probe == "" {
			t.Fatalf("incomplete shipped target: %+v", target)
		}
		if target.Class == "country" && target.Probe == "dns" {
			if len(target.Nameservers) > 2 {
				t.Fatalf("%s has %d fallback nameservers", target.ID, len(target.Nameservers))
			}
		}
	}

	raw, err := os.ReadFile("../internal/seed/testdata/idn_cctlds.txt")
	if err != nil {
		t.Fatalf("read IDN ccTLD fixture: %v", err)
	}
	idnCC := make(map[string]bool)
	for _, line := range strings.Split(string(raw), "\n") {
		if tld := strings.TrimSpace(line); tld != "" {
			idnCC[tld] = true
		}
	}
	for _, target := range f.Targets {
		if target.Class != "country" || target.Probe != "dns" {
			continue
		}
		if !strings.HasPrefix(target.QName, "xn--") {
			if target.Country == "" || strings.EqualFold(target.Country, "XN") {
				t.Fatalf("%s keeps the placeholder country %q", target.ID, target.Country)
			}
			continue
		}
		if idnCC[target.QName] {
			if target.Country == "" || strings.EqualFold(target.Country, "XN") {
				t.Fatalf("IDN ccTLD %s has country %q, want a real country", target.ID, target.Country)
			}
			if strings.Contains(target.Name, "generic TLD") {
				t.Fatalf("IDN ccTLD %s is named %q", target.ID, target.Name)
			}
			continue
		}
		if !strings.EqualFold(target.Country, "XN") {
			t.Fatalf("IDN generic TLD %s has country %q, want XN", target.ID, target.Country)
		}
		if strings.Contains(target.Name, "ccTLD") {
			t.Fatalf("IDN generic TLD %s is named %q", target.ID, target.Name)
		}
	}
}

func TestBotWallTargetsUseRobotsTxt(t *testing.T) {
	t.Parallel()

	f, err := shipped.FieldtrialFile()
	if err != nil {
		t.Fatalf("FieldtrialFile: %v", err)
	}
	for _, id := range []string{
		"svc-booking",
		"svc-reddit",
		"svc-wayfair",
		"svc-microsoft",
		"svc-airbnb",
		"svc-amazon",
	} {
		if got := targetByID(t, f, id).Path; got != "/robots.txt" {
			t.Errorf("%s path = %q, want /robots.txt", id, got)
		}
	}
}

func TestTorFriendlySwaps(t *testing.T) {
	t.Parallel()

	f, err := shipped.FieldtrialFile()
	if err != nil {
		t.Fatalf("FieldtrialFile: %v", err)
	}

	swaps := []struct {
		id     string
		host   string
		sector string
	}{
		{"svc-allianceair", "www.allianceair.in", "airline"},
		{"svc-npmregistry", "registry.npmjs.org", "developer"},
		{"svc-edinburgh", "www.ed.ac.uk", "education"},
		{"svc-uwa", "www.uwa.edu.au", "education"},
		{"svc-uwaterloo", "uwaterloo.ca", "education"},
		{"svc-gcis", "www.gcis.gov.za", "government"},
		{"svc-wto", "www.wto.org", "government"},
		{"svc-qwant", "www.qwant.com", "news"},
		{"svc-magenta", "www.magenta.at", "telecom"},
		{"svc-a1group", "www.a1.group", "telecom"},
		{"svc-o2uk", "www.o2.co.uk", "telecom"},
		{"svc-amaysim", "www.amaysim.com.au", "telecom"},
		{"svc-free", "www.free.fr", "telecom"},
		{"svc-claro", "www.claro.com.br", "telecom"},
		{"svc-iinet", "www.iinet.net.au", "telecom"},
		{"svc-halifax", "www.halifax.co.uk", "financial/banking"},
		{"svc-rbc", "www.rbc.com", "financial/banking"},
		{"svc-virginmoney", "www.virginmoney.com", "financial/banking"},
		{"svc-natwest", "www.natwest.com", "financial/banking"},
		{"svc-postman", "www.postman.com", "developer"},
		{"svc-otto", "www.otto.de", "retail"},
		{"svc-unc", "www.unc.edu", "education"},
		{"svc-uchicagomed", "www.uchicagomedicine.org", "health"},
		{"svc-sfmta", "www.sfmta.com", "us/hub"},
		{"svc-epb", "www.epb.com", "us/hub"},
		{"svc-mdmta", "www.mta.maryland.gov", "us/hub"},
		{"svc-soundtransit", "www.soundtransit.org", "us/hub"},
	}
	for _, swap := range swaps {
		target := targetByID(t, f, swap.id)
		if target.Host != swap.host || target.Sector != swap.sector {
			t.Errorf("%s = host %q sector %q, want %s %s",
				swap.id, target.Host, target.Sector, swap.host, swap.sector)
		}
	}

	old := []string{
		"svc-akasa", "svc-npm", "svc-oxford", "svc-unimelb", "svc-acer",
		"svc-govza", "svc-oecd", "svc-ecosia", "svc-a1austria", "svc-a1bulgaria",
		"svc-vodafone", "svc-vodafoneau", "svc-airtelin", "svc-americamovil",
		"svc-att", "svc-ally", "svc-amex", "svc-bbva", "svc-barclays",
		"svc-atlassian", "svc-aldi", "svc-asus", "svc-anthropic", "svc-ap",
		"svc-adidas", "svc-akamai", "svc-anz",
	}
	for _, id := range old {
		for i := range f.Targets {
			if f.Targets[i].ID == id {
				t.Errorf("retired target %s is still in the fleet", id)
			}
		}
	}
}

func TestNewServiceTargetsAndCertificateCanary(t *testing.T) {
	t.Parallel()

	f, err := shipped.FieldtrialFile()
	if err != nil {
		t.Fatalf("FieldtrialFile: %v", err)
	}

	sars := targetByID(t, f, "svc-sars")
	if sars.Host != "www.sars.gov.za" || sars.Sector != "government" {
		t.Fatalf("svc-sars = host %q sector %q, want www.sars.gov.za government", sars.Host, sars.Sector)
	}
	ku := targetByID(t, f, "svc-ku")
	if ku.Host != "www.ku.ac.ke" || ku.Sector != "education" {
		t.Fatalf("svc-ku = host %q sector %q, want www.ku.ac.ke education", ku.Host, ku.Sector)
	}
	uonbi := targetByID(t, f, "svc-uonbi")
	if uonbi.Host != "www.uonbi.ac.ke" {
		t.Fatalf("svc-uonbi host = %q, want www.uonbi.ac.ke", uonbi.Host)
	}
}

func TestHoustonAirportTargetUsesTheVerifiedHost(t *testing.T) {
	t.Parallel()

	f, err := shipped.FieldtrialFile()
	if err != nil {
		t.Fatalf("FieldtrialFile: %v", err)
	}
	found := false
	for _, target := range f.Targets {
		if target.ID == "svc-american" {
			found = true
			if target.Host != "www.fly2houston.com" {
				t.Fatalf("svc-american host = %q, want www.fly2houston.com", target.Host)
			}
		}
	}
	if !found {
		t.Fatal("svc-american is missing from the field-trial fleet")
	}
}

// TestFieldtrialGeneratorMatchesShippedServices pins the curated service table
// in scripts/gen_fieldtrial_targets.py to the shipped fleet. The generator is
// the documented way to rebuild the field-trial config, so a target swap that
// only edits the YAML would be undone by the next regeneration.
func TestFieldtrialGeneratorMatchesShippedServices(t *testing.T) {
	t.Parallel()

	f, err := shipped.FieldtrialFile()
	if err != nil {
		t.Fatalf("FieldtrialFile: %v", err)
	}
	raw, err := os.ReadFile("../scripts/gen_fieldtrial_targets.py")
	if err != nil {
		t.Fatalf("read generator: %v", err)
	}
	text := string(raw)

	type service struct {
		name   string
		host   string
		sector string
	}
	generated := make(map[string]service)
	serviceLine := regexp.MustCompile(`^\("([^"]*)", "([^"]*)", "([^"]*)", "([^"]*)"\),$`)
	for _, line := range strings.Split(pythonBlock(t, text, "SERVICES: list[tuple[str, str, str, str]] = [", "\n]"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := serviceLine.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("unrecognized SERVICES entry %q", line)
		}
		generated["svc-"+m[1]] = service{name: m[2], host: m[3], sector: m[4]}
	}

	shippedServices := make(map[string]*config.Target)
	for i := range f.Targets {
		if strings.HasPrefix(f.Targets[i].ID, "svc-") {
			shippedServices[f.Targets[i].ID] = &f.Targets[i]
		}
	}
	if len(generated) != len(shippedServices) {
		t.Fatalf("generator has %d service targets, shipped fleet has %d", len(generated), len(shippedServices))
	}
	for id, target := range shippedServices {
		got, ok := generated[id]
		if !ok {
			t.Errorf("generator is missing %s", id)
			continue
		}
		if got.name != target.Name || got.host != target.Host || got.sector != target.Sector {
			t.Errorf("generator %s = %q %q %q, shipped fleet has %q %q %q",
				id, got.name, got.host, got.sector, target.Name, target.Host, target.Sector)
		}
	}
	for id := range generated {
		if _, ok := shippedServices[id]; !ok {
			t.Errorf("generator still lists retired service %s", id)
		}
	}

	generatedPaths := make(map[string]string)
	pathLine := regexp.MustCompile(`^"([^"]+)": "([^"]+)",$`)
	for _, line := range strings.Split(pythonBlock(t, text, "SERVICE_PATHS: dict[str, str] = {", "\n}"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := pathLine.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("unrecognized SERVICE_PATHS entry %q", line)
		}
		generatedPaths["svc-"+m[1]] = m[2]
	}
	for id, target := range shippedServices {
		if want := generatedPaths[id]; target.Path != want {
			t.Errorf("%s path = %q, generator has %q", id, target.Path, want)
		}
		delete(generatedPaths, id)
	}
	for id := range generatedPaths {
		t.Errorf("generator sets a path for retired service %s", id)
	}
}

// pythonBlock returns the text between start and the first end marker after it.
func pythonBlock(t *testing.T, text, start, end string) string {
	t.Helper()
	i := strings.Index(text, start)
	if i < 0 {
		t.Fatalf("generator is missing %q", start)
	}
	i += len(start)
	j := strings.Index(text[i:], end)
	if j < 0 {
		t.Fatalf("generator block %q has no terminator %q", start, end)
	}
	return text[i : i+j]
}
