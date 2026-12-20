package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

import (
	"bytes"
	"encoding/csv"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// TestFeedsStatusCSVExportsPageRows pins the export to the feeds page's
// feed-health rows: same order, stale/error/ok labels, RFC 3339 times, and
// RFC 4180 quoting, from one state read and without touching the event log.
func TestFeedsStatusCSVExportsPageRows(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	staleAt := now.Add(-2 * time.Hour)
	freshAt := now.Add(-time.Minute)
	nextPoll := now.Add(5 * time.Minute)
	lastErr := "upstream 503, \"retry\"\r\nnext"
	reader := &feedsCSVReader{
		states: []store.FeedState{
			{
				Feed: `status,"page"`, LastOKAt: staleAt,
				LastErr: lastErr, ConsecutiveFailures: 3, NextPollAt: nextPoll,
			},
			{
				Feed: "radar", LastOKAt: freshAt,
				LastErr: `timeout "x"`, ConsecutiveFailures: 1,
			},
			{Feed: "ioda", LastOKAt: freshAt},
			{Feed: "atlas"},
		},
		eventsErr: errors.New("the status export must not read events"),
	}
	ts := feedsCSVServer(t, "", reader)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/feeds/status.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="feeds-status.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("download was not CRLF")
	}
	if !strings.Contains(body, `"status,""page"""`) ||
		!strings.Contains(body, "\"upstream 503, \"\"retry\"\"\r\nnext\"") {
		t.Fatalf("RFC 4180 quoting is missing:\n%s", body)
	}
	if reader.stateCalls != 1 || len(reader.limits) != 0 {
		t.Fatalf("calls state=%d events=%d, want one state read and no event read",
			reader.stateCalls, len(reader.limits))
	}

	rows := readFeedsStatusCSV(t, body)
	if len(rows) != 5 {
		t.Fatalf("rows = %d, want header + 4 feeds\n%s", len(rows), body)
	}
	if got, want := []string{rows[1][0], rows[2][0], rows[3][0], rows[4][0]},
		[]string{`status,"page"`, "radar", "ioda", "atlas"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("order = %q, want %q", got, want)
	}
	if got := rows[1]; got[0] != `status,"page"` ||
		got[1] != staleAt.Format(time.RFC3339) ||
		got[2] != nextPoll.Format(time.RFC3339) ||
		got[3] != "3" || got[4] != "stale" ||
		got[5] != "upstream 503, \"retry\"\nnext" {
		t.Fatalf("stale row = %#v", got)
	}
	if got := rows[2]; got[1] != freshAt.Format(time.RFC3339) ||
		got[2] != "" || got[3] != "1" || got[4] != "error" ||
		got[5] != `timeout "x"` {
		t.Fatalf("error row = %#v", got)
	}
	if got := rows[3]; got[1] != freshAt.Format(time.RFC3339) ||
		got[2] != "" || got[3] != "0" || got[4] != "ok" || got[5] != "" {
		t.Fatalf("ok row = %#v", got)
	}
	if got := rows[4]; got[1] != "" || got[2] != "" ||
		got[3] != "0" || got[4] != "stale" || got[5] != "" {
		t.Fatalf("never-ok row = %#v", got)
	}

	// Re-encoding the parsed rows with the same RFC 4180 writer reproduces the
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

func TestFeedsStatusCSVEmpty(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		feeds FeedHealth
	}{
		{name: "no states", feeds: &feedsCSVReader{}},
		{name: "no provider", feeds: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := feedsCSVServer(t, "", tc.feeds)
			client := historyClient(t, true)

			resp, body := historyGet(t, client, ts.URL+"/feeds/status.csv") //nolint:bodyclose // historyBody closes it
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d\n%s", resp.StatusCode, body)
			}
			rows := readFeedsStatusCSV(t, body)
			if len(rows) != 1 {
				t.Fatalf("rows = %d, want the header alone for no configured feed", len(rows))
			}
			if strings.Contains(body, "ioda") || strings.Contains(body, "stale") {
				t.Fatalf("empty list was padded with invented rows:\n%s", body)
			}
		})
	}
}

func TestFeedsStatusCSVReaderFailure(t *testing.T) {
	t.Parallel()

	secret := "store: SELECT failed on /secret/netweather.db"
	reader := &feedsCSVReader{statesErr: errors.New(secret)}
	ts := feedsCSVServer(t, "", reader)
	client := historyClient(t, true)

	resp, body := historyGet(t, client, ts.URL+"/feeds/status.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != "feeds unavailable" {
		t.Fatalf("state failure = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(body, "SELECT") {
		t.Fatalf("state failure leaked the internal error:\n%s", body)
	}
	if resp.Header.Get("Content-Disposition") != "" || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("state failure returned a CSV: %v", resp.Header)
	}
	if len(reader.limits) != 0 {
		t.Fatalf("state failure still read events: %v", reader.limits)
	}
}

func TestFeedsStatusCSVAccessAndMethod(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	reader := &feedsCSVReader{states: []store.FeedState{
		{Feed: "ioda", LastOKAt: now},
	}}
	ts := feedsCSVServer(t, historyTestToken, reader)

	anon := historyClient(t, false)
	resp, _ := historyGet(t, anon, ts.URL+"/feeds/status.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous CSV = %d, want the session redirect", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/feeds/status.csv") {
		t.Fatalf("login redirect = %q", got)
	}

	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/feeds/status.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A browser Accept still receives the file: /feeds/status.csv is not a
	// legacy HTML page and must not redirect to the Atlas.
	req.Header.Set("Accept", "text/html")
	resp, err = client.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	body := historyBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "\r\nioda,") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, body)
	}

	post, err := client.Post(ts.URL+"/feeds/status.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, post)
	if post.StatusCode != http.StatusMethodNotAllowed || post.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q", post.StatusCode, post.Header.Get("Allow"))
	}

	headReq, err := http.NewRequest(http.MethodHead, ts.URL+"/feeds/status.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="feeds-status.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}

	// The feeds page links the export and renders the same status label.
	pageResp, err := client.Get(ts.URL + "/feeds") //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	page := historyBody(t, pageResp)
	if pageResp.StatusCode != http.StatusOK ||
		!strings.Contains(page, `href="/feeds/status.csv"`) {
		t.Fatalf("feeds page = %d, missing status CSV link", pageResp.StatusCode)
	}
}

func readFeedsStatusCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(feedsStatusCSVHeader)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, raw)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != strings.Join(feedsStatusCSVHeader, ",") {
		t.Fatalf("header = %q, want %q", rows, feedsStatusCSVHeader)
	}
	return rows
}
