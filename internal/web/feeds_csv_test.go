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
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

type feedsCSVReader struct {
	states     []store.FeedState
	events     []store.ExternalEvent
	statesErr  error
	eventsErr  error
	stateCalls int
	limits     []int
}

func (f *feedsCSVReader) FeedStates(context.Context) ([]store.FeedState, error) {
	f.stateCalls++
	return f.states, f.statesErr
}

func (f *feedsCSVReader) ExternalEvents(_ context.Context, limit int) ([]store.ExternalEvent, error) {
	f.limits = append(f.limits, limit)
	if f.eventsErr != nil {
		return nil, f.eventsErr
	}
	return f.events, nil
}

func feedsCSVServer(t *testing.T, token string, feeds FeedHealth) *httptest.Server {
	t.Helper()

	m := board.NewMemory()
	h, err := New(Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Feeds:     feeds,
		Token:     token,
		Version:   "test",
		StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

// TestFeedsCSV pins the export to the same bounded newest-first events the
// feeds page reads, with RFC 4180 quoting and the documented columns.
func TestFeedsCSV(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	reader := &feedsCSVReader{events: []store.ExternalEvent{
		{
			Feed: "statuspage", ExternalID: "status, \"twilio\"\r\nnext",
			Kind: "status, \"incident\"", Severity: 0.87,
			Country: "US", ASN: 197207,
			StartedAt: base, EndedAt: base.Add(30 * time.Minute), ObservedAt: base.Add(time.Minute),
		},
		{
			Feed: "ris-live", ExternalID: "ris:7018:1:W:0",
			Kind: "bgp_withdrawal", Severity: 1, ASN: 7018,
			StartedAt: base.Add(-time.Hour), ObservedAt: base.Add(-30 * time.Minute),
		},
	}}
	ts := feedsCSVServer(t, "", reader)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/feeds.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="feeds.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}
	if len(reader.limits) != 1 || reader.limits[0] != feedsDefaultLimit {
		t.Fatalf("limits = %v, want one default bounded list read", reader.limits)
	}

	// Hostile fields must be quoted by encoding/csv, not passed through.
	if !strings.Contains(body, `"status, ""incident"""`) ||
		!strings.Contains(body, "\"status, \"\"twilio\"\"\r\nnext\"") {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}

	rows := readFeedsCSV(t, body)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want header + 2 events", len(rows))
	}
	// Newest first, preserving the provider's order.
	if got := rows[1]; got[0] != "statuspage" || got[1] != `status, "incident"` ||
		got[2] != "0.87" || got[3] != "US" || got[4] != "197207" ||
		got[5] != "status, \"twilio\"\nnext" ||
		got[6] != base.Format(time.RFC3339) ||
		got[7] != base.Add(time.Minute).Format(time.RFC3339) ||
		got[8] != base.Add(30*time.Minute).Format(time.RFC3339) {
		t.Fatalf("newest row = %#v", got)
	}
	if got := rows[2]; got[0] != "ris-live" || got[1] != "bgp_withdrawal" ||
		got[2] != "1" || got[3] != "" || got[4] != "7018" ||
		got[5] != "ris:7018:1:W:0" ||
		got[6] != base.Add(-time.Hour).Format(time.RFC3339) ||
		got[7] != base.Add(-30*time.Minute).Format(time.RFC3339) ||
		got[8] != "" {
		t.Fatalf("older row = %#v", got)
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
}

// TestFeedsCSVLimitHonoursTheFeedsPageBound checks the default, overrides, and
// 200-row cap shared with GET /feeds, plus invalid-limit rejection before any
// read happens.
func TestFeedsCSVLimitHonoursTheFeedsPageBound(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	reader := &feedsCSVReader{events: []store.ExternalEvent{
		{Feed: "ioda", ExternalID: "new", Kind: "outage", Severity: 0.9, StartedAt: base, ObservedAt: base},
		{Feed: "ioda", ExternalID: "old", Kind: "outage", Severity: 0.5, StartedAt: base.Add(-time.Hour), ObservedAt: base},
	}}
	ts := feedsCSVServer(t, "", reader)
	client := historyClient(t, true)

	for _, tc := range []struct {
		url       string
		wantLimit int
		wantRows  int
	}{
		{url: "/feeds.csv", wantLimit: 50, wantRows: 2},
		{url: "/feeds.csv?limit=1", wantLimit: 1, wantRows: 1},
		{url: "/feeds.csv?limit=201", wantLimit: 200, wantRows: 2},
	} {
		resp, body := historyGet(t, client, ts.URL+tc.url) //nolint:bodyclose // historyBody closes it
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d\n%s", tc.url, resp.StatusCode, body)
		}
		gotLimit := reader.limits[len(reader.limits)-1]
		if gotLimit != tc.wantLimit {
			t.Fatalf("%s limit = %d, want %d", tc.url, gotLimit, tc.wantLimit)
		}
		rows := readFeedsCSV(t, body)
		if len(rows) != tc.wantRows+1 {
			t.Fatalf("%s rows = %d, want header + %d", tc.url, len(rows), tc.wantRows)
		}
	}

	calls := len(reader.limits)
	for _, limit := range []string{"abc", "0", "-5"} {
		resp, body := historyGet(t, client, ts.URL+"/feeds.csv?limit="+limit) //nolint:bodyclose // historyBody closes it
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid limit") {
			t.Fatalf("limit %q = %d %q, want 400", limit, resp.StatusCode, body)
		}
		if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
			t.Fatalf("limit %q returned a CSV: %v", limit, resp.Header)
		}
	}
	if len(reader.limits) != calls {
		t.Fatalf("invalid limits still read events: limits %v", reader.limits)
	}
}

func TestFeedsCSVEmpty(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		feeds FeedHealth
	}{
		{name: "empty provider", feeds: &feedsCSVReader{}},
		{name: "no provider", feeds: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := feedsCSVServer(t, "", tc.feeds)
			client := historyClient(t, true)

			resp, body := historyGet(t, client, ts.URL+"/feeds.csv") //nolint:bodyclose // historyBody closes it
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d\n%s", resp.StatusCode, body)
			}
			rows := readFeedsCSV(t, body)
			if len(rows) != 1 {
				t.Fatalf("rows = %d, want the header alone for an empty event list", len(rows))
			}
			if strings.Contains(body, "ioda") || strings.Contains(body, "statuspage") {
				t.Fatalf("empty list was padded with invented events:\n%s", body)
			}
		})
	}
}

func TestFeedsCSVReaderFailure(t *testing.T) {
	t.Parallel()

	secret := "store: SELECT failed on /secret/netweather.db"
	for _, tc := range []struct {
		name   string
		reader *feedsCSVReader
	}{
		{name: "events", reader: &feedsCSVReader{eventsErr: errors.New(secret)}},
		{name: "states", reader: &feedsCSVReader{statesErr: errors.New(secret)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := feedsCSVServer(t, "", tc.reader)
			client := historyClient(t, true)

			resp, body := historyGet(t, client, ts.URL+"/feeds.csv") //nolint:bodyclose // historyBody closes it
			if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != "feeds unavailable" {
				t.Fatalf("reader failure = %d %q", resp.StatusCode, body)
			}
			if strings.Contains(body, secret) || strings.Contains(body, "SELECT") {
				t.Fatalf("reader failure leaked the internal error:\n%s", body)
			}
			if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
				t.Fatalf("reader failure returned a CSV: %v", resp.Header)
			}
		})
	}
}

func TestFeedsCSVAccessAndMethod(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	reader := &feedsCSVReader{events: []store.ExternalEvent{{
		Feed: "ioda", ExternalID: "visible-event", Kind: "outage", Severity: 0.8,
		Country: "US", StartedAt: now, ObservedAt: now,
	}}}
	ts := feedsCSVServer(t, historyTestToken, reader)

	anon := historyClient(t, false)
	resp, _ := historyGet(t, anon, ts.URL+"/feeds.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous CSV = %d, want the session redirect", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/feeds.csv") {
		t.Fatalf("login redirect = %q", got)
	}

	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/feeds.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A browser Accept still receives the file: /feeds.csv is not a legacy HTML
	// page and must not redirect to the Atlas.
	req.Header.Set("Accept", "text/html")
	resp, err = client.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	body := historyBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "visible-event") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, body)
	}

	post, err := client.Post(ts.URL+"/feeds.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, post)
	if post.StatusCode != http.StatusMethodNotAllowed || post.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q", post.StatusCode, post.Header.Get("Allow"))
	}

	headReq, err := http.NewRequest(http.MethodHead, ts.URL+"/feeds.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	head, err := client.Do(headReq) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	if got := historyBody(t, head); got != "" {
		t.Fatalf("HEAD body = %q", got)
	}
	if head.StatusCode != http.StatusOK ||
		head.Header.Get("Content-Type") != "text/csv; charset=utf-8" ||
		head.Header.Get("Content-Disposition") != `attachment; filename="feeds.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func readFeedsCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(feedEventCSVHeader)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, raw)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != strings.Join(feedEventCSVHeader, ",") {
		t.Fatalf("header = %q, want %q", rows, feedEventCSVHeader)
	}
	return rows
}
