package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/store"
)

type recordingCorridorHistory struct {
	statuses  []store.CorridorStatus
	series    map[string][]store.CorridorSample
	statusErr error
	seriesErr error

	gotStatusSeries map[string]string
	gotSeries       map[string]string
	gotSince        time.Time
	statusCalls     int
	seriesCalls     int
}

func (r *recordingCorridorHistory) CorridorStatus(_ context.Context, current ...map[string]string) ([]store.CorridorStatus, error) {
	r.statusCalls++
	if len(current) > 0 {
		r.gotStatusSeries = current[0]
	}
	if r.statusErr != nil {
		return nil, r.statusErr
	}
	return r.statuses, nil
}

func (r *recordingCorridorHistory) CorridorSeries(_ context.Context, since time.Time, current ...map[string]string) (map[string][]store.CorridorSample, error) {
	r.seriesCalls++
	r.gotSince = since
	if len(current) > 0 {
		r.gotSeries = current[0]
	}
	if r.seriesErr != nil {
		return nil, r.seriesErr
	}
	return r.series, nil
}

func TestCorridorHistoryReturnsCurrentSeriesSamples(t *testing.T) {
	t.Parallel()

	seriesKey := `tor:US|us-nyc.example:443,"uk-lon.example:443"`
	cet := time.FixedZone("CET", 2*60*60)
	start := time.Date(2026, 12, 13, 12, 0, 0, 0, cet)
	samples := []store.CorridorSample{
		{
			CorridorID: "nyc-lon", TS: start, RTTMS: 120.5, Loss: 0, OK: true,
			Vantage: "tor:US", Series: seriesKey,
		},
		{
			CorridorID: "nyc-lon", TS: start.Add(5 * time.Minute), Loss: 100, OK: false,
			Vantage: "tor:US", Series: seriesKey,
		},
	}
	reader := &recordingCorridorHistory{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
		series: map[string][]store.CorridorSample{"nyc-lon": samples},
	}
	plans := fakeCorridorPlans{
		"nyc-lon": {
			Endpoints: []string{"us-nyc.example:443", "uk-lon.example:443"},
			Vantage:   "tor:US",
			Series:    seriesKey,
		},
	}

	before := time.Now().UTC()
	rec := do(newCorridorsHandler(t, reader, plans), http.MethodGet,
		"/api/v1/corridors/nyc-lon/history", testToken)
	after := time.Now().UTC()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON", ct)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		Timestamp string  `json:"timestamp"`
		Vantage   string  `json:"vantage"`
		Series    string  `json:"series"`
		RTTMS     float64 `json:"rtt_ms"`
		Loss      float64 `json:"loss"`
		OK        bool    `json:"ok"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || env.Meta.Count != 2 {
		t.Fatalf("items = %+v, meta.count = %d; want 2", items, env.Meta.Count)
	}
	if items[0].Timestamp != "2026-12-13T10:00:00Z" || items[0].Vantage != "tor:US" ||
		items[0].Series != seriesKey || items[0].RTTMS != 120.5 || items[0].Loss != 0 ||
		!items[0].OK {
		t.Errorf("first item = %+v", items[0])
	}
	if items[1].Timestamp != "2026-12-13T10:05:00Z" || items[1].RTTMS != 0 ||
		items[1].Loss != 100 || items[1].OK {
		t.Errorf("second item = %+v", items[1])
	}

	if reader.statusCalls != 1 || reader.seriesCalls != 1 {
		t.Fatalf("calls status=%d series=%d, want one existence check and one history read",
			reader.statusCalls, reader.seriesCalls)
	}
	if got := reader.gotSeries["nyc-lon"]; got != seriesKey {
		t.Fatalf("series filter = %q, want %q", got, seriesKey)
	}
	if got := reader.gotStatusSeries["nyc-lon"]; got != seriesKey {
		t.Fatalf("status series filter = %q, want %q", got, seriesKey)
	}
	wantSince := before.Add(-24 * time.Hour)
	if reader.gotSince.Before(wantSince.Add(-time.Second)) ||
		reader.gotSince.After(after.Add(-24*time.Hour+time.Second)) {
		t.Fatalf("history window starts at %s, want about %s", reader.gotSince, wantSince)
	}
}

func TestCorridorHistoryEmptyIsEmptyList(t *testing.T) {
	t.Parallel()

	reader := &recordingCorridorHistory{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
		series: map[string][]store.CorridorSample{},
	}
	rec := do(newCorridorsHandler(t, reader), http.MethodGet,
		"/api/v1/corridors/nyc-lon/history", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if string(env.Data) != "[]" || env.Meta.Count != 0 {
		t.Fatalf("data = %s, meta.count = %d; want [] and 0", env.Data, env.Meta.Count)
	}
}

func TestCorridorHistoryUnknownCorridorIsNotFound(t *testing.T) {
	t.Parallel()

	reader := &recordingCorridorHistory{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
	}
	h := newCorridorsHandler(t, reader)
	for _, path := range []string{
		"/api/v1/corridors/missing/history",
		"/api/v1/corridors/a/b/history",
		"/api/v1/corridors/history",
		"/api/v1/corridors/nyc-lon/history/extra",
		"/api/v1/corridors/nyc-lon/other",
	} {
		rec := do(h, http.MethodGet, path, testToken)
		assertJSONError(t, rec, http.StatusNotFound, api.CodeNotFound)
	}
	if reader.seriesCalls != 0 {
		t.Fatalf("unknown corridors still read history: %d calls", reader.seriesCalls)
	}
}

func TestCorridorHistoryFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	const secret = "store: SELECT failed on /secret/netweather.db"

	unwired := do(newCorridorsHandler(t, nil), http.MethodGet,
		"/api/v1/corridors/nyc-lon/history", testToken)
	assertJSONError(t, unwired, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(unwired.Body.String(), "corridors are not configured") {
		t.Fatalf("unwired body = %s, want corridors-not-configured message", unwired.Body)
	}

	statusFailed := &recordingCorridorHistory{statusErr: errors.New(secret)}
	rec := do(newCorridorsHandler(t, statusFailed), http.MethodGet,
		"/api/v1/corridors/nyc-lon/history", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "SELECT") {
		t.Fatalf("existence failure leaked the internal error: %s", rec.Body)
	}
	if statusFailed.seriesCalls != 0 {
		t.Fatalf("existence failure still read history: %d calls", statusFailed.seriesCalls)
	}

	seriesFailed := &recordingCorridorHistory{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
		seriesErr: errors.New(secret),
	}
	rec = do(newCorridorsHandler(t, seriesFailed), http.MethodGet,
		"/api/v1/corridors/nyc-lon/history", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "SELECT") {
		t.Fatalf("series failure leaked the internal error: %s", rec.Body)
	}
}

func TestCorridorHistoryMethodAndAuth(t *testing.T) {
	t.Parallel()

	reader := &recordingCorridorHistory{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
	}
	h := newCorridorsHandler(t, reader)

	rec := do(h, http.MethodPost, "/api/v1/corridors/nyc-lon/history", testToken)
	assertJSONError(t, rec, http.StatusMethodNotAllowed, api.CodeMethodNotAllowed)
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
	rec = do(h, http.MethodGet, "/api/v1/corridors/nyc-lon/history", "")
	assertJSONError(t, rec, http.StatusUnauthorized, api.CodeUnauthorized)
	rec = do(h, http.MethodHead, "/api/v1/corridors/nyc-lon/history", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
}
