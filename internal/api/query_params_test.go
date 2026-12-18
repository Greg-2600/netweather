package api_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

type queryCountingSource struct {
	board.Source
	calls int
}

func (c *queryCountingSource) Snapshot(ctx context.Context) ([]board.Target, error) {
	c.calls++
	return c.Source.Snapshot(ctx)
}

type queryCountingProbes struct {
	*fakeProbes
	calls int
}

func (c *queryCountingProbes) RecentProbes(ctx context.Context, id, vantage string, limit int) ([]store.ProbeRow, error) {
	c.calls++
	return c.fakeProbes.RecentProbes(ctx, id, vantage, limit)
}

func (c *queryCountingProbes) TargetExists(ctx context.Context, id string) (bool, error) {
	c.calls++
	return c.fakeProbes.TargetExists(ctx, id)
}

func (c *queryCountingProbes) Series(ctx context.Context, targetID, vantage, resolution string, from, to time.Time) ([]store.Rollup, error) {
	c.calls++
	return c.fakeProbes.Series(ctx, targetID, vantage, resolution, from, to)
}

type queryCountingScopes struct {
	*fakeScopes
	calls int
}

func (c *queryCountingScopes) ScopeStates(ctx context.Context, vantageID, scope, value string) (map[state.State]int, int, error) {
	c.calls++
	return c.fakeScopes.ScopeStates(ctx, vantageID, scope, value)
}

func (c *queryCountingScopes) ScopeHistory(ctx context.Context, scope, value string, at time.Time) ([]float64, error) {
	c.calls++
	return c.fakeScopes.ScopeHistory(ctx, scope, value, at)
}

type queryCountingAnomalies struct {
	*fakeAnomalies
	calls int
}

func (c *queryCountingAnomalies) Anomalies(ctx context.Context, limit int) ([]store.Anomaly, error) {
	c.calls++
	return c.fakeAnomalies.Anomalies(ctx, limit)
}

type queryCountingCoverageHistory struct {
	*fakeCoverageHistory
	calls int
}

func (c *queryCountingCoverageHistory) CoverageHistory(ctx context.Context, scope, value string, days int) ([]store.CoveragePoint, error) {
	c.calls++
	return c.fakeCoverageHistory.CoverageHistory(ctx, scope, value, days)
}

type queryCountingExporter struct {
	*fakeExporter
	calls int
}

func (c *queryCountingExporter) ExportProbes(ctx context.Context, from, to time.Time, fn func(store.ExportRow) error) error {
	c.calls++
	return c.fakeExporter.ExportProbes(ctx, from, to, fn)
}

type queryCountingFeeds struct {
	*fakeFeeds
	calls int
}

func (c *queryCountingFeeds) FeedStates(ctx context.Context) ([]store.FeedState, error) {
	c.calls++
	return c.fakeFeeds.FeedStates(ctx)
}

func (c *queryCountingFeeds) ExternalEvents(ctx context.Context, limit int) ([]store.ExternalEvent, error) {
	c.calls++
	return c.fakeFeeds.ExternalEvents(ctx, limit)
}

type queryCountingMaintenance struct {
	*fakeMaintenance
	calls int
}

func (c *queryCountingMaintenance) MaintenanceWindows(ctx context.Context, limit int) ([]store.MaintenanceWindow, error) {
	c.calls++
	return c.fakeMaintenance.MaintenanceWindows(ctx, limit)
}

type queryCountingRing struct {
	snapshots int
}

func (r *queryCountingRing) Query(slog.Level, string, int) []logging.Record {
	r.snapshots++
	return nil
}

func (r *queryCountingRing) Snapshot() []logging.Record {
	r.snapshots++
	return nil
}

func (r *queryCountingRing) Subscribe() (<-chan logging.Record, func()) {
	return nil, func() {}
}

func (r *queryCountingRing) Len() int      { return 0 }
func (r *queryCountingRing) Capacity() int { return 0 }

func setupQueryTargets(t *testing.T) (http.Handler, func() int) {
	t.Helper()
	src := &queryCountingSource{Source: board.NewMemory(
		board.Target{
			ID: "1", Name: "Chase", Host: "chase.com", Class: "service",
			Sector: "financial/banking", Country: "US", State: board.StateUp,
		},
	)}
	return newBoardHandler(t, src), func() int { return src.calls }
}

func setupQueryProbes(t *testing.T) (http.Handler, func() int) {
	t.Helper()
	reader := &queryCountingProbes{fakeProbes: probeFixture()}
	return newProbesHandler(t, reader), func() int { return reader.calls }
}

func setupQueryIncidents(t *testing.T) (http.Handler, func() int) {
	t.Helper()
	pager := &fakeIncidentPager{fakeIncidents: &fakeIncidents{}}
	return newIncidentsHandler(t, pager), func() int { return len(pager.calls) }
}

func setupQueryScopes(t *testing.T) (http.Handler, func() int) {
	t.Helper()
	reader := &queryCountingScopes{fakeScopes: &fakeScopes{}}
	return newScopesHandler(t, reader), func() int { return reader.calls }
}

func setupQueryAnomalies(t *testing.T) (http.Handler, func() int) {
	t.Helper()
	reader := &queryCountingAnomalies{fakeAnomalies: &fakeAnomalies{}}
	return newAnomaliesHandler(t, reader), func() int { return reader.calls }
}

func setupQueryCoverageHistory(t *testing.T) (http.Handler, func() int) {
	t.Helper()
	reader := &queryCountingCoverageHistory{fakeCoverageHistory: &fakeCoverageHistory{}}
	return newCoverageHistoryHandler(t, reader), func() int { return reader.calls }
}

func setupQueryExport(t *testing.T) (http.Handler, func() int) {
	t.Helper()
	reader := &queryCountingExporter{fakeExporter: &fakeExporter{}}
	return newExportHandler(t, reader), func() int { return reader.calls }
}

func setupQueryFeeds(t *testing.T) (http.Handler, func() int) {
	t.Helper()
	reader := &queryCountingFeeds{fakeFeeds: &fakeFeeds{}}
	return newFeedsHandler(t, reader), func() int { return reader.calls }
}

func setupQueryMaintenance(t *testing.T) (http.Handler, func() int) {
	t.Helper()
	reader := &queryCountingMaintenance{fakeMaintenance: &fakeMaintenance{}}
	return newMaintenanceHandler(t, reader), func() int { return reader.calls }
}

func setupQueryLogs(t *testing.T) (http.Handler, func() int) {
	t.Helper()
	ring := &queryCountingRing{}
	h, err := api.New(
		api.Config{Listen: "127.0.0.1:2600", Token: testToken},
		api.Deps{
			Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
			Ring:      ring,
			Version:   "test",
			Commit:    "deadbeef",
			StartedAt: time.Now(),
		},
	)
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	return h, func() int { return ring.snapshots }
}

type queryTestSetup func(*testing.T) (http.Handler, func() int)

func TestAPIRejectsRepeatedRecognizedQueryParams(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	fromValue := now.Add(-2 * time.Hour).Format(time.RFC3339)
	toValue := now.Add(-time.Hour).Format(time.RFC3339)
	cursorValue := url.QueryEscape(encodeTestCursor(t))

	cases := []struct {
		name  string
		path  string
		setup queryTestSetup
	}{
		{"targets repeated state", "/api/v1/targets?state=up&state=up", setupQueryTargets},
		{"targets repeated class", "/api/v1/targets?class=service&class=service", setupQueryTargets},
		{"targets repeated sector", "/api/v1/targets?sector=airline&sector=airline", setupQueryTargets},
		{"targets repeated country", "/api/v1/targets?country=US&country=US", setupQueryTargets},
		{"probes repeated limit", "/api/v1/targets/t1/probes?limit=5&limit=5", setupQueryProbes},
		{"incidents repeated limit", "/api/v1/incidents?limit=5&limit=5", setupQueryIncidents},
		{"incidents repeated open", "/api/v1/incidents?open=true&open=true", setupQueryIncidents},
		{"incidents repeated cursor", "/api/v1/incidents?cursor=" + cursorValue + "&cursor=" + cursorValue, setupQueryIncidents},
		{"series repeated resolution", "/api/v1/targets/t1/series?resolution=1h&resolution=1h", setupQueryProbes},
		{"series repeated from", "/api/v1/targets/t1/series?from=" + fromValue + "&from=" + fromValue, setupQueryProbes},
		{"series repeated to", "/api/v1/targets/t1/series?to=" + toValue + "&to=" + toValue, setupQueryProbes},
		{"scope repeated value", "/api/v1/scopes/sector?value=airline&value=airline", setupQueryScopes},
		{"anomalies repeated limit", "/api/v1/anomalies?limit=5&limit=5", setupQueryAnomalies},
		{"coverage history repeated scope", "/api/v1/coverage/history?scope=global&scope=global", setupQueryCoverageHistory},
		{"coverage history repeated value", "/api/v1/coverage/history?scope=sector&value=airline&value=airline", setupQueryCoverageHistory},
		{"coverage history repeated days", "/api/v1/coverage/history?days=7&days=7", setupQueryCoverageHistory},
		{"export repeated format", "/api/v1/export?format=csv&format=csv", setupQueryExport},
		{"export repeated from", "/api/v1/export?from=" + fromValue + "&from=" + fromValue, setupQueryExport},
		{"export repeated to", "/api/v1/export?to=" + toValue + "&to=" + toValue, setupQueryExport},
		{"feeds repeated limit", "/api/v1/feeds?limit=5&limit=5", setupQueryFeeds},
		{"maintenance repeated limit", "/api/v1/maintenance?limit=5&limit=5", setupQueryMaintenance},
		{"logs repeated level", "/api/v1/logs?level=warn&level=warn", setupQueryLogs},
		{"logs repeated since", "/api/v1/logs?since=" + fromValue + "&since=" + fromValue, setupQueryLogs},
		{"logs repeated limit", "/api/v1/logs?limit=5&limit=5", setupQueryLogs},
		{"logs repeated target", "/api/v1/logs?target=chase.com&target=chase.com", setupQueryLogs},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, calls := tc.setup(t)
			rec := do(h, http.MethodGet, tc.path, testToken)
			assertJSONError(t, rec, http.StatusBadRequest, api.CodeInvalidArgument)
			if got := calls(); got != 0 {
				t.Fatalf("reader calls = %d, want 0 for a repeated query parameter", got)
			}
		})
	}
}

func TestAPIStillIgnoresUnknownQueryParams(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		path  string
		setup queryTestSetup
	}{
		{"targets", "/api/v1/targets?bogus=1&bogus=2&future=on", setupQueryTargets},
		{"probes", "/api/v1/targets/t1/probes?bogus=1&bogus=2&future=on", setupQueryProbes},
		{"incidents", "/api/v1/incidents?bogus=1&bogus=2&future=on", setupQueryIncidents},
		{"series", "/api/v1/targets/t1/series?bogus=1&bogus=2&future=on", setupQueryProbes},
		{"scope", "/api/v1/scopes/global?bogus=1&bogus=2&future=on", setupQueryScopes},
		{"anomalies", "/api/v1/anomalies?bogus=1&bogus=2&future=on", setupQueryAnomalies},
		{"coverage history", "/api/v1/coverage/history?bogus=1&bogus=2&future=on", setupQueryCoverageHistory},
		{"export", "/api/v1/export?bogus=1&bogus=2&future=on", setupQueryExport},
		{"feeds", "/api/v1/feeds?bogus=1&bogus=2&future=on", setupQueryFeeds},
		{"maintenance", "/api/v1/maintenance?bogus=1&bogus=2&future=on", setupQueryMaintenance},
		{"logs", "/api/v1/logs?bogus=1&bogus=2&future=on", setupQueryLogs},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, calls := tc.setup(t)
			rec := do(h, http.MethodGet, tc.path, testToken)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body)
			}
			if got := calls(); got == 0 {
				t.Fatal("reader calls = 0, want the request to reach the handler's reader")
			}
		})
	}
}
