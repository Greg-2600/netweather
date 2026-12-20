package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

func hubsCSVFixture() *board.Memory {
	return board.NewMemory(
		board.Target{
			ID: "aus-up", Name: "Austin, TX hub — city portal", Host: "aus.example",
			Sector: "us/hub", State: board.StateUp, Stage: "http",
		},
		board.Target{
			ID: "bad", Name: "Malformed hub name", Host: "bad.example",
			Sector: "us/hub", State: board.StateDown, Stage: "http", ErrorClass: "http_timeout",
		},
		board.Target{
			ID: "chi-portal", Name: "Chicago, IL hub — city portal", Host: "chi-portal.example",
			Sector: "us/hub", State: board.StateBlocked, Stage: "http", ErrorClass: "forbidden",
		},
		board.Target{
			ID: "bos-portal", Name: "Boston, MA hub — city portal", Host: "bos-portal.example",
			Sector: "us/hub", State: board.StateBlocked, Stage: "http",
			ErrorClass: "challenge: header:x-amzn-waf-action",
		},
		board.Target{
			ID: "chi-airport", Name: "Chicago, IL hub — ORD airport", Host: "chi-airport.example",
			Sector: "us/hub", State: board.StateUp, Stage: "http",
		},
		board.Target{
			ID: "bos-up", Name: "Boston, MA hub — ferry", Host: "bos-up.example",
			Sector: "us/hub", State: board.StateUp, Stage: "http",
		},
		board.Target{
			ID: "bos-airport", Name: `Boston, MA hub — "airport", inc`,
			Host: `bos, "airport".example`, Sector: "us/hub",
			State: board.StateDown, Stage: "http", ErrorClass: "http_timeout",
			LastUp: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		},
		board.Target{
			ID: "other-sector", Name: "Chase", Host: "chase.example",
			Sector: "financial/banking", State: board.StateDown, Stage: "http",
		},
	)
}

func hubsCSVServer(t *testing.T, token string, src board.Source) *httptest.Server {
	t.Helper()

	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    src,
		Token:     token,
		Version:   "test",
		StartedAt: time.Now(),
	}
	if m, ok := src.(*board.Memory); ok {
		deps.Watcher = m
	}
	h, err := New(deps)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

// TestHubsCSVExportsCityThenEndpointOrder pins the file to the hub view's
// city-worst and endpoint-severity order, with malformed hub names omitted and
// RFC 4180 quoting on hostile fields.
func TestHubsCSVExportsCityThenEndpointOrder(t *testing.T) {
	t.Parallel()

	ts := hubsCSVServer(t, "", hubsCSVFixture())
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/hubs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="hubs.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(raw, "\r\n") {
		t.Fatal("download was not CRLF")
	}

	for _, want := range []string{
		`"""airport"", inc"`,
		`"bos, ""airport"".example"`,
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("RFC 4180 quoting missing %q:\n%s", want, raw)
		}
	}
	if strings.Contains(raw, "Malformed hub name") || strings.Contains(raw, "other-sector") ||
		strings.Contains(raw, "Chase") {
		t.Fatalf("malformed or non-hub target leaked into the hub CSV:\n%s", raw)
	}

	rows := readHubsCSV(t, raw)
	if len(rows) != 7 {
		t.Fatalf("rows = %d, want header + 6 placed endpoints\n%s", len(rows), raw)
	}
	wantIDs := []string{
		// Boston's worst endpoint is Down, so its city block comes first and
		// its endpoints are ordered Down, Blocked (bot challenge), Up.
		"bos-airport", "bos-portal", "bos-up",
		// Chicago's worst is Blocked, then Austin's worst is Up.
		"chi-portal", "chi-airport", "aus-up",
	}
	for i, want := range wantIDs {
		if got := rows[i+1][3]; got != want {
			t.Fatalf("row %d id = %q, want %q (city-worst, endpoint-severity order)",
				i+1, got, want)
		}
	}

	if got := rows[1]; got[0] != "Boston" || got[1] != "MA" ||
		got[2] != `"airport", inc` || got[3] != "bos-airport" ||
		got[4] != `bos, "airport".example` || got[5] != "DOWN" ||
		got[6] != "http" || got[7] != "http_timeout" {
		t.Fatalf("bos-airport row = %#v", got)
	}
	if got := rows[2]; got[0] != "Boston" || got[1] != "MA" ||
		got[2] != "city portal" || got[3] != "bos-portal" ||
		got[4] != "bos-portal.example" || got[5] != "BOT CHALLENGE" ||
		got[6] != "http" || got[7] != "challenge: header:x-amzn-waf-action" {
		t.Fatalf("bos-portal row = %#v", got)
	}
	if got := rows[4]; got[0] != "Chicago" || got[1] != "IL" ||
		got[2] != "city portal" || got[3] != "chi-portal" ||
		got[5] != "BLOCKED" || got[7] != "forbidden" {
		t.Fatalf("chi-portal row = %#v", got)
	}
	if got := rows[6]; got[0] != "Austin" || got[1] != "TX" ||
		got[2] != "city portal" || got[3] != "aus-up" ||
		got[5] != "UP" || got[7] != "" {
		t.Fatalf("aus-up row = %#v", got)
	}

	// Re-encoding the parsed file with the same RFC 4180 writer reproduces the
	// bytes, so the handler did not invent a second quoting dialect.
	var again bytes.Buffer
	cw := csv.NewWriter(&again)
	cw.UseCRLF = true
	if err := cw.WriteAll(rows); err != nil {
		t.Fatal(err)
	}
	if again.String() != raw {
		t.Fatalf("handler bytes differ from encoding/csv:\n%s", raw)
	}
}

func TestHubsCSVEmptyWhenNoPlacedEndpoint(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{
			ID: "bad", Name: "Malformed hub name", Host: "bad.example",
			Sector: "us/hub", State: board.StateDown,
		},
		board.Target{
			ID: "other", Name: "Chase", Host: "chase.example",
			Sector: "financial/banking", State: board.StateUp,
		},
	)
	ts := hubsCSVServer(t, "", m)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/hubs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	if want := strings.Join(hubsCSVHeader, ",") + "\r\n"; raw != want {
		t.Fatalf("empty export = %q, want the header alone %q", raw, want)
	}
}

type hubsCSVFailingSource struct{ err error }

func (f hubsCSVFailingSource) Snapshot(context.Context) ([]board.Target, error) {
	return nil, f.err
}

func TestHubsCSVSnapshotFailure(t *testing.T) {
	t.Parallel()

	secret := "store: SELECT failed on /secret/netweather.db"
	ts := hubsCSVServer(t, "", hubsCSVFailingSource{err: errors.New(secret)})
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/hubs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(raw) != "hubs unavailable" {
		t.Fatalf("snapshot failure = %d %q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, secret) || strings.Contains(raw, "SELECT") {
		t.Fatalf("snapshot failure leaked the internal error:\n%s", raw)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("snapshot failure returned a CSV: %v", resp.Header)
	}
}

func TestHubsCSVWithoutSource(t *testing.T) {
	t.Parallel()

	s := &server{
		deps: Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		auth: newAuthenticator(""),
		now:  time.Now,
	}
	rec := httptest.NewRecorder()
	s.handleHubsCSV(rec, httptest.NewRequest(http.MethodGet, "/hubs.csv", nil))
	if rec.Code != http.StatusServiceUnavailable || strings.TrimSpace(rec.Body.String()) != "hubs are not configured" {
		t.Fatalf("missing source = %d %q", rec.Code, rec.Body.String())
	}
}

func TestHubsCSVAccessAndMethod(t *testing.T) {
	t.Parallel()

	ts := hubsCSVServer(t, historyTestToken, hubsCSVFixture())

	anon := historyClient(t, false)
	resp, _ := historyGet(t, anon, ts.URL+"/hubs.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous CSV = %d, want the session redirect", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/hubs.csv") {
		t.Fatalf("login redirect = %q", got)
	}

	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/hubs.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A browser Accept still receives the file: /hubs.csv is not a legacy HTML
	// page and must not redirect to the Atlas.
	req.Header.Set("Accept", "text/html")
	resp, err = client.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	raw := historyBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "bos-airport") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	post, err := client.Post(ts.URL+"/hubs.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, post)
	if post.StatusCode != http.StatusMethodNotAllowed || post.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q", post.StatusCode, post.Header.Get("Allow"))
	}

	headReq, err := http.NewRequest(http.MethodHead, ts.URL+"/hubs.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	head, err := client.Do(headReq) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	if got := historyBody(t, head); got != "" {
		t.Fatalf("HEAD body = %q", got)
	}
	if head.StatusCode != http.StatusOK ||
		head.Header.Get("Content-Type") != "text/csv; charset=utf-8" ||
		head.Header.Get("Content-Disposition") != `attachment; filename="hubs.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestHubsCSVLinkOnHubsPage(t *testing.T) {
	t.Parallel()

	ts := hubsCSVServer(t, "", hubsCSVFixture())
	client := historyClient(t, true)

	resp, page := historyGet(t, client, ts.URL+"/hubs") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hubs status = %d\n%s", resp.StatusCode, page)
	}
	if !strings.Contains(page, `data-testid="hubs-csv"`) ||
		!strings.Contains(page, `href="/hubs.csv"`) {
		t.Fatalf("hubs page has no CSV link:\n%s", page)
	}
}

func readHubsCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(hubsCSVHeader)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, raw)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != strings.Join(hubsCSVHeader, ",") {
		t.Fatalf("header = %q, want %q", rows, hubsCSVHeader)
	}
	return rows
}
