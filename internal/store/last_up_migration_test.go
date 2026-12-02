package store //nolint:testpackage // reads the embedded migration directly

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
)

// TestLastUpMigrationBackfillsFromRetainedProbes proves the backfill statement
// in migration 0027 is safe on an existing database: it fills the column from
// the retained probes and leaves NULL where no up probe exists.
func TestLastUpMigrationBackfillsFromRetainedProbes(t *testing.T) {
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
	for _, id := range []string{"a", "b"} {
		if err := s.UpsertTarget(ctx, Target{
			ID: id, Host: id + ".example", Port: 443, Probe: "http", Name: id,
			Class: "service", Tier: 2, IntervalS: 300,
		}); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, p := range []Probe{
		{TargetID: "a", VantageID: "local", TS: at, State: state.Up, Stage: "http", Confidence: "high"},
		{TargetID: "a", VantageID: "local", TS: at.Add(time.Hour), State: state.Down, Stage: "http", Confidence: "high"},
		{TargetID: "b", VantageID: "local", TS: at, State: state.Down, Stage: "http", Confidence: "high"},
	} {
		if err := s.Record(ctx, []Probe{p}); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate a database from before the column was filled.
	if _, err := s.writer.ExecContext(ctx, `UPDATE target_state SET last_up_at = NULL`); err != nil {
		t.Fatal(err)
	}

	body, err := migrationsFS.ReadFile("migrations/0027_target_state_last_up.sql")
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

	got := map[string]int64{}
	rows, err := s.reader.QueryContext(ctx, `SELECT target_id, COALESCE(last_up_at, 0) FROM target_state`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var v int64
		if err := rows.Scan(&id, &v); err != nil {
			t.Fatal(err)
		}
		got[id] = v
	}
	if got["a"] != at.UnixMilli() {
		t.Errorf("a last_up_at = %d, want %d", got["a"], at.UnixMilli())
	}
	if got["b"] != 0 {
		t.Errorf("b last_up_at = %d, want NULL (never up)", got["b"])
	}
}
