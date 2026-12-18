package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

func TestRemoteSinkPostsTheBatch(t *testing.T) {
	t.Parallel()

	var (
		mu      sync.Mutex
		gotPath string
		gotAuth string
		gotType string
		gotBody map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotType = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"vantage":"remote","recorded":1}}`))
	}))
	t.Cleanup(srv.Close)

	sink := &remoteSink{server: srv.URL, vantage: "remote", token: "secret"}
	err := sink.Record(context.Background(), []store.Probe{
		{TargetID: "t1", VantageID: "remote", TS: time.Now()},
	})
	if err != nil {
		t.Fatalf("Record: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotPath != "/api/v1/vantages/remote/reports" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAuth != "Bearer secret" {
		t.Fatalf("auth = %q", gotAuth)
	}
	if gotType != "application/json" {
		t.Fatalf("content type = %q", gotType)
	}
	probes, _ := gotBody["probes"].([]any)
	if len(probes) != 1 {
		t.Fatalf("probes = %v", gotBody)
	}
}

func TestRemoteSinkSurfacesServerError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":"unavailable","message":"no"}}`))
	}))
	t.Cleanup(srv.Close)

	sink := &remoteSink{server: srv.URL, vantage: "remote", token: "secret"}
	err := sink.Record(context.Background(), []store.Probe{{TargetID: "t1", VantageID: "remote", TS: time.Now()}})
	if err == nil {
		t.Fatal("expected an error on 503")
	}
}

func TestRemoteSinkSignsTheBatch(t *testing.T) {
	t.Parallel()

	const secret = "shared-signing-secret"
	var (
		mu     sync.Mutex
		gotSig string
		gotRaw []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		gotSig = r.Header.Get("X-Netweather-Signature")
		gotRaw, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"vantage":"remote","recorded":1}}`))
	}))
	t.Cleanup(srv.Close)

	sink := &remoteSink{
		server:        srv.URL,
		vantage:       "remote",
		token:         "secret",
		signingSecret: secret,
	}
	err := sink.Record(context.Background(), []store.Probe{
		{TargetID: "t1", VantageID: "remote", TS: time.Now()},
	})
	if err != nil {
		t.Fatalf("Record: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(gotRaw)
	want := hex.EncodeToString(mac.Sum(nil))
	if gotSig != want {
		t.Fatalf("signature = %q, want %q", gotSig, want)
	}
}

func TestRemoteSinkLoadsClientCertificate(t *testing.T) {
	t.Parallel()

	certSrv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	cert := certSrv.TLS.Certificates[0]
	certSrv.Close()

	dir := t.TempDir()
	certPath := filepath.Join(dir, "client.pem")
	keyPath := filepath.Join(dir, "client-key.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})
	keyDER, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatalf("marshal client key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	sink := &remoteSink{
		server:         srv.URL,
		vantage:        "remote",
		token:          "secret",
		clientCertPath: certPath,
		clientKeyPath:  keyPath,
	}
	if err := sink.Record(context.Background(), []store.Probe{
		{TargetID: "t1", VantageID: "remote", TS: time.Now()},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	transport, ok := sink.client.Transport.(*http.Transport)
	if !ok || transport.TLSClientConfig == nil || len(transport.TLSClientConfig.Certificates) != 1 {
		t.Fatalf("client certificate was not loaded: %#v", sink.client.Transport)
	}
}
