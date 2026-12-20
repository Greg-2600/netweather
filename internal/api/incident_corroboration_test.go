package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/store"
)

type recordedIncidentCorroborationCall struct {
	incident string
	now      time.Time
	limit    int
}

type recordingIncidentCorroboration struct {
	mu     sync.Mutex
	events []store.ExternalEvent
	err    error
	calls  []recordedIncidentCorroborationCall
}

func (f *recordingIncidentCorroboration) Corroboration(_ context.Context, inc store.Incident, now time.Time, limit int) ([]store.ExternalEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedIncidentCorroborationCall{
		incident: inc.ID, now: now, limit: limit,
	})
	if f.err != nil {
		return nil, f.err
	}
	return f.events, nil
}

func (f *recordingIncidentCorroboration) snapshot() []recordedIncidentCorroborationCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedIncidentCorroborationCall(nil), f.calls...)
}

type incidentCorroborationJSON struct {
	Feed      string  `json:"feed"`
	Evidence  string  `json:"evidence"`
	Kind      string  `json:"kind"`
	Place     string  `json:"place"`
	Severity  float64 `json:"severity"`
	StartedAt string  `json:"started_at"`
	EndedAt   string  `json:"ended_at"`
}

// TestIncidentCorroborationReturnsEventsInReaderOrder pins the endpoint to the
// same up-to-20 overlapping feed events the incident page renders and
// corroboration.csv exports, keeping the reader's order and every CSV field.
func TestIncidentCorroborationReturnsEventsInReaderOrder(t *testing.T) {
	t.Parallel()

	reader := &recordingIncidentCorroboration{events: []store.ExternalEvent{
		{
			Feed: "unknown, \"feed\"", Kind: "note", Severity: 0.25,
			StartedAt: time.Date(2026, 11, 17, 11, 30, 0, 0, time.UTC),
		},
		{
			Feed: "statuspage", Kind: "outage", Severity: 1, Country: `IR, "x"`,
			StartedAt: time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC),
			EndedAt:   time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC),
		},
		{
			Feed: "ris-live", Kind: "bgp_withdrawal, \"seen\"\nnext", Severity: 0.9, ASN: 7018,
			StartedAt: time.Date(2026, 11, 17, 12, 30, 0, 0, time.FixedZone("CET", 2*60*60)),
		},
	}}
	h := newIncidentDetailHandler(t, incidentFixture(), reader)

	before := time.Now().UTC()
	rec := do(h, http.MethodGet, "/api/v1/incidents/inc-1/corroboration", testToken)
	after := time.Now().UTC()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON", ct)
	}

	calls := reader.snapshot()
	if len(calls) != 1 {
		t.Fatalf("corroboration reads = %d, want one bounded read", len(calls))
	}
	call := calls[0]
	if call.incident != "inc-1" || call.limit != 20 {
		t.Fatalf("corroboration call = %+v, want inc-1 with the page cap", call)
	}
	if call.now.Before(before) || call.now.After(after) {
		t.Fatalf("corroboration now = %s, want between %s and %s", call.now, before, after)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []incidentCorroborationJSON
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || env.Meta.Count != 3 {
		t.Fatalf("items = %+v, meta.count = %d; want 3", items, env.Meta.Count)
	}
	want := []incidentCorroborationJSON{
		{
			Feed: `unknown, "feed"`, Evidence: "external corroboration",
			Kind: "note", Place: "-", Severity: 0.25,
			StartedAt: "2026-11-17T11:30:00Z",
		},
		{
			Feed: "statuspage", Evidence: "provider-reported",
			Kind: "outage", Place: `IR, "x"`, Severity: 1,
			StartedAt: "2026-11-17T11:00:00Z", EndedAt: "2026-11-17T12:00:00Z",
		},
		{
			Feed: "ris-live", Evidence: "IP-routing corroboration",
			Kind: "bgp_withdrawal, \"seen\"\nnext", Place: "AS7018", Severity: 0.9,
			StartedAt: "2026-11-17T10:30:00Z",
		},
	}
	for i, w := range want {
		if items[i] != w {
			t.Errorf("item %d = %+v, want %+v", i, items[i], w)
		}
	}
	if got := string(env.Data); strings.Count(got, `"ended_at"`) != 1 {
		t.Fatalf("ended_at should appear only on the ended event: %s", got)
	}
}

func TestIncidentCorroborationEmptyIsEmptyList(t *testing.T) {
	t.Parallel()

	reader := &recordingIncidentCorroboration{}
	rec := do(newIncidentDetailHandler(t, incidentFixture(), reader),
		http.MethodGet, "/api/v1/incidents/inc-1/corroboration", testToken)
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

func TestIncidentCorroborationCapsAtTwenty(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 11, 17, 11, 30, 0, 0, time.UTC)
	events := make([]store.ExternalEvent, 25)
	for i := range events {
		events[i] = store.ExternalEvent{
			Feed: "feed", Kind: "outage", Severity: 0.5,
			Country: "IR", StartedAt: base.Add(time.Duration(i) * time.Minute),
		}
	}
	events[0].Kind = "first"
	events[19].Kind = "twentieth"
	events[20].Kind = "twenty-first"
	reader := &recordingIncidentCorroboration{events: events}
	rec := do(newIncidentDetailHandler(t, incidentFixture(), reader),
		http.MethodGet, "/api/v1/incidents/inc-1/corroboration", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	calls := reader.snapshot()
	if len(calls) != 1 || calls[0].limit != 20 {
		t.Fatalf("corroboration reads = %+v, want one read capped at 20", calls)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []incidentCorroborationJSON
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 20 || env.Meta.Count != 20 {
		t.Fatalf("items = %d, meta.count = %d; want 20", len(items), env.Meta.Count)
	}
	if items[0].Kind != "first" || items[len(items)-1].Kind != "twentieth" {
		t.Fatalf("cap kept the wrong rows: first=%q last=%q", items[0].Kind, items[len(items)-1].Kind)
	}
}

func TestIncidentCorroborationUnknownIncident(t *testing.T) {
	t.Parallel()

	reader := &recordingIncidentCorroboration{events: []store.ExternalEvent{
		{Feed: "ioda", Kind: "outage", Severity: 0.9, Country: "IR", StartedAt: time.Now().UTC()},
	}}
	h := newIncidentDetailHandler(t, incidentFixture(), reader)
	for _, path := range []string{
		"/api/v1/incidents/missing/corroboration",
		"/api/v1/incidents/a/b/corroboration",
		"/api/v1/incidents/corroboration",
	} {
		rec := do(h, http.MethodGet, path, testToken)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
			continue
		}
		assertJSONError(t, rec, http.StatusNotFound, api.CodeNotFound)
	}
	if calls := reader.snapshot(); len(calls) != 0 {
		t.Fatalf("unknown incident read corroboration: %+v", calls)
	}
}

func TestIncidentCorroborationUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	noLog := newIncidentDetailHandler(t, nil, &recordingIncidentCorroboration{})
	rec := do(noLog, http.MethodGet, "/api/v1/incidents/inc-1/corroboration", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "incidents are not configured") {
		t.Fatalf("body = %s, want incidents are not configured", rec.Body)
	}

	unwired := newIncidentDetailHandler(t, incidentFixture(), nil)
	rec = do(unwired, http.MethodGet, "/api/v1/incidents/inc-1/corroboration", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "Feed corroboration is not configured on this instance.") {
		t.Fatalf("body = %s, want feed corroboration not configured message", rec.Body)
	}

	const secret = "store: SELECT failed on /secret/netweather.db"
	failedIncident := incidentFixture()
	failedIncident.err = errors.New(secret)
	notCalled := &recordingIncidentCorroboration{}
	rec = do(newIncidentDetailHandler(t, failedIncident, notCalled),
		http.MethodGet, "/api/v1/incidents/inc-1/corroboration", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "incident unavailable") {
		t.Fatalf("body = %s, want incident unavailable message", rec.Body)
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "SELECT") {
		t.Fatalf("failure leaked the internal error: %s", rec.Body)
	}
	if calls := notCalled.snapshot(); len(calls) != 0 {
		t.Fatalf("failed incident lookup still read corroboration: %+v", calls)
	}

	failing := &recordingIncidentCorroboration{err: errors.New("feed query failed: secret token")}
	rec = do(newIncidentDetailHandler(t, incidentFixture(), failing),
		http.MethodGet, "/api/v1/incidents/inc-1/corroboration", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "Feed corroboration is temporarily unavailable.") {
		t.Fatalf("body = %s, want feed corroboration unavailable message", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "feed query") {
		t.Fatalf("failure leaked the internal error: %s", rec.Body)
	}
}

func TestIncidentCorroborationMethodHeadAndAuth(t *testing.T) {
	t.Parallel()

	reader := &recordingIncidentCorroboration{events: []store.ExternalEvent{
		{
			Feed: "ioda", Kind: "outage", Severity: 0.9, Country: "IR",
			StartedAt: time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC),
		},
	}}
	h := newIncidentDetailHandler(t, incidentFixture(), reader)

	rec := do(h, http.MethodGet, "/api/v1/incidents/inc-1/corroboration", "")
	assertJSONError(t, rec, http.StatusUnauthorized, api.CodeUnauthorized)

	rec = do(h, http.MethodPost, "/api/v1/incidents/inc-1/corroboration", testToken)
	assertJSONError(t, rec, http.StatusMethodNotAllowed, api.CodeMethodNotAllowed)
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}

	rec = do(h, http.MethodHead, "/api/v1/incidents/inc-1/corroboration", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
}
