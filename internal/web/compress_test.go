package web_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strings"
	"testing"
	"time"
)

// identityClient asks for gzip explicitly and does not transparently decode it,
// so the tests can assert what actually crossed the wire.
func identityClient(t *testing.T) *http.Client {
	t.Helper()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{
		Jar:       jar,
		Timeout:   10 * time.Second,
		Transport: &http.Transport{DisableCompression: true},
	}
}

func getWithGzip(t *testing.T, client *http.Client, url string) *http.Response {
	t.Helper()

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// TestStaticTextAssetsAreCompressed covers the bandwidth win: the shared
// glossary, stylesheet, scripts, and projection SVGs are re-fetched on every
// page because Cache-Control is no-store, and gzip cuts each one by roughly
// two thirds.
func TestStaticTextAssetsAreCompressed(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client := identityClient(t)

	for _, path := range []string{
		"/static/glossary.json",
		"/static/app.css",
		"/static/atlas.js",
		"/static/us-projection.svg",
	} {
		resp := getWithGzip(t, client, ts.URL+path) //nolint:bodyclose // closed below
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("%s: read body: %v", path, err)
		}

		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: status = %d", path, resp.StatusCode)
		}
		if got := resp.Header.Get("Content-Encoding"); got != "gzip" {
			t.Errorf("%s: Content-Encoding = %q, want gzip", path, got)
			continue
		}
		if got := resp.Header.Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
			t.Errorf("%s: Vary = %q, want Accept-Encoding", path, got)
		}
		// Compression is applied inside the security-header middleware, so the
		// policy and the browser hardening must still be on the response.
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: nosniff = %q", path, got)
		}
		if got := resp.Header.Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'self'") {
			t.Errorf("%s: CSP = %q", path, got)
		}

		reader, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s: gzip reader: %v", path, err)
		}
		got, err := io.ReadAll(reader)
		if err != nil {
			t.Fatalf("%s: decompress: %v", path, err)
		}
		want, err := os.ReadFile("static/" + strings.TrimPrefix(path, "/static/"))
		if err != nil {
			t.Fatalf("%s: read source: %v", path, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s: decompressed body is not the asset", path)
		}
		if len(raw) >= len(want) {
			t.Errorf("%s: gzip did not save bytes (%d >= %d)", path, len(raw), len(want))
		}
	}
}

func TestSmallStaticAssetStaysIdentity(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client := identityClient(t)

	resp := getWithGzip(t, client, ts.URL+"/static/favicon.svg") //nolint:bodyclose // closed below
	page := body(t, resp)
	if page == "" {
		t.Fatal("favicon body is empty")
	}
	if got := resp.Header.Get("Content-Encoding"); got != "" {
		t.Fatalf("small asset was compressed: %q", got)
	}
	if got := resp.Header.Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Fatalf("Vary = %q, want Accept-Encoding", got)
	}
}

// TestSecretBearingHTMLIsNeverCompressed pins the BREACH guardrail. The login
// page carries the access token and a CSRF token; every signed-in page carries
// a CSRF token. None of them may be gzipped, however large the atlas render is.
func TestSecretBearingHTMLIsNeverCompressed(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client := identityClient(t)

	loginPage := getWithGzip(t, client, ts.URL+"/login") //nolint:bodyclose // closed below
	loginBody := body(t, loginPage)
	if got := loginPage.Header.Get("Content-Encoding"); got != "" {
		t.Fatalf("login page was compressed: %q", got)
	}
	if !strings.Contains(loginBody, `name="csrf"`) || !strings.Contains(loginBody, testToken) {
		t.Fatal("login page no longer carries its token and CSRF field")
	}

	login(t, ts, client, testToken)

	atlas := getWithGzip(t, client, ts.URL+"/") //nolint:bodyclose // closed below
	atlasBody := body(t, atlas)
	if got := atlas.Header.Get("Content-Encoding"); got != "" {
		t.Fatalf("atlas page was compressed: %q", got)
	}
	if len(atlasBody) < 1024 {
		t.Fatalf("atlas page is only %d bytes; the render is too small to prove the guardrail", len(atlasBody))
	}
	if !strings.Contains(atlasBody, `name="csrf"`) {
		t.Fatal("atlas page no longer embeds the CSRF token the guardrail is about")
	}
}

func TestEventStreamIsNeverCompressed(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client := identityClient(t)
	login(t, ts, client, testToken)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/event-stream") {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Encoding"); got != "" {
		t.Fatalf("event stream was compressed: %q", got)
	}
}
