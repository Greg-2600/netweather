package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

// vantageProbes records the vantage and window the handlers pass to the store.
// The target endpoints each default an unset vantage to "local"; asserting on
// what the reader receives is the only way to see that fallback from outside.
type vantageProbes struct {
	exists     bool
	existsErr  error
	seriesErr  error
	series     []store.Rollup
	rows       []store.ProbeRow
	vantage    string
	resolution string
}

func (p *vantageProbes) TargetExists(context.Context, string) (bool, error) {
	return p.exists, p.existsErr
}

func (p *vantageProbes) RecentProbes(_ context.Context, _, vantage string, _ int) ([]store.ProbeRow, error) {
	p.vantage = vantage
	return p.rows, nil
}

func (p *vantageProbes) Series(_ context.Context, _, vantage, resolution string, _, _ time.Time) ([]store.Rollup, error) {
	p.vantage = vantage
	p.resolution = resolution
	return p.series, p.seriesErr
}

type vantageTargets struct {
	row     store.TargetRow
	vantage string
}

func (t *vantageTargets) TargetByID(_ context.Context, vantage, _ string) (store.TargetRow, error) {
	t.vantage = vantage
	return t.row, nil
}

type vantageCoverage struct {
	vantage string
}

func (c *vantageCoverage) Coverage(_ context.Context, vantage string, _ time.Time) (store.Coverage, error) {
	c.vantage = vantage
	return store.Coverage{}, nil
}

// targetReadsHandler deliberately leaves Deps.Vantage empty: the endpoints are
// responsible for defaulting to "local" rather than inheriting a config value.
func targetReadsHandler(t *testing.T, deps api.Deps) http.Handler {
	t.Helper()

	deps.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	if deps.Version == "" {
		deps.Version = "test"
	}
	if deps.Commit == "" {
		deps.Commit = "deadbeef"
	}
	if deps.StartedAt.IsZero() {
		deps.StartedAt = time.Now()
	}
	h, err := api.New(api.Config{Listen: "127.0.0.1:2600", Token: testToken}, deps)
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	return h
}

func TestTargetReadsDefaultToLocalVantage(t *testing.T) {
	t.Parallel()

	probes := &vantageProbes{exists: true}
	targets := &vantageTargets{row: store.TargetRow{
		Target: store.Target{ID: "t1", Host: "chase.com", Name: "Chase", Class: "service"},
	}}
	cov := &vantageCoverage{}
	h := targetReadsHandler(t, api.Deps{Targets: targets, Probes: probes, Coverage: cov})

	tests := []struct {
		name string
		path string
		read func()
	}{
		{"target detail", "/api/v1/targets/t1", func() {
			if targets.vantage != "local" {
				t.Errorf("detail read vantage = %q, want local", targets.vantage)
			}
		}},
		{"probe history", "/api/v1/targets/t1/probes", func() {
			if probes.vantage != "local" {
				t.Errorf("probe read vantage = %q, want local", probes.vantage)
			}
		}},
		{"series", "/api/v1/targets/t1/series", func() {
			if probes.vantage != "local" {
				t.Errorf("series read vantage = %q, want local", probes.vantage)
			}
			// The default resolution is the 5-minute bucket, not an empty
			// string the store would have to interpret.
			if probes.resolution != "5m" {
				t.Errorf("series resolution = %q, want 5m", probes.resolution)
			}
		}},
		{"coverage", "/api/v1/coverage", func() {
			if cov.vantage != "local" {
				t.Errorf("coverage read vantage = %q, want local", cov.vantage)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(h, http.MethodGet, tc.path, testToken)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
			}
			tc.read()
		})
	}
}

func TestSeriesReaderFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		reader *vantageProbes
	}{
		{
			name:   "target lookup fails",
			reader: &vantageProbes{exists: true, existsErr: errors.New("db down")},
		},
		{
			name:   "series read fails",
			reader: &vantageProbes{exists: true, seriesErr: errors.New("db down")},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(targetReadsHandler(t, api.Deps{Probes: tc.reader}),
				http.MethodGet, "/api/v1/targets/t1/series", testToken)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503", rec.Code)
			}
		})
	}
}

func TestTargetListSurvivesVantageReadFailures(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	source := board.NewMemory(
		board.Target{ID: "1", Host: "chase.com", Class: "service", State: board.StateUp, Since: since},
	)

	t.Run("fleet read failure is a missing block", func(t *testing.T) {
		fleet := &fakeFleetVantageStates{err: errors.New("db down")}
		rec := do(targetReadsHandler(t, api.Deps{Source: source, Vantages: fleet}),
			http.MethodGet, "/api/v1/targets", testToken)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if fleet.fleetCalls != 1 || fleet.perCalls != 0 {
			t.Fatalf("fleet calls = %d, per-target calls = %d", fleet.fleetCalls, fleet.perCalls)
		}
		if strings.Contains(rec.Body.String(), `"vantages"`) {
			t.Fatalf("a failed fleet read emitted a vantages block: %s", rec.Body)
		}
	})

	t.Run("per-target read failure is a missing block", func(t *testing.T) {
		per := &fakeVantageStates{err: errors.New("db down")}
		h := targetReadsHandler(t, api.Deps{Source: source, Vantages: per})

		rec := do(h, http.MethodGet, "/api/v1/targets", testToken)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if strings.Contains(rec.Body.String(), `"vantages"`) {
			t.Fatalf("a failed per-target read emitted a vantages block: %s", rec.Body)
		}

		targets := &fakeTargets{rows: map[string]store.TargetRow{
			"1": {Target: store.Target{ID: "1", Host: "chase.com", Class: "service"}},
		}}
		rec = do(targetReadsHandler(t, api.Deps{Targets: targets, Vantages: per}),
			http.MethodGet, "/api/v1/targets/1", testToken)
		if rec.Code != http.StatusOK {
			t.Fatalf("detail status = %d, want 200", rec.Code)
		}
		if strings.Contains(rec.Body.String(), `"vantages"`) {
			t.Fatalf("a failed per-target read emitted a vantages block: %s", rec.Body)
		}
	})
}

func TestTargetListUnavailableOnSnapshotFailure(t *testing.T) {
	t.Parallel()

	rec := do(targetReadsHandler(t, api.Deps{Source: failingSource{}}),
		http.MethodGet, "/api/v1/targets", testToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	var e errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("error body is not JSON: %v", err)
	}
	if e.Error.Code != api.CodeUnavailable {
		t.Fatalf("code = %q, want %q", e.Error.Code, api.CodeUnavailable)
	}
}
