package api_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
)

type incidentTimelineJSON struct {
	Time  string `json:"time"`
	State string `json:"state"`
	Text  string `json:"text"`
}

// TestIncidentTimelineReturnsMilestones pins the endpoint to the ordered
// milestones (opened, closed, annotation) with correct formatting.
func TestIncidentTimelineReturnsMilestones(t *testing.T) {
	t.Parallel()

	opened := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	closed := time.Date(2026, 11, 17, 14, 30, 0, 0, time.FixedZone("CET", 2*60*60))
	annotated := time.Date(2026, 11, 17, 13, 0, 0, 0, time.UTC)

	reader := incidentFixture()
	reader.items[0].OpenedAt = opened
	reader.items[0].ClosedAt = closed
	reader.items[0].AnnotatedAt = annotated
	reader.items[0].Annotation = "investigating"

	h := newIncidentsHandler(t, reader)
	rec := do(h, http.MethodGet, "/api/v1/incidents/inc-1/timeline", testToken)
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
	var items []incidentTimelineJSON
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || env.Meta.Count != 3 {
		t.Fatalf("items = %+v, meta.count = %d; want 3 milestones", items, env.Meta.Count)
	}

	want := []incidentTimelineJSON{
		{Time: "2026-11-17T12:00:00Z", State: "open", Text: "Incident opened"},
		{Time: "2026-11-17T12:30:00Z", State: "closed", Text: "Incident closed"},
		{Time: "2026-11-17T13:00:00Z", State: "annotation", Text: "Operator annotation recorded"},
	}
	for i, w := range want {
		if items[i] != w {
			t.Errorf("milestone %d = %+v, want %+v", i, items[i], w)
		}
	}
}

// TestIncidentTimelineEmptyOrPartial covers empty / out-of-order or partial timestamps.
func TestIncidentTimelineEmptyOrPartial(t *testing.T) {
	t.Parallel()

	opened := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// 1. Open only (empty closed/annotated)
	reader := incidentFixture()
	reader.items[0].OpenedAt = opened
	reader.items[0].ClosedAt = time.Time{}
	reader.items[0].AnnotatedAt = time.Time{}

	h := newIncidentsHandler(t, reader)
	rec := do(h, http.MethodGet, "/api/v1/incidents/inc-1/timeline", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []incidentTimelineJSON
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].State != "open" {
		t.Fatalf("items = %+v, want 1 open milestone", items)
	}

	// 2. Out of order / historical edge cases: e.g., closed before opened (or weird range bounds)
	reader.items[0].ClosedAt = opened.Add(-1 * time.Hour) // before opened
	rec = do(h, http.MethodGet, "/api/v1/incidents/inc-1/timeline", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[1].Time != "2026-11-17T11:00:00Z" {
		t.Fatalf("out of order timeline = %+v", items)
	}
}

// TestIncidentTimelineBadParameters covers unknown incidents, bad IDs, unconfigured incidents, and failures.
func TestIncidentTimelineBadParameters(t *testing.T) {
	t.Parallel()

	reader := incidentFixture()
	h := newIncidentsHandler(t, reader)

	// Unknown or malformed IDs
	for _, path := range []string{
		"/api/v1/incidents/missing/timeline",
		"/api/v1/incidents/a/b/timeline",
		"/api/v1/incidents/timeline",
	} {
		rec := do(h, http.MethodGet, path, testToken)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
			continue
		}
		assertJSONError(t, rec, http.StatusNotFound, api.CodeNotFound)
	}

	// Unconfigured incidents
	noIncidents := newIncidentsHandler(t, nil)
	rec := do(noIncidents, http.MethodGet, "/api/v1/incidents/inc-1/timeline", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "incidents are not configured") {
		t.Fatalf("body = %s, want incidents are not configured", rec.Body)
	}

	// Internal storage failure
	const secret = "store: SELECT failed on /secret/netweather.db"
	failed := incidentFixture()
	failed.err = errors.New(secret)
	failHandler := newIncidentsHandler(t, failed)
	rec = do(failHandler, http.MethodGet, "/api/v1/incidents/inc-1/timeline", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "incident unavailable") {
		t.Fatalf("body = %s, want incident unavailable message", rec.Body)
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "SELECT") {
		t.Fatalf("failure leaked the internal error: %s", rec.Body)
	}
}

// TestIncidentTimelineMethodHeadAndAuth covers method restrictions and authorization.
func TestIncidentTimelineMethodHeadAndAuth(t *testing.T) {
	t.Parallel()

	h := newIncidentsHandler(t, incidentFixture())

	rec := do(h, http.MethodGet, "/api/v1/incidents/inc-1/timeline", "")
	assertJSONError(t, rec, http.StatusUnauthorized, api.CodeUnauthorized)

	rec = do(h, http.MethodGet, "/api/v1/incidents/inc-1/timeline", "wrong-token")
	assertJSONError(t, rec, http.StatusUnauthorized, api.CodeUnauthorized)

	rec = do(h, http.MethodPost, "/api/v1/incidents/inc-1/timeline", testToken)
	assertJSONError(t, rec, http.StatusMethodNotAllowed, api.CodeMethodNotAllowed)
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}

	rec = do(h, http.MethodHead, "/api/v1/incidents/inc-1/timeline", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("HEAD Content-Type = %q, want JSON", ct)
	}
}
