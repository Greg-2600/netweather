package web //nolint:testpackage // handler tests drive the unexported CSV writer and route

import (
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/ihi"
)

type ihiCSVHealth struct {
	mu    sync.Mutex
	index ihi.Index
	calls int
}

func (h *ihiCSVHealth) Build(context.Context) ihi.Index {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls++
	return h.index
}

func (h *ihiCSVHealth) snapshot() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

func ihiCSVServer(t *testing.T, token string, health HealthIndex) *httptest.Server {
	t.Helper()

	m := historyFixture()
	deps := Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Health:    health,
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

func readIHICSV(t *testing.T, raw string) [][]string {
	t.Helper()

	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(ihiCSVHeader)
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v\n%s", err, raw)
	}
	if len(records) == 0 || strings.Join(records[0], ",") != strings.Join(ihiCSVHeader, ",") {
		t.Fatalf("header = %#v, want %#v", records, ihiCSVHeader)
	}
	return records
}

func TestIHICSVExportsScoredThenDroppedFromOneBuild(t *testing.T) {
	t.Parallel()

	// The evidence timestamp is deliberately not UTC; the export must normalize
	// it the way the API does rather than echo the source zone.
	zone := time.FixedZone("CST", -6*60*60)
	health := &ihiCSVHealth{index: ihi.Index{
		Score: 82.4,
		Parts: []ihi.Part{
			{Name: "Own health", Score: 90, Weight: 0.7, At: time.Date(2026, 11, 17, 12, 0, 0, 0, zone)},
			{Name: "External outage severity", Score: 60, Weight: 0.3, At: time.Date(2026, 11, 17, 11, 30, 0, 0, zone)},
		},
		Dropped: []ihi.Dropped{
			{Name: "BGP stability", Reason: "stale"},
			{Name: "Corridor stability", Reason: "no corridors configured"},
		},
	}}
	ts := ihiCSVServer(t, "", health)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/ihi.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="ihi.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if !strings.Contains(raw, "\r\n") {
		t.Fatalf("records are not CRLF-separated:\n%s", raw)
	}

	records := readIHICSV(t, raw)
	if len(records) != 5 {
		t.Fatalf("records = %d, want header + 4 rows:\n%s", len(records), raw)
	}
	want := [][]string{
		{"82.4", "Own health", "scored", "90", "0.7", "2026-11-17T18:00:00Z", ""},
		{"82.4", "External outage severity", "scored", "60", "0.3", "2026-11-17T17:30:00Z", ""},
		{"82.4", "BGP stability", "dropped", "", "", "", "stale"},
		{"82.4", "Corridor stability", "dropped", "", "", "", "no corridors configured"},
	}
	for i := range want {
		if got := strings.Join(records[i+1], ","); got != strings.Join(want[i], ",") {
			t.Errorf("row %d = %q, want %q", i+1, got, strings.Join(want[i], ","))
		}
	}

	// One Build call for the whole file: the page and the export share a shape,
	// but an export must not recompute the index row by row.
	if calls := health.snapshot(); calls != 1 {
		t.Fatalf("Build calls = %d, want exactly one", calls)
	}
}

func TestIHICSVQuotingAndEmptyIndex(t *testing.T) {
	t.Parallel()

	health := &ihiCSVHealth{index: ihi.Index{
		Score: 55,
		Parts: []ihi.Part{
			{Name: `Own, "health"`, Score: 55.5, Weight: 1, At: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)},
		},
		Dropped: []ihi.Dropped{{Name: `Corridor, "stability"`, Reason: `stale, "old"`}},
	}}
	ts := ihiCSVServer(t, "", health)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/ihi.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%q", resp.StatusCode, raw)
	}
	for _, want := range []string{
		`"Own, ""health"""`,
		`"Corridor, ""stability"""`,
		`"stale, ""old"""`,
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("RFC 4180 quoting missing %q:\n%s", want, raw)
		}
	}

	records := readIHICSV(t, raw)
	if len(records) != 3 {
		t.Fatalf("records = %d, want header + 2 rows", len(records))
	}
	if got := strings.Join(records[1], ","); got != `55,Own, "health",scored,55.5,1,2026-12-15T09:00:00Z,` {
		t.Fatalf("hostile scored row = %q", got)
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

	// An index with no components is the header alone, not an error.
	empty := ihiCSVServer(t, "", &ihiCSVHealth{})
	resp, raw = historyGet(t, client, empty.URL+"/ihi.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty status = %d, body=%q", resp.StatusCode, raw)
	}
	if want := strings.Join(ihiCSVHeader, ",") + "\r\n"; raw != want {
		t.Fatalf("empty export = %q, want the header alone %q", raw, want)
	}
}

func TestIHICSVUnconfigured(t *testing.T) {
	t.Parallel()

	ts := ihiCSVServer(t, "", nil)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/ihi.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(raw, "health index is not configured") {
		t.Fatalf("unconfigured status = %d, body=%q", resp.StatusCode, raw)
	}
	if strings.Contains(raw, strings.Join(ihiCSVHeader, ",")) ||
		resp.Header.Get("Content-Disposition") != "" {
		t.Fatalf("unconfigured response was a CSV: %v %q", resp.Header, raw)
	}
}

func TestIHICSVMethodAndSession(t *testing.T) {
	t.Parallel()

	health := &ihiCSVHealth{index: ihi.Index{
		Score: 90,
		Parts: []ihi.Part{{Name: "Own health", Score: 90, Weight: 1, At: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}},
	}}

	open := ihiCSVServer(t, "", health)
	openClient := historyClient(t, false)
	post, err := openClient.Post(open.URL+"/ihi.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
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

	gated := ihiCSVServer(t, historyTestToken, health)
	loose := historyClient(t, false)
	resp, raw := historyGet(t, loose, gated.URL+"/ihi.csv") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, body=%q, want the login redirect", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/ihi.csv") {
		t.Errorf("redirect = %q", got)
	}

	loggedIn := historyClient(t, true)
	historyLogin(t, gated, loggedIn, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, gated.URL+"/ihi.csv", nil)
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
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, "Own health") {
		t.Fatalf("authenticated CSV = %d\n%s", resp.StatusCode, raw)
	}

	headReq, err := http.NewRequest(http.MethodHead, gated.URL+"/ihi.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="ihi.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestIHICSVLinkOnIHIPage(t *testing.T) {
	t.Parallel()

	health := &ihiCSVHealth{index: ihi.Index{
		Score: 90,
		Parts: []ihi.Part{{Name: "Own health", Score: 90, Weight: 1, At: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}},
	}}
	ts := ihiCSVServer(t, "", health)
	client := historyClient(t, true)

	resp, page := historyGet(t, client, ts.URL+"/ihi") //nolint:bodyclose // historyGet closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ihi status = %d, body=%q", resp.StatusCode, page)
	}
	if !strings.Contains(page, `data-testid="ihi-csv"`) ||
		!strings.Contains(page, `href="/ihi.csv"`) {
		t.Fatalf("ihi page has no component CSV link:\n%s", page)
	}
}
