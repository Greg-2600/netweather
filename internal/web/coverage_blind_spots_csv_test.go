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

type coverageBlindSpotsCall struct {
	vantage string
	now     time.Time
}

type blindSpotsCSVReader struct {
	mu    sync.Mutex
	cov   store.Coverage
	err   error
	calls []coverageBlindSpotsCall
}

func (r *blindSpotsCSVReader) Coverage(_ context.Context, vantage string, now time.Time) (store.Coverage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, coverageBlindSpotsCall{vantage: vantage, now: now})
	return r.cov, r.err
}

func (r *blindSpotsCSVReader) snapshot() []coverageBlindSpotsCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]coverageBlindSpotsCall, len(r.calls))
	copy(out, r.calls)
	return out
}

func coverageBlindSpotsCSVServer(t *testing.T, cov Coverage, token, vantage string) *httptest.Server {
	t.Helper()

	m := historyFixture()
	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Coverage:  cov,
		Vantage:   vantage,
		Token:     token,
		Version:   "test",
		StartedAt: time.Now(),
	}
	h, err := New(deps)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func readCoverageBlindSpotsCSV(t *testing.T, raw string) [][]string {
	t.Helper()

	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(coverageBlindSpotsCSVHeader)
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v\n%s", err, raw)
	}
	if len(records) == 0 || strings.Join(records[0], ",") != strings.Join(coverageBlindSpotsCSVHeader, ",") {
		t.Fatalf("header = %#v, want %#v", records, coverageBlindSpotsCSVHeader)
	}
	return records
}

func TestCoverageBlindSpotsCSVExportsPageOrderFromOneRead(t *testing.T) {
	t.Parallel()

	// Deliberately not sorted by size: the export must preserve the page's
	// bucket order instead of sorting again or interleaving a second read.
	reader := &blindSpotsCSVReader{cov: store.Coverage{BlindSpots: []store.CoverageBucket{
		{Kind: "asn", Value: "13335", Total: 8, Measurable: 3, Unmeasurable: 5},
		{Kind: "country", Value: "NL", Total: 20, Measurable: 4, Unmeasurable: 16},
		{Kind: "country", Value: "US", Total: 10, Measurable: 2, Unmeasurable: 8},
	}}}
	ts := coverageBlindSpotsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/blind-spots.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="coverage-blind-spots.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if !strings.Contains(raw, "\r\n") {
		t.Fatalf("records are not CRLF-separated:\n%s", raw)
	}

	records := readCoverageBlindSpotsCSV(t, raw)
	if len(records) != 4 {
		t.Fatalf("records = %d, want header + 3 rows:\n%s", len(records), raw)
	}
	want := [][]string{
		{"asn", "13335", "8", "3", "5", "0.375"},
		{"country", "NL", "20", "4", "16", "0.2"},
		{"country", "US", "10", "2", "8", "0.2"},
	}
	for i := range want {
		if got := strings.Join(records[i+1], ","); got != strings.Join(want[i], ",") {
			t.Errorf("row %d = %q, want %q", i+1, got, strings.Join(want[i], ","))
		}
	}

	calls := reader.snapshot()
	if len(calls) != 1 {
		t.Fatalf("Coverage calls = %d, want exactly one", len(calls))
	}
	if calls[0].vantage != "local" || calls[0].now.IsZero() {
		t.Fatalf("Coverage call = %#v, want the local vantage and a timestamp", calls[0])
	}
}

func TestCoverageBlindSpotsCSVUsesConfiguredVantage(t *testing.T) {
	t.Parallel()

	reader := &blindSpotsCSVReader{}
	ts := coverageBlindSpotsCSVServer(t, reader, "", "tor-de")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/blind-spots.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	calls := reader.snapshot()
	if len(calls) != 1 || calls[0].vantage != "tor-de" {
		t.Fatalf("Coverage calls = %#v, want one read through tor-de", calls)
	}
}

func TestCoverageBlindSpotsCSVQuoting(t *testing.T) {
	t.Parallel()

	hostileKind := "country, \"x\""
	hostileValue := "say \"hi\",\r\nnext"
	reader := &blindSpotsCSVReader{cov: store.Coverage{BlindSpots: []store.CoverageBucket{
		{Kind: hostileKind, Value: hostileValue, Total: 5, Measurable: 2, Unmeasurable: 3},
	}}}
	ts := coverageBlindSpotsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/blind-spots.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if !strings.Contains(raw, `"country, ""x"""`) ||
		!strings.Contains(raw, `"say ""hi"",`+"\r\n"+`next"`) {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", raw)
	}

	records := readCoverageBlindSpotsCSV(t, raw)
	if len(records) != 2 {
		t.Fatalf("records = %d, want header + row", len(records))
	}
	if records[1][0] != hostileKind || records[1][1] != "say \"hi\",\nnext" {
		t.Fatalf("quoted cells = %#v", records[1][:2])
	}

	// Re-encoding the parsed file with the same RFC 4180 writer reproduces the
	// bytes, so the handler did not invent a second quoting dialect.
	var again bytes.Buffer
	cw := csv.NewWriter(&again)
	cw.UseCRLF = true
	if err := cw.WriteAll(records); err != nil {
		t.Fatal(err)
	}
	if again.String() != raw {
		t.Fatalf("handler bytes differ from encoding/csv:\n%s", raw)
	}
}

func TestCoverageBlindSpotsCSVEmpty(t *testing.T) {
	t.Parallel()

	reader := &blindSpotsCSVReader{}
	ts := coverageBlindSpotsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/blind-spots.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if want := strings.Join(coverageBlindSpotsCSVHeader, ",") + "\r\n"; raw != want {
		t.Fatalf("empty export = %q, want the header alone %q", raw, want)
	}
	if calls := reader.snapshot(); len(calls) != 1 {
		t.Fatalf("Coverage calls = %d, want one", len(calls))
	}
}

func TestCoverageBlindSpotsCSVUnconfiguredAndFailedRead(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	unconfigured := coverageBlindSpotsCSVServer(t, nil, "", "")
	resp, raw := historyGet(t, client, unconfigured.URL+"/coverage/blind-spots.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(raw, "coverage is not configured") {
		t.Fatalf("unconfigured status = %d, body=%q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, strings.Join(coverageBlindSpotsCSVHeader, ",")) ||
		resp.Header.Get("Content-Disposition") != "" {
		t.Fatalf("unconfigured response was a CSV: %v %q", resp.Header, raw)
	}

	secret := "store: SELECT failed on /secret/netweather.db"
	failed := coverageBlindSpotsCSVServer(t, &blindSpotsCSVReader{err: errors.New(secret)}, "", "")
	resp, raw = historyGet(t, client, failed.URL+"/coverage/blind-spots.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(raw) != "coverage unavailable" {
		t.Fatalf("failed read = %d %q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, secret) || strings.Contains(raw, "SELECT") {
		t.Fatalf("reader failure leaked the internal error:\n%s", raw)
	}
	if strings.Contains(raw, strings.Join(coverageBlindSpotsCSVHeader, ",")) ||
		resp.Header.Get("Content-Disposition") != "" ||
		strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("reader failure returned a CSV: %v %q", resp.Header, raw)
	}
}

func TestCoverageBlindSpotsCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	reader := &blindSpotsCSVReader{cov: store.Coverage{BlindSpots: []store.CoverageBucket{
		{Kind: "country", Value: "NL", Total: 10, Measurable: 2, Unmeasurable: 8},
	}}}

	open := coverageBlindSpotsCSVServer(t, reader, "", "")
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/coverage/blind-spots.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := coverageBlindSpotsCSVServer(t, reader, historyTestToken, "")
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/coverage/blind-spots.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/coverage/blind-spots.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/coverage/blind-spots.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A browser Accept still receives the file: this is not a legacy HTML page
	// that redirects to the Atlas.
	req.Header.Set("Accept", "text/html")
	resp, err = loggedIn.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	raw = historyBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "NL") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/coverage/blind-spots.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="coverage-blind-spots.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestCoverageBlindSpotsCSVLinkOnCoveragePage(t *testing.T) {
	t.Parallel()

	reader := &blindSpotsCSVReader{cov: store.Coverage{
		Totals: store.CoverageTotals{Total: 10, Measurable: 7},
		BlindSpots: []store.CoverageBucket{
			{Kind: "country", Value: "NL", Total: 10, Measurable: 2, Unmeasurable: 8},
		},
	}}
	ts := coverageBlindSpotsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, page := historyGet(t, client, ts.URL+"/coverage") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("coverage status = %d, body=%q", resp.StatusCode, page)
	}
	if !strings.Contains(page, `data-testid="coverage-blind-spots-csv"`) ||
		!strings.Contains(page, `href="/coverage/blind-spots.csv"`) {
		t.Fatalf("coverage page has no blind-spot CSV link:\n%s", page)
	}
}
