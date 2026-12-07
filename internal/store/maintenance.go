package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Greg-2600/netweather/internal/baseline"
)

// FoldStats reports how many buckets were folded.
type FoldStats struct {
	Hours int
	Days  int
}

// Fold rebuilds closed hourly and daily rollups from their finer source.
//
// It is deliberately recompute-not-increment: a fold is idempotent, so a restart
// or a missed tick self-heals. The window is bounded (48h of hours, 7d of days)
// because a long outage should not turn into an unbounded catch-up query.
//
// Only the buckets that can still change are folded after the first pass. The
// first call in a process folds the whole window so a restart rebuilds any
// buckets missed while it was down; later calls fold the just-closed bucket plus
// any buckets that closed since the previous call. Re-running every closed hour
// ten times an hour was the largest avoidable query load in the maintenance
// loop: a closed bucket's 5-minute source rows never change.
func (s *Store) Fold(ctx context.Context, now time.Time) (FoldStats, error) {
	var stats FoldStats

	s.foldMu.Lock()
	defer s.foldMu.Unlock()

	hourNow := now.UTC().Truncate(time.Hour)
	dayNow := now.UTC().Truncate(24 * time.Hour)
	hourSpan, daySpan := s.foldSpans(hourNow, dayNow)

	for i := 1; i <= hourSpan; i++ {
		hour := hourNow.Add(-time.Duration(i) * time.Hour)
		rows, err := s.foldHour(ctx, hour)
		if err != nil {
			return stats, err
		}
		if rows > 0 {
			stats.Hours++
		}
	}

	for i := 1; i <= daySpan; i++ {
		day := dayNow.AddDate(0, 0, -i)
		rows, err := s.foldDay(ctx, day)
		if err != nil {
			return stats, err
		}
		if rows > 0 {
			stats.Days++
		}
	}

	// Only advance after every fold succeeded, so a failed tick is retried
	// against the same span rather than silently skipped.
	s.foldedHour = hourNow
	s.foldedDay = dayNow

	return stats, nil
}

// foldSpans returns how many closed hours and days to fold. Two buckets are
// always re-folded: the most recent closed one, which may still receive a probe
// that started just before the boundary, and the one before it. Anything older
// is only folded when it closed since the previous call, or when the process has
// no watermark yet.
func (s *Store) foldSpans(hourNow, dayNow time.Time) (hours, days int) {
	const (
		maxHours = 48
		maxDays  = 7
	)

	hours = maxHours
	if !s.foldedHour.IsZero() {
		closed := int(hourNow.Sub(s.foldedHour) / time.Hour)
		hours = closed + 2
		if hours < 2 {
			hours = 2
		}
		if hours > maxHours {
			hours = maxHours
		}
	}

	days = maxDays
	if !s.foldedDay.IsZero() {
		closed := int(dayNow.Sub(s.foldedDay) / (24 * time.Hour))
		days = closed + 2
		if days < 2 {
			days = 2
		}
		if days > maxDays {
			days = maxDays
		}
	}

	return hours, days
}

func (s *Store) foldHour(ctx context.Context, hour time.Time) (int64, error) {
	const upsert = `
		INSERT INTO rollup_1h (
			target_id, vantage_id, bucket, n, up, degraded, down, blocked, unknown, ewma50_ms, ewma95_ms
		)
		SELECT target_id, vantage_id, ?, SUM(n), SUM(up), SUM(degraded), SUM(down),
		       SUM(blocked), SUM(unknown),
		       CAST(SUM(ewma50_ms * n) / NULLIF(SUM(CASE WHEN ewma50_ms IS NOT NULL THEN n ELSE 0 END), 0) AS INTEGER),
		       CAST(SUM(ewma95_ms * n) / NULLIF(SUM(CASE WHEN ewma95_ms IS NOT NULL THEN n ELSE 0 END), 0) AS INTEGER)
		FROM rollup_5m
		WHERE bucket >= ? AND bucket < ?
		GROUP BY target_id, vantage_id
		ON CONFLICT (target_id, vantage_id, bucket) DO UPDATE SET
			n = excluded.n, up = excluded.up, degraded = excluded.degraded,
			down = excluded.down, blocked = excluded.blocked, unknown = excluded.unknown,
			ewma50_ms = excluded.ewma50_ms, ewma95_ms = excluded.ewma95_ms`

	from := hour.UnixMilli() / 300000
	to := hour.Add(time.Hour).UnixMilli() / 300000

	res, err := s.writer.ExecContext(ctx, upsert, hour.UnixMilli()/3600000, from, to)
	if err != nil {
		return 0, fmt.Errorf("store: fold hour %s: %w", hour.Format(time.RFC3339), err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: fold hour %s rows: %w", hour.Format(time.RFC3339), err)
	}
	return n, nil
}

func (s *Store) foldDay(ctx context.Context, day time.Time) (int64, error) {
	const upsert = `
		INSERT INTO rollup_1d (
			target_id, vantage_id, bucket, n, up, degraded, down, blocked, unknown, ewma50_ms, ewma95_ms
		)
		SELECT target_id, vantage_id, ?, SUM(n), SUM(up), SUM(degraded), SUM(down),
		       SUM(blocked), SUM(unknown),
		       CAST(SUM(ewma50_ms * n) / NULLIF(SUM(CASE WHEN ewma50_ms IS NOT NULL THEN n ELSE 0 END), 0) AS INTEGER),
		       CAST(SUM(ewma95_ms * n) / NULLIF(SUM(CASE WHEN ewma95_ms IS NOT NULL THEN n ELSE 0 END), 0) AS INTEGER)
		FROM rollup_1h
		WHERE bucket >= ? AND bucket < ?
		GROUP BY target_id, vantage_id
		ON CONFLICT (target_id, vantage_id, bucket) DO UPDATE SET
			n = excluded.n, up = excluded.up, degraded = excluded.degraded,
			down = excluded.down, blocked = excluded.blocked, unknown = excluded.unknown,
			ewma50_ms = excluded.ewma50_ms, ewma95_ms = excluded.ewma95_ms`

	from := day.Unix() / 3600
	to := day.Add(24*time.Hour).Unix() / 3600

	res, err := s.writer.ExecContext(ctx, upsert, day.UnixMilli()/86400000, from, to)
	if err != nil {
		return 0, fmt.Errorf("store: fold day %s: %w", day.Format(time.RFC3339), err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: fold day %s rows: %w", day.Format(time.RFC3339), err)
	}
	return n, nil
}

// PruneStats reports deleted rows per table.
type PruneStats struct {
	Probes         int64
	Archive        int64
	Rollup5m       int64
	Rollup1h       int64
	Rollup1d       int64
	Anomalies      int64
	ExternalEvents int64
	SelfChecks     int64
	ScopeSamples   int64
	VantageChanges int64
}

// Prune applies the retention policy from SCHEMA.md §11. Raw probes are deleted
// in batches so a long-running prune never holds the write lock for a large
// transaction.
func (s *Store) Prune(ctx context.Context, now time.Time) (PruneStats, error) {
	var stats PruneStats
	var err error

	probeCutoff := now.Add(-72 * time.Hour).UnixMilli()
	for {
		res, err := s.writer.ExecContext(ctx, `
			DELETE FROM probe WHERE id IN (
				SELECT id FROM probe WHERE ts < ? LIMIT 5000
			)`, probeCutoff)
		if err != nil {
			return stats, fmt.Errorf("store: prune probes: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return stats, fmt.Errorf("store: prune probes rows: %w", err)
		}
		stats.Probes += n
		if n == 0 {
			break
		}
	}

	// Incident-pinned probes are the long memory (DESIGN.md §12, SCHEMA.md §5):
	// a year, then they go too. This runs after the raw prune so a pinned row
	// can never be deleted as a raw probe first.
	stats.Archive, err = s.deleteOlderThan(ctx, `DELETE FROM probe_archive WHERE ts < ?`,
		now.Add(-365*24*time.Hour).UnixMilli())
	if err != nil {
		return stats, err
	}

	stats.Rollup5m, err = s.deleteOlderThan(ctx, `DELETE FROM rollup_5m WHERE bucket < ?`,
		now.Add(-7*24*time.Hour).UnixMilli()/300000)
	if err != nil {
		return stats, err
	}
	stats.Rollup1h, err = s.deleteOlderThan(ctx, `DELETE FROM rollup_1h WHERE bucket < ?`,
		now.Add(-30*24*time.Hour).UnixMilli()/3600000)
	if err != nil {
		return stats, err
	}
	stats.Rollup1d, err = s.deleteOlderThan(ctx, `DELETE FROM rollup_1d WHERE bucket < ?`,
		now.Add(-365*24*time.Hour).UnixMilli()/86400000)
	if err != nil {
		return stats, err
	}

	// Advisories and feed events are a 90-day window (DESIGN.md §12): they are
	// evidence around an incident, not the permanent record the incident row
	// is. An event still being reported keeps refreshing observed_at, so a
	// long outage is not deleted while it is current.
	retention90 := now.Add(-90 * 24 * time.Hour).UnixMilli()
	stats.Anomalies, err = s.deleteOlderThan(ctx, `DELETE FROM anomaly WHERE ts < ?`, retention90)
	if err != nil {
		return stats, err
	}
	stats.ExternalEvents, err = s.deleteOlderThan(ctx,
		`DELETE FROM external_event WHERE observed_at < ?`, retention90)
	if err != nil {
		return stats, err
	}

	// Self-checks are 30 days (SCHEMA.md §11): a check this old is not the
	// explanation for anything the board shows now.
	stats.SelfChecks, err = s.deleteOlderThan(ctx, `DELETE FROM self_check WHERE ts < ?`,
		now.Add(-30*24*time.Hour).UnixMilli())
	if err != nil {
		return stats, err
	}

	// Scope samples are the hour-of-week baseline. Keep exactly the window the
	// detector reads (28 weekly samples = 28 weeks); older rows can never be
	// consulted again and would otherwise grow without bound.
	stats.ScopeSamples, err = s.deleteOlderThan(ctx, `DELETE FROM scope_sample WHERE bucket < ?`,
		now.AddDate(0, 0, -7*baseline.Window).UnixMilli()/3600000)
	if err != nil {
		return stats, err
	}

	// An egress move is evidence about when the baselines reset, not a
	// permanent record: the board reads the newest row and shows it for 24
	// hours. Ninety days is generous, and it keeps a flapping VPN from growing
	// the table without bound.
	stats.VantageChanges, err = s.deleteOlderThan(ctx,
		`DELETE FROM vantage_change WHERE changed_at < ?`, retention90)
	if err != nil {
		return stats, err
	}

	return stats, nil
}

func (s *Store) deleteOlderThan(ctx context.Context, query string, cutoff int64) (int64, error) {
	res, err := s.writer.ExecContext(ctx, query, cutoff)
	if err != nil {
		return 0, fmt.Errorf("store: prune rows: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: prune rows: %w", err)
	}
	return n, nil
}

// CountProbes is a diagnostic used by tests and the debug bundle.
func (s *Store) CountProbes(ctx context.Context) (int, error) {
	var n int
	if err := s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM probe`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count probes: %w", err)
	}
	return n, nil
}
