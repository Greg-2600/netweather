package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/baseline"
	"github.com/Greg-2600/netweather/internal/state"
)

// ScopeStates returns state counts for a scope plus the structural denominator.
//
// judgeable excludes targets already classified as permanently unmeasurable:
// that is a known blind spot, not a fresh visibility failure every cycle
// (DESIGN.md §7.2). Unprobed targets still count toward judgeable, which is what
// makes coverage fall when the scheduler is not keeping up.
func (s *Store) ScopeStates(ctx context.Context, vantageID, scope, value string) (map[state.State]int, int, error) {
	return s.scopeStates(ctx, vantageID, scope, value, time.Time{})
}

// ScopeStatesFresh is the detection variant: it ignores targets whose last probe
// is outside their own freshness window, so a stalled scheduler cannot turn
// stale state into an incident. The window is DESIGN.md §7.2's
// min(2*interval + 30s, 15m): a target probed every ten minutes is a
// low-resolution sensor, not a missing one.
//
// Coverage intentionally uses ScopeStates (unfiltered), because a target that
// stopped being probed is exactly the blind spot coverage reports.
func (s *Store) ScopeStatesFresh(ctx context.Context, vantageID, scope, value string, now time.Time) (map[state.State]int, int, error) {
	return s.scopeStates(ctx, vantageID, scope, value, now)
}

func (s *Store) scopeStates(ctx context.Context, vantageID, scope, value string, now time.Time) (map[state.State]int, int, error) {
	const base = `
		SELECT COALESCE(ts.state, ''), COUNT(*)
		FROM target t
		LEFT JOIN target_state ts ON ts.target_id = t.id AND ts.vantage_id = ?
		WHERE t.enabled = 1 AND COALESCE(ts.measurability, 'ok') <> 'unmeasurable'`

	query := base
	args := []any{vantageID}

	switch scope {
	case "global":
	case "sector":
		query += ` AND t.sector = ?`
		args = append(args, value)
	case "country":
		query += ` AND t.country = ?`
		args = append(args, value)
	case "asn":
		asn, err := strconv.Atoi(value)
		if err != nil || asn <= 0 {
			return nil, 0, fmt.Errorf("store: scope asn %q is not a positive integer", value)
		}
		query += ` AND t.asn = ?`
		args = append(args, asn)
	default:
		return nil, 0, fmt.Errorf("store: unknown scope %q", scope)
	}

	if !now.IsZero() {
		query += ` AND ts.last_probe_at >= ? - MIN(2 * t.interval_s * 1000 + 30000, 900000)`
		args = append(args, now.UnixMilli())
	}

	query += ` GROUP BY ts.state`

	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("store: scope states: %w", err)
	}
	defer func() { _ = rows.Close() }()

	counts := make(map[state.State]int)
	judgeable := 0
	for rows.Next() {
		var (
			name  string
			count int
		)
		if err := rows.Scan(&name, &count); err != nil {
			return nil, 0, fmt.Errorf("store: scan scope state: %w", err)
		}
		judgeable += count
		if name == "" {
			continue
		}
		counts[state.State(name)] += count
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: scope states: %w", err)
	}
	return counts, judgeable, nil
}

// ScopeRef identifies one sampled scope.
type ScopeRef struct {
	Scope string
	Value string
}

// Scopes lists global plus every sector and country that has an enabled target.
func (s *Store) Scopes(ctx context.Context) ([]ScopeRef, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT 'sector', sector FROM target
		WHERE enabled = 1 AND sector IS NOT NULL AND sector <> ''
		GROUP BY sector
		UNION
		SELECT 'country', country FROM target
		WHERE enabled = 1 AND country IS NOT NULL AND country <> ''
		GROUP BY country`)
	if err != nil {
		return nil, fmt.Errorf("store: scopes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := []ScopeRef{{Scope: "global", Value: ""}}
	for rows.Next() {
		var ref ScopeRef
		if err := rows.Scan(&ref.Scope, &ref.Value); err != nil {
			return nil, fmt.Errorf("store: scan scope: %w", err)
		}
		out = append(out, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: scopes: %w", err)
	}
	return out, nil
}

// SampleScopes records one hourly health snapshot per scope. Sampling is
// idempotent within an hour: the latest evaluation replaces the hour's value.
func (s *Store) SampleScopes(ctx context.Context, vantageID string, now time.Time) error {
	refs, err := s.Scopes(ctx)
	if err != nil {
		return err
	}

	bucket := now.UTC().Truncate(time.Hour).UnixMilli() / 3600000

	// An atypical day does not contribute baseline samples (DESIGN.md §7.2),
	// or the band learns the holiday it is meant to notice. The row is written
	// by a calendar entry or by the both-direction rule.
	excluded, err := s.AtypicalDayScopes(ctx, now.UTC().Format("2006-01-02"))
	if err != nil {
		return err
	}

	for _, ref := range refs {
		if atypicalMatches(excluded, ref) {
			continue
		}
		counts, judgeable, err := s.ScopeStates(ctx, vantageID, ref.Scope, ref.Value)
		if err != nil {
			return err
		}
		if judgeable == 0 {
			continue
		}

		measurable := counts[state.Up] + counts[state.UpReachability] +
			counts[state.Degraded] + counts[state.Down]
		healthy := counts[state.Up] + counts[state.UpReachability] + counts[state.Degraded]

		var health float64
		if measurable > 0 {
			health = float64(healthy) / float64(measurable)
		}
		coverage := float64(measurable) / float64(judgeable)

		if _, err := s.writer.ExecContext(ctx, `
			INSERT INTO scope_sample (scope, scope_value, bucket, health, coverage, measurable, judgeable)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (scope, scope_value, bucket) DO UPDATE SET
				health = excluded.health, coverage = excluded.coverage,
				measurable = excluded.measurable, judgeable = excluded.judgeable`,
			ref.Scope, ref.Value, bucket, health, coverage, measurable, judgeable); err != nil {
			return fmt.Errorf("store: sample scope %s=%s: %w", ref.Scope, ref.Value, err)
		}
	}
	return nil
}

// hourOfWeekBuckets returns the buckets matching at's hour-of-week across the
// baseline window: this hour, then one week earlier for each historical
// sample. Asking for exactly these keys lets the primary key serve the read
// instead of returning all 28 weeks of hourly rows to discard all but ~28.
func hourOfWeekBuckets(at time.Time) []int64 {
	hour := at.UTC().Truncate(time.Hour).UnixMilli() / 3600000
	out := make([]int64, 0, baseline.Window+1)
	for i := 0; i <= baseline.Window; i++ {
		out = append(out, hour-int64(i)*7*24)
	}
	return out
}

// scopeHistoryQuery builds the two-column read over one scope for a set of
// exact buckets. The bucket list is fixed at Window+1 values, so the only
// interpolated text is the placeholder count.
func scopeHistoryQuery(column, scope, value string, buckets []int64) (string, []any) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(buckets)), ",")
	// #nosec G201 -- column is a fixed literal chosen by the caller and only
	// the placeholder count is interpolated.
	query := fmt.Sprintf(`SELECT bucket, %s FROM scope_sample
		WHERE scope = ? AND scope_value = ? AND bucket IN (%s)
		ORDER BY bucket`, column, placeholders)
	args := make([]any, 0, len(buckets)+2)
	args = append(args, scope, value)
	for _, bucket := range buckets {
		args = append(args, bucket)
	}
	return query, args
}

// ScopeHistory returns the last 28 hourly health samples whose hour-of-week
// matches at. That is the baseline the detector compares against. The
// hour-of-week filter is in SQL: the table holds 28 weeks of hourly rows, and
// returning every one of them to discard all but ~28 made the five-minute
// anomaly pass scan and allocate far more than it used.
func (s *Store) ScopeHistory(ctx context.Context, scope, value string, at time.Time) ([]float64, error) {
	query, args := scopeHistoryQuery("health", scope, value, hourOfWeekBuckets(at))

	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: scope history: %w", err)
	}
	defer func() { _ = rows.Close() }()

	samples := make([]float64, 0, baseline.Window)
	for rows.Next() {
		var (
			bucket int64
			health float64
		)
		if err := rows.Scan(&bucket, &health); err != nil {
			return nil, fmt.Errorf("store: scan scope history: %w", err)
		}
		samples = append(samples, health)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: scope history: %w", err)
	}
	if len(samples) > baseline.Window {
		samples = samples[len(samples)-baseline.Window:]
	}
	return samples, nil
}

// ScopeCoverageHistory returns the last 28 hourly coverage samples whose
// hour-of-week matches at. It is the same window as ScopeHistory, kept separate
// so a health drop and a visibility drop are two advisories rather than one
// ambiguous number (DESIGN.md §7.2).
func (s *Store) ScopeCoverageHistory(ctx context.Context, scope, value string, at time.Time) ([]float64, error) {
	query, args := scopeHistoryQuery("coverage", scope, value, hourOfWeekBuckets(at))

	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: scope coverage history: %w", err)
	}
	defer func() { _ = rows.Close() }()

	samples := make([]float64, 0, baseline.Window)
	for rows.Next() {
		var (
			bucket   int64
			coverage float64
		)
		if err := rows.Scan(&bucket, &coverage); err != nil {
			return nil, fmt.Errorf("store: scan scope coverage history: %w", err)
		}
		samples = append(samples, coverage)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: scope coverage history: %w", err)
	}
	if len(samples) > baseline.Window {
		samples = samples[len(samples)-baseline.Window:]
	}
	return samples, nil
}

// ScopeBaselineCounts returns how many hour-of-week samples each member of
// scope has at at. The count uses the same buckets as ScopeHistory and is
// capped at baseline.Window, so a full history reads as 28 rather than the
// extra boundary bucket the query includes. Members with no rows are absent;
// the caller treats absence as zero. An unknown scope is an error.
func (s *Store) ScopeBaselineCounts(ctx context.Context, scope string, at time.Time) (map[string]int, error) {
	switch scope {
	case "global", "sector", "country", "asn":
	default:
		return nil, fmt.Errorf("store: unknown scope %q", scope)
	}

	buckets := hourOfWeekBuckets(at)
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(buckets)), ",")
	// #nosec G201 -- only the placeholder count is interpolated; scope and
	// the bucket list are bound parameters.
	query := fmt.Sprintf(`SELECT scope_value, COUNT(*) FROM scope_sample
		WHERE scope = ? AND bucket IN (%s)
		GROUP BY scope_value`, placeholders)
	args := make([]any, 0, len(buckets)+1)
	args = append(args, scope)
	for _, bucket := range buckets {
		args = append(args, bucket)
	}

	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: scope baseline counts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]int)
	for rows.Next() {
		var (
			value string
			n     int
		)
		if err := rows.Scan(&value, &n); err != nil {
			return nil, fmt.Errorf("store: scan scope baseline counts: %w", err)
		}
		if n > baseline.Window {
			n = baseline.Window
		}
		out[value] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: scope baseline counts: %w", err)
	}
	return out, nil
}
