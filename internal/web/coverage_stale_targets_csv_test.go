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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

type staleTargetsCSVCall struct {
	vantage string
	now     time.Time
}

type staleTargetsCSVReader struct {
	mu    sync.Mutex
	cov   store.Coverage
	err   error
	calls []staleTargetsCSVCall
}

func (r *staleTargetsCSVReader) Coverage(_ context.Context, vantage string, now time.Time) (store.Coverage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, staleTargetsCSVCall{vantage: vantage, now: now})
	return r.cov, r.err
}

func (r *staleTargetsCSVReader) snapshot() []staleTargetsCSVCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]staleTargetsCSVCall, len(r.calls))
	copy(out, r.calls)
	return out
}

func coverageStaleTargetsCSVServer(t *testing.T, cov Coverage, token, vantage string) *httptest.Server {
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

func readCoverageStaleTargetsCSV(t *testing.T, raw string) [][]string {
	t.Helper()

	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(coverageStaleTargetsCSVHeader)
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v\n%s", err, raw)
	}
	if len(records) == 0 || strings.Join(records[0], ",") != strings.Join(coverageStaleTargetsCSVHeader, ",") {
		t.Fatalf("header = %#v, want %#v", records, coverageStaleTargetsCSVHeader)
	}
	return records
}

func TestCoverageStaleTargetsCSVExportsPageOrderFromOneRead(t *testing.T) {
	t.Parallel()

	before := time.Now().UTC()
	older := before.Add(-2 * time.Hour).Truncate(time.Second)
	newer := before.Add(-30 * time.Minute).Truncate(time.Second)

	// Deliberately not sorted by probe time and with a never-probed row in the
	// middle: the export must preserve the page's row order.
	reader := &staleTargetsCSVReader{cov: store.Coverage{Stale: []store.StaleTarget{
		{ID: "t3", Host: "never.example", State: "unknown"},
		{ID: "t1", Host: "chase.com", State: "down", LastProbe: older},
		{ID: "t2", Host: "united.com", State: "degraded", LastProbe: newer},
	}}}
	ts := coverageStaleTargetsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/stale-targets.csv") //nolint:bodyclose // historyGet closes it
	after := time.Now().UTC()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="coverage-stale-targets.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if !strings.Contains(raw, "\r\n") {
		t.Fatalf("records are not CRLF-separated:\n%s", raw)
	}

	records := readCoverageStaleTargetsCSV(t, raw)
	if len(records) != 4 {
		t.Fatalf("records = %d, want header + 3 rows:\n%s", len(records), raw)
	}
	if got := records[1]; got[0] != "t3" || got[1] != "never.example" || got[2] != "unknown" ||
		got[3] != "" || got[4] != "" {
		t.Errorf("never-probed row = %#v", got)
	}
	if got := records[2]; got[0] != "t1" || got[1] != "chase.com" || got[2] != "down" ||
		got[3] != older.Format(time.RFC3339) {
		t.Errorf("older row = %#v, want last_probe %q", got, older.Format(time.RFC3339))
	}
	if got := records[3]; got[0] != "t2" || got[1] != "united.com" || got[2] != "degraded" ||
		got[3] != newer.Format(time.RFC3339) {
		t.Errorf("newer row = %#v, want last_probe %q", got, newer.Format(time.RFC3339))
	}

	// age_seconds is measured from the handler's single read timestamp, so it
	// lies between the request bounds for each row.
	for i, probe := range []time.Time{{}, older, newer} {
		if probe.IsZero() {
			continue
		}
		age, err := strconv.ParseInt(records[i+1][4], 10, 64)
		if err != nil {
			t.Fatalf("row %d age_seconds = %q: %v", i+1, records[i+1][4], err)
		}
		low := int64(before.Sub(probe) / time.Second)
		high := int64(after.Sub(probe) / time.Second)
		if age < low || age > high {
			t.Errorf("row %d age_seconds = %d, want between %d and %d", i+1, age, low, high)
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

func TestCoverageStaleTargetsCSVUsesConfiguredVantage(t *testing.T) {
	t.Parallel()

	reader := &staleTargetsCSVReader{}
	ts := coverageStaleTargetsCSVServer(t, reader, "", "tor-de")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/stale-targets.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	calls := reader.snapshot()
	if len(calls) != 1 || calls[0].vantage != "tor-de" {
		t.Fatalf("Coverage calls = %#v, want one read through tor-de", calls)
	}
}

func TestCoverageStaleTargetsCSVAgeAndNeverProbed(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)
	probe := time.Date(2026, 12, 15, 12, 59, 59, 0, time.UTC)
	var buf bytes.Buffer
	if err := writeCoverageStaleTargetsCSV(&buf, []store.StaleTarget{
		{ID: "a", Host: "probed.example", State: "down", LastProbe: probe},
		{ID: "b", Host: "never.example", State: "unknown"},
	}, now); err != nil {
		t.Fatal(err)
	}

	records := readCoverageStaleTargetsCSV(t, buf.String())
	if len(records) != 3 {
		t.Fatalf("records = %d, want header + 2 rows", len(records))
	}
	probed := records[1]
	if probed[3] != "2026-12-15T12:59:59Z" || probed[4] != "3601" {
		t.Fatalf("probed row = %#v, want RFC 3339 last_probe and age 3601", probed)
	}
	never := records[2]
	if never[3] != "" || never[4] != "" {
		t.Fatalf("never-probed row = %#v, want empty last_probe and age_seconds", never)
	}
}

func TestCoverageStaleTargetsCSVQuoting(t *testing.T) {
	t.Parallel()

	hostileID := "id, \"x\""
	hostileHost := "say \"hi\",\r\nnext"
	hostileState := "state, \"y\""
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	reader := &staleTargetsCSVReader{cov: store.Coverage{Stale: []store.StaleTarget{
		{ID: hostileID, Host: hostileHost, State: hostileState, LastProbe: now.Add(-time.Minute)},
	}}}
	ts := coverageStaleTargetsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/stale-targets.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if !strings.Contains(raw, `"id, ""x"""`) ||
		!strings.Contains(raw, `"say ""hi"",`+"\r\n"+`next"`) {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", raw)
	}

	records := readCoverageStaleTargetsCSV(t, raw)
	if len(records) != 2 {
		t.Fatalf("records = %d, want header + row", len(records))
	}
	if records[1][0] != hostileID || records[1][1] != "say \"hi\",\nnext" || records[1][2] != hostileState {
		t.Fatalf("quoted cells = %#v", records[1][:3])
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

func TestCoverageStaleTargetsCSVEmpty(t *testing.T) {
	t.Parallel()

	reader := &staleTargetsCSVReader{}
	ts := coverageStaleTargetsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/coverage/stale-targets.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if want := strings.Join(coverageStaleTargetsCSVHeader, ",") + "\r\n"; raw != want {
		t.Fatalf("empty export = %q, want the header alone %q", raw, want)
	}
	if calls := reader.snapshot(); len(calls) != 1 {
		t.Fatalf("Coverage calls = %d, want one", len(calls))
	}
}

func TestCoverageStaleTargetsCSVUnconfiguredAndFailedRead(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	unconfigured := coverageStaleTargetsCSVServer(t, nil, "", "")
	resp, raw := historyGet(t, client, unconfigured.URL+"/coverage/stale-targets.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(raw, "coverage is not configured") {
		t.Fatalf("unconfigured status = %d, body=%q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, strings.Join(coverageStaleTargetsCSVHeader, ",")) ||
		resp.Header.Get("Content-Disposition") != "" {
		t.Fatalf("unconfigured response was a CSV: %v %q", resp.Header, raw)
	}

	secret := "store: SELECT failed on /secret/netweather.db"
	failed := coverageStaleTargetsCSVServer(t, &staleTargetsCSVReader{err: errors.New(secret)}, "", "")
	resp, raw = historyGet(t, client, failed.URL+"/coverage/stale-targets.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(raw) != "coverage unavailable" {
		t.Fatalf("failed read = %d %q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, secret) || strings.Contains(raw, "SELECT") {
		t.Fatalf("reader failure leaked the internal error:\n%s", raw)
	}
	if strings.Contains(raw, strings.Join(coverageStaleTargetsCSVHeader, ",")) ||
		resp.Header.Get("Content-Disposition") != "" ||
		strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("reader failure returned a CSV: %v %q", resp.Header, raw)
	}
}

func TestCoverageStaleTargetsCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	reader := &staleTargetsCSVReader{cov: store.Coverage{Stale: []store.StaleTarget{
		{ID: "t1", Host: "chase.com", State: "down", LastProbe: time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)},
	}}}

	open := coverageStaleTargetsCSVServer(t, reader, "", "")
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/coverage/stale-targets.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := coverageStaleTargetsCSVServer(t, reader, historyTestToken, "")
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/coverage/stale-targets.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/coverage/stale-targets.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/coverage/stale-targets.csv", nil)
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
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "chase.com") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/coverage/stale-targets.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="coverage-stale-targets.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestCoverageStaleTargetsCSVLinkOnCoveragePage(t *testing.T) {
	t.Parallel()

	reader := &staleTargetsCSVReader{cov: store.Coverage{
		Totals: store.CoverageTotals{Total: 10, Measurable: 7},
		Stale: []store.StaleTarget{
			{ID: "t1", Host: "chase.com", State: "unknown", IntervalS: 300},
		},
	}}
	ts := coverageStaleTargetsCSVServer(t, reader, "", "")
	client := historyClient(t, true)

	resp, page := historyGet(t, client, ts.URL+"/coverage") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("coverage status = %d, body=%q", resp.StatusCode, page)
	}
	if !strings.Contains(page, `data-testid="coverage-stale-targets-csv"`) ||
		!strings.Contains(page, `href="/coverage/stale-targets.csv"`) {
		t.Fatalf("coverage page has no stale-target CSV link:\n%s", page)
	}
}
