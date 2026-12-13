package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/netx"
	"github.com/Greg-2600/netweather/internal/probe"
)

// coverageFailingWriter is a sink that refuses every write, so a command's
// output error path can be checked without touching a disk.
type coverageFailingWriter struct {
	err error
}

func (w coverageFailingWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func closedHTTPURL(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return "http://" + addr
}

func coverageDebugEnv(t *testing.T, base, token string) {
	t.Helper()
	t.Setenv("NETWEATHER_API_URL", base)
	t.Setenv("NETWEATHER_UI_TOKEN", token)
	t.Setenv("NETWEATHER_UI_TOKEN_FILE", "")
}

func TestDisableCommandRejectsInvalidInput(t *testing.T) {
	coverageDebugEnv(t, "http://127.0.0.1:1", "token")

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"unknown flag", []string{"--not-a-flag"}},
		{"missing target", nil},
		{"blank target", []string{"   "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := disableCommand(tc.args, io.Discard); err == nil {
				t.Fatalf("disable %v was accepted", tc.args)
			}
		})
	}

	t.Run("no token", func(t *testing.T) {
		coverageDebugEnv(t, "http://127.0.0.1:1", "")
		if err := disableCommand([]string{"chase.com"}, io.Discard); err == nil {
			t.Fatal("disable without a token was accepted")
		}
	})
}

func TestDisableCommandReportsAPIFailures(t *testing.T) {
	const list = `{"data":[{"id":"svc-chase","host":"chase.com"}],"meta":{}}`

	cases := []struct {
		name string
		url  func(*testing.T) string
		body string
		code int
	}{
		{
			name: "target list transport error",
			url:  closedHTTPURL,
		},
		{
			name: "target list is not json",
			url: func(t *testing.T) string {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = io.WriteString(w, "not-json")
				}))
				t.Cleanup(srv.Close)
				return srv.URL
			},
		},
		{
			name: "target list is not ok",
			url: func(t *testing.T) string {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = io.WriteString(w, `{"error":{"message":"maintenance"}}`)
				}))
				t.Cleanup(srv.Close)
				return srv.URL
			},
		},
		{
			name: "disable call transport error",
			url: func(t *testing.T) string {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						_, _ = io.WriteString(w, list)
						return
					}
					hijacker, ok := w.(http.Hijacker)
					if !ok {
						t.Fatal("test server does not support hijacking")
					}
					conn, _, err := hijacker.Hijack()
					if err == nil {
						_ = conn.Close()
					}
				}))
				t.Cleanup(srv.Close)
				return srv.URL
			},
		},
		{
			name: "disable call is not ok",
			url: func(t *testing.T) string {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						_, _ = io.WriteString(w, list)
						return
					}
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = io.WriteString(w, `{"error":{"message":"scope is busy"}}`)
				}))
				t.Cleanup(srv.Close)
				return srv.URL
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			coverageDebugEnv(t, tc.url(t), "token")
			if err := disableCommand([]string{"chase.com"}, io.Discard); err == nil {
				t.Fatal("a failed API call was accepted")
			}
		})
	}
}

func TestDebugEnableReportsRequestFailures(t *testing.T) {
	t.Run("unknown flag", func(t *testing.T) {
		if err := debugEnable([]string{"--not-a-flag"}, io.Discard); err == nil {
			t.Fatal("an unknown flag was accepted")
		}
	})

	t.Run("no token", func(t *testing.T) {
		coverageDebugEnv(t, "http://127.0.0.1:1", "")
		if err := debugEnable([]string{"--for", "1m"}, io.Discard); err == nil {
			t.Fatal("debug enable without a token was accepted")
		}
	})

	t.Run("transport error", func(t *testing.T) {
		coverageDebugEnv(t, closedHTTPURL(t), "token")
		err := debugEnable([]string{"--for", "1m"}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "debug enable") {
			t.Fatalf("transport error = %v", err)
		}
	})

	t.Run("api refusal", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"scope already exists"}}`)
		}))
		t.Cleanup(srv.Close)
		coverageDebugEnv(t, srv.URL, "token")

		err := debugEnable([]string{"--for", "1m"}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "scope already exists") {
			t.Fatalf("api refusal = %v", err)
		}
	})

	t.Run("malformed success body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, "not-json")
		}))
		t.Cleanup(srv.Close)
		coverageDebugEnv(t, srv.URL, "token")

		if err := debugEnable([]string{"--for", "1m"}, io.Discard); err == nil {
			t.Fatal("a malformed scope response was accepted")
		}
	})
}

func TestDebugStatusReportsReadAndWriteFailures(t *testing.T) {
	t.Run("unknown flag", func(t *testing.T) {
		if err := debugStatus([]string{"--not-a-flag"}, io.Discard); err == nil {
			t.Fatal("an unknown flag was accepted")
		}
	})

	t.Run("transport error", func(t *testing.T) {
		coverageDebugEnv(t, closedHTTPURL(t), "token")
		err := debugStatus(nil, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "debug status") {
			t.Fatalf("transport error = %v", err)
		}
	})

	t.Run("api refusal", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"message":"maintenance"}}`)
		}))
		t.Cleanup(srv.Close)
		coverageDebugEnv(t, srv.URL, "token")

		err := debugStatus(nil, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "maintenance") {
			t.Fatalf("api refusal = %v", err)
		}
	})

	t.Run("malformed body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "not-json")
		}))
		t.Cleanup(srv.Close)
		coverageDebugEnv(t, srv.URL, "token")

		if err := debugStatus(nil, io.Discard); err == nil {
			t.Fatal("a malformed scope list was accepted")
		}
	})

	t.Run("missing data array in json mode", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{}`)
		}))
		t.Cleanup(srv.Close)
		coverageDebugEnv(t, srv.URL, "token")

		var out bytes.Buffer
		if err := debugStatus([]string{"--json"}, &out); err != nil {
			t.Fatalf("debug status: %v", err)
		}
		if !strings.Contains(out.String(), "[]") {
			t.Fatalf("empty status = %q, want an empty array", out.String())
		}
	})

	t.Run("output write error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"data":[{"id":"dbg-1","level":"debug"}]}`)
		}))
		t.Cleanup(srv.Close)
		coverageDebugEnv(t, srv.URL, "token")

		err := debugStatus(nil, coverageFailingWriter{err: errors.New("disk full")})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatalf("output error = %v", err)
		}
	})
}

func TestHealthcheckRejectsMalformedURLs(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
	}{
		{"unparseable", "http://[::1"},
		{"unsupported scheme", "ftp://127.0.0.1/healthz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NETWEATHER_HEALTHCHECK_URL", tc.url)
			if err := healthcheck(); err == nil {
				t.Fatalf("healthcheck accepted %q", tc.url)
			}
		})
	}
}

func TestHealthcheckCommandRejectsBadArguments(t *testing.T) {
	for _, args := range [][]string{{"--not-a-flag"}, {"extra"}} {
		if err := healthcheckCommand(args, io.Discard); err == nil {
			t.Fatalf("healthcheck %v was accepted", args)
		}
	}
}

func TestBackupCommandCoversDefaultDirectoryAndFailures(t *testing.T) {
	t.Run("unknown flag", func(t *testing.T) {
		if err := backupCommand([]string{"--not-a-flag"}, io.Discard); err == nil {
			t.Fatal("an unknown flag was accepted")
		}
	})

	t.Run("default data directory", func(t *testing.T) {
		t.Setenv("NETWEATHER_DATA", "")
		t.Chdir(t.TempDir())

		dest := filepath.Join(t.TempDir(), "backup.db")
		var out bytes.Buffer
		if err := backupCommand([]string{"-o", dest}, &out); err != nil {
			t.Fatalf("backup: %v", err)
		}
		if !strings.Contains(out.String(), "backup written to") {
			t.Fatalf("output = %q", out.String())
		}
		if _, err := os.Stat(filepath.Join("data", "netweather.db")); err != nil {
			t.Fatalf("default data directory was not used: %v", err)
		}
	})

	t.Run("store open failure", func(t *testing.T) {
		dir := t.TempDir()
		blocker := filepath.Join(dir, "data")
		if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_DATA", blocker)

		if err := backupCommand([]string{"-o", filepath.Join(dir, "backup.db")}, io.Discard); err == nil {
			t.Fatal("backup accepted a data path that is a regular file")
		}
	})

	t.Run("output write error", func(t *testing.T) {
		t.Setenv("NETWEATHER_DATA", t.TempDir())
		dest := filepath.Join(t.TempDir(), "backup.db")

		err := backupCommand([]string{"-o", dest}, coverageFailingWriter{err: errors.New("disk full")})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatalf("output error = %v", err)
		}
	})
}

func TestLoadAgentTargetsReportsAMissingFile(t *testing.T) {
	if _, err := loadAgentTargets(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("a missing target file was accepted")
	}
}

type coverageNetError struct{}

func (coverageNetError) Error() string   { return "temporary network failure" }
func (coverageNetError) Timeout() bool   { return true }
func (coverageNetError) Temporary() bool { return true }

func TestTorPinConnectionErrorClassifiesErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"connection refused", syscall.ECONNREFUSED, true},
		{"deadline exceeded", context.DeadlineExceeded, true},
		{"net op error", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("refused")}, true},
		{"net error", coverageNetError{}, true},
		{"message", errors.New("connection reset by peer"), true},
		{"rejected", errors.New("tor rejected the request"), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := torPinConnectionError(tc.err); got != tc.want {
				t.Fatalf("torPinConnectionError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestTorGeoIPCountryReportsControlFailures(t *testing.T) {
	t.Run("dial failure", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		if err := ln.Close(); err != nil {
			t.Fatal(err)
		}
		if got := torGeoIPCountry(context.Background(), addr, "203.0.113.9"); got != "" {
			t.Fatalf("country from a closed control port = %q", got)
		}
	})

	t.Run("malformed replies", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })

		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()

			reader := bufio.NewReader(conn)
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if strings.Contains(line, "GETINFO ip-to-country/") {
					_, _ = io.WriteString(conn,
						"250-not-a-geoip-line\r\n"+
							"250 ip-to-country/203.0.113.9\r\n")
					return
				}
			}
		}()

		if got := torGeoIPCountry(context.Background(), ln.Addr().String(), "203.0.113.9"); got != "" {
			t.Fatalf("country from malformed replies = %q", got)
		}
	})
}

func TestTorExitLookupAndCymruLookup(t *testing.T) {
	t.Run("cymruLookup success and failure", func(t *testing.T) {
		lookup := cymruLookup()
		// Test with loopback/unroutable address which will fail enrichment lookup offline
		asn, country := lookup(context.Background(), netip.MustParseAddr("127.0.0.1"))
		if asn != 0 || country != "" {
			t.Fatalf("unexpected lookup result: asn=%d, country=%q", asn, country)
		}
	})

	t.Run("torExitLookup with and without control", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()

		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			buf := make([]byte, 1024)
			_, _ = conn.Read(buf)
			_, _ = conn.Write([]byte("250-ip-to-country/203.0.113.9=DE\r\n250 OK\r\n"))
		}()

		lookupWithout := torExitLookup("")
		asn, country := lookupWithout(context.Background(), netip.MustParseAddr("203.0.113.9"))
		if asn != 0 || country != "" {
			t.Fatalf("expected empty without control, got %d, %s", asn, country)
		}

		lookupWith := torExitLookup(ln.Addr().String())
		asnWith, countryWith := lookupWith(context.Background(), netip.MustParseAddr("203.0.113.9"))
		if countryWith != "DE" {
			t.Fatalf("expected country DE from control port, got %q", countryWith)
		}
		_ = asnWith
	})
}

func TestVerifyTorExitWithRetrySucceedsAndHonoursCancellation(t *testing.T) {
	body := "ip=203.0.113.9\n"

	t.Run("success", func(t *testing.T) {
		lookup := func(context.Context, netip.Addr) (int, string) { return 64500, "US" }
		got, err := verifyTorExitWithRetry(context.Background(),
			probe.NewHTTPWithTransport(pinTransport{body: body}), lookup, "US")
		if err != nil {
			t.Fatalf("verify: %v", err)
		}
		if got != "203.0.113.9,AS64500,US" {
			t.Fatalf("value = %q", got)
		}
	})

	t.Run("cancelled while waiting to retry", func(t *testing.T) {
		lookup := func(context.Context, netip.Addr) (int, string) { return 0, "" }
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		_, err := verifyTorExitWithRetry(ctx,
			probe.NewHTTPWithTransport(pinTransport{body: body}), lookup, "US")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded", err)
		}
	})
}

func TestWriteTarGzRemovesAPartialBundleOnHeaderError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bundle.tar.gz")

	err := writeTarGz(path, []bundleFile{{Name: "bad\x00name", Body: []byte("x")}})
	if err == nil {
		t.Fatal("an invalid tar header was accepted")
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial bundle was left behind: %v", statErr)
	}
}

func TestSeedCommandCoversArgumentAndStoreFailures(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "targets.yaml")
	if err := os.WriteFile(cfg, []byte(`version: 1
targets:
  - name: Example
    host: example.com
    port: 443
    probe: http
    class: reference
    tier: 0
`), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("unknown flag", func(t *testing.T) {
		if err := seedCommand([]string{"--not-a-flag"}, io.Discard); err == nil {
			t.Fatal("an unknown flag was accepted")
		}
	})

	t.Run("extra argument", func(t *testing.T) {
		if err := seedCommand([]string{"extra"}, io.Discard); err == nil {
			t.Fatal("an extra argument was accepted")
		}
	})

	t.Run("default data directory", func(t *testing.T) {
		t.Setenv("NETWEATHER_CONFIG", cfg)
		t.Setenv("NETWEATHER_DATA", "")
		t.Chdir(t.TempDir())

		var out bytes.Buffer
		if err := seedCommand(nil, &out); err != nil {
			t.Fatalf("seed: %v", err)
		}
		if !strings.Contains(out.String(), "seeded 1 targets") {
			t.Fatalf("output = %q", out.String())
		}
		if _, err := os.Stat(filepath.Join("data", "netweather.db")); err != nil {
			t.Fatalf("default data directory was not used: %v", err)
		}
	})

	t.Run("store open failure", func(t *testing.T) {
		blocker := filepath.Join(dir, "data-file")
		if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CONFIG", cfg)
		t.Setenv("NETWEATHER_DATA", blocker)

		if err := seedCommand(nil, io.Discard); err == nil {
			t.Fatal("seed accepted a data path that is a regular file")
		}
	})

	t.Run("missing config for check", func(t *testing.T) {
		t.Setenv("NETWEATHER_CONFIG", filepath.Join(dir, "missing.yaml"))
		t.Setenv("NETWEATHER_DATA", t.TempDir())

		if err := seedCommand([]string{"--check"}, io.Discard); err == nil {
			t.Fatal("seed --check accepted a missing config file")
		}
	})

	t.Run("missing config for diff", func(t *testing.T) {
		t.Setenv("NETWEATHER_CONFIG", filepath.Join(dir, "missing.yaml"))
		t.Setenv("NETWEATHER_DATA", t.TempDir())

		if err := seedCommand([]string{"--diff"}, io.Discard); err == nil {
			t.Fatal("seed --diff accepted a missing config file")
		}
	})

	t.Run("country anchor fetch failure", func(t *testing.T) {
		t.Setenv("NETWEATHER_CONFIG", "")
		t.Setenv("NETWEATHER_DATA", t.TempDir())
		t.Setenv("NETWEATHER_ROOT_ZONE_URL", "ftp://example.invalid/root.zone")

		if err := seedCommand([]string{"--country-anchors"}, io.Discard); err == nil {
			t.Fatal("seed --country-anchors accepted a plaintext root-zone URL")
		}
	})
}

func TestConfigStampReportsAMissingPath(t *testing.T) {
	if _, err := configStamp(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("a missing config path was accepted")
	}
}

type coverageRoundTripFunc func(*http.Request) (*http.Response, error)

func (f coverageRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type coverageErrorReader struct{}

func (coverageErrorReader) Read([]byte) (int, error) {
	return 0, errors.New("read failed")
}

func TestFetchRootZoneReportsFetchAndReadFailures(t *testing.T) {
	old := rootZoneClient
	t.Cleanup(func() { rootZoneClient = old })

	t.Run("unparseable URL", func(t *testing.T) {
		if _, err := fetchRootZone(context.Background(), "://bad"); err == nil {
			t.Fatal("an unparseable root-zone URL was accepted")
		}
	})

	t.Run("transport error", func(t *testing.T) {
		rootZoneClient = func() *http.Client {
			return &http.Client{Transport: coverageRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("dial failed")
			})}
		}
		if _, err := fetchRootZone(context.Background(), "https://example.invalid/root.zone"); err == nil {
			t.Fatal("a failed root-zone request was accepted")
		}
	})

	t.Run("body read error", func(t *testing.T) {
		rootZoneClient = func() *http.Client {
			return &http.Client{Transport: coverageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     make(http.Header),
					Body:       io.NopCloser(coverageErrorReader{}),
					Request:    req,
				}, nil
			})}
		}
		if _, err := fetchRootZone(context.Background(), "https://example.invalid/root.zone"); err == nil {
			t.Fatal("an unreadable root-zone body was accepted")
		}
	})
}

type coverageEmptyResolver struct {
	err error
}

func (r coverageEmptyResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return nil, r.err
}

func TestNewInstrumentsWithDialerReportsICMPResolveFailures(t *testing.T) {
	t.Run("resolver error", func(t *testing.T) {
		dialer := &netx.Dialer{
			Policy:   netx.DefaultPolicy(),
			Resolver: coverageEmptyResolver{err: errors.New("resolve failed")},
		}
		instruments := newInstrumentsWithDialer(dialer, "netweather-test")
		if _, err := instruments.ICMP.Resolve(context.Background(), "example.com"); err == nil {
			t.Fatal("an ICMP hostname was resolved without an address")
		}
	})

	t.Run("no addresses", func(t *testing.T) {
		dialer := &netx.Dialer{
			Policy:   netx.DefaultPolicy(),
			Resolver: coverageEmptyResolver{},
		}
		instruments := newInstrumentsWithDialer(dialer, "netweather-test")
		if _, err := instruments.ICMP.Resolve(context.Background(), "example.com"); err == nil ||
			!strings.Contains(err.Error(), "resolved to no addresses") {
			t.Fatalf("empty resolution error = %v", err)
		}
	})
}

func TestBuildTorVantageRejectsBadProxyAndEmptyFleet(t *testing.T) {
	ctx := context.Background()
	st := openCoverageStore(t)
	lg := coverageLogger()
	direct := []agent.Target{{ID: "a", Instrument: "tcp", Interval: time.Minute}}

	if _, _, err := buildTorVantage(ctx, st, direct, lg, "netweather/test",
		torSpec{Socks: "not-a-proxy", ID: "tor-test"}, 1, 1); err == nil {
		t.Fatal("a malformed SOCKS address was accepted")
	}

	if _, _, err := buildTorVantage(ctx, st,
		[]agent.Target{{ID: "dns", Instrument: "dns"}}, lg, "netweather/test",
		torSpec{Socks: "127.0.0.1:19050", ID: "tor-test"}, 1, 1); err == nil ||
		!strings.Contains(err.Error(), "no tcp-based targets") {
		t.Fatalf("empty fleet error = %v", err)
	}
}
