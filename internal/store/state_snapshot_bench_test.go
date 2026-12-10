package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

var stateBenchBase = time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

// openStateBench builds the fleet shape the live event stream reads: 1000
// targets with stored state, probe history, learned certificate data, a cached
// logo, and a DNS divergence row. Those extra columns are what the full board
// query joins; the state-delta query should skip them.
func openStateBench(b *testing.B) *store.Store {
	b.Helper()

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(b.TempDir(), "state-bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })

	if err := st.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		b.Fatal(err)
	}

	const fleet = 1000
	probes := make([]store.Probe, 0, fleet*3)
	for i := 0; i < fleet; i++ {
		id := fmt.Sprintf("t%04d", i)
		if err := st.UpsertTarget(ctx, store.Target{
			ID: id, Host: id + ".example.com", Port: 443, Probe: "http",
			Name: id, Class: "service", Tier: 2, IntervalS: 300,
		}); err != nil {
			b.Fatal(err)
		}
		for j := 0; j < 3; j++ {
			probes = append(probes, store.Probe{
				TargetID: id, VantageID: "local",
				TS:    stateBenchBase.Add(time.Duration(j) * time.Minute),
				State: state.Up, Stage: "http", ErrorClass: "http_200",
				HTTPStatus: 200, LatencyMS: 100, Confidence: "high",
				Detail: "http 200",
			})
		}
	}
	if err := st.Record(ctx, probes); err != nil {
		b.Fatal(err)
	}

	// Seed the joins TargetsWithState performs but TargetStates does not.
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(st.Path()))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	tx, err := raw.Begin()
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	at := stateBenchBase.UnixMilli()
	for i := 0; i < fleet; i++ {
		id := fmt.Sprintf("t%04d", i)
		if _, err := tx.Exec(`INSERT INTO cert_pin (target_id, issuer_set, first_seen, last_seen, chain_len)
			VALUES (?, 'issuer-a', ?, ?, 2)`, id, at, at); err != nil {
			b.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO cert_pin (target_id, issuer_set, first_seen, last_seen, chain_len, intermediate_spki)
			VALUES (?, 'issuer-b', ?, ?, 3, 'spki')`, id, at, at); err != nil {
			b.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO cert_leaf (target_id, fingerprint, first_seen, last_seen)
			VALUES (?, ?, ?, ?)`, id, "leaf-"+id, at, at); err != nil {
			b.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO target_logo (target_id, status, content_type, bytes, fetched_at, next_fetch_at)
			VALUES (?, 'ok', 'image/png', x'00', ?, ?)`, id, at, at); err != nil {
			b.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO dns_divergence (target_id, ts, verdict, confidence, detail)
			VALUES (?, ?, 'DNS_ANOMALY', 'high', 'detail')`, id, at); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	return st
}

// BenchmarkTargetsWithState is the old live-delta read: the full board query
// with its certificate, logo, DNS and latest-detail joins. The event stream
// used to run this once per connection per agent batch.
func BenchmarkTargetsWithState(b *testing.B) {
	st := openStateBench(b)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := st.TargetsWithState(ctx, "local")
		if err != nil {
			b.Fatal(err)
		}
		if len(rows) != 1000 {
			b.Fatalf("rows = %d, want 1000", len(rows))
		}
	}
}

// BenchmarkTargetStates is the live-delta read after the change: identity,
// confirmed state and last-up only.
func BenchmarkTargetStates(b *testing.B) {
	st := openStateBench(b)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := st.TargetStates(ctx, "local")
		if err != nil {
			b.Fatal(err)
		}
		if len(rows) != 1000 {
			b.Fatalf("rows = %d, want 1000", len(rows))
		}
	}
}
