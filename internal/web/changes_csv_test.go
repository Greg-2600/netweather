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

type recordedChangesCall struct {
	target, vantage string
	limit           int
}

type recordingChanges struct {
	mu      sync.Mutex
	changes []store.StateChange
	err     error
	calls   []recordedChangesCall
}

func (f *recordingChanges) StateChanges(_ context.Context, targetID, vantageID string, limit int) ([]store.StateChange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedChangesCall{target: targetID, vantage: vantageID, limit: limit})
	if f.err != nil {
		return nil, f.err
	}
	return f.changes, nil
}

func (f *recordingChanges) snapshot() []recordedChangesCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedChangesCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func changesCSVServer(t *testing.T, token string, src board.Source, changes StateChanges, vantage string) *httptest.Server {
	t.Helper()

	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    src,
		Changes:   changes,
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

func readStateChangesCSV(t *testing.T, body string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(body))
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v\n%s", err, body)
	}
	return rows
}

// TestTargetStateChangesCSV checks the export against the target page's read:
// newest-first order, the configured vantage, the shared 20-row cap, state
// labels, UTC RFC 3339 timestamps, and RFC 4180 quoting with CRLF records.
func TestTargetStateChangesCSV(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 12, 1, 0, 0, time.UTC)
	changes := &recordingChanges{changes: []store.StateChange{
		{
			TS:   base,
			From: state.Up, To: state.Down,
			Reason: `certificate expired, "renew" now`,
		},
		{
			TS:   base.Add(-time.Hour).In(time.FixedZone("CET", 2*60*60)),
			From: state.Down, To: state.UpReachability,
			Reason: "semantic ok\r\nnext line",
		},
		{
			TS:   base.Add(-2 * time.Hour),
			From: state.Unknown, To: state.Blocked,
			Reason: "bot challenge",
		},
	}}
	ts := changesCSVServer(t, historyTestToken, historyFixture(), changes, "tor-de")
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/changes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="2-changes.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}

	calls := changes.snapshot()
	if len(calls) != 1 {
		t.Fatalf("state change reads = %d, want one bounded read", len(calls))
	}
	if calls[0] != (recordedChangesCall{target: "2", vantage: "tor-de", limit: targetStateChangesLimit}) {
		t.Fatalf("state change call = %+v, want target 2 at tor-de with the page cap", calls[0])
	}

	if !strings.Contains(body, `"certificate expired, ""renew"" now"`) ||
		!strings.Contains(body, "\"semantic ok\r\nnext line\"") {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}

	rows := readStateChangesCSV(t, body)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want header + 3 changes", len(rows))
	}
	if got := strings.Join(rows[0], ","); got != "changed_at,from,to,reason" {
		t.Fatalf("header = %q", got)
	}
	// Newest first, and the offset timestamp is normalised to UTC.
	if rows[1][0] != "2026-12-15T12:01:00Z" || rows[1][1] != "Up" || rows[1][2] != "Down" ||
		rows[1][3] != `certificate expired, "renew" now` {
		t.Fatalf("newest row = %#v", rows[1])
	}
	if rows[2][0] != "2026-12-15T11:01:00Z" || rows[2][1] != "Down" || rows[2][2] != "Up (reachability only)" ||
		rows[2][3] != "semantic ok\nnext line" {
		t.Fatalf("second row = %#v", rows[2])
	}
	if rows[3][0] != "2026-12-15T10:01:00Z" {
		t.Fatalf("third row timestamp = %q, want UTC", rows[3][0])
	}
	if rows[3][1] != "Unknown" || rows[3][2] != "Blocked" || rows[3][3] != "bot challenge" {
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
	if !strings.Contains(page, `href="/targets/2/changes.csv"`) ||
		!strings.Contains(page, `data-testid="state-changes-csv"`) {
		t.Fatalf("target page is missing the state-change CSV link:\n%s", page)
	}
	if !strings.Contains(page, "Download state changes (CSV)") {
		t.Fatal("state-change CSV link text missing")
	}
}

func TestTargetStateChangesCSVCapsAtTwenty(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	var many []store.StateChange
	for i := 0; i < 25; i++ {
		many = append(many, store.StateChange{
			TS:   base.Add(-time.Duration(i) * time.Minute),
			From: state.Up, To: state.Down,
			Reason: string(rune('a' + i)),
		})
	}
	changes := &recordingChanges{changes: many}
	ts := changesCSVServer(t, "", historyFixture(), changes, "")
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/changes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	calls := changes.snapshot()
	if len(calls) != 1 || calls[0] != (recordedChangesCall{target: "2", vantage: "local", limit: targetStateChangesLimit}) {
		t.Fatalf("state change calls = %+v, want one local read capped at %d", calls, targetStateChangesLimit)
	}
	rows := readStateChangesCSV(t, body)
	if len(rows) != targetStateChangesLimit+1 {
		t.Fatalf("rows = %d, want header + %d capped changes", len(rows), targetStateChangesLimit)
	}
	if rows[1][3] != "a" || rows[targetStateChangesLimit][3] != "t" {
		t.Fatalf("cap kept the wrong rows: first=%q last=%q", rows[1][3], rows[targetStateChangesLimit][3])
	}
}

func TestTargetStateChangesCSVEmpty(t *testing.T) {
	t.Parallel()

	changes := &recordingChanges{}
	ts := changesCSVServer(t, "", historyFixture(), changes, "local")
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/targets/2/changes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	rows := readStateChangesCSV(t, body)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the header alone for no transitions", len(rows))
	}
	want := strings.Join(stateChangesCSVHeader, ",") + "\r\n"
	if body != want {
		t.Fatalf("empty export = %q, want %q", body, want)
	}

	// The page still links the file when there are no transitions, so an
	// operator can download the empty history explicitly.
	pageResp, page := historyGet(t, client, ts.URL+"/targets/2") //nolint:bodyclose // historyBody closes it
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/targets/2/changes.csv"`) {
		t.Fatalf("empty state-change page did not link the CSV, status %d", pageResp.StatusCode)
	}
}

func TestTargetStateChangesCSVUnknownTarget(t *testing.T) {
	t.Parallel()

	changes := &recordingChanges{changes: []store.StateChange{
		{TS: time.Now().UTC(), From: state.Up, To: state.Down, Reason: "x"},
	}}
	ts := changesCSVServer(t, historyTestToken, historyFixture(), changes, "local")
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	cases := []string{
		"/targets/missing/changes.csv",
		"/targets/a/b/changes.csv",
		"/targets//changes.csv",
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
	if calls := changes.snapshot(); len(calls) != 0 {
		t.Fatalf("unknown target read state history: %+v", calls)
	}
}

func TestTargetStateChangesCSVUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	unwired := changesCSVServer(t, "", historyFixture(), nil, "local")
	client := historyClient(t, true)
	resp, body := historyGet(t, client, unwired.URL+"/targets/2/changes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != stateChangesNotConfiguredNote {
		t.Fatalf("unconfigured status = %d body=%q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("unconfigured response was a CSV: %v", resp.Header)
	}

	failed := changesCSVServer(t, "", historyFixture(), &recordingChanges{err: errors.New("db down")}, "local")
	resp, body = historyGet(t, client, failed.URL+"/targets/2/changes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != stateChangesUnavailableNote {
		t.Fatalf("failed read status = %d body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "db down") {
		t.Fatal("internal error leaked into the response")
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("failed read wrote a CSV: %v", resp.Header)
	}
}

func TestTargetStateChangesCSVMethodAndSession(t *testing.T) {
	t.Parallel()

	changes := &recordingChanges{changes: []store.StateChange{
		{TS: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), From: state.Up, To: state.Down, Reason: "x"},
	}}

	open := changesCSVServer(t, "", historyFixture(), changes, "local")
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/targets/2/changes.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := changesCSVServer(t, historyTestToken, historyFixture(), changes, "local")
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/targets/2/changes.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/targets/2/changes.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/targets/2/changes.csv", nil)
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
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "changed_at") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/targets/2/changes.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="2-changes.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestStateChangesCSVFilename(t *testing.T) {
	t.Parallel()

	if got := stateChangesCSVFilename(`say"hi;x`); got != "say_hi_x-changes.csv" {
		t.Fatalf("filename = %q", got)
	}
	if got := stateChangesCSVFilename(".."); got != "target-changes.csv" {
		t.Fatalf("dot filename = %q", got)
	}
}
