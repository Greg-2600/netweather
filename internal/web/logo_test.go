package web_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/web"
)

type fakeLogos struct {
	contentType string
	data        []byte
	ok          bool
	err         error
}

func (f fakeLogos) CachedLogo(context.Context, string) (string, []byte, bool, error) {
	return f.contentType, f.data, f.ok, f.err
}

func logoFixture() *board.Memory {
	return board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", State: board.StateUp, HasLogo: true},
		board.Target{ID: "2", Name: "United", Host: "united.com", State: board.StateDown},
	)
}

func logoServer(t *testing.T, logos web.LogoReader) *httptest.Server {
	t.Helper()
	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    logoFixture(),
		Watcher:   logoFixture(),
		Token:     testToken,
		Version:   "test",
		StartedAt: time.Now(),
		Logos:     logos,
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestLogoServesTheCachedImage(t *testing.T) {
	t.Parallel()

	img := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	ts := logoServer(t, fakeLogos{contentType: "image/png", data: img, ok: true})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/logo/1") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "image/png" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "private, max-age=86400" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}
	if got := resp.Header.Get("Content-Security-Policy"); got != "default-src 'none'" {
		t.Fatalf("CSP = %q", got)
	}
	if page != string(img) {
		t.Fatalf("body = %q", page)
	}
}

func TestLogoFallsBackToTheGeneratedIcon(t *testing.T) {
	t.Parallel()

	ts := logoServer(t, fakeLogos{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/logo/1") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want the generated fallback", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "image/svg+xml") {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Security-Policy"); got != "default-src 'none'" {
		t.Fatalf("CSP = %q", got)
	}
	if !strings.Contains(page, "<svg") || !strings.Contains(page, `aria-label="Chase"`) {
		t.Fatalf("fallback is not the generated icon:\n%s", page)
	}
}

func TestLogoRejectsUnknownAndTraversalIDs(t *testing.T) {
	t.Parallel()

	ts := logoServer(t, fakeLogos{ok: true, contentType: "image/png", data: []byte{1}})
	client, jar := newClient(t)
	login(t, ts, client, testToken)
	client = noRedirectClient(jar)

	for _, path := range []string{
		"/logo/nope",
		"/logo/",
		"/logo/.",
		"/logo/..",
		"/logo/%2e%2e",
		"/logo/..%2f..%2fetc%2fpasswd",
	} {
		resp, err := client.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		_ = body(t, resp)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, resp.StatusCode)
		}
	}
}

func TestLogoRequiresSession(t *testing.T) {
	t.Parallel()

	ts := logoServer(t, fakeLogos{ok: true, contentType: "image/png", data: []byte{1}})
	_, jar := newClient(t)
	client := noRedirectClient(jar)

	resp, err := client.Get(ts.URL + "/logo/1") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want a redirect to login", resp.StatusCode)
	}
}

func TestTilesUseTheLogoOnlyWhenOneIsCached(t *testing.T) {
	t.Parallel()

	ts := logoServer(t, fakeLogos{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `src="/logo/1"`) {
		t.Error("cached target does not use the logo route")
	}
	if !strings.Contains(page, `src="/icon/2.svg"`) {
		t.Error("target without a logo does not fall back to the generated icon")
	}
}
