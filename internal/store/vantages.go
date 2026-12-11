package store

import (
	"context"
	"fmt"
	"time"
)

// vantageNow is the clock for the corroboration freshness cutoff. Tests can
// replace it to exercise an old row without waiting.
var vantageNow = time.Now

const vantageFreshness = 24 * time.Hour

// VantageState is one vantage's confirmed state for a target. The primary
// vantage is what the board shows; a corroborating vantage that disagrees is how
// REGIONAL is told apart from a service outage (DESIGN.md §7.1).
type VantageState struct {
	ID        string
	Kind      string
	Role      string
	State     string
	Since     time.Time
	LastProbe time.Time
	// Measurability is the rolling calibration for this vantage and target.
	// An empty or missing row reads as "ok".
	Measurability       string
	MeasurabilityReason string
	MeasurabilityAt     time.Time
}

// VantageMeasurability is one vantage's rolling calibration for a target.
type VantageMeasurability struct {
	VantageID     string
	Measurability string
	Reason        string
	At            time.Time
}

// VantageMeasurability returns the per-vantage calibration rows that exist for
// one target, primary first and then by id. A target with no rows returns an
// empty slice.
func (s *Store) VantageMeasurability(ctx context.Context, targetID string) ([]VantageMeasurability, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT ts.vantage_id, ts.measurability,
		       COALESCE(ts.measurability_reason, ''), COALESCE(ts.measurability_at, 0)
		FROM target_state ts
		JOIN vantage v ON v.id = ts.vantage_id
		WHERE ts.target_id = ?
		ORDER BY CASE v.role WHEN 'primary' THEN 0 ELSE 1 END, v.id`, targetID)
	if err != nil {
		return nil, fmt.Errorf("store: target measurability: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []VantageMeasurability
	for rows.Next() {
		var (
			row VantageMeasurability
			at  int64
		)
		if err := rows.Scan(&row.VantageID, &row.Measurability, &row.Reason, &at); err != nil {
			return nil, fmt.Errorf("store: scan target measurability: %w", err)
		}
		if at > 0 {
			row.At = time.UnixMilli(at).UTC()
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: target measurability: %w", err)
	}
	return out, nil
}

// AllTargetVantages returns every enabled target's confirmed state for every
// vantage, keyed by target id. It is the fleet-shaped form of TargetVantages:
// one query instead of one per target, which is what keeps the targets list
// bounded when a deployment has hundreds of targets and a corroborating
// vantage or two.
//
// Each target's rows are primary first and then by id, matching TargetVantages.
// A target with no state row is absent from the map rather than present with
// an empty slice. Disabled vantages and corroborating rows older than 24 hours
// are omitted; primary rows are always kept.
func (s *Store) AllTargetVantages(ctx context.Context) (map[string][]VantageState, error) {
	cutoff := vantageNow().Add(-vantageFreshness).UnixMilli()
	rows, err := s.reader.QueryContext(ctx, `
		SELECT ts.target_id, v.id, COALESCE(v.kind, ''), COALESCE(v.role, ''),
		       ts.state, ts.since, ts.last_probe_at,
		       COALESCE(ts.measurability, 'ok'),
		       COALESCE(ts.measurability_reason, ''),
		       COALESCE(ts.measurability_at, 0)
		FROM target_state ts
		JOIN target t ON t.id = ts.target_id
		JOIN vantage v ON v.id = ts.vantage_id
		WHERE t.enabled = 1
		  AND (v.role = 'primary'
		       OR (v.enabled = 1 AND ts.last_probe_at >= ?))
		ORDER BY ts.target_id,
		         CASE v.role WHEN 'primary' THEN 0 ELSE 1 END,
		         v.id`, cutoff)
	if err != nil {
		return nil, fmt.Errorf("store: all target vantages: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string][]VantageState)
	for rows.Next() {
		var (
			targetID string
			row      VantageState
			since    int64
			last     int64
			at       int64
		)
		if err := rows.Scan(&targetID, &row.ID, &row.Kind, &row.Role, &row.State,
			&since, &last, &row.Measurability, &row.MeasurabilityReason, &at); err != nil {
			return nil, fmt.Errorf("store: scan all target vantages: %w", err)
		}
		if row.Measurability == "" {
			row.Measurability = "ok"
		}
		if since > 0 {
			row.Since = time.UnixMilli(since).UTC()
		}
		if last > 0 {
			row.LastProbe = time.UnixMilli(last).UTC()
		}
		if at > 0 {
			row.MeasurabilityAt = time.UnixMilli(at).UTC()
		}
		out[targetID] = append(out[targetID], row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: all target vantages: %w", err)
	}
	return out, nil
}

// TargetVantages returns every live vantage's confirmed state for one target,
// primary first and then by id so the output is stable. A target with only the
// direct vantage returns one row; a deployment with Tor returns two. Disabled
// vantages and corroborating rows older than 24 hours are omitted; primary rows
// are always kept.
func (s *Store) TargetVantages(ctx context.Context, targetID string) ([]VantageState, error) {
	cutoff := vantageNow().Add(-vantageFreshness).UnixMilli()
	rows, err := s.reader.QueryContext(ctx, `
		SELECT v.id, COALESCE(v.kind, ''), COALESCE(v.role, ''),
		       ts.state, ts.since, ts.last_probe_at,
		       COALESCE(ts.measurability, 'ok'),
		       COALESCE(ts.measurability_reason, ''),
		       COALESCE(ts.measurability_at, 0)
		FROM target_state ts
		JOIN vantage v ON v.id = ts.vantage_id
		WHERE ts.target_id = ?
		  AND (v.role = 'primary'
		       OR (v.enabled = 1 AND ts.last_probe_at >= ?))
		ORDER BY CASE v.role WHEN 'primary' THEN 0 ELSE 1 END, v.id`, targetID, cutoff)
	if err != nil {
		return nil, fmt.Errorf("store: target vantages: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []VantageState
	for rows.Next() {
		var (
			row   VantageState
			since int64
			last  int64
			at    int64
		)
		if err := rows.Scan(&row.ID, &row.Kind, &row.Role, &row.State, &since, &last,
			&row.Measurability, &row.MeasurabilityReason, &at); err != nil {
			return nil, fmt.Errorf("store: scan target vantage: %w", err)
		}
		if row.Measurability == "" {
			row.Measurability = "ok"
		}
		if since > 0 {
			row.Since = time.UnixMilli(since).UTC()
		}
		if last > 0 {
			row.LastProbe = time.UnixMilli(last).UTC()
		}
		if at > 0 {
			row.MeasurabilityAt = time.UnixMilli(at).UTC()
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: target vantages: %w", err)
	}
	return out, nil
}
