package seed_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/schedule"
	"github.com/Greg-2600/netweather/internal/seed"
)

// FuzzParseCountryAnchors checks the root-zone target parser against untrusted
// input (THREAT_MODEL.md T33): arbitrary bytes never panic, the result is
// deterministic, and every emitted anchor passes the same validation as the
// shipped seed list.
func FuzzParseCountryAnchors(f *testing.F) {
	f.Add("")
	f.Add("; IANA root zone fixture\n$TTL 172800\n$ORIGIN .\n")
	f.Add("ad.\t172800\tIN\tNS\tns1.nic.ad.\n")
	f.Add("uk.\t172800\tIN\tNS\tnsb.nic.uk.\nuk.\t172800\tIN\tNS\tnsa.nic.uk.\n")
	f.Add("xn--p1ai.\t172800\tIN\tNS\tns1.nic.xn--p1ai.\n")
	f.Add("com.\t172800\tIN\tNS\ta.gtld-servers.net.\n")
	f.Add("ad.\t172800\tIN\tNS\tns_bad.nic.ad.\n")
	f.Add("xn--.\t172800\tIN\tNS\tns1.example.test.\n")
	f.Add(strings.Repeat("a", 64) + ".\t172800\tIN\tNS\tns1.example.test.\n")

	f.Fuzz(func(t *testing.T, body string) {
		first := seed.ParseCountryAnchors(body)
		second := seed.ParseCountryAnchors(body)
		if !reflect.DeepEqual(first, second) {
			t.Fatalf("non-deterministic parse:\nfirst:  %+v\nsecond: %+v", first, second)
		}

		for i, e := range first {
			if e.Query == "" || e.Host == "" {
				t.Fatalf("anchor %d has no query/host: %+v", i, e)
			}
			if e.ID != "cctld-"+e.Query {
				t.Fatalf("anchor %d id = %q, want cctld-%s", i, e.ID, e.Query)
			}
			if e.Port != 53 || e.Probe != "dns" || e.Class != "country" || e.Tier != schedule.TierAnchor {
				t.Fatalf("anchor %d is not a DNS country anchor: %+v", i, e)
			}
			if len(e.Nameservers) > 2 {
				t.Fatalf("anchor %d has %d fallbacks, want at most 2", i, len(e.Nameservers))
			}
			seen := map[string]bool{e.Host: true}
			for _, ns := range e.Nameservers {
				if seen[ns] {
					t.Fatalf("anchor %d repeats nameserver %q: %+v", i, ns, e)
				}
				seen[ns] = true
			}
			if i > 0 && first[i-1].Query >= e.Query {
				t.Fatalf("anchors are not sorted by query: %q then %q", first[i-1].Query, e.Query)
			}
		}

		if err := seed.Validate(first); err != nil {
			t.Fatalf("parser emitted an invalid anchor: %v", err)
		}
	})
}
