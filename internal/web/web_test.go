package web_test

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/ihi"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/streamlimit"
	"github.com/Greg-2600/netweather/internal/verdict"
	"github.com/Greg-2600/netweather/internal/web"
)

const testToken = "test-token-0123456789"

func fixture() *board.Memory {
	return board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Sector: "financial/banking", State: board.StateUp},
		board.Target{ID: "2", Name: "United", Host: "united.com", Sector: "airline", State: board.StateDown},
		board.Target{ID: "3", Name: "Cloudflare", Host: "cloudflare.com", Sector: "cloud", State: board.StateBlocked},
	)
}

func newServer(t *testing.T, token string, m *board.Memory) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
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

// countingStateSource distinguishes the narrow StateSource read from the full
// board snapshot, so the event stream test can pin which one it used.
type countingStateSource struct {
	inner      *board.Memory
	snapshots  atomic.Int64
	stateCalls atomic.Int64
}

func (s *countingStateSource) Snapshot(ctx context.Context) ([]board.Target, error) {
	s.snapshots.Add(1)
	return s.inner.Snapshot(ctx)
}

func (s *countingStateSource) StateSnapshot(ctx context.Context) ([]board.StateTarget, error) {
	s.stateCalls.Add(1)
	targets, err := s.inner.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]board.StateTarget, 0, len(targets))
	for _, t := range targets {
		out = append(out, board.StateTarget{
			ID: t.ID, Host: t.Host, Name: t.Name, State: t.State,
			Since: t.Since, LastUp: t.LastUp, Probed: t.Stage != "",
		})
	}
	return out, nil
}

type fakeHistory struct {
	rows []store.ProbeRow
	err  error
}

func (f *fakeHistory) RecentProbes(context.Context, string, string, int) ([]store.ProbeRow, error) {
	return f.rows, f.err
}

type fakeSeries struct {
	points       []store.Rollup
	byResolution map[string][]store.Rollup
	err          error
}

func (f *fakeSeries) Series(_ context.Context, _, _, resolution string, _, _ time.Time) ([]store.Rollup, error) {
	if f.err != nil {
		return nil, f.err
	}
	if points, ok := f.byResolution[resolution]; ok {
		return points, nil
	}
	return f.points, nil
}

// countingSeries records how many series reads a page makes, so a per-day
// loop cannot hide behind a rendered strip.
type countingSeries struct {
	byResolution map[string][]store.Rollup
	err          error
	mu           sync.Mutex
	calls        map[string]int
}

func (f *countingSeries) Series(_ context.Context, _, _, resolution string, _, _ time.Time) ([]store.Rollup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[resolution]++
	if f.err != nil {
		return nil, f.err
	}
	return f.byResolution[resolution], nil
}

type fakeChanges struct {
	changes []store.StateChange
	err     error
}

func (f *fakeChanges) StateChanges(context.Context, string, string, int) ([]store.StateChange, error) {
	return f.changes, f.err
}

func newServerWithDetails(t *testing.T, token string, m *board.Memory, changes web.StateChanges) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Changes:   changes,
		Vantage:   "local",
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

func newServerWithSeries(t *testing.T, token string, m *board.Memory, series web.Series) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Series:    series,
		Vantage:   "local",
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

func newServerWithHistory(t *testing.T, token string, m *board.Memory, history web.History) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		History:   history,
		Vantage:   "local",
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

func TestTargetDetailShowsMetadata(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com", Class: "service",
		Sector: "airline", Country: "US", State: board.StateDown,
		Port: 443, Probe: "tls", Tier: 2, IntervalS: 300,
		ASN: 0, Prefix: "", CDN: "", Measurability: "ok",
	})

	ts := newServerWithDetails(t, testToken, m, &fakeChanges{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="target-meta"`) {
		t.Fatalf("metadata block missing:\n%s", page)
	}
	for _, want := range []string{
		">Class<", ">service<", ">Probe<", ">tls<", ">Port<", ">443<",
		">Tier<", ">2<", ">Interval<", ">300s<",
		">ASN<", ">not learned yet<", ">Measurability<", ">ok<",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("metadata missing %q", want)
		}
	}
}

func TestTargetDetailShowsASLabels(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com", Class: "service",
		Sector: "airline", Country: "US", State: board.StateDown,
		Port: 443, Probe: "tls", Tier: 2, IntervalS: 300,
		ASN: 13335, Prefix: "203.0.113.0/24", CDN: "cloudflare",
		ASCountry: "US", ASName: "CLOUDFLARENET, US",
		IXNames: "AMS-IX, DE-CIX Frankfurt", Measurability: "ok",
	})

	ts := newServerWithDetails(t, testToken, m, &fakeChanges{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	for _, want := range []string{
		">ASN<", ">AS13335<",
		">AS name<", ">CLOUDFLARENET, US<",
		">AS country<", ">US<",
		">Internet exchanges<", ">AMS-IX, DE-CIX Frankfurt<",
		">Prefix<", ">203.0.113.0/24<",
		">CDN<", ">cloudflare<",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("AS labels missing %q", want)
		}
	}
}

func TestTargetDetailShowsCertificateObservation(t *testing.T) {
	t.Parallel()

	expiry := time.Date(2027, 1, 16, 12, 0, 0, 0, time.UTC)
	m := board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com", Class: "service",
		Sector: "airline", Country: "US", State: board.StateUp,
		Port: 443, Probe: "tls", Tier: 2, IntervalS: 300,
		CertIssuer: "CN=R11,O=Let's Encrypt,C=US", CertNotAfter: expiry,
		CertPinned: true, CertChainLen: 2, CertIntermediateSPKI: "aabbccddeeff001122",
		CertLeafFingerprint: "00112233445566778899aabbccddeeff",
	})

	ts := newServerWithDetails(t, testToken, m, &fakeChanges{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	for _, want := range []string{
		">Certificate issuer<", "CN=R11,O=Let&#39;s Encrypt,C=US",
		">Certificate expires<", "2027-01-16",
		">Certificate pin<", ">issuer learned<",
		">Certificate chain<", "2 certificate(s)", "intermediate aabbccddeeff0011",
		">Leaf certificate<", "sha256 0011223344556677",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("certificate row missing %q", want)
		}
	}
}

func TestTargetDetailCertificateRowsWithoutTLS(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com", Class: "service",
		State: board.StateUp, Port: 443, Probe: "http", Tier: 2, IntervalS: 300,
	})

	ts := newServerWithDetails(t, testToken, m, &fakeChanges{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if got := strings.Count(page, "not a TLS probe"); got != 2 {
		t.Fatalf("non-TLS rows = %d, want both certificate rows stated as absent", got)
	}
	// The pin row is its own claim: a non-TLS target has no issuer baseline.
	if !strings.Contains(page, ">Certificate pin<") || !strings.Contains(page, ">not learned yet<") {
		t.Error("the pin row did not state that no baseline exists")
	}
}

func TestTargetDetailShowsStateChanges(t *testing.T) {
	t.Parallel()

	changes := &fakeChanges{changes: []store.StateChange{
		{
			TS:   time.Date(2026, 11, 17, 12, 1, 0, 0, time.UTC),
			From: state.Up, To: state.Down, Reason: "certificate expired",
		},
		{
			TS:   time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC),
			From: state.Down, To: state.Up, Reason: "semantic ok",
		},
	}}

	ts := newServerWithDetails(t, testToken, fixture(), changes)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if got := strings.Count(page, `data-testid="change-row"`); got != 2 {
		t.Fatalf("change rows = %d, want 2", got)
	}
	for _, want := range []string{"certificate expired", "semantic ok", "Down", "Up"} {
		if !strings.Contains(page, want) {
			t.Errorf("state changes missing %q", want)
		}
	}
	if strings.Contains(page, `data-testid="no-changes"`) {
		t.Error("empty state rendered with changes present")
	}
}

func TestTargetDetailStateChangesEmptyAndUnavailable(t *testing.T) {
	t.Parallel()

	ts := newServerWithDetails(t, testToken, fixture(), &fakeChanges{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="no-changes"`) {
		t.Fatal("empty state history did not say so")
	}

	ts2 := newServerWithDetails(t, testToken, fixture(), &fakeChanges{err: errors.New("db down")})
	client2, _ := newClient(t)
	login(t, ts2, client2, testToken)

	resp, err = client2.Get(ts2.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a history failure should not take the page down: %d", resp.StatusCode)
	}
	if !strings.Contains(page, "temporarily unavailable") {
		t.Error("state history failure was not reported")
	}
}

func TestTargetDetailShowsThe24HourStrip(t *testing.T) {
	t.Parallel()

	series := &fakeSeries{points: []store.Rollup{
		{
			Bucket: time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC),
			N:      12, Up: 12, Ewma50MS: 42,
		},
		{
			Bucket: time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC),
			N:      12, Up: 3, Degraded: 1, Down: 8, Ewma50MS: 900,
		},
	}}

	ts := newServerWithSeries(t, testToken, fixture(), series)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="target-strip"`) {
		t.Fatalf("strip missing:\n%s", page)
	}
	if got := strings.Count(page, `class="cell`); got != 2 {
		t.Fatalf("cells = %d, want 2", got)
	}
	for _, want := range []string{
		"10:00 UTC: 12/12 healthy, EWMA 42 ms",
		"11:00 UTC: 4/12 healthy, EWMA 900 ms",
		"strip-down",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("strip missing %q", want)
		}
	}
	if strings.Contains(page, `data-testid="no-strip"`) {
		t.Error("empty state rendered with data present")
	}
}

func TestTargetDetailStripEmptyAndUnavailable(t *testing.T) {
	t.Parallel()

	ts := newServerWithSeries(t, testToken, fixture(), &fakeSeries{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="no-strip"`) {
		t.Fatal("empty series did not say so")
	}

	ts2 := newServerWithSeries(t, testToken, fixture(), &fakeSeries{err: errors.New("db down")})
	client2, _ := newClient(t)
	login(t, ts2, client2, testToken)

	resp, err = client2.Get(ts2.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a series failure should not take the page down: %d", resp.StatusCode)
	}
	if !strings.Contains(page, "temporarily unavailable") {
		t.Error("series failure was not reported")
	}
}

func TestTargetDetailShowsHistoricalUptime(t *testing.T) {
	t.Parallel()

	series := &fakeSeries{byResolution: map[string][]store.Rollup{
		"1h": {{
			Bucket: time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC),
			N:      18, Up: 8, Degraded: 1, Down: 1, Unknown: 5, Blocked: 3,
		}},
		"1d": {{
			Bucket: time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC),
			N:      10, Up: 1, Down: 1, Unknown: 8,
		}},
	}}

	ts := newServerWithSeries(t, testToken, fixture(), series)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="target-uptime"`) {
		t.Fatalf("uptime table missing:\n%s", page)
	}
	if got := strings.Count(page, `data-uptime="90.0%"`); got != 2 {
		t.Errorf("24h/7d uptime rows = %d, want 2", got)
	}
	for _, want := range []string{
		`data-window="24h" data-uptime="90.0%"`,
		`data-window="7d" data-uptime="90.0%"`,
		`data-window="30d" data-uptime="50.0%"`,
		"Missing buckets, unknown observations, and",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("uptime missing %q", want)
		}
	}
}

func TestTargetDetailUptimeWithoutJudgedObservations(t *testing.T) {
	t.Parallel()

	series := &fakeSeries{points: []store.Rollup{{
		Bucket: time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC),
		N:      10, Unknown: 5, Blocked: 5,
	}}}

	ts := newServerWithSeries(t, testToken, fixture(), series)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if got := strings.Count(page, "no judged observations"); got != 3 {
		t.Errorf("empty uptime rows = %d, want 3", got)
	}
	if strings.Contains(page, `data-uptime=`) {
		t.Error("a window with only unknown/blocked observations invented an uptime")
	}
}

func TestTargetDetailDailyUptimeStrip(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	upDay := end.AddDate(0, 0, -1)
	downDay := end.AddDate(0, 0, -2)
	halfDay := end.AddDate(0, 0, -3)
	excludedDay := end.AddDate(0, 0, -4)

	series := &countingSeries{byResolution: map[string][]store.Rollup{
		"1h": {{
			Bucket: now.Add(-2 * time.Hour),
			N:      18, Up: 8, Degraded: 1, Down: 1, Unknown: 5, Blocked: 3,
		}},
		"1d": {
			{Bucket: upDay, N: 4, Up: 4},
			{Bucket: downDay, N: 3, Up: 1, Down: 2},
			{Bucket: halfDay, N: 2, Up: 1, Down: 1},
			{Bucket: excludedDay, N: 6, Unknown: 4, Blocked: 2},
		},
	}}

	ts := newServerWithSeries(t, testToken, fixture(), series)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	if got := strings.Count(page, `data-testid="uptime-day"`); got != 30 {
		t.Fatalf("uptime day cells = %d, want 30\n%s", got, page)
	}
	// 24h and 7d still use the hourly point: (8+1)/(8+1+1) = 90%. The 30-day
	// percentage sums the daily points the same way: healthy 4+1+1 = 6 of
	// judged 4+3+2 = 9, which is 66.7%. The excluded day adds nothing.
	for _, want := range []string{
		`data-window="24h" data-uptime="90.0%"`,
		`data-window="7d" data-uptime="90.0%"`,
		`data-window="30d" data-uptime="66.7%"`,
		`data-testid="uptime-days"`,
		`aria-label="Daily uptime for the last 30 UTC days"`,
		upDay.Format("2006-01-02") + " UTC, up, 100.0%",
		downDay.Format("2006-01-02") + " UTC, down, 33.3%",
		halfDay.Format("2006-01-02") + " UTC, degraded, 50.0%",
		excludedDay.Format("2006-01-02") + " UTC, no data",
		"fewer than half",
		"never shown as up",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("strip missing %q", want)
		}
	}
	if strings.Contains(page, `uptime-day" style`) || strings.Contains(page, `uptime-days" style`) {
		t.Error("the strip used an inline style")
	}
	series.mu.Lock()
	dayCalls := series.calls["1d"]
	series.mu.Unlock()
	if dayCalls != 1 {
		t.Fatalf("daily series reads = %d, want 1 for the whole 30-day window", dayCalls)
	}

	empty := newServerWithSeries(t, testToken, fixture(), &fakeSeries{})
	emptyClient, _ := newClient(t)
	login(t, empty, emptyClient, testToken)
	resp, err = emptyClient.Get(empty.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if got := strings.Count(page, `data-state="nodata"`); got != 30 {
		t.Fatalf("empty rollups produced %d no-data cells, want 30", got)
	}
	if strings.Contains(page, `data-state="up"`) {
		t.Error("a day with no rollup was shown as up")
	}

	failed := newServerWithSeries(t, testToken, fixture(), &fakeSeries{err: errors.New("db down")})
	failedClient, _ := newClient(t)
	login(t, failed, failedClient, testToken)
	resp, err = failedClient.Get(failed.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if strings.Contains(page, `data-testid="uptime-days"`) {
		t.Error("a failed daily read still rendered the strip")
	}
}

func TestTargetDetailShowsProbeHistory(t *testing.T) {
	t.Parallel()

	history := &fakeHistory{rows: []store.ProbeRow{
		{
			TS: time.Date(2026, 11, 17, 12, 1, 0, 0, time.UTC), State: state.Down,
			Stage: "tls", ErrorClass: "tls_cert_expired", LatencyMS: 41,
			Confidence: "high", Detail: "certificate expired",
		},
		{
			TS: time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC), State: state.Up,
			Stage: "http", HTTPStatus: 200, LatencyMS: 80, Confidence: "high",
		},
	}}

	ts := newServerWithHistory(t, testToken, fixture(), history)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if strings.Count(page, `data-testid="probe-row"`) != 2 {
		t.Fatalf("probe rows missing:\n%s", page)
	}
	for _, want := range []string{"tls_cert_expired", "41 ms", "certificate expired", "12:01:00"} {
		if !strings.Contains(page, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(page, `data-testid="no-probes"`) {
		t.Error("empty-state shown with rows present")
	}
}

func TestTargetDetailWithEmptyHistory(t *testing.T) {
	t.Parallel()

	ts := newServerWithHistory(t, testToken, fixture(), &fakeHistory{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="no-probes"`) {
		t.Fatalf("empty history should say so explicitly:\n%s", page)
	}
	if strings.Contains(page, `data-testid="probe-row"`) {
		t.Error("rows rendered for an empty history")
	}
}

func TestTargetDetailWithoutHistoryConfiguration(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="no-history"`) {
		t.Fatal("a missing history source must be stated, not implied")
	}
}

func newClient(t *testing.T) (*http.Client, *cookiejar.Jar) {
	t.Helper()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, Timeout: 10 * time.Second}, jar
}

func noRedirectClient(jar *cookiejar.Jar) *http.Client {
	return &http.Client{
		Jar:     jar,
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

var csrfRE = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func csrfFrom(t *testing.T, body string) string {
	t.Helper()
	m := csrfRE.FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("no csrf token in page")
	}
	return m[1]
}

func body(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func login(t *testing.T, ts *httptest.Server, client *http.Client, token string) {
	t.Helper()

	resp, err := client.Get(ts.URL + "/login") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	csrf := csrfFrom(t, page)

	resp, err = client.PostForm(ts.URL+"/login", url.Values{"token": {token}, "csrf": {csrf}}) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)
	// The client follows the 303 to "/", so success looks like a 200 board.
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path != "/" {
		t.Fatalf("login ended at %s with status %d, want the board (200)", resp.Request.URL.Path, resp.StatusCode)
	}
}

func TestRobotsDisallowsEverything(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())

	resp, err := http.Get(ts.URL + "/robots.txt") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !strings.Contains(page, "Disallow: /") {
		t.Fatalf("robots.txt does not disallow crawling: %q", page)
	}
}

func TestBoardRequiresLogin(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	_, jar := newClient(t)
	client := noRedirectClient(jar)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 with the login form", resp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="login-token"`) {
		t.Fatalf("front page did not draw the token field:\n%s", page)
	}
	if !strings.Contains(page, `data-testid="login-token-value">`+testToken+`<`) {
		t.Fatalf("front page did not show the token value:\n%s", page)
	}
	if !strings.Contains(page, `name="next" value="/"`) {
		t.Fatalf("login form did not return to the board:\n%s", page)
	}
}

func TestLoginRejectsMissingCSRF(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)

	resp, err := client.PostForm(ts.URL+"/login", url.Values{"token": {testToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
}

func TestLoginRejectsWrongToken(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, jar := newClient(t)

	resp, err := client.Get(ts.URL + "/login") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	csrf := csrfFrom(t, body(t, resp))

	resp, err = client.PostForm(ts.URL+"/login", url.Values{"token": {"wrong-token-000000"}, "csrf": {csrf}}) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	if !strings.Contains(page, "not correct") {
		t.Fatalf("no error message in page")
	}

	u, _ := url.Parse(ts.URL)
	for _, c := range jar.Cookies(u) {
		if c.Name == "nw_session" {
			t.Fatal("a session cookie was issued for a wrong token")
		}
	}
}

func TestBoardTileBadgeShowsTheStage(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{
			ID: "1", Name: "Chase", Host: "chase.com", State: board.StateDown,
			Stage: "tls", ErrorClass: "tls_cert_expired", LastUp: time.Now().Add(-time.Hour),
		},
		board.Target{
			ID: "2", Name: "United", Host: "united.com", State: board.StateBlocked,
			Stage: "http", HTTPStatus: 403,
		},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if got := strings.Count(page, `data-testid="tile-badge"`); got != 2 {
		t.Fatalf("badges = %d, want 2", got)
	}
	for _, want := range []string{">TLS<", `title="tls_cert_expired"`, ">403<", `title="HTTP 403"`} {
		if !strings.Contains(page, want) {
			t.Errorf("board missing badge %q", want)
		}
	}
}

func TestBoardQuarantinesNeverUpTargets(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	m := board.NewMemory(
		board.Target{
			ID: "1", Name: "Failing", Host: "failing.example", State: board.StateDown,
			Stage: "http", ErrorClass: "http_timeout",
		},
		board.Target{
			ID: "2", Name: "Recovered", Host: "recovered.example", State: board.StateDown,
			Stage: "http", ErrorClass: "http_timeout", LastUp: now.Add(-time.Hour),
		},
		board.Target{
			ID: "3", Name: "Fresh", Host: "fresh.example", State: board.StateUnknown,
		},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	for _, want := range []string{
		`data-testid="count-quarantined"`,
		`data-testid="count-down"`,
		`data-testid="tile-badge"`,
		`>NEVER UP<`,
		`data-target="failing.example"`,
		`data-quarantine="true"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("board missing %q", want)
		}
	}
	if got := countChip(page, "down"); got != 1 {
		t.Errorf("down count = %d, want only the recovered target", got)
	}
	if got := countChip(page, "quarantined"); got != 1 {
		t.Errorf("quarantined count = %d, want 1", got)
	}
	if got := strings.Count(page, `data-quarantine="true"`); got != 1 {
		t.Errorf("quarantine markers = %d, want 1", got)
	}
	if strings.Contains(page, `data-target="recovered.example" data-quarantine`) {
		t.Error("a target with an up observation was quarantined")
	}
}

func countChip(page, state string) int {
	re := regexp.MustCompile(`(?s)data-testid="count-` + state + `".*?<b>(\d+)</b>`)
	m := re.FindStringSubmatch(page)
	if len(m) != 2 {
		return -1
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return -1
	}
	return n
}

func TestBoardFocusHidesHealthyTargets(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board?focus=problems") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if strings.Contains(page, `data-target="chase.com"`) {
		t.Error("healthy target survived focus mode")
	}
	if !strings.Contains(page, `data-target="united.com"`) {
		t.Error("down target was hidden by focus mode")
	}
	// The summary still describes the whole fleet.
	if !strings.Contains(page, `data-testid="count-up"`) {
		t.Error("counts stopped describing the whole fleet")
	}
	if !strings.Contains(page, "Show all") {
		t.Error("focus toggle did not offer the way back")
	}
}

func TestBoardFocusWithNothingToShow(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", State: board.StateUp},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/?focus=problems") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, "No target is down or degraded.") {
		t.Fatal("focus mode with nothing to show did not say so")
	}
}

type fakeFeedHealth struct {
	states    []store.FeedState
	events    []store.ExternalEvent
	statesErr error
	eventsErr error
}

func (f *fakeFeedHealth) FeedStates(context.Context) ([]store.FeedState, error) {
	return f.states, f.statesErr
}

func (f *fakeFeedHealth) ExternalEvents(context.Context, int) ([]store.ExternalEvent, error) {
	return f.events, f.eventsErr
}

func newServerWithFeeds(t *testing.T, token string, m *board.Memory, feeds web.FeedHealth) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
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

func TestFeedsPageLogsDistinctProviderFailures(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		event string
		feeds *fakeFeedHealth
	}{
		{"states", "feed_states_failed", &fakeFeedHealth{statesErr: errors.New("boom")}},
		{"events", "feed_events_failed", &fakeFeedHealth{eventsErr: errors.New("boom")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var logs strings.Builder
			m := fixture()
			h, err := web.New(web.Deps{
				Logger:    slog.New(slog.NewJSONHandler(&logs, nil)),
				Source:    m,
				Watcher:   m,
				Feeds:     tc.feeds,
				Token:     testToken,
				Version:   "test",
				StartedAt: time.Now(),
			})
			if err != nil {
				t.Fatalf("web.New: %v", err)
			}
			ts := httptest.NewServer(h)
			t.Cleanup(ts.Close)
			client, _ := newClient(t)
			login(t, ts, client, testToken)

			resp, err := client.Get(ts.URL + "/feeds") //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			_ = body(t, resp)
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503", resp.StatusCode)
			}
			if !strings.Contains(logs.String(), `"event":"`+tc.event+`"`) {
				t.Fatalf("alerting event %q missing from logs: %s", tc.event, logs.String())
			}
		})
	}
}

func TestFeedsPageLabelsEvidenceKinds(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	feeds := &fakeFeedHealth{
		states: []store.FeedState{{Feed: "statuspage", LastOKAt: now}},
		events: []store.ExternalEvent{
			{
				Feed: "statuspage", ExternalID: "status.twilio.com:inc-1", Kind: "statuspage",
				Severity: 0.8, StartedAt: now, ObservedAt: now,
			},
			{
				Feed: "ris-live", ExternalID: "ris:7018:1:W:0", Kind: "bgp_withdrawal",
				Severity: 1, ASN: 7018, StartedAt: now, ObservedAt: now,
			},
		},
	}

	ts := newServerWithFeeds(t, testToken, fixture(), feeds)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/feeds") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	for _, want := range []string{
		"provider-reported",
		"IP-routing corroboration",
		`data-testid="event-row"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("feeds page missing %q", want)
		}
	}
}

func TestBoardShowsFeedHealthAndStaleness(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	feeds := &fakeFeedHealth{states: []store.FeedState{
		{Feed: "ioda", LastOKAt: now.Add(-2 * time.Minute)},
		{Feed: "radar", LastOKAt: now.Add(-3 * time.Hour), LastErr: "503 from upstream", ConsecutiveFailures: 2},
		{Feed: "statuspage"},
	}}

	ts := newServerWithFeeds(t, testToken, fixture(), feeds)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="feed-health"`) {
		t.Fatalf("feed strip missing:\n%s", page)
	}
	for _, want := range []string{
		`data-feed="ioda" data-status="ok"`,
		`data-feed="radar" data-status="stale"`,
		`data-feed="statuspage" data-status="never"`,
		`data-testid="feed-warning"`,
		"corroboration may be missing",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("feed strip missing %q", want)
		}
	}
}

func TestBoardFeedHealthStatesAreExplicit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		feeds web.FeedHealth
		want  string
	}{
		{"unconfigured", nil, "not configured"},
		{"empty", &fakeFeedHealth{}, "No external feeds are enabled"},
		{"failed", &fakeFeedHealth{statesErr: errors.New("db down")}, "temporarily unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ts := newServerWithFeeds(t, testToken, fixture(), tc.feeds)
			client, _ := newClient(t)
			login(t, ts, client, testToken)

			resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			page := body(t, resp)
			if !strings.Contains(page, `data-testid="feed-note"`) || !strings.Contains(page, tc.want) {
				t.Fatalf("feed note missing %q:\n%s", tc.want, page)
			}
			if strings.Contains(page, `data-testid="feed-warning"`) {
				t.Error("a note-only state rendered a stale-feed warning")
			}
		})
	}
}

func TestBoardGroupHeaderShowsSectorHealth(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	m := board.NewMemory(
		board.Target{ID: "a", Name: "A Up", Host: "a.example", Sector: "airline", State: board.StateUp},
		board.Target{ID: "b", Name: "B Reach", Host: "b.example", Sector: "airline", State: board.StateUpReachability},
		board.Target{ID: "c", Name: "C Slow", Host: "c.example", Sector: "airline", State: board.StateDegraded},
		board.Target{ID: "d", Name: "D Down", Host: "d.example", Sector: "airline", State: board.StateDown, Stage: "http", LastUp: now},
		board.Target{ID: "e", Name: "E Never", Host: "e.example", Sector: "airline", State: board.StateDown, Stage: "http"},
		board.Target{ID: "f", Name: "F Wall", Host: "f.example", Sector: "airline", State: board.StateBlocked},
		board.Target{ID: "g", Name: "G New", Host: "g.example", Sector: "dns", State: board.StateUnknown},
		board.Target{ID: "h", Name: "H Blind", Host: "h.example", Sector: "cloud", State: board.StateBlocked, Measurability: "unmeasurable"},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	// 3 healthy of 4 judged is 75%. The never-up target is not a fifth down,
	// and the blocked target stays out of the percentage.
	airline := sectionAfter(page, `data-sector="airline"`)
	for _, want := range []string{
		`data-testid="sector-health" title="Share of judged targets that are up or degraded. Down counts against it. Blocked, unknown, unmeasurable, and never-up targets are excluded." data-health="75.0%"`,
		`data-testid="sector-down">1 down`,
		`data-testid="sector-blocked">1 blocked`,
	} {
		if !strings.Contains(airline, want) {
			t.Errorf("airline header missing %q\n%s", want, airline)
		}
	}
	if strings.Contains(airline, ">2 down<") {
		t.Error("the never-up target was counted as down")
	}

	dns := sectionAfter(page, `data-sector="dns"`)
	if strings.Contains(dns, `data-testid="sector-health"`) || strings.Contains(dns, `data-health=`) {
		t.Errorf("a group with no judged targets invented a percentage:\n%s", dns)
	}

	quiet := sectionAfter(page, `data-sector="unmeasurable"`)
	if strings.Contains(quiet, `data-testid="sector-health"`) {
		t.Errorf("the unmeasurable group invented a percentage:\n%s", quiet)
	}
	if !strings.Contains(quiet, `data-testid="sector-blocked">1 blocked`) {
		t.Errorf("unmeasurable group missing its blocked count:\n%s", quiet)
	}

	row := sectionAfter(page, `data-atlas-sector="airline"`)
	if !strings.Contains(row, `data-testid="group-health" data-health="75.0%"`) ||
		!strings.Contains(row, `data-testid="group-down">1<`) ||
		!strings.Contains(row, `data-testid="group-blocked">1<`) {
		t.Errorf("atlas group row missing the health columns:\n%s", row)
	}

	resp, err = client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	legacy := body(t, resp)
	if !strings.Contains(sectionAfter(legacy, `data-sector="airline"`), `data-health="75.0%"`) {
		t.Fatal("the legacy board header omitted the sector health")
	}
}

// sectionAfter returns the page from marker up to the next element that
// repeats the marker's attribute name, so one group's header can be checked
// without the next group's numbers.
func sectionAfter(page, marker string) string {
	start := strings.Index(page, marker)
	if start < 0 {
		return ""
	}
	attr := marker[:strings.Index(marker, "=")]
	rest := page[start+len(marker):]
	next := strings.Index(rest, attr+"=")
	if next < 0 {
		return page[start:]
	}
	return page[start : start+len(marker)+next]
}

func TestBoardHealthySectorsStartCollapsed(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	// The airline sector holds a DOWN tile, so it is expanded; the all-up
	// financial sector is collapsed.
	if !strings.Contains(page, `data-sector="airline" open`) {
		t.Fatalf("problem sector is collapsed:\n%s", page)
	}
	if strings.Contains(page, `data-sector="financial/banking" open`) {
		t.Fatal("healthy sector started expanded")
	}
}

func TestGeneratedTargetIcons(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/icon/1.svg") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "image/svg+xml") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "private") {
		t.Fatalf("Cache-Control = %q", cc)
	}
	for _, want := range []string{"<svg", `aria-label="Chase"`, ">C<", "hsl("} {
		if !strings.Contains(page, want) {
			t.Errorf("icon missing %q:\n%s", want, page)
		}
	}

	// Two targets must not get the same colour by accident of sharing a host
	// prefix; the hue is derived from the host, so distinct hosts differ.
	resp2, err := client.Get(ts.URL + "/icon/2.svg") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	second := body(t, resp2)
	if page == second {
		t.Error("two targets rendered identical icons")
	}
}

func TestIconRejectsMissingTargetsAndBadPaths(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	for _, path := range []string{"/icon/nope.svg", "/icon/1.png", "/icon/.svg"} {
		resp, err := client.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		_ = body(t, resp)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, resp.StatusCode)
		}
	}
}

func TestIconRequiresSession(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	_, jar := newClient(t)
	client := noRedirectClient(jar)

	resp, err := client.Get(ts.URL + "/icon/1.svg") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want a redirect to login", resp.StatusCode)
	}
}

func TestBoardTilesUseGeneratedIcons(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `class="favicon"`) {
		t.Fatalf("tiles have no icon element:\n%s", page)
	}
	if !strings.Contains(page, `src="/icon/1.svg"`) {
		t.Error("tile icon does not point at the generated endpoint")
	}
}

func TestBoardGroupsBySector(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if got := strings.Count(page, `data-testid="sector"`); got != 3 {
		t.Fatalf("sectors = %d, want 3", got)
	}
	for _, want := range []string{
		`data-sector="airline"`, `data-sector="cloud"`, `data-sector="financial/banking"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("board missing sector %q", want)
		}
	}

	// The sector with the worst state comes first: airline holds a DOWN tile.
	airline := strings.Index(page, `data-sector="airline"`)
	cloud := strings.Index(page, `data-sector="cloud"`)
	banking := strings.Index(page, `data-sector="financial/banking"`)
	if airline < 0 || cloud < 0 || banking < 0 || airline > cloud || cloud > banking {
		t.Fatalf("sector order = airline:%d cloud:%d banking:%d, want worst-first", airline, cloud, banking)
	}
}

func TestBoardPutsUnsectoredTargetsInOther(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Loose", Host: "loose.example", State: board.StateUp},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-sector="other"`) {
		t.Fatalf("unsectored target was not grouped under other:\n%s", page)
	}
	if !strings.Contains(page, ">Other<") {
		t.Error("group label is not human-readable")
	}
}

func TestBoardGroupingToggle(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{
			ID: "1", Name: "Chase", Host: "chase.com", Sector: "financial/banking",
			State: board.StateUp, CDN: "akamai", ASN: 20940, Country: "US", Stage: "tls",
		},
		board.Target{
			ID: "2", Name: "United", Host: "united.com", Sector: "airline",
			State: board.StateDown, CDN: "akamai", ASN: 20940, Country: "US", Stage: "dns",
		},
		board.Target{
			ID: "3", Name: "Cloudflare", Host: "cloudflare.com", Sector: "cloud",
			State: board.StateUp, CDN: "cloudflare", ASN: 13335, Country: "DE",
		},
		// Shares every other lens with target 1 so only the region lens
		// introduces a fourth, explicitly unknown bucket.
		board.Target{
			ID: "4", Name: "Unplaced", Host: "unplaced.example", Sector: "financial/banking",
			State: board.StateUp, CDN: "akamai", ASN: 20940, Stage: "dns",
		},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	get := func(path string) string {
		t.Helper()
		resp, err := client.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		return body(t, resp)
	}

	// The toggle is always present, and sector is the default lens.
	page := get("/board")
	if !strings.Contains(page, `data-testid="group-toggle"`) {
		t.Fatalf("grouping toggle missing:\n%s", page)
	}
	for _, want := range []string{
		`data-group="sector"`, `data-group="state"`, `data-group="cdn"`,
		`data-group="asn"`, `data-group="country"`, `data-group="region"`,
		`data-group="stage"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("toggle missing %q", want)
		}
	}
	if !strings.Contains(page, `class="group-link active" href="/?group=sector"`) {
		t.Error("sector is not marked as the active default")
	}

	// Grouping by CDN merges the two Akamai targets into one bucket and keeps
	// the Cloudflare one separate.
	page = get("/board?group=cdn")
	if got := strings.Count(page, `data-testid="sector"`); got != 2 {
		t.Fatalf("cdn groups = %d, want 2", got)
	}
	if !strings.Contains(page, `data-sector="akamai"`) || !strings.Contains(page, `data-sector="cloudflare"`) {
		t.Error("cdn groups missing their buckets")
	}
	if !strings.Contains(page, `class="group-link active" href="/?group=cdn"`) {
		t.Error("cdn is not marked active after switching")
	}

	// ASN buckets are labelled with their number.
	page = get("/board?group=asn")
	if !strings.Contains(page, `data-sector="20940"`) || !strings.Contains(page, ">AS20940<") {
		t.Error("ASN group missing its number or label")
	}

	// Country and stage buckets are explicit about a missing value instead of
	// folding it into a real one.
	page = get("/board?group=country")
	if !strings.Contains(page, `data-sector="DE"`) {
		t.Error("country group missing DE")
	}
	page = get("/board?group=stage")
	if !strings.Contains(page, `data-sector="dns"`) {
		t.Error("stage group missing dns")
	}
	if !strings.Contains(page, "No stage recorded") {
		t.Error("a target with no stage was not given an explicit bucket")
	}

	// Region grouping derives a continent from the existing country code. The
	// two US targets and the German one must land in separate buckets, and a
	// target with no country gets an explicit unknown bucket.
	page = get("/board?group=region")
	if !strings.Contains(page, `data-sector="north-america"`) || !strings.Contains(page, ">North America<") {
		t.Error("region group missing North America")
	}
	if !strings.Contains(page, `data-sector="europe"`) {
		t.Error("region group missing Europe")
	}
	if !strings.Contains(page, `data-sector="unknown"`) || !strings.Contains(page, "Region unknown") {
		t.Error("a target with no country was not given an explicit region bucket")
	}

	// State grouping uses the state text as its label.
	page = get("/board?group=state")
	if !strings.Contains(page, `data-sector="down"`) || !strings.Contains(page, ">Down<") {
		t.Error("state group missing its bucket or label")
	}
}

func TestBoardGroupingFallsBackOnATypo(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/?group=bogus") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	// A typo is not a client error: the board still renders, on the default.
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(page, `data-sector="airline"`) {
		t.Fatal("an unknown grouping did not fall back to sector")
	}
	if !strings.Contains(page, `class="group-link active" href="/?group=sector"`) {
		t.Error("fallback did not mark sector active")
	}
}

func TestBoardGroupingPreservesFocusMode(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board?group=cdn&focus=problems") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	// Switching lens must not silently drop focus mode.
	if !strings.Contains(page, `href="/?group=country&amp;focus=problems"`) {
		t.Fatalf("grouping link dropped focus mode:\n%s", page)
	}
	if !strings.Contains(page, `data-testid="focus-toggle"`) {
		t.Fatal("focus toggle missing")
	}
}

func TestWorldGroupsByCountry(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Country: "US", State: board.StateUp},
		board.Target{ID: "2", Name: "United", Host: "united.com", Country: "US", State: board.StateDown},
		board.Target{ID: "3", Name: "Deutsche", Host: "de.example", Country: "DE", State: board.StateUp},
		board.Target{ID: "4", Name: "NoGeo", Host: "nogeo.example", State: board.StateUp},
		board.Target{ID: "5", Name: "Dallas, TX hub — DFW airport", Host: "dfw.example", Country: "US", Sector: "us/hub", State: board.StateDown},
	)

	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/world") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := strings.Count(page, `data-testid="country"`); got != 2 {
		t.Fatalf("country tiles = %d, want 2 (a missing country is not a country)", got)
	}
	for _, want := range []string{
		`data-country="US"`, `data-country="DE"`,
		`href="/?group=country&amp;country=US"`,
		"Down</span>", // the US bucket's worst state is named on the tile
		// The flag is decorative; the code is the text that always renders.
		`data-testid="country-flag"`, `src="/flag/us.svg"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("world page missing %q", want)
		}
	}
	if !strings.Contains(page, `data-testid="world-unplaced"`) {
		t.Error("a target with no country was not counted as unplaced")
	}

	// The projection places the same aggregates; hub diamonds are label
	// anchors, not a claim that the endpoint is hosted in Dallas.
	if !strings.Contains(page, `data-testid="world-projection"`) {
		t.Fatal("geographic projection section missing")
	}
	if proj, grid := strings.Index(page, `data-testid="world-projection"`), strings.Index(page, `data-testid="world"`); proj < 0 || grid < 0 || proj >= grid {
		t.Errorf("projection must precede the country grid: projection=%d grid=%d", proj, grid)
	}
	if got := strings.Count(page, `data-testid="world-map-country"`); got != 2 {
		t.Errorf("country projection markers = %d, want 2", got)
	}
	for _, want := range []string{
		`/static/world-projection.svg`,
		`data-testid="world-map-country" data-country="US"`,
		`data-testid="world-map-country" data-country="DE"`,
		`data-testid="world-map-hub" data-hub="Dallas, TX"`,
		`left: 23.11%; top: 31.79%;`,
		"Approximate city-centre coordinate; endpoint hosting location is not measured.",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("world projection missing %q", want)
		}
	}
	for _, unwanted := range []string{"<script", `src="http`, `href="http`, "@import"} {
		if strings.Contains(strings.ToLower(page), unwanted) {
			t.Errorf("world page contains %q; the projection must stay same-origin and script-free", unwanted)
		}
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") ||
		!strings.Contains(csp, "style-src 'self' 'unsafe-inline'") || strings.Contains(csp, "script-src") {
		t.Errorf("world CSP = %q, want self-only defaults and the bounded inline-style exception", csp)
	}

	// Worst state first: the US bucket holds a DOWN target, so it precedes DE.
	us := strings.Index(page, `data-country="US"`)
	de := strings.Index(page, `data-country="DE"`)
	if us < 0 || de < 0 || us > de {
		t.Fatalf("country order = US:%d DE:%d, want worst-first", us, de)
	}
}

func TestWorldEmptyAndSessionProtected(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "NoGeo", Host: "nogeo.example", State: board.StateUp},
	)
	ts := newServer(t, testToken, m)

	_, jar := newClient(t)
	anon := noRedirectClient(jar)
	resp, err := anon.Get(ts.URL + "/world") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous status = %d, want a redirect to login", resp.StatusCode)
	}

	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err = client.Get(ts.URL + "/world") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="empty-world"`) {
		t.Fatalf("empty world did not say why:\n%s", page)
	}
	if strings.Contains(page, `data-testid="country"`) {
		t.Error("a target with no country rendered as a country tile")
	}
}

func TestBoardCountryFilter(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Country: "US", State: board.StateUp},
		board.Target{ID: "2", Name: "Deutsche", Host: "de.example", Country: "DE", State: board.StateUp},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	// Lowercase is normalised: a link that happens to be lowercase still works.
	resp, err := client.Get(ts.URL + "/board?country=us") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="country-filter"`) || !strings.Contains(page, ">US<") {
		t.Fatalf("filter chip missing:\n%s", page)
	}
	if !strings.Contains(page, `data-target="chase.com"`) {
		t.Error("the filtered-in target is missing")
	}
	if strings.Contains(page, `data-target="de.example"`) {
		t.Error("a target outside the country filter rendered")
	}
	if !strings.Contains(page, `data-testid="clear-country"`) {
		t.Error("the filter cannot be cleared")
	}

	// The clear link keeps the grouping lens and focus state.
	resp, err = client.Get(ts.URL + "/board?country=us&group=cdn&focus=problems") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if !strings.Contains(page, `href="/?group=cdn&amp;focus=problems"`) {
		t.Fatalf("clear link dropped the other view state:\n%s", page)
	}
}

func TestBoardCountryFilterWithNoMatches(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board?country=ZZ") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="empty-board"`) {
		t.Fatalf("an empty filter result did not explain itself:\n%s", page)
	}
	if !strings.Contains(page, `data-testid="country-filter"`) {
		t.Error("an empty result hid the active filter")
	}
}

func TestBoardRegionFilter(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Country: "US", State: board.StateUp},
		board.Target{ID: "2", Name: "Deutsche", Host: "de.example", Country: "DE", State: board.StateUp},
		board.Target{ID: "3", Name: "IDN", Host: "xn.example", Country: "XN", State: board.StateUp},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	// The compact URL form is normalised to the canonical continent name.
	resp, err := client.Get(ts.URL + "/board?region=north-america") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="region-filter"`) || !strings.Contains(page, ">North America<") {
		t.Fatalf("region filter chip missing:\n%s", page)
	}
	if !strings.Contains(page, `data-target="chase.com"`) {
		t.Error("the filtered-in target is missing")
	}
	if strings.Contains(page, `data-target="de.example"`) || strings.Contains(page, `data-target="xn.example"`) {
		t.Error("a target outside the region filter rendered")
	}
	if !strings.Contains(page, `data-testid="clear-region"`) {
		t.Error("the region filter cannot be cleared")
	}

	// Unknown is a filterable bucket, not a silent drop of unplaced targets.
	resp, err = client.Get(ts.URL + "/board?region=unknown") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if !strings.Contains(page, `data-target="xn.example"`) || strings.Contains(page, `data-target="chase.com"`) {
		t.Error("the unknown-region bucket was not filtered correctly")
	}

	// Clearing only the region keeps the grouping lens, focus mode and the
	// country filter intact.
	resp, err = client.Get(ts.URL + "/board?region=europe&group=cdn&focus=problems&country=DE") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if !strings.Contains(page, `href="/?group=cdn&amp;focus=problems&amp;country=DE"`) {
		t.Fatalf("clear-region link dropped the other view state:\n%s", page)
	}

	// An invalid region is ignored rather than becoming a different filter.
	resp, err = client.Get(ts.URL + "/board?region=mars") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if !strings.Contains(page, `data-target="chase.com"`) || strings.Contains(page, `data-testid="region-filter"`) {
		t.Error("an invalid region filter changed the board")
	}
}

func TestLoginAndBoardRender(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	if got := strings.Count(page, `data-testid="tile"`); got != 3 {
		t.Fatalf("tiles = %d, want 3", got)
	}
	for _, want := range []string{
		`data-target="chase.com"`, `data-state="up"`,
		`data-target="united.com"`, `data-state="down"`,
		`data-target="cloudflare.com"`, `data-state="blocked"`,
		`aria-label="United (united.com): Down`, // state is in the accessible name
		`data-testid="count-down"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("board missing %q", want)
		}
	}
	if strings.Contains(page, `data-testid="empty-board"`) {
		t.Error("empty state rendered with targets present")
	}

	// Failures cluster first: the board answers "what is down?", not "what is
	// alphabetical".
	down := strings.Index(page, `data-target="united.com"`)
	up := strings.Index(page, `data-target="chase.com"`)
	if down < 0 || up < 0 || down > up {
		t.Fatalf("failures are not clustered first (down=%d, up=%d)", down, up)
	}
}

func TestBoardEscapesTargetNames(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(board.Target{
		ID: "x", Name: `<script>alert(1)</script>`, Host: "evil.example", State: board.StateUp,
	})
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if strings.Contains(page, "<script>alert(1)</script>") {
		t.Fatal("target name was not HTML-escaped")
	}
	if !strings.Contains(page, "&lt;script&gt;") {
		t.Fatal("escaped name not present at all; is the tile rendered?")
	}
}

func TestTargetDetail(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !strings.Contains(page, "United") || !strings.Contains(page, `data-testid="target-state"`) {
		t.Fatal("detail page missing content")
	}

	resp, err = client.Get(ts.URL + "/targets/nope") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown target status = %d", resp.StatusCode)
	}
}

func TestStaticAssets(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())

	for path, wantType := range map[string]string{
		"/static/app.css":              "text/css",
		"/static/app.js":               "javascript",
		"/static/world-projection.svg": "image/svg+xml",
		"/static/us-projection.svg":    "image/svg+xml",
	} {
		resp, err := http.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		_ = body(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d", path, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, wantType) {
			t.Errorf("%s: Content-Type %q, want %s", path, ct, wantType)
		}
	}
}

func TestSSEStreamCap(t *testing.T) {
	t.Parallel()

	m := fixture()
	h, err := web.New(web.Deps{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:      m,
		Watcher:     m,
		StreamLimit: streamlimit.New(1, 1),
		Token:       testToken,
		Version:     "test",
		StartedAt:   time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	client, _ := newClient(t)
	login(t, ts, client, testToken)

	streamClient := &http.Client{Jar: client.Jar} // no timeout: the stream stays open

	first, err := streamClient.Get(ts.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Body.Close() }()
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first stream status = %d", first.StatusCode)
	}

	second, err := streamClient.Get(ts.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Body.Close() }()
	if second.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second stream status = %d, want 429 at the cap", second.StatusCode)
	}
}

func TestSSEDeliversStateDelta(t *testing.T) {
	t.Parallel()

	m := fixture()
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	streamClient := &http.Client{Jar: client.Jar} // no timeout: the stream stays open
	resp, err := streamClient.Get(ts.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q", ct)
	}

	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()

	waitForLine(t, lines, "retry:", 5*time.Second)

	m.Set("2", board.StateUp)

	waitForLine(t, lines, `"state":"up"`, 5*time.Second)
}

// TestSSEUsesStateSource pins the live-delta read. An agent batch wakes every
// connected stream, and before this path each one ran the full board query for
// the whole fleet. A narrow StateSource keeps that fan-out cheap.
func TestSSEUsesStateSource(t *testing.T) {
	t.Parallel()

	m := fixture()
	src := &countingStateSource{inner: m}
	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    src,
		Watcher:   m,
		Token:     testToken,
		Version:   "test",
		StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	client, _ := newClient(t)
	login(t, ts, client, testToken)
	// Login renders the Atlas and reads the full board once; measure only the
	// stream from here.
	src.snapshots.Store(0)
	src.stateCalls.Store(0)

	streamClient := &http.Client{Jar: client.Jar} // no timeout: the stream stays open
	resp, err := streamClient.Get(ts.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()

	waitForLine(t, lines, "retry:", 5*time.Second)
	m.Set("2", board.StateUp)
	// The fixture snapshot already contains an UP target, so match the delta on
	// the target that changed rather than the state alone.
	waitForLine(t, lines, `"target":"united.com","name":"United","state":"up"`, 5*time.Second)

	if got := src.snapshots.Load(); got != 0 {
		t.Errorf("event stream ran the full board snapshot %d times, want only the state read", got)
	}
	// One baseline at connect and one after the change.
	if got := src.stateCalls.Load(); got < 2 {
		t.Errorf("state reads = %d, want at least 2 (connect plus delta)", got)
	}
}

func newServerWithIncidentWatcher(t *testing.T, token string, m *board.Memory, incidents board.Watcher) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:          m,
		Watcher:         m,
		IncidentWatcher: incidents,
		Token:           token,
		Version:         "test",
		StartedAt:       time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestSSEDeliversIncidentEvents(t *testing.T) {
	t.Parallel()

	m := fixture()
	incidentChanges := board.NewBroadcast()
	ts := newServerWithIncidentWatcher(t, testToken, m, incidentChanges)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	streamClient := &http.Client{Jar: client.Jar} // no timeout: the stream stays open
	resp, err := streamClient.Get(ts.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()

	waitForLine(t, lines, "retry:", 5*time.Second)

	incidentChanges.Notify()

	waitForLine(t, lines, "event: incident", 5*time.Second)
	waitForLine(t, lines, `"updated_at"`, 5*time.Second)
}

func TestSSERequiresSession(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	_, jar := newClient(t)
	client := noRedirectClient(jar)

	resp, err := client.Get(ts.URL + "/events") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 to login", resp.StatusCode)
	}
}

func TestAuthDisabledOnLoopbackStyleConfig(t *testing.T) {
	t.Parallel()

	ts := newServer(t, "", fixture())

	resp, err := http.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="tile"`) {
		t.Fatal("board did not render with auth disabled")
	}
	if strings.Contains(page, `data-testid="logout"`) {
		t.Fatal("logout shown when auth is disabled")
	}
}

func TestLogoutClearsSession(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, jar := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	csrf := csrfFrom(t, body(t, resp))

	resp, err = client.PostForm(ts.URL+"/logout", url.Values{"csrf": {csrf}}) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)
	// The 303 to /login is followed, so success is ending on the login page.
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path != "/login" {
		t.Fatalf("logout ended at %s with status %d, want /login", resp.Request.URL.Path, resp.StatusCode)
	}

	noRedirect := noRedirectClient(jar)
	resp, err = noRedirect.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, `data-testid="login-token"`) {
		t.Fatalf("board after logout: status = %d, want the login form", resp.StatusCode)
	}
}

func waitForLine(t *testing.T, lines <-chan string, needle string, timeout time.Duration) {
	t.Helper()

	deadline := time.After(timeout)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("stream closed before %q", needle)
			}
			if strings.Contains(line, needle) {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q", needle)
		}
	}
}

type fakeIncidentHistory struct {
	items   []store.Incident
	attrs   []store.Attribution
	targets []string
	err     error
}

func (f *fakeIncidentHistory) Incidents(context.Context, bool, int) ([]store.Incident, error) {
	return f.items, f.err
}

func (f *fakeIncidentHistory) IncidentByID(_ context.Context, id string) (store.Incident, []store.Attribution, []string, error) {
	if f.err != nil {
		return store.Incident{}, nil, nil, f.err
	}
	for _, inc := range f.items {
		if inc.ID == id {
			return inc, f.attrs, f.targets, nil
		}
	}
	return store.Incident{}, nil, nil, sql.ErrNoRows
}

func newServerWithIncidents(t *testing.T, token string, m *board.Memory, history web.IncidentHistory) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Incidents: history,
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

func incidentsFixture() *fakeIncidentHistory {
	opened := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	return &fakeIncidentHistory{
		items: []store.Incident{
			{
				ID: "inc-open", OpenedAt: opened, Verdict: "INCIDENT",
				Scope: "sector", ScopeValue: "airline",
				Headline: "5 of 6 targets failing on sector=airline", Confidence: "high",
			},
			{
				ID: "inc-closed", OpenedAt: opened.Add(-time.Hour), ClosedAt: opened,
				Verdict: "INCIDENT", Scope: "cdn", ScopeValue: "akamai",
				Headline: "17 of 21 targets failing on cdn=akamai", Confidence: "medium",
				ClosedReason: "cluster cleared",
			},
		},
		attrs: []store.Attribution{
			{Rank: 1, Kind: "sector", Value: "airline", Failing: 5, Total: 6, Share: 5.0 / 6.0, Score: 1.5},
		},
		targets: []string{"svc-united", "svc-delta"},
	}
}

type fakeControl struct {
	mu     sync.Mutex
	paused bool
}

func (f *fakeControl) Pause() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paused = true
}

func (f *fakeControl) Resume() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paused = false
}

func (f *fakeControl) Paused() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paused
}

func newServerWithControl(t *testing.T, token string, m *board.Memory, control web.Control) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Control:   control,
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

type fakeCoverage struct {
	cov store.Coverage
	err error
}

func (f *fakeCoverage) Coverage(context.Context, string, time.Time) (store.Coverage, error) {
	return f.cov, f.err
}

func newServerWithCoverage(t *testing.T, m *board.Memory, cov web.Coverage) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Coverage:  cov,
		Token:     "",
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

type fakeCoverageHistory struct {
	points []store.CoveragePoint
	err    error
}

func (f *fakeCoverageHistory) CoverageHistory(context.Context, string, string, int) ([]store.CoveragePoint, error) {
	return f.points, f.err
}

func newServerWithCoverageTrend(t *testing.T, m *board.Memory, cov web.Coverage, trend web.CoverageHistory) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:        m,
		Watcher:       m,
		Coverage:      cov,
		CoverageTrend: trend,
		Token:         "",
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

func TestCoverageTrend(t *testing.T) {
	cov := &fakeCoverage{cov: store.Coverage{
		Totals: store.CoverageTotals{Total: 100, Measurable: 80},
	}}
	trend := &fakeCoverageHistory{points: []store.CoveragePoint{
		{Bucket: time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), Scope: "global", Total: 100, Measurable: 100},
		{Bucket: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC), Scope: "global", Total: 100, Measurable: 80},
	}}

	ts := newServerWithCoverageTrend(t, fixture(), cov, trend)
	client, _ := newClient(t)

	resp, err := client.Get(ts.URL + "/coverage") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("coverage trend status = %d, body=%q", resp.StatusCode, page)
	}

	if got := strings.Count(page, `data-testid="trend-row"`); got != 2 {
		t.Fatalf("trend rows = %d, want 2, body=%q", got, page)
	}
	for _, want := range []string{"2026-11-15", "2026-11-16", "100%", "80%", "80/100"} {
		if !strings.Contains(page, want) {
			t.Errorf("trend missing %q", want)
		}
	}
}

func TestCoverageTrendEmptyAndUnavailable(t *testing.T) {
	cov := &fakeCoverage{cov: store.Coverage{Totals: store.CoverageTotals{Total: 10, Measurable: 9}}}

	ts := newServerWithCoverageTrend(t, fixture(), cov, &fakeCoverageHistory{})
	client, _ := newClient(t)

	resp, err := client.Get(ts.URL + "/coverage") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="no-trend"`) {
		t.Error("empty history did not say so")
	}

	ts2 := newServerWithCoverageTrend(t, fixture(), cov,
		&fakeCoverageHistory{err: errors.New("db down")})
	client2, _ := newClient(t)

	resp, err = client2.Get(ts2.URL + "/coverage") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a history failure should not take the whole panel down: %d", resp.StatusCode)
	}
	if !strings.Contains(page, "temporarily unavailable") {
		t.Error("history failure was not reported")
	}
}

func TestCoveragePage(t *testing.T) {
	cov := &fakeCoverage{cov: store.Coverage{
		Totals: store.CoverageTotals{Total: 100, Measurable: 80, Unmeasurable: 10},
		Sectors: []store.CoverageBucket{
			{Kind: "sector", Value: "airline", Total: 10, Measurable: 9},
			{Kind: "sector", Value: "health", Total: 10, Measurable: 5},
		},
		BlindSpots: []store.CoverageBucket{
			{Kind: "country", Value: "NL", Total: 10, Measurable: 2},
		},
		Stale: []store.StaleTarget{
			{ID: "t1", Host: "chase.com", State: string(state.Unknown), IntervalS: 300},
		},
	}}

	ts := newServerWithCoverage(t, fixture(), cov)
	client, _ := newClient(t)

	resp, err := client.Get(ts.URL + "/coverage") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("coverage page status = %d, body=%q", resp.StatusCode, page)
	}
	for _, want := range []string{
		`data-testid="blind-spot"`,
		`data-value="NL"`,
		"80 of 100 targets measurable",
		"airline", "data-testid=\"small-coverage\"",
		"health", "data-testid=\"low-coverage\"",
		"chase.com",
		`data-testid="stale-row"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("coverage page missing %q, body=%q", want, page)
		}
	}
}

func TestCoveragePageEmptyStates(t *testing.T) {
	ts := newServerWithCoverage(t, fixture(), &fakeCoverage{})
	client, _ := newClient(t)

	resp, err := client.Get(ts.URL + "/coverage") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="no-blind-spots"`) {
		t.Error("empty blind spots should be stated explicitly")
	}
	if !strings.Contains(page, `data-testid="no-stale"`) {
		t.Error("empty stale list should be stated explicitly")
	}
}

func TestCoveragePageUnavailableWithoutSource(t *testing.T) {
	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/coverage") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	if !strings.Contains(page, "coverage is not configured") {
		t.Fatalf("missing provider changed the browser text: %q", page)
	}
}

func TestNoPauseControlInTheBrowserUI(t *testing.T) {
	t.Parallel()

	control := &fakeControl{}
	ts := newServerWithControl(t, testToken, fixture(), control)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	for _, gone := range []string{`data-testid="probe-toggle"`, "Pause probing", "Resume probing", `action="/pause"`, `action="/resume"`} {
		if strings.Contains(page, gone) {
			t.Errorf("page still contains %q", gone)
		}
	}
	if strings.Contains(page, `data-testid="paused-banner"`) {
		t.Fatal("paused banner shown while running")
	}

	// The browser surface no longer has pause or resume routes.
	csrf := csrfFrom(t, page)
	for _, path := range []string{"/pause", "/resume"} {
		resp, err = client.PostForm(ts.URL+path, url.Values{"csrf": {csrf}}) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		_ = body(t, resp)
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("POST %s status = %d, want 404 or 405", path, resp.StatusCode)
		}
	}
	if control.Paused() {
		t.Fatal("a browser request paused probing")
	}
}

func TestPausedBannerStillShowsWhenTheAPIPaused(t *testing.T) {
	t.Parallel()

	control := &fakeControl{}
	control.Pause()
	ts := newServerWithControl(t, testToken, fixture(), control)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="paused-banner"`) {
		t.Fatalf("paused banner missing:\n%s", page)
	}
	if strings.Contains(page, "Resume probing") {
		t.Fatal("the UI must not offer a resume button")
	}
}

func TestIncidentsPageUnavailableWithoutSource(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/incidents") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	if !strings.Contains(page, "incident log is not configured") {
		t.Fatalf("missing provider changed the browser text: %q", page)
	}
}

func TestIncidentsPage(t *testing.T) {
	t.Parallel()

	ts := newServerWithIncidents(t, testToken, fixture(), incidentsFixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/incidents") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if strings.Count(page, `data-testid="incident-row"`) != 2 {
		t.Fatalf("rows missing:\n%s", page)
	}
	for _, want := range []string{
		`href="/incidents/inc-open"`,
		"5 of 6 targets failing on sector=airline",
		"open",
		"closed",
		"cluster cleared",
		`<link rel="alternate" type="application/atom+xml" title="Incidents" href="/incidents.atom">`,
		`<link rel="alternate" type="text/calendar" title="Maintenance" href="/maintenance.ics">`,
		`data-testid="incident-feed-link"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page missing %q", want)
		}
	}
	// The head still names the calendar for autodiscovery. The visible link
	// waits until a maintenance reader is configured, so this page does not
	// advertise a feed that returns 503.
	if strings.Contains(page, `data-testid="maintenance-calendar-link"`) {
		t.Fatal("visible calendar link without a maintenance reader")
	}
}

func TestIncidentDetailTimelineClosed(t *testing.T) {
	t.Parallel()

	ts := newServerWithIncidents(t, testToken, fixture(), incidentsFixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/incidents/inc-closed") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	for _, want := range []string{
		`data-testid="incident-timeline"`,
		"Incident opened",
		"Incident closed",
		"cluster cleared",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("closed incident page missing %q", want)
		}
	}
}

func TestIncidentsPageEmptyState(t *testing.T) {
	t.Parallel()

	ts := newServerWithIncidents(t, testToken, fixture(), &fakeIncidentHistory{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/incidents") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="no-incidents"`) {
		t.Fatal("empty incident log should say so")
	}
}

func TestIncidentDetailPage(t *testing.T) {
	t.Parallel()

	ts := newServerWithIncidents(t, testToken, fixture(), incidentsFixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/incidents/inc-open") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	for _, want := range []string{
		`data-testid="attribution-row"`,
		"airline",
		"83%",
		"svc-united",
		"svc-delta",
		`data-testid="incident-timeline"`,
		"Incident opened",
		// A working detail page, not the narrow login card: this is the
		// wide class the target drawer uses for its evidence tables.
		`class="card target-card" data-testid="incident-detail"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("detail missing %q", want)
		}
	}
}

type fakeCorroboration struct {
	events []store.ExternalEvent
	err    error
}

func (f *fakeCorroboration) Corroboration(context.Context, store.Incident, time.Time, int) ([]store.ExternalEvent, error) {
	return f.events, f.err
}

func newServerWithCorroboration(t *testing.T, token string, m *board.Memory, history web.IncidentHistory, corr web.Corroboration) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:        m,
		Watcher:       m,
		Incidents:     history,
		Corroboration: corr,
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

type fakeAnnotator struct {
	mu         sync.Mutex
	history    *fakeIncidentHistory
	id         string
	annotation string
	at         time.Time
	err        error
}

func (f *fakeAnnotator) AnnotateIncident(_ context.Context, id, annotation string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.id, f.annotation, f.at = id, annotation, at
	// Mirror the store so the re-rendered page shows what was saved.
	if f.history != nil {
		for i := range f.history.items {
			if f.history.items[i].ID == id {
				f.history.items[i].Annotation = annotation
				f.history.items[i].AnnotatedAt = at
			}
		}
	}
	return nil
}

func (f *fakeAnnotator) last() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.id, f.annotation
}

func newServerWithAnnotator(t *testing.T, token string, m *board.Memory, history web.IncidentHistory, annotator web.IncidentAnnotator) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Incidents: history,
		Annotator: annotator,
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

func TestIncidentPageAnnotatesGroundTruth(t *testing.T) {
	t.Parallel()

	history := incidentsFixture()
	annotator := &fakeAnnotator{history: history}
	ts := newServerWithAnnotator(t, testToken, fixture(), history, annotator)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/incidents/inc-open") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="save-annotation"`) {
		t.Fatalf("annotation form missing:\n%s", page)
	}
	if !strings.Contains(page, `data-testid="no-annotation"`) {
		t.Error("unannotated incident did not state that it has no ground truth")
	}

	csrf := csrfFrom(t, page)
	form := url.Values{
		"csrf":       {csrf},
		"annotation": {"AWS us-east-1, confirmed on the status page"},
	}
	resp, err = client.PostForm(ts.URL+"/incidents/inc-open/annotate", form) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)

	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path != "/incidents/inc-open" {
		t.Fatalf("annotation ended at %s with status %d", resp.Request.URL.Path, resp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="incident-annotation"`) {
		t.Fatalf("saved annotation not rendered:\n%s", page)
	}
	if !strings.Contains(page, "AWS us-east-1, confirmed") {
		t.Fatal("annotation text missing after save")
	}
	if !strings.Contains(page, "Operator annotation recorded") {
		t.Fatal("annotation milestone missing from incident timeline")
	}

	id, text := annotator.last()
	if id != "inc-open" || text != "AWS us-east-1, confirmed on the status page" {
		t.Fatalf("annotator received (%q, %q)", id, text)
	}
}

func TestIncidentAnnotationRejectsBadRequests(t *testing.T) {
	t.Parallel()

	history := incidentsFixture()
	annotator := &fakeAnnotator{history: history}
	ts := newServerWithAnnotator(t, testToken, fixture(), history, annotator)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	// A wrong CSRF token is a 403, not a write.
	badForm := url.Values{
		"csrf":       {"wrong"},
		"annotation": {"x"},
	}
	resp, err := client.PostForm(ts.URL+"/incidents/inc-open/annotate", badForm) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad csrf status = %d, want 403", resp.StatusCode)
	}

	// Empty annotations are refused with a valid CSRF token.
	pageResp, err := client.Get(ts.URL + "/incidents/inc-open") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	csrf := csrfFrom(t, body(t, pageResp))

	emptyForm := url.Values{
		"csrf":       {csrf},
		"annotation": {"   "},
	}
	resp, err = client.PostForm(ts.URL+"/incidents/inc-open/annotate", emptyForm) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty annotation status = %d, want 400", resp.StatusCode)
	}

	// Without an annotator the form is not offered and the POST is 503.
	bare := newServerWithAnnotator(t, testToken, fixture(), incidentsFixture(), nil)
	client2, _ := newClient(t)
	login(t, bare, client2, testToken)

	pageResp, err = client2.Get(bare.URL + "/incidents/inc-open") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body(t, pageResp), `data-testid="save-annotation"`) {
		t.Error("annotation form rendered without an annotator")
	}
}

func TestIncidentDetailShowsCorroboration(t *testing.T) {
	t.Parallel()

	corr := &fakeCorroboration{events: []store.ExternalEvent{
		{
			ID: 1, Feed: "ioda", ExternalID: "ir-1", Kind: "outage",
			Severity: 0.9, Country: "IR",
			StartedAt: time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC),
		},
	}}

	ts := newServerWithCorroboration(t, testToken, fixture(), incidentsFixture(), corr)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/incidents/inc-open") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="incident-corroboration"`) {
		t.Fatalf("corroboration table missing:\n%s", page)
	}
	for _, want := range []string{"ioda", "outage", ">IR<", "0.90", "ongoing"} {
		if !strings.Contains(page, want) {
			t.Errorf("corroboration missing %q", want)
		}
	}
	if strings.Contains(page, `data-testid="no-corroboration"`) {
		t.Error("empty state rendered with events present")
	}
}

func TestIncidentCorroborationEmptyAndUnconfigured(t *testing.T) {
	t.Parallel()

	ts := newServerWithCorroboration(t, testToken, fixture(), incidentsFixture(), &fakeCorroboration{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/incidents/inc-open") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="no-corroboration"`) {
		t.Fatal("empty corroboration did not say so")
	}
	if !strings.Contains(page, "No feed event overlapped") {
		t.Error("empty state lacks an explanation")
	}

	// A failed query still renders the incident, with a note.
	ts2 := newServerWithCorroboration(t, testToken, fixture(), incidentsFixture(),
		&fakeCorroboration{err: errors.New("db down")})
	client2, _ := newClient(t)
	login(t, ts2, client2, testToken)

	resp, err = client2.Get(ts2.URL + "/incidents/inc-open") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a corroboration failure should not hide the incident: %d", resp.StatusCode)
	}
	if !strings.Contains(page, "temporarily unavailable") {
		t.Error("corroboration failure was not reported")
	}
}

func TestIncidentDetailMissing(t *testing.T) {
	t.Parallel()

	ts := newServerWithIncidents(t, testToken, fixture(), incidentsFixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/incidents/nope") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)

	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

type fakeTargetCorr struct {
	events     []store.ExternalEvent
	err        error
	gotCountry string
	gotASN     int
}

func (f *fakeTargetCorr) ScopeCorroboration(_ context.Context, country string, asn int, _ time.Time, _ int) ([]store.ExternalEvent, error) {
	f.gotCountry, f.gotASN = country, asn
	return f.events, f.err
}

func newServerWithTargetCorr(t *testing.T, token string, m *board.Memory, corr web.TargetCorroboration) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:              m,
		Watcher:             m,
		TargetCorroboration: corr,
		Vantage:             "local",
		Token:               token,
		Version:             "test",
		StartedAt:           time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestTargetDrawerShowsFeedCorroboration(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com", Country: "US", ASN: 62041,
		State: board.StateDown, Port: 443, Probe: "tls", Tier: 2, IntervalS: 300,
	})
	corr := &fakeTargetCorr{events: []store.ExternalEvent{{
		ID: 1, Feed: "ioda", ExternalID: "us-1", Kind: "outage", Severity: 0.9,
		Country: "US", ASN: 62041,
		StartedAt: time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC),
	}}}

	ts := newServerWithTargetCorr(t, testToken, m, corr)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="target-corroboration"`) {
		t.Fatalf("corroboration table missing:\n%s", page)
	}
	for _, want := range []string{"ioda", "outage", ">US<", "0.90", "2026-11-17 10:00", "ongoing", "never a verdict"} {
		if !strings.Contains(page, want) {
			t.Errorf("corroboration missing %q", want)
		}
	}
	if corr.gotCountry != "US" || corr.gotASN != 62041 {
		t.Fatalf("query scope = (%q, %d), want the target's own", corr.gotCountry, corr.gotASN)
	}
	if strings.Contains(page, `data-testid="no-target-corroboration"`) {
		t.Error("empty state rendered with events present")
	}
}

func TestTargetDrawerCorroborationStates(t *testing.T) {
	t.Parallel()

	withScope := board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com", Country: "US", ASN: 62041,
		State: board.StateDown, Port: 443, Probe: "tls", Tier: 2, IntervalS: 300,
	})
	noScope := board.NewMemory(board.Target{
		ID: "2", Name: "United", Host: "united.com",
		State: board.StateDown, Port: 443, Probe: "http", Tier: 2, IntervalS: 300,
	})

	cases := []struct {
		name string
		m    *board.Memory
		corr web.TargetCorroboration
		want string
	}{
		{"unconfigured", withScope, nil, "not configured"},
		{"no scope", noScope, &fakeTargetCorr{}, "no scope to match"},
		{"empty", withScope, &fakeTargetCorr{}, "No feed event in this target"},
		{"failed", withScope, &fakeTargetCorr{err: errors.New("db down")}, "temporarily unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ts := newServerWithTargetCorr(t, testToken, tc.m, tc.corr)
			client, _ := newClient(t)
			login(t, ts, client, testToken)

			resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			page := body(t, resp)
			if !strings.Contains(page, `data-testid="no-target-corroboration"`) || !strings.Contains(page, tc.want) {
				t.Fatalf("note missing %q:\n%s", tc.want, page)
			}
			if strings.Contains(page, `data-testid="target-corroboration-row"`) {
				t.Error("a row rendered without an event")
			}
		})
	}
}

type fakeCountryEvents struct {
	events map[string]store.ExternalEvent
	err    error
}

func (f *fakeCountryEvents) RecentCountryEvents(context.Context, time.Time) (map[string]store.ExternalEvent, error) {
	return f.events, f.err
}

type fakeCountryLevels struct {
	levels map[string]store.CountryLevel
	err    error
}

func (f *fakeCountryLevels) CountryLevels(context.Context) (map[string]store.CountryLevel, error) {
	return f.levels, f.err
}

func newServerWithCountryEvents(t *testing.T, token string, m *board.Memory, events web.CountryEvents) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:        m,
		Watcher:       m,
		CountryEvents: events,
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

func TestWorldShowsTheFeedOverlay(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Country: "US", State: board.StateUp},
		board.Target{ID: "2", Name: "Deutsche", Host: "de.example", Country: "DE", State: board.StateUp},
	)
	events := &fakeCountryEvents{events: map[string]store.ExternalEvent{
		"US": {ID: 1, Feed: "ioda", Kind: "outage", Severity: 0.87, Country: "US"},
	}}

	ts := newServerWithCountryEvents(t, testToken, m, events)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/world") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="country-feed"`) {
		t.Fatalf("feed overlay missing:\n%s", page)
	}
	for _, want := range []string{"ioda outage", "0.87", `data-country="US"`} {
		if !strings.Contains(page, want) {
			t.Errorf("overlay missing %q", want)
		}
	}
	if strings.Contains(page, `data-testid="world-overlay-note"`) {
		t.Error("a note rendered with overlay events present")
	}
	// Only US has an event; DE must not borrow it.
	if strings.Count(page, `data-testid="country-feed"`) != 1 {
		t.Error("an event was attached to the wrong country")
	}
}

func newServerWithWorldFeeds(t *testing.T, token string, m *board.Memory,
	events web.CountryEvents, levels web.CountryLevels,
) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:        m,
		Watcher:       m,
		CountryEvents: events,
		CountryLevels: levels,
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

func TestWorldShowsBoundedCountryLevel(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Country: "US", State: board.StateUp},
		board.Target{ID: "2", Name: "Deutsche", Host: "de.example", Country: "DE", State: board.StateUp},
	)
	levels := &fakeCountryLevels{levels: map[string]store.CountryLevel{
		"US": {Country: "US", Level: 0.92, Score: 56448000, Source: "ioda-summary"},
	}}

	ts := newServerWithWorldFeeds(t, testToken, m, &fakeCountryEvents{}, levels)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/world") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	for _, want := range []string{
		`data-testid="country-level"`,
		`data-source="ioda-summary"`,
		`level 0.92`,
		`56.4M`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("level overlay missing %q:\n%s", want, page)
		}
	}
	if strings.Count(page, `data-testid="country-level"`) != 1 {
		t.Error("a level was attached to the wrong country")
	}
	if strings.Contains(page, `data-testid="world-level-note"`) {
		t.Error("a level note rendered with a level snapshot present")
	}
}

func TestWorldLevelNotes(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Country: "US", State: board.StateUp},
	)
	cases := []struct {
		name   string
		levels web.CountryLevels
		want   string
	}{
		{"unconfigured", nil, "not configured"},
		{"empty", &fakeCountryLevels{}, "No country level snapshot"},
		{"failed", &fakeCountryLevels{err: errors.New("db down")}, "temporarily unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ts := newServerWithWorldFeeds(t, testToken, m, &fakeCountryEvents{}, tc.levels)
			client, _ := newClient(t)
			login(t, ts, client, testToken)

			resp, err := client.Get(ts.URL + "/world") //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			page := body(t, resp)
			if !strings.Contains(page, `data-testid="world-level-note"`) || !strings.Contains(page, tc.want) {
				t.Fatalf("level note missing %q:\n%s", tc.want, page)
			}
			if strings.Contains(page, `data-testid="country-level"`) {
				t.Error("a level badge rendered without a level snapshot")
			}
		})
	}
}

func TestWorldOverlayNotes(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Country: "US", State: board.StateUp},
	)
	cases := []struct {
		name string
		ce   web.CountryEvents
		want string
	}{
		{"unconfigured", nil, "not configured"},
		{"empty", &fakeCountryEvents{}, "No country-scoped feed event"},
		{"failed", &fakeCountryEvents{err: errors.New("db down")}, "temporarily unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ts := newServerWithCountryEvents(t, testToken, m, tc.ce)
			client, _ := newClient(t)
			login(t, ts, client, testToken)

			resp, err := client.Get(ts.URL + "/world") //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			page := body(t, resp)
			if !strings.Contains(page, `data-testid="world-overlay-note"`) || !strings.Contains(page, tc.want) {
				t.Fatalf("note missing %q:\n%s", tc.want, page)
			}
			if strings.Contains(page, `data-testid="country-feed"`) {
				t.Error("a feed badge rendered without an event")
			}
		})
	}
}

func TestBoardDensityToggle(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Country: "US", Sector: "financial/banking", State: board.StateUp},
		board.Target{ID: "2", Name: "United", Host: "united.com", Country: "US", Sector: "airline", State: board.StateDown},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	get := func(path string) string {
		t.Helper()
		resp, err := client.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		return body(t, resp)
	}

	// Compact is the default and is stated on the page.
	page := get("/board")
	if !strings.Contains(page, `data-density="compact"`) {
		t.Fatalf("default density missing:\n%s", page)
	}
	if !strings.Contains(page, `data-testid="density-compact"`) || !strings.Contains(page, `data-testid="density-comfortable"`) {
		t.Fatal("density toggle incomplete")
	}
	if !strings.Contains(page, `class="group-link active" href="/?group=sector"`) {
		t.Error("default density link is not marked active")
	}

	// Comfortable is a real lens, marked active, and stated on the board.
	page = get("/board?density=comfortable")
	if !strings.Contains(page, `data-density="comfortable"`) {
		t.Fatal("comfortable density not applied")
	}
	if !strings.Contains(page, `class="group-link active" href="/?group=sector&amp;density=comfortable"`) {
		t.Error("comfortable is not marked active")
	}

	// Switching density keeps the other view state, and switching group keeps
	// density: the controls must not silently reset each other.
	page = get("/board?group=cdn&focus=problems&country=US&density=comfortable")
	for _, want := range []string{
		`href="/?group=state&amp;focus=problems&amp;country=US&amp;density=comfortable"`,
		`href="/?group=cdn&amp;focus=problems&amp;country=US"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("a toggle dropped view state: missing %q", want)
		}
	}

	// A typo falls back to the default rather than breaking the page.
	page = get("/board?density=huge")
	if !strings.Contains(page, `data-density="compact"`) {
		t.Fatal("an unknown density did not fall back to compact")
	}
}

type fakeCorridorStatus struct {
	statuses  []store.CorridorStatus
	series    map[string][]store.CorridorSample
	endpoints map[string][]string
	err       error
	seriesErr error
}

func (f *fakeCorridorStatus) CorridorStatus(context.Context, ...map[string]string) ([]store.CorridorStatus, error) {
	return f.statuses, f.err
}

func (f *fakeCorridorStatus) CorridorSeries(context.Context, time.Time, ...map[string]string) (map[string][]store.CorridorSample, error) {
	return f.series, f.seriesErr
}

func (f *fakeCorridorStatus) CorridorEndpoints(context.Context) map[string][]string {
	return f.endpoints
}

func newServerWithCorridors(t *testing.T, token string, m *board.Memory, corridors web.CorridorStatus, endpoints web.CorridorEndpoints) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:            m,
		Watcher:           m,
		Corridors:         corridors,
		CorridorEndpoints: endpoints,
		Vantage:           "local",
		Token:             token,
		Version:           "test",
		StartedAt:         time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestCorridorPage(t *testing.T) {
	t.Parallel()

	started := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	latest := store.CorridorSample{
		CorridorID: "nyc-lon", TS: started.Add(time.Hour),
		RTTMS: 83, Loss: 0, OK: true,
	}
	open := store.CorridorEvent{
		ID: "ce-1", CorridorID: "nyc-lon", Kind: "rtt_step",
		StartedAt: started, Detail: "rtt 190ms against 82ms",
		Trace: " 1  192.0.2.1  4ms\ndestination 198.51.100.9 reached=true\n",
	}
	corridors := &fakeCorridorStatus{
		statuses: []store.CorridorStatus{
			{Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"}, Latest: &latest, Open: &open},
			{Corridor: store.Corridor{ID: "lon-sin", From: "LON", To: "SIN"}},
		},
		// Three successful samples: enough for a shape, and their median is the
		// baseline the page prints.
		series: map[string][]store.CorridorSample{
			"nyc-lon": {
				{CorridorID: "nyc-lon", TS: started, RTTMS: 80, OK: true},
				{CorridorID: "nyc-lon", TS: started.Add(5 * time.Minute), RTTMS: 90, OK: true},
				{CorridorID: "nyc-lon", TS: started.Add(10 * time.Minute), RTTMS: 100, OK: true},
			},
		},
		endpoints: map[string][]string{
			"nyc-lon": {"www.nytimes.com:443", "www.bbc.co.uk:443"},
			"lon-sin": {"www.bbc.co.uk:443", "www.straitstimes.com:443"},
		},
	}

	ts := newServerWithCorridors(t, testToken, fixture(), corridors, corridors)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/corridors") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="corridors"`) {
		t.Fatalf("corridor table missing:\n%s", page)
	}
	for _, want := range []string{
		"nyc-lon", "NYC → LON", "www.nytimes.com → www.bbc.co.uk", "83 ms", "0%",
		`title="Configured corridor id nyc-lon. Path labels: NYC → LON. Endpoints: www.nytimes.com:443 and www.bbc.co.uk:443."`,
		`title="Configured endpoints (near www.nytimes.com:443, far www.bbc.co.uk:443). Endpoint order is meaningful: the first is the near anchor in the From city and the second is the far anchor in the To city."`,
		"Direct from monitor",
		"step change", "rtt_step", "rtt 190ms against 82ms",
		"waiting for a sample", "LON → SIN",
		// The baseline is the median of the window, not the latest sample.
		">90 ms<",
		// A three-sample shape and an empty five-cell loss bar.
		"▁▅█",
		"▱▱▱▱▱",
		// The trace captured with the step change.
		`data-testid="corridor-trace"`, "destination 198.51.100.9 reached=true",
		// The band under the shape: every bucket is inside the six-hour band.
		`data-testid="corridor-band"`, "···",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("corridor page missing %q", want)
		}
	}
	if strings.Contains(page, `data-testid="corridor-series-note"`) {
		t.Error("a series note rendered with samples present")
	}
	// The corridor without samples has no fabricated shape.
	if strings.Count(page, `data-testid="corridor-spark"`) != 1 {
		t.Errorf("spark shapes = %d, want only the sampled corridor", strings.Count(page, `data-testid="corridor-spark"`))
	}

	// The projection reuses the same rows: label anchors and one line per
	// corridor, with no route or hosting-location claim.
	for _, want := range []string{
		`data-testid="corridor-projection"`,
		`/static/world-projection.svg`,
		`data-testid="corridor-map-line" data-corridor="nyc-lon"`,
		`data-testid="corridor-map-line" data-corridor="lon-sin"`,
		`data-testid="corridor-map-marker" data-code="NYC"`,
		`data-testid="corridor-map-marker" data-code="LON"`,
		`data-testid="corridor-map-marker" data-code="SIN"`,
		`style="left: 29.45%; top: 27.38%;"`,
		`x1="294.50" y1="136.90" x2="499.70" y2="106.95"`,
		"Approximate city-centre coordinate; endpoint hosting location is not measured.",
		"this straight line is not the physical or undersea-cable path",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("corridor projection missing %q", want)
		}
	}
	if proj, table := strings.Index(page, `data-testid="corridor-projection"`), strings.Index(page, `data-testid="corridors"`); proj < 0 || table < 0 || proj >= table {
		t.Errorf("projection must precede the corridor table: projection=%d table=%d", proj, table)
	}
	for _, unwanted := range []string{"<script", `src="http`, `href="http`, "@import"} {
		if strings.Contains(strings.ToLower(page), unwanted) {
			t.Errorf("corridor page contains %q; the projection must stay same-origin and script-free", unwanted)
		}
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") ||
		!strings.Contains(csp, "style-src 'self' 'unsafe-inline'") || strings.Contains(csp, "script-src") {
		t.Errorf("corridor CSP = %q, want self-only defaults and the bounded inline-style exception", csp)
	}
}

func TestCorridorProjectionWrapsAndCountsUnmappedLabels(t *testing.T) {
	t.Parallel()

	corridors := &fakeCorridorStatus{
		statuses: []store.CorridorStatus{
			{Corridor: store.Corridor{ID: "lax-tyo", From: "LAX", To: "TYO"}},
			{Corridor: store.Corridor{ID: "xxx-lon", From: "XXX", To: "LON"}},
		},
	}
	ts := newServerWithCorridors(t, testToken, fixture(), corridors, corridors)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/corridors") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	// A Pacific pair leaves one map edge and re-enters the other; it must not
	// be drawn the short way across the Atlantic.
	if got := strings.Count(page, `x2="0.00"`); got != 1 {
		t.Errorf("left-edge segments = %d, want 1 antimeridian piece", got)
	}
	if got := strings.Count(page, `x1="1000.00"`); got != 1 {
		t.Errorf("right-edge segments = %d, want 1 antimeridian piece", got)
	}
	for _, want := range []string{
		`data-testid="corridor-map-marker" data-code="LAX"`,
		`data-testid="corridor-map-marker" data-code="TYO"`,
		`x1="171.60"`, `x2="0.00"`, `x1="1000.00"`, `x2="888.20"`,
		`data-testid="corridor-map-unmapped"`,
		"1 corridor label occurrence(s) have no public city-centre anchor",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("corridor projection missing %q", want)
		}
	}
	if strings.Contains(page, `data-testid="corridor-map-marker" data-code="XXX"`) {
		t.Error("an unmapped label was placed at an invented coordinate")
	}
	if strings.Contains(page, `data-testid="corridor-map-line" data-corridor="xxx-lon"`) {
		t.Error("a line was drawn from an unmapped label")
	}
}

func TestCorridorPageSeriesFailureIsStated(t *testing.T) {
	t.Parallel()

	latest := store.CorridorSample{CorridorID: "nyc-lon", TS: time.Now().UTC(), RTTMS: 83, OK: true}
	corridors := &fakeCorridorStatus{
		statuses: []store.CorridorStatus{
			{Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"}, Latest: &latest},
		},
		seriesErr: errors.New("db down"),
	}

	ts := newServerWithCorridors(t, testToken, fixture(), corridors, corridors)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/corridors") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	// A failed history query must not take the current sample away, and must
	// say why the shapes are missing.
	if !strings.Contains(page, `data-testid="corridor-series-note"`) {
		t.Fatalf("series failure was silent:\n%s", page)
	}
	if !strings.Contains(page, "temporarily unavailable") {
		t.Error("series note does not say the history is unavailable")
	}
	if !strings.Contains(page, `data-testid="corridor-row"`) || !strings.Contains(page, "83 ms") {
		t.Error("a series failure removed the current sample")
	}
	// No endpoints were supplied, so the page keeps the labels and says they
	// are labels instead of inventing hostnames.
	if !strings.Contains(page, "NYC → LON") || !strings.Contains(page, "Endpoint hosts are not available") {
		t.Error("missing endpoints did not fall back to labelled path text")
	}
	if strings.Contains(page, `data-testid="corridor-spark"`) {
		t.Error("a spark rendered without a series")
	}
}

func TestCorridorPageNotes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		corridors web.CorridorStatus
		want      string
	}{
		{"unconfigured", nil, "not configured"},
		{"empty", &fakeCorridorStatus{}, "No corridors are configured"},
		{"failed", &fakeCorridorStatus{err: errors.New("db down")}, "temporarily unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ts := newServerWithCorridors(t, testToken, fixture(), tc.corridors, nil)
			client, _ := newClient(t)
			login(t, ts, client, testToken)

			resp, err := client.Get(ts.URL + "/corridors") //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			page := body(t, resp)
			if !strings.Contains(page, `data-testid="no-corridors"`) || !strings.Contains(page, tc.want) {
				t.Fatalf("note missing %q:\n%s", tc.want, page)
			}
			if strings.Contains(page, `data-testid="corridor-row"`) {
				t.Error("a row rendered without a corridor")
			}
		})
	}
}

func TestBoardCollectsUnmeasurableIntoItsOwnQuietSection(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Sector: "banking", State: board.StateUp},
		board.Target{
			ID: "2", Name: "Country anchor", Host: "anchor.example", Sector: "banking",
			State: board.StateUnmeasurable,
		},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-sector="unmeasurable"`) {
		t.Fatalf("unmeasurable section missing:\n%s", page)
	}
	if !strings.Contains(page, `muted-group`) {
		t.Error("the unmeasurable section is not marked quiet")
	}

	// The unmeasurable target is not folded into its sector group.
	bankingStart := strings.Index(page, `data-sector="banking"`)
	unmeasurableStart := strings.Index(page, `data-sector="unmeasurable"`)
	if bankingStart < 0 || unmeasurableStart < 0 {
		t.Fatalf("groups missing: banking=%d unmeasurable=%d", bankingStart, unmeasurableStart)
	}
	if unmeasurableStart < bankingStart {
		t.Error("the unmeasurable section is not last")
	}
	bankingBlock := page[bankingStart:unmeasurableStart]
	if strings.Contains(bankingBlock, `data-target="anchor.example"`) {
		t.Error("the unmeasurable target is still in its sector group")
	}

	// It is collapsed: a target the monitor cannot see is not a problem to expand.
	sectionStart := strings.LastIndex(page[:unmeasurableStart], "<details")
	sectionTag := page[sectionStart:unmeasurableStart]
	if strings.Contains(sectionTag, " open") {
		t.Error("the unmeasurable section starts expanded")
	}
}

type fakeSeriesBatch struct {
	series map[string][]store.Rollup
	err    error
}

func (f *fakeSeriesBatch) SeriesForTargets(context.Context, []string, string, string, time.Time, time.Time) (map[string][]store.Rollup, error) {
	return f.series, f.err
}

func newServerWithSeriesBatch(t *testing.T, token string, m *board.Memory, batch web.SeriesBatch) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:      m,
		Watcher:     m,
		SeriesBatch: batch,
		Vantage:     "local",
		Token:       token,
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

func TestBoardSparklineInComfortableDensity(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Sector: "banking", State: board.StateUp},
		board.Target{ID: "2", Name: "United", Host: "united.com", Sector: "airline", State: board.StateDown},
	)
	batch := &fakeSeriesBatch{series: map[string][]store.Rollup{
		"1": {
			{N: 4, Up: 4},
			{N: 4, Up: 4},
		},
	}}

	ts := newServerWithSeriesBatch(t, testToken, m, batch)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	get := func(path string) string {
		t.Helper()
		resp, err := client.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		return body(t, resp)
	}

	// Comfortable renders the shape for the target that has history.
	page := get("/?density=comfortable")
	if !strings.Contains(page, `data-testid="tile-spark"`) {
		t.Fatalf("comfortable board has no sparkline:\n%s", page)
	}
	if got := strings.Count(page, `data-testid="tile-spark"`); got != 1 {
		t.Fatalf("sparklines = %d, want only the target with history", got)
	}
	if !strings.Contains(page, "██") {
		t.Error("two fully healthy buckets did not render as full blocks")
	}

	// Compact stays compact: the shape is a comfortable-density feature.
	page = get("/")
	if strings.Contains(page, `data-testid="tile-spark"`) {
		t.Error("compact density rendered a sparkline")
	}
}

func TestBoardSparklineFailureIsNotFatal(t *testing.T) {
	t.Parallel()

	ts := newServerWithSeriesBatch(t, testToken, fixture(), &fakeSeriesBatch{err: errors.New("db down")})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/?density=comfortable") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want the board to survive a history failure", resp.StatusCode)
	}
	if strings.Contains(page, `data-testid="tile-spark"`) {
		t.Error("a sparkline rendered from a failed query")
	}
	if !strings.Contains(page, `data-testid="tile"`) {
		t.Error("a history failure removed the tiles")
	}
}

func TestBoardPaginatesGroupsInComfortableDensity(t *testing.T) {
	t.Parallel()

	targets := make([]board.Target, 0, 65)
	for i := 0; i < 65; i++ {
		id := strconv.Itoa(i)
		targets = append(targets, board.Target{
			ID: "t" + id, Name: "Target " + id, Host: "t" + id + ".example",
			Sector: "banking", State: board.StateUp,
		})
	}

	ts := newServer(t, testToken, board.NewMemory(targets...))
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	get := func(path string) (int, string) {
		t.Helper()
		resp, err := client.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, body(t, resp)
	}

	// The first comfortable page renders one page and says what is behind it.
	status, page := get("/?density=comfortable")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if got := strings.Count(page, `data-testid="tile"`); got != 60 {
		t.Fatalf("first page tiles = %d, want 60", got)
	}
	if !strings.Contains(page, `data-testid="group-more"`) || !strings.Contains(page, "5 more not shown") {
		t.Fatalf("pager missing:\n%s", page)
	}
	if !strings.Contains(page, `data-testid="group-more-link"`) || !strings.Contains(page, `data-testid="group-all-link"`) {
		t.Fatal("pager links missing")
	}

	// The links carry the density with them; following "show all" renders
	// every tile and drops the pager.
	_, page = get("/?group=sector&density=comfortable&show=banking:65")
	if got := strings.Count(page, `data-testid="tile"`); got != 65 {
		t.Fatalf("show-all tiles = %d, want 65", got)
	}
	if strings.Contains(page, `data-testid="group-more"`) {
		t.Error("the pager survived a show-all request")
	}

	// Compact is the lens that fits, so it never pages.
	_, page = get("/")
	if got := strings.Count(page, `data-testid="tile"`); got != 65 {
		t.Fatalf("compact tiles = %d, want all 65", got)
	}
	if strings.Contains(page, `data-testid="group-more"`) {
		t.Error("compact density paged")
	}

	// A malformed show value is a typo, not a client error: the first page
	// still renders.
	status, page = get("/?density=comfortable&show=nonsense")
	if status != http.StatusOK {
		t.Fatalf("malformed show status = %d, want 200", status)
	}
	if got := strings.Count(page, `data-testid="tile"`); got != 60 {
		t.Fatalf("malformed show tiles = %d, want the default page", got)
	}
}

func TestTargetDetailShowsDNSDivergence(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	m := board.NewMemory(
		board.Target{
			ID: "2", Name: "United", Host: "united.com", State: board.StateUp,
			Port: 53, Probe: "dns", Tier: 2, IntervalS: 300,
			DNSVerdict: "DNS_ANOMALY", DNSConfidence: "medium",
			DNSDetail: "one resolver disagrees with its own baseline",
			DNSAt:     at,
		},
		board.Target{
			ID: "3", Name: "Quiet", Host: "quiet.example", State: board.StateUp,
			Port: 53, Probe: "dns", Tier: 2, IntervalS: 300,
		},
	)

	ts := newServerWithDetails(t, testToken, m, &fakeChanges{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	get := func(id string) string {
		t.Helper()
		resp, err := client.Get(ts.URL + "/targets/" + id) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		return body(t, resp)
	}

	page := get("2")
	for _, want := range []string{
		">DNS divergence<", "DNS_ANOMALY (medium)",
		"2026-11-17 12:00", "disagrees with its own baseline",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("divergence row missing %q", want)
		}
	}

	// A target with no divergence says so instead of leaving the row blank.
	if !strings.Contains(get("3"), "none observed") {
		t.Error("a target without divergence did not say so")
	}
}

type fakeDNSObservations struct {
	records []store.DNSDivergenceRecord
	err     error
}

func (f *fakeDNSObservations) RecentDNSDivergences(context.Context, int) ([]store.DNSDivergenceRecord, error) {
	return f.records, f.err
}

func newServerWithDNSObservations(t *testing.T, token string, m *board.Memory, obs web.DNSObservations) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:          m,
		Watcher:         m,
		DNSObservations: obs,
		Vantage:         "local",
		Token:           token,
		Version:         "test",
		StartedAt:       time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestBoardShowsCollapsedDNSObservations(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(board.Target{ID: "1", Name: "Chase", Host: "chase.com", State: board.StateUp})
	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	obs := &fakeDNSObservations{records: []store.DNSDivergenceRecord{
		{
			TargetID: "1", Host: "chase.com", TS: at,
			Verdict: "DNS_ANOMALY", Confidence: "medium",
			Detail: "one resolver disagrees with its own baseline",
		},
	}}

	ts := newServerWithDNSObservations(t, testToken, m, obs)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="dns-strip"`) {
		t.Fatalf("DNS strip missing:\n%s", page)
	}
	for _, want := range []string{
		"chase.com", "DNS_ANOMALY (medium)", "2026-11-17 12:00",
		"disagrees with its own baseline", "never changes a tile's state",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("DNS strip missing %q", want)
		}
	}
	// It is a collapsed strip, not an open block.
	if !strings.Contains(page, `<details class="dns-strip"`) {
		t.Error("the DNS strip is not a details block")
	}
	if strings.Contains(page, `<details class="dns-strip" open`) {
		t.Error("the DNS strip starts expanded")
	}
}

func TestBoardDNSObservationFailureIsStated(t *testing.T) {
	t.Parallel()

	obs := &fakeDNSObservations{err: errors.New("db down")}
	ts := newServerWithDNSObservations(t, testToken, fixture(), obs)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want the board to survive a failed strip", resp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="dns-note"`) || !strings.Contains(page, "temporarily unavailable") {
		t.Fatal("a failed DNS observation query was silent")
	}
	if !strings.Contains(page, `data-testid="tile"`) {
		t.Error("a failed strip removed the tiles")
	}
}

type fakeProvider struct {
	events []store.ExternalEvent
	err    error
	gotURL string
}

func (f *fakeProvider) ProviderCorroboration(_ context.Context, statusURL string, _ time.Time, _ int) ([]store.ExternalEvent, error) {
	f.gotURL = statusURL
	return f.events, f.err
}

func newServerWithProvider(t *testing.T, token string, m *board.Memory, provider web.ProviderStatus) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Provider:  provider,
		Vantage:   "local",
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

func TestTargetDrawerShowsProviderStatus(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	m := board.NewMemory(
		board.Target{
			ID: "2", Name: "Chase", Host: "chase.com", State: board.StateDown,
			StatusURL: "https://status.chase.com",
		},
		board.Target{ID: "3", Name: "Loose", Host: "loose.example", State: board.StateUp},
	)
	provider := &fakeProvider{events: []store.ExternalEvent{{
		ID: 1, Feed: "statuspage", ExternalID: "status.chase.com:inc-1",
		Kind: "statuspage", Severity: 0.8, StartedAt: at, ObservedAt: at,
	}}}

	ts := newServerWithProvider(t, testToken, m, provider)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	get := func(id string) string {
		t.Helper()
		resp, err := client.Get(ts.URL + "/targets/" + id) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		return body(t, resp)
	}

	page := get("2")
	if !strings.Contains(page, `data-testid="provider-corroboration"`) {
		t.Fatalf("provider panel missing:\n%s", page)
	}
	for _, want := range []string{
		">Provider status<", "https://status.chase.com",
		"statuspage", "provider-reported", "0.80", "ongoing", "own report",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("provider panel missing %q", want)
		}
	}
	if provider.gotURL != "https://status.chase.com" {
		t.Fatalf("queried URL = %q", provider.gotURL)
	}

	// A target with no declared page has no provider claim at all.
	page = get("3")
	if strings.Contains(page, ">Provider status<") {
		t.Error("a target without a status URL rendered a provider panel")
	}
}

func TestTargetDrawerProviderNotes(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		provider web.ProviderStatus
		want     string
	}{
		{"unconfigured", nil, "not configured"},
		{"empty", &fakeProvider{}, "reports no incident"},
		{"failed", &fakeProvider{err: errors.New("db down")}, "temporarily unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := board.NewMemory(board.Target{
				ID: "2", Name: "Chase", Host: "chase.com", State: board.StateDown,
				StatusURL: "https://status.chase.com", DNSAt: at,
			})
			ts := newServerWithProvider(t, testToken, m, tc.provider)
			client, _ := newClient(t)
			login(t, ts, client, testToken)

			resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			page := body(t, resp)
			if !strings.Contains(page, `data-testid="no-provider-corroboration"`) || !strings.Contains(page, tc.want) {
				t.Fatalf("note missing %q:\n%s", tc.want, page)
			}
			if strings.Contains(page, `data-testid="provider-corroboration-row"`) {
				t.Error("a row rendered without an event")
			}
		})
	}
}

func TestCorridorPageMarksOutOfBandBuckets(t *testing.T) {
	t.Parallel()

	started := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	samples := make([]store.CorridorSample, 0, 31)
	for i := 0; i < 30; i++ {
		samples = append(samples, store.CorridorSample{
			CorridorID: "nyc-lon", TS: started.Add(time.Duration(i) * 5 * time.Minute),
			RTTMS: 80, OK: true,
		})
	}
	// A single late spike: outside the six-hour band the detector compares
	// against, and outside the newest bucket's own band because the bucket is
	// excluded from it.
	samples = append(samples, store.CorridorSample{
		CorridorID: "nyc-lon", TS: started.Add(30 * 5 * time.Minute),
		RTTMS: 200, OK: true,
	})
	latest := samples[len(samples)-1]

	corridors := &fakeCorridorStatus{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
			Latest:   &latest,
		}},
		series: map[string][]store.CorridorSample{"nyc-lon": samples},
	}

	ts := newServerWithCorridors(t, testToken, fixture(), corridors, corridors)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/corridors") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="corridor-band"`) {
		t.Fatalf("band markers missing:\n%s", page)
	}
	if !strings.Contains(page, "▲") {
		t.Error("the out-of-band bucket was not marked above the band")
	}
	if !strings.Contains(page, "·") {
		t.Error("an in-band bucket was not marked inside the band")
	}
}

type fakeLogs struct {
	records []logging.Record
	diag    logging.Diagnostics
	scopes  []logging.Scope
	stream  chan logging.Record
}

func (f *fakeLogs) LogRecords(slog.Level, string, int) []logging.Record { return f.records }
func (f *fakeLogs) Diagnostics() logging.Diagnostics                    { return f.diag }
func (f *fakeLogs) ActiveScopes() []logging.Scope                       { return f.scopes }

func (f *fakeLogs) Subscribe() (<-chan logging.Record, func()) {
	if f.stream == nil {
		f.stream = make(chan logging.Record, 8)
	}
	return f.stream, func() {}
}

func newServerWithLogs(t *testing.T, token string, m *board.Memory, logs web.LogDiagnostics) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Logs:      logs,
		Vantage:   "local",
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

func TestDiagnosticsPageShowsSetupAndRecords(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	logs := &fakeLogs{
		diag: logging.Diagnostics{
			Level: "INFO", Format: "json", File: "/data/netweather.log",
			RingRecords: 120, RingCapacity: 2000, Dropped: 3, WriteErrors: 1, Scopes: 1,
		},
		scopes: []logging.Scope{{
			ID: "sc-1", Target: "chase.com", Level: "debug",
			CreatedAt: at, ExpiresAt: at.Add(time.Hour),
		}},
		records: []logging.Record{
			{Time: at, Level: slog.LevelInfo, LevelName: "INFO", Message: "older line", Attrs: map[string]string{"target": "chase.com"}},
			{Time: at.Add(time.Minute), Level: slog.LevelWarn, LevelName: "WARN", Message: "newest line", Attrs: map[string]string{"target": "chase.com", "error": "timeout"}},
		},
	}

	ts := newServerWithLogs(t, testToken, fixture(), logs)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/diagnostics") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	for _, want := range []string{
		`data-testid="diagnostics-stats"`,
		"INFO", "json", "/data/netweather.log",
		"120 of 2000 records", "Dropped lines", ">3<", ">1<",
		"sc-1", "target=chase.com", "debug",
		"newest line", "older line", "error=timeout",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("diagnostics page missing %q", want)
		}
	}

	// Newest first: the line that explains a failure is the last one written.
	newest := strings.Index(page, "newest line")
	older := strings.Index(page, "older line")
	if newest < 0 || older < 0 || newest > older {
		t.Errorf("records are not newest-first (newest=%d older=%d)", newest, older)
	}
	// The severity is in the row's data attribute, so a reader that cannot see
	// the colour still gets it.
	if !strings.Contains(page, `data-level="WARN"`) {
		t.Error("the record row does not carry its level")
	}
}

func TestDiagnosticsPageWithoutLogs(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/diagnostics") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want the page to render without a ring", resp.StatusCode)
	}
	if !strings.Contains(page, `data-testid="diagnostics-note"`) || !strings.Contains(page, "not wired") {
		t.Fatal("an unwired ring was silent")
	}
	if strings.Contains(page, `data-testid="diagnostics-stats"`) {
		t.Error("stats rendered without a ring")
	}
}

func TestTargetDrawerShowsWhyLogLines(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	m := board.NewMemory(board.Target{
		ID: "2", Name: "Chase", Host: "chase.com", State: board.StateDown,
	})
	logs := &fakeLogs{records: []logging.Record{{
		Time: at, Level: slog.LevelWarn, LevelName: "WARN",
		Message: "probe failed", Attrs: map[string]string{"target": "chase.com", "error_class": "tcp_refused"},
	}}}

	ts := newServerWithLogs(t, testToken, m, logs)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="target-why"`) {
		t.Fatalf("Why panel missing:\n%s", page)
	}
	for _, want := range []string{"probe failed", "error_class=tcp_refused", ">Why?<"} {
		if !strings.Contains(page, want) {
			t.Errorf("Why panel missing %q", want)
		}
	}
}

func TestTargetDrawerWhyWithoutLogs(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(board.Target{ID: "2", Name: "Chase", Host: "chase.com", State: board.StateDown})
	ts := newServerWithDetails(t, testToken, m, &fakeChanges{})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="no-target-why"`) || !strings.Contains(page, "not wired") {
		t.Fatal("an unwired ring was not stated in the drawer")
	}
}

type fakeBudget struct {
	used      int64
	allowance int64
	exhausted bool
}

func (f fakeBudget) Used() int64      { return f.used }
func (f fakeBudget) Allowance() int64 { return f.allowance }
func (f fakeBudget) Exhausted() bool  { return f.exhausted }

func newServerWithBudget(t *testing.T, token string, m *board.Memory, budget web.BudgetState) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Budget:    budget,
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

func TestBoardShowsSpentEgressBudget(t *testing.T) {
	t.Parallel()

	ts := newServerWithBudget(t, testToken, fixture(), fakeBudget{
		used: 2048 << 20, allowance: 2048 << 20, exhausted: true,
	})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="budget-banner"`) {
		t.Fatalf("a spent budget was silent:\n%s", page)
	}
	for _, want := range []string{"Daily probe budget reached", "2.0 GB", "00:00 UTC"} {
		if !strings.Contains(page, want) {
			t.Errorf("budget banner missing %q", want)
		}
	}
}

func TestSpentBudgetReplacesTheStaleBadge(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "up", Name: "Chase", Host: "chase.com", State: board.StateUp},
		board.Target{ID: "down", Name: "United", Host: "united.com", State: board.StateDown},
		board.Target{
			ID: "sf", Name: "San Francisco, CA hub — city portal", Host: "www.sf.gov",
			State: board.StateBlocked, HTTPStatus: 202,
			Detail: "challenge: header:x-amzn-waf-action",
			Since:  time.Date(2026, 12, 1, 23, 12, 32, 0, time.UTC),
		},
		board.Target{
			ID: "wall", Name: "Plain wall", Host: "wall.example",
			State: board.StateBlocked, HTTPStatus: 403, Detail: "forbidden (403)",
		},
		board.Target{ID: "xn", Name: "IDN", Host: "xn.example", Country: "XN", State: board.StateUp},
		board.Target{ID: "de", Name: "German", Host: "de.example", Country: "DE", State: board.StateUp},
	)
	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Budget:    fakeBudget{used: 2048 << 20, allowance: 2048 << 20, exhausted: true},
		Verdict:   &fakeVerdict{res: verdict.Result{Verdict: verdict.Stale, Detail: "no probe in 12h0m0s (reference cadence 30s)"}},
		Token:     testToken,
		Version:   "test",
		StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if strings.Count(page, `data-testid="budget-banner"`) != 1 {
		t.Fatalf("budget banner count = %d, want 1", strings.Count(page, `data-testid="budget-banner"`))
	}
	for _, want := range []string{"Daily probe budget reached, probing resumes at 00:00 UTC", "2.0 GB of 2.0 GB"} {
		if !strings.Contains(page, want) {
			t.Errorf("budget banner missing %q", want)
		}
	}
	if strings.Contains(page, `data-testid="stale-banner"`) || strings.Contains(page, `data-verdict="STALE"`) {
		t.Fatal("a spent budget still presented STALE")
	}
	if !strings.Contains(page, ">Down<") {
		t.Fatal("a real outage was hidden while the budget is spent")
	}
	if !strings.Contains(page, ">Bot challenge<") || !strings.Contains(page, "x-amzn-waf-action") {
		t.Fatal("the AWS WAF challenge was not labeled as a bot challenge")
	}
	if !strings.Contains(page, "2026-12-01") {
		t.Fatal("the challenge tooltip omitted the date the state started")
	}
	if !strings.Contains(page, ">Blocked<") {
		t.Fatal("a non-challenge block was relabeled")
	}
	if strings.Contains(page, `src="/flag/xn.svg"`) || strings.Contains(page, `src="/flag/.svg"`) {
		t.Fatal("a missing country rendered a flag image")
	}
	if !strings.Contains(page, `data-testid="flag-missing"`) || !strings.Contains(page, `title="No flag for XN"`) {
		t.Fatal("XN did not fall back to the code without an image")
	}
	if !strings.Contains(page, `src="/flag/de.svg"`) || !strings.Contains(page, `class="favicon-inline"`) {
		t.Fatal("a known country flag or a group favicon was not rendered")
	}
}

func TestBotChallengeTileShowsTheFirstBlockedDate(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{
			ID: "sf", Name: "San Francisco, CA hub — city portal", Host: "www.sf.gov",
			State: board.StateBlocked, HTTPStatus: 202,
			Detail: "challenge: header:x-amzn-waf-action",
			Since:  time.Date(2026, 12, 1, 23, 12, 32, 0, time.UTC),
		},
		board.Target{
			ID: "plain", Name: "Plain wall", Host: "wall.example",
			State: board.StateBlocked, HTTPStatus: 403, Detail: "forbidden (403)",
			Since: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC),
		},
		board.Target{ID: "up", Name: "Up", Host: "up.example", State: board.StateUp},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if got := strings.Count(page, `data-testid="tile-first-blocked"`); got != 1 {
		t.Fatalf("visible first-blocked dates = %d, want 1 (only the bot challenge)", got)
	}
	if !strings.Contains(page, `data-testid="tile-first-blocked">since 2026-12-01 23:12 UTC`) {
		t.Fatal("the bot challenge tile did not show when the block started")
	}
	if strings.Contains(page, `data-testid="tile-first-blocked">since 2026-12-02`) {
		t.Fatal("a plain blocked tile showed a first-blocked date")
	}
	if !strings.Contains(page, ">Bot challenge</span>") {
		t.Fatal("the bot challenge label was lost")
	}
}

func TestBoardWithoutSpentBudgetHasNoBanner(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		budget web.BudgetState
	}{
		{"none configured", nil},
		{"room left", fakeBudget{used: 100 << 20, allowance: 2048 << 20}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ts := newServerWithBudget(t, testToken, fixture(), tc.budget)
			client, _ := newClient(t)
			login(t, ts, client, testToken)

			resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			page := body(t, resp)
			if strings.Contains(page, `data-testid="budget-banner"`) {
				t.Error("a banner rendered without a spent budget")
			}
		})
	}
}

type fakeIncidentProbes struct {
	rows []store.ProbeRow
	err  error
}

func (f *fakeIncidentProbes) IncidentProbes(context.Context, string, int) ([]store.ProbeRow, error) {
	return f.rows, f.err
}

func newServerWithIncidentProbes(t *testing.T, token string, m *board.Memory, history web.IncidentHistory, probes web.IncidentProbeReader) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:         m,
		Watcher:        m,
		Incidents:      history,
		IncidentProbes: probes,
		Token:          token,
		Version:        "test",
		StartedAt:      time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestIncidentDetailShowsArchivedProbes(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 11, 30, 0, 0, time.UTC)
	probes := &fakeIncidentProbes{rows: []store.ProbeRow{
		{TS: at, State: state.Down, Stage: "http", ErrorClass: "tcp_refused", LatencyMS: 0, Confidence: "high", Detail: "refused"},
		{TS: at.Add(5 * time.Minute), State: state.Up, Stage: "http", LatencyMS: 42, Confidence: "high", Detail: "200"},
	}}

	ts := newServerWithIncidentProbes(t, testToken, fixture(), incidentsFixture(), probes)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/incidents/inc-open") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="incident-probes"`) {
		t.Fatalf("archive panel missing:\n%s", page)
	}
	for _, want := range []string{"incident-probe-row", "tcp_refused", "42 ms", "Pinned from the raw probe stream"} {
		if !strings.Contains(page, want) {
			t.Errorf("archive panel missing %q", want)
		}
	}
	// Oldest first: the failure is explained by what came after it.
	if strings.Index(page, "11:30:00") > strings.Index(page, "11:35:00") {
		t.Error("archived probes are not oldest-first")
	}
}

func TestIncidentDetailWithoutArchiveStatesIt(t *testing.T) {
	t.Parallel()

	// No reader: the panel must say so rather than render an empty table.
	ts := newServerWithIncidents(t, testToken, fixture(), incidentsFixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/incidents/inc-open") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="no-incident-probes"`) ||
		!strings.Contains(page, "archive is not configured") {
		t.Fatalf("an unwired archive was silent:\n%s", page)
	}

	// A wired reader with no rows is a different, honest message.
	empty := newServerWithIncidentProbes(t, testToken, fixture(), incidentsFixture(), &fakeIncidentProbes{})
	client2, _ := newClient(t)
	login(t, empty, client2, testToken)
	resp, err = client2.Get(empty.URL + "/incidents/inc-open") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if !strings.Contains(page, "No probes were pinned around this incident") {
		t.Fatalf("an empty archive was not stated:\n%s", page)
	}
}

type fakeHealth struct {
	index ihi.Index
}

func (f *fakeHealth) Build(context.Context) ihi.Index { return f.index }

func newServerWithHealth(t *testing.T, token string, m *board.Memory, health web.HealthIndex) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Health:    health,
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

func TestBoardShowsIHIChip(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	health := &fakeHealth{index: ihi.Index{
		Score: 82.4,
		Parts: []ihi.Part{
			{Name: "Own health", Score: 90, Weight: 0.7, At: at},
			{Name: "External outage severity", Score: 60, Weight: 0.3, At: at},
		},
		Dropped: []ihi.Dropped{{Name: "BGP stability", Reason: "stale"}},
	}}

	ts := newServerWithHealth(t, testToken, fixture(), health)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="atlas-ihi-chip"`) || !strings.Contains(page, `data-score="82"`) ||
		!strings.Contains(page, "Health index") {
		t.Fatalf("atlas summary chip missing:\n%s", page)
	}
	if strings.Contains(page, ">IHI ") || strings.Contains(page, ">IHI -</a>") {
		t.Error("the chip label is still the bare IHI acronym")
	}
	if !strings.Contains(page, `href="#atlas-ihi"`) || !strings.Contains(page, `id="atlas-ihi"`) {
		t.Error("the chip does not link to the health index section")
	}
	if !strings.Contains(page, `data-testid="atlas-ihi-explainer"`) ||
		!strings.Contains(page, "Higher is healthier") ||
		!strings.Contains(page, "external outages") ||
		!strings.Contains(page, "does not open an incident") {
		t.Error("the atlas does not explain what the health index measures")
	}

	// The page carries the number, the weights, the evidence time, and what
	// was left out.
	resp, err = client.Get(ts.URL + "/ihi") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	for _, want := range []string{
		`data-testid="ihi-score"`, "Health index <b>82</b>",
		`data-testid="ihi-explainer"`, "Higher is healthier", "external outages",
		`data-testid="ihi-parts"`, "Own health", "90", "70%", "12:00 UTC",
		`data-testid="ihi-dropped"`, "BGP stability", "stale",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("ihi page missing %q", want)
		}
	}
}

func TestBoardAndIHIPageWithoutAnIndex(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body(t, resp), `data-testid="ihi-chip"`) {
		t.Error("a chip rendered without an index")
	}

	// A configured index with nothing scoreable says so rather than showing 0.
	empty := newServerWithHealth(t, testToken, fixture(), &fakeHealth{})
	client2, _ := newClient(t)
	login(t, empty, client2, testToken)
	resp, err = client2.Get(empty.URL + "/ihi") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="ihi-empty"`) || !strings.Contains(page, "No component could be scored") {
		t.Fatalf("an empty index was not stated:\n%s", page)
	}
}

type fakeVerdict struct {
	res verdict.Result
}

func (f *fakeVerdict) Build(context.Context) verdict.Result { return f.res }

func newServerWithVerdict(t *testing.T, token string, m *board.Memory, v web.VerdictSource) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Verdict:   v,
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

func TestBoardShowsTheGlobalVerdict(t *testing.T) {
	t.Parallel()

	ts := newServerWithVerdict(t, testToken, fixture(), &fakeVerdict{res: verdict.Result{
		Verdict: verdict.Local, Detail: "2 of 3 reference targets failing; this is likely your path",
	}})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="verdict"`) || !strings.Contains(page, `data-verdict="LOCAL"`) {
		t.Fatalf("verdict badge missing:\n%s", page)
	}
	if !strings.Contains(page, "2 of 3 reference targets failing") {
		t.Error("the verdict detail is not carried in the title")
	}
	// A LOCAL verdict is not a stale monitor, so no staleness banner.
	if strings.Contains(page, `data-testid="stale-banner"`) {
		t.Error("a LOCAL verdict rendered the staleness banner")
	}
}

func TestStaleVerdictRaisesAProminentBanner(t *testing.T) {
	t.Parallel()

	ts := newServerWithVerdict(t, testToken, fixture(), &fakeVerdict{res: verdict.Result{
		Verdict: verdict.Stale, Detail: "no probe in 4m0s (reference cadence 30s)",
	}})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="stale-banner"`) || !strings.Contains(page, "not probing") {
		t.Fatalf("STALE did not raise a banner:\n%s", page)
	}
	if !strings.Contains(page, "no probe in 4m0s") {
		t.Error("the banner does not explain the lateness")
	}
}

func TestBoardWithoutAVerdictShowsNoBadge(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if strings.Contains(page, `data-testid="verdict"`) {
		t.Fatal("a verdict badge rendered without a source")
	}
}

type fakeAnomalies struct {
	rows []store.Anomaly
	err  error
}

func (f *fakeAnomalies) Anomalies(context.Context, int) ([]store.Anomaly, error) {
	return f.rows, f.err
}

func newServerWithAnomalies(t *testing.T, token string, m *board.Memory, anomalies web.AnomalyReader) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Anomalies: anomalies,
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

func TestBoardShowsTheCoverageAdvisory(t *testing.T) {
	at := time.Now().UTC().Add(-30 * time.Minute)
	ts := newServerWithAnomalies(t, testToken, fixture(), &fakeAnomalies{rows: []store.Anomaly{
		{
			TS: at, Scope: "sector", ScopeValue: "airline", Kind: "coverage_drop",
			Observed: 0.42, Baseline: 0.95, Buckets: 2,
		},
	}})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="coverage-advisory"`) {
		t.Fatalf("coverage advisory missing:\n%s", page)
	}
	for _, want := range []string{"sector airline", "42%", "95%", "visibility loss, not an outage"} {
		if !strings.Contains(page, want) {
			t.Errorf("coverage advisory missing %q", want)
		}
	}
}

func TestBoardOmitsStaleAndNonCoverageAdvisories(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name string
		rows []store.Anomaly
	}{
		{"a health drop is not a coverage advisory", []store.Anomaly{
			{TS: now.Add(-10 * time.Minute), Scope: "global", Kind: "health_drop", Observed: 0.5, Baseline: 0.9},
		}},
		{"an old coverage drop is history", []store.Anomaly{
			{TS: now.Add(-12 * time.Hour), Scope: "global", Kind: "coverage_drop", Observed: 0.1, Baseline: 0.9},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ts := newServerWithAnomalies(t, testToken, fixture(), &fakeAnomalies{rows: tc.rows})
			client, _ := newClient(t)
			login(t, ts, client, testToken)

			resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(body(t, resp), `data-testid="coverage-advisory"`) {
				t.Error("an advisory rendered where it should not")
			}
		})
	}
}

func TestLocalVerdictMutesDownTiles(t *testing.T) {
	t.Parallel()

	ts := newServerWithVerdict(t, testToken, fixture(), &fakeVerdict{res: verdict.Result{
		Verdict: verdict.Local, Detail: "2 of 3 reference targets failing; this is likely your path",
	}})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	// united.com is DOWN in the fixture; the tile keeps its state and gains the
	// local-path presentation.
	if !strings.Contains(page, `data-testid="local-path"`) || !strings.Contains(page, "your connection") {
		t.Fatalf("a LOCAL verdict did not mute the down tile:\n%s", page)
	}
	if !strings.Contains(page, "local-path") {
		t.Error("the tile does not carry the local-path class")
	}
	// The confirmed state is unchanged.
	if !strings.Contains(page, `data-target="united.com"`) {
		t.Error("the down target disappeared from the board")
	}

	// Without LOCAL the tile is not muted.
	ok := newServerWithVerdict(t, testToken, fixture(), &fakeVerdict{res: verdict.Result{
		Verdict: verdict.OK, Detail: "within the baseline band",
	}})
	client2, _ := newClient(t)
	login(t, ok, client2, testToken)
	resp, err = client2.Get(ok.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body(t, resp), `data-testid="local-path"`) {
		t.Error("an OK verdict muted a down tile")
	}
}

func TestCoveragePanelMarksTheLowCoverageBand(t *testing.T) {
	cov := &fakeCoverage{cov: store.Coverage{
		Totals: store.CoverageTotals{Total: 35, Measurable: 24, Unmeasurable: 11},
		Sectors: []store.CoverageBucket{
			{Kind: "sector", Value: "airline", Total: 10, Measurable: 2, Unmeasurable: 8},
			{Kind: "sector", Value: "cloud", Total: 25, Measurable: 22, Unmeasurable: 3},
		},
	}}
	ts := newServerWithCoverage(t, fixture(), cov)
	client, _ := newClient(t)

	resp, err := client.Get(ts.URL + "/coverage") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("coverage low-band status = %d, body=%q", resp.StatusCode, page)
	}

	// Only the 2-of-10 sector is in the documented middle band; the 22-of-25
	// sector clears both the ratio and the absolute floor.
	if got := strings.Count(page, `data-testid="low-coverage"`); got != 1 {
		t.Fatalf("low-coverage markers = %d, want 1, body=%q", got, page)
	}
	if !strings.Contains(page, `class="low-coverage"`) {
		t.Error("the low-coverage row does not carry the hatch class")
	}
	// The markup names the band in text, not only in colour.
	if !strings.Contains(page, ">low</span>") {
		t.Error("the badge does not say low")
	}
}

type fakeVantageStates struct {
	rows []store.VantageState
	err  error
}

func (f *fakeVantageStates) TargetVantages(context.Context, string) ([]store.VantageState, error) {
	return f.rows, f.err
}

func newServerWithVantages(t *testing.T, token string, m *board.Memory, v web.VantageStates) *httptest.Server {
	t.Helper()
	return newServerWithVantagesAt(t, token, m, v, "local")
}

func newServerWithVantagesAt(t *testing.T, token string, m *board.Memory, v web.VantageStates, vantage string) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Vantages:  v,
		Vantage:   vantage,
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

func TestTargetDrawerShowsRegionalDisagreement(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	states := &fakeVantageStates{rows: []store.VantageState{
		{ID: "local", Kind: "direct", Role: "primary", State: "down", Since: at},
		{ID: "tor-1", Kind: "socks5", Role: "corroboration", State: "up", Since: at},
	}}
	ts := newServerWithVantages(t, testToken, fixture(), states)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="target-vantages"`) {
		t.Fatalf("vantages panel missing:\n%s", page)
	}
	for _, want := range []string{"local", "tor-1", "corroboration"} {
		if !strings.Contains(page, want) {
			t.Errorf("vantages panel missing %q", want)
		}
	}
	if !strings.Contains(page, `data-testid="regional-note"`) ||
		!strings.Contains(page, "regional path problem") {
		t.Fatalf("a down/up split was not called regional:\n%s", page)
	}
}

func TestTargetDrawerWithoutVantageComparison(t *testing.T) {
	t.Parallel()

	// No reader: the panel states that comparison is not configured instead of
	// rendering an empty table.
	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="regional-note"`) ||
		!strings.Contains(page, "not configured") {
		t.Fatalf("an unwired comparison was silent:\n%s", page)
	}
}

func TestTargetDrawerShowsAgreeingVantagesQuietly(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	states := &fakeVantageStates{rows: []store.VantageState{
		{ID: "local", Role: "primary", State: "down", Since: at},
		{ID: "tor-1", Role: "corroboration", State: "down", Since: at},
	}}
	ts := newServerWithVantages(t, testToken, fixture(), states)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if strings.Contains(page, "regional path problem") {
		t.Fatal("agreeing vantages were called regional")
	}
}

func TestTargetDrawerShowsMeasurabilityPerVantage(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	reason := `<script>alert("wall")</script>`
	states := &fakeVantageStates{rows: []store.VantageState{
		// A missing or empty flag on the primary reads as ok.
		{ID: "local", Kind: "direct", Role: "primary", State: "down", Since: at},
		{
			ID: "tor-us", Kind: "socks5", Role: "corroboration", State: "blocked",
			Since: at, Measurability: "unmeasurable", MeasurabilityReason: reason,
		},
	}}
	ts := newServerWithVantages(t, testToken, fixture(), states)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, "<th scope=\"col\">Measurability</th>") {
		t.Fatalf("the vantages table has no measurability column:\n%s", page)
	}
	localStart := strings.Index(page, `data-vantage="local"`)
	torStart := strings.Index(page, `data-vantage="tor-us"`)
	if localStart < 0 || torStart < 0 {
		t.Fatalf("vantage rows missing:\n%s", page)
	}
	localEnd := strings.Index(page[localStart:], "</tr>")
	if localEnd < 0 {
		t.Fatalf("primary row did not close:\n%s", page)
	}
	localRow := page[localStart : localStart+localEnd]
	if !strings.Contains(localRow, `data-measurability="ok"`) {
		t.Errorf("primary row did not read as ok:\n%s", localRow)
	}
	if strings.Contains(localRow, "unmeasurable") {
		t.Errorf("primary row inherited another vantage's calibration:\n%s", localRow)
	}

	torEnd := strings.Index(page[torStart:], "</tr>")
	if torEnd < 0 {
		t.Fatalf("tor row did not close:\n%s", page)
	}
	torRow := page[torStart : torStart+torEnd]
	if !strings.Contains(torRow, `data-measurability="unmeasurable"`) {
		t.Errorf("tor row did not carry its calibration:\n%s", torRow)
	}
	if !strings.Contains(torRow, "&lt;script&gt;") || strings.Contains(torRow, reason) {
		t.Errorf("the reason was not HTML escaped:\n%s", torRow)
	}

	// A corroborating badge cannot replace the primary state heading.
	if !strings.Contains(page, `data-testid="target-state">Down`) {
		t.Errorf("the primary state heading changed:\n%s", page)
	}
}

func TestBoardQuietSectionNamesTheViewVantage(t *testing.T) {
	t.Parallel()

	wall := func(measurability string) *board.Memory {
		return board.NewMemory(board.Target{
			ID: "1", Name: "Wall", Host: "wall.example", Sector: "banking",
			State: board.StateBlocked, Measurability: measurability,
		})
	}

	// The local view keeps a target that only Tor cannot measure.
	local := newServerWithVantagesAt(t, testToken, wall("ok"), nil, "local")
	client, _ := newClient(t)
	login(t, local, client, testToken)
	resp, err := client.Get(local.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if strings.Contains(page, `data-sector="unmeasurable"`) {
		t.Fatalf("the local view moved a measureable target into the quiet section:\n%s", page)
	}
	if !strings.Contains(page, `data-sector="banking"`) {
		t.Fatalf("the local view lost the target's normal group:\n%s", page)
	}

	// The Tor view names itself in the quiet section instead of reading as a
	// global give up.
	tor := newServerWithVantagesAt(t, testToken, wall("unmeasurable"), nil, "tor-us")
	client, _ = newClient(t)
	login(t, tor, client, testToken)
	resp, err = client.Get(tor.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if !strings.Contains(page, `data-sector="unmeasurable"`) {
		t.Fatalf("the Tor view did not use its own calibration:\n%s", page)
	}
	if !strings.Contains(page, "Unmeasurable on tor-us") {
		t.Fatalf("the quiet section did not name the view vantage:\n%s", page)
	}
	if strings.Contains(page, "Unmeasurable on local") {
		t.Fatalf("the quiet section named another vantage:\n%s", page)
	}
}

type fakeFleet struct {
	health store.FleetHealth
	err    error
}

func (f *fakeFleet) FleetHealth(context.Context, string, time.Time) (store.FleetHealth, error) {
	return f.health, f.err
}

func newServerWithFleet(t *testing.T, token string, m *board.Memory, fleet web.FleetReader) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Fleet:     fleet,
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

func TestBoardShowsTheFleetHealthLine(t *testing.T) {
	t.Parallel()

	fleet := &fakeFleet{health: store.FleetHealth{
		Healthy: 0.75, Judged: 4, Total: 5, Unmeasurable: 1,
		LastProbe: time.Now().Add(-12 * time.Second),
		Band:      true, Lower: 0.70, Upper: 0.80,
		Samples: 28, Window: 28, Widened: true,
	}}
	ts := newServerWithFleet(t, testToken, fixture(), fleet)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="fleet-health"`) {
		t.Fatalf("fleet line missing:\n%s", page)
	}
	for _, want := range []string{
		"Health", "75.0%", `data-testid="fleet-band"`, "70.0-80.0%",
		"widened for low coverage", "5 targets", "1 unmeasurable", "last cycle",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("fleet line missing %q", want)
		}
	}
}

func TestBoardFleetLineSaysLearningInteraction(t *testing.T) {
	t.Parallel()

	fleet := &fakeFleet{health: store.FleetHealth{
		Healthy: 1, Judged: 1, Total: 1,
		LastProbe: time.Now().Add(-5 * time.Second),
		Samples:   3, Window: 28,
	}}
	ts := newServerWithFleet(t, testToken, fixture(), fleet)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="fleet-learning"`) ||
		!strings.Contains(page, "learning 3/28 baseline samples") {
		t.Fatalf("a young baseline did not say learning:\n%s", page)
	}
	if strings.Contains(page, `data-testid="fleet-band"`) {
		t.Error("a learning baseline drew a band")
	}
}

func TestBoardFleetLineAbsentOrEmpty(t *testing.T) {
	t.Parallel()

	// No reader: no line at all, and no note pretending one exists.
	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)
	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if strings.Contains(page, `data-testid="fleet-health"`) || strings.Contains(page, `data-testid="fleet-note"`) {
		t.Fatal("an unwired fleet reader rendered a line")
	}

	// A configured reader with nothing judgeable states it rather than 0%.
	empty := newServerWithFleet(t, testToken, fixture(), &fakeFleet{})
	client2, _ := newClient(t)
	login(t, empty, client2, testToken)
	resp, err = client2.Get(empty.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if !strings.Contains(page, `data-testid="fleet-note"`) ||
		!strings.Contains(page, "No judgeable targets yet") {
		t.Fatalf("an empty fleet was not stated:\n%s", page)
	}
}

func TestCoveragePanelShowsTheConcentrationBlock(t *testing.T) {
	cov := &fakeCoverage{cov: store.Coverage{
		Totals: store.CoverageTotals{Total: 35, Measurable: 24, Unmeasurable: 11},
		Concentration: store.CoverageConcentration{
			ASNCount: 12, CountryCount: 7,
			TopASN: 13335, TopASNName: "Cloudflare", TopASNShare: 0.143, Top10Share: 0.412,
			SingleAnchor: 3, ThinSectors: 2,
		},
	}}
	ts := newServerWithCoverage(t, fixture(), cov)
	client, _ := newClient(t)

	resp, err := client.Get(ts.URL + "/coverage") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("coverage concentration status = %d, body=%q", resp.StatusCode, page)
	}

	for _, want := range []string{
		`data-testid="coverage-concentration"`,
		`data-testid="concentration-asns"`, "ASNs: 12",
		`data-testid="concentration-countries"`, "Countries: 7",
		`data-testid="top-asn-share"`, "14.3%", "AS13335 Cloudflare",
		`data-testid="top10-share"`, "41.2%",
		`data-testid="single-anchor"`, "3 countries have a single anchor",
		`data-testid="thin-sectors"`, "2 sectors below 50% measurable",
		`data-testid="coverage-unmeasurable"`, "11 targets are unmeasurable",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("coverage block missing %q, body=%q", want, page)
		}
	}
}

func newServerWithTorBudget(t *testing.T, token string, m *board.Memory, tor web.BudgetState) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		TorBudget: tor,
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

func TestBoardShowsTheTorBudget(t *testing.T) {
	t.Parallel()

	ts := newServerWithTorBudget(t, testToken, fixture(), fakeBudget{
		used: 12 << 20, allowance: 50 << 20,
	})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-testid="tor-budget"`) {
		t.Fatalf("a configured Tor budget was silent:\n%s", page)
	}
	for _, want := range []string{"Tor budget:", "12 MB", "50 MB", "left"} {
		if !strings.Contains(page, want) {
			t.Errorf("Tor budget line missing %q", want)
		}
	}
}

func TestBoardShowsASpentTorBudget(t *testing.T) {
	t.Parallel()

	ts := newServerWithTorBudget(t, testToken, fixture(), fakeBudget{
		used: 50 << 20, allowance: 50 << 20, exhausted: true,
	})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, "Tor budget spent") ||
		!strings.Contains(page, "paused until 00:00 UTC") {
		t.Fatalf("a spent Tor budget was not stated:\n%s", page)
	}
}

func TestBoardWithoutTorHasNoTorBudgetLine(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body(t, resp), `data-testid="tor-budget"`) {
		t.Fatal("a Tor budget line rendered without Tor")
	}
}

func TestLoginHasAGlobalAttemptCap(t *testing.T) {
	t.Parallel()

	m := fixture()
	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Token:     testToken,
		Version:   "test",
		StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}

	post := func(from int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("token=wrong"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "192.0.2." + strconv.Itoa(from) + ":1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Thirty distinct clients each spend one attempt: no per-client allowance
	// is exhausted, and the process-wide allowance is exactly spent.
	for i := 1; i <= 30; i++ {
		if rec := post(i); rec.Code == http.StatusTooManyRequests {
			t.Fatalf("client %d was capped early", i)
		}
	}
	rec := post(31)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("31st client = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("the global cap had no Retry-After")
	}
}

func TestBoardCollapsesTargetsMarkedUnmeasurable(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{
			ID: "1", Name: "Wall", Host: "wall.example", Sector: "banking",
			State: board.StateBlocked, Measurability: "unmeasurable",
		},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	if !strings.Contains(page, `data-sector="unmeasurable"`) {
		t.Fatalf("a bot-walled target stayed in its sector:\n%s", page)
	}
	if !strings.Contains(page, `data-target="wall.example"`) {
		t.Fatal("the target disappeared from the board")
	}
	if strings.Contains(page, `data-sector="banking"`) {
		t.Fatal("the banking sector still holds a permanently unmeasurable target")
	}

	// The summary counts the same way the section does: unmeasurable once,
	// not blocked plus unmeasurable.
	if !strings.Contains(page, `data-testid="count-unmeasurable"`) {
		t.Fatal("the summary did not count the target as unmeasurable")
	}
	if strings.Contains(page, `data-testid="count-blocked"`) {
		t.Fatal("the summary still counted the target as blocked")
	}
}

func TestTargetDrawerSaysYouVersusOfficial(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		state board.State
		event bool
		want  bool
	}{
		{"down but the provider reports nothing", board.StateDown, false, true},
		{"blocked but the provider reports nothing", board.StateBlocked, false, true},
		{"down with a provider incident", board.StateDown, true, false},
		{"healthy with a quiet provider", board.StateUp, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := board.NewMemory(board.Target{
				ID: "2", Name: "Chase", Host: "chase.com", State: tc.state,
				StatusURL: "https://status.chase.com",
			})
			provider := &fakeProvider{}
			if tc.event {
				at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
				provider.events = []store.ExternalEvent{{
					ID: 1, Feed: "statuspage", ExternalID: "status.chase.com:inc-1",
					Kind: "statuspage", Severity: 0.8, StartedAt: at, ObservedAt: at,
				}}
			}

			ts := newServerWithProvider(t, testToken, m, provider)
			client, _ := newClient(t)
			login(t, ts, client, testToken)

			resp, err := client.Get(ts.URL + "/targets/2") //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			page := body(t, resp)

			has := strings.Contains(page, `data-testid="compare-verdict"`)
			if has != tc.want {
				t.Fatalf("compare sentence present = %v, want %v:\n%s", has, tc.want, page)
			}
			if tc.want && !strings.Contains(page, "official status: operational") {
				t.Fatal("the sentence does not name the official status")
			}
		})
	}
}

func TestBoardShowsWhatsHappening(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	history := &fakeIncidentHistory{items: []store.Incident{{
		ID: "inc-open", OpenedAt: at, Verdict: "INCIDENT",
		Scope: "sector", ScopeValue: "airline",
		Headline: "5 of 6 airline targets failing", Confidence: "high",
	}}}
	ts := newServerWithIncidents(t, testToken, fixture(), history)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	for _, want := range []string{
		`data-testid="whats-happening"`, `href="/incidents/inc-open"`,
		"5 of 6 airline targets failing", "sector airline",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("what's happening missing %q", want)
		}
	}

	// A configured log with nothing open says so.
	empty := newServerWithIncidents(t, testToken, fixture(), &fakeIncidentHistory{})
	client2, _ := newClient(t)
	login(t, empty, client2, testToken)
	resp, err = client2.Get(empty.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if !strings.Contains(page, `data-testid="happening-note"`) ||
		!strings.Contains(page, "No open incidents.") {
		t.Fatalf("an empty incident log was not stated:\n%s", page)
	}

	// An unwired log is a different statement.
	bare := newServer(t, testToken, fixture())
	client3, _ := newClient(t)
	login(t, bare, client3, testToken)
	resp, err = client3.Get(bare.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if !strings.Contains(page, `data-testid="happening-note"`) ||
		!strings.Contains(page, "not configured") {
		t.Fatalf("an unwired incident log was silent:\n%s", page)
	}
}

func TestLoginLimiterTrustsOnlyConfiguredProxies(t *testing.T) {
	t.Parallel()

	build := func(t *testing.T, trusted []netip.Prefix) http.Handler {
		t.Helper()

		m := fixture()
		h, err := web.New(web.Deps{
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			Source:         m,
			Watcher:        m,
			Token:          testToken,
			Version:        "test",
			StartedAt:      time.Now(),
			TrustedProxies: trusted,
		})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}

	post := func(h http.Handler, remote, forward string) int {
		t.Helper()

		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("token=wrong"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if forward != "" {
			req.Header.Set("X-Forwarded-For", forward)
		}
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	// Behind a trusted proxy, each client address gets its own allowance: six
	// distinct clients are not capped, and the sixth attempt from any one of
	// them is. A CSRF-less attempt reaches the limiter first, so a non-429
	// here is the ordinary 400 the form returns.
	trusting := build(t, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")})
	for i := 1; i <= 6; i++ {
		client := "198.51.100." + strconv.Itoa(i)
		if code := post(trusting, "10.0.0.2:443", client); code == http.StatusTooManyRequests {
			t.Fatalf("trusted client %s was capped early", client)
		}
	}
	for i := 2; i <= 5; i++ {
		if code := post(trusting, "10.0.0.2:443", "198.51.100.1"); code == http.StatusTooManyRequests {
			t.Fatalf("trusted client attempt %d was capped early", i)
		}
	}
	if code := post(trusting, "10.0.0.2:443", "198.51.100.1"); code != http.StatusTooManyRequests {
		t.Fatalf("sixth attempt from one trusted client = %d, want 429", code)
	}

	// From an untrusted peer the header is ignored, so six different claims
	// share one bucket and the sixth is capped.
	untrusting := build(t, nil)
	for i := 1; i <= 5; i++ {
		client := "198.51.100." + strconv.Itoa(i)
		if code := post(untrusting, "203.0.113.9:443", client); code == http.StatusTooManyRequests {
			t.Fatalf("attempt %d from an untrusted peer was capped early", i)
		}
	}
	if code := post(untrusting, "203.0.113.9:443", "198.51.100.6"); code != http.StatusTooManyRequests {
		t.Fatalf("sixth distinct claim from one untrusted peer = %d, want 429", code)
	}
}

func TestBoardDoesNotShowTheInsecureTransportBanner(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, resp); strings.Contains(page, `data-testid="insecure-transport"`) {
		t.Fatalf("a plaintext board drew the transport warning:\n%s", page)
	}
}

func TestLoginRejectsAnOversizedBody(t *testing.T) {
	t.Parallel()

	m := fixture()
	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Token:     testToken,
		Version:   "test",
		StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Just over the 8 KiB action-body cap.
	body := "token=" + strings.Repeat("x", 9<<10)
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "192.0.2.10:1234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an oversized form", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Malformed form") {
		t.Fatalf("the oversized body was not stated as malformed:\n%s", rec.Body)
	}
}

func TestBoardShowsTheNoAuthBanner(t *testing.T) {
	t.Parallel()

	// No token is anonymous mode: the page must say that anyone who can reach
	// it can read and act on the board (NETWORKING.md §7.1).
	open := newServer(t, "", fixture())
	client, _ := newClient(t)
	resp, err := client.Get(open.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-testid="no-auth"`) {
		t.Fatalf("an unauthenticated board did not say so:\n%s", page)
	}

	// A token removes the banner; the same page is then behind a login.
	locked := newServer(t, testToken, fixture())
	client2, _ := newClient(t)
	login(t, locked, client2, testToken)
	resp, err = client2.Get(locked.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, resp); strings.Contains(page, `data-testid="no-auth"`) {
		t.Fatal("an authenticated board drew the no-auth banner")
	}
}

type fakeVantageChanges struct {
	change store.VantageChange
	ok     bool
	err    error
}

func (f *fakeVantageChanges) LatestVantageChange(context.Context) (store.VantageChange, bool, error) {
	return f.change, f.ok, f.err
}

func newServerWithVantageChanges(t *testing.T, changes web.VantageChangeReader) *httptest.Server {
	t.Helper()

	m := fixture()
	h, err := web.New(web.Deps{
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:         m,
		Watcher:        m,
		VantageChanges: changes,
		Token:          testToken,
		Version:        "test",
		StartedAt:      time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestBoardSaysWhenTheEgressMoved(t *testing.T) {
	t.Parallel()

	now := time.Now()
	cases := []struct {
		name   string
		reader web.VantageChangeReader
		want   bool
	}{
		{
			name: "a recent move is stated",
			reader: &fakeVantageChanges{ok: true, change: store.VantageChange{
				At: now.Add(-5 * time.Minute), Previous: "203.0.113.9,AS7922,US",
				Current: "198.51.100.4,AS9009,NL",
			}},
			want: true,
		},
		{
			name: "an old move has expired",
			reader: &fakeVantageChanges{ok: true, change: store.VantageChange{
				At: now.Add(-25 * time.Hour), Previous: "203.0.113.9,AS7922,US",
				Current: "198.51.100.4,AS9009,NL",
			}},
			want: false,
		},
		{
			name:   "a failed read is silent",
			reader: &fakeVantageChanges{err: errors.New("db down")},
			want:   false,
		},
		{name: "no reader", reader: nil, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ts := newServerWithVantageChanges(t, tc.reader)
			client, _ := newClient(t)
			login(t, ts, client, testToken)
			resp, err := client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			page := body(t, resp)
			has := strings.Contains(page, `data-testid="vantage-change"`)
			if has != tc.want {
				t.Fatalf("vantage banner present = %v, want %v:\n%s", has, tc.want, page)
			}
			if !tc.want {
				return
			}
			for _, want := range []string{
				"Your egress changed", "AS7922 → AS9009", "US → NL", "Baselines reset",
			} {
				if !strings.Contains(page, want) {
					t.Errorf("vantage banner missing %q", want)
				}
			}
		})
	}
}

func TestSSESnapshotCoversAPreConnectChange(t *testing.T) {
	t.Parallel()

	m := fixture()
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	// The page has rendered; the change lands before the stream connects.
	// Without a snapshot it would be inside the baseline and never sent.
	m.Set("2", board.StateUp)

	streamClient := &http.Client{Jar: client.Jar} // no timeout: the stream stays open
	resp, err := streamClient.Get(ts.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()

	waitForLine(t, lines, "retry:", 5*time.Second)
	waitForLine(t, lines, "event: snapshot", 5*time.Second)

	deadline := time.After(5 * time.Second)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("stream closed before the snapshot data")
			}
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			if !strings.Contains(line, `"target":"united.com"`) ||
				!strings.Contains(line, `"state":"up"`) {
				t.Fatalf("snapshot did not carry the pre-connect state: %s", line)
			}
			return
		case <-deadline:
			t.Fatal("timed out waiting for the snapshot data")
		}
	}
}
