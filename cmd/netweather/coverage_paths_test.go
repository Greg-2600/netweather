package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/config"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestNewInstrumentsBuildsEveryInstrument(t *testing.T) {
	t.Setenv("NETWEATHER_CONTACT", "ops@example.invalid")

	instruments := newInstruments()
	for name, present := range map[string]bool{
		"http": instruments.HTTP != nil,
		"tls":  instruments.TLS != nil,
		"tcp":  instruments.TCP != nil,
		"dns":  instruments.DNS != nil,
		"doh":  instruments.DoH != nil,
		"dot":  instruments.DoT != nil,
		"quic": instruments.QUIC != nil,
		"ntp":  instruments.NTP != nil,
		"icmp": instruments.ICMP != nil,
	} {
		if !present {
			t.Errorf("newInstruments left %s unset", name)
		}
	}
	if instruments.HTTP.UserAgent == "" || instruments.DoH.UserAgent == "" {
		t.Fatal("the user agent was not applied to the HTTP instruments")
	}
}

func TestCorridorTraceStepRejectsUnparseableAndBlockedEndpoints(t *testing.T) {
	step := corridorTraceStep(coverageLogger())

	if _, err := step(context.Background(), "missing-port"); err == nil {
		t.Fatal("an endpoint without a port was accepted")
	}

	// Loopback is rejected by the egress policy before any socket is opened,
	// so this stays offline and never depends on a host route.
	if _, err := step(context.Background(), "127.0.0.1:443"); err == nil {
		t.Fatal("a loopback endpoint was accepted for a corridor trace")
	} else if !strings.Contains(err.Error(), "resolve") {
		t.Fatalf("blocked endpoint error = %v, want a resolve refusal", err)
	}
}

func TestConfiguredCorridorEndpointsReportsConfigFailure(t *testing.T) {
	t.Setenv("NETWEATHER_CONFIG", filepath.Join(t.TempDir(), "missing.yaml"))

	if got := configuredCorridorEndpoints(coverageLogger()).CorridorEndpoints(context.Background()); got != nil {
		t.Fatalf("endpoints from a missing config = %+v, want nil", got)
	}
	if got := configuredCorridorEndpoints(nil).CorridorEndpoints(context.Background()); got != nil {
		t.Fatalf("endpoints with no logger = %+v, want nil", got)
	}
}

func TestTorUnmeasurableReturnsNilWhenTheReadFails(t *testing.T) {
	st := openCoverageStore(t)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	if got := torUnmeasurable(context.Background(), st, coverageLogger().Logger, "tor"); got != nil {
		t.Fatalf("unmeasurable ids from a closed store = %+v, want nil", got)
	}
	if got := torUnmeasurable(context.Background(), st, nil, "tor"); got != nil {
		t.Fatalf("unmeasurable ids without a logger = %+v, want nil", got)
	}
}

func TestBuildTorVantageReportsStoreRegistrationFailure(t *testing.T) {
	st := openCoverageStore(t)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	direct := []agent.Target{{ID: "a", Instrument: "http", Interval: time.Minute}}
	ag, budget, err := buildTorVantage(context.Background(), st, direct, coverageLogger(),
		"netweather/test", torSpec{Socks: "127.0.0.1:9050", ID: "tor-test"}, 1, 1)
	if err == nil {
		t.Fatal("a vantage that could not be registered was accepted")
	}
	if ag != nil || budget != nil {
		t.Fatalf("failed build returned agent=%v budget=%v", ag != nil, budget != nil)
	}
}

func TestNewTorAgentRejectsBadSpecsAndLimits(t *testing.T) {
	st := openCoverageStore(t)
	lg := coverageLogger()

	t.Run("bad spec", func(t *testing.T) {
		t.Setenv("NETWEATHER_TOR", "true")
		t.Setenv("NETWEATHER_TOR_VANTAGES", "DE")
		t.Setenv("NETWEATHER_TOR_MAX", "")
		if _, _, err := newTorAgent(context.Background(), st, nil, lg, "netweather/test"); err == nil {
			t.Fatal("a malformed vantage spec was accepted")
		}
	})

	t.Run("bad limit", func(t *testing.T) {
		t.Setenv("NETWEATHER_TOR", "true")
		t.Setenv("NETWEATHER_TOR_VANTAGES", "")
		t.Setenv("NETWEATHER_TOR_SOCKS", "127.0.0.1:9050")
		t.Setenv("NETWEATHER_TOR_MAX", "0")
		if _, _, err := newTorAgent(context.Background(), st, nil, lg, "netweather/test"); err == nil {
			t.Fatal("a non-positive Tor target cap was accepted")
		}
	})
}

func TestValidateSkipVantagesRejectsUnknownID(t *testing.T) {
	targets := []agent.Target{{ID: "t1", SkipVantages: []string{"tor-zz"}}}
	if err := validateSkipVantages(targets, []string{"local", "tor"}); err == nil {
		t.Fatal("an unknown explicit vantage id was accepted")
	}

	targets = []agent.Target{{ID: "t1", SkipVantages: []string{"local", "tor"}}}
	if err := validateSkipVantages(targets, []string{"local", "tor"}); err != nil {
		t.Fatalf("known vantages were rejected: %v", err)
	}
}

func TestSelectTorTargetsDefaultsTheVantageID(t *testing.T) {
	direct := []agent.Target{{ID: "a", Instrument: "http", Interval: time.Minute}}

	got := selectTorTargets(direct, 1, "", nil)
	if len(got) != 1 || got[0].Vantage != "tor" {
		t.Fatalf("selection = %+v, want the default tor vantage", got)
	}
}

func TestWriteEnvelopeReportsWriterErrors(t *testing.T) {
	err := writeEnvelope(failingExportWriter{err: errors.New("disk full")}, cliEnvelope{})
	if err == nil || !strings.Contains(err.Error(), "write json") {
		t.Fatalf("error = %v, want a JSON write failure", err)
	}
}

func TestRemoveScopeReportsTransportAndResponseErrors(t *testing.T) {
	transportErr := &debugClient{
		base:  "http://example.invalid",
		token: "token",
		http: &http.Client{Transport: doctorRoundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial failed")
		})},
	}
	err := removeScope(context.Background(), transportErr, "dbg-1")
	if err == nil || !strings.Contains(err.Error(), "dial failed") {
		t.Fatalf("transport error = %v", err)
	}

	statusErr := &debugClient{
		base:  "http://example.invalid",
		token: "token",
		http: &http.Client{Transport: doctorRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Status:     "500 Internal Server Error",
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"boom","message":"scope is busy"}}`)),
				Request:    req,
			}, nil
		})},
	}
	err = removeScope(context.Background(), statusErr, "dbg-1")
	if err == nil || !strings.Contains(err.Error(), "scope is busy") {
		t.Fatalf("status error = %v, want the API message", err)
	}
}

func TestDebugDisableSurfacesAPIAndArgumentFailures(t *testing.T) {
	t.Setenv("NETWEATHER_UI_TOKEN", "token")
	t.Setenv("NETWEATHER_UI_TOKEN_FILE", "")

	if err := debugDisable([]string{"--not-a-flag"}, io.Discard); err == nil {
		t.Fatal("an unknown flag was accepted")
	}

	t.Setenv("NETWEATHER_API_URL", "ftp://example.invalid")
	if err := debugDisable([]string{"--id", "dbg-1"}, io.Discard); err == nil {
		t.Fatal("a non-HTTP API URL was accepted")
	}

	cases := []struct {
		name    string
		args    []string
		handler http.HandlerFunc
		want    string
	}{
		{
			name: "list fails",
			args: []string{"--all"},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"error":{"message":"maintenance"}}`)
			},
			want: "maintenance",
		},
		{
			name: "list is not json",
			args: []string{"--all"},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "{")
			},
			want: "unexpected end",
		},
		{
			name: "delete all fails",
			args: []string{"--all"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					_, _ = io.WriteString(w, `{"data":[{"id":"dbg-1"}]}`)
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":{"message":"scope is busy"}}`)
			},
			want: "scope is busy",
		},
		{
			name: "delete one fails",
			args: []string{"--id", "dbg-1"},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":{"message":"scope is busy"}}`)
			},
			want: "scope is busy",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			t.Setenv("NETWEATHER_API_URL", srv.URL)

			err := debugDisable(tc.args, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestEnrichmentLoopSkipsBlockedTargetsOffline(t *testing.T) {
	st := openCoverageStore(t)
	ctx := context.Background()
	if err := st.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertTarget(ctx, store.Target{
		ID: "blocked", Host: "127.0.0.1", Port: 443, Probe: "http",
		Name: "Blocked", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	t.Setenv("NETWEATHER_ENRICH", "")
	t.Setenv("NETWEATHER_PEERINGDB", "false")

	// The only target is a loopback literal, so the guarded dialer refuses it
	// before a socket is opened. The loop should log and continue, then stop on
	// the cancelled context instead of waiting six hours for the next pass.
	runCtx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	enrichmentLoop(runCtx, st, coverageLogger())
}

func TestAgentTargetFromConfigRejectsUnsupportedProbeAndBadExpect(t *testing.T) {
	if _, err := agentTargetFromConfig(config.Target{
		ID: "t1", Host: "example.com", Port: 443, Probe: "not-implemented",
	}); err == nil || !strings.Contains(err.Error(), "not implemented") {
		t.Fatalf("unsupported probe error = %v", err)
	}

	if _, err := agentTargetFromConfig(config.Target{
		ID: "t2", Host: "example.com", Port: 443, Probe: "tcp",
		Expect: config.Expect{BodyRegex: "("},
	}); err == nil || !strings.Contains(err.Error(), "body_regex") {
		t.Fatalf("bad expectation error = %v", err)
	}
}

func TestConfiguredTargetFileReportsMissingConfig(t *testing.T) {
	t.Setenv("NETWEATHER_CONFIG", filepath.Join(t.TempDir(), "missing.yaml"))

	if _, _, _, err := configuredTargetFile(); err == nil {
		t.Fatal("a missing config file was accepted")
	}
}

func TestParseFeedDurationsIgnoresInvalidEntries(t *testing.T) {
	const setting = "NETWEATHER_TEST_FEED_DURATIONS"
	lg := coverageLogger()

	if got := parseFeedDurations(setting, time.Minute, time.Hour, lg); got != nil {
		t.Fatalf("unset overrides = %+v, want nil", got)
	}

	t.Setenv(setting, "ioda=5m, broken, =10m, blank=, negative=-1m, tiny=1s")
	got := parseFeedDurations(setting, time.Minute, time.Hour, lg)
	if len(got) != 1 || got["ioda"] != 5*time.Minute {
		t.Fatalf("overrides = %+v, want only ioda=5m", got)
	}
}
