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

type recordingTargetMaintenance struct {
	rows  []store.MaintenanceWindow
	err   error
	limit int
	calls int
}

func (f *recordingTargetMaintenance) MaintenanceWindows(_ context.Context, limit int) ([]store.MaintenanceWindow, error) {
	f.calls++
	f.limit = limit
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f *recordingTargetMaintenance) CreateMaintenanceWindow(context.Context, string, string, time.Time, time.Time) (int64, error) {
	return 0, errors.New("not used")
}

func (f *recordingTargetMaintenance) CompleteMaintenanceWindow(context.Context, int64, time.Time) error {
	return errors.New("not used")
}

func TestTargetMaintenanceReturnsMatchingActiveWindowsInReaderOrder(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	cet := time.FixedZone("CET", 2*60*60)
	reader := &recordingTargetMaintenance{rows: []store.MaintenanceWindow{
		{
			ID: 9, Components: `airline, "edge"`, Reason: "core switch upgrade",
			StartsAt: now.Add(-2 * time.Hour).In(cet), EndsAt: now.Add(time.Hour).In(cet),
		},
		{
			ID: 3, Components: "cdn=akamai", Reason: "edge maintenance",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(2 * time.Hour),
		},
		{
			ID: 4, Components: "airline", Reason: "future window",
			StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour),
		},
		{
			ID: 5, Components: "airline", Reason: "completed window",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour), CompletedAt: now.Add(-time.Minute),
		},
		{
			ID: 6, Components: "airline", Reason: "ended window",
			StartsAt: now.Add(-2 * time.Hour), EndsAt: now.Add(-time.Hour),
		},
		{
			ID: 7, Components: "host=other.com", Reason: "other target",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
		},
		{
			ID: 8, Components: " id=2 ", Reason: "bare field token",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
		},
		{
			ID: 10, Components: "class=SERVICE", Reason: "class token",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
		},
		{
			ID: 11, Components: "airlin", Reason: "substring must not match",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
		},
		{
			ID: 12, Components: "sector=banking", Reason: "other field value",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
		},
	}}
	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{
			ID: "2", Host: "united.com", Sector: "airline",
			Class: "service", CDN: "akamai",
		}},
	}}
	h := targetReadsHandler(t, api.Deps{Targets: targets, Maintenance: reader})
	rec := do(h, http.MethodGet, "/api/v1/targets/2/maintenance", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		ID          int64   `json:"id"`
		Components  string  `json:"components"`
		Reason      string  `json:"reason"`
		StartsAt    string  `json:"starts_at"`
		EndsAt      string  `json:"ends_at"`
		CompletedAt *string `json:"completed_at"`
		State       string  `json:"state"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 || env.Meta.Count != 4 {
		t.Fatalf("items = %d, meta.count = %d; want 4\n%s", len(items), env.Meta.Count, rec.Body)
	}
	wantIDs := []int64{9, 3, 8, 10}
	for i, wantID := range wantIDs {
		if items[i].ID != wantID {
			t.Errorf("item %d id = %d, want %d (reader order)", i, items[i].ID, wantID)
		}
		if items[i].State != "active" || items[i].CompletedAt != nil {
			t.Errorf("item %d state/completed_at = %q/%v, want active/absent", i, items[i].State, items[i].CompletedAt)
		}
	}
	first := items[0]
	if first.Components != `airline, "edge"` || first.Reason != "core switch upgrade" {
		t.Errorf("first item = %+v", first)
	}
	if first.StartsAt != now.Add(-2*time.Hour).Format(time.RFC3339) ||
		first.EndsAt != now.Add(time.Hour).Format(time.RFC3339) {
		t.Errorf("first item times = %q/%q, want UTC %q/%q", first.StartsAt, first.EndsAt,
			now.Add(-2*time.Hour).Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339))
	}
	if reader.calls != 1 || reader.limit != 50 {
		t.Errorf("maintenance reads = %d, limit = %d; want one read of 50", reader.calls, reader.limit)
	}
}

func TestTargetMaintenanceEmptyIsAnEmptyList(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	reader := &recordingTargetMaintenance{rows: []store.MaintenanceWindow{{
		ID: 1, Components: "host=other.com", Reason: "not this target",
		StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
	}}}
	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "united.com", Class: "service"}},
	}}
	h := targetReadsHandler(t, api.Deps{Targets: targets, Maintenance: reader})
	rec := do(h, http.MethodGet, "/api/v1/targets/2/maintenance", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if string(env.Data) != "[]" || env.Meta.Count != 0 {
		t.Fatalf("empty data = %s, meta.count = %d; want [] and 0", env.Data, env.Meta.Count)
	}
}

func TestTargetMaintenanceUnknownTargetIsNotFound(t *testing.T) {
	t.Parallel()

	reader := &recordingTargetMaintenance{}
	targets := &fakeTargets{rows: map[string]store.TargetRow{}}
	h := targetReadsHandler(t, api.Deps{Targets: targets, Maintenance: reader})

	for _, path := range []string{
		"/api/v1/targets/missing/maintenance",
		"/api/v1/targets/a/b/maintenance",
	} {
		rec := do(h, http.MethodGet, path, testToken)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404; body=%s", path, rec.Code, rec.Body)
		}
	}
	if reader.calls != 0 {
		t.Fatalf("unknown target read maintenance %d times", reader.calls)
	}
}

func TestTargetMaintenanceFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "united.com"}},
	}}
	noMaintenance := targetReadsHandler(t, api.Deps{Targets: targets})
	rec := do(noMaintenance, http.MethodGet, "/api/v1/targets/2/maintenance", testToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired maintenance status = %d, want 503; body=%s", rec.Code, rec.Body)
	}

	noTargets := targetReadsHandler(t, api.Deps{Maintenance: &recordingTargetMaintenance{}})
	rec = do(noTargets, http.MethodGet, "/api/v1/targets/2/maintenance", testToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired targets status = %d, want 503; body=%s", rec.Code, rec.Body)
	}

	tests := []struct {
		name    string
		targets *fakeTargets
		reader  *recordingTargetMaintenance
	}{
		{
			name:    "target lookup fails",
			targets: &fakeTargets{err: errors.New("db down")},
			reader:  &recordingTargetMaintenance{},
		},
		{
			name:    "maintenance read fails",
			targets: targets,
			reader:  &recordingTargetMaintenance{err: errors.New("db down")},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := targetReadsHandler(t, api.Deps{Targets: tc.targets, Maintenance: tc.reader})
			rec := do(h, http.MethodGet, "/api/v1/targets/2/maintenance", testToken)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "db down") {
				t.Fatalf("internal error leaked into response: %s", rec.Body)
			}
			var env errorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if env.Error.Code != "unavailable" {
				t.Fatalf("error code = %q, want unavailable", env.Error.Code)
			}
		})
	}
}

func TestTargetMaintenanceMethodAndAuth(t *testing.T) {
	t.Parallel()

	h := targetReadsHandler(t, api.Deps{
		Targets: &fakeTargets{rows: map[string]store.TargetRow{
			"2": {Target: store.Target{ID: "2"}},
		}},
		Maintenance: &recordingTargetMaintenance{},
	})
	rec := do(h, http.MethodPost, "/api/v1/targets/2/maintenance", testToken)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
	rec = do(h, http.MethodGet, "/api/v1/targets/2/maintenance", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
}
