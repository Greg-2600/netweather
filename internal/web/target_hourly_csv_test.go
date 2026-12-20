package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

import (
	"bytes"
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
	"github.com/Greg-2600/netweather/internal/store"
)

func readTargetHourlyCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(targetHourlyCSVHeader)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, raw)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != strings.Join(targetHourlyCSVHeader, ",") {
		t.Fatalf("header = %q, want %q", rows, targetHourlyCSVHeader)
	}
	return rows
}

// TestTargetHourlyCSV pins the export to the same bounded 1h series read behind
// the target page's Last 24 hours strip: oldest first, UTC bucket starts, the
// raw rollup counts, the strip's healthy count, and the EWMA fields, encoded as
// RFC 4180 CSV with CRLF records and linked beside the strip.
func TestTargetHourlyCSV(t *testing.T) {
	t.Parallel()

	cet := time.FixedZone("CET", 2*60*60)
	series := &recordedSeries{points: []store.Rollup{
		{
			Bucket: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC),
			N:      12, Up: 3, Degraded: 1, Down: 8, Ewma50MS: 900, Ewma95MS: 1500,
		},
		{
			Bucket: time.Date(2026, 12, 16, 13, 0, 0, 0, cet),
			N:      5, Up: 4, Blocked: 1, Ewma50MS: 42,
		},
		{
			Bucket: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC),
			N:      2, Unknown: 2,
		},
	}}
	ts := historyServer(t, historyTestToken, historyFixture(), series, "tor-de")
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/hourly.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="2-hourly.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}

	calls := series.snapshot()
	if len(calls) != 1 {
		t.Fatalf("series reads = %d, want one bounded hourly read", len(calls))
	}
	call := calls[0]
	if call.target != "2" || call.vantage != "tor-de" || call.resolution != targetStripResolution {
		t.Fatalf("series call = %+v", call)
	}
	if call.from.IsZero() || call.to.IsZero() || call.to.Sub(call.from) != targetStripWindow {
		t.Fatalf("window = %s .. %s, want a closed %s read", call.from, call.to, targetStripWindow)
	}

	rows := readTargetHourlyCSV(t, body)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want header + 3 hourly buckets", len(rows))
	}
	want := [][]string{
		{"2026-12-16T10:00:00Z", "12", "3", "1", "8", "0", "0", "4", "900", "1500"},
		{"2026-12-16T11:00:00Z", "5", "4", "0", "0", "1", "0", "4", "42", "0"},
		{"2026-12-16T12:00:00Z", "2", "0", "0", "0", "0", "2", "0", "0", "0"},
	}
	for i, exp := range want {
		if got := strings.Join(rows[i+1], "\x00"); got != strings.Join(exp, "\x00") {
			t.Fatalf("row %d = %q, want %q", i+1, rows[i+1], exp)
		}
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
	if got := strings.Count(page, `class="cell`); got != 3 {
		t.Fatalf("strip cells = %d, want 3", got)
	}
	if !strings.Contains(page, "4/12 healthy") || !strings.Contains(page, "4/5 healthy") {
		t.Fatalf("strip did not render the same healthy counts:\n%s", page)
	}
	if !strings.Contains(page, `href="/targets/2/hourly.csv"`) ||
		!strings.Contains(page, `data-testid="target-hourly-csv"`) {
		t.Fatalf("target page is missing the hourly CSV link:\n%s", page)
	}
	if !strings.Contains(page, "Download the 24-hour hourly history (CSV)") {
		t.Fatal("hourly CSV link text missing")
	}
}

func TestTargetHourlyCSVEmpty(t *testing.T) {
	t.Parallel()

	series := &recordedSeries{}
	ts := historyServer(t, historyTestToken, historyFixture(), series, "local")
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/hourly.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	want := strings.Join(targetHourlyCSVHeader, ",") + "\r\n"
	if body != want {
		t.Fatalf("empty export = %q, want header alone %q", body, want)
	}

	// The page still links the file when there are no rollups yet, so an
	// operator can download the empty history explicitly.
	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/targets/2/hourly.csv"`) {
		t.Fatalf("empty strip page did not link the CSV, status %d", pageResp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="no-strip"`) {
		t.Fatal("empty strip did not state its case")
	}
}

func TestTargetHourlyCSVUnknownTarget(t *testing.T) {
	t.Parallel()

	series := &recordedSeries{points: []store.Rollup{{Bucket: time.Now().UTC(), N: 1, Up: 1}}}
	ts := historyServer(t, historyTestToken, historyFixture(), series, "local")
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	for _, path := range []string{
		"/targets/missing/hourly.csv",
		"/targets/a/b/hourly.csv",
		"/targets//hourly.csv",
	} {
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
	if calls := series.snapshot(); len(calls) != 0 {
		t.Fatalf("unknown targets still read hourly history: %+v", calls)
	}

	// A target id that merely ends in the filename is the page, not the export.
	resp, body := historyGet(t, client, ts.URL+"/targets/hourly.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusNotFound || strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("bare filename path = %d disposition %q\n%s", resp.StatusCode, resp.Header.Get("Content-Disposition"), body)
	}
}

func TestTargetHourlyCSVAccessParity(t *testing.T) {
	t.Parallel()

	series := &recordedSeries{}
	ts := historyServer(t, historyTestToken, historyFixture(), series, "local")

	anon := historyClient(t, false)
	pageResp, _ := historyGet(t, anon, ts.URL+"/targets/2")           //nolint:bodyclose // historyBody closes it
	csvResp, _ := historyGet(t, anon, ts.URL+"/targets/2/hourly.csv") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusSeeOther || csvResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous page/csv = %d/%d, want both to redirect", pageResp.StatusCode, csvResp.StatusCode)
	}
	if got := csvResp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/targets/2/hourly.csv") {
		t.Fatalf("csv login redirect = %q", got)
	}

	authed := historyClient(t, true)
	historyLogin(t, ts, authed, historyTestToken)
	pageResp, _ = historyGet(t, authed, ts.URL+"/targets/2")                  //nolint:bodyclose // historyBody closes it
	csvResp, csvBody := historyGet(t, authed, ts.URL+"/targets/2/hourly.csv") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || csvResp.StatusCode != http.StatusOK {
		t.Fatalf("session page/csv = %d/%d, want both 200", pageResp.StatusCode, csvResp.StatusCode)
	}
	if !strings.Contains(csvBody, strings.Join(targetHourlyCSVHeader, ",")) {
		t.Fatal("session could open the page but not the hourly file")
	}

	// No UI token leaves the target page open. The CSV stays open with it.
	open := historyServer(t, "", historyFixture(), &recordedSeries{}, "local")
	openClient := historyClient(t, false)
	pageResp, _ = historyGet(t, openClient, open.URL+"/targets/2")           //nolint:bodyclose // historyBody closes it
	csvResp, _ = historyGet(t, openClient, open.URL+"/targets/2/hourly.csv") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || csvResp.StatusCode != http.StatusOK {
		t.Fatalf("open page/csv = %d/%d, want both 200", pageResp.StatusCode, csvResp.StatusCode)
	}
	pagePost, err := openClient.Post(open.URL+"/targets/2", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, pagePost)
	csvPost, err := openClient.Post(open.URL+"/targets/2/hourly.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, csvPost)
	if pagePost.StatusCode != http.StatusMethodNotAllowed || csvPost.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST page/csv = %d/%d, want both 405", pagePost.StatusCode, csvPost.StatusCode)
	}
	if pagePost.Header.Get("Allow") != "GET, HEAD" || csvPost.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("Allow page/csv = %q / %q", pagePost.Header.Get("Allow"), csvPost.Header.Get("Allow"))
	}
}

func TestTargetHourlyCSVFailures(t *testing.T) {
	t.Parallel()

	secret := "store: SELECT failed on /secret/netweather.db"
	ts := historyServer(t, "", failingHistorySource{err: errors.New(secret)}, &recordedSeries{}, "local")
	client := historyClient(t, true)
	resp, body := historyGet(t, client, ts.URL+"/targets/2/hourly.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("lookup failure = %d, want 503\n%s", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(body, "SELECT") {
		t.Fatalf("lookup failure leaked the internal error:\n%s", body)
	}

	unwired := historyServer(t, "", historyFixture(), nil, "local")
	resp, body = historyGet(t, client, unwired.URL+"/targets/2/hourly.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != targetStripNotConfiguredNote {
		t.Fatalf("unwired = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, "observations") || resp.Header.Get("Content-Disposition") != "" {
		t.Fatal("a missing reader was reported as an empty CSV")
	}

	broken := &recordedSeries{err: errors.New(secret)}
	failed := historyServer(t, "", historyFixture(), broken, "local")
	resp, body = historyGet(t, client, failed.URL+"/targets/2/hourly.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != targetStripUnavailableNote {
		t.Fatalf("read failure = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("read failure leaked or returned CSV:\n%s", body)
	}
	if resp.Header.Get("Content-Disposition") != "" {
		t.Fatal("a failed read wrote a download header")
	}
}

func TestTargetHourlyCSVFilename(t *testing.T) {
	t.Parallel()

	id := "say\"hi,\r\nSet-Cookie: x"
	if got := targetHourlyCSVFilename(id); got != "say_hi___Set-Cookie__x-hourly.csv" {
		t.Fatalf("filename = %q", got)
	}
	if strings.ContainsAny(targetHourlyCSVFilename(id), "\"\r\n,") {
		t.Fatal("filename kept a header-breaking character")
	}
	if got := targetHourlyCSVFilename(".."); got != "target-hourly.csv" {
		t.Fatalf("dot filename = %q", got)
	}

	// The header is checked on the handler, not over the wire: a raw newline
	// in a request target is rejected before the handler runs.
	src := board.NewMemory(board.Target{ID: id, Name: "Odd", Host: "odd.example", State: board.StateUp})
	s := &server{
		deps: Deps{
			Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
			Source:  src,
			Series:  &recordedSeries{},
			Vantage: "local",
		},
		auth: newAuthenticator(""),
		now:  time.Now,
	}
	req := httptest.NewRequest(http.MethodGet, "/targets/placeholder/hourly.csv", nil)
	req.URL.Path = "/targets/" + id + "/hourly.csv"
	rec := httptest.NewRecorder()
	s.handleTarget(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d\n%s", rec.Code, rec.Body.String())
	}
	got := rec.Header().Get("Content-Disposition")
	if got != `attachment; filename="say_hi___Set-Cookie__x-hourly.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if strings.Contains(got, "\r") || strings.Contains(got, "\n") {
		t.Fatalf("header was split by the target id: %q", got)
	}
	rows := readTargetHourlyCSV(t, rec.Body.String())
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want header alone", len(rows))
	}
}

func TestTargetHourlyCSVHead(t *testing.T) {
	t.Parallel()

	ts := historyServer(t, "", historyFixture(), &recordedSeries{}, "local")
	req, err := http.NewRequest(http.MethodHead, ts.URL+"/targets/2/hourly.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := historyClient(t, true).Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	body := historyBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD = %d\n%s", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Type") != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("Content-Disposition = %q", resp.Header.Get("Content-Disposition"))
	}
}
