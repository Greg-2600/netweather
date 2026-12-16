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
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

type recordedProviderCall struct {
	statusURL string
	since     time.Time
	limit     int
}

type recordingProvider struct {
	mu     sync.Mutex
	events []store.ExternalEvent
	err    error
	calls  []recordedProviderCall
}

func (f *recordingProvider) ProviderCorroboration(_ context.Context, statusURL string, since time.Time, limit int) ([]store.ExternalEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedProviderCall{statusURL: statusURL, since: since, limit: limit})
	if f.err != nil {
		return nil, f.err
	}
	return f.events, nil
}

func (f *recordingProvider) snapshot() []recordedProviderCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedProviderCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func targetProviderCSVFixture() *board.Memory {
	return board.NewMemory(board.Target{
		ID: "2", Name: "Chase", Host: "chase.com", Country: "US", ASN: 62041,
		StatusURL: "https://status.chase.com",
		State:     board.StateDown, Port: 443, Probe: "http", Tier: 2, IntervalS: 300,
	})
}

func targetProviderCSVServer(t *testing.T, token string, src board.Source, provider ProviderStatus) *httptest.Server {
	t.Helper()

	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    src,
		Provider:  provider,
		Vantage:   "local",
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

func readTargetProviderCSV(t *testing.T, body string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v\n%s", err, body)
	}
	return rows
}

// TestTargetProviderCSV checks the export against the target page's read:
// the declared status URL, the shared 24-hour window and 10-event cap,
// provider evidence label, stored numeric severity, UTC RFC 3339 timestamps,
// RFC 4180 quoting with CRLF records, and the page link beside the table.
func TestTargetProviderCSV(t *testing.T) {
	t.Parallel()

	provider := &recordingProvider{events: []store.ExternalEvent{
		{
			Feed: "statuspage, \"feed\"", Kind: "note", Severity: 0.25,
			StartedAt: time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC),
		},
		{
			Feed: "statuspage", Kind: "outage", Severity: 1, Country: `US, "x"`,
			StartedAt: time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC),
			EndedAt:   time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		},
		{
			Feed: "statuspage", Kind: "outage, \"seen\"\nnext", Severity: 0.9, ASN: 7018,
			StartedAt: time.Date(2026, 12, 15, 12, 30, 0, 0, time.FixedZone("CET", 2*60*60)),
		},
	}}
	ts := targetProviderCSVServer(t, historyTestToken, targetProviderCSVFixture(), provider)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	before := time.Now().UTC()
	resp, body := historyGet(t, client, ts.URL+"/targets/2/provider.csv") //nolint:bodyclose // historyBody closes it
	after := time.Now().UTC()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="2-provider.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}

	calls := provider.snapshot()
	if len(calls) != 1 {
		t.Fatalf("provider reads = %d, want one bounded read", len(calls))
	}
	call := calls[0]
	if call.statusURL != "https://status.chase.com" || call.limit != targetProviderLimit {
		t.Fatalf("provider call = %+v, want declared status URL with the page cap", call)
	}
	wantSince := before.Add(-targetProviderWindow)
	if call.since.Before(wantSince.Add(-time.Second)) || call.since.After(after.Add(-targetProviderWindow).Add(time.Second)) {
		t.Fatalf("provider since = %s, want about %s", call.since, wantSince)
	}

	if !strings.Contains(body, `"statuspage, ""feed"""`) ||
		!strings.Contains(body, `"US, ""x"""`) ||
		!strings.Contains(body, `"outage, ""seen""`+"\r\n"+`next"`) {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}

	rows := readTargetProviderCSV(t, body)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want header + 3 events", len(rows))
	}
	if got := strings.Join(rows[0], ","); got != "feed,evidence,kind,place,severity,started_at,ended_at" {
		t.Fatalf("header = %q", got)
	}
	if got := strings.Join(rows[1], "|"); got != `statuspage, "feed"|external corroboration|note|-|0.25|2026-12-15T11:30:00Z|` {
		t.Fatalf("first row = %q", got)
	}
	if got := strings.Join(rows[2], "|"); got != `statuspage|provider-reported|outage|US, "x"|1|2026-12-15T11:00:00Z|2026-12-15T12:00:00Z` {
		t.Fatalf("second row = %q", got)
	}
	if got := strings.Join(rows[3], "|"); got != "statuspage|provider-reported|outage, \"seen\"\nnext|AS7018|0.9|2026-12-15T10:30:00Z|" {
		t.Fatalf("third row = %q", got)
	}

	// Re-encoding the parsed file with the same RFC 4180 writer reproduces the
	// bytes, so the handler did not invent a second quoting dialect.
	var again bytes.Buffer
	cw := csv.NewWriter(&again)
	cw.UseCRLF = true
	if err := cw.WriteAll(rows); err != nil {
		t.Fatal(err)
	}
	if again.String() != body {
		t.Fatalf("handler bytes differ from encoding/csv:\n%s", body)
	}

	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK {
		t.Fatalf("target page = %d", pageResp.StatusCode)
	}
	if !strings.Contains(page, `href="/targets/2/provider.csv"`) ||
		!strings.Contains(page, `data-testid="target-provider-csv"`) {
		t.Fatalf("target page is missing the provider CSV link:\n%s", page)
	}
	if !strings.Contains(page, "Download provider status (CSV)") {
		t.Fatal("provider CSV link text missing")
	}
}

func TestTargetProviderCSVCapsAtTen(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC)
	var many []store.ExternalEvent
	for i := 0; i < 25; i++ {
		many = append(many, store.ExternalEvent{
			Feed: "statuspage", Kind: "outage", Severity: 0.5,
			Country: "US", StartedAt: base.Add(time.Duration(i) * time.Minute),
		})
	}
	provider := &recordingProvider{events: many}
	ts := targetProviderCSVServer(t, "", targetProviderCSVFixture(), provider)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/provider.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	calls := provider.snapshot()
	if len(calls) != 1 || calls[0].limit != targetProviderLimit {
		t.Fatalf("provider calls = %+v, want one read capped at %d", calls, targetProviderLimit)
	}
	rows := readTargetProviderCSV(t, body)
	if len(rows) != targetProviderLimit+1 {
		t.Fatalf("rows = %d, want header + %d capped events", len(rows), targetProviderLimit)
	}
	if rows[1][5] != "2026-12-15T11:30:00Z" || rows[targetProviderLimit][5] != "2026-12-15T11:39:00Z" {
		t.Fatalf("cap kept the wrong rows: first=%q last=%q", rows[1][5], rows[targetProviderLimit][5])
	}
}

func TestTargetProviderCSVEmpty(t *testing.T) {
	t.Parallel()

	provider := &recordingProvider{}
	ts := targetProviderCSVServer(t, "", targetProviderCSVFixture(), provider)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/provider.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readTargetProviderCSV(t, body)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone for no events", len(rows))
	}
	want := strings.Join(targetProviderCSVHeader, ",") + "\r\n"
	if body != want {
		t.Fatalf("empty export = %q, want %q", body, want)
	}

	// The page still links the file when there are no events, so an operator
	// can download the empty provider evidence explicitly.
	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/targets/2/provider.csv"`) {
		t.Fatalf("empty provider page did not link the CSV, status %d", pageResp.StatusCode)
	}
}

func TestTargetProviderCSVNoStatusPage(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com",
		State: board.StateDown, Port: 443, Probe: "http", Tier: 2, IntervalS: 300,
	})
	provider := &recordingProvider{events: []store.ExternalEvent{{
		Feed: "statuspage", Kind: "outage", Severity: 0.9, Country: "US",
		StartedAt: time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC),
	}}}
	ts := targetProviderCSVServer(t, "", m, provider)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/provider.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if got := strings.TrimSpace(body); got != strings.Join(targetProviderCSVHeader, ",") {
		t.Fatalf("no-status-page export = %q, want the header alone", body)
	}
	if calls := provider.snapshot(); len(calls) != 0 {
		t.Fatalf("target without a declared status page read provider status: %+v", calls)
	}

	// The panel is omitted entirely for a target with no declared page, and so
	// is its CSV link.
	_, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if strings.Contains(page, `href="/targets/2/provider.csv"`) {
		t.Fatal("target without a status URL linked the provider CSV")
	}
}

func TestTargetProviderCSVUnknownTarget(t *testing.T) {
	t.Parallel()

	provider := &recordingProvider{events: []store.ExternalEvent{{
		Feed: "statuspage", Kind: "outage", Severity: 0.9, Country: "US",
		StartedAt: time.Now().UTC(),
	}}}
	ts := targetProviderCSVServer(t, historyTestToken, targetProviderCSVFixture(), provider)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	cases := []string{
		"/targets/missing/provider.csv",
		"/targets/a/b/provider.csv",
		"/targets//provider.csv",
	}
	for _, path := range cases {
		resp, body := historyGet(t, client, ts.URL+path) //nolint:bodyclose // historyBody closes it
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404\n%s", path, resp.StatusCode, body)
		}
		if strings.TrimSpace(body) != "no such target" {
			t.Fatalf("%s body = %q", path, body)
		}
		if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
			t.Fatalf("%s wrote a CSV for a missing target: %v", path, resp.Header)
		}
	}
	if calls := provider.snapshot(); len(calls) != 0 {
		t.Fatalf("unknown target read provider status: %+v", calls)
	}

	// A blank id is rejected before the target lookup or reader as well.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/targets//provider.csv", nil)
	(&server{deps: Deps{Provider: provider}}).handleTargetProviderCSV(rec, req, "")
	if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != "no such target" {
		t.Fatalf("blank id = %d %q, want 404 no such target", rec.Code, rec.Body.String())
	}
	if calls := provider.snapshot(); len(calls) != 0 {
		t.Fatalf("blank id read provider status: %+v", calls)
	}
}

func TestTargetProviderCSVUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	unwired := targetProviderCSVServer(t, "", targetProviderCSVFixture(), nil)
	resp, body := historyGet(t, client, unwired.URL+"/targets/2/provider.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != targetProviderNotConfiguredNote {
		t.Fatalf("unconfigured status = %d body=%q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("unconfigured response was a CSV: %v", resp.Header)
	}

	failed := targetProviderCSVServer(t, "", targetProviderCSVFixture(), &recordingProvider{err: errors.New("db down")})
	resp, body = historyGet(t, client, failed.URL+"/targets/2/provider.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != targetProviderUnavailableNote {
		t.Fatalf("failed read status = %d body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "db down") {
		t.Fatal("internal error leaked into the response")
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("failed read wrote a CSV: %v", resp.Header)
	}
}

func TestTargetProviderCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	provider := &recordingProvider{events: []store.ExternalEvent{{
		Feed: "statuspage", Kind: "outage", Severity: 0.9, Country: "US",
		StartedAt: time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC),
	}}}

	open := targetProviderCSVServer(t, "", targetProviderCSVFixture(), provider)
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/targets/2/provider.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	raw := historyBody(t, post)
	if post.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, body=%q", post.StatusCode, raw)
	}
	if allow := post.Header.Get("Allow"); allow != "GET, HEAD" {
		t.Errorf("Allow = %q, want GET, HEAD", allow)
	}

	gated := targetProviderCSVServer(t, historyTestToken, targetProviderCSVFixture(), provider)
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/targets/2/provider.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/targets/2/provider.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/targets/2/provider.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A browser Accept still receives the file: this is an export under the
	// target page, not a legacy HTML page that redirects to the Atlas.
	req.Header.Set("Accept", "text/html")
	resp, err = loggedIn.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	raw = historyBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "started_at") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/targets/2/provider.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	head, err := loggedIn.Do(headReq) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	if got := historyBody(t, head); got != "" {
		t.Fatalf("HEAD body = %q", got)
	}
	if head.StatusCode != http.StatusOK ||
		head.Header.Get("Content-Type") != "text/csv; charset=utf-8" ||
		head.Header.Get("Content-Disposition") != `attachment; filename="2-provider.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestTargetProviderCSVFilename(t *testing.T) {
	t.Parallel()

	if got := targetProviderCSVFilename(`say"hi;x`); got != "say_hi_x-provider.csv" {
		t.Fatalf("filename = %q", got)
	}
	if got := targetProviderCSVFilename(".."); got != "target-provider.csv" {
		t.Fatalf("dot filename = %q", got)
	}
}
