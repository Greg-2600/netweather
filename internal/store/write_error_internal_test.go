package store //nolint:testpackage // exercises the unexported recordState error path

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
)

// TestRecordStatePropagatesRecentObservationError pins the confirmation path's
// read error handling: a failed recent-observation query must abort the write
// rather than silently deciding with zero observations.
func TestRecordStatePropagatesRecentObservationError(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "netweather.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTarget(ctx, Target{
		ID: "t1", Host: "chase.com", Port: 443, Probe: "http",
		Name: "Chase", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	// The probe table is what recentObservations reads. Dropping it inside the
	// transaction leaves the earlier target_state query working.
	if _, err := tx.ExecContext(ctx, `DROP TABLE probe`); err != nil {
		t.Fatalf("drop probe: %v", err)
	}

	p := Probe{
		TargetID: "t1", VantageID: "local", TS: time.Now().UTC(),
		State: state.Up, Stage: "http", Confidence: "high",
	}
	if _, err := recordState(ctx, tx, p, p.TS.UnixMilli(), ""); err == nil {
		t.Fatal("recordState swallowed the recent-observation read error")
	} else if !strings.Contains(err.Error(), "recent observations") {
		t.Fatalf("recordState error = %v, want a recent observations error", err)
	}
}
