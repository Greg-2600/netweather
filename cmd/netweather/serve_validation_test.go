package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/logging"
)

// cleanServeEnv gives each serve test a loopback listener, a private data
// directory, and no optional outbound features, so a validation failure is the
// only thing the test can reach. Tests using it must not run in parallel:
// t.Setenv mutates the process environment.
func cleanServeEnv(t *testing.T) string {
	t.Helper()

	dataDir := t.TempDir()
	for k, v := range map[string]string{
		"NETWEATHER_UI_LISTEN":         "127.0.0.1:2600",
		"NETWEATHER_UI_TOKEN":          "",
		"NETWEATHER_UI_TOKEN_FILE":     "",
		"NETWEATHER_UI_ALLOW_PUBLIC":   "",
		"NETWEATHER_TRUSTED_PROXIES":   "",
		"NETWEATHER_DATA":              dataDir,
		"NETWEATHER_SEED":              "none",
		"NETWEATHER_CONFIG":            "",
		"NETWEATHER_CALENDAR":          "",
		"NETWEATHER_LOGOS":             "",
		"NETWEATHER_LOGO_REFRESH_DAYS": "",
		"NETWEATHER_DAILY_MB":          "",
		"NETWEATHER_RATE_LIMIT":        "",
		"NETWEATHER_TOR":               "",
		"NETWEATHER_TOR_SOCKS":         "",
		"NETWEATHER_TOR_VANTAGES":      "",
		"NETWEATHER_TRACE_ENABLED":     "",
		"NETWEATHER_ENRICH":            "",
		"NETWEATHER_METRICS":           "",
		"NETWEATHER_REMOTE_VANTAGES":   "",
	} {
		t.Setenv(k, v)
	}
	return dataDir
}

func serveTestLogger(t *testing.T) *logging.Logger {
	t.Helper()

	lg, err := logging.New(logging.DefaultConfig(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lg.Close() })
	return lg
}

func TestServeRejectsBadProxyConfigurationBeforeOpeningAnything(t *testing.T) {
	cleanServeEnv(t)
	t.Setenv("NETWEATHER_TRUSTED_PROXIES", "192.0.2.0/33")

	err := serve(serveTestLogger(t))
	if err == nil || !strings.Contains(err.Error(), "NETWEATHER_TRUSTED_PROXIES") {
		t.Fatalf("serve = %v, want a trusted-proxy configuration error", err)
	}
}

func TestServeRejectsAnUnusableDataDirectory(t *testing.T) {
	cleanServeEnv(t)
	file := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(file, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETWEATHER_DATA", file)

	if err := serve(serveTestLogger(t)); err == nil {
		t.Fatal("serve accepted a data path that is a regular file")
	}
}

func TestServeRejectsAnInvalidCalendarBeforeLoadingTargets(t *testing.T) {
	cleanServeEnv(t)
	path := filepath.Join(t.TempDir(), "calendar.yaml")
	if err := os.WriteFile(path, []byte("not: [valid"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETWEATHER_CALENDAR", path)

	if err := serve(serveTestLogger(t)); err == nil {
		t.Fatal("serve accepted a malformed calendar")
	}
}

func TestServeRejectsAMalformedTargetConfig(t *testing.T) {
	cleanServeEnv(t)
	path := filepath.Join(t.TempDir(), "targets.yaml")
	if err := os.WriteFile(path, []byte("version: 1\ntargets: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETWEATHER_CONFIG", path)

	if err := serve(serveTestLogger(t)); err == nil {
		t.Fatal("serve accepted a malformed target config")
	}
}

func TestServeRejectsInvalidLogoConfiguration(t *testing.T) {
	cleanServeEnv(t)
	t.Setenv("NETWEATHER_LOGOS", "not-a-boolean")

	err := serve(serveTestLogger(t))
	if err == nil || !strings.Contains(err.Error(), "NETWEATHER_LOGOS") {
		t.Fatalf("serve = %v, want a logo configuration error", err)
	}
}

func TestServeRejectsAnInvalidDailyBudget(t *testing.T) {
	cleanServeEnv(t)
	t.Setenv("NETWEATHER_DAILY_MB", "-1")

	err := serve(serveTestLogger(t))
	if err == nil || !strings.Contains(err.Error(), "NETWEATHER_DAILY_MB") {
		t.Fatalf("serve = %v, want a daily-budget error", err)
	}
}

func TestServeRejectsAnInvalidRateLimit(t *testing.T) {
	cleanServeEnv(t)
	t.Setenv("NETWEATHER_RATE_LIMIT", "0")

	err := serve(serveTestLogger(t))
	if err == nil || !strings.Contains(err.Error(), "NETWEATHER_RATE_LIMIT") {
		t.Fatalf("serve = %v, want a rate-limit error", err)
	}
}

func TestServeStopsWhenLateStartupValidationFails(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "malformed tor vantage list",
			env: map[string]string{
				"NETWEATHER_TOR":          "true",
				"NETWEATHER_TOR_VANTAGES": "usa=127.0.0.1:9050",
			},
			want: "NETWEATHER_TOR_VANTAGES",
		},
		{
			name: "listener port out of range",
			env: map[string]string{
				"NETWEATHER_UI_LISTEN": "127.0.0.1:70000",
			},
			want: "listen",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cleanServeEnv(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			err := serve(serveTestLogger(t))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("serve = %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestServeWarnsWhenTheTokenComesFromTheEnvironment(t *testing.T) {
	cleanServeEnv(t)
	t.Setenv("NETWEATHER_UI_LISTEN", "0.0.0.0:2600")
	t.Setenv("NETWEATHER_UI_TOKEN", "0123456789abcdef")
	t.Setenv("NETWEATHER_RATE_LIMIT", "0")

	var logs bytes.Buffer
	lg, err := logging.New(logging.DefaultConfig(), &logs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lg.Close() })

	// The token warning is emitted while the configuration is still valid; the
	// invalid rate limit then stops startup before any listener or probe.
	err = serve(lg)
	if err == nil || !strings.Contains(err.Error(), "NETWEATHER_RATE_LIMIT") {
		t.Fatalf("serve = %v, want a rate-limit error", err)
	}
	if err := lg.Close(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "UI token came from the environment") {
		t.Fatalf("startup log does not warn about an environment token:\n%s", logs.String())
	}
}
