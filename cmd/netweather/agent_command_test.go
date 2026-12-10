package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

func clearAgentEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"NETWEATHER_SERVER_URL",
		"NETWEATHER_VANTAGE",
		"NETWEATHER_AGENT_TOKEN",
		"NETWEATHER_AGENT_SIGNING_SECRET",
		"NETWEATHER_AGENT_CLIENT_CERT",
		"NETWEATHER_AGENT_CLIENT_KEY",
		"NETWEATHER_CONFIG",
	} {
		t.Setenv(name, "")
	}
}

func TestAgentCommandRequiresServerAndVantage(t *testing.T) {
	clearAgentEnv(t)

	if err := agentCommand(nil, io.Discard); err == nil || !strings.Contains(err.Error(), "server") {
		t.Fatalf("missing server error = %v", err)
	}
	if err := agentCommand([]string{"--server", "http://127.0.0.1:1"}, io.Discard); err == nil || !strings.Contains(err.Error(), "vantage") {
		t.Fatalf("missing vantage error = %v", err)
	}
	if err := agentCommand([]string{"--not-a-flag"}, io.Discard); err == nil {
		t.Fatal("an unknown flag was accepted")
	}
}

func TestAgentCommandRejectsUnreadableConfig(t *testing.T) {
	clearAgentEnv(t)

	err := agentCommand([]string{
		"--server", "http://127.0.0.1:1",
		"--vantage", "remote",
		"--config", filepath.Join(t.TempDir(), "missing.yaml"),
		"--once",
	}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "config") {
		t.Fatalf("missing config error = %v", err)
	}
}

func TestAgentCommandOnceWithoutTargetsDoesNotCallTheServer(t *testing.T) {
	clearAgentEnv(t)

	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	t.Cleanup(srv.Close)

	if err := agentCommand([]string{
		"--server", srv.URL,
		"--vantage", "remote",
		"--config", "",
		"--once",
	}, io.Discard); err != nil {
		t.Fatalf("agentCommand --once: %v", err)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("an empty target file posted %d request(s)", got)
	}
}

func TestRemoteSinkRejectsAnUnbuildableRequest(t *testing.T) {
	sink := &remoteSink{server: "://bad", vantage: "remote"}
	if err := sink.Record(context.Background(), nil); err == nil ||
		!strings.Contains(err.Error(), "build request") {
		t.Fatalf("bad server URL error = %v", err)
	}
}

func TestRemoteSinkStillPostsWhenTheClientCertificateIsUnusable(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		posts.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	certPath := filepath.Join(dir, "client.pem")
	keyPath := filepath.Join(dir, "client-key.pem")
	if err := os.WriteFile(certPath, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}

	sink := &remoteSink{
		server:         srv.URL,
		vantage:        "remote",
		clientCertPath: certPath,
		clientKeyPath:  keyPath,
	}
	if err := sink.Record(context.Background(), []store.Probe{
		{TargetID: "t1", VantageID: "remote", TS: time.Now()},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if posts.Load() != 1 {
		t.Fatalf("posts = %d, want 1", posts.Load())
	}
}

type agentRoundTripFunc func(*http.Request) (*http.Response, error)

func (f agentRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRemoteSinkSurfacesATransportError(t *testing.T) {
	sink := &remoteSink{
		server:  "http://example.invalid",
		vantage: "remote",
		client: &http.Client{Transport: agentRoundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, io.ErrUnexpectedEOF
		})},
	}
	if err := sink.Record(context.Background(), []store.Probe{
		{TargetID: "t1", VantageID: "remote", TS: time.Now()},
	}); err == nil || !strings.Contains(err.Error(), "post batch") {
		t.Fatalf("transport error = %v", err)
	}
}

func TestAgentCommandOnceProbesWithoutLiveNetwork(t *testing.T) {
	clearAgentEnv(t)

	dir := t.TempDir()
	configPath := filepath.Join(dir, "targets.yaml")
	config := `version: 1
targets:
  - name: Documentation
    host: 192.0.2.1
    port: 443
    probe: tcp
    class: network
`
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	// The target is in the documentation range, which netx refuses before it
	// dials. The server URL is invalid, so the failed batch is reported without
	// opening a socket either: this asserts the one-shot loop offline.
	err := agentCommand([]string{
		"--server", "://bad",
		"--vantage", "remote",
		"--config", configPath,
		"--once",
	}, io.Discard)
	if err != nil {
		t.Fatalf("agentCommand --once: %v", err)
	}
}
