package store //nolint:testpackage // reads the embedded migration directly

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
)

// TestTargetStateMeasurabilityMigrationBackfillsLocal proves migration 0029
// copies the old target flag onto the primary vantage only. A pre-migration
// database has no per-vantage value, so a second vantage starts at 'ok'.
func TestTargetStateMeasurabilityMigrationBackfillsLocal(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "netweather.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureVantage(ctx, "tor-us", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTarget(ctx, Target{
		ID: "a", Host: "a.example", Port: 443, Probe: "http", Name: "a",
		Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, vantage := range []string{"local", "tor-us"} {
		if err := s.Record(ctx, []Probe{{
			TargetID: "a", VantageID: vantage, TS: at, State: state.Up,
			Stage: "http", Confidence: "high",
		}}); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate a database from before 0029: target carried the only flag.
	if _, err := s.writer.ExecContext(ctx,
		`UPDATE target SET measurability = 'unmeasurable' WHERE id = 'a'`); err != nil {
		t.Fatal(err)
	}

	body, err := migrationsFS.ReadFile("migrations/0029_target_state_measurability.sql")
	if err != nil {
		t.Fatal(err)
	}
	idx := strings.Index(string(body), "UPDATE target_state")
	if idx < 0 {
		t.Fatal("backfill statement not found in the migration")
	}
	if _, err := s.writer.ExecContext(ctx, string(body)[idx:]); err != nil {
		t.Fatalf("backfill: %v", err)
	}

	got := map[string]string{}
	rows, err := s.reader.QueryContext(ctx, `
		SELECT vantage_id, measurability FROM target_state WHERE target_id = 'a'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var vantage, measurability string
		if err := rows.Scan(&vantage, &measurability); err != nil {
			t.Fatal(err)
		}
		got[vantage] = measurability
	}
	if got["local"] != "unmeasurable" {
		t.Errorf("local = %q, want unmeasurable", got["local"])
	}
	if got["tor-us"] != "ok" {
		t.Errorf("tor-us = %q, want ok", got["tor-us"])
	}
}
