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

type coverageSectorsCall struct {
	vantage string
	now     time.Time
}

type sectorsCSVReader struct {
	mu    sync.Mutex
	cov   store.Coverage
	err   error
	calls []coverageSectorsCall
}

func (r *sectorsCSVReader) Coverage(_ context.Context, vantage string, now time.Time) (store.Coverage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, coverageSectorsCall{vantage: vantage, now: now})
	return r.cov, r.err
}

func (r *sectorsCSVReader) snapshot() []coverageSectorsCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]coverageSectorsCall, len(r.calls))
	copy(out, r.calls)
	return out
}

func coverageSectorsCSVServer(t *testing.T, cov Coverage, token, vantage string) *httptest.Server {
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

func readCoverageSectorsCSV(t *testing.T, raw string) [][]string {
	t.Helper()

	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(coverageSectorsCSVHeader)
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v\n%s", err, raw)
	}
	if len(records) == 0 || strings.Join(records[0], ",") != strings.Join(coverageSectorsCSVHeader, ",") {
		t.Fatalf("header = %#v, want %#v", records, coverageSectorsCSVHeader)
	}
	return records
}

func TestCoverageSectorsCSVExportsPageOrderFromOneRead(t *testing.T) {
	t.Parallel()

	// Deliberately not sorted by coverage: the export must preserve the page's
	// bucket order instead of sorting again or interleaving a second read.
	reader := &sectorsCSVReader{cov: store.Coverage{Sectors: []store.CoverageBucket{
		{Kind: "sector", Value: "retail", Total: 8, Measurable: 3, Unmeasurable: 5},
		{Kind: "sector", Value: "banking", Total: 20, Measurable: 4, Unmeasurable: 16},
		{Kind: "sector", Value: "airline", Total: 10, Measurable: 2, Unmeasurable: 8},
	}}}
	ts := coverageSectorsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/sectors.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="coverage-sectors.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if !strings.Contains(raw, "\r\n") {
		t.Fatalf("records are not CRLF-separated:\n%s", raw)
	}

	records := readCoverageSectorsCSV(t, raw)
	if len(records) != 4 {
		t.Fatalf("records = %d, want header + 3 rows:\n%s", len(records), raw)
	}
	want := [][]string{
		{"retail", "8", "3", "5", "0.375"},
		{"banking", "20", "4", "16", "0.2"},
		{"airline", "10", "2", "8", "0.2"},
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

func TestCoverageSectorsCSVUsesConfiguredVantage(t *testing.T) {
	t.Parallel()

	reader := &sectorsCSVReader{}
	ts := coverageSectorsCSVServer(t, reader, "", "tor-de")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/sectors.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	calls := reader.snapshot()
	if len(calls) != 1 || calls[0].vantage != "tor-de" {
		t.Fatalf("Coverage calls = %#v, want one read through tor-de", calls)
	}
}

func TestCoverageSectorsCSVQuoting(t *testing.T) {
	t.Parallel()

	hostileSector := "banking, \"x\""
	reader := &sectorsCSVReader{cov: store.Coverage{Sectors: []store.CoverageBucket{
		{Kind: "sector", Value: hostileSector, Total: 5, Measurable: 2, Unmeasurable: 3},
		{Kind: "sector", Value: "empty", Total: 0, Measurable: 0, Unmeasurable: 0},
	}}}
	ts := coverageSectorsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/sectors.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if !strings.Contains(raw, `"banking, ""x"""`) {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", raw)
	}

	records := readCoverageSectorsCSV(t, raw)
	if len(records) != 3 {
		t.Fatalf("records = %d, want header + 2 rows", len(records))
	}
	if records[1][0] != hostileSector {
		t.Fatalf("quoted sector = %q, want %q", records[1][0], hostileSector)
	}
	if got := strings.Join(records[2], ","); got != "empty,0,0,0,0" {
		t.Fatalf("zero-total row = %q, want coverage 0", got)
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

func TestCoverageSectorsCSVEmpty(t *testing.T) {
	t.Parallel()

	reader := &sectorsCSVReader{}
	ts := coverageSectorsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/sectors.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if want := strings.Join(coverageSectorsCSVHeader, ",") + "\r\n"; raw != want {
		t.Fatalf("empty export = %q, want the header alone %q", raw, want)
	}
	if calls := reader.snapshot(); len(calls) != 1 {
		t.Fatalf("Coverage calls = %d, want one", len(calls))
	}
}

func TestCoverageSectorsCSVUnconfiguredAndFailedRead(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	unconfigured := coverageSectorsCSVServer(t, nil, "", "")
	resp, raw := historyGet(t, client, unconfigured.URL+"/coverage/sectors.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(raw, "coverage is not configured") {
		t.Fatalf("unconfigured status = %d, body=%q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, strings.Join(coverageSectorsCSVHeader, ",")) ||
		resp.Header.Get("Content-Disposition") != "" {
		t.Fatalf("unconfigured response was a CSV: %v %q", resp.Header, raw)
	}

	secret := "store: SELECT failed on /secret/netweather.db"
	failed := coverageSectorsCSVServer(t, &sectorsCSVReader{err: errors.New(secret)}, "", "")
	resp, raw = historyGet(t, client, failed.URL+"/coverage/sectors.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(raw) != "coverage unavailable" {
		t.Fatalf("failed read = %d %q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, secret) || strings.Contains(raw, "SELECT") {
		t.Fatalf("reader failure leaked the internal error:\n%s", raw)
	}
	if strings.Contains(raw, strings.Join(coverageSectorsCSVHeader, ",")) ||
		resp.Header.Get("Content-Disposition") != "" ||
		strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("reader failure returned a CSV: %v %q", resp.Header, raw)
	}
}

func TestCoverageSectorsCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	reader := &sectorsCSVReader{cov: store.Coverage{Sectors: []store.CoverageBucket{
		{Kind: "sector", Value: "banking", Total: 10, Measurable: 2, Unmeasurable: 8},
	}}}

	open := coverageSectorsCSVServer(t, reader, "", "")
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/coverage/sectors.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := coverageSectorsCSVServer(t, reader, historyTestToken, "")
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/coverage/sectors.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/coverage/sectors.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/coverage/sectors.csv", nil)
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
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "banking") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/coverage/sectors.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="coverage-sectors.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestCoverageSectorsCSVLinkOnCoveragePage(t *testing.T) {
	t.Parallel()

	reader := &sectorsCSVReader{cov: store.Coverage{
		Totals: store.CoverageTotals{Total: 10, Measurable: 7},
		Sectors: []store.CoverageBucket{
			{Kind: "sector", Value: "banking", Total: 10, Measurable: 2, Unmeasurable: 8},
		},
	}}
	ts := coverageSectorsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, page := historyGet(t, client, ts.URL+"/coverage") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("coverage status = %d, body=%q", resp.StatusCode, page)
	}
	if !strings.Contains(page, `data-testid="coverage-sectors-csv"`) ||
		!strings.Contains(page, `href="/coverage/sectors.csv"`) {
		t.Fatalf("coverage page has no sector CSV link:\n%s", page)
	}
}
