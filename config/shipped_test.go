package shipped_test

import (
	"os"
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
