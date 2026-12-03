package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/seed"
)

type rootZoneErrorReader struct{}

func (rootZoneErrorReader) Read([]byte) (int, error) {
	return 0, errors.New("read failed")
}

func TestRootZoneURLOverride(t *testing.T) {
	t.Setenv("NETWEATHER_ROOT_ZONE_URL", "  https://mirror.example/root.zone  ")
	if got := rootZoneURL(); got != "https://mirror.example/root.zone" {
		t.Fatalf("rootZoneURL = %q", got)
	}

	t.Setenv("NETWEATHER_ROOT_ZONE_URL", "")
	if got := rootZoneURL(); got != seed.RootZoneURL {
		t.Fatalf("rootZoneURL = %q, want %q", got, seed.RootZoneURL)
	}
}

func TestFetchRootZoneOverHTTPS(t *testing.T) {
	body := "ad.\t172800\tIN\tNS\tns1.nic.ad.\n"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("root zone fetch sent no User-Agent")
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	old := rootZoneClient
	rootZoneClient = func() *http.Client { return srv.Client() }
	t.Cleanup(func() { rootZoneClient = old })

	got, err := fetchRootZone(context.Background(), srv.URL+"/root.zone")
	if err != nil {
		t.Fatalf("fetchRootZone: %v", err)
	}
	if got != body {
		t.Fatalf("body = %q", got)
	}

	_, err = fetchRootZone(context.Background(), srv.URL+"/missing")
	if err == nil || !strings.Contains(err.Error(), "returned 404") {
		t.Fatalf("non-200 error = %v", err)
	}
}

func TestReadRootZoneReportsReaderErrors(t *testing.T) {
	if _, err := readRootZone(rootZoneErrorReader{}); err == nil {
		t.Fatal("a failing root zone reader was accepted")
	}
}
