package store //nolint:testpackage // exercises the unexported recordState paths

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
)

// seedState writes the target_state row recordState reads, so the history read
// under test runs with a previous state rather than taking the first-probe
// bootstrap path.
func seedState(t *testing.T, s *Store, targetID, class string, st state.State) {
	t.Helper()

	ctx := context.Background()
	if err := s.UpsertTarget(ctx, Target{
		ID: targetID, Host: targetID + ".example", Port: 443, Probe: "http",
		Name: targetID, Class: class, Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}
	ts := time.Now().UTC().UnixMilli()
	if _, err := s.writer.ExecContext(ctx, `
		INSERT INTO target_state (
			target_id, vantage_id, state, since, fail_streak, ok_streak, last_probe_at
		) VALUES (?, 'local', ?, ?, 0, 0, ?)`,
		targetID, string(st), ts, ts); err != nil {
		t.Fatal(err)
	}
}

func openHistoryStore(t *testing.T) (*Store, context.Context) {
	t.Helper()

	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "netweather.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	return s, ctx
}

// TestRecordStatePropagatesNeededObservationError pins the confirmation path's
// read error handling: when the rule needs the recent observations, a failed
// query must abort the write rather than silently deciding with zero history.
func TestRecordStatePropagatesNeededObservationError(t *testing.T) {
	t.Parallel()

	s, ctx := openHistoryStore(t)
	seedState(t, s, "ref1", "reference", state.Up)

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

	// A reference target's DOWN candidate is one of the two rules that reads
	// the newest observations ("two of three").
	p := Probe{
		TargetID: "ref1", VantageID: "local", TS: time.Now().UTC(),
		State: state.Down, Stage: "http", Confidence: "high",
	}
	if _, err := recordState(ctx, tx, p, p.TS.UnixMilli(), ""); err == nil {
		t.Fatal("recordState swallowed the recent-observation read error")
	} else if !strings.Contains(err.Error(), "recent observations") {
		t.Fatalf("recordState error = %v, want a recent observations error", err)
	}
}

// TestRecordStateSkipsUnneededObservationRead proves the optimisation: an UP
// probe on a service target is decided from target_state alone, so a missing
// probe table must not fail the write. This is the bulk of the scheduler's
// writes; the read it used to make was discarded.
func TestRecordStateSkipsUnneededObservationRead(t *testing.T) {
	t.Parallel()

	s, ctx := openHistoryStore(t)
	seedState(t, s, "svc1", "service", state.Up)

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DROP TABLE probe`); err != nil {
		t.Fatalf("drop probe: %v", err)
	}

	p := Probe{
		TargetID: "svc1", VantageID: "local", TS: time.Now().UTC(),
		State: state.Up, Stage: "http", Confidence: "high",
	}
	if _, err := recordState(ctx, tx, p, p.TS.UnixMilli(), ""); err != nil {
		t.Fatalf("recordState read history it does not need: %v", err)
	}

	var got string
	if err := tx.QueryRowContext(ctx,
		`SELECT state FROM target_state WHERE target_id = 'svc1' AND vantage_id = 'local'`).
		Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != string(state.Up) {
		t.Fatalf("state = %q, want %q", got, state.Up)
	}
}
