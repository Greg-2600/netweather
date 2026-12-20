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

type recordingTargetVantages struct {
	rows    []store.VantageState
	err     error
	targets []string
}

func (f *recordingTargetVantages) TargetVantages(_ context.Context, targetID string) ([]store.VantageState, error) {
	f.targets = append(f.targets, targetID)
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func TestTargetVantagesReturnsRowsInReaderOrder(t *testing.T) {
	t.Parallel()

	cet := time.FixedZone("CET", 2*60*60)
	reader := &recordingTargetVantages{rows: []store.VantageState{
		{
			ID: "tor-de", Kind: `socks5, "exit"`, Role: "corroboration", State: "blocked",
			Since:               time.Date(2026, 11, 17, 14, 30, 0, 0, cet),
			Measurability:       "unmeasurable",
			MeasurabilityReason: `bot wall, "seen"` + "\nretry",
		},
		{ID: "local", Kind: "direct", Role: "primary", State: "down"},
		{
			ID: "tor-jp", Kind: "socks5", Role: "corroboration",
			State: "up_reachability", Measurability: "ok",
			Since: time.Date(2026, 11, 17, 13, 0, 0, 0, time.UTC),
		},
	}}
	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}
	h := targetReadsHandler(t, api.Deps{Targets: targets, Vantages: reader})
	rec := do(h, http.MethodGet, "/api/v1/targets/2/vantages", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}

	if len(reader.targets) != 1 || reader.targets[0] != "2" {
		t.Fatalf("vantage reads = %+v, want one read for target 2", reader.targets)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		Vantage             string `json:"vantage"`
		Kind                string `json:"kind"`
		Role                string `json:"role"`
		Country             string `json:"country"`
		State               string `json:"state"`
		Measurability       string `json:"measurability"`
		MeasurabilityReason string `json:"measurability_reason"`
		Since               string `json:"since"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || env.Meta.Count != 3 {
		t.Fatalf("items = %+v, meta.count = %d; want 3", items, env.Meta.Count)
	}
	want := []struct {
		vantage, kind, role, country, state, measurability, reason, since string
	}{
		{
			"tor-de", `socks5, "exit"`, "corroboration", "DE", "blocked", "unmeasurable",
			`bot wall, "seen"` + "\nretry", "2026-11-17T12:30:00Z",
		},
		{"local", "direct", "primary", "", "down", "ok", "", ""},
		{"tor-jp", "socks5", "corroboration", "JP", "up_reachability", "ok", "", "2026-11-17T13:00:00Z"},
	}
	for i, w := range want {
		got := items[i]
		if got.Vantage != w.vantage || got.Kind != w.kind || got.Role != w.role ||
			got.Country != w.country || got.State != w.state ||
			got.Measurability != w.measurability || got.MeasurabilityReason != w.reason ||
			got.Since != w.since {
			t.Errorf("item %d = %+v, want %+v", i, got, w)
		}
	}
	got := string(env.Data)
	if strings.Count(got, `"country"`) != 2 {
		t.Fatalf("country should be omitted when no pinned country applies: %s", got)
	}
	if strings.Count(got, `"measurability_reason"`) != 1 {
		t.Fatalf("measurability_reason should be omitted when measurable: %s", got)
	}
	if strings.Count(got, `"since"`) != 2 {
		t.Fatalf("since should be omitted when unknown: %s", got)
	}
}

func TestTargetVantagesEmptyIsEmptyList(t *testing.T) {
	t.Parallel()

	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}
	h := targetReadsHandler(t, api.Deps{
		Targets:  targets,
		Vantages: &recordingTargetVantages{},
	})
	rec := do(h, http.MethodGet, "/api/v1/targets/2/vantages", testToken)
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

func TestTargetVantagesUnknownTargetIsNotFound(t *testing.T) {
	t.Parallel()

	reader := &recordingTargetVantages{}
	h := targetReadsHandler(t, api.Deps{
		Targets:  &fakeTargets{rows: map[string]store.TargetRow{}},
		Vantages: reader,
	})
	for _, path := range []string{
		"/api/v1/targets/missing/vantages",
		"/api/v1/targets/a/b/vantages",
		"/api/v1/targets/2/vantages/extra",
	} {
		rec := do(h, http.MethodGet, path, testToken)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404; body=%s", path, rec.Code, rec.Body)
		}
	}
	if len(reader.targets) != 0 {
		t.Fatalf("vantage reads = %+v, want none for an unknown target", reader.targets)
	}
}

func TestTargetVantagesFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	validTargets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}

	noTargets := targetReadsHandler(t, api.Deps{Vantages: &recordingTargetVantages{}})
	rec := do(noTargets, http.MethodGet, "/api/v1/targets/2/vantages", testToken)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "Targets are not configured") {
		t.Fatalf("unwired target lookup = %d %s, want 503 targets-not-configured", rec.Code, rec.Body)
	}

	unwired := targetReadsHandler(t, api.Deps{Targets: validTargets})
	rec = do(unwired, http.MethodGet, "/api/v1/targets/2/vantages", testToken)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "Vantage comparison is not configured") {
		t.Fatalf("unwired vantages = %d %s, want 503 vantages-not-configured", rec.Code, rec.Body)
	}

	tests := []struct {
		name   string
		target *fakeTargets
		reader *recordingTargetVantages
	}{
		{
			name:   "target lookup fails",
			target: &fakeTargets{err: errors.New("db down")},
			reader: &recordingTargetVantages{},
		},
		{
			name:   "vantage read fails",
			target: validTargets,
			reader: &recordingTargetVantages{err: errors.New("db down")},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := targetReadsHandler(t, api.Deps{Targets: tc.target, Vantages: tc.reader})
			rec := do(h, http.MethodGet, "/api/v1/targets/2/vantages", testToken)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "db down") {
				t.Fatalf("response leaked the internal failure: %s", rec.Body)
			}
		})
	}
}

func TestTargetVantagesMethodAndAuth(t *testing.T) {
	t.Parallel()

	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}
	h := targetReadsHandler(t, api.Deps{
		Targets:  targets,
		Vantages: &recordingTargetVantages{},
	})
	rec := do(h, http.MethodPost, "/api/v1/targets/2/vantages", testToken)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
	rec = do(h, http.MethodGet, "/api/v1/targets/2/vantages", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
	rec = do(h, http.MethodHead, "/api/v1/targets/2/vantages", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
}
