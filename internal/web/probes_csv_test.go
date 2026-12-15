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
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

type recordedProbesCall struct {
	target, vantage string
	limit           int
}

type recordingProbesHistory struct {
	mu     sync.Mutex
	probes []store.ProbeRow
	err    error
	calls  []recordedProbesCall
}

func (f *recordingProbesHistory) RecentProbes(_ context.Context, targetID, vantageID string, limit int) ([]store.ProbeRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedProbesCall{target: targetID, vantage: vantageID, limit: limit})
	if f.err != nil {
		return nil, f.err
	}
	return f.probes, nil
}

func (f *recordingProbesHistory) snapshot() []recordedProbesCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedProbesCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func probesCSVServer(t *testing.T, token string, src board.Source, history History, vantage string) *httptest.Server {
	t.Helper()

	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    src,
		History:   history,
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

func readRecentProbesCSV(t *testing.T, body string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(body))
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v\n%s", err, body)
	}
	return rows
}

// TestTargetRecentProbesCSV checks the export against the target page's read:
// newest-first order, the configured vantage, the shared 20-row cap, UTC
// RFC 3339 timestamps, raw state tokens, and RFC 4180 quoting with CRLF records.
func TestTargetRecentProbesCSV(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 12, 1, 0, 0, time.UTC)
	history := &recordingProbesHistory{probes: []store.ProbeRow{
		{
			TS: base, State: state.Down, Stage: "tls",
			ErrorClass: `cert expired, "renew" now`, HTTPStatus: 0, LatencyMS: 41,
			Confidence: "high", Detail: "certificate expired, \"renew\" now",
		},
		{
			TS:    base.Add(-time.Hour).In(time.FixedZone("CET", 2*60*60)),
			State: state.UpReachability, Stage: "http", HTTPStatus: 200, LatencyMS: 80,
			Confidence: "medium", Detail: "semantic ok\r\nnext line",
		},
		{
			TS: base.Add(-2 * time.Hour), State: state.Blocked, Stage: "dns",
			ErrorClass: "waf_challenge", Confidence: "low",
		},
	}}
	ts := probesCSVServer(t, historyTestToken, historyFixture(), history, "tor-de")
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/probes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="2-probes.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}

	calls := history.snapshot()
	if len(calls) != 1 {
		t.Fatalf("recent probe reads = %d, want one bounded read", len(calls))
	}
	if calls[0] != (recordedProbesCall{target: "2", vantage: "tor-de", limit: targetRecentProbesLimit}) {
		t.Fatalf("recent probe call = %+v, want target 2 at tor-de with the page cap", calls[0])
	}

	if !strings.Contains(body, `"certificate expired, ""renew"" now"`) ||
		!strings.Contains(body, "\"semantic ok\r\nnext line\"") {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}

	rows := readRecentProbesCSV(t, body)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want header + 3 probes", len(rows))
	}
	if got := strings.Join(rows[0], ","); got != "time,state,stage,error_class,http_status,latency_ms,confidence,detail" {
		t.Fatalf("header = %q", got)
	}
	// Newest first, and the offset timestamp is normalised to UTC.
	if rows[1][0] != "2026-12-15T12:01:00Z" || rows[1][1] != "down" || rows[1][2] != "tls" ||
		rows[1][3] != `cert expired, "renew" now` || rows[1][4] != "0" || rows[1][5] != "41" ||
		rows[1][6] != "high" || rows[1][7] != `certificate expired, "renew" now` {
		t.Fatalf("newest row = %#v", rows[1])
	}
	if rows[2][0] != "2026-12-15T11:01:00Z" || rows[2][1] != "up_reachability" ||
		rows[2][2] != "http" || rows[2][3] != "" || rows[2][4] != "200" ||
		rows[2][5] != "80" || rows[2][6] != "medium" ||
		rows[2][7] != "semantic ok\nnext line" {
		t.Fatalf("second row = %#v", rows[2])
	}
	if rows[3][0] != "2026-12-15T10:01:00Z" || rows[3][1] != "blocked" ||
		rows[3][2] != "dns" || rows[3][3] != "waf_challenge" || rows[3][4] != "0" ||
		rows[3][5] != "0" || rows[3][6] != "low" || rows[3][7] != "" {
		t.Fatalf("third row = %#v", rows[3])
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
	if !strings.Contains(page, `href="/targets/2/probes.csv"`) ||
		!strings.Contains(page, `data-testid="recent-probes-csv"`) {
		t.Fatalf("target page is missing the recent-probes CSV link:\n%s", page)
	}
	if !strings.Contains(page, "Download recent probes (CSV)") {
		t.Fatal("recent-probes CSV link text missing")
	}
}

func TestTargetRecentProbesCSVCapsAtTwenty(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	var many []store.ProbeRow
	for i := 0; i < 25; i++ {
		many = append(many, store.ProbeRow{
			TS:    base.Add(-time.Duration(i) * time.Minute),
			State: state.Up, Stage: "http", HTTPStatus: 200, LatencyMS: i + 1,
			Confidence: "high", Detail: string(rune('a' + i)),
		})
	}
	history := &recordingProbesHistory{probes: many}
	ts := probesCSVServer(t, "", historyFixture(), history, "")
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/probes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	calls := history.snapshot()
	if len(calls) != 1 || calls[0] != (recordedProbesCall{target: "2", vantage: "local", limit: targetRecentProbesLimit}) {
		t.Fatalf("recent probe calls = %+v, want one local read capped at %d", calls, targetRecentProbesLimit)
	}
	rows := readRecentProbesCSV(t, body)
	if len(rows) != targetRecentProbesLimit+1 {
		t.Fatalf("rows = %d, want header + %d capped probes", len(rows), targetRecentProbesLimit)
	}
	if rows[1][7] != "a" || rows[targetRecentProbesLimit][7] != "t" {
		t.Fatalf("cap kept the wrong rows: first=%q last=%q", rows[1][7], rows[targetRecentProbesLimit][7])
	}
}

func TestTargetRecentProbesCSVEmpty(t *testing.T) {
	t.Parallel()

	history := &recordingProbesHistory{}
	ts := probesCSVServer(t, "", historyFixture(), history, "local")
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/probes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readRecentProbesCSV(t, body)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone for no probes", len(rows))
	}
	want := strings.Join(recentProbesCSVHeader, ",") + "\r\n"
	if body != want {
		t.Fatalf("empty export = %q, want %q", body, want)
	}

	// The page still links the file when there are no probes, so an operator
	// can download the empty evidence explicitly.
	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/targets/2/probes.csv"`) {
		t.Fatalf("empty recent-probes page did not link the CSV, status %d", pageResp.StatusCode)
	}
}

func TestTargetRecentProbesCSVUnknownTarget(t *testing.T) {
	t.Parallel()

	history := &recordingProbesHistory{probes: []store.ProbeRow{
		{TS: time.Now().UTC(), State: state.Up, Stage: "http", Confidence: "high"},
	}}
	ts := probesCSVServer(t, historyTestToken, historyFixture(), history, "local")
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	cases := []string{
		"/targets/missing/probes.csv",
		"/targets/a/b/probes.csv",
		"/targets//probes.csv",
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
	if calls := history.snapshot(); len(calls) != 0 {
		t.Fatalf("unknown target read probe history: %+v", calls)
	}
}

func TestTargetRecentProbesCSVUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	unwired := probesCSVServer(t, "", historyFixture(), nil, "local")
	client := historyClient(t, true)
	resp, body := historyGet(t, client, unwired.URL+"/targets/2/probes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != probeHistoryNotConfiguredNote {
		t.Fatalf("unconfigured status = %d body=%q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("unconfigured response was a CSV: %v", resp.Header)
	}

	failed := probesCSVServer(t, "", historyFixture(), &recordingProbesHistory{err: errors.New("db down")}, "local")
	resp, body = historyGet(t, client, failed.URL+"/targets/2/probes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != probeHistoryUnavailableNote {
		t.Fatalf("failed read status = %d body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "db down") {
		t.Fatal("internal error leaked into the response")
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("failed read wrote a CSV: %v", resp.Header)
	}
}

func TestTargetRecentProbesCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	history := &recordingProbesHistory{probes: []store.ProbeRow{
		{TS: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), State: state.Up, Stage: "http", Confidence: "high"},
	}}

	open := probesCSVServer(t, "", historyFixture(), history, "local")
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/targets/2/probes.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := probesCSVServer(t, historyTestToken, historyFixture(), history, "local")
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/targets/2/probes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/targets/2/probes.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/targets/2/probes.csv", nil)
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
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "http_status") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/targets/2/probes.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="2-probes.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestRecentProbesCSVFilename(t *testing.T) {
	t.Parallel()

	if got := recentProbesCSVFilename(`say"hi;x`); got != "say_hi_x-probes.csv" {
		t.Fatalf("filename = %q", got)
	}
	if got := recentProbesCSVFilename(".."); got != "target-probes.csv" {
		t.Fatalf("dot filename = %q", got)
	}
}
