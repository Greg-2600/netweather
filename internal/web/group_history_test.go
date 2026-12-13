package web //nolint:testpackage // route and template tests drive the unexported group history helpers

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

type recordedGroupHistoryCall struct {
	ids        []string
	vantage    string
	resolution string
	from, to   time.Time
}

// recordedGroupHistory is the one batch read a group strip or CSV may make. It
// records the member set and window so a test can reject a per-target or
// per-day query.
type recordedGroupHistory struct {
	mu     sync.Mutex
	series map[string][]store.Rollup
	err    error
	calls  []recordedGroupHistoryCall
}

func (f *recordedGroupHistory) SeriesForTargets(_ context.Context, ids []string, vantage, resolution string, from, to time.Time) (map[string][]store.Rollup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := recordedGroupHistoryCall{
		ids: append([]string(nil), ids...), vantage: vantage,
		resolution: resolution, from: from, to: to,
	}
	f.calls = append(f.calls, call)
	if f.err != nil {
		return nil, f.err
	}
	return f.series, nil
}

func (f *recordedGroupHistory) snapshot() []recordedGroupHistoryCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedGroupHistoryCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func groupHistoryServer(t *testing.T, m *board.Memory, batch SeriesBatch) *httptest.Server {
	t.Helper()

	h, err := New(Deps{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:      m,
		Watcher:     m,
		SeriesBatch: batch,
		Vantage:     "local",
		Token:       historyTestToken,
		Version:     "test",
		StartedAt:   time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

// groupHistorySummary is one board group's header, ending at the summary close
// so a later group's strip cannot leak into the assertion.
func groupHistorySummary(page, name string) string {
	marker := `data-testid="sector" data-sector="` + name + `"`
	start := strings.Index(page, marker)
	if start < 0 {
		return ""
	}
	rest := page[start:]
	end := strings.Index(rest, "</summary>")
	if end < 0 {
		return rest
	}
	return rest[:end]
}

func groupHistoryFixture() *board.Memory {
	return board.NewMemory(
		board.Target{ID: "1", Name: "Bank A", Host: "a.example", Sector: "financial/banking", Country: "US", State: board.StateUp},
		board.Target{ID: "2", Name: "Bank B", Host: "b.example", Sector: "financial/banking", Country: "US", State: board.StateDown},
		board.Target{ID: "3", Name: "Quiet", Host: "quiet.example", Sector: "quiet", Country: "DE", State: board.StateUnknown},
	)
}

func TestGroupHistoryStripAndCSV(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	day := now.AddDate(0, 0, -2)
	batch := &recordedGroupHistory{series: map[string][]store.Rollup{
		"1": {{Bucket: day, N: 4, Up: 4}},
		"2": {{Bucket: day, N: 2, Down: 2}},
	}}
	ts := groupHistoryServer(t, groupHistoryFixture(), batch)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, page := historyGet(t, client, ts.URL+"/") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("board status = %d", resp.StatusCode)
	}
	banking := groupHistorySummary(page, "financial/banking")
	if !strings.Contains(banking, `data-testid="sector-history"`) {
		t.Fatalf("sector header has no history strip:\n%s", banking)
	}
	if got := strings.Count(banking, `data-testid="sector-history-day"`); got != uptimeDayCount {
		t.Fatalf("strip cells = %d, want %d", got, uptimeDayCount)
	}
	if !strings.Contains(banking, `href="/sectors/financial/banking/history.csv"`) ||
		!strings.Contains(banking, `data-testid="sector-history-csv"`) {
		t.Fatalf("strip has no sector CSV link:\n%s", banking)
	}
	if !strings.Contains(banking, `data-state="degraded" data-date="`+day.Format("2006-01-02")+`"`) {
		t.Fatalf("the summed day is not degraded:\n%s", banking)
	}

	// The quiet group has targets but no judged history, so every cell says no
	// data rather than borrowing the sector's days.
	quiet := groupHistorySummary(page, "quiet")
	if !strings.Contains(quiet, `data-testid="sector-history"`) {
		t.Fatalf("the group with no judged targets has no strip:\n%s", quiet)
	}
	if got := strings.Count(quiet, `data-state="nodata"`); got != uptimeDayCount {
		t.Fatalf("quiet strip no-data cells = %d, want %d", got, uptimeDayCount)
	}

	before := len(batch.snapshot())
	resp, body := historyGet(t, client, ts.URL+"/sectors/financial/banking/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sector CSV status = %d\n%s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="sector-financial_banking-history.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	calls := batch.snapshot()
	if len(calls) != before+1 {
		t.Fatalf("batch reads = %d, want one group read", len(calls)-before)
	}
	call := calls[len(calls)-1]
	ids := append([]string(nil), call.ids...)
	sort.Strings(ids)
	if strings.Join(ids, ",") != "1,2" || call.vantage != "local" || call.resolution != "1d" {
		t.Fatalf("group read = %+v, want members 1,2 at local/1d", call)
	}
	if call.to.Sub(call.from) != dailyUptimeWindow() {
		t.Fatalf("window = %s .. %s, want %s", call.from, call.to, dailyUptimeWindow())
	}

	rows := readHistoryCSV(t, body)
	if len(rows) != uptimeDayCount+1 {
		t.Fatalf("rows = %d, want header + %d days", len(rows), uptimeDayCount)
	}
	wantDay := [6]string{day.Format("2006-01-02"), "6", "4", "0", "2", "degraded"}
	foundDay := false
	for _, row := range rows[1:] {
		if row[0] == wantDay[0] {
			foundDay = true
			if got := [6]string{row[0], row[1], row[2], row[3], row[4], row[5]}; got != wantDay {
				t.Fatalf("summed day = %q, want %q", got, wantDay)
			}
		}
		if row[5] == "" || row[5] == "nodata" {
			t.Fatalf("empty state was not written as no data: %q", row)
		}
	}
	if !foundDay {
		t.Fatalf("CSV has no row for %s", wantDay[0])
	}

	// A known group with no rollups is still 30 no-data rows, not an error.
	resp, body = historyGet(t, client, ts.URL+"/sectors/quiet/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty sector CSV status = %d\n%s", resp.StatusCode, body)
	}
	for _, row := range readHistoryCSV(t, body)[1:] {
		if row[1] != "0" || row[5] != "no data" {
			t.Fatalf("empty sector day = %q, want zeros and no data", row)
		}
	}
}

func TestGroupHistoryCountryStripAndCaseInsensitiveCSV(t *testing.T) {
	t.Parallel()

	day := time.Now().UTC().AddDate(0, 0, -1)
	batch := &recordedGroupHistory{series: map[string][]store.Rollup{
		"1": {{Bucket: day, N: 3, Up: 3}},
		"2": {{Bucket: day, N: 1, Degraded: 1}},
	}}
	ts := groupHistoryServer(t, groupHistoryFixture(), batch)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, page := historyGet(t, client, ts.URL+"/?group=country") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("country board status = %d", resp.StatusCode)
	}
	us := groupHistorySummary(page, "US")
	if !strings.Contains(us, `href="/countries/US/history.csv"`) {
		t.Fatalf("country header has no country CSV link:\n%s", us)
	}

	resp, body := historyGet(t, client, ts.URL+"/countries/us/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("country CSV status = %d\n%s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="country-us-history.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	calls := batch.snapshot()
	last := calls[len(calls)-1]
	ids := append([]string(nil), last.ids...)
	sort.Strings(ids)
	if strings.Join(ids, ",") != "1,2" {
		t.Fatalf("country read ids = %v, want both US members", ids)
	}

	// ASN is a presentation lens with no daily group history.
	resp, asn := historyGet(t, client, ts.URL+"/?group=asn") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK || strings.Contains(asn, `data-testid="sector-history"`) {
		t.Fatalf("ASN lens rendered a group history, status %d", resp.StatusCode)
	}
}

func TestGroupHistoryCSVUnknownAndMethod(t *testing.T) {
	t.Parallel()

	batch := &recordedGroupHistory{}
	ts := groupHistoryServer(t, groupHistoryFixture(), batch)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	for _, path := range []string{
		"/sectors/missing/history.csv",
		"/countries/zz/history.csv",
		"/sectors/financial/banking/other.csv",
		"/sectors//history.csv",
	} {
		resp, body := historyGet(t, client, ts.URL+path) //nolint:bodyclose // historyBody closes it
		if resp.StatusCode != http.StatusNotFound || strings.TrimSpace(body) != "no such group" {
			t.Fatalf("%s = %d %q, want 404 no such group", path, resp.StatusCode, body)
		}
	}

	resp, err := client.Post(ts.URL+"/sectors/financial/banking/history.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	body := historyBody(t, resp)
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q\n%s", resp.StatusCode, resp.Header.Get("Allow"), body)
	}
}

func TestGroupHistoryFailureLeavesTheBoardUsable(t *testing.T) {
	t.Parallel()

	batch := &recordedGroupHistory{err: errors.New("db down")}
	ts := groupHistoryServer(t, groupHistoryFixture(), batch)
	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	resp, page := historyGet(t, client, ts.URL+"/") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("board status = %d, want it to survive a history failure", resp.StatusCode)
	}
	if strings.Contains(page, `data-testid="sector-history"`) {
		t.Fatal("a failed read drew a group strip")
	}
	if !strings.Contains(page, `data-testid="sector"`) {
		t.Fatal("a failed read removed the groups")
	}

	resp, body := historyGet(t, client, ts.URL+"/sectors/financial/banking/history.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, uptimeUnavailableNote) {
		t.Fatalf("failed CSV = %d %q", resp.StatusCode, body)
	}
}
