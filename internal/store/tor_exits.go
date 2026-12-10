package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// TorExit is one Tor vantage as the board footer shows it. Country is the
// two letter code the exit was pinned and verified to (the vantage id is
// "tor-<cc>"); it is empty for an unpinned single Tor vantage. Targets is how
// many targets have been probed through it, Unmeasurable is how many of those
// the exit cannot see, and LastSeen is its newest probe. No exit address or
// relay fingerprint is stored or returned.
type TorExit struct {
	VantageID    string
	Country      string
	Targets      int
	Unmeasurable int
	LastSeen     time.Time
}

// DisableUnusedTorVantages disables every enabled Tor vantage whose id is not
// in live. It only flips vantage.enabled: the row, its probe history, and its
// target_state rows stay, so EnsureVantage can bring the same id back when the
// operator returns to it.
func (s *Store) DisableUnusedTorVantages(ctx context.Context, live map[string]bool) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: disable unused tor vantages: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT id FROM vantage
		WHERE enabled = 1 AND (id = 'tor' OR id LIKE 'tor-%')`)
	if err != nil {
		return fmt.Errorf("store: disable unused tor vantages: %w", err)
	}
	var stale []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return fmt.Errorf("store: disable unused tor vantages: %w", err)
		}
		if !live[id] {
			stale = append(stale, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("store: disable unused tor vantages: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("store: disable unused tor vantages: %w", err)
	}

	for _, id := range stale {
		if _, err := tx.ExecContext(ctx,
			`UPDATE vantage SET enabled = 0 WHERE id = ?`, id); err != nil {
			return fmt.Errorf("store: disable unused tor vantage %q: %w", id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: disable unused tor vantages: %w", err)
	}
	return nil
}

// TorExits lists the registered Tor vantages with real probe counts. A vantage
// that is registered but has not probed yet is returned with Targets 0 and a
// zero LastSeen, so the caller can say "no probes yet" instead of inventing one.
func (s *Store) TorExits(ctx context.Context) ([]TorExit, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT v.id, COUNT(ts.target_id),
		       COALESCE(SUM(CASE WHEN COALESCE(ts.measurability, 'ok') = 'unmeasurable'
		                         THEN 1 ELSE 0 END), 0),
		       COALESCE(MAX(ts.last_probe_at), 0)
		FROM vantage v
		LEFT JOIN target_state ts ON ts.vantage_id = v.id
		WHERE v.kind = 'socks5' AND v.enabled = 1
		  AND (v.id = 'tor' OR v.id LIKE 'tor-%')
		GROUP BY v.id
		ORDER BY v.id`)
	if err != nil {
		return nil, fmt.Errorf("store: tor exits: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []TorExit
	for rows.Next() {
		var (
			e    TorExit
			last int64
		)
		if err := rows.Scan(&e.VantageID, &e.Targets, &e.Unmeasurable, &last); err != nil {
			return nil, fmt.Errorf("store: scan tor exit: %w", err)
		}
		if cc, ok := strings.CutPrefix(e.VantageID, "tor-"); ok && len(cc) == 2 {
			e.Country = strings.ToUpper(cc)
		}
		if last > 0 {
			e.LastSeen = time.UnixMilli(last).UTC()
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: tor exits: %w", err)
	}
	return out, nil
}
