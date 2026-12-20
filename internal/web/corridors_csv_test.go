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

// TestCorridorsCSVExportsPageRowsInOrder pins the export to the corridor page's
// rows and order: labels and paths as rendered, the newest sample's display
// values, the baseline, and the open step change, with RFC 4180 quoting.
func TestCorridorsCSVExportsPageRowsInOrder(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	seriesKey := "tor:US|us-nyc.example:443,uk-lon.example:443"
	samples := make([]store.CorridorSample, 0, 8)
	for i := 0; i < 8; i++ {
		samples = append(samples, store.CorridorSample{
			CorridorID: "nyc-lon", TS: start.Add(time.Duration(i) * 5 * time.Minute),
			RTTMS: 120, Loss: 0, OK: true, Vantage: "tor:US", Series: seriesKey,
		})
	}
	latest := store.CorridorSample{
		CorridorID: "nyc-lon", TS: start.Add(35 * time.Minute),
		RTTMS: 125, Loss: 2, OK: true, Vantage: "tor:US", Series: seriesKey,
	}
	opened := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	reader := &corridorHistoryReader{
		statuses: []store.CorridorStatus{
			{
				Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
				Latest:   &latest,
			},
			{
				Corridor: store.Corridor{ID: `lon,"sin"`, From: "LON", To: "SIN"},
				Open: &store.CorridorEvent{
					Kind:      "rtt_step",
					StartedAt: opened,
					Detail:    `moved "up", fast`,
				},
			},
			{
				Corridor: store.Corridor{ID: "sfo-nyc", From: "SFO", To: "NYC"},
			},
		},
		series: map[string][]store.CorridorSample{"nyc-lon": samples},
	}
	plans := corridorHistoryPlans{
		"nyc-lon": {
			Endpoints: []string{"us-nyc.example:443", "uk-lon.example:443"},
			Vantage:   "tor:US",
			Series:    seriesKey,
		},
		`lon,"sin"`: {
			Endpoints: []string{"uk-lon.example:443", "sg-sin.example:443"},
			Vantage:   "direct",
			Series:    `direct|uk-lon.example:443,sg-sin.example:443`,
		},
		"sfo-nyc": {
			Endpoints: []string{"us-sfo.example:443", "us-nyc.example:443"},
			Vantage:   "tor:DE",
			Series:    `tor:DE|us-sfo.example:443,us-nyc.example:443`,
		},
	}
	ts := corridorHistoryServer(t, "", reader, plans)
	client := historyClient(t, true)

	resp, raw := historyGet(t, client, ts.URL+"/corridors.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="corridors.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if !strings.Contains(raw, "\r\n") {
		t.Fatal("download was not CRLF")
	}
	if !strings.Contains(raw, `"lon,""sin"""`) || !strings.Contains(raw, `"moved ""up"", fast"`) {
		t.Fatalf("hostile fields were not RFC 4180 quoted: %q", raw)
	}

	rows := readCorridorsCSV(t, raw)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want header + 3 corridors\n%s", len(rows), raw)
	}
	if rows[1][0] != "nyc-lon" || rows[2][0] != `lon,"sin"` || rows[3][0] != "sfo-nyc" {
		t.Fatalf("row order = %q, want the page's order", []string{rows[1][0], rows[2][0], rows[3][0]})
	}

	if got := rows[1]; got[0] != "nyc-lon" || got[1] != "NYC → LON" ||
		got[2] != "Tor exit US" || got[3] != "us-nyc.example → uk-lon.example" ||
		got[4] != "125 ms" || got[5] != "120 ms" || got[6] != "2%" ||
		got[7] != "2026-12-15 09:35" || got[8] != "normal" ||
		got[9] != "" || got[10] != "" || got[11] != "" {
		t.Fatalf("nyc-lon row = %#v", got)
	}
	if got := rows[2]; got[0] != `lon,"sin"` || got[1] != "LON → SIN" ||
		got[2] != "Direct from monitor" || got[8] != "step change" ||
		got[9] != "rtt_step" || got[10] != "2026-12-15 10:00" ||
		got[11] != `moved "up", fast` {
		t.Fatalf("step-change row = %#v", got)
	}
	if got := rows[3]; got[0] != "sfo-nyc" || got[3] != "us-sfo.example → us-nyc.example" ||
		got[4] != "-" || got[5] != "-" || got[6] != "-" || got[7] != "" ||
		got[8] != "waiting for a sample" {
		t.Fatalf("pending row = %#v", got)
	}

	// Re-encoding the parsed rows with the same RFC 4180 writer reproduces the
	// bytes, so the handler did not invent a second quoting dialect.
	var again bytes.Buffer
	cw := csv.NewWriter(&again)
	cw.UseCRLF = true
	if err := cw.WriteAll(rows); err != nil {
		t.Fatal(err)
	}
	if again.String() != raw {
		t.Fatalf("handler bytes differ from encoding/csv:\n%s", raw)
	}

	statusCalls, seriesCalls := reader.calls()
	if statusCalls != 1 || seriesCalls != 1 {
		t.Fatalf("calls status=%d series=%d, want one page read each", statusCalls, seriesCalls)
	}
	if got := reader.gotSeries["nyc-lon"]; got != seriesKey {
		t.Fatalf("series filter = %q, want %q", got, seriesKey)
	}
}

func TestCorridorsCSVQuoting(t *testing.T) {
	t.Parallel()

	row := corridorRow{
		ID:        `id,"x"`,
		Name:      "line\nbreak",
		Vantage:   "v,\"x\"",
		Path:      "a → b, c",
		RTT:       "1 ms",
		Baseline:  "2 ms",
		Loss:      "3%",
		SampledAt: "2026-12-15 10:00",
		State:     `say "ok"`,
		Kind:      "rtt_step",
		Since:     "2026-12-15 10:00",
		Detail:    "d,\"e\"\r\nf",
	}
	var buf bytes.Buffer
	if err := writeCorridorsCSV(&buf, []corridorRow{row}); err != nil {
		t.Fatal(err)
	}
	raw := buf.String()
	if !strings.Contains(raw, `"id,""x"""`) || !strings.Contains(raw, `"v,""x"""`) ||
		!strings.Contains(raw, `"say ""ok"""`) || !strings.Contains(raw, `"d,""e""`+"\r\n"+`f"`) {
		t.Fatalf("hostile fields were not RFC 4180 quoted: %q", raw)
	}
	rows := readCorridorsCSV(t, raw)
	if len(rows) != 2 {
		t.Fatalf("records = %d, want header + 1 row", len(rows))
	}
	if rows[1][0] != `id,"x"` || rows[1][8] != `say "ok"` || rows[1][11] != "d,\"e\"\nf" {
		t.Fatalf("quoted row survived as %#v", rows[1])
	}
}

func TestCorridorsCSVEmptyAndFailures(t *testing.T) {
	t.Parallel()

	client := historyClient(t, true)

	empty := &corridorHistoryReader{}
	ts := corridorHistoryServer(t, "", empty, nil)
	resp, raw := historyGet(t, client, ts.URL+"/corridors.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty status = %d\n%s", resp.StatusCode, raw)
	}
	rows := readCorridorsCSV(t, raw)
	if len(rows) != 1 {
		t.Fatalf("empty rows = %d, want header alone", len(rows))
	}

	unwired := corridorHistoryServer(t, "", nil, nil)
	resp, body := historyGet(t, client, unwired.URL+"/corridors.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != corridorsCSVNotConfigured {
		t.Fatalf("unwired = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, "id,name") || resp.Header.Get("Content-Disposition") != "" {
		t.Fatal("a missing reader was reported as an empty CSV")
	}

	secret := "store: SELECT failed on /secret/netweather.db"
	statusFailed := &corridorHistoryReader{statusErr: errors.New(secret)}
	failed := corridorHistoryServer(t, "", statusFailed, nil)
	resp, body = historyGet(t, client, failed.URL+"/corridors.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != corridorsCSVUnavailable {
		t.Fatalf("status failure = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(body, "SELECT") ||
		resp.Header.Get("Content-Disposition") != "" {
		t.Fatalf("status failure leaked or returned CSV:\n%s", body)
	}
	if _, seriesCalls := statusFailed.calls(); seriesCalls != 0 {
		t.Fatalf("status failure still read series: %d calls", seriesCalls)
	}

	seriesFailed := &corridorHistoryReader{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
		seriesErr: errors.New(secret),
	}
	failed = corridorHistoryServer(t, "", seriesFailed, nil)
	resp, body = historyGet(t, client, failed.URL+"/corridors.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(body) != corridorsCSVUnavailable {
		t.Fatalf("series failure = %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, secret) || strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("series failure leaked or returned CSV:\n%s", body)
	}
}

func TestCorridorsCSVMethodAndAccess(t *testing.T) {
	t.Parallel()

	reader := &corridorHistoryReader{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
	}
	ts := corridorHistoryServer(t, historyTestToken, reader, corridorHistoryPlans{
		"nyc-lon": {Vantage: "direct"},
	})

	anon := historyClient(t, false)
	resp, _ := historyGet(t, anon, ts.URL+"/corridors.csv") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous CSV = %d, want the session redirect", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/corridors.csv") {
		t.Fatalf("login redirect = %q", got)
	}

	client := historyClient(t, true)
	historyLogin(t, ts, client, historyTestToken)

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/corridors.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html")
	browserResp, err := client.Do(req) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	browserRaw := historyBody(t, browserResp)
	if browserResp.StatusCode != http.StatusOK || !strings.Contains(browserRaw, "nyc-lon") {
		t.Fatalf("browser Accept CSV = %d\n%s", browserResp.StatusCode, browserRaw)
	}

	post, err := client.Post(ts.URL+"/corridors.csv", "text/plain", strings.NewReader("")) //nolint:bodyclose // historyBody closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = historyBody(t, post)
	if post.StatusCode != http.StatusMethodNotAllowed || post.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q", post.StatusCode, post.Header.Get("Allow"))
	}

	headReq, err := http.NewRequest(http.MethodHead, ts.URL+"/corridors.csv", nil)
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
		head.Header.Get("Content-Disposition") != `attachment; filename="corridors.csv"` {
		t.Fatalf("HEAD = %d %v", head.StatusCode, head.Header)
	}
}

func TestCorridorsCSVLinkOnCorridorsPage(t *testing.T) {
	t.Parallel()

	reader := &corridorHistoryReader{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
	}
	ts := corridorHistoryServer(t, "", reader, nil)
	client := historyClient(t, true)

	resp, page := historyGet(t, client, ts.URL+"/corridors") //nolint:bodyclose // historyBody closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("corridors status = %d\n%s", resp.StatusCode, page)
	}
	if !strings.Contains(page, `data-testid="corridors-csv"`) ||
		!strings.Contains(page, `href="/corridors.csv"`) {
		t.Fatalf("corridors page has no CSV link:\n%s", page)
	}
}

func readCorridorsCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = len(corridorsCSVHeader)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, raw)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != strings.Join(corridorsCSVHeader, ",") {
		t.Fatalf("header = %q, want %q", rows, corridorsCSVHeader)
	}
	return rows
}
