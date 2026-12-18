package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

type recordedIncidentProbesCall struct {
	incident string
	limit    int
}

type recordingIncidentProbeReader struct {
	mu    sync.Mutex
	rows  []store.ProbeRow
	err   error
	calls []recordedIncidentProbesCall
}

func (f *recordingIncidentProbeReader) IncidentProbes(_ context.Context, incidentID string, limit int) ([]store.ProbeRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedIncidentProbesCall{incident: incidentID, limit: limit})
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f *recordingIncidentProbeReader) snapshot() []recordedIncidentProbesCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedIncidentProbesCall(nil), f.calls...)
}

type archivedProbeJSON struct {
	Time       string `json:"time"`
	State      string `json:"state"`
	Stage      string `json:"stage"`
	ErrorClass string `json:"error_class"`
	HTTPStatus int    `json:"http_status"`
	LatencyMS  int    `json:"latency_ms"`
	Confidence string `json:"confidence"`
	Detail     string `json:"detail"`
}

// TestIncidentProbesReturnsArchivedRows pins the endpoint to the same
// oldest-first archived probes the incident page renders and probes.csv
// exports, with every CSV field exposed as JSON.
func TestIncidentProbesReturnsArchivedRows(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 11, 17, 11, 30, 0, 0, time.UTC)
	probes := &recordingIncidentProbeReader{rows: []store.ProbeRow{
		{
			TS: base, State: state.Down, Stage: "tls",
			ErrorClass: "cert_expired", HTTPStatus: 0, LatencyMS: 41,
			Confidence: "high", Detail: "certificate expired",
		},
		{
			TS:    base.Add(5 * time.Minute).In(time.FixedZone("CET", 2*60*60)),
			State: state.Up, Stage: "http", HTTPStatus: 200, LatencyMS: 42,
			Confidence: "high", Detail: "semantic ok",
		},
	}}
	h := newIncidentsHandlerWithProbes(t, incidentFixture(), probes)
	rec := do(h, http.MethodGet, "/api/v1/incidents/inc-1/probes", testToken)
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
	var items []archivedProbeJSON
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || env.Meta.Count != 2 {
		t.Fatalf("items = %+v, meta.count = %d; want 2 rows", items, env.Meta.Count)
	}
	want := []archivedProbeJSON{
		{
			Time: "2026-11-17T11:30:00Z", State: "down", Stage: "tls",
			ErrorClass: "cert_expired", HTTPStatus: 0, LatencyMS: 41,
			Confidence: "high", Detail: "certificate expired",
		},
		{
			Time: "2026-11-17T11:35:00Z", State: "up", Stage: "http",
			ErrorClass: "", HTTPStatus: 200, LatencyMS: 42,
			Confidence: "high", Detail: "semantic ok",
		},
	}
	for i, w := range want {
		if items[i] != w {
			t.Errorf("row %d = %+v, want %+v", i, items[i], w)
		}
	}
	if strings.Contains(rec.Body.String(), `"ts"`) {
		t.Fatalf("archived probe used the detail field name ts: %s", rec.Body)
	}

	if calls := probes.snapshot(); len(calls) != 1 ||
		calls[0] != (recordedIncidentProbesCall{incident: "inc-1", limit: 40}) {
		t.Fatalf("archive reads = %+v, want one read of inc-1 capped at 40", calls)
	}
}

func TestIncidentProbesCapsAtForty(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 11, 17, 11, 30, 0, 0, time.UTC)
	probes := &recordingIncidentProbeReader{}
	for i := 0; i < 45; i++ {
		probes.rows = append(probes.rows, store.ProbeRow{
			TS: base.Add(time.Duration(i) * time.Minute), State: state.Up,
			Stage: "http", HTTPStatus: 200, LatencyMS: i + 1,
			Confidence: "high", Detail: strconv.Itoa(i),
		})
	}
	rec := do(newIncidentsHandlerWithProbes(t, incidentFixture(), probes),
		http.MethodGet, "/api/v1/incidents/inc-1/probes", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	calls := probes.snapshot()
	if len(calls) != 1 || calls[0] != (recordedIncidentProbesCall{incident: "inc-1", limit: 40}) {
		t.Fatalf("archive reads = %+v, want one read capped at 40", calls)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []archivedProbeJSON
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 40 || env.Meta.Count != 40 {
		t.Fatalf("items = %d, meta.count = %d; want 40 rows", len(items), env.Meta.Count)
	}
	if items[0].Detail != "0" || items[len(items)-1].Detail != "39" {
		t.Fatalf("cap kept the wrong rows: first=%q last=%q", items[0].Detail, items[len(items)-1].Detail)
	}
}

func TestIncidentProbesEmptyIsEmptyList(t *testing.T) {
	t.Parallel()

	probes := &recordingIncidentProbeReader{}
	rec := do(newIncidentsHandlerWithProbes(t, incidentFixture(), probes),
		http.MethodGet, "/api/v1/incidents/inc-1/probes", testToken)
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

func TestIncidentProbesUnknownIncident(t *testing.T) {
	t.Parallel()

	probes := &recordingIncidentProbeReader{rows: []store.ProbeRow{
		{TS: time.Date(2026, 11, 17, 11, 30, 0, 0, time.UTC), State: state.Up, Confidence: "high"},
	}}
	h := newIncidentsHandlerWithProbes(t, incidentFixture(), probes)
	for _, path := range []string{
		"/api/v1/incidents/missing/probes",
		"/api/v1/incidents/a/b/probes",
		"/api/v1/incidents/probes",
	} {
		rec := do(h, http.MethodGet, path, testToken)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
			continue
		}
		assertJSONError(t, rec, http.StatusNotFound, api.CodeNotFound)
	}
	if calls := probes.snapshot(); len(calls) != 0 {
		t.Fatalf("unknown incident read archived probes: %+v", calls)
	}
}

func TestIncidentProbesUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	rec := do(newIncidentsHandlerWithProbes(t, incidentFixture(), nil),
		http.MethodGet, "/api/v1/incidents/inc-1/probes", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "The probe archive is not configured on this instance.") {
		t.Fatalf("body = %s, want the probe archive not configured message", rec.Body)
	}

	const secret = "store: SELECT failed on /secret/netweather.db"
	probes := &recordingIncidentProbeReader{err: errors.New(secret)}
	rec = do(newIncidentsHandlerWithProbes(t, incidentFixture(), probes),
		http.MethodGet, "/api/v1/incidents/inc-1/probes", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "Archived probes are temporarily unavailable.") {
		t.Fatalf("body = %s, want archived probes unavailable message", rec.Body)
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "SELECT") {
		t.Fatalf("failure leaked the internal error: %s", rec.Body)
	}

	rec = do(newIncidentsHandlerWithProbes(t, nil, &recordingIncidentProbeReader{}),
		http.MethodGet, "/api/v1/incidents/inc-1/probes", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "incidents are not configured") {
		t.Fatalf("body = %s, want incidents are not configured", rec.Body)
	}

	failedIncident := incidentFixture()
	failedIncident.err = errors.New(secret)
	notCalled := &recordingIncidentProbeReader{}
	rec = do(newIncidentsHandlerWithProbes(t, failedIncident, notCalled),
		http.MethodGet, "/api/v1/incidents/inc-1/probes", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "incident unavailable") {
		t.Fatalf("body = %s, want incident unavailable message", rec.Body)
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "SELECT") {
		t.Fatalf("failure leaked the internal error: %s", rec.Body)
	}
	if calls := notCalled.snapshot(); len(calls) != 0 {
		t.Fatalf("failed incident lookup still read archived probes: %+v", calls)
	}
}

func TestIncidentProbesMethodHeadAndAuth(t *testing.T) {
	t.Parallel()

	probes := &recordingIncidentProbeReader{rows: []store.ProbeRow{
		{
			TS: time.Date(2026, 11, 17, 11, 30, 0, 0, time.UTC), State: state.Up,
			Stage: "http", HTTPStatus: 200, LatencyMS: 42, Confidence: "high",
		},
	}}
	h := newIncidentsHandlerWithProbes(t, incidentFixture(), probes)

	rec := do(h, http.MethodGet, "/api/v1/incidents/inc-1/probes", "")
	assertJSONError(t, rec, http.StatusUnauthorized, api.CodeUnauthorized)

	rec = do(h, http.MethodPost, "/api/v1/incidents/inc-1/probes", testToken)
	assertJSONError(t, rec, http.StatusMethodNotAllowed, api.CodeMethodNotAllowed)
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}

	rec = do(h, http.MethodHead, "/api/v1/incidents/inc-1/probes", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
}
