package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/feeds"
)

func TestDisableTargetAdapter(t *testing.T) {
	t.Parallel()

	var (
		called bool
		gotID  string
	)
	adapter := targetDisabler(func(_ context.Context, id string) (bool, error) {
		called = true
		gotID = id
		return true, nil
	})

	ok, err := adapter.DisableTarget(context.Background(), "svc-chase")
	if err != nil {
		t.Fatalf("DisableTarget: %v", err)
	}
	if !called || !ok || gotID != "svc-chase" {
		t.Fatalf("adapter call = called:%v ok:%v id:%q", called, ok, gotID)
	}

	adapter = targetDisabler(func(context.Context, string) (bool, error) {
		return false, errors.New("refused")
	})
	if _, err := adapter.DisableTarget(context.Background(), "svc-chase"); err == nil {
		t.Fatal("adapter swallowed the underlying error")
	}
}

func TestAPIErrorText(t *testing.T) {
	t.Parallel()

	if got := apiErrorText([]byte(`{"error":{"code":"bad","message":"the reason"}}`)); got != "the reason" {
		t.Fatalf("envelope message = %q", got)
	}
	if got := apiErrorText([]byte("  raw failure  ")); got != "raw failure" {
		t.Fatalf("plain body = %q", got)
	}
	if got := apiErrorText(nil); got != "no response body" {
		t.Fatalf("empty body = %q", got)
	}
	long := strings.Repeat("x", 300)
	got := apiErrorText([]byte(long))
	if got != long[:200] {
		t.Fatalf("long body length = %d, want 200", len(got))
	}
}

func TestCompactSelectors(t *testing.T) {
	t.Parallel()

	got := compactSelectors(debugScope{
		Target: "chase.com", Vantage: "direct", Component: "probe", ErrorClass: "tcp_refused",
	})
	if got != "target=chase.com,vantage=direct,component=probe,error_class=tcp_refused" {
		t.Fatalf("selectors = %q", got)
	}
	if got := compactSelectors(debugScope{}); got != "" {
		t.Fatalf("empty selectors = %q", got)
	}
}

func TestDebugClientEnvironment(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("  file-token  \n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("NETWEATHER_API_URL", "")
	t.Setenv("NETWEATHER_UI_TOKEN", "")
	t.Setenv("NETWEATHER_UI_TOKEN_FILE", tokenFile)
	client, err := newDebugClient()
	if err != nil {
		t.Fatalf("newDebugClient: %v", err)
	}
	if client.base != "http://127.0.0.1:2600" || client.token != "file-token" {
		t.Fatalf("client = %+v", client)
	}

	t.Setenv("NETWEATHER_UI_TOKEN_FILE", filepath.Join(dir, "missing"))
	if _, err := newDebugClient(); err == nil || !strings.Contains(err.Error(), "read token file") {
		t.Fatalf("missing token file error = %v", err)
	}

	t.Setenv("NETWEATHER_UI_TOKEN_FILE", "")
	t.Setenv("NETWEATHER_UI_TOKEN", "direct-token")
	t.Setenv("NETWEATHER_API_URL", "ftp://example.invalid")
	if _, err := newDebugClient(); err == nil || !strings.Contains(err.Error(), "not an http(s) URL") {
		t.Fatalf("invalid URL error = %v", err)
	}
}

func TestBundleHelperEdges(t *testing.T) {
	for _, tc := range []struct {
		name string
		body []byte
		want string
	}{
		{"invalid envelope", []byte("{"), "unreadable envelope"},
		{"missing key", []byte(`{"meta":{}}`), "envelope has no data"},
		{"data not a list", []byte(`{"data":"nope"}`), "data is not a list"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(jsonLines(tc.body, "data")); !strings.Contains(got, tc.want) {
				t.Fatalf("jsonLines() = %q, want %q", got, tc.want)
			}
		})
	}

	if got := string(jsonLines([]byte(`{"data":[{"a":1},{"b":2}]}`), "data")); got != "{\"a\":1}\n{\"b\":2}\n" {
		t.Fatalf("jsonLines valid = %q", got)
	}
	if got := jsonLines([]byte(`{"data":[]}`), "data"); len(got) != 0 {
		t.Fatalf("jsonLines empty = %q", got)
	}

	if got := splitLines([]byte("\n")); got != nil {
		t.Fatalf("splitLines empty = %v", got)
	}
	got := splitLines([]byte("one\ntwo\n"))
	if len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("splitLines = %v", got)
	}

	t.Setenv("NETWEATHER_CONFIG", filepath.Join(t.TempDir(), "missing.yaml"))
	if got := string(redactedConfig()); !strings.Contains(got, "config unavailable") {
		t.Fatalf("missing config = %q", got)
	}

	client := &debugClient{
		base:  "http://example.invalid",
		token: "token",
		http: &http.Client{Transport: doctorRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Status:     "500 Internal Server Error",
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("broken")),
				Request:    req,
			}, nil
		})},
	}
	if _, err := client.get(context.Background(), "/api/v1/meta"); err == nil || !strings.Contains(err.Error(), "500 Internal Server Error") {
		t.Fatalf("get non-200 error = %v", err)
	}

	if err := writeTarGz(t.TempDir(), nil); err == nil {
		t.Fatal("a directory was accepted as the bundle output path")
	}
}

func TestDoctorCommandRejectsBadArguments(t *testing.T) {
	t.Parallel()

	if err := doctorCommand([]string{"--does-not-exist"}, io.Discard); err == nil {
		t.Fatal("an unknown flag was accepted")
	}
	if err := doctorCommand([]string{"extra"}, io.Discard); err == nil {
		t.Fatal("an unexpected argument was accepted")
	}
}

func TestDebugCommandRejectsBadArgumentsAndEdges(t *testing.T) {
	t.Parallel()

	if err := debugCommand(nil, io.Discard); err == nil || !strings.Contains(err.Error(), "expected enable, status, or disable") {
		t.Fatalf("empty args error = %v", err)
	}

	if err := debugCommand([]string{"unknown"}, io.Discard); err == nil || !strings.Contains(err.Error(), "unknown subcommand") {
		t.Fatalf("unknown subcommand error = %v", err)
	}

	if err := debugCommand([]string{"enable", "--does-not-exist"}, io.Discard); err == nil {
		t.Fatal("debug enable accepted unknown flag")
	}

	if err := debugCommand([]string{"status", "--does-not-exist"}, io.Discard); err == nil {
		t.Fatal("debug status accepted unknown flag")
	}

	if err := debugCommand([]string{"status", "extra-arg"}, io.Discard); err == nil || !strings.Contains(err.Error(), "unexpected argument") {
		t.Fatalf("debug status unexpected arg error = %v", err)
	}

	if err := debugCommand([]string{"disable", "--does-not-exist"}, io.Discard); err == nil {
		t.Fatal("debug disable accepted unknown flag")
	}

	if err := debugCommand([]string{"disable"}, io.Discard); err == nil || !strings.Contains(err.Error(), "--all or --id is required") {
		t.Fatalf("debug disable missing flags error = %v", err)
	}

	if err := debugCommand([]string{"disable", "--all", "--id", "123"}, io.Discard); err == nil || !strings.Contains(err.Error(), "choose --all or --id, not both") {
		t.Fatalf("debug disable both flags error = %v", err)
	}
}

// TestSplitListEdgeCases covers the comma-list helper used for operator env
// values: empty and whitespace-only input yields no entries, and blank
// entries are trimmed away instead of becoming empty targets.
func TestSplitListEdgeCases(t *testing.T) {
	t.Parallel()

	if got := splitList(""); len(got) != 0 {
		t.Fatalf("empty input = %q, want no entries", got)
	}
	if got := splitList("   "); len(got) != 0 {
		t.Fatalf("whitespace input = %q, want no entries", got)
	}
	if got := splitList(",,"); len(got) != 0 {
		t.Fatalf("comma-only input = %q, want no entries", got)
	}
	if got := splitList("a,,b,"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("blank entries kept = %q", got)
	}
	if got := splitList(" a , b\t"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("entries not trimmed = %q", got)
	}
	if got := splitList("single"); len(got) != 1 || got[0] != "single" {
		t.Fatalf("single entry = %q", got)
	}
}

// TestDebugTTLWhitespaceAndBoundaries pins the edges debugTTL does not reach
// with happy-path inputs: a whitespace-only --until is treated as absent, a
// padded --until is trimmed before parsing, a negative --for is treated as
// absent, an --until equal to now is past, and the one-hour ceiling is
// inclusive on both the duration and the absolute form.
func TestDebugTTLWhitespaceAndBoundaries(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	t.Run("whitespace until is absent", func(t *testing.T) {
		t.Parallel()
		if _, err := debugTTL(0, "   ", now); err == nil || !strings.Contains(err.Error(), "is required") {
			t.Fatalf("whitespace-only --until error = %v", err)
		}
		if _, err := debugTTL(0, "\t\n", now); err == nil || !strings.Contains(err.Error(), "is required") {
			t.Fatalf("tab/newline --until error = %v", err)
		}
	})

	t.Run("padded until is trimmed", func(t *testing.T) {
		t.Parallel()
		got, err := debugTTL(0, "  2026-12-25T12:15:00Z  ", now)
		if err != nil {
			t.Fatalf("padded --until: %v", err)
		}
		if got != 15*time.Minute {
			t.Fatalf("ttl = %v, want 15m", got)
		}
	})

	t.Run("negative for is absent", func(t *testing.T) {
		t.Parallel()
		if _, err := debugTTL(-5*time.Minute, "", now); err == nil || !strings.Contains(err.Error(), "is required") {
			t.Fatalf("negative --for error = %v", err)
		}
	})

	t.Run("one hour ceiling is inclusive", func(t *testing.T) {
		t.Parallel()
		got, err := debugTTL(time.Hour, "", now)
		if err != nil || got != time.Hour {
			t.Fatalf("exactly 1h --for = (%v, %v), want (1h, nil)", got, err)
		}
		got, err = debugTTL(0, now.Add(time.Hour).Format(time.RFC3339), now)
		if err != nil || got != time.Hour {
			t.Fatalf("exactly 1h --until = (%v, %v), want (1h, nil)", got, err)
		}
		if _, err := debugTTL(0, now.Add(time.Hour+time.Nanosecond).Format(time.RFC3339Nano), now); err == nil || !strings.Contains(err.Error(), "maximum is 1h") {
			t.Fatalf("1h+1ns --until error = %v", err)
		}
	})

	t.Run("until equal to now is past", func(t *testing.T) {
		t.Parallel()
		if _, err := debugTTL(0, now.Format(time.RFC3339), now); err == nil || !strings.Contains(err.Error(), "in the past") {
			t.Fatalf("--until now error = %v", err)
		}
	})
}

// TestParseFeedDurationsBoundariesAndWhitespace covers the boundary handling
// of the feed override parser: min and max are inclusive, values just outside
// are rejected, names and values are trimmed and lower-cased, and a
// whitespace-only setting yields no overrides.
func TestParseFeedDurationsBoundariesAndWhitespace(t *testing.T) {
	const setting = "NETWEATHER_CLI_HELPER_FEED_DURATIONS"
	lg := coverageLogger()

	t.Setenv(setting, "   ")
	if got := parseFeedDurations(setting, time.Minute, time.Hour, lg); got != nil {
		t.Fatalf("whitespace-only setting = %+v, want nil", got)
	}

	t.Setenv(setting, " IODA = 5m , radar=30s ,, =10m, x= ")
	got := parseFeedDurations(setting, time.Minute, time.Hour, lg)
	if len(got) != 1 || got["ioda"] != 5*time.Minute {
		t.Fatalf("trimmed overrides = %+v, want only ioda=5m", got)
	}

	t.Setenv(setting, "a=1m,b=24h,c=59s,d=24h1s")
	got = parseFeedDurations(setting, time.Minute, 24*time.Hour, lg)
	if len(got) != 2 || got["a"] != time.Minute || got["b"] != 24*time.Hour {
		t.Fatalf("interval bounds = %+v, want only a=1m and b=24h", got)
	}

	t.Setenv(setting, "a=5s,b=5m,c=4s,d=5m1s")
	got = parseFeedDurations(setting, 5*time.Second, 5*time.Minute, lg)
	if len(got) != 2 || got["a"] != 5*time.Second || got["b"] != 5*time.Minute {
		t.Fatalf("timeout bounds = %+v, want only a=5s and b=5m", got)
	}
}

// TestIodaLookbackFromEnvEdges covers the env lookback parser: unset and
// whitespace-only values keep the compiled default, the min and max bounds are
// inclusive, and anything invalid or out of range falls back to the default.
func TestIodaLookbackFromEnvEdges(t *testing.T) {
	lg := coverageLogger()

	cases := []struct {
		name string
		env  string
		want time.Duration
	}{
		{"unset", "", feeds.DefaultIODALookback},
		{"whitespace", "   ", feeds.DefaultIODALookback},
		{"valid", "2h", 2 * time.Hour},
		{"lower bound", "1h", feeds.MinIODALookback},
		{"upper bound", "24h", feeds.MaxIODALookback},
		{"below lower bound", "30m", feeds.DefaultIODALookback},
		{"above upper bound", "48h", feeds.DefaultIODALookback},
		{"invalid", "abc", feeds.DefaultIODALookback},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NETWEATHER_IODA_LOOKBACK", tc.env)
			if got := iodaLookbackFromEnv(lg); got != tc.want {
				t.Fatalf("lookback = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestAPIErrorTextFormattingEdges covers the output formatting edges: a
// whitespace-only body reads as no body, the 200-byte cut is exact (a 200-byte
// body passes through, 201 is cut), an envelope with an empty message falls
// back to the raw body, the envelope message is not trimmed, and a
// non-object JSON body falls back to the raw body.
func TestAPIErrorTextFormattingEdges(t *testing.T) {
	t.Parallel()

	if got := apiErrorText([]byte("  \t\n ")); got != "no response body" {
		t.Fatalf("whitespace body = %q", got)
	}

	exact := strings.Repeat("x", 200)
	if got := apiErrorText([]byte(exact)); got != exact {
		t.Fatalf("200-byte body was altered: len = %d", len(got))
	}

	over := strings.Repeat("y", 201)
	if got := apiErrorText([]byte(over)); got != over[:200] {
		t.Fatalf("201-byte body = %q, want the first 200 bytes", got)
	}

	emptyMsg := []byte(`{"error":{"code":"x","message":""}}`)
	if got := apiErrorText(emptyMsg); got != string(emptyMsg) {
		t.Fatalf("empty-message envelope = %q, want the raw body", got)
	}

	if got := apiErrorText([]byte(`{"error":{"message":"  spaced  "}}`)); got != "  spaced  " {
		t.Fatalf("envelope message was trimmed: %q", got)
	}

	if got := apiErrorText([]byte(`[1,2]`)); got != "[1,2]" {
		t.Fatalf("non-object envelope = %q, want the raw body", got)
	}
}

// TestCompactSelectorsPartialFields covers partial selector sets: only the
// fields that are set appear, in the fixed order, joined by commas.
func TestCompactSelectorsPartialFields(t *testing.T) {
	t.Parallel()

	if got := compactSelectors(debugScope{Target: "chase.com"}); got != "target=chase.com" {
		t.Fatalf("target only = %q", got)
	}
	if got := compactSelectors(debugScope{ErrorClass: "tcp_refused"}); got != "error_class=tcp_refused" {
		t.Fatalf("error class only = %q", got)
	}
	if got := compactSelectors(debugScope{Vantage: "direct", Component: "probe"}); got != "vantage=direct,component=probe" {
		t.Fatalf("partial selectors = %q", got)
	}
}

// TestDebugClientWhitespaceEnv covers the env edges of newDebugClient: a
// whitespace-only URL falls back to the default base, a padded URL with
// trailing slashes is trimmed, and a whitespace-only token or token file is
// treated as unset.
func TestDebugClientWhitespaceEnv(t *testing.T) {
	dir := t.TempDir()
	blankToken := filepath.Join(dir, "blank-token")
	if err := os.WriteFile(blankToken, []byte("   \n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("NETWEATHER_API_URL", "   ")
	t.Setenv("NETWEATHER_UI_TOKEN", "   ")
	t.Setenv("NETWEATHER_UI_TOKEN_FILE", blankToken)
	if _, err := newDebugClient(); err == nil || !strings.Contains(err.Error(), "set NETWEATHER_UI_TOKEN") {
		t.Fatalf("whitespace token env and file error = %v", err)
	}

	t.Setenv("NETWEATHER_API_URL", "  http://127.0.0.1:9999///  ")
	t.Setenv("NETWEATHER_UI_TOKEN", "tok")
	t.Setenv("NETWEATHER_UI_TOKEN_FILE", "")
	client, err := newDebugClient()
	if err != nil {
		t.Fatalf("newDebugClient: %v", err)
	}
	if client.base != "http://127.0.0.1:9999" || client.token != "tok" {
		t.Fatalf("client = %+v", client)
	}
}
