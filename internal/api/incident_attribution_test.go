package api_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/store"
)

// TestIncidentAttributionReturnsRankedRows pins the endpoint to the stored
// ranked attribution rows the incident page renders and attribution.csv
// exports. The reader deliberately returns them out of rank order so the
// endpoint proves it orders by rank with equal ranks kept stable.
func TestIncidentAttributionReturnsRankedRows(t *testing.T) {
	t.Parallel()

	reader := incidentFixture()
	reader.attrs = []store.Attribution{
		{Rank: 3, Kind: "country", Value: "US", Failing: 1, Total: 3, Share: 1.0 / 3.0, Score: 0.4},
		{Rank: 1, Kind: "sector", Value: "airline", Failing: 5, Total: 6, Share: 5.0 / 6.0, Score: 1.5},
		{Rank: 2, Kind: "asn", Value: "AS13335", Failing: 3, Total: 6, Share: 0.5, Score: 0.75},
		{Rank: 2, Kind: "asn", Value: "AS7018", Failing: 2, Total: 4, Share: 0.5, Score: 0.75},
	}
	rec := do(newIncidentsHandler(t, reader), http.MethodGet,
		"/api/v1/incidents/inc-1/attribution", testToken)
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
		Rank    int     `json:"rank"`
		Kind    string  `json:"kind"`
		Value   string  `json:"value"`
		Failing int     `json:"failing"`
		Total   int     `json:"total"`
		Share   float64 `json:"share"`
		Score   float64 `json:"score"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 || env.Meta.Count != 4 {
		t.Fatalf("items = %+v, meta.count = %d; want 4 rows", items, env.Meta.Count)
	}
	want := []struct {
		rank    int
		kind    string
		value   string
		failing int
		total   int
		share   float64
		score   float64
	}{
		{1, "sector", "airline", 5, 6, 5.0 / 6.0, 1.5},
		{2, "asn", "AS13335", 3, 6, 0.5, 0.75},
		{2, "asn", "AS7018", 2, 4, 0.5, 0.75},
		{3, "country", "US", 1, 3, 1.0 / 3.0, 0.4},
	}
	for i, w := range want {
		got := items[i]
		if got.Rank != w.rank || got.Kind != w.kind || got.Value != w.value ||
			got.Failing != w.failing || got.Total != w.total ||
			got.Share != w.share || got.Score != w.score {
			t.Errorf("row %d = %+v, want %+v", i, got, w)
		}
	}
}

func TestIncidentAttributionEmptyIsEmptyList(t *testing.T) {
	t.Parallel()

	reader := incidentFixture()
	reader.attrs = nil
	rec := do(newIncidentsHandler(t, reader), http.MethodGet,
		"/api/v1/incidents/inc-1/attribution", testToken)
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

func TestIncidentAttributionUnknownIncident(t *testing.T) {
	t.Parallel()

	for _, path := range []string{
		"/api/v1/incidents/missing/attribution",
		"/api/v1/incidents/a/b/attribution",
		"/api/v1/incidents/attribution",
	} {
		rec := do(newIncidentsHandler(t, incidentFixture()), http.MethodGet, path, testToken)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
			continue
		}
		assertJSONError(t, rec, http.StatusNotFound, api.CodeNotFound)
	}
}

func TestIncidentAttributionUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	rec := do(newIncidentsHandler(t, nil), http.MethodGet,
		"/api/v1/incidents/inc-1/attribution", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "incidents are not configured") {
		t.Fatalf("body = %s, want incidents are not configured", rec.Body)
	}

	const secret = "store: SELECT failed on /secret/netweather.db"
	reader := incidentFixture()
	reader.err = errors.New(secret)
	rec = do(newIncidentsHandler(t, reader), http.MethodGet,
		"/api/v1/incidents/inc-1/attribution", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "incident unavailable") {
		t.Fatalf("body = %s, want incident unavailable message", rec.Body)
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "SELECT") {
		t.Fatalf("failure leaked the internal error: %s", rec.Body)
	}
}

func TestIncidentAttributionMethodHeadAndAuth(t *testing.T) {
	t.Parallel()

	h := newIncidentsHandler(t, incidentFixture())

	rec := do(h, http.MethodGet, "/api/v1/incidents/inc-1/attribution", "")
	assertJSONError(t, rec, http.StatusUnauthorized, api.CodeUnauthorized)

	rec = do(h, http.MethodPost, "/api/v1/incidents/inc-1/attribution", testToken)
	assertJSONError(t, rec, http.StatusMethodNotAllowed, api.CodeMethodNotAllowed)
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}

	rec = do(h, http.MethodHead, "/api/v1/incidents/inc-1/attribution", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
}
