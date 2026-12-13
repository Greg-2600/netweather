package metrics_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/metrics"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

type fakeSource struct {
	counts    map[state.State]int
	open      int
	fleet     store.FleetStats
	feeds     []store.FeedState
	countsErr error
	openErr   error
	fleetErr  error
	feedsErr  error
}

func (f *fakeSource) StateCounts(context.Context, string) (map[state.State]int, error) {
	return f.counts, f.countsErr
}

func (f *fakeSource) OpenIncidentCount(context.Context) (int, error) {
	return f.open, f.openErr
}

func (f *fakeSource) FleetStats(context.Context, string) (store.FleetStats, error) {
	return f.fleet, f.fleetErr
}

func (f *fakeSource) FeedStates(context.Context) ([]store.FeedState, error) {
	return f.feeds, f.feedsErr
}

func scrape(t *testing.T, src metrics.Source) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	metrics.Handler(src, "local").ServeHTTP(rec, req)
	return rec
}

func TestExposition(t *testing.T) {
	t.Parallel()

	src := &fakeSource{
		counts: map[state.State]int{
			state.Down: 3, state.Up: 7, state.Blocked: 2, state.Degraded: 1,
		},
		open: 2,
		fleet: store.FleetStats{
			ByClass:            map[string]int{"service": 6, "country": 2},
			Total:              8,
			EffectivePerSecond: 0.25,
			Blocked:            2,
			Unmeasurable:       1,
			ASNCount:           3,
			CountryCount:       4,
			TopASN:             13335,
			TopASNName:         "Cloudflare, Inc.",
			TopASNCount:        4,
			TopASNShare:        0.5,
		},
	}
	rec := scrape(t, src)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("Content-Type = %q", ct)
	}

	body := rec.Body.String()
	for _, want := range []string{
		`netweather_targets{state="down"} 3`,
		`netweather_targets{state="up"} 7`,
		`netweather_targets{state="blocked"} 2`,
		`netweather_targets{state="degraded"} 1`,
		`netweather_targets{state="unknown"} 0`,
		"netweather_incidents_open 2",
		"# TYPE netweather_targets gauge",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("exposition missing %q:\n%s", want, body)
		}
	}

	// No per-target labels, ever.
	if strings.Contains(body, "host=") || strings.Contains(body, "target=") {
		t.Fatalf("per-target labels leaked into metrics:\n%s", body)
	}
}

func TestFeedFreshnessExposition(t *testing.T) {
	t.Parallel()

	lastOK := time.Date(2026, 12, 13, 9, 30, 0, 0, time.UTC)
	src := &fakeSource{feeds: []store.FeedState{
		// Deliberately unsorted: the exposition orders rows by feed name.
		{Feed: "radar", ConsecutiveFailures: 3},
		{Feed: "ioda", LastOKAt: lastOK, ConsecutiveFailures: 2},
	}}
	body := scrape(t, src).Body.String()

	for _, want := range []string{
		"# TYPE netweather_feed_last_success_timestamp_seconds gauge",
		"# TYPE netweather_feed_consecutive_failures gauge",
		`netweather_feed_last_success_timestamp_seconds{feed="ioda"} 1797154200`,
		`netweather_feed_consecutive_failures{feed="ioda"} 2`,
		// A feed that has never succeeded reports 0, not an invented time.
		`netweather_feed_last_success_timestamp_seconds{feed="radar"} 0`,
		`netweather_feed_consecutive_failures{feed="radar"} 3`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("exposition missing %q:\n%s", want, body)
		}
	}
	if strings.Index(body, `feed="ioda"`) > strings.Index(body, `feed="radar"`) {
		t.Errorf("feed rows are not ordered by name:\n%s", body)
	}
}

func TestFeedFreshnessReadsStoreState(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "feed-metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	now := time.Date(2026, 12, 13, 9, 30, 0, 0, time.UTC)
	if err := st.RecordFeedSuccess(ctx, "ioda", now); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordFeedFailure(ctx, "ioda", "503 from upstream", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	// A feed with only failures has never succeeded: its timestamp is 0.
	if err := st.RecordFeedFailure(ctx, "radar", "timeout", now); err != nil {
		t.Fatal(err)
	}

	body := scrape(t, st).Body.String()
	for _, want := range []string{
		`netweather_feed_last_success_timestamp_seconds{feed="ioda"} 1797154200`,
		`netweather_feed_consecutive_failures{feed="ioda"} 1`,
		`netweather_feed_last_success_timestamp_seconds{feed="radar"} 0`,
		`netweather_feed_consecutive_failures{feed="radar"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("exposition missing %q:\n%s", want, body)
		}
	}
}

func TestStoreFailureIsUnavailable(t *testing.T) {
	t.Parallel()

	rec := scrape(t, &fakeSource{countsErr: errors.New("db down")})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}

	rec = scrape(t, &fakeSource{openErr: errors.New("db down")})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("open count failure status = %d, want 503", rec.Code)
	}

	rec = scrape(t, &fakeSource{feedsErr: errors.New("db down")})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("feed state failure status = %d, want 503", rec.Code)
	}
}

func TestZeroCountsStillExposeEveryState(t *testing.T) {
	t.Parallel()

	body := scrape(t, &fakeSource{}).Body.String()
	for _, s := range []string{"up", "up_reachability", "degraded", "down", "blocked", "unknown", "config_error", "unmeasurable"} {
		if !strings.Contains(body, `state="`+s+`"`) {
			t.Errorf("state %q missing from exposition", s)
		}
	}
}

func TestReusedScratchDoesNotLeakPreviousScrape(t *testing.T) {
	t.Parallel()

	first := &fakeSource{fleet: store.FleetStats{
		ByClass: map[string]int{"alpha": 1},
		TopASN:  64500, TopASNName: "First, Inc.", TopASNShare: 0.25,
	}}
	if body := scrape(t, first).Body.String(); !strings.Contains(body, `class="alpha"`) {
		t.Fatalf("first scrape missing its class:\n%s", body)
	}

	second := &fakeSource{fleet: store.FleetStats{
		ByClass: map[string]int{"beta": 2},
	}}
	body := scrape(t, second).Body.String()
	if strings.Contains(body, "alpha") || strings.Contains(body, "First") {
		t.Fatalf("second scrape reused the first scratch contents:\n%s", body)
	}
	if !strings.Contains(body, `class="beta"`) {
		t.Fatalf("second scrape missing its class:\n%s", body)
	}
}

func TestExpositionQuotesLabels(t *testing.T) {
	t.Parallel()

	src := &fakeSource{fleet: store.FleetStats{
		ByClass: map[string]int{"odd\"class\\name": 1},
		TopASN:  64500, TopASNName: "Odd \"Name\"", TopASNShare: 1,
	}}
	body := scrape(t, src).Body.String()
	for _, want := range []string{
		`netweather_targets_class{class="odd\"class\\name"} 1`,
		`netweather_top_asn{asn="64500",name="Odd \"Name\""} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("exposition missing %q:\n%s", want, body)
		}
	}
}

func TestUnmeasurableGaugeUsesTheHandlerVantage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	if err := st.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureVantage(ctx, "tor-us", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertTarget(ctx, store.Target{
		ID: "wall", Host: "wall.example", Port: 443, Probe: "http",
		Name: "Wall", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	probes := make([]store.Probe, 0, 20)
	for i := 0; i < 10; i++ {
		probes = append(probes, store.Probe{
			TargetID: "wall", VantageID: "local", TS: now,
			State: state.Up, Stage: "http", Confidence: "high",
		})
		probes = append(probes, store.Probe{
			TargetID: "wall", VantageID: "tor-us", TS: now,
			State: state.Blocked, Stage: "http", Confidence: "high",
			Detail: "challenge: wall",
		})
	}
	if err := st.Record(ctx, probes); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RefreshAllMeasurability(ctx, now); err != nil {
		t.Fatal(err)
	}

	scrapeVantage := func(vantage string) string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		metrics.Handler(st, vantage).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", vantage, rec.Code)
		}
		return rec.Body.String()
	}

	if got := scrapeVantage("local"); !strings.Contains(got, "netweather_unmeasurable_targets 0") {
		t.Fatalf("local metrics counted the Tor-only wall:\n%s", got)
	}
	if got := scrapeVantage("tor-us"); !strings.Contains(got, "netweather_unmeasurable_targets 1") {
		t.Fatalf("tor metrics missed the Tor wall:\n%s", got)
	}
}
