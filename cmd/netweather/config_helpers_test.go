package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	shipped "github.com/Greg-2600/netweather/config"
	"github.com/Greg-2600/netweather/internal/config"
	"github.com/Greg-2600/netweather/internal/netx"
	"github.com/Greg-2600/netweather/internal/probe"
)

func TestConfigPayloadSHAFileAndDirectory(t *testing.T) {
	dir := t.TempDir()

	file := filepath.Join(dir, "targets.yaml")
	body := []byte("version: 1\ntargets: []\n")
	if err := os.WriteFile(file, body, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := configPayloadSHA(file)
	if err != nil {
		t.Fatalf("configPayloadSHA(file): %v", err)
	}
	sum := sha256.Sum256(body)
	if want := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("file hash = %q, want %q", got, want)
	}

	if _, err := configPayloadSHA(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("a missing config path returned a hash")
	}

	// A directory hash covers every file under it in a stable order, and an
	// edit to any nested file changes the hash even when the root mtime does
	// not (THREAT_MODEL.md T35).
	cfgDir := filepath.Join(dir, "sites")
	nested := filepath.Join(cfgDir, "financial")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(cfgDir, "a.txt")
	second := filepath.Join(nested, "b.txt")
	if err := os.WriteFile(first, []byte("alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("beta\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	before, err := configPayloadSHA(cfgDir)
	if err != nil {
		t.Fatalf("configPayloadSHA(dir): %v", err)
	}
	again, err := configPayloadSHA(cfgDir)
	if err != nil {
		t.Fatalf("configPayloadSHA(dir) again: %v", err)
	}
	if before != again {
		t.Fatalf("directory hash is not stable: %q then %q", before, again)
	}

	if err := os.WriteFile(second, []byte("beta\nmore\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	after, err := configPayloadSHA(cfgDir)
	if err != nil {
		t.Fatalf("configPayloadSHA(dir) after edit: %v", err)
	}
	if after == before {
		t.Fatal("a nested config edit did not change the directory hash")
	}
}

func TestCalendarPathFromEnv(t *testing.T) {
	t.Run("explicit calendar wins", func(t *testing.T) {
		t.Setenv("NETWEATHER_CALENDAR", "  /tmp/calendar.yaml  ")
		t.Setenv("NETWEATHER_CONFIG", "/does/not/matter.yaml")
		if got := calendarPathFromEnv(); got != "/tmp/calendar.yaml" {
			t.Fatalf("calendarPathFromEnv() = %q", got)
		}
	})

	t.Run("no config disables the calendar", func(t *testing.T) {
		t.Setenv("NETWEATHER_CALENDAR", "")
		t.Setenv("NETWEATHER_CONFIG", "")
		if got := calendarPathFromEnv(); got != "" {
			t.Fatalf("calendarPathFromEnv() = %q, want empty", got)
		}
	})

	t.Run("calendar beside a config file", func(t *testing.T) {
		dir := t.TempDir()
		cfg := filepath.Join(dir, "targets.yaml")
		cal := filepath.Join(dir, "calendar.yaml")
		if err := os.WriteFile(cfg, []byte("version: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cal, []byte("days: []\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CALENDAR", "")
		t.Setenv("NETWEATHER_CONFIG", cfg)
		if got := calendarPathFromEnv(); got != cal {
			t.Fatalf("calendarPathFromEnv() = %q, want %q", got, cal)
		}
	})

	t.Run("calendar inside a config directory", func(t *testing.T) {
		dir := t.TempDir()
		cal := filepath.Join(dir, "calendar.yaml")
		if err := os.WriteFile(cal, []byte("days: []\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CALENDAR", "")
		t.Setenv("NETWEATHER_CONFIG", dir)
		if got := calendarPathFromEnv(); got != cal {
			t.Fatalf("calendarPathFromEnv() = %q, want %q", got, cal)
		}
	})

	t.Run("absent sibling calendar is not an error", func(t *testing.T) {
		dir := t.TempDir()
		cfg := filepath.Join(dir, "targets.yaml")
		if err := os.WriteFile(cfg, []byte("version: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CALENDAR", "")
		t.Setenv("NETWEATHER_CONFIG", cfg)
		if got := calendarPathFromEnv(); got != "" {
			t.Fatalf("calendarPathFromEnv() = %q, want empty", got)
		}
	})
}

func TestTorLimits(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		t.Setenv("NETWEATHER_TOR_MAX", "")
		t.Setenv("NETWEATHER_TOR_DAILY_MB", "")
		maxTargets, dailyMB, err := torLimits()
		if err != nil {
			t.Fatalf("torLimits(): %v", err)
		}
		if maxTargets != defaultTorMax || dailyMB != torDailyMBDefault {
			t.Fatalf("torLimits() = %d, %d", maxTargets, dailyMB)
		}
	})

	t.Run("explicit values include a disabled daily budget", func(t *testing.T) {
		t.Setenv("NETWEATHER_TOR_MAX", "7")
		t.Setenv("NETWEATHER_TOR_DAILY_MB", "0")
		maxTargets, dailyMB, err := torLimits()
		if err != nil {
			t.Fatalf("torLimits(): %v", err)
		}
		if maxTargets != 7 || dailyMB != 0 {
			t.Fatalf("torLimits() = %d, %d", maxTargets, dailyMB)
		}
	})

	for _, raw := range []string{"nope", "0", "-1"} {
		t.Run("bad max "+raw, func(t *testing.T) {
			t.Setenv("NETWEATHER_TOR_MAX", raw)
			t.Setenv("NETWEATHER_TOR_DAILY_MB", "")
			_, _, err := torLimits()
			if err == nil {
				t.Fatalf("NETWEATHER_TOR_MAX=%q was accepted", raw)
			}
			if !strings.Contains(err.Error(), "NETWEATHER_TOR_MAX") {
				t.Fatalf("torLimits() error = %q, want the setting name", err)
			}
		})
	}

	for _, raw := range []string{"nope", "-1"} {
		t.Run("bad daily "+raw, func(t *testing.T) {
			t.Setenv("NETWEATHER_TOR_MAX", "")
			t.Setenv("NETWEATHER_TOR_DAILY_MB", raw)
			_, _, err := torLimits()
			if err == nil {
				t.Fatalf("NETWEATHER_TOR_DAILY_MB=%q was accepted", raw)
			}
			if !strings.Contains(err.Error(), "NETWEATHER_TOR_DAILY_MB") {
				t.Fatalf("torLimits() error = %q, want the setting name", err)
			}
		})
	}
}

func TestLoadAgentTargetsBuildsEveryInstrument(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "targets.yaml")
	body := `version: 1
targets:
  - name: Web
    host: example.com
    port: 443
    probe: http
    path: /status
    class: reference
    tier: 0
  - name: DoH
    host: dns.google
    port: 443
    probe: doh
    qname: example.com
    url: https://dns.google/resolve
    class: reference
    tier: 0
  - name: DNS
    host: 198.41.0.4
    port: 53
    probe: dns
    qname: example.com
    resolvers: ["8.8.8.8:53"]
    class: network
    tier: 3
  - name: TLS
    host: example.net
    port: 443
    probe: tls
    class: reference
    tier: 0
  - name: TCP
    host: example.org
    port: 80
    probe: tcp
    class: reference
    tier: 0
  - name: TCPPing
    host: example.edu
    port: 443
    probe: tcpping
    class: reference
    tier: 0
  - name: DoT
    host: 1.1.1.1
    port: 853
    probe: dot
    qname: example.com
    class: network
    tier: 3
  - name: QUIC
    host: cloudflare.com
    port: 443
    probe: quic
    class: reference
    tier: 0
  - name: NTP
    host: time.cloudflare.com
    port: 123
    probe: ntp
    class: reference
    tier: 0
  - name: ICMP
    host: 192.0.2.1
    port: 0
    probe: icmp
    class: network
    tier: 3
    icmp_anchor: true
`
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("NETWEATHER_VANTAGE", "")
	targets, err := loadAgentTargets(cfg)
	if err != nil {
		t.Fatalf("loadAgentTargets: %v", err)
	}
	if len(targets) != 10 {
		t.Fatalf("targets = %d, want 10", len(targets))
	}

	byInstrument := make(map[string]int, len(targets))
	for i, target := range targets {
		byInstrument[target.Instrument] = i
		if target.Vantage != "remote" {
			t.Errorf("%s vantage = %q, want remote", target.Instrument, target.Vantage)
		}
	}
	for _, instrument := range []string{"http", "doh", "dns", "tls", "tcp", "tcpping", "dot", "quic", "ntp", "icmp"} {
		if _, ok := byInstrument[instrument]; !ok {
			t.Errorf("no target built for %s", instrument)
		}
	}

	httpTarget := targets[byInstrument["http"]]
	// A default HTTPS port is omitted so the Host header stays plain.
	if httpTarget.URL != "https://example.com/status" || httpTarget.Address != "" {
		t.Errorf("http target = %+v", httpTarget)
	}
	dohTarget := targets[byInstrument["doh"]]
	if dohTarget.URL != "https://dns.google/resolve" {
		t.Errorf("doh URL = %q", dohTarget.URL)
	}
	dnsTarget := targets[byInstrument["dns"]]
	if dnsTarget.Address != "198.41.0.4:53" || dnsTarget.Query != "example.com" {
		t.Errorf("dns target = %+v", dnsTarget)
	}
	if strings.Join(dnsTarget.Resolvers, ",") != "198.41.0.4:53,8.8.8.8:53" {
		t.Errorf("dns resolvers = %v", dnsTarget.Resolvers)
	}
	tlsTarget := targets[byInstrument["tls"]]
	if tlsTarget.Address != "example.net:443" {
		t.Errorf("tls address = %q", tlsTarget.Address)
	}
	icmpTarget := targets[byInstrument["icmp"]]
	if icmpTarget.Address != "192.0.2.1" || !icmpTarget.ICMPAnchor || !icmpTarget.Expect.ICMPAnchor {
		t.Errorf("icmp target = %+v", icmpTarget)
	}
}

func TestLoadAgentTargetsUsesTheVantageOverride(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "targets.yaml")
	body := `version: 1
targets:
  - name: Web
    host: example.com
    port: 443
    probe: http
    class: reference
    tier: 0
`
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETWEATHER_VANTAGE", "eu-west")

	targets, err := loadAgentTargets(cfg)
	if err != nil {
		t.Fatalf("loadAgentTargets: %v", err)
	}
	if len(targets) != 1 || targets[0].Vantage != "eu-west" {
		t.Fatalf("targets = %+v", targets)
	}

	targets, err = loadAgentTargets("")
	if err != nil {
		t.Fatalf("loadAgentTargets(empty): %v", err)
	}
	if targets != nil {
		t.Fatalf("loadAgentTargets(empty) = %+v, want nil", targets)
	}
}

func TestConfigureDNSRetryBoundsAndInstruments(t *testing.T) {
	cases := []struct {
		name      string
		retries   string
		delayMS   string
		wantRetry int
		wantDelay time.Duration
	}{
		{name: "defaults", wantRetry: 1, wantDelay: 25 * time.Millisecond},
		{name: "disabled", retries: "0", delayMS: "0", wantRetry: 0, wantDelay: 0},
		{name: "capped", retries: "9", delayMS: "999", wantRetry: 2, wantDelay: 200 * time.Millisecond},
		{name: "negative clamps to zero", retries: "-1", delayMS: "-5", wantRetry: 0, wantDelay: 0},
		{name: "malformed keeps defaults", retries: "nope", delayMS: "nope", wantRetry: 1, wantDelay: 25 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NETWEATHER_DNS_RETRIES", tc.retries)
			t.Setenv("NETWEATHER_DNS_RETRY_DELAY_MS", tc.delayMS)
			p := &probe.DNS{}
			configureDNSRetry(p)
			if p.Retries != tc.wantRetry || p.RetryDelay != tc.wantDelay {
				t.Fatalf("retry = %d/%s, want %d/%s", p.Retries, p.RetryDelay, tc.wantRetry, tc.wantDelay)
			}
		})
	}

	t.Setenv("NETWEATHER_DNS_RETRIES", "")
	t.Setenv("NETWEATHER_DNS_RETRY_DELAY_MS", "")
	instruments := newInstrumentsWithDialer(netx.New(), "netweather-test-agent")
	if instruments.HTTP == nil || instruments.TLS == nil || instruments.TCP == nil ||
		instruments.DNS == nil || instruments.DoH == nil || instruments.DoT == nil ||
		instruments.QUIC == nil || instruments.NTP == nil || instruments.ICMP == nil {
		t.Fatalf("instruments = %+v, want every slot populated", instruments)
	}
	if instruments.HTTP.UserAgent != "netweather-test-agent" || instruments.DoH.UserAgent != "netweather-test-agent" {
		t.Fatalf("user agent not propagated: http=%q doh=%q", instruments.HTTP.UserAgent, instruments.DoH.UserAgent)
	}
	if instruments.DNS.Retries != 1 || instruments.DNS.RetryDelay != 25*time.Millisecond {
		t.Fatalf("dns retry = %d/%s", instruments.DNS.Retries, instruments.DNS.RetryDelay)
	}
}

func TestConfigPayloadSHAEdgeCases(t *testing.T) {
	dir := t.TempDir()

	t.Run("empty file hashes as sha256 of no bytes", func(t *testing.T) {
		file := filepath.Join(dir, "empty.yaml")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := configPayloadSHA(file)
		if err != nil {
			t.Fatalf("configPayloadSHA(empty file): %v", err)
		}
		want := sha256.Sum256(nil)
		if got != hex.EncodeToString(want[:]) {
			t.Fatalf("configPayloadSHA(empty) = %q, want the hash of no bytes", got)
		}
	})

	t.Run("missing file is an error", func(t *testing.T) {
		if _, err := configPayloadSHA(filepath.Join(dir, "nope.yaml")); err == nil {
			t.Fatal("configPayloadSHA(missing file) returned no error")
		}
	})

	t.Run("missing directory is an error", func(t *testing.T) {
		if _, err := configPayloadSHA(filepath.Join(dir, "no-such-dir")); err == nil {
			t.Fatal("configPayloadSHA(missing dir) returned no error")
		}
	})

	t.Run("whitespace path is an error", func(t *testing.T) {
		if _, err := configPayloadSHA("   "); err == nil {
			t.Fatal("configPayloadSHA(whitespace path) returned no error")
		}
	})
}

func TestCalendarPathFromEnvWhitespaceFallbacks(t *testing.T) {
	t.Run("whitespace calendar falls back to a sibling calendar", func(t *testing.T) {
		dir := t.TempDir()
		cfg := filepath.Join(dir, "targets.yaml")
		cal := filepath.Join(dir, "calendar.yaml")
		if err := os.WriteFile(cfg, []byte("version: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cal, []byte("days: []\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CALENDAR", "   \t  ")
		t.Setenv("NETWEATHER_CONFIG", cfg)
		if got := calendarPathFromEnv(); got != cal {
			t.Fatalf("calendarPathFromEnv() = %q, want the sibling %q", got, cal)
		}
	})

	t.Run("whitespace calendar falls back inside a config directory", func(t *testing.T) {
		dir := t.TempDir()
		cal := filepath.Join(dir, "calendar.yaml")
		if err := os.WriteFile(cal, []byte("days: []\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CALENDAR", "  ")
		t.Setenv("NETWEATHER_CONFIG", dir)
		if got := calendarPathFromEnv(); got != cal {
			t.Fatalf("calendarPathFromEnv() = %q, want %q", got, cal)
		}
	})

	t.Run("whitespace config disables the calendar", func(t *testing.T) {
		t.Setenv("NETWEATHER_CALENDAR", "")
		t.Setenv("NETWEATHER_CONFIG", "   ")
		if got := calendarPathFromEnv(); got != "" {
			t.Fatalf("calendarPathFromEnv() = %q, want empty for a whitespace config", got)
		}
	})

	t.Run("explicit calendar is returned trimmed without checking it exists", func(t *testing.T) {
		t.Setenv("NETWEATHER_CALENDAR", "  /tmp/maybe-missing-calendar.yaml  ")
		t.Setenv("NETWEATHER_CONFIG", "")
		if got := calendarPathFromEnv(); got != "/tmp/maybe-missing-calendar.yaml" {
			t.Fatalf("calendarPathFromEnv() = %q, want the trimmed explicit path", got)
		}
	})
}

func TestTorLimitsWhitespaceAndPadding(t *testing.T) {
	t.Run("whitespace-only values keep the defaults", func(t *testing.T) {
		t.Setenv("NETWEATHER_TOR_MAX", "   ")
		t.Setenv("NETWEATHER_TOR_DAILY_MB", "\t ")
		maxTargets, dailyMB, err := torLimits()
		if err != nil {
			t.Fatalf("torLimits(): %v", err)
		}
		if maxTargets != defaultTorMax || dailyMB != torDailyMBDefault {
			t.Fatalf("torLimits() = %d, %d, want %d, %d", maxTargets, dailyMB, defaultTorMax, torDailyMBDefault)
		}
	})

	t.Run("padded values are trimmed and accepted", func(t *testing.T) {
		t.Setenv("NETWEATHER_TOR_MAX", " 7 ")
		t.Setenv("NETWEATHER_TOR_DAILY_MB", "\t12\n")
		maxTargets, dailyMB, err := torLimits()
		if err != nil {
			t.Fatalf("torLimits(): %v", err)
		}
		if maxTargets != 7 || dailyMB != 12 {
			t.Fatalf("torLimits() = %d, %d, want 7, 12", maxTargets, dailyMB)
		}
	})

	t.Run("padded bad value still errors with the setting name", func(t *testing.T) {
		t.Setenv("NETWEATHER_TOR_MAX", "")
		t.Setenv("NETWEATHER_TOR_DAILY_MB", " lots ")
		_, _, err := torLimits()
		if err == nil {
			t.Fatal("NETWEATHER_TOR_DAILY_MB=\" lots \" was accepted")
		}
		if !strings.Contains(err.Error(), "NETWEATHER_TOR_DAILY_MB") {
			t.Fatalf("torLimits() error = %q, want the setting name", err)
		}
	})
}

func TestConfiguredTargetFileEdgeCases(t *testing.T) {
	dir := t.TempDir()

	t.Run("missing config file is an error", func(t *testing.T) {
		missing := filepath.Join(dir, "missing.yaml")
		t.Setenv("NETWEATHER_CONFIG", missing)
		t.Setenv("NETWEATHER_SEED", "")
		if _, _, _, err := configuredTargetFile(); err == nil {
			t.Fatal("configuredTargetFile(missing file) returned no error")
		}
	})

	t.Run("empty config file is an error", func(t *testing.T) {
		empty := filepath.Join(dir, "empty.yaml")
		if err := os.WriteFile(empty, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CONFIG", empty)
		if _, _, _, err := configuredTargetFile(); err == nil ||
			!strings.Contains(err.Error(), "empty") {
			t.Fatalf("configuredTargetFile(empty file) error = %v, want an empty-file error", err)
		}
	})

	t.Run("invalid config path is an error", func(t *testing.T) {
		invalid := filepath.Join(dir, "invalid.yaml")
		if err := os.WriteFile(invalid, []byte("version: 1\ntargets:\n  - host: EXAMPLE\n    probe: http\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CONFIG", invalid)
		if _, _, _, err := configuredTargetFile(); err == nil {
			t.Fatal("configuredTargetFile(invalid config) returned no error")
		}
	})

	t.Run("whitespace config falls back to the builtin fleet", func(t *testing.T) {
		t.Setenv("NETWEATHER_CONFIG", "   ")
		t.Setenv("NETWEATHER_SEED", "")
		f, source, sha, err := configuredTargetFile()
		if err != nil {
			t.Fatalf("configuredTargetFile(): %v", err)
		}
		if f == nil || source != "builtin:fleet" {
			t.Fatalf("configuredTargetFile() = %v, %q, want the builtin fleet", f, source)
		}
		if want := payloadSHA(string(shipped.FieldtrialTargets)); sha != want {
			t.Fatalf("provenance = %q, want the builtin payload hash %q", sha, want)
		}
	})

	t.Run("whitespace config with seed none disables seeding", func(t *testing.T) {
		t.Setenv("NETWEATHER_CONFIG", "  ")
		t.Setenv("NETWEATHER_SEED", "none")
		f, source, sha, err := configuredTargetFile()
		if err != nil {
			t.Fatalf("configuredTargetFile(): %v", err)
		}
		if f != nil || source != "" || sha != "" {
			t.Fatalf("configuredTargetFile() = %+v, %q, %q, want an empty result", f, source, sha)
		}
	})
}

func TestLoadAgentTargetsEdgeCases(t *testing.T) {
	dir := t.TempDir()

	t.Run("missing file is an error", func(t *testing.T) {
		if _, err := loadAgentTargets(filepath.Join(dir, "missing.yaml")); err == nil {
			t.Fatal("loadAgentTargets(missing file) returned no error")
		}
	})

	t.Run("empty file is an error", func(t *testing.T) {
		empty := filepath.Join(dir, "empty.yaml")
		if err := os.WriteFile(empty, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadAgentTargets(empty); err == nil ||
			!strings.Contains(err.Error(), "empty") {
			t.Fatalf("loadAgentTargets(empty) error = %v, want an empty-file error", err)
		}
	})

	t.Run("whitespace-only file is an error", func(t *testing.T) {
		blank := filepath.Join(dir, "blank.yaml")
		if err := os.WriteFile(blank, []byte("  \n\t\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadAgentTargets(blank); err == nil {
			t.Fatal("loadAgentTargets(whitespace-only file) returned no error")
		}
	})
}

// TestUnreadableConfigFileIsRejected covers a config path that exists but
// cannot be read. chmod 000 does not deny reads for root, so the test is
// skipped when running as root rather than passing vacuously.
func TestUnreadableConfigFileIsRejected(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 000 does not block reads for root")
	}
	dir := t.TempDir()
	cfg := filepath.Join(dir, "targets.yaml")
	body := []byte("version: 1\ntargets: []\n")
	if err := os.WriteFile(cfg, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfg, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfg, 0o600) })

	if _, err := config.Load(cfg); err == nil {
		t.Error("config.Load read an unreadable file")
	}
	if _, err := configPayloadSHA(cfg); err == nil {
		t.Error("configPayloadSHA hashed an unreadable file")
	}
	if _, err := loadAgentTargets(cfg); err == nil {
		t.Error("loadAgentTargets read an unreadable file")
	}
}
