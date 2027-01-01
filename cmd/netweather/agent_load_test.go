package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/config"
)

// The tests in this file are deterministic and offline: every input is a file
// under t.TempDir, nothing dials the network, and the vantage environment is
// pinned so the run does not depend on the caller's shell.

// agentLoadConfig writes body to a fresh targets.yaml under a temp directory
// and returns its path.
func agentLoadConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "targets.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// agentLoadDoc wraps a target block in an otherwise valid document.
func agentLoadDoc(targetBlock string) string {
	return "version: 1\ntargets:\n" + targetBlock
}

// corridorDocs renders n syntactically valid corridors.
func corridorDocs(n int) string {
	var b strings.Builder
	b.WriteString("version: 1\ntargets: []\ncorridors:\n")
	for i := range n {
		fmt.Fprintf(&b, "  - id: cor%02d\n    from: CityA\n    to: CityB\n    endpoints:\n      - a%d.example.com:443\n      - b%d.example.com:80\n", i, i, i)
	}
	return b.String()
}

// TestLoadAgentTargetsMissingFileErrorMessages pins the error contract for a
// path that does not exist: the sentinel is preserved for errors.Is and the
// message names the file and the config package.
func TestLoadAgentTargetsMissingFileErrorMessages(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no", "such", "targets.yaml")
	_, err := loadAgentTargets(missing)
	if err == nil {
		t.Fatal("loadAgentTargets(missing file) returned no error")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error %v does not wrap fs.ErrNotExist", err)
	}
	if !strings.HasPrefix(err.Error(), "config: ") {
		t.Errorf("error %q does not carry the config prefix", err)
	}
	if !strings.Contains(err.Error(), missing) {
		t.Errorf("error %q does not name the missing path %q", err, missing)
	}
}

// TestLoadAgentTargetsMalformedConfigFiles covers inputs that are present but
// cannot be parsed or do not describe a supported schema. Each error must say
// what went wrong, not merely fail.
func TestLoadAgentTargetsMalformedConfigFiles(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "broken YAML syntax",
			body: "version: 1\ntargets:\n  - name: [unclosed\n",
			want: []string{"config: parse"},
		},
		{
			name: "unknown top-level field",
			body: "version: 1\nbogus: true\n",
			want: []string{"config: parse", "bogus", "not found"},
		},
		{
			name: "unknown target field",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    bogus_field: 1\n"),
			want: []string{"config: parse", "bogus_field", "not found"},
		},
		{
			name: "second YAML document",
			body: "version: 1\ntargets: []\n---\nversion: 1\n",
			want: []string{"multiple YAML documents"},
		},
		{
			name: "unsupported version",
			body: "version: 2\ntargets: []\n",
			want: []string{"version 2 is not supported", "want 1"},
		},
		{
			name: "missing version",
			body: "targets: []\n",
			want: []string{"version 0 is not supported"},
		},
		{
			name: "comment-only file decodes to nothing",
			body: "# just a note\n# no document here\n",
			want: []string{"file is empty"},
		},
		{
			name: "corridor with one endpoint",
			body: "version: 1\ntargets: []\ncorridors:\n  - id: bad\n    from: CityA\n    to: CityB\n    endpoints:\n      - a1.example.com:443\n",
			want: []string{"corridor", "needs exactly two endpoints"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadAgentTargets(agentLoadConfig(t, tc.body))
			if err == nil {
				t.Fatal("loadAgentTargets accepted a malformed file")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

// TestLoadAgentTargetsEmptyAndNoTargetFiles documents the empty-input
// contract: a valid file with no targets loads as an empty (non-nil) list,
// which callers can tell apart from the nil result of an empty config path.
func TestLoadAgentTargetsEmptyAndNoTargetFiles(t *testing.T) {
	t.Setenv("NETWEATHER_VANTAGE", "")

	cases := []struct {
		name string
		body string
	}{
		{name: "explicit empty targets", body: "version: 1\ntargets: []\n"},
		{name: "targets key omitted", body: "version: 1\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			targets, err := loadAgentTargets(agentLoadConfig(t, tc.body))
			if err != nil {
				t.Fatalf("loadAgentTargets: %v", err)
			}
			if targets == nil {
				t.Fatal("loadAgentTargets returned nil, want an empty list")
			}
			if len(targets) != 0 {
				t.Fatalf("loadAgentTargets = %+v, want no targets", targets)
			}
		})
	}

	t.Run("empty path is nil, not an empty list", func(t *testing.T) {
		targets, err := loadAgentTargets("")
		if err != nil {
			t.Fatalf("loadAgentTargets(empty): %v", err)
		}
		if targets != nil {
			t.Fatalf("loadAgentTargets(empty) = %+v, want nil", targets)
		}
	})
}

// TestLoadAgentTargetsDirectoryInput covers the documented directory form of
// a config (DESIGN.md §13.2): an empty directory is a clear error, and a
// sector list loads with the directory loader's defaults.
func TestLoadAgentTargetsDirectoryInput(t *testing.T) {
	t.Setenv("NETWEATHER_VANTAGE", "")

	t.Run("empty directory reports no targets", func(t *testing.T) {
		dir := t.TempDir()
		_, err := loadAgentTargets(dir)
		if err == nil {
			t.Fatal("loadAgentTargets(empty directory) returned no error")
		}
		if !strings.Contains(err.Error(), "no targets") {
			t.Fatalf("error = %q, want it to mention missing targets", err)
		}
	})

	t.Run("sector list loads with directory defaults", func(t *testing.T) {
		dir := t.TempDir()
		sites := filepath.Join(dir, "sites", "reference")
		if err := os.MkdirAll(sites, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sites, "banking.txt"), []byte("example.com\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		targets, err := loadAgentTargets(dir)
		if err != nil {
			t.Fatalf("loadAgentTargets(dir): %v", err)
		}
		if len(targets) != 1 {
			t.Fatalf("targets = %+v, want one", targets)
		}
		got := targets[0]
		if got.ID != "example-com-http" || got.Host != "example.com" {
			t.Errorf("identity = %q / %q", got.ID, got.Host)
		}
		if got.Instrument != "http" || got.URL != "https://example.com/" {
			t.Errorf("instrument = %q, URL = %q", got.Instrument, got.URL)
		}
		// The directory loader fills the sector-list defaults: tier 2, a
		// 300s interval, and a 200-399 status range.
		if int(got.Tier) != 2 || got.Interval != 300*time.Second {
			t.Errorf("tier = %d, interval = %s, want 2 and 5m", got.Tier, got.Interval)
		}
		if got.Expect.StatusMin != 200 || got.Expect.StatusMax != 399 {
			t.Errorf("status range = %d-%d, want 200-399", got.Expect.StatusMin, got.Expect.StatusMax)
		}
	})
}

// TestLoadAgentTargetsDefaultValues pins the defaults an operator gets without
// spelling them out: normalization, derived ids, tier intervals, and the
// remote vantage fallback.
func TestLoadAgentTargetsDefaultValues(t *testing.T) {
	t.Setenv("NETWEATHER_VANTAGE", "")

	t.Run("host is normalized and the id is derived", func(t *testing.T) {
		body := agentLoadDoc("  - name: Web\n    host: Example.COM.\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n")
		targets, err := loadAgentTargets(agentLoadConfig(t, body))
		if err != nil {
			t.Fatalf("loadAgentTargets: %v", err)
		}
		if len(targets) != 1 {
			t.Fatalf("targets = %+v, want one", targets)
		}
		got := targets[0]
		if got.Host != "example.com" {
			t.Errorf("host = %q, want the lower-cased, dot-trimmed form", got.Host)
		}
		if got.ID != "example-com-http" {
			t.Errorf("id = %q, want the derived example-com-http", got.ID)
		}
		if got.URL != "https://example.com/" {
			t.Errorf("URL = %q, want the default https and path", got.URL)
		}
		if got.Vantage != "remote" {
			t.Errorf("vantage = %q, want the remote fallback", got.Vantage)
		}
		if got.MaxRedirects != 0 {
			t.Errorf("MaxRedirects = %d, want 0 so the instrument default applies", got.MaxRedirects)
		}
	})

	t.Run("explicit id survives", func(t *testing.T) {
		body := agentLoadDoc("  - id: custom-id\n    name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n")
		targets, err := loadAgentTargets(agentLoadConfig(t, body))
		if err != nil {
			t.Fatalf("loadAgentTargets: %v", err)
		}
		if targets[0].ID != "custom-id" {
			t.Fatalf("id = %q, want the explicit custom-id", targets[0].ID)
		}
	})

	t.Run("tier defaults the interval", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("version: 1\ntargets:\n")
		want := []time.Duration{30 * time.Second, 120 * time.Second, 300 * time.Second, 120 * time.Second}
		for tier := range want {
			fmt.Fprintf(&b, "  - name: T%d\n    host: t%d.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: %d\n", tier, tier, tier)
		}
		targets, err := loadAgentTargets(agentLoadConfig(t, b.String()))
		if err != nil {
			t.Fatalf("loadAgentTargets: %v", err)
		}
		if len(targets) != len(want) {
			t.Fatalf("targets = %d, want %d", len(targets), len(want))
		}
		byTier := make(map[int]time.Duration, len(targets))
		for _, target := range targets {
			byTier[int(target.Tier)] = target.Interval
		}
		for tier, interval := range want {
			if byTier[tier] != interval {
				t.Errorf("tier %d interval = %s, want %s", tier, byTier[tier], interval)
			}
		}
	})

	t.Run("interval_s overrides the tier default", func(t *testing.T) {
		body := agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 2\n    interval_s: 60\n")
		targets, err := loadAgentTargets(agentLoadConfig(t, body))
		if err != nil {
			t.Fatalf("loadAgentTargets: %v", err)
		}
		if targets[0].Interval != 60*time.Second {
			t.Fatalf("interval = %s, want 1m", targets[0].Interval)
		}
	})
}

// TestLoadAgentTargetsURLAndAddressDefaults covers how each instrument's URL
// or address is built from the config: scheme by port, default paths, DoH
// endpoint shapes, and the DNS resolver and nameserver assembly.
func TestLoadAgentTargetsURLAndAddressDefaults(t *testing.T) {
	t.Setenv("NETWEATHER_VANTAGE", "")

	body := agentLoadDoc(
		"  - name: Plain\n" +
			"    host: plain.example.com\n" +
			"    port: 80\n" +
			"    probe: http\n" +
			"    class: reference\n" +
			"    tier: 0\n" +
			"  - name: Secure\n" +
			"    host: secure.example.com\n" +
			"    port: 443\n" +
			"    probe: http\n" +
			"    path: /status\n" +
			"    class: reference\n" +
			"    tier: 0\n" +
			"  - name: DoH Default\n" +
			"    host: dns.example.net\n" +
			"    port: 443\n" +
			"    probe: doh\n" +
			"    qname: example.com\n" +
			"    class: reference\n" +
			"    tier: 0\n" +
			"  - name: DoH Explicit\n" +
			"    host: cloudflare.example.net\n" +
			"    port: 443\n" +
			"    probe: doh\n" +
			"    qname: example.com\n" +
			"    url: https://cloudflare.example.net/custom\n" +
			"    class: reference\n" +
			"    tier: 0\n" +
			"  - name: DNS Anchor\n" +
			"    host: ns1.example.net\n" +
			"    port: 53\n" +
			"    probe: dns\n" +
			"    qname: example.com\n" +
			"    resolvers:\n" +
			"      - ns1.example.net:53\n" +
			"      - 8.8.8.8:53\n" +
			"    nameservers:\n" +
			"      - ns2.example.net\n" +
			"    class: reference\n" +
			"    tier: 3\n" +
			"  - name: TLS\n" +
			"    host: tls.example.net\n" +
			"    port: 443\n" +
			"    probe: tls\n" +
			"    class: reference\n" +
			"    tier: 0\n" +
			"  - name: TCP\n" +
			"    host: tcp.example.net\n" +
			"    port: 80\n" +
			"    probe: tcp\n" +
			"    class: reference\n" +
			"    tier: 0\n" +
			"  - name: ICMP Anchor\n" +
			"    host: 192.0.2.1\n" +
			"    port: 0\n" +
			"    probe: icmp\n" +
			"    class: network\n" +
			"    tier: 3\n" +
			"    icmp_anchor: true\n" +
			"  - name: Redirect Budget\n" +
			"    host: redir.example.com\n" +
			"    port: 443\n" +
			"    probe: http\n" +
			"    class: reference\n" +
			"    tier: 0\n" +
			"    expect:\n" +
			"      max_redirects: 3\n",
	)
	targets, err := loadAgentTargets(agentLoadConfig(t, body))
	if err != nil {
		t.Fatalf("loadAgentTargets: %v", err)
	}
	if len(targets) != 9 {
		t.Fatalf("targets = %d, want 9", len(targets))
	}
	byName := make(map[string]agent.Target, len(targets))
	for _, target := range targets {
		byName[target.Name] = target
	}

	if got := byName["Plain"].URL; got != "http://plain.example.com/" {
		t.Errorf("port 80 URL = %q, want http scheme and default path", got)
	}
	if got := byName["Secure"].URL; got != "https://secure.example.com/status" {
		t.Errorf("path URL = %q, want the configured path without an explicit :443", got)
	}
	if got := byName["DoH Default"].URL; got != "https://dns.example.net/dns-query" {
		t.Errorf("DoH default endpoint = %q, want the common shape", got)
	}
	if got := byName["DoH Explicit"].URL; got != "https://cloudflare.example.net/custom" {
		t.Errorf("DoH explicit endpoint = %q, want the configured URL verbatim", got)
	}
	dns := byName["DNS Anchor"]
	if dns.Address != "ns1.example.net:53" || dns.Query != "example.com" {
		t.Errorf("dns target = %q / %q", dns.Address, dns.Query)
	}
	// The primary address leads the resolver list; the duplicate entry for the
	// primary is dropped instead of repeated.
	if strings.Join(dns.Resolvers, ",") != "ns1.example.net:53,8.8.8.8:53" {
		t.Errorf("resolvers = %v, want the primary then the extra", dns.Resolvers)
	}
	if strings.Join(dns.Nameservers, ",") != "ns2.example.net:53" {
		t.Errorf("nameservers = %v, want the fallback on port 53", dns.Nameservers)
	}
	if got := byName["TLS"].Address; got != "tls.example.net:443" {
		t.Errorf("tls address = %q", got)
	}
	if got := byName["TCP"].Address; got != "tcp.example.net:80" {
		t.Errorf("tcp address = %q", got)
	}
	icmp := byName["ICMP Anchor"]
	if icmp.Address != "192.0.2.1" || !icmp.ICMPAnchor || !icmp.Expect.ICMPAnchor {
		t.Errorf("icmp target = %+v", icmp)
	}
	if got := byName["Redirect Budget"].MaxRedirects; got != 3 {
		t.Errorf("MaxRedirects = %d, want 3", got)
	}
}

// TestLoadAgentTargetsRejectsBoundaryValues is the rejection side of every
// numeric and structural limit in the target schema. Each case must fail with
// a message that names the offending value.
func TestLoadAgentTargetsRejectsBoundaryValues(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "max_redirects above the cap",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      max_redirects: 21\n"),
			want: []string{"config: target 0 (example.com)", "max_redirects 21", "between 0 and 20"},
		},
		{
			name: "max_redirects negative",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      max_redirects: -1\n"),
			want: []string{"max_redirects -1", "between 0 and 20"},
		},
		{
			name: "status below the valid range",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      status: [99]\n"),
			want: []string{"expect.status 99", "not a valid HTTP status"},
		},
		{
			name: "status above the valid range",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      status: [600]\n"),
			want: []string{"expect.status 600", "not a valid HTTP status"},
		},
		{
			name: "status_min below the valid range",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      status_min: 99\n      status_max: 399\n"),
			want: []string{"expect.status_min 99", "not a valid HTTP status"},
		},
		{
			name: "status_max below status_min",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      status_min: 300\n      status_max: 200\n"),
			want: []string{"expect.status_max 200", "must be between status_min and 599"},
		},
		{
			name: "status_max above the valid range",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      status_min: 100\n      status_max: 600\n"),
			want: []string{"expect.status_max 600", "must be between status_min and 599"},
		},
		{
			name: "header_value without header_name",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      header_value: v\n"),
			want: []string{"header_value requires expect.header_name"},
		},
		{
			name: "unparsable body_regex",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      body_regex: (\n"),
			want: []string{"body_regex"},
		},
		{
			name: "tier above the cap",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 4\n"),
			want: []string{"tier 4 must be 0-3"},
		},
		{
			name: "tier negative",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: -1\n"),
			want: []string{"tier -1 must be 0-3"},
		},
		{
			name: "family is neither 4 nor 6",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    family: 5\n"),
			want: []string{"family 5 must be 4 or 6"},
		},
		{
			name: "interval below the floor",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    interval_s: 29\n"),
			want: []string{"interval_s 29 is below the 30s floor"},
		},
		{
			name: "unknown probe",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: ftp\n    class: reference\n    tier: 0\n"),
			want: []string{`probe "ftp" is not supported`},
		},
		{
			name: "tls on the wrong port",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 80\n    probe: tls\n    class: reference\n    tier: 0\n"),
			want: []string{`port 80 is not valid for probe "tls"`},
		},
		{
			name: "dns on the wrong port",
			body: agentLoadDoc("  - name: Dns\n    host: example.com\n    port: 443\n    probe: dns\n    qname: example.com\n    class: reference\n    tier: 0\n"),
			want: []string{`port 443 is not valid for probe "dns"`},
		},
		{
			name: "dot on the wrong port",
			body: agentLoadDoc("  - name: Dot\n    host: example.com\n    port: 443\n    probe: dot\n    qname: example.com\n    class: reference\n    tier: 0\n"),
			want: []string{`port 443 is not valid for probe "dot"`},
		},
		{
			name: "ntp on the wrong port",
			body: agentLoadDoc("  - name: Ntp\n    host: time.cloudflare.com\n    port: 80\n    probe: ntp\n    class: reference\n    tier: 0\n"),
			want: []string{`port 80 is not valid for probe "ntp"`},
		},
		{
			name: "icmp with a port",
			body: agentLoadDoc("  - name: Ping\n    host: 192.0.2.1\n    port: 80\n    probe: icmp\n    class: network\n    tier: 0\n"),
			want: []string{"icmp targets must use port 0"},
		},
		{
			name: "missing name",
			body: "version: 1\ntargets:\n  - host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n",
			want: []string{"config: target 0 (example.com)", "name is required"},
		},
		{
			name: "missing class",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    tier: 0\n"),
			want: []string{`class "" is not one of service, country, network, reference`},
		},
		{
			name: "host without a dot",
			body: agentLoadDoc("  - name: Web\n    host: localhost\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n"),
			want: []string{"invalid host"},
		},
		{
			name: "service target with an IP literal",
			body: agentLoadDoc("  - name: Web\n    host: 192.0.2.1\n    port: 443\n    probe: http\n    class: service\n    tier: 0\n"),
			want: []string{"service targets must use a hostname, not an IP literal"},
		},
		{
			name: "dns without a qname",
			body: agentLoadDoc("  - name: Dns\n    host: example.com\n    port: 53\n    probe: dns\n    class: reference\n    tier: 0\n"),
			want: []string{"dns targets require qname"},
		},
		{
			name: "invalid dns qname",
			body: agentLoadDoc("  - name: Dns\n    host: example.com\n    port: 53\n    probe: dns\n    qname: bad_name!\n    class: reference\n    tier: 0\n"),
			want: []string{"invalid qname"},
		},
		{
			name: "qname on an http target",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    qname: example.com\n    class: reference\n    tier: 0\n"),
			want: []string{`qname is only valid for dns, doh, and dot targets, not "http"`},
		},
		{
			name: "doh url that is not HTTPS",
			body: agentLoadDoc("  - name: DoH\n    host: dns.example.net\n    port: 443\n    probe: doh\n    qname: example.com\n    url: http://dns.example.net/resolve\n    class: reference\n    tier: 0\n"),
			want: []string{"is not an HTTPS URL"},
		},
		{
			name: "url on an http target",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    url: https://example.com/resolve\n    class: reference\n    tier: 0\n"),
			want: []string{`url is only valid for doh targets, not "http"`},
		},
		{
			name: "path on a doh target",
			body: agentLoadDoc("  - name: DoH\n    host: dns.example.net\n    port: 443\n    probe: doh\n    qname: example.com\n    path: /dns-query\n    class: reference\n    tier: 0\n"),
			want: []string{`path is only valid for http targets, not "doh"`},
		},
		{
			name: "path without a leading slash",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    path: status\n    class: reference\n    tier: 0\n"),
			want: []string{"must start with a single /"},
		},
		{
			name: "ntp host outside the fixed allowlist",
			body: agentLoadDoc("  - name: Ntp\n    host: example.com\n    port: 123\n    probe: ntp\n    class: reference\n    tier: 0\n"),
			want: []string{"not in the fixed allowlist"},
		},
		{
			name: "five resolvers exceeds the limit",
			body: agentLoadDoc("  - name: Dns\n    host: example.com\n    port: 53\n    probe: dns\n    qname: example.com\n    resolvers:\n      - 8.8.8.8:53\n      - 9.9.9.9:53\n      - 1.1.1.1:53\n      - 4.2.2.2:53\n      - 2.2.2.2:53\n    class: reference\n    tier: 0\n"),
			want: []string{"5 resolvers exceeds the limit of 4"},
		},
		{
			name: "resolver on a non-53 port",
			body: agentLoadDoc("  - name: Dns\n    host: example.com\n    port: 53\n    probe: dns\n    qname: example.com\n    resolvers:\n      - 8.8.8.8:5353\n    class: reference\n    tier: 0\n"),
			want: []string{`resolver 1: port "5353" must be 53`},
		},
		{
			name: "resolvers on an http target",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    resolvers:\n      - 8.8.8.8:53\n    class: reference\n    tier: 0\n"),
			want: []string{`resolvers are only valid for dns targets, not "http"`},
		},
		{
			name: "three nameservers exceeds the limit",
			body: agentLoadDoc("  - name: Dns\n    host: example.com\n    port: 53\n    probe: dns\n    qname: example.com\n    nameservers:\n      - ns2.example.net\n      - ns3.example.net\n      - ns4.example.net\n    class: reference\n    tier: 0\n"),
			want: []string{"3 nameservers exceeds the limit of 2"},
		},
		{
			name: "nameservers on an http target",
			body: agentLoadDoc("  - name: Web\n    host: example.com\n    port: 443\n    probe: http\n    nameservers:\n      - ns2.example.net\n    class: reference\n    tier: 0\n"),
			want: []string{`nameservers are only valid for dns targets, not "http"`},
		},
		{
			name: "nameserver repeating the primary",
			body: agentLoadDoc("  - name: Dns\n    host: example.com\n    port: 53\n    probe: dns\n    qname: example.com\n    nameservers:\n      - example.com\n    class: reference\n    tier: 0\n"),
			want: []string{"nameserver 1 duplicates"},
		},
		{
			name: "duplicate target id",
			body: "version: 1\ntargets:\n  - id: same\n    name: One\n    host: one.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n  - id: same\n    name: Two\n    host: two.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n",
			want: []string{"uses id", "already used by target"},
		},
		{
			name: "duplicate target key",
			body: "version: 1\ntargets:\n  - name: One\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n  - name: Two\n    host: example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n",
			want: []string{"duplicates target"},
		},
		{
			name: "51 corridors exceeds the limit",
			body: corridorDocs(51),
			want: []string{"51 corridors exceeds the 50 limit"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadAgentTargets(agentLoadConfig(t, tc.body))
			if err == nil {
				t.Fatal("loadAgentTargets accepted an out-of-bounds config")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

// TestLoadAgentTargetsAcceptsBoundaryValues is the acceptance side of the same
// limits: the extreme values that are still valid must load, with the values
// carried onto the agent target unchanged.
func TestLoadAgentTargetsAcceptsBoundaryValues(t *testing.T) {
	t.Setenv("NETWEATHER_VANTAGE", "")

	cases := []struct {
		name  string
		body  string
		check func(t *testing.T, targets []agent.Target)
	}{
		{
			name: "max_redirects at both ends",
			body: "version: 1\ntargets:\n  - name: Zero\n    host: zero.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      max_redirects: 0\n  - name: Max\n    host: max.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      max_redirects: 20\n",
			check: func(t *testing.T, targets []agent.Target) {
				t.Helper()
				if targets[0].MaxRedirects != 0 || targets[1].MaxRedirects != 20 {
					t.Errorf("MaxRedirects = %d, %d, want 0 and 20", targets[0].MaxRedirects, targets[1].MaxRedirects)
				}
			},
		},
		{
			name: "status codes at both ends",
			body: "version: 1\ntargets:\n  - name: Low\n    host: low.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      status: [100]\n  - name: High\n    host: high.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      status: [599]\n",
			check: func(t *testing.T, targets []agent.Target) {
				t.Helper()
				if len(targets[0].Expect.Status) != 1 || targets[0].Expect.Status[0] != 100 {
					t.Errorf("low status = %v, want [100]", targets[0].Expect.Status)
				}
				if len(targets[1].Expect.Status) != 1 || targets[1].Expect.Status[0] != 599 {
					t.Errorf("high status = %v, want [599]", targets[1].Expect.Status)
				}
			},
		},
		{
			name: "status range at both ends",
			body: "version: 1\ntargets:\n  - name: Range\n    host: range.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    expect:\n      status_min: 100\n      status_max: 599\n",
			check: func(t *testing.T, targets []agent.Target) {
				t.Helper()
				if targets[0].Expect.StatusMin != 100 || targets[0].Expect.StatusMax != 599 {
					t.Errorf("range = %d-%d, want 100-599", targets[0].Expect.StatusMin, targets[0].Expect.StatusMax)
				}
			},
		},
		{
			name: "tiers at both ends",
			body: "version: 1\ntargets:\n  - name: Ref\n    host: ref.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n  - name: Anchor\n    host: anchor.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 3\n",
			check: func(t *testing.T, targets []agent.Target) {
				t.Helper()
				if int(targets[0].Tier) != 0 || int(targets[1].Tier) != 3 {
					t.Errorf("tiers = %d, %d, want 0 and 3", int(targets[0].Tier), int(targets[1].Tier))
				}
			},
		},
		{
			name: "family at both ends",
			body: "version: 1\ntargets:\n  - name: V4\n    host: v4.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    family: 4\n  - name: V6\n    host: v6.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    family: 6\n",
		},
		{
			name: "interval at the floor and well above it",
			body: "version: 1\ntargets:\n  - name: Floor\n    host: floor.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    interval_s: 30\n  - name: Slow\n    host: slow.example.com\n    port: 443\n    probe: http\n    class: reference\n    tier: 0\n    interval_s: 600\n",
			check: func(t *testing.T, targets []agent.Target) {
				t.Helper()
				if targets[0].Interval != 30*time.Second || targets[1].Interval != 600*time.Second {
					t.Errorf("intervals = %s, %s, want 30s and 10m", targets[0].Interval, targets[1].Interval)
				}
			},
		},
		{
			name: "resolvers at the limit",
			body: "version: 1\ntargets:\n  - name: Dns\n    host: ns1.example.net\n    port: 53\n    probe: dns\n    qname: example.com\n    resolvers:\n      - 8.8.8.8:53\n      - 9.9.9.9:53\n      - 1.1.1.1:53\n      - 4.2.2.2:53\n    class: reference\n    tier: 3\n",
			check: func(t *testing.T, targets []agent.Target) {
				t.Helper()
				// The primary leads, then the four resolvers.
				if len(targets[0].Resolvers) != 5 {
					t.Errorf("resolvers = %v, want five entries", targets[0].Resolvers)
				}
				if targets[0].Resolvers[0] != "ns1.example.net:53" {
					t.Errorf("resolvers[0] = %q, want the primary address", targets[0].Resolvers[0])
				}
			},
		},
		{
			name: "nameservers at the limit",
			body: "version: 1\ntargets:\n  - name: Dns\n    host: ns1.example.net\n    port: 53\n    probe: dns\n    qname: example.com\n    nameservers:\n      - ns2.example.net\n      - ns3.example.net\n    class: reference\n    tier: 3\n",
			check: func(t *testing.T, targets []agent.Target) {
				t.Helper()
				if strings.Join(targets[0].Nameservers, ",") != "ns2.example.net:53,ns3.example.net:53" {
					t.Errorf("nameservers = %v", targets[0].Nameservers)
				}
			},
		},
		{
			name: "ports at the probe boundaries",
			body: "version: 1\ntargets:\n  - name: HTTP80\n    host: plain.example.com\n    port: 80\n    probe: http\n    class: reference\n    tier: 0\n  - name: Dns53\n    host: ns1.example.net\n    port: 53\n    probe: dns\n    qname: example.com\n    class: reference\n    tier: 3\n  - name: Dot853\n    host: dot.example.net\n    port: 853\n    probe: dot\n    qname: example.com\n    class: reference\n    tier: 0\n  - name: Ntp123\n    host: time.cloudflare.com\n    port: 123\n    probe: ntp\n    class: reference\n    tier: 0\n  - name: ICMP0\n    host: 192.0.2.1\n    port: 0\n    probe: icmp\n    class: network\n    tier: 3\n",
			check: func(t *testing.T, targets []agent.Target) {
				t.Helper()
				byInstrument := make(map[string]agent.Target, len(targets))
				for _, target := range targets {
					byInstrument[target.Instrument] = target
				}
				if got := byInstrument["http"].URL; got != "http://plain.example.com/" {
					t.Errorf("http URL = %q", got)
				}
				if got := byInstrument["dns"].Address; got != "ns1.example.net:53" {
					t.Errorf("dns address = %q", got)
				}
				if got := byInstrument["dot"].Address; got != "dot.example.net:853" {
					t.Errorf("dot address = %q", got)
				}
				if got := byInstrument["ntp"].Address; got != "time.cloudflare.com:123" {
					t.Errorf("ntp address = %q", got)
				}
				if got := byInstrument["icmp"].Address; got != "192.0.2.1" {
					t.Errorf("icmp address = %q", got)
				}
			},
		},
		{
			name: "50 corridors is the documented maximum",
			body: corridorDocs(50),
			check: func(t *testing.T, targets []agent.Target) {
				t.Helper()
				if len(targets) != 0 {
					t.Errorf("targets = %+v, want none (corridors are not probes)", targets)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			targets, err := loadAgentTargets(agentLoadConfig(t, tc.body))
			if err != nil {
				t.Fatalf("loadAgentTargets rejected a boundary-valid config: %v", err)
			}
			if tc.check != nil {
				tc.check(t, targets)
			}
		})
	}
}

// TestLoadAgentTargetsFileSizeLimit pins the input size boundary: a file of
// exactly MaxFileBytes parses, and one byte over it is rejected with a message
// that names the limit.
func TestLoadAgentTargetsFileSizeLimit(t *testing.T) {
	t.Setenv("NETWEATHER_VANTAGE", "")

	base := "version: 1\ntargets: []\n"
	exact := base + strings.Repeat("#", config.MaxFileBytes-len(base))
	targets, err := loadAgentTargets(agentLoadConfig(t, exact))
	if err != nil {
		t.Fatalf("loadAgentTargets(file at the exact limit): %v", err)
	}
	if len(targets) != 0 {
		t.Fatalf("targets = %+v, want none", targets)
	}

	over := agentLoadConfig(t, base+strings.Repeat("#", config.MaxFileBytes-len(base)+1))
	_, err = loadAgentTargets(over)
	if err == nil {
		t.Fatal("loadAgentTargets accepted a file over the size limit")
	}
	if !strings.Contains(err.Error(), "limit is") {
		t.Errorf("error %q does not mention the limit", err)
	}
	if !strings.Contains(err.Error(), over) {
		t.Errorf("error %q does not name the offending file %q", err, over)
	}
}
