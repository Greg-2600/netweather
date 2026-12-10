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
	// Migration 0030 removed that column from the current schema, so put the
	// legacy column back just for this replay.
	if _, err := s.writer.ExecContext(ctx, `
		ALTER TABLE target ADD COLUMN measurability TEXT NOT NULL DEFAULT 'ok'
			CHECK (measurability IN ('ok','mostly_blocked','unmeasurable'))`); err != nil {
		t.Fatal(err)
	}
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

// TestTargetMeasurabilityAliasDropped proves migration 0030 removed the
// target-level alias after every reader moved to target_state. The per-vantage
// columns stay, because that is the source of truth now.
func TestTargetMeasurabilityAliasDropped(t *testing.T) {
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
	if err := s.UpsertTarget(ctx, Target{
		ID: "a", Host: "a.example", Port: 443, Probe: "http", Name: "a",
		Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Record(ctx, []Probe{{
		TargetID: "a", VantageID: "local", TS: time.Now().UTC(),
		State: state.Up, Stage: "http", Confidence: "high",
	}}); err != nil {
		t.Fatal(err)
	}

	// Simulate a schema-29 database with data: the alias column and the
	// per-vantage row, which must survive the drop.
	if _, err := s.writer.ExecContext(ctx, `
		ALTER TABLE target ADD COLUMN measurability TEXT NOT NULL DEFAULT 'ok'
			CHECK (measurability IN ('ok','mostly_blocked','unmeasurable'))`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.writer.ExecContext(ctx,
		`UPDATE target SET measurability = 'unmeasurable' WHERE id = 'a'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.writer.ExecContext(ctx, `
		UPDATE target_state SET measurability = 'unmeasurable', measurability_reason = 'legacy'
		WHERE target_id = 'a' AND vantage_id = 'local'`); err != nil {
		t.Fatal(err)
	}

	body, err := migrationsFS.ReadFile("migrations/0030_drop_target_measurability.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.writer.ExecContext(ctx, string(body)); err != nil {
		t.Fatalf("drop alias: %v", err)
	}

	targetColumns := tableColumns(t, s, "target")
	if _, ok := targetColumns["measurability"]; ok {
		t.Error("target still has the measurability alias column")
	}
	stateColumns := tableColumns(t, s, "target_state")
	for _, column := range []string{"measurability", "measurability_reason", "measurability_at"} {
		if _, ok := stateColumns[column]; !ok {
			t.Errorf("target_state lost the %s column", column)
		}
	}

	var (
		measurability string
		reason        string
	)
	if err := s.reader.QueryRowContext(ctx, `
		SELECT measurability, COALESCE(measurability_reason, '')
		FROM target_state WHERE target_id = 'a' AND vantage_id = 'local'`).
		Scan(&measurability, &reason); err != nil {
		t.Fatal(err)
	}
	if measurability != "unmeasurable" || reason != "legacy" {
		t.Fatalf("target_state = %q/%q, want the row to survive", measurability, reason)
	}
}

func tableColumns(t *testing.T, s *Store, table string) map[string]struct{} {
	t.Helper()

	rows, err := s.reader.QueryContext(context.Background(),
		`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()

	columns := make(map[string]struct{})
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		columns[name] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return columns
}
