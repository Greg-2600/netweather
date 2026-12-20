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

	"github.com/Greg-2600/netweather/internal/store"
)

type coverageHistoryCall struct {
	scope string
	value string
	days  int
}

type coverageHistoryCSVReader struct {
	mu     sync.Mutex
	points []store.CoveragePoint
	err    error
	calls  []coverageHistoryCall
}

func (r *coverageHistoryCSVReader) CoverageHistory(_ context.Context, scope, value string, days int) ([]store.CoveragePoint, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, coverageHistoryCall{scope: scope, value: value, days: days})
	return r.points, r.err
}

func (r *coverageHistoryCSVReader) snapshot() []coverageHistoryCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]coverageHistoryCall, len(r.calls))
	copy(out, r.calls)
	return out
}

type staticCoverage struct {
	cov store.Coverage
	err error
}

func (c staticCoverage) Coverage(context.Context, string, time.Time) (store.Coverage, error) {
	return c.cov, c.err
}

func coverageHistoryServer(t *testing.T, trend CoverageHistory, token string) *httptest.Server {
	t.Helper()

	m := historyFixture()
	deps := Deps{
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:        m,
		Watcher:       m,
		Coverage:      staticCoverage{cov: store.Coverage{Totals: store.CoverageTotals{Total: 2, Measurable: 2}}},
		CoverageTrend: trend,
		Token:         token,
		Version:       "test",
		StartedAt:     time.Now(),
	}
	h, err := New(deps)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func readCoverageHistoryCSV(t *testing.T, raw string) [][]string {
	t.Helper()

	records, err := csv.NewReader(strings.NewReader(raw)).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v\n%s", err, raw)
	}
	return records
}

func TestCoverageHistoryCSVGlobal(t *testing.T) {
	t.Parallel()

	reader := &coverageHistoryCSVReader{points: []store.CoveragePoint{
		{
			Bucket: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC), Scope: "global",
			Total: 100, Measurable: 90, Blocked: 5, Unmeasurable: 5,
		},
		{
			Bucket: time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC), Scope: "global",
			Total: 100, Measurable: 80, Blocked: 10, Unmeasurable: 10,
		},
	}}
	ts := coverageHistoryServer(t, reader, "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/history.csv?scope=global&days=7") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="coverage-global-history.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}

	records := readCoverageHistoryCSV(t, raw)
	if len(records) != 3 {
		t.Fatalf("records = %d, want header + 2 rows:\n%s", len(records), raw)
	}
	if got, want := strings.Join(records[0], ","), strings.Join(coverageHistoryHeader, ","); got != want {
		t.Fatalf("header = %q, want %q", got, want)
	}
	if got := records[1]; got[0] != "2026-11-16" || got[1] != "global" || got[7] != "0.9" {
		t.Errorf("first row = %#v", got)
	}
	if got := records[2]; got[0] != "2026-11-17" || got[3] != "100" || got[5] != "10" || got[7] != "0.8" {
		t.Errorf("second row = %#v", got)
	}

	calls := reader.snapshot()
	if len(calls) != 1 || calls[0] != (coverageHistoryCall{scope: "global", value: "", days: 7}) {
		t.Fatalf("reader calls = %#v", calls)
	}
}

func TestCoverageHistoryCSVASN(t *testing.T) {
	t.Parallel()

	reader := &coverageHistoryCSVReader{points: []store.CoveragePoint{
		{Bucket: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Scope: "asn", ScopeValue: "13335", Total: 10, Measurable: 10},
	}}
	ts := coverageHistoryServer(t, reader, "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/history.csv?scope=asn&value=13335") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="coverage-asn-13335-history.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	records := readCoverageHistoryCSV(t, raw)
	if len(records) != 2 || records[1][1] != "asn" || records[1][2] != "13335" {
		t.Fatalf("records = %#v", records)
	}
	calls := reader.snapshot()
	if len(calls) != 1 || calls[0] != (coverageHistoryCall{scope: "asn", value: "13335", days: 30}) {
		t.Fatalf("reader calls = %#v", calls)
	}
}

func TestCoverageHistoryCSVValidation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		query string
	}{
		{"unknown scope", "scope=planet"},
		{"missing value", "scope=sector"},
		{"non-numeric ASN", "scope=asn&value=not-a-number"},
		{"zero ASN", "scope=asn&value=0"},
		{"days zero", "days=0"},
		{"days over max", "days=366"},
		{"days not a number", "days=soon"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := &coverageHistoryCSVReader{}
			ts := coverageHistoryServer(t, reader, "")
			client := historyClient(t, true)

			resp, raw := historyGet(t, client, ts.URL+"/coverage/history.csv?"+tc.query) //nolint:bodyclose // historyGet closes it
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s: status = %d, body=%q, want 400", tc.query, resp.StatusCode, raw)
			}
			if calls := reader.snapshot(); len(calls) != 0 {
				t.Errorf("%s: reader called with %#v, want no read on a bad query", tc.query, calls)
			}
		})
	}
}

func TestCoverageHistoryCSVEmptyAndFailedRead(t *testing.T) {
	t.Parallel()

	empty := &coverageHistoryCSVReader{}
	ts := coverageHistoryServer(t, empty, "")
	client := historyClient(t, true)
	resp, raw := historyGet(t, client, ts.URL+"/coverage/history.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty history status = %d, body=%q", resp.StatusCode, raw)
	}
	if records := readCoverageHistoryCSV(t, raw); len(records) != 1 {
		t.Fatalf("empty history records = %#v, want the header alone", records)
	}

	failed := &coverageHistoryCSVReader{err: errors.New("db down")}
	failedServer := coverageHistoryServer(t, failed, "")
	resp, raw = historyGet(t, client, failedServer.URL+"/coverage/history.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("failed read status = %d, body=%q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, strings.Join(coverageHistoryHeader, ",")) {
		t.Fatalf("a failed read wrote a CSV header:\n%s", raw)
	}

	unconfigured := coverageHistoryServer(t, nil, "")
	resp, raw = historyGet(t, client, unconfigured.URL+"/coverage/history.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(raw, "not configured") {
		t.Fatalf("unconfigured status = %d, body=%q", resp.StatusCode, raw)
	}
}

func TestCoverageHistoryCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	reader := &coverageHistoryCSVReader{}
	ts := coverageHistoryServer(t, reader, "")

	client := historyClient(t, false)
	post, err := client.Post(ts.URL+"/coverage/history.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := coverageHistoryServer(t, reader, historyTestToken)
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/coverage/history.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/coverage/history.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)
	resp, raw = historyGet(t, loggedIn, gated.URL+"/coverage/history.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated status = %d, body=%q", resp.StatusCode, raw)
	}
}

func TestCoverageHistoryCSVQuoting(t *testing.T) {
	t.Parallel()

	hostile := "say \"hi\",\r\nnext"
	var buf bytes.Buffer
	if err := writeCoverageHistoryCSV(&buf, []store.CoveragePoint{
		{
			Bucket: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), Scope: "sector",
			ScopeValue: hostile, Total: 100, Measurable: 90,
		},
	}); err != nil {
		t.Fatal(err)
	}
	raw := buf.String()
	if !strings.Contains(raw, "\r\n") {
		t.Fatalf("records are not CRLF-separated:\n%s", raw)
	}
	if !strings.Contains(raw, `"say ""hi"",`+"\r\n"+`next"`) {
		t.Fatalf("comma, quote, and line break were not RFC 4180 quoted:\n%s", raw)
	}

	records := readCoverageHistoryCSV(t, raw)
	if len(records) != 2 {
		t.Fatalf("records = %d, want header + row", len(records))
	}
	// csv.Reader returns a CRLF inside a quoted field as LF.
	if records[1][2] != "say \"hi\",\nnext" {
		t.Fatalf("quoted value survived as %#v", records[1][2])
	}
}

func TestCoverageHistoryCSVRejectsUnsafeValue(t *testing.T) {
	t.Parallel()

	hostile := `<script>alert("x")</script>`
	reader := &coverageHistoryCSVReader{points: []store.CoveragePoint{
		{
			Bucket: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), Scope: "sector",
			ScopeValue: hostile, Total: 100, Measurable: 90,
		},
	}}
	ts := coverageHistoryServer(t, reader, "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/history.csv?scope=sector&value="+url.QueryEscape(hostile)) //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, body=%q, want 400", resp.StatusCode, raw)
	}
	if strings.Contains(raw, "<script>") || strings.Contains(raw, "alert(") {
		t.Fatalf("response reflected the raw value:\n%s", raw)
	}
	if disposition := resp.Header.Get("Content-Disposition"); strings.Contains(disposition, "<") ||
		strings.Contains(disposition, "alert") {
		t.Errorf("Content-Disposition reflected the raw value: %q", disposition)
	}
	if calls := reader.snapshot(); len(calls) != 0 {
		t.Errorf("reader called with %#v, want no read on an unsafe value", calls)
	}
}

func TestCoverageHistoryCSVSanitisesReaderScope(t *testing.T) {
	t.Parallel()

	hostile := `<img src=x onerror=alert(1)>`
	reader := &coverageHistoryCSVReader{points: []store.CoveragePoint{
		{
			Bucket: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), Scope: hostile,
			ScopeValue: hostile, Total: 100, Measurable: 90,
		},
	}}
	ts := coverageHistoryServer(t, reader, "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/history.csv?scope=sector&value=airline") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if strings.Contains(raw, "<img") || strings.Contains(raw, "onerror=alert") {
		t.Fatalf("response reflected the reader's raw scope value:\n%s", raw)
	}

	records := readCoverageHistoryCSV(t, raw)
	if len(records) != 2 {
		t.Fatalf("records = %d, want header + row", len(records))
	}
	if records[1][1] != "_img src_x onerror_alert(1)_" ||
		records[1][2] != "_img src_x onerror_alert(1)_" {
		t.Errorf("scope cells = %#v", records[1][1:3])
	}
}

func TestCoverageHistoryCSVLinkOnCoveragePage(t *testing.T) {
	t.Parallel()

	ts := coverageHistoryServer(t, &coverageHistoryCSVReader{}, "")
	client := historyClient(t, true)
	resp, page := historyGet(t, client, ts.URL+"/coverage") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("coverage status = %d, body=%q", resp.StatusCode, page)
	}
	if !strings.Contains(page, `data-testid="coverage-trend-csv"`) ||
		!strings.Contains(page, `href="/coverage/history.csv?scope=global&amp;days=14"`) {
		t.Fatalf("coverage page has no trend CSV link:\n%s", page)
	}

	unconfigured := coverageHistoryServer(t, nil, "")
	resp, page = historyGet(t, client, unconfigured.URL+"/coverage") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unconfigured coverage status = %d", resp.StatusCode)
	}
	if strings.Contains(page, `data-testid="coverage-trend-csv"`) {
		t.Error("a page without a history reader offered a CSV link")
	}
}
