package store //nolint:testpackage // pins the unexported write-path query and its plan

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/state"
)

// TestRecentObservationsUseTargetIndex pins the plan behind every Record call.
// The vantage-first probe index is larger than the target-first one, and using
// it here walks the whole retained history at a busy vantage to find five rows
// for one target.
func TestRecentObservationsUseTargetIndex(t *testing.T) {
	t.Parallel()

	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "plan.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	rows, err := s.writer.QueryContext(context.Background(),
		"EXPLAIN QUERY PLAN "+recentObservationsQuery, "t1", "local")
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan.WriteString(detail)
		plan.WriteString("\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	if !strings.Contains(plan.String(), "probe_target_ts") {
		t.Fatalf("recent observations are not using probe_target_ts:\n%s", plan.String())
	}
	if strings.Contains(plan.String(), "probe_vantage_ts") {
		t.Fatalf("recent observations regressed to probe_vantage_ts:\n%s", plan.String())
	}
}

// TestRecentObservationsOrderByProbeTime documents the ordering: "newest" is
// the probe timestamp, not the insertion id, so a late-arriving backfill does
// not displace newer observations from the confirmation window.
func TestRecentObservationsOrderByProbeTime(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "order.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatalf("EnsureVantage: %v", err)
	}
	if err := s.UpsertTarget(ctx, Target{
		ID: "t1", Host: "t1.example.com", Port: 443, Probe: "http",
		Name: "t1", Class: "service", Tier: 2, IntervalS: 60,
	}); err != nil {
		t.Fatalf("UpsertTarget: %v", err)
	}

	// Insertion order is 100, 300, 200; the newest observation by time is 300.
	for _, ts := range []int64{100, 300, 200} {
		if _, err := s.writer.ExecContext(ctx, `
			INSERT INTO probe (target_id, vantage_id, ts, bucket_30s, state, stage, confidence, detail)
			VALUES ('t1', 'local', ?, ?, ?, 'http', 'high', ?)`,
			ts, ts/30000, string(state.Up), fmt.Sprintf("ts:%d", ts)); err != nil {
			t.Fatalf("insert probe %d: %v", ts, err)
		}
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	got, err := recentObservations(ctx, tx, "t1", "local")
	if err != nil {
		t.Fatalf("recentObservations: %v", err)
	}
	want := []string{"\x00ts:300", "\x00ts:200", "\x00ts:100"}
	if len(got) != len(want) {
		t.Fatalf("observations = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].signature != want[i] {
			t.Fatalf("observation %d = %q, want %q", i, got[i].signature, want[i])
		}
	}
}
