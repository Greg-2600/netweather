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

type recordingTargetProvenance struct {
	rows    []store.TargetSource
	err     error
	targets []string
}

func (f *recordingTargetProvenance) TargetSources(_ context.Context, targetID string) ([]store.TargetSource, error) {
	f.targets = append(f.targets, targetID)
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func TestTargetSourcesReturnsRowsInReaderOrder(t *testing.T) {
	t.Parallel()

	cet := time.FixedZone("CET", 2*60*60)
	reader := &recordingTargetProvenance{rows: []store.TargetSource{
		{
			TargetID: "2", Source: `seed, "builtin"`,
			FetchedAt: time.Date(2026, 12, 15, 12, 0, 0, 0, cet),
			SHA256:    provenanceSHA,
		},
		{
			TargetID: "2", Source: "config:/config/targets.yaml",
			SHA256: "abc123",
		},
		{
			TargetID: "2", Source: "manual:operator",
			FetchedAt: time.Date(2026, 12, 15, 10, 1, 0, 0, time.UTC),
			SHA256:    "def456",
		},
	}}
	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}
	h := targetReadsHandler(t, api.Deps{Targets: targets, Provenance: reader})
	rec := do(h, http.MethodGet, "/api/v1/targets/2/sources", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}

	if len(reader.targets) != 1 || reader.targets[0] != "2" {
		t.Fatalf("provenance reads = %+v, want one read for target 2", reader.targets)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		Source    string `json:"source"`
		FetchedAt string `json:"fetched_at"`
		SHA256    string `json:"sha256"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || env.Meta.Count != 3 {
		t.Fatalf("items = %+v, meta.count = %d; want 3", items, env.Meta.Count)
	}
	want := []struct {
		source, fetched, sha string
	}{
		{`seed, "builtin"`, "2026-12-15T10:00:00Z", provenanceSHA},
		{"config:/config/targets.yaml", "", "abc123"},
		{"manual:operator", "2026-12-15T10:01:00Z", "def456"},
	}
	for i, w := range want {
		got := items[i]
		if got.Source != w.source || got.FetchedAt != w.fetched || got.SHA256 != w.sha {
			t.Errorf("item %d = %+v, want %+v", i, got, w)
		}
	}
	if got := string(env.Data); strings.Count(got, `"fetched_at"`) != 2 {
		t.Fatalf("fetched_at should be omitted when unknown: %s", got)
	}
}

func TestTargetSourcesEmptyIsEmptyList(t *testing.T) {
	t.Parallel()

	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}
	h := targetReadsHandler(t, api.Deps{
		Targets:    targets,
		Provenance: &recordingTargetProvenance{},
	})
	rec := do(h, http.MethodGet, "/api/v1/targets/2/sources", testToken)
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

func TestTargetSourcesUnknownTargetIsNotFound(t *testing.T) {
	t.Parallel()

	reader := &recordingTargetProvenance{}
	h := targetReadsHandler(t, api.Deps{
		Targets:    &fakeTargets{rows: map[string]store.TargetRow{}},
		Provenance: reader,
	})
	for _, path := range []string{
		"/api/v1/targets/missing/sources",
		"/api/v1/targets/a/b/sources",
		"/api/v1/targets/2/sources/extra",
	} {
		rec := do(h, http.MethodGet, path, testToken)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404; body=%s", path, rec.Code, rec.Body)
		}
	}
	if len(reader.targets) != 0 {
		t.Fatalf("provenance reads = %+v, want none for an unknown target", reader.targets)
	}
}

func TestTargetSourcesFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	validTargets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}

	noTargets := targetReadsHandler(t, api.Deps{Provenance: &recordingTargetProvenance{}})
	rec := do(noTargets, http.MethodGet, "/api/v1/targets/2/sources", testToken)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "Targets are not configured") {
		t.Fatalf("unwired target lookup = %d %s, want 503 targets-not-configured", rec.Code, rec.Body)
	}

	unwired := targetReadsHandler(t, api.Deps{Targets: validTargets})
	rec = do(unwired, http.MethodGet, "/api/v1/targets/2/sources", testToken)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "Provenance is not configured") {
		t.Fatalf("unwired provenance = %d %s, want 503 provenance-not-configured", rec.Code, rec.Body)
	}

	tests := []struct {
		name   string
		target *fakeTargets
		reader *recordingTargetProvenance
	}{
		{
			name:   "target lookup fails",
			target: &fakeTargets{err: errors.New("db down")},
			reader: &recordingTargetProvenance{},
		},
		{
			name:   "provenance read fails",
			target: validTargets,
			reader: &recordingTargetProvenance{err: errors.New("db down")},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := targetReadsHandler(t, api.Deps{Targets: tc.target, Provenance: tc.reader})
			rec := do(h, http.MethodGet, "/api/v1/targets/2/sources", testToken)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "db down") {
				t.Fatalf("response leaked the internal failure: %s", rec.Body)
			}
		})
	}
}

func TestTargetSourcesMethodAndAuth(t *testing.T) {
	t.Parallel()

	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}
	h := targetReadsHandler(t, api.Deps{
		Targets:    targets,
		Provenance: &recordingTargetProvenance{},
	})
	rec := do(h, http.MethodPost, "/api/v1/targets/2/sources", testToken)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
	rec = do(h, http.MethodGet, "/api/v1/targets/2/sources", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
}
