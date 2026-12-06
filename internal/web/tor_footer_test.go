package web_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/web"
)

type fakeTorExits struct {
	exits []store.TorExit
	err   error
}

func (f fakeTorExits) TorExits(context.Context) ([]store.TorExit, error) { return f.exits, f.err }

func torFooterPage(t *testing.T, reader web.TorExitReader) string {
	t.Helper()

	m := fixture()
	deps := web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Token:     testToken,
		Version:   "test",
		StartedAt: time.Now(),
	}
	if reader != nil {
		deps.TorExits = reader
	}
	h, err := web.New(deps)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	client, _ := newClient(t)
	login(t, ts, client, testToken)
	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	return body(t, resp)
}

func TestTorFooterSaysNotActiveWithoutTor(t *testing.T) {
	t.Parallel()

	page := torFooterPage(t, nil)
	if !strings.Contains(page, `data-testid="tor-footer"`) || !strings.Contains(page, `data-active="false"`) {
		t.Fatalf("footer missing or active:\n%s", page)
	}
	if !strings.Contains(page, "Tor probing is not active.") {
		t.Error("the not active sentence is missing")
	}
	if strings.Contains(page, `data-testid="tor-exit"`) {
		t.Error("no exit may be listed without Tor")
	}
}

func TestTorFooterListsRealExitCountries(t *testing.T) {
	t.Parallel()

	seen := time.Date(2026, 12, 1, 15, 30, 0, 0, time.UTC)
	page := torFooterPage(t, fakeTorExits{exits: []store.TorExit{
		{VantageID: "tor-de", Country: "DE", Targets: 12, LastSeen: seen},
		{VantageID: "tor-jp", Country: "JP"},
	}})

	for _, want := range []string{
		`data-active="true"`,
		`data-country="DE"`,
		`src="/flag/de.svg"`,
		"12 target(s)",
		`<time datetime="2026-12-01T15:30:00Z" title="2026-12-01 15:30 UTC">`,
		`data-country="JP"`,
		`src="/flag/jp.svg"`,
		"no probes yet",
		"No Tor exit has been used yet",
		"Country level only",
	} {
		// The "no exit used yet" note applies only when nothing was seen.
		if want == "No Tor exit has been used yet" {
			if strings.Contains(page, want) {
				t.Error("the empty note must not show when an exit has been used")
			}
			continue
		}
		if !strings.Contains(page, want) {
			t.Errorf("footer missing %q", want)
		}
	}
	if strings.Contains(page, "Tor probing is not active.") {
		t.Error("an active Tor footer must not claim it is inactive")
	}
}

func TestTorFooterCountsUnmeasurableTargetsPerExit(t *testing.T) {
	t.Parallel()

	seen := time.Date(2026, 12, 1, 15, 30, 0, 0, time.UTC)
	page := torFooterPage(t, fakeTorExits{exits: []store.TorExit{
		{VantageID: "tor-de", Country: "DE", Targets: 12, Unmeasurable: 3, LastSeen: seen},
		{VantageID: "tor-jp", Country: "JP", Targets: 12, LastSeen: seen},
	}})

	if !strings.Contains(page, "12 target(s) (3 unmeasurable)") {
		t.Fatalf("the unmeasurable count is missing:\n%s", page)
	}
	if strings.Contains(page, "0 unmeasurable") {
		t.Error("a fully measurable exit must not render a zero unmeasurable count")
	}
}

func TestTorFooterWhenNoExitHasBeenSeen(t *testing.T) {
	t.Parallel()

	page := torFooterPage(t, fakeTorExits{exits: []store.TorExit{{VantageID: "tor-de", Country: "DE"}}})
	if !strings.Contains(page, "No Tor exit has been used yet") {
		t.Fatalf("empty note missing:\n%s", page)
	}
	if strings.Contains(page, "<time ") {
		t.Error("a never used exit must not show a last seen time")
	}
}

func TestTorFooterNotesUnpinnedAndFailingReader(t *testing.T) {
	t.Parallel()

	page := torFooterPage(t, fakeTorExits{exits: []store.TorExit{{VantageID: "tor"}}})
	if !strings.Contains(page, "Exit country not pinned") {
		t.Error("an unpinned vantage must not invent a country")
	}

	page = torFooterPage(t, fakeTorExits{err: errors.New("boom")})
	if !strings.Contains(page, "Tor exit data is temporarily unavailable.") || strings.Contains(page, "boom") {
		t.Error("a reader failure must be stated without leaking the error")
	}

	page = torFooterPage(t, fakeTorExits{})
	if !strings.Contains(page, "Tor probing is not active.") {
		t.Error("no Tor vantage rows means not active")
	}
}

func TestTorFooterOmitsDisabledStaleUnpinnedVantage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "netweather.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	for _, id := range []string{"tor", "tor-us"} {
		if err := st.EnsureVantage(ctx, id, "socks5", "corroboration"); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.DisableUnusedTorVantages(ctx, map[string]bool{"tor-us": true}); err != nil {
		t.Fatal(err)
	}

	page := torFooterPage(t, st)
	if !strings.Contains(page, `data-country="US"`) {
		t.Error("footer did not list the live pinned exit")
	}
	if strings.Contains(page, "Exit country not pinned") {
		t.Error("footer still shows the disabled unpinned vantage")
	}
}
