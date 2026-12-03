package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Greg-2600/netweather/internal/schedule"
	"github.com/Greg-2600/netweather/internal/seed"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestConfiguredFileWithSeedingDisabled(t *testing.T) {
	t.Setenv("NETWEATHER_CONFIG", "")
	t.Setenv("NETWEATHER_SEED", "none")

	f, err := configuredFile()
	if err != nil {
		t.Fatalf("configuredFile: %v", err)
	}
	if f == nil || len(f.Targets) != 0 {
		t.Fatalf("configured file = %+v, want an empty file", f)
	}
}

func TestApplySeedEntriesCoversEveryProbeShape(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "seed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	entries := []seed.Entry{
		{ID: "http-default", Name: "HTTP default", Host: "http.example.com", Class: "service", Tier: schedule.TierService},
		{ID: "http-explicit", Name: "HTTP explicit", Host: "explicit.example.com", URL: "https://explicit.example.com/health", Probe: "http", Port: 443, Class: "service", Tier: schedule.TierService},
		{ID: "doh-default", Name: "DoH", Host: "doh.example.com", Probe: "doh", Port: 443, Query: "example.com", Class: "service", Tier: schedule.TierService},
		{ID: "tls-one", Name: "TLS", Host: "tls.example.com", Probe: "tls", Port: 443, Class: "service", Tier: schedule.TierService},
		{ID: "tcp-one", Name: "TCP", Host: "tcp.example.com", Probe: "tcp", Port: 80, Class: "service", Tier: schedule.TierService},
		{ID: "tcpping-one", Name: "TCP ping", Host: "tcpping.example.com", Probe: "tcpping", Port: 443, Class: "service", Tier: schedule.TierService},
		{ID: "dns-one", Name: "DNS", Host: "198.41.0.4", Probe: "dns", Port: 53, Query: "example.com", Class: "network", Tier: schedule.TierAnchor, Nameservers: []string{"1.1.1.1"}},
		{ID: "ntp-one", Name: "NTP", Host: "time.example.com", Probe: "ntp", Port: 123, Class: "reference", Tier: schedule.TierReference},
		{ID: "icmp-one", Name: "ICMP", Host: "192.0.2.1", Probe: "icmp", Port: 0, Class: "network", Tier: schedule.TierAnchor},
	}

	targets, err := applySeedEntries(ctx, st, entries, "seed:test", "payload")
	if err != nil {
		t.Fatalf("applySeedEntries: %v", err)
	}
	if len(targets) != len(entries) {
		t.Fatalf("targets = %d, want %d", len(targets), len(entries))
	}
	type targetView struct {
		url, address string
		resolvers    []string
		nameservers  []string
	}
	byID := make(map[string]targetView, len(targets))
	for _, target := range targets {
		byID[target.ID] = targetView{target.URL, target.Address, target.Resolvers, target.Nameservers}
	}

	if got := byID["http-default"]; got.url != "https://http.example.com/" || got.address != "" {
		t.Errorf("http-default = %+v", got)
	}
	if got := byID["http-explicit"]; got.url != "https://explicit.example.com/health" {
		t.Errorf("http-explicit = %+v", got)
	}
	if got := byID["doh-default"]; got.url != "https://doh.example.com/dns-query" {
		t.Errorf("doh-default = %+v", got)
	}
	for id, want := range map[string]string{
		"tls-one":     "tls.example.com:443",
		"tcp-one":     "tcp.example.com:80",
		"tcpping-one": "tcpping.example.com:443",
		"ntp-one":     "time.example.com:123",
		"icmp-one":    "192.0.2.1",
	} {
		if got := byID[id]; got.address != want {
			t.Errorf("%s address = %q, want %q", id, got.address, want)
		}
	}
	dns := byID["dns-one"]
	if dns.address != "198.41.0.4:53" || len(dns.resolvers) != 1 || dns.resolvers[0] != dns.address {
		t.Errorf("dns target = %+v", dns)
	}
	if len(dns.nameservers) != 1 || dns.nameservers[0] != "1.1.1.1:53" {
		t.Errorf("dns nameservers = %v, want only the non-duplicate fallback", dns.nameservers)
	}
}

func TestApplySeedEntriesRejectsInvalidInput(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "seed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	_, err = applySeedEntries(ctx, st, []seed.Entry{{
		ID: "Bad ID", Name: "Bad", Host: "bad.example.com",
		Class: "service", Tier: schedule.TierService,
	}}, "seed:test", "payload")
	if err == nil {
		t.Fatal("an invalid seed entry was applied")
	}
}

func TestPlannedSeedTargetsDefaultsForTheShippedListAndAnchors(t *testing.T) {
	anchors := []seed.Entry{{ID: "anchor-one", Host: "198.41.0.4"}}

	planned, err := plannedSeedTargets("", anchors)
	if err != nil {
		t.Fatalf("plannedSeedTargets: %v", err)
	}
	if len(planned) != len(seed.Default())+1 {
		t.Fatalf("planned = %d, want the shipped list plus one anchor", len(planned))
	}
	last := planned[len(planned)-1]
	if last.ID != "anchor-one" || last.Port != 443 || last.Probe != "http" {
		t.Fatalf("anchor plan = %+v, want the HTTP-on-443 defaults", last)
	}
}
