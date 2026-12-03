package store

import (
	"context"
	"fmt"
	"time"
)

const (
	// MeasurabilityWindow is DESIGN.md §3.2's rolling window. It matches the
	// 5-minute rollup retention, which is the only table that still holds a
	// week of observations after the raw 72-hour prune.
	MeasurabilityWindow = 7 * 24 * time.Hour
	// measurabilityMinSamples keeps one challenge page from classifying a
	// target as permanently blind.
	measurabilityMinSamples = 10
	// measurabilityBlockedShare is the documented 80% threshold.
	measurabilityBlockedShare = 0.80
	// primaryVantageID is the vantage whose flag target.measurability aliases
	// during the per-vantage transition.
	primaryVantageID = "local"
)

// MeasurabilityChange reports how many targets were marked blind or restored.
type MeasurabilityChange struct {
	Marked  int
	Cleared int
}

// RefreshMeasurability applies the calibration DESIGN.md §3.2 calls the single
// most important decision in the product: a target whose probes were BLOCKED
// more than 80% of the time over the last seven days is UNMEASURABLE, because a
// permanent bot wall says nothing about the origin. The window rolls, so a
// target returns to 'ok' when the wall lifts.
//
// The share comes from rollup_5m, not raw probes: raw rows are pruned at 72
// hours, so a "seven-day" share computed from them would silently be a
// three-day share.
func (s *Store) RefreshMeasurability(ctx context.Context, vantageID string, now time.Time) (MeasurabilityChange, error) {
	var change MeasurabilityChange

	cutoff := now.Add(-MeasurabilityWindow).UnixMilli() / 300000
	rows, err := s.reader.QueryContext(ctx, `
		SELECT t.id, t.measurability, ts.measurability,
		       COALESCE(SUM(r.n), 0), COALESCE(SUM(r.blocked), 0)
		FROM target t
		JOIN target_state ts
		  ON ts.target_id = t.id AND ts.vantage_id = ?
		LEFT JOIN rollup_5m r
		  ON r.target_id = t.id AND r.vantage_id = ? AND r.bucket >= ?
		WHERE t.enabled = 1
		GROUP BY t.id, t.measurability, ts.measurability`, vantageID, vantageID, cutoff)
	if err != nil {
		return change, fmt.Errorf("store: measurability read: %w", err)
	}
	defer func() { _ = rows.Close() }()

	type update struct {
		id      string
		current string
		alias   string
		want    string
		share   float64
	}
	var updates []update

	for rows.Next() {
		var (
			id      string
			alias   string
			current string
			n       int
			blocked int
		)
		if err := rows.Scan(&id, &alias, &current, &n, &blocked); err != nil {
			return change, fmt.Errorf("store: scan measurability: %w", err)
		}
		if n < measurabilityMinSamples {
			// Too little evidence either way. A target that was already marked
			// blind keeps that mark until enough new probes say otherwise.
			continue
		}

		share := float64(blocked) / float64(n)
		want := current
		if share > measurabilityBlockedShare {
			want = "unmeasurable"
		} else if current == "unmeasurable" || current == "mostly_blocked" {
			want = "ok"
		}
		// The primary alias can be out of step after the migration backfill,
		// so correct it even when the per-vantage flag is already right.
		if want == current && (vantageID != primaryVantageID || alias == want) {
			continue
		}
		updates = append(updates, update{
			id: id, current: current, alias: alias, want: want, share: share,
		})
	}
	if err := rows.Err(); err != nil {
		return change, fmt.Errorf("store: measurability read: %w", err)
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return change, fmt.Errorf("store: measurability transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, u := range updates {
		reason := fmt.Sprintf("blocked share %.2f from %s over 7d", u.share, vantageID)
		if _, err := tx.ExecContext(ctx, `
			UPDATE target_state SET
				measurability = ?,
				measurability_reason = ?,
				measurability_at = CASE
					WHEN measurability <> ? THEN ?
					ELSE measurability_at
				END
			WHERE target_id = ? AND vantage_id = ?`,
			u.want, reason, u.want, now.UnixMilli(), u.id, vantageID); err != nil {
			return change, fmt.Errorf("store: measurability update %s/%s: %w", u.id, vantageID, err)
		}
		if u.want != u.current {
			if u.want == "unmeasurable" {
				change.Marked++
			} else {
				change.Cleared++
			}
		}
		if vantageID == primaryVantageID && u.alias != u.want {
			if _, err := tx.ExecContext(ctx, `
				UPDATE target SET measurability = ? WHERE id = ?`,
				u.want, u.id); err != nil {
				return change, fmt.Errorf("store: measurability alias %s: %w", u.id, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return change, fmt.Errorf("store: measurability commit: %w", err)
	}
	return change, nil
}
