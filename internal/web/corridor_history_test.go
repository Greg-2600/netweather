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

	"github.com/Greg-2600/netweather/internal/corridor"
	"github.com/Greg-2600/netweather/internal/store"
)

type corridorHistoryReader struct {
	mu sync.Mutex

	statuses  []store.CorridorStatus
	series    map[string][]store.CorridorSample
	statusErr error
	seriesErr error

	gotSince    time.Time
	gotSeries   map[string]string
	statusCalls int
	seriesCalls int
}

func (r *corridorHistoryReader) CorridorStatus(context.Context, ...map[string]string) ([]store.CorridorStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statusCalls++
	if r.statusErr != nil {
		return nil, r.statusErr
	}
	return r.statuses, nil
}

func (r *corridorHistoryReader) CorridorSeries(_ context.Context, since time.Time, current ...map[string]string) (map[string][]store.CorridorSample, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seriesCalls++
	r.gotSince = since
	if len(current) > 0 {
		r.gotSeries = current[0]
	}
	if r.seriesErr != nil {
		return nil, r.seriesErr
	}
	return r.series, nil
}

func (r *corridorHistoryReader) calls() (status, series int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.statusCalls, r.seriesCalls
}

type corridorHistoryPlans map[string]corridor.Plan

func (p corridorHistoryPlans) CorridorPlans(context.Context) map[string]corridor.Plan { return p }

func corridorHistoryServer(t *testing.T, token string, reader CorridorStatus, plans CorridorPlanReader) *httptest.Server {
	t.Helper()

	m := historyFixture()
	h, err := New(Deps{
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:        m,
		Watcher:       m,
		Corridors:     reader,
		CorridorPlans: plans,
		Vantage:       "local",
		Token:         token,
		Version:       "test",
		StartedAt:     time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

// TestCorridorHistoryCSV pins the export to the samples and current-series
// filter the corridor sparkline already reads: one bounded 24-hour read, an
// RFC 4180 file with the documented columns, and an empty series as a header.
func TestCorridorHistoryCSV(t *testing.T) {
	t.Parallel()

	seriesKey := "tor:US|us-nyc.example:443,uk-lon.example:443"
	start := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	samples := []store.CorridorSample{
		{CorridorID: "nyc-lon", TS: start, RTTMS: 120.5, Loss: 0, OK: true, Vantage: "tor:US", Series: seriesKey},
		{CorridorID: "nyc-lon", TS: start.Add(5 * time.Minute), Loss: 100, OK: false, Vantage: "tor:US", Series: seriesKey},
	}
	reader := &corridorHistoryReader{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
		series: map[string][]store.CorridorSample{"nyc-lon": samples},
	}
	plans := corridorHistoryPlans{
		"nyc-lon": {
			Endpoints: []string{"us-nyc.example:443", "uk-lon.example:443"},
			Vantage:   "tor:US",
			Series:    seriesKey,
		},
	}
	ts := corridorHistoryServer(t, "", reader, plans)
	client := historyClient(t, true)

	before := time.Now().UTC()
	resp, body := historyGet(t, client, ts.URL+"/corridors/nyc-lon/history.csv") //nolint:bodyclose // historyBody closes it
	after := time.Now().UTC()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="nyc-lon-history.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}
	// The series key always contains a comma, so the writer must quote it.
	if !strings.Contains(body, `"`+seriesKey+`"`) {
		t.Fatalf("series key was not RFC 4180 quoted:\n%s", body)
	}

	rows := readCorridorHistoryCSV(t, body)
	if len(rows) != len(samples)+1 {
		t.Fatalf("csv rows = %d, want header + %d", len(rows), len(samples))
	}
	for i, sample := range samples {
		want := corridorHistoryRecord(sample)
		if got := rows[i+1]; strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Fatalf("row %d = %q, want %q", i, got, want)
		}
	}
	if rows[1][0] != "2026-12-13T10:00:00Z" || rows[1][3] != "120.5" ||
		rows[1][4] != "0" || rows[1][5] != "true" {
		t.Fatalf("first sample row = %q", rows[1])
	}
	if rows[2][3] != "0" || rows[2][4] != "100" || rows[2][5] != "false" {
		t.Fatalf("failed sample row = %q", rows[2])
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

	statusCalls, seriesCalls := reader.calls()
	if statusCalls == 0 || seriesCalls != 1 {
		t.Fatalf("calls status=%d series=%d, want one existence check and one history read", statusCalls, seriesCalls)
	}
	if got := reader.gotSeries["nyc-lon"]; got != seriesKey {
		t.Fatalf("series filter = %q, want %q", got, seriesKey)
	}
	wantSince := before.Add(-24 * time.Hour)
	if reader.gotSince.Before(wantSince.Add(-time.Second)) || reader.gotSince.After(after.Add(-24*time.Hour+time.Second)) {
		t.Fatalf("history window starts at %s, want about %s", reader.gotSince, wantSince)
	}

	// The corridor page links the export beside the 24-hour shape.
	pageResp, page := historyGet(t, client, ts.URL+"/corridors") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK {
		t.Fatalf("corridor page = %d", pageResp.StatusCode)
	}
	if !strings.Contains(page, `href="/corridors/nyc-lon/history.csv"`) ||
		!strings.Contains(page, `data-testid="corridor-history-csv"`) {
		t.Fatalf("corridor row is missing the CSV link:\n%s", page)
	}
}

func TestCorridorHistoryCSVEmptySeries(t *testing.T) {
	t.Parallel()

	reader := &corridorHistoryReader{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
		series: map[string][]store.CorridorSample{},
	}
	ts := corridorHistoryServer(t, "", reader, nil)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/corridors/nyc-lon/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readCorridorHistoryCSV(t, body)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone for an empty series", len(rows))
	}
	if strings.Contains(body, "no data") || strings.Contains(body, "0.0") {
		t.Fatalf("empty series was padded with invented samples:\n%s", body)
	}
}

func TestCorridorHistoryCSVQuoting(t *testing.T) {
	t.Parallel()

	sample := store.CorridorSample{
		TS:      time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
		RTTMS:   1.5,
		Loss:    2.25,
		OK:      true,
		Vantage: `v,"x"`,
		Series:  "a,\"b\"\r\nc",
	}
	var buf bytes.Buffer
	if err := writeCorridorHistoryCSV(&buf, []store.CorridorSample{sample}); err != nil {
		t.Fatal(err)
	}
	raw := buf.String()
	if !strings.Contains(raw, `"v,""x"""`) {
		t.Fatalf("comma and quote were not RFC 4180 quoted:\n%s", raw)
	}
	if !strings.Contains(raw, "\"a,\"\"b\"\"\r\nc\"") {
		t.Fatalf("embedded quote and line break were not quoted:\n%s", raw)
	}
	rows := readCorridorHistoryCSV(t, raw)
	if len(rows) != 2 {
		t.Fatalf("records = %d, want header + 1 row", len(rows))
	}
	// csv.Reader returns a CRLF inside a quoted field as LF. The file itself
	// still holds the CRLF, which the raw check above already required.
	if rows[1][1] != `v,"x"` || rows[1][2] != "a,\"b\"\nc" {
		t.Fatalf("quoted row survived as %#v", rows[1])
	}
}

func TestCorridorHistoryCSVUnknownCorridor(t *testing.T) {
	t.Parallel()

	reader := &corridorHistoryReader{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
	}
	ts := corridorHistoryServer(t, "", reader, nil)
	client := historyClient(t, true)

	for _, path := range []string{
		"/corridors/missing/history.csv",
		"/corridors//history.csv",
		"/corridors/a/b/history.csv",
		"/corridors/history.csv",
		"/corridors/nyc-lon/other",
	} {
		resp, body := historyGet(t, client, ts.URL+path) //nolint:bodyclose // historyBody closes it
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404\n%s", path, resp.StatusCode, body)
		}
		if strings.TrimSpace(body) != "no such corridor" {
			t.Fatalf("%s body = %q", path, body)
		}
		if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
			t.Fatalf("%s wrote a CSV for a missing corridor: %v", path, resp.Header)
		}
	}
	if _, seriesCalls := reader.calls(); seriesCalls != 0 {
		t.Fatalf("unknown corridors still read history: %d calls", seriesCalls)
	}
}

func TestCorridorHistoryCSVFailures(t *testing.T) {
	t.Parallel()

	secret := "store: SELECT failed on /secret/netweather.db"

	unwired := corridorHistoryServer(t, "", nil, nil)
	client := historyClient(t, true)
	resp, body := historyGet(t, client, unwired.URL+"/corridors/nyc-lon/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != corridorHistoryNotConfiguredNote {
		t.Fatalf("unwired = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, "timestamp") || resp.Header.Get("Content-Disposition") != "" {
		t.Fatal("a missing reader was reported as an empty CSV")
	}

	statusFailed := &corridorHistoryReader{statusErr: errors.New(secret)}
	failed := corridorHistoryServer(t, "", statusFailed, nil)
	resp, body = historyGet(t, client, failed.URL+"/corridors/nyc-lon/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != corridorHistoryUnavailableNote {
		t.Fatalf("existence failure = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(body, "SELECT") {
		t.Fatalf("existence failure leaked the internal error:\n%s", body)
	}
	if _, seriesCalls := statusFailed.calls(); seriesCalls != 0 {
		t.Fatalf("existence failure still read history: %d calls", seriesCalls)
	}

	seriesFailed := &corridorHistoryReader{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
		seriesErr: errors.New(secret),
	}
	failed = corridorHistoryServer(t, "", seriesFailed, nil)
	resp, body = historyGet(t, client, failed.URL+"/corridors/nyc-lon/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != corridorHistoryUnavailableNote {
		t.Fatalf("series failure = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("series failure leaked or returned CSV:\n%s", body)
	}
}

func TestCorridorHistoryCSVMethodAndAccess(t *testing.T) {
	t.Parallel()

	reader := &corridorHistoryReader{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
	}
	ts := corridorHistoryServer(t, historyTestToken, reader, nil)

	anon := historyClient(t, false)
	resp, _ := historyGet(t, anon, ts.URL+"/corridors/nyc-lon/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous CSV = %d, want the session redirect", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/corridors/nyc-lon/history.csv") {
		t.Fatalf("login redirect = %q", got)
	}

	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	post, err := client.Post(ts.URL+"/corridors/nyc-lon/history.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, post)
	if post.StatusCode != http.StatusMethodNotAllowed || post.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q", post.StatusCode, post.Header.Get("Allow"))
	}

	req, err := http.NewRequest(http.MethodHead, ts.URL+"/corridors/nyc-lon/history.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	head, err := client.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, head)
	if head.StatusCode != http.StatusOK {
		t.Fatalf("HEAD = %d", head.StatusCode)
	}
	if head.Header.Get("Content-Type") != "text/csv; charset=utf-8" ||
		!strings.Contains(head.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("HEAD headers = %v", head.Header)
	}
}

func readCorridorHistoryCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(corridorHistoryHeader)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, raw)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != strings.Join(corridorHistoryHeader, ",") {
		t.Fatalf("header = %q, want %q", rows, corridorHistoryHeader)
	}
	return rows
}
