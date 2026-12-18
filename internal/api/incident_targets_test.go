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
	"github.com/Greg-2600/netweather/internal/board"
)

type incidentTargetsLookup struct {
	mu            sync.Mutex
	targets       map[string]board.Target
	errs          map[string]error
	lookupCalls   []string
	snapshotCalls int
}

func (s *incidentTargetsLookup) Snapshot(context.Context) ([]board.Target, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshotCalls++
	out := make([]board.Target, 0, len(s.targets))
	for _, t := range s.targets {
		out = append(out, t)
	}
	return out, nil
}

func (s *incidentTargetsLookup) LookupTarget(_ context.Context, id string) (board.Target, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookupCalls = append(s.lookupCalls, id)
	if err := s.errs[id]; err != nil {
		return board.Target{}, false, err
	}
	t, ok := s.targets[id]
	return t, ok, nil
}

func (s *incidentTargetsLookup) snapshot() ([]string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lookupCalls...), s.snapshotCalls
}

type incidentTargetsSnapshotOnly struct {
	targets []board.Target
	calls   int
}

func (s *incidentTargetsSnapshotOnly) Snapshot(context.Context) ([]board.Target, error) {
	s.calls++
	return append([]board.Target(nil), s.targets...), nil
}

type incidentTargetJSON struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	LastUp string `json:"last_up"`
}

// TestIncidentTargetsReturnsAffectedTargets pins the endpoint to the affected
// targets the incident page lists and targets.csv exports, in reader order,
// with the page's point-lookup labels, raw-id fallback, and last-up timer.
func TestIncidentTargetsReturnsAffectedTargets(t *testing.T) {
	t.Parallel()

	lastUp := time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC)
	reader := incidentFixture()
	reader.targets = []string{"t-down", "missing", "t-up", "t-fail", "t-no-up"}
	src := &incidentTargetsLookup{
		targets: map[string]board.Target{
			"t-down": {
				ID: "t-down", Name: `Airlines, "Intl"`, Host: "air.example",
				State: board.StateDown, LastUp: lastUp.In(time.FixedZone("CET", 2*60*60)),
			},
			"t-up": {
				ID: "t-up", Name: "Cloud", Host: "cloud.example",
				State: board.StateUp, LastUp: lastUp.Add(time.Hour),
			},
			"t-no-up": {
				ID: "t-no-up", Name: "Never Up", Host: "never.example",
				State: board.StateDown,
			},
		},
		errs: map[string]error{"t-fail": errors.New("lookup failed")},
	}
	h := targetReadsHandler(t, api.Deps{Incidents: reader, Source: src})

	rec := do(h, http.MethodGet, "/api/v1/incidents/inc-1/targets", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON", ct)
	}

	calls, snapshots := src.snapshot()
	if snapshots != 0 {
		t.Fatalf("snapshot calls = %d, want point lookups only", snapshots)
	}
	wantCalls := []string{"t-down", "missing", "t-up", "t-fail", "t-no-up"}
	if strings.Join(calls, ",") != strings.Join(wantCalls, ",") {
		t.Fatalf("lookup calls = %v, want %v", calls, wantCalls)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []incidentTargetJSON
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 5 || env.Meta.Count != 5 {
		t.Fatalf("items = %+v, meta.count = %d; want 5", items, env.Meta.Count)
	}
	want := []incidentTargetJSON{
		{ID: "t-down", Label: `Airlines, "Intl" (air.example)`, LastUp: "2026-11-17T11:00:00Z"},
		{ID: "missing", Label: "missing"},
		{ID: "t-up", Label: "Cloud (cloud.example)"},
		{ID: "t-fail", Label: "t-fail"},
		{ID: "t-no-up", Label: "Never Up (never.example)"},
	}
	for i, w := range want {
		if items[i] != w {
			t.Errorf("item %d = %+v, want %+v", i, items[i], w)
		}
	}
	if got := strings.Count(string(env.Data), `"last_up"`); got != 1 {
		t.Fatalf("last_up should appear only on the down target with a recorded up observation: %s", env.Data)
	}
}

func TestIncidentTargetsSnapshotFallback(t *testing.T) {
	t.Parallel()

	reader := incidentFixture()
	reader.targets = []string{"t1"}
	src := &incidentTargetsSnapshotOnly{targets: []board.Target{
		{
			ID: "t1", Name: "Chase", Host: "chase.com",
			State: board.StateDown, LastUp: time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC),
		},
	}}
	h := targetReadsHandler(t, api.Deps{Incidents: reader, Source: src})

	rec := do(h, http.MethodGet, "/api/v1/incidents/inc-1/targets", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if src.calls != 1 {
		t.Fatalf("snapshot calls = %d, want 1 fallback", src.calls)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []incidentTargetJSON
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	want := []incidentTargetJSON{{ID: "t1", Label: "Chase (chase.com)", LastUp: "2026-11-17T11:00:00Z"}}
	if len(items) != 1 || items[0] != want[0] {
		t.Fatalf("items = %+v, want %+v", items, want)
	}
}

func TestIncidentTargetsEmptyIsEmptyList(t *testing.T) {
	t.Parallel()

	reader := incidentFixture()
	reader.targets = nil
	rec := do(targetReadsHandler(t, api.Deps{Incidents: reader}),
		http.MethodGet, "/api/v1/incidents/inc-1/targets", testToken)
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

func TestIncidentTargetsUnknownIncident(t *testing.T) {
	t.Parallel()

	src := &incidentTargetsLookup{}
	h := targetReadsHandler(t, api.Deps{Incidents: incidentFixture(), Source: src})
	for _, path := range []string{
		"/api/v1/incidents/missing/targets",
		"/api/v1/incidents/a/b/targets",
		"/api/v1/incidents/targets",
	} {
		rec := do(h, http.MethodGet, path, testToken)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
			continue
		}
		assertJSONError(t, rec, http.StatusNotFound, api.CodeNotFound)
	}
	if calls, snapshots := src.snapshot(); len(calls) != 0 || snapshots != 0 {
		t.Fatalf("unknown incident read targets: lookups=%v snapshots=%d", calls, snapshots)
	}
}

func TestIncidentTargetsUnconfiguredAndFailed(t *testing.T) {
	t.Parallel()

	src := &incidentTargetsLookup{}
	noLog := targetReadsHandler(t, api.Deps{Source: src})
	rec := do(noLog, http.MethodGet, "/api/v1/incidents/inc-1/targets", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "incidents are not configured") {
		t.Fatalf("body = %s, want incidents are not configured", rec.Body)
	}
	if calls, snapshots := src.snapshot(); len(calls) != 0 || snapshots != 0 {
		t.Fatalf("unconfigured incident reader read targets: lookups=%v snapshots=%d", calls, snapshots)
	}

	const secret = "store: SELECT failed on /secret/netweather.db"
	failed := incidentFixture()
	failed.err = errors.New(secret)
	rec = do(targetReadsHandler(t, api.Deps{Incidents: failed, Source: src}),
		http.MethodGet, "/api/v1/incidents/inc-1/targets", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "incident unavailable") {
		t.Fatalf("body = %s, want incident unavailable message", rec.Body)
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "SELECT") {
		t.Fatalf("failure leaked the internal error: %s", rec.Body)
	}
	if calls, snapshots := src.snapshot(); len(calls) != 0 || snapshots != 0 {
		t.Fatalf("failed incident lookup read targets: lookups=%v snapshots=%d", calls, snapshots)
	}
}

func TestIncidentTargetsMethodHeadAndAuth(t *testing.T) {
	t.Parallel()

	src := &incidentTargetsLookup{targets: map[string]board.Target{
		"t1": {
			ID: "t1", Name: "Chase", Host: "chase.com",
			State: board.StateDown, LastUp: time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC),
		},
	}}
	h := targetReadsHandler(t, api.Deps{Incidents: incidentFixture(), Source: src})

	rec := do(h, http.MethodGet, "/api/v1/incidents/inc-1/targets", "")
	assertJSONError(t, rec, http.StatusUnauthorized, api.CodeUnauthorized)

	rec = do(h, http.MethodGet, "/api/v1/incidents/inc-1/targets", "wrong-token")
	assertJSONError(t, rec, http.StatusUnauthorized, api.CodeUnauthorized)

	rec = do(h, http.MethodPost, "/api/v1/incidents/inc-1/targets", testToken)
	assertJSONError(t, rec, http.StatusMethodNotAllowed, api.CodeMethodNotAllowed)
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}

	rec = do(h, http.MethodHead, "/api/v1/incidents/inc-1/targets", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("HEAD Content-Type = %q, want JSON", ct)
	}
}
