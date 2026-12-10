package store //nolint:testpackage // the benchmark seeds the unexported writer directly

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
)

var recordBenchBase = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// seedRecordBench builds a database with the retained probe history a target
// has in production. recentObservations reads the newest five rows for one
// target and vantage on every Record, so a short history would hide exactly the
// scan this benchmark exists to measure.
func seedRecordBench(b *testing.B, targets, history int, step time.Duration) (*Store, []string) {
	b.Helper()

	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(b.TempDir(), "record-bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = s.Close() })
	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		b.Fatal(err)
	}

	ids := make([]string, targets)
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	probeStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO probe (
			target_id, vantage_id, ts, bucket_30s, state, stage, confidence
		) VALUES (?, 'local', ?, ?, 'up', 'http', 'high')`)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = probeStmt.Close() }()

	for i := 0; i < targets; i++ {
		id := fmt.Sprintf("t%d", i)
		ids[i] = id
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO target (
				id, host, port, probe, name, class, tier, interval_s, created_at, updated_at
			) VALUES (?, ?, 443, 'http', ?, 'service', 2, 60, ?, ?)`,
			id, id+".example.com", id, recordBenchBase.UnixMilli(), recordBenchBase.UnixMilli()); err != nil {
			b.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO target_state (
				target_id, vantage_id, state, since, fail_streak, ok_streak,
				last_probe_at, last_up_at
			) VALUES (?, 'local', 'up', ?, 0, 0, ?, ?)`,
			id, recordBenchBase.UnixMilli(), recordBenchBase.UnixMilli(), recordBenchBase.UnixMilli()); err != nil {
			b.Fatal(err)
		}
		for j := 0; j < history; j++ {
			ts := recordBenchBase.Add(-time.Duration(history-j) * step)
			if _, err := probeStmt.ExecContext(ctx, id, ts.UnixMilli(), ts.UnixMilli()/30000); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	return s, ids
}

// BenchmarkRecordOneTarget measures the write path for a single due target with
// a full 72-hour reference history (one probe every 30 seconds).
func BenchmarkRecordOneTarget(b *testing.B) {
	s, ids := seedRecordBench(b, 1, 72*60*2, 30*time.Second)
	ctx := context.Background()
	p := Probe{
		TargetID: ids[0], VantageID: "local", State: state.Up,
		Stage: "http", Confidence: "high", Detail: "200 ok", Reason: "200 ok",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.TS = recordBenchBase.Add(time.Duration(i) * time.Second)
		if err := s.Record(ctx, []Probe{p}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkRecordBatch measures one scheduler step at the fleet's normal
// five-minute history: sixteen due targets committed in one transaction.
func BenchmarkRecordBatch(b *testing.B) {
	const targets = 16
	s, ids := seedRecordBench(b, targets, 72*12, 5*time.Minute)
	ctx := context.Background()
	probes := make([]Probe, targets)
	for i, id := range ids {
		probes[i] = Probe{
			TargetID: id, VantageID: "local", State: state.Up,
			Stage: "http", Confidence: "high", Detail: "200 ok", Reason: "200 ok",
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for j := range probes {
			probes[j].TS = recordBenchBase.Add(time.Duration(i*targets+j) * time.Second)
		}
		if err := s.Record(ctx, probes); err != nil {
			b.Fatal(err)
		}
	}
}
