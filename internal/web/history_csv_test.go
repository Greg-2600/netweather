package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

const historyTestToken = "test-token-0123456789"

func historyFixture() *board.Memory {
	return board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", State: board.StateUp},
		board.Target{ID: "2", Name: "United", Host: "united.com", State: board.StateDown},
	)
}

type recordedSeriesCall struct {
	target, vantage, resolution string
	from, to                    time.Time
}

// recordedSeries is the daily read the CSV handler is allowed to make. It
// records the window so a test can see an unbounded or per-day query.
type recordedSeries struct {
	mu     sync.Mutex
	points []store.Rollup
	err    error
	calls  []recordedSeriesCall
}

func (f *recordedSeries) Series(_ context.Context, targetID, vantageID, resolution string, from, to time.Time) ([]store.Rollup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedSeriesCall{
		target: targetID, vantage: vantageID, resolution: resolution, from: from, to: to,
	})
	if f.err != nil {
		return nil, f.err
	}
	return f.points, nil
}

func (f *recordedSeries) snapshot() []recordedSeriesCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedSeriesCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func historyServer(t *testing.T, token string, src board.Source, series Series, vantage string) *httptest.Server {
	t.Helper()

	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    src,
		Series:    series,
		Vantage:   vantage,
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

func historyClient(t *testing.T, follow bool) *http.Client {
	t.Helper()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	if !follow {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	return client
}

var historyCSRFRE = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func historyLogin(t *testing.T, ts *httptest.Server, client *http.Client, token string) {
	t.Helper()

	resp, err := client.Get(ts.URL + "/login") //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	page := historyBody(t, resp)
	m := historyCSRFRE.FindStringSubmatch(page)
	if len(m) != 2 {
		t.Fatalf("no csrf token in login page")
	}
	resp, err = client.PostForm(ts.URL+"/login", url.Values{"token": {token}, "csrf": {m[1]}}) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, resp)
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path != "/" {
		t.Fatalf("login ended at %s with status %d, want the board", resp.Request.URL.Path, resp.StatusCode)
	}
}

func historyBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func historyGet(t *testing.T, client *http.Client, rawURL string) (*http.Response, string) {
	t.Helper()
	resp, err := client.Get(rawURL) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	return resp, historyBody(t, resp)
}

// TestTargetHistoryCSVQuoting checks RFC 4180 quoting on the writer the handler
// uses, and that a live download of the strip is that same encoding.
func TestTargetHistoryCSVQuoting(t *testing.T) {
	t.Parallel()

	hostileDate := "2026-12-03, \"x\""
	hostileState := "say \"no data\"\r\nnext"
	var buf bytes.Buffer
	if err := writeUptimeHistoryCSV(&buf, []uptimeDayView{
		{Date: "2026-12-01", Judged: 2, Up: 1, Down: 1, State: uptimeDayDegraded},
		{Date: "2026-12-02", State: uptimeDayNoData},
		{Date: hostileDate, Judged: 1, Down: 1, State: hostileState},
	}); err != nil {
		t.Fatal(err)
	}
	raw := buf.String()
	if !strings.Contains(raw, "\r\n") {
		t.Fatalf("records are not CRLF-separated:\n%s", raw)
	}
	if !strings.Contains(raw, `"2026-12-03, ""x"""`) {
		t.Fatalf("comma and quote were not RFC 4180 quoted:\n%s", raw)
	}
	if !strings.Contains(raw, "\"say \"\"no data\"\"\r\nnext\"") {
		t.Fatalf("embedded quote and line break were not quoted:\n%s", raw)
	}
	parsed := readHistoryCSV(t, raw)
	if len(parsed) != 4 {
		t.Fatalf("records = %d, want header + 3 rows", len(parsed))
	}
	if parsed[0][1] != "judged observations" || parsed[1][5] != "degraded" {
		t.Fatalf("header or state = %q / %q", parsed[0], parsed[1])
	}
	if parsed[2][5] != "no data" {
		t.Fatalf("no-data state = %q", parsed[2][5])
	}
	// csv.Reader returns a CRLF inside a quoted field as LF. The file itself
	// still holds the CRLF, which the raw check above already required.
	if parsed[3][0] != hostileDate || parsed[3][5] != "say \"no data\"\nnext" {
		t.Fatalf("quoted row survived as %#v", parsed[3])
	}

	now := time.Now().UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
	half := day.AddDate(0, 0, -1)
	down := day.AddDate(0, 0, -2)
	empty := day.AddDate(0, 0, -3)
	series := &recordedSeries{points: []store.Rollup{
		// Two buckets on one UTC day are summed. Unknown and blocked on the
		// empty day must not become judged observations.
		{Bucket: day, N: 4, Up: 3, Degraded: 1},
		{Bucket: day.Add(time.Hour), N: 1, Up: 1},
		{Bucket: half, N: 2, Up: 1, Down: 1},
		{Bucket: down, N: 3, Up: 1, Down: 2},
		{Bucket: empty, N: 6, Unknown: 4, Blocked: 2},
		// Outside the window, and entirely up. It must not add a row or a count.
		{Bucket: day.AddDate(-2, 0, 0), N: 9, Up: 9},
	}}
	ts := historyServer(t, historyTestToken, historyFixture(), series, "local")
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="2-history.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}

	calls := series.snapshot()
	if len(calls) != 1 {
		t.Fatalf("series reads = %d, want one bounded daily read", len(calls))
	}
	call := calls[0]
	if call.target != "2" || call.vantage != "local" || call.resolution != "1d" {
		t.Fatalf("series call = %+v", call)
	}
	if call.from.IsZero() || call.to.IsZero() || call.to.Sub(call.from) != dailyUptimeWindow() {
		t.Fatalf("window = %s .. %s, want a closed %s read", call.from, call.to, dailyUptimeWindow())
	}

	rows := readHistoryCSV(t, body)
	days := uptimeDays(call.to, series.points)
	if len(rows) != len(days)+1 {
		t.Fatalf("csv rows = %d, strip cells = %d", len(rows)-1, len(days))
	}
	if len(days) != uptimeDayCount {
		t.Fatalf("cells = %d, want %d", len(days), uptimeDayCount)
	}
	for i, day := range days {
		got := rows[i+1]
		want := uptimeHistoryRecord(day)
		if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Fatalf("row %d = %q, want %q", i, got, want)
		}
	}
	want := map[string][5]string{
		day.Format("2006-01-02"):   {"5", "4", "1", "0", "up"},
		half.Format("2006-01-02"):  {"2", "1", "0", "1", "degraded"},
		down.Format("2006-01-02"):  {"3", "1", "0", "2", "down"},
		empty.Format("2006-01-02"): {"0", "0", "0", "0", "no data"},
	}
	seen := map[string]bool{}
	for _, row := range rows[1:] {
		if exp, ok := want[row[0]]; ok {
			got := [5]string{row[1], row[2], row[3], row[4], row[5]}
			if got != exp {
				t.Fatalf("%s = %q, want %q", row[0], got, exp)
			}
			seen[row[0]] = true
		}
		if row[5] == "nodata" || row[5] == "" {
			t.Fatalf("state was not marked no data: %q", row)
		}
	}
	if len(seen) != len(want) {
		t.Fatalf("matched days = %d, want %d", len(seen), len(want))
	}
	if strings.Contains(body, day.AddDate(-2, 0, 0).Format("2006-01-02")) {
		t.Fatal("a rollup outside the window was written")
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
	if !strings.Contains(page, `href="/targets/2/history.csv"`) || !strings.Contains(page, `data-testid="uptime-history-csv"`) {
		t.Fatalf("daily strip is missing the CSV link:\n%s", page)
	}
	if !strings.Contains(page, "Download the 30-day daily history (CSV)") {
		t.Fatal("CSV link text missing")
	}
}

func TestTargetHistoryCSVEmptyHistory(t *testing.T) {
	t.Parallel()

	series := &recordedSeries{}
	ts := historyServer(t, historyTestToken, historyFixture(), series, "")
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	calls := series.snapshot()
	if len(calls) != 1 || calls[0].resolution != "1d" || calls[0].vantage != "local" || calls[0].to.Sub(calls[0].from) != dailyUptimeWindow() {
		t.Fatalf("empty history read = %+v, want one local 30-day daily read", calls)
	}
	rows := readHistoryCSV(t, body)
	days := uptimeDays(calls[0].to, nil)
	if len(rows) != len(days)+1 || len(days) != uptimeDayCount {
		t.Fatalf("rows = %d, cells = %d, want header + %d no-data days", len(rows), len(days), uptimeDayCount)
	}
	for i, row := range rows[1:] {
		if row[1] != "0" || row[2] != "0" || row[3] != "0" || row[4] != "0" || row[5] != "no data" {
			t.Fatalf("empty day %d = %q, want zeros and no data", i, row)
		}
		if row[5] == "up" || strings.Contains(row[5], "%") {
			t.Fatalf("empty day was shown as up: %q", row)
		}
	}

	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/targets/2/history.csv"`) {
		t.Fatalf("empty strip did not link the CSV, status %d", pageResp.StatusCode)
	}
}

func TestTargetHistoryCSVUnknownTarget(t *testing.T) {
	t.Parallel()

	series := &recordedSeries{points: []store.Rollup{{Bucket: time.Now().UTC().AddDate(0, 0, -1), N: 1, Up: 1}}}
	ts := historyServer(t, historyTestToken, historyFixture(), series, "local")
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	cases := []string{
		"/targets/missing/history.csv",
		"/targets/a/b/history.csv",
		"/targets//history.csv",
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
	if calls := series.snapshot(); len(calls) != 0 {
		t.Fatalf("unknown targets still read history: %+v", calls)
	}

	// A target id that merely ends in the filename is the page, not the export.
	resp, body := historyGet(t, client, ts.URL+"/targets/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusNotFound || strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("bare filename path = %d disposition %q\n%s", resp.StatusCode, resp.Header.Get("Content-Disposition"), body)
	}
}

func TestTargetHistoryCSVAccessParity(t *testing.T) {
	t.Parallel()

	series := &recordedSeries{}
	ts := historyServer(t, historyTestToken, historyFixture(), series, "local")

	anon := historyClient(t, false)
	pageResp, _ := historyGet(t, anon, ts.URL+"/targets/2")            //nolint:bodyclose // historyBody closes it
	csvResp, _ := historyGet(t, anon, ts.URL+"/targets/2/history.csv") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusSeeOther || csvResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous page/csv = %d/%d, want both to redirect", pageResp.StatusCode, csvResp.StatusCode)
	}
	if got := pageResp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/targets/2") {
		t.Fatalf("page login redirect = %q", got)
	}
	if got := csvResp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/targets/2/history.csv") {
		t.Fatalf("csv login redirect = %q", got)
	}

	missPage, _ := historyGet(t, anon, ts.URL+"/targets/missing")            //nolint:bodyclose // historyBody closes it
	missCSV, _ := historyGet(t, anon, ts.URL+"/targets/missing/history.csv") //nolint:bodyclose // historyBody closes it
	if missPage.StatusCode != http.StatusSeeOther || missCSV.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous unknown page/csv = %d/%d, want both to redirect before 404", missPage.StatusCode, missCSV.StatusCode)
	}
	if !strings.HasPrefix(missPage.Header.Get("Location"), "/login") || !strings.HasPrefix(missCSV.Header.Get("Location"), "/login") {
		t.Fatalf("unknown redirects = %q / %q", missPage.Header.Get("Location"), missCSV.Header.Get("Location"))
	}

	authed := historyClient(t, true)
	historyLogin(t, ts, authed, historyTestToken)
	pageResp, _ = historyGet(t, authed, ts.URL+"/targets/2")                   //nolint:bodyclose // historyBody closes it
	csvResp, csvBody := historyGet(t, authed, ts.URL+"/targets/2/history.csv") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || csvResp.StatusCode != http.StatusOK {
		t.Fatalf("session page/csv = %d/%d, want both 200", pageResp.StatusCode, csvResp.StatusCode)
	}
	if !strings.Contains(csvBody, "no data") {
		t.Fatal("session could open the page but not the history file")
	}

	// No UI token leaves the target page open. The CSV stays open with it.
	open := historyServer(t, "", historyFixture(), &recordedSeries{}, "local")
	openClient := historyClient(t, false)
	pageResp, _ = historyGet(t, openClient, open.URL+"/targets/2")            //nolint:bodyclose // historyBody closes it
	csvResp, _ = historyGet(t, openClient, open.URL+"/targets/2/history.csv") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || csvResp.StatusCode != http.StatusOK {
		t.Fatalf("open page/csv = %d/%d, want both 200", pageResp.StatusCode, csvResp.StatusCode)
	}
	pagePost, err := openClient.Post(open.URL+"/targets/2", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, pagePost)
	csvPost, err := openClient.Post(open.URL+"/targets/2/history.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

func TestTargetHistoryCSVFailures(t *testing.T) {
	t.Parallel()

	secret := "store: SELECT failed on /secret/netweather.db"
	ts := historyServer(t, "", failingHistorySource{err: errors.New(secret)}, &recordedSeries{}, "local")
	client := historyClient(t, true)
	resp, body := historyGet(t, client, ts.URL+"/targets/2/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("lookup failure = %d, want 503\n%s", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(body, "SELECT") {
		t.Fatalf("lookup failure leaked the internal error:\n%s", body)
	}

	unwired := historyServer(t, "", historyFixture(), nil, "local")
	resp, body = historyGet(t, client, unwired.URL+"/targets/2/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != uptimeNotConfiguredNote {
		t.Fatalf("unwired = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, "no data") || resp.Header.Get("Content-Disposition") != "" {
		t.Fatal("a missing reader was reported as an empty CSV")
	}
	pageResp, page := historyGet(t, client, unwired.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || strings.Contains(page, `data-testid="uptime-history-csv"`) {
		t.Fatal("the CSV link was shown without a strip")
	}

	broken := &recordedSeries{err: errors.New(secret)}
	failed := historyServer(t, "", historyFixture(), broken, "local")
	resp, body = historyGet(t, client, failed.URL+"/targets/2/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != uptimeUnavailableNote {
		t.Fatalf("read failure = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("read failure leaked or returned CSV:\n%s", body)
	}
}

func TestTargetHistoryCSVFilename(t *testing.T) {
	t.Parallel()

	id := "say\"hi,\r\nSet-Cookie: x"
	if got := historyCSVFilename(id); got != "say_hi___Set-Cookie__x-history.csv" {
		t.Fatalf("filename = %q", got)
	}
	if strings.ContainsAny(historyCSVFilename(id), "\"\r\n,") {
		t.Fatal("filename kept a header-breaking character")
	}
	if got := historyCSVFilename(".."); got != "target-history.csv" {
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
	req := httptest.NewRequest(http.MethodGet, "/targets/placeholder/history.csv", nil)
	req.URL.Path = "/targets/" + id + "/history.csv"
	rec := httptest.NewRecorder()
	s.handleTarget(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d\n%s", rec.Code, rec.Body.String())
	}
	got := rec.Header().Get("Content-Disposition")
	if got != `attachment; filename="say_hi___Set-Cookie__x-history.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if strings.Contains(got, "\r") || strings.Contains(got, "\n") {
		t.Fatalf("header was split by the target id: %q", got)
	}
	rows := readHistoryCSV(t, rec.Body.String())
	if len(rows) != uptimeDayCount+1 {
		t.Fatalf("rows = %d", len(rows)-1)
	}
}

func TestTargetHistoryCSVHead(t *testing.T) {
	t.Parallel()

	ts := historyServer(t, "", historyFixture(), &recordedSeries{}, "local")
	req, err := http.NewRequest(http.MethodHead, ts.URL+"/targets/2/history.csv", nil)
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

type failingHistorySource struct{ err error }

func (f failingHistorySource) Snapshot(context.Context) ([]board.Target, error) {
	return nil, f.err
}

func readHistoryCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(uptimeHistoryHeader)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, raw)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != strings.Join(uptimeHistoryHeader, ",") {
		t.Fatalf("header = %q, want %q", rows, uptimeHistoryHeader)
	}
	return rows
}
