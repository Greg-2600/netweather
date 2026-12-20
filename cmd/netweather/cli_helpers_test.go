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
