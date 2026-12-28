package main

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/feeds"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/netx"
	"github.com/Greg-2600/netweather/internal/probe"
	"github.com/Greg-2600/netweather/internal/store"
)

// clearFeedEnv removes every feed setting so one subtest cannot inherit an
// override from another or from the developer's shell.
func clearFeedEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"NETWEATHER_FEEDS",
		"NETWEATHER_IODA_URL",
		"NETWEATHER_IODA_LOOKBACK",
		"NETWEATHER_RADAR_TOKEN",
		"NETWEATHER_RADAR_URL",
		"NETWEATHER_STATUSPAGE_URLS",
		"NETWEATHER_AWS_STATUS_URL",
		"NETWEATHER_GCP_STATUS_URL",
		"NETWEATHER_AZURE_STATUS_URL",
		"NETWEATHER_ATLAS_MEASUREMENTS",
		"NETWEATHER_ATLAS_KEY",
		"NETWEATHER_ATLAS_URL",
		"NETWEATHER_RIS_ASNS",
		"NETWEATHER_RIS_URL",
		"NETWEATHER_RIS_STREAM",
		"NETWEATHER_RIS_WS_URL",
		"NETWEATHER_IODA_SUMMARY_URL",
		"NETWEATHER_IODA_LEVEL_LIMIT",
		"NETWEATHER_FEED_INTERVALS",
		"NETWEATHER_FEED_TIMEOUTS",
	} {
		t.Setenv(key, "")
	}
}

func feedTestStore(t *testing.T) (*store.Store, *logging.Logger) {
	t.Helper()

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "netweather.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	lg, err := logging.New(logging.DefaultConfig(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return st, lg
}

func TestBuildFeedPollersDisabledAndUnknownNames(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	st, lg := feedTestStore(t)

	for _, raw := range []string{"", "none", "  NONE  ", "unknown", "unknown,also-unknown"} {
		t.Run(raw, func(t *testing.T) {
			clearFeedEnv(t)
			t.Setenv("NETWEATHER_FEEDS", raw)
			if got := buildFeedPollers(st, lg); len(got) != 0 {
				t.Fatalf("NETWEATHER_FEEDS=%q produced %+v", raw, got)
			}
		})
	}
}

func TestBuildFeedPollersUsesCompiledDefaults(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	clearFeedEnv(t)
	st, lg := feedTestStore(t)

	t.Setenv("NETWEATHER_FEEDS",
		"ioda,radar,statuspage,aws-status,gcp-status,azure-status,atlas,ris-live")
	t.Setenv("NETWEATHER_RADAR_TOKEN", "radar-token")
	t.Setenv("NETWEATHER_STATUSPAGE_URLS", "https://status.example")
	t.Setenv("NETWEATHER_ATLAS_MEASUREMENTS", "1001")
	t.Setenv("NETWEATHER_ATLAS_KEY", "atlas-key")
	t.Setenv("NETWEATHER_RIS_ASNS", "15169")

	pollers := buildFeedPollers(st, lg)
	want := []string{
		"ioda", "radar", "statuspage", "aws-status",
		"gcp-status", "azure-status", "atlas", "ris-live",
	}
	if len(pollers) != len(want) {
		t.Fatalf("pollers = %d, want %d: %+v", len(pollers), len(want), pollers)
	}
	for i, name := range want {
		if pollers[i].Feed != name {
			t.Errorf("poller %d = %q, want %q", i, pollers[i].Feed, name)
		}
		if pollers[i].Source == nil {
			t.Errorf("%s has no source", name)
		}
		if pollers[i].Sink != st {
			t.Errorf("%s sink = %T, want the test store", name, pollers[i].Sink)
		}
	}

	if got := pollers[0].Source.(*feeds.IODA).Endpoint; got != feeds.DefaultIODAEndpoint {
		t.Errorf("ioda endpoint = %q, want the compiled default", got)
	}
	if got := pollers[0].Source.(*feeds.IODA).Lookback; got != feeds.DefaultIODALookback {
		t.Errorf("ioda lookback = %v, want the compiled default %v", got, feeds.DefaultIODALookback)
	}
	if got := pollers[1].Source.(*feeds.Radar); got.BaseURL != feeds.DefaultRadarBase || got.Token != "radar-token" {
		t.Errorf("radar = %+v, want compiled base and the token", got)
	}
	if got := pollers[2].Source.(*feeds.Statuspage); len(got.URLs) != 1 || got.URLs[0] != "https://status.example" {
		t.Errorf("statuspage URLs = %v", got.URLs)
	}
	if got := pollers[3].Source.(*feeds.RSSStatus); got.Kind != "aws_status" || got.URL != feeds.DefaultAWSStatusURL {
		t.Errorf("aws status = %+v", got)
	}
	if got := pollers[4].Source.(*feeds.GCPStatus); got.URL != feeds.DefaultGCPStatusURL {
		t.Errorf("gcp status URL = %q", got.URL)
	}
	if got := pollers[5].Source.(*feeds.RSSStatus); got.Kind != "azure_status" || got.URL != feeds.DefaultAzureStatusURL {
		t.Errorf("azure status = %+v", got)
	}
	if got := pollers[6].Source.(*feeds.Atlas); got.Endpoint != feeds.DefaultAtlasEndpoint || got.Key != "atlas-key" {
		t.Errorf("atlas = %+v, want compiled endpoint and the key", got)
	}
	if got := pollers[7].Source.(*feeds.RISLive); got.Endpoint != feeds.DefaultRISLiveEndpoint || len(got.ASNs) != 1 || got.ASNs[0] != 15169 {
		t.Errorf("ris live = %+v", got)
	}

	// The documented intervals are part of the operator contract: IODA and the
	// status feeds poll at five minutes, corroboration feeds at ten.
	wantEvery := []time.Duration{
		5 * time.Minute, 10 * time.Minute, 5 * time.Minute, 5 * time.Minute,
		5 * time.Minute, 5 * time.Minute, 10 * time.Minute, 10 * time.Minute,
	}
	for i, every := range wantEvery {
		if pollers[i].Every != every {
			t.Errorf("%s interval = %v, want %v", pollers[i].Feed, pollers[i].Every, every)
		}
	}
}

func TestBuildFeedPollersAppliesPerFeedOverrides(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	clearFeedEnv(t)
	st, lg := feedTestStore(t)

	t.Setenv("NETWEATHER_FEEDS",
		"ioda,radar,statuspage,aws-status,gcp-status,azure-status,atlas,ris-live")
	t.Setenv("NETWEATHER_RADAR_TOKEN", "radar-token")
	t.Setenv("NETWEATHER_STATUSPAGE_URLS", "https://status.example")
	t.Setenv("NETWEATHER_ATLAS_MEASUREMENTS", "1001")
	t.Setenv("NETWEATHER_RIS_ASNS", "15169")
	// The invalid and out-of-range entries must be ignored, not clamped, and
	// must leave the compiled default in place.
	t.Setenv("NETWEATHER_FEED_INTERVALS",
		"ioda=15m, radar=30m, statuspage=soon, aws-status=30s, "+
			"gcp-status=90m, azure-status=25h, atlas=2h, ris-live=45m, unknown=3m")
	t.Setenv("NETWEATHER_FEED_TIMEOUTS",
		"ioda=90s, radar=5s, statuspage=1s, aws-status=10m, "+
			"gcp-status=20s, azure-status=20s, atlas=20s, ris-live=20s")

	pollers := buildFeedPollers(st, lg)
	if len(pollers) != 8 {
		t.Fatalf("pollers = %d, want 8: %+v", len(pollers), pollers)
	}

	wantEvery := []time.Duration{
		15 * time.Minute, 30 * time.Minute, 5 * time.Minute, 5 * time.Minute,
		90 * time.Minute, 5 * time.Minute, 2 * time.Hour, 45 * time.Minute,
	}
	wantTimeout := []time.Duration{
		90 * time.Second, 5 * time.Second, feedRequestTimeout, feedRequestTimeout,
		20 * time.Second, 20 * time.Second, 20 * time.Second, 20 * time.Second,
	}
	for i, p := range pollers {
		if p.Every != wantEvery[i] {
			t.Errorf("%s interval = %v, want %v", p.Feed, p.Every, wantEvery[i])
		}
		if got := feedSourceClient(t, p.Source).Timeout; got != wantTimeout[i] {
			t.Errorf("%s timeout = %v, want %v", p.Feed, got, wantTimeout[i])
		}
	}
}

func feedSourceClient(t *testing.T, source feeds.Fetcher) *http.Client {
	t.Helper()
	switch s := source.(type) {
	case *feeds.IODA:
		return s.Client
	case *feeds.Radar:
		return s.Client
	case *feeds.Statuspage:
		return s.Client
	case *feeds.RSSStatus:
		return s.Client
	case *feeds.GCPStatus:
		return s.Client
	case *feeds.Atlas:
		return s.Client
	case *feeds.RISLive:
		return s.Client
	default:
		t.Fatalf("unexpected feed source %T", source)
		return nil
	}
}

func TestBuildFeedPollersAppliesSecureOverrides(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	clearFeedEnv(t)
	st, lg := feedTestStore(t)

	// Mixed case and spaces prove the list is normalised before dispatch.
	t.Setenv("NETWEATHER_FEEDS",
		" IODA , radar , STATUSPAGE,aws-status,gcp-status,azure-status,atlas,ris ")
	t.Setenv("NETWEATHER_IODA_URL", " https://ioda.example/v2/events ")
	t.Setenv("NETWEATHER_RADAR_TOKEN", " radar-token ")
	t.Setenv("NETWEATHER_RADAR_URL", "https://radar.example/v4")
	t.Setenv("NETWEATHER_STATUSPAGE_URLS",
		"https://ok.example, http://bad.example, ,https://second.example")
	t.Setenv("NETWEATHER_AWS_STATUS_URL", "https://aws.example/rss")
	t.Setenv("NETWEATHER_GCP_STATUS_URL", "https://gcp.example/incidents.json")
	t.Setenv("NETWEATHER_AZURE_STATUS_URL", "https://azure.example/feed")
	t.Setenv("NETWEATHER_ATLAS_MEASUREMENTS", "1, 2, not-a-number, -3")
	t.Setenv("NETWEATHER_ATLAS_KEY", " atlas-key ")
	t.Setenv("NETWEATHER_ATLAS_URL", "https://atlas.example/v2/measurements")
	t.Setenv("NETWEATHER_RIS_ASNS", "15169, bad, -5, 64500")
	t.Setenv("NETWEATHER_RIS_URL", "https://ris.example/data.json")

	pollers := buildFeedPollers(st, lg)
	if len(pollers) != 8 {
		t.Fatalf("pollers = %d, want 8: %+v", len(pollers), pollers)
	}

	ioda := pollers[0].Source.(*feeds.IODA)
	if ioda.Endpoint != "https://ioda.example/v2/events" {
		t.Errorf("ioda endpoint = %q, want the trimmed override", ioda.Endpoint)
	}

	radar := pollers[1].Source.(*feeds.Radar)
	if radar.BaseURL != "https://radar.example/v4" || radar.Token != "radar-token" {
		t.Errorf("radar = %+v, want the secure override and trimmed token", radar)
	}

	statuspage := pollers[2].Source.(*feeds.Statuspage)
	if len(statuspage.URLs) != 2 ||
		statuspage.URLs[0] != "https://ok.example" ||
		statuspage.URLs[1] != "https://second.example" {
		t.Errorf("statuspage URLs = %v, want only the HTTPS entries", statuspage.URLs)
	}

	aws := pollers[3].Source.(*feeds.RSSStatus)
	if aws.URL != "https://aws.example/rss" {
		t.Errorf("aws URL = %q", aws.URL)
	}
	gcp := pollers[4].Source.(*feeds.GCPStatus)
	if gcp.URL != "https://gcp.example/incidents.json" {
		t.Errorf("gcp URL = %q", gcp.URL)
	}
	azure := pollers[5].Source.(*feeds.RSSStatus)
	if azure.URL != "https://azure.example/feed" {
		t.Errorf("azure URL = %q", azure.URL)
	}

	atlas := pollers[6].Source.(*feeds.Atlas)
	if atlas.Endpoint != "https://atlas.example/v2/measurements" || atlas.Key != "atlas-key" {
		t.Errorf("atlas = %+v, want the secure override and trimmed key", atlas)
	}
	if len(atlas.Measurements) != 2 || atlas.Measurements[0] != 1 || atlas.Measurements[1] != 2 {
		t.Errorf("atlas measurements = %v, want only the positive ids", atlas.Measurements)
	}

	ris := pollers[7].Source.(*feeds.RISLive)
	if ris.Endpoint != "https://ris.example/data.json" {
		t.Errorf("ris endpoint = %q", ris.Endpoint)
	}
	if len(ris.ASNs) != 2 || ris.ASNs[0] != 15169 || ris.ASNs[1] != 64500 {
		t.Errorf("ris ASNs = %v, want only the positive ids", ris.ASNs)
	}
}

func TestBuildFeedPollersIgnoresInsecureOverrides(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	clearFeedEnv(t)
	st, lg := feedTestStore(t)

	t.Setenv("NETWEATHER_FEEDS",
		"ioda,radar,statuspage,aws-status,gcp-status,azure-status,atlas,ris-live")
	t.Setenv("NETWEATHER_RADAR_TOKEN", "radar-token")
	t.Setenv("NETWEATHER_STATUSPAGE_URLS", "https://ok.example")
	t.Setenv("NETWEATHER_ATLAS_MEASUREMENTS", "1001")
	t.Setenv("NETWEATHER_RIS_ASNS", "15169")
	t.Setenv("NETWEATHER_IODA_URL", "http://insecure.example/ioda")
	t.Setenv("NETWEATHER_RADAR_URL", "http://insecure.example/radar")
	t.Setenv("NETWEATHER_AWS_STATUS_URL", "http://insecure.example/aws")
	t.Setenv("NETWEATHER_GCP_STATUS_URL", "http://insecure.example/gcp")
	t.Setenv("NETWEATHER_AZURE_STATUS_URL", "http://insecure.example/azure")
	t.Setenv("NETWEATHER_ATLAS_URL", "http://insecure.example/atlas")
	t.Setenv("NETWEATHER_RIS_URL", "http://insecure.example/ris")

	pollers := buildFeedPollers(st, lg)
	if len(pollers) != 8 {
		t.Fatalf("pollers = %d, want 8: %+v", len(pollers), pollers)
	}
	if got := pollers[0].Source.(*feeds.IODA).Endpoint; got != feeds.DefaultIODAEndpoint {
		t.Errorf("ioda endpoint = %q, want the compiled default", got)
	}
	if got := pollers[1].Source.(*feeds.Radar).BaseURL; got != feeds.DefaultRadarBase {
		t.Errorf("radar base = %q, want the compiled default", got)
	}
	if got := pollers[3].Source.(*feeds.RSSStatus).URL; got != feeds.DefaultAWSStatusURL {
		t.Errorf("aws URL = %q, want the compiled default", got)
	}
	if got := pollers[4].Source.(*feeds.GCPStatus).URL; got != feeds.DefaultGCPStatusURL {
		t.Errorf("gcp URL = %q, want the compiled default", got)
	}
	if got := pollers[5].Source.(*feeds.RSSStatus).URL; got != feeds.DefaultAzureStatusURL {
		t.Errorf("azure URL = %q, want the compiled default", got)
	}
	if got := pollers[6].Source.(*feeds.Atlas).Endpoint; got != feeds.DefaultAtlasEndpoint {
		t.Errorf("atlas endpoint = %q, want the compiled default", got)
	}
	if got := pollers[7].Source.(*feeds.RISLive).Endpoint; got != feeds.DefaultRISLiveEndpoint {
		t.Errorf("ris endpoint = %q, want the compiled default", got)
	}
}

func TestBuildFeedPollersSkipsUnconfiguredFeeds(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	st, lg := feedTestStore(t)

	cases := []struct {
		name string
		feed string
		env  map[string]string
	}{
		{
			name: "radar without token",
			feed: "radar",
		},
		{
			name: "statuspage without URLs",
			feed: "statuspage",
		},
		{
			name: "statuspage with only plaintext URLs",
			feed: "statuspage",
			env:  map[string]string{"NETWEATHER_STATUSPAGE_URLS": "http://insecure.example"},
		},
		{
			name: "atlas without measurements",
			feed: "atlas",
		},
		{
			name: "atlas with no usable measurements",
			feed: "atlas",
			env:  map[string]string{"NETWEATHER_ATLAS_MEASUREMENTS": "not-a-number,0,-1"},
		},
		{
			name: "ris-live without ASNs",
			feed: "ris-live",
		},
		{
			name: "ris alias with no usable ASNs",
			feed: "ris",
			env:  map[string]string{"NETWEATHER_RIS_ASNS": "not-a-number,0,-1"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearFeedEnv(t)
			t.Setenv("NETWEATHER_FEEDS", tc.feed)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			if got := buildFeedPollers(st, lg); len(got) != 0 {
				t.Fatalf("%s produced %+v", tc.name, got)
			}
		})
	}
}

func TestFeedTransportRaisesOnlyTheHeaderTimeout(t *testing.T) {
	t.Parallel()

	base := probe.Transport(netx.New())
	got := feedTransport(base, feedHeaderTimeout)

	if got == base {
		t.Fatal("feedTransport changed the shared probe transport instead of a copy")
	}
	if base.ResponseHeaderTimeout == feedHeaderTimeout {
		t.Fatal("the probe transport header timeout was changed")
	}
	if got.ResponseHeaderTimeout != feedHeaderTimeout {
		t.Fatalf("header timeout = %v, want %v", got.ResponseHeaderTimeout, feedHeaderTimeout)
	}
	if feedHeaderTimeout < 45*time.Second || feedHeaderTimeout >= feedRequestTimeout {
		t.Fatalf("header timeout %v must be at least 45s and below the request deadline %v",
			feedHeaderTimeout, feedRequestTimeout)
	}
	if got.TLSClientConfig == nil || got.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatal("the TLS floor was not inherited")
	}
	if got.DialContext == nil {
		t.Fatal("the validated dialer was not inherited")
	}
	if got.MaxConnsPerHost != base.MaxConnsPerHost || got.TLSHandshakeTimeout != base.TLSHandshakeTimeout {
		t.Fatal("connection limits or handshake timeout changed")
	}

	client := feedClient()
	if client.Timeout != feedRequestTimeout {
		t.Fatalf("feed client deadline = %v, want %v", client.Timeout, feedRequestTimeout)
	}
	tr, ok := client.Transport.(*http.Transport)
	if !ok || tr.ResponseHeaderTimeout != feedHeaderTimeout {
		t.Fatal("feedClient does not use the feed header timeout")
	}
}

func TestFeedClientWithTimeoutClampsTheHeaderWait(t *testing.T) {
	t.Parallel()

	short := feedClientWithTimeout(5 * time.Second)
	shortTransport, ok := short.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T, want *http.Transport", short.Transport)
	}
	if short.Timeout != 5*time.Second {
		t.Errorf("client deadline = %v, want 5s", short.Timeout)
	}
	if shortTransport.ResponseHeaderTimeout != 5*time.Second {
		t.Errorf("header timeout = %v, want the shorter 5s deadline",
			shortTransport.ResponseHeaderTimeout)
	}

	long := feedClientWithTimeout(2 * time.Minute)
	longTransport, ok := long.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T, want *http.Transport", long.Transport)
	}
	if long.Timeout != 2*time.Minute {
		t.Errorf("client deadline = %v, want 2m", long.Timeout)
	}
	if longTransport.ResponseHeaderTimeout != feedHeaderTimeout {
		t.Errorf("header timeout = %v, want the default %v",
			longTransport.ResponseHeaderTimeout, feedHeaderTimeout)
	}
}

// TestFeedClientWaitsForASlowUpstream reproduces the IODA failure offline: the
// server holds the response headers for a fake delay. A header timeout shorter
// than the delay fails the way production did; the feed timeout setting waits
// it out. The delay is scaled down, the structure is the same.
func TestFeedClientWaitsForASlowUpstream(t *testing.T) {
	t.Parallel()

	const delay = 300 * time.Millisecond
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(delay)
		_, _ = io.WriteString(w, `{"data":[]}`)
	}))
	t.Cleanup(srv.Close)

	// The loopback test server cannot go through the validated dialer, so this
	// test builds the transport over a plain dialer; what it checks is the
	// header timeout handling, which feedTransport applies to any transport.
	base := probe.TransportForDial(nil)
	base.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	base.TLSClientConfig.MinVersion = tls.VersionTLS12

	get := func(headerTimeout time.Duration) error {
		client := newFeedClient(feedTransport(base, headerTimeout))
		client.Timeout = 5 * time.Second
		resp, err := client.Get(srv.URL)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		_, err = io.ReadAll(resp.Body)
		return err
	}

	if err := get(delay / 6); err == nil {
		t.Fatal("a header timeout shorter than the upstream delay did not fail")
	}
	if err := get(5 * time.Second); err != nil {
		t.Fatalf("a header timeout longer than the upstream delay failed: %v", err)
	}
}

func TestIODALookbackOverrideAppliesToBothFeeds(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	clearFeedEnv(t)
	st, lg := feedTestStore(t)

	t.Setenv("NETWEATHER_FEEDS", "ioda,ioda-level")
	t.Setenv("NETWEATHER_IODA_LOOKBACK", "3h")
	if got := buildFeedPollers(st, lg)[0].Source.(*feeds.IODA).Lookback; got != 3*time.Hour {
		t.Errorf("events lookback = %v, want the override 3h", got)
	}
	if got := buildLevelPollers(st, lg)[0].Source.(*feeds.IODA).Lookback; got != 3*time.Hour {
		t.Errorf("level lookback = %v, want the override 3h", got)
	}

	for _, raw := range []string{"nonsense", "30m", "25h", "0s"} {
		t.Run(raw, func(t *testing.T) {
			t.Setenv("NETWEATHER_IODA_LOOKBACK", raw)
			if got := buildFeedPollers(st, lg)[0].Source.(*feeds.IODA).Lookback; got != feeds.DefaultIODALookback {
				t.Errorf("events lookback = %v, want default %v", got, feeds.DefaultIODALookback)
			}
			if got := buildLevelPollers(st, lg)[0].Source.(*feeds.IODA).Lookback; got != feeds.DefaultIODALookback {
				t.Errorf("level lookback = %v, want default %v", got, feeds.DefaultIODALookback)
			}
		})
	}
}

// TestBuildFeedPollersEmptyAndSeparatorOnlyLists pins that a feed list of
// nothing but separators and whitespace enables no feed: ",," is a typo, not
// an opt-in, and must behave like the "no external calls" default. Blank list
// entries around a real feed are dropped, and the level feed name is not a
// poller feed so buildFeedPollers ignores it.
func TestBuildFeedPollersEmptyAndSeparatorOnlyLists(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	clearFeedEnv(t)
	st, lg := feedTestStore(t)

	for _, raw := range []string{"", "   ", ",,", " , , ", ",,,", " ,"} {
		t.Run(raw, func(t *testing.T) {
			clearFeedEnv(t)
			t.Setenv("NETWEATHER_FEEDS", raw)
			if got := buildFeedPollers(st, lg); len(got) != 0 {
				t.Fatalf("NETWEATHER_FEEDS=%q produced %+v", raw, got)
			}
		})
	}

	// Blank entries around a real feed are dropped, not treated as feeds.
	t.Run("blank entries around a feed", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", ",ioda,")
		got := buildFeedPollers(st, lg)
		if len(got) != 1 || got[0].Feed != "ioda" {
			t.Fatalf("NETWEATHER_FEEDS=%q produced %+v, want one ioda poller", ",ioda,", got)
		}
	})

	// "ioda-level" is a level feed, not a poller feed: buildFeedPollers has no
	// case for it, so it must produce no evidence pollers even though
	// buildLevelPollers would pick it up.
	t.Run("level feed name is not a poller", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "ioda-level")
		if got := buildFeedPollers(st, lg); len(got) != 0 {
			t.Fatalf("NETWEATHER_FEEDS=ioda-level produced %+v", got)
		}
		if got := buildLevelPollers(st, lg); len(got) != 1 {
			t.Fatalf("buildLevelPollers = %+v, want the one level poller", got)
		}
	})
}

// TestBuildFeedPollersDuplicateEntries pins the current behaviour for repeated
// entries: the poller list is not de-duplicated, so naming a feed twice builds
// it twice, and duplicate values inside one feed's list are all kept. Feed
// names are case-insensitive, so "ioda" and "IODA" are the same feed. Override
// maps keep the last valid entry for a repeated feed name.
func TestBuildFeedPollersDuplicateEntries(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	clearFeedEnv(t)
	st, lg := feedTestStore(t)

	t.Run("repeated feed names build one poller per occurrence", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "ioda,ioda")
		got := buildFeedPollers(st, lg)
		if len(got) != 2 {
			t.Fatalf("NETWEATHER_FEEDS=ioda,ioda produced %d pollers, want 2 (no de-duplication)", len(got))
		}
		for _, p := range got {
			if p.Feed != "ioda" || p.Source == nil || p.Sink != st || p.Every != 5*time.Minute {
				t.Errorf("poller = %+v, want an ioda poller on the test store", p)
			}
		}
	})

	t.Run("case variants are the same feed", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "ioda, IODA ,Ioda")
		if got := buildFeedPollers(st, lg); len(got) != 3 {
			t.Fatalf("case-variant duplicates produced %d pollers, want 3", len(got))
		}
	})

	t.Run("repeated configured feed builds it twice", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "radar,radar")
		t.Setenv("NETWEATHER_RADAR_TOKEN", "radar-token")
		got := buildFeedPollers(st, lg)
		if len(got) != 2 {
			t.Fatalf("NETWEATHER_FEEDS=radar,radar produced %d pollers, want 2", len(got))
		}
		for _, p := range got {
			if p.Feed != "radar" {
				t.Errorf("poller feed = %q, want radar", p.Feed)
			}
		}
	})

	t.Run("duplicate list values are all kept", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "statuspage,ris-live")
		t.Setenv("NETWEATHER_STATUSPAGE_URLS",
			"https://ok.example,https://ok.example, https://ok.example")
		t.Setenv("NETWEATHER_RIS_ASNS", "15169,15169")

		got := buildFeedPollers(st, lg)
		if len(got) != 2 {
			t.Fatalf("pollers = %d, want 2: %+v", len(got), got)
		}
		if urls := got[0].Source.(*feeds.Statuspage).URLs; len(urls) != 3 {
			t.Errorf("statuspage URLs = %v, want all three entries kept", urls)
		}
		if asns := got[1].Source.(*feeds.RISLive).ASNs; len(asns) != 2 || asns[0] != 15169 || asns[1] != 15169 {
			t.Errorf("ris ASNs = %v, want both duplicate entries kept", asns)
		}
	})

	t.Run("repeated overrides keep the last valid entry", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "ioda")
		// The last valid entry wins, and a trailing invalid entry does not
		// clobber the valid one that came before it.
		t.Setenv("NETWEATHER_FEED_INTERVALS", "ioda=15m,ioda=20m,ioda=soon")
		t.Setenv("NETWEATHER_FEED_TIMEOUTS", "ioda=90s,ioda=100s")

		got := buildFeedPollers(st, lg)
		if len(got) != 1 {
			t.Fatalf("pollers = %d, want 1: %+v", len(got), got)
		}
		if got[0].Every != 20*time.Minute {
			t.Errorf("interval = %v, want the last valid override 20m", got[0].Every)
		}
		if timeout := feedSourceClient(t, got[0].Source).Timeout; timeout != 100*time.Second {
			t.Errorf("timeout = %v, want the last override 100s", timeout)
		}
	})
}

// TestBuildFeedPollersMalformedURLOverrides pins that an override which is not
// a usable HTTPS URL never replaces the compiled endpoint: the value is
// ignored with a warning and the feed keeps working. A status page list drops
// only the malformed entries and skips the feed when none survive.
func TestBuildFeedPollersMalformedURLOverrides(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	clearFeedEnv(t)
	st, lg := feedTestStore(t)

	malformed := []string{
		"not a url",
		"https://",
		"ftp://example.com/feed",
		"://broken",
	}

	for _, raw := range malformed {
		t.Run(raw, func(t *testing.T) {
			clearFeedEnv(t)
			t.Setenv("NETWEATHER_FEEDS",
				"ioda,radar,statuspage,aws-status,gcp-status,azure-status,atlas,ris-live")
			t.Setenv("NETWEATHER_RADAR_TOKEN", "radar-token")
			t.Setenv("NETWEATHER_STATUSPAGE_URLS", "https://status.example")
			t.Setenv("NETWEATHER_ATLAS_MEASUREMENTS", "1001")
			t.Setenv("NETWEATHER_RIS_ASNS", "15169")
			t.Setenv("NETWEATHER_IODA_URL", raw)
			t.Setenv("NETWEATHER_RADAR_URL", raw)
			t.Setenv("NETWEATHER_AWS_STATUS_URL", raw)
			t.Setenv("NETWEATHER_GCP_STATUS_URL", raw)
			t.Setenv("NETWEATHER_AZURE_STATUS_URL", raw)
			t.Setenv("NETWEATHER_ATLAS_URL", raw)
			t.Setenv("NETWEATHER_RIS_URL", raw)

			got := buildFeedPollers(st, lg)
			if len(got) != 8 {
				t.Fatalf("pollers = %d, want 8: %+v", len(got), got)
			}
			checks := []struct {
				feed string
				got  string
				want string
			}{
				{"ioda", got[0].Source.(*feeds.IODA).Endpoint, feeds.DefaultIODAEndpoint},
				{"radar", got[1].Source.(*feeds.Radar).BaseURL, feeds.DefaultRadarBase},
				{"statuspage", got[2].Source.(*feeds.Statuspage).URLs[0], "https://status.example"},
				{"aws-status", got[3].Source.(*feeds.RSSStatus).URL, feeds.DefaultAWSStatusURL},
				{"gcp-status", got[4].Source.(*feeds.GCPStatus).URL, feeds.DefaultGCPStatusURL},
				{"azure-status", got[5].Source.(*feeds.RSSStatus).URL, feeds.DefaultAzureStatusURL},
				{"atlas", got[6].Source.(*feeds.Atlas).Endpoint, feeds.DefaultAtlasEndpoint},
				{"ris-live", got[7].Source.(*feeds.RISLive).Endpoint, feeds.DefaultRISLiveEndpoint},
			}
			for _, c := range checks {
				if c.got != c.want {
					t.Errorf("%s URL = %q, want the compiled default %q", c.feed, c.got, c.want)
				}
			}
		})
	}

	t.Run("statuspage drops malformed entries and keeps valid ones", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "statuspage")
		t.Setenv("NETWEATHER_STATUSPAGE_URLS",
			"https://ok.example, not a url, https://, ,https://second.example")

		got := buildFeedPollers(st, lg)
		if len(got) != 1 {
			t.Fatalf("pollers = %d, want 1: %+v", len(got), got)
		}
		urls := got[0].Source.(*feeds.Statuspage).URLs
		if len(urls) != 2 || urls[0] != "https://ok.example" || urls[1] != "https://second.example" {
			t.Errorf("statuspage URLs = %v, want only the two valid entries", urls)
		}
	})

	t.Run("statuspage with only malformed URLs is skipped", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "statuspage")
		t.Setenv("NETWEATHER_STATUSPAGE_URLS", "not a url, https://, ftp://example.com")

		if got := buildFeedPollers(st, lg); len(got) != 0 {
			t.Fatalf("pollers = %+v, want none", got)
		}
	})
}

// TestBuildFeedPollersMalformedOverrideEntries pins the interval and timeout
// override parser at the buildFeedPollers level: an entry that is not
// feed=duration, has no feed name, has no value, names a duration out of
// range, or is unparseable is ignored, and the affected feed keeps its
// compiled default. Valid entries on both bounds are honoured.
func TestBuildFeedPollersMalformedOverrideEntries(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	clearFeedEnv(t)
	st, lg := feedTestStore(t)

	t.Setenv("NETWEATHER_FEEDS",
		"ioda,radar,statuspage,aws-status,gcp-status,azure-status,atlas,ris-live")
	t.Setenv("NETWEATHER_RADAR_TOKEN", "radar-token")
	t.Setenv("NETWEATHER_STATUSPAGE_URLS", "https://status.example")
	t.Setenv("NETWEATHER_ATLAS_MEASUREMENTS", "1001")
	t.Setenv("NETWEATHER_RIS_ASNS", "15169")

	// ioda: no "=" at all. radar: empty feed name. statuspage: empty value.
	// aws-status: unparseable duration, then two valid duplicates (last wins),
	// then an invalid entry that must not clobber the valid ones.
	// gcp-status: below the one-minute floor. azure-status: above the 24h cap.
	// atlas and ris-live: valid, including both bounds of the range.
	t.Setenv("NETWEATHER_FEED_INTERVALS",
		"ioda, =15m, statuspage=, aws-status=soon, aws-status=7m, "+
			"aws-status=9m, aws-status=25h, gcp-status=30s, azure-status=25h, "+
			"atlas=2h, ris-live=45m")
	t.Setenv("NETWEATHER_FEED_TIMEOUTS",
		"ioda=90s, radar, statuspage=, aws-status=1s, gcp-status=10m, "+
			"azure-status=2m, atlas=5s, ris-live=5m")

	got := buildFeedPollers(st, lg)
	if len(got) != 8 {
		t.Fatalf("pollers = %d, want 8: %+v", len(got), got)
	}

	wantEvery := []time.Duration{
		5 * time.Minute,  // ioda: no "=" entry ignored, default holds
		10 * time.Minute, // radar: empty name ignored, default holds
		5 * time.Minute,  // statuspage: empty value ignored, default holds
		9 * time.Minute,  // aws-status: last valid duplicate wins
		5 * time.Minute,  // gcp-status: 30s below the floor, default holds
		5 * time.Minute,  // azure-status: 25h above the cap, default holds
		2 * time.Hour,    // atlas: valid
		45 * time.Minute, // ris-live: valid
	}
	wantTimeout := []time.Duration{
		90 * time.Second,   // ioda: valid
		feedRequestTimeout, // radar: no "=" entry ignored, default holds
		feedRequestTimeout, // statuspage: empty value ignored, default holds
		feedRequestTimeout, // aws-status: 1s below the floor, default holds
		feedRequestTimeout, // gcp-status: 10m above the cap, default holds
		2 * time.Minute,    // azure-status: valid
		5 * time.Second,    // atlas: the minimum bound, inclusive
		5 * time.Minute,    // ris-live: the maximum bound, inclusive
	}
	for i, p := range got {
		if p.Every != wantEvery[i] {
			t.Errorf("%s interval = %v, want %v", p.Feed, p.Every, wantEvery[i])
		}
		if timeout := feedSourceClient(t, p.Source).Timeout; timeout != wantTimeout[i] {
			t.Errorf("%s timeout = %v, want %v", p.Feed, timeout, wantTimeout[i])
		}
	}
}

// TestBuildLevelPollersDuplicateAndLimitEdges pins the level feed's edge
// cases: the opt-in is a substring check, so a duplicated name still builds
// exactly one poller; an out-of-range or unparseable limit falls back to the
// bounded default; and the summary endpoint override must be HTTPS.
func TestBuildLevelPollersDuplicateAndLimitEdges(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	clearFeedEnv(t)
	st, lg := feedTestStore(t)

	t.Run("duplicated opt-in builds one poller", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "ioda-level,ioda-level")
		got := buildLevelPollers(st, lg)
		if len(got) != 1 || got[0].Feed != "ioda-level" {
			t.Fatalf("duplicated opt-in produced %+v, want exactly one level poller", got)
		}
		if got[0].Every != 5*time.Minute {
			t.Errorf("interval = %v, want the default 5m", got[0].Every)
		}
		if source := got[0].Source.(*feeds.IODA); source.LevelLimit != feeds.DefaultIODALevelLimit {
			t.Errorf("level limit = %d, want the default %d",
				source.LevelLimit, feeds.DefaultIODALevelLimit)
		}
	})

	for _, raw := range []string{"abc", "-3", "0", "101", "1000000"} {
		t.Run("invalid limit "+raw, func(t *testing.T) {
			clearFeedEnv(t)
			t.Setenv("NETWEATHER_FEEDS", "ioda-level")
			t.Setenv("NETWEATHER_IODA_LEVEL_LIMIT", raw)
			source := buildLevelPollers(st, lg)[0].Source.(*feeds.IODA)
			if source.LevelLimit != feeds.DefaultIODALevelLimit {
				t.Errorf("limit = %d, want the bounded default %d",
					source.LevelLimit, feeds.DefaultIODALevelLimit)
			}
		})
	}

	t.Run("inclusive upper bound is honoured", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "ioda-level")
		t.Setenv("NETWEATHER_IODA_LEVEL_LIMIT", "100")
		source := buildLevelPollers(st, lg)[0].Source.(*feeds.IODA)
		if source.LevelLimit != 100 {
			t.Errorf("limit = %d, want 100", source.LevelLimit)
		}
	})

	t.Run("summary endpoint override must be https", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "ioda-level")
		t.Setenv("NETWEATHER_IODA_SUMMARY_URL", "http://insecure.example/summary")
		source := buildLevelPollers(st, lg)[0].Source.(*feeds.IODA)
		if source.SummaryEndpoint != feeds.DefaultIODASummaryEndpoint {
			t.Errorf("summary endpoint = %q, want the compiled default", source.SummaryEndpoint)
		}

		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "ioda-level")
		t.Setenv("NETWEATHER_IODA_SUMMARY_URL", " https://summary.example/v2/summary ")
		source = buildLevelPollers(st, lg)[0].Source.(*feeds.IODA)
		if source.SummaryEndpoint != "https://summary.example/v2/summary" {
			t.Errorf("summary endpoint = %q, want the trimmed override", source.SummaryEndpoint)
		}
	})
}

// TestBuildRISStreamsDuplicateAndURLEdges pins the real-time stream's edge
// cases: the feed-list opt-in is a substring check, so duplicates still build
// one stream; duplicate ASNs are all kept; a valid WSS override is applied
// while a malformed or plaintext one keeps the compiled endpoint.
func TestBuildRISStreamsDuplicateAndURLEdges(t *testing.T) {
	// No t.Parallel: this test sets environment variables.
	clearFeedEnv(t)
	st, lg := feedTestStore(t)

	t.Run("feed-list opt-in with duplicates builds one stream", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "ris-live-ws,ris-live-ws")
		t.Setenv("NETWEATHER_RIS_STREAM", "")
		t.Setenv("NETWEATHER_RIS_ASNS", "15169")
		got := buildRISStreams(st, lg)
		if len(got) != 1 {
			t.Fatalf("streams = %d, want exactly one", len(got))
		}
		if got[0].URL != feeds.DefaultRISLiveWSURL {
			t.Errorf("stream URL = %q, want the compiled default", got[0].URL)
		}
	})

	t.Run("duplicate ASNs are all kept", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "ris-live-ws")
		t.Setenv("NETWEATHER_RIS_STREAM", "")
		t.Setenv("NETWEATHER_RIS_ASNS", "15169,15169, bad, -5")
		got := buildRISStreams(st, lg)
		if len(got) != 1 {
			t.Fatalf("streams = %d, want one", len(got))
		}
		asns := got[0].ASNs
		if len(asns) != 2 || asns[0] != 15169 || asns[1] != 15169 {
			t.Errorf("ASNs = %v, want both duplicates kept and the invalid entries dropped", asns)
		}
	})

	t.Run("valid wss override is applied", func(t *testing.T) {
		clearFeedEnv(t)
		t.Setenv("NETWEATHER_FEEDS", "ris-live-ws")
		t.Setenv("NETWEATHER_RIS_STREAM", "")
		t.Setenv("NETWEATHER_RIS_ASNS", "15169")
		t.Setenv("NETWEATHER_RIS_WS_URL", "wss://ws.example/v1/stream")
		got := buildRISStreams(st, lg)
		if len(got) != 1 || got[0].URL != "wss://ws.example/v1/stream" {
			t.Fatalf("stream = %+v, want the wss override", got)
		}
	})

	for _, raw := range []string{"not a url", "https://", "ws://insecure.example/ws", "://broken"} {
		t.Run("malformed override "+raw, func(t *testing.T) {
			clearFeedEnv(t)
			t.Setenv("NETWEATHER_FEEDS", "ris-live-ws")
			t.Setenv("NETWEATHER_RIS_STREAM", "")
			t.Setenv("NETWEATHER_RIS_ASNS", "15169")
			t.Setenv("NETWEATHER_RIS_WS_URL", raw)
			got := buildRISStreams(st, lg)
			if len(got) != 1 || got[0].URL != feeds.DefaultRISLiveWSURL {
				t.Fatalf("stream = %+v, want the compiled default endpoint", got)
			}
		})
	}
}
