package store //nolint:testpackage // exercises the degraded-history return path

import (
	"context"
	"testing"
	"time"
)

// TestFleetHealthHistoryFailureLeavesBandUnavailable pins the documented
// degradation: when the baseline history cannot be read, the counters are
// still useful, so the overview returns them with no band instead of failing
// the whole read or inventing a baseline.
func TestFleetHealthHistoryFailureLeavesBandUnavailable(t *testing.T) {
	t.Parallel()

	s := brokenStore(t,
		`CREATE TABLE target (id TEXT, enabled INTEGER)`,
		`CREATE TABLE target_state (target_id TEXT, vantage_id TEXT, state TEXT, measurability TEXT, last_probe_at INTEGER)`,
		`INSERT INTO target VALUES ('up', 1)`,
		`INSERT INTO target_state VALUES ('up', 'local', 'up', 'ok', 0)`,
	)

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	got, err := s.FleetHealth(context.Background(), "local", now)
	if err != nil {
		t.Fatalf("a missing history table should degrade, not fail: %v", err)
	}
	if got.Total != 1 || got.Judged != 1 || got.Healthy != 1 || got.Coverage != 1 {
		t.Fatalf("counters = %+v, want one measurable UP target", got)
	}
	if got.Band || got.Samples != 0 || got.Window != 28 {
		t.Fatalf("band = %+v, want learning over the documented window", got)
	}
}
