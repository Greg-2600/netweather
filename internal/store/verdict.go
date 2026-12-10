package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
)

// LastProbeAt returns the newest confirmed probe across enabled targets for one
// vantage. Zero means no target has a confirmed state yet, which the verdict
// reads as STARTING rather than as a silent board.
func (s *Store) LastProbeAt(ctx context.Context, vantageID string) (time.Time, error) {
	var ts sql.NullInt64
	if err := s.reader.QueryRowContext(ctx, `
		SELECT MAX(ts.last_probe_at)
		FROM target_state ts
		JOIN target t ON t.id = ts.target_id
		WHERE t.enabled = 1 AND ts.vantage_id = ?`, vantageID).Scan(&ts); err != nil {
		return time.Time{}, fmt.Errorf("store: last probe at: %w", err)
	}
	if !ts.Valid || ts.Int64 <= 0 {
		return time.Time{}, nil
	}
	return time.UnixMilli(ts.Int64).UTC(), nil
}

// ReferenceStates counts the confirmed states of the reference class. It is the
// "is it me?" set (DESIGN.md §7.1): an unmeasurable target is not a reference
// failure, so it is excluded here exactly as it is from scope health.
func (s *Store) ReferenceStates(ctx context.Context, vantageID string) (map[state.State]int, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT COALESCE(ts.state, ''), COUNT(*)
		FROM target t
		LEFT JOIN target_state ts ON ts.target_id = t.id AND ts.vantage_id = ?
		WHERE t.enabled = 1 AND t.class = 'reference' AND COALESCE(ts.measurability, 'ok') <> 'unmeasurable'
		GROUP BY 1`, vantageID)
	if err != nil {
		return nil, fmt.Errorf("store: reference states: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[state.State]int, 8)
	for rows.Next() {
		var (
			raw   string
			count int
		)
		if err := rows.Scan(&raw, &count); err != nil {
			return nil, fmt.Errorf("store: scan reference state: %w", err)
		}
		out[state.State(raw)] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: reference states: %w", err)
	}
	return out, nil
}

// CrossVantageDisagreement reports a target that is DOWN from the primary
// vantage and reachable from a corroborating one. That is the only evidence
// that separates "the service" from "this path" from "this country"
// (DESIGN.md §3.3, REGIONAL).
//
// The roles matter. An up primary with a down corroborator is not REGIONAL:
// what the board shows is healthy, so there is no local path problem to
// explain. This is the same rule the target drawer uses, so the top-bar badge
// and the drawer note cannot disagree. A target with only one vantage cannot
// disagree with itself, so a single-vantage instance answers false.
func (s *Store) CrossVantageDisagreement(ctx context.Context) (bool, error) {
	var found int
	err := s.reader.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM target_state down
			JOIN vantage down_v ON down_v.id = down.vantage_id
			JOIN target_state up
			  ON up.target_id = down.target_id AND up.vantage_id <> down.vantage_id
			JOIN vantage up_v ON up_v.id = up.vantage_id
			WHERE down_v.role = 'primary'
			  AND down.state = 'down'
			  AND up_v.role = 'corroboration'
			  AND up.state IN ('up', 'up_reachability')
		)`).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("store: cross-vantage disagreement: %w", err)
	}
	return found == 1, nil
}

// FailureSpread counts the distinct sectors and origin ASNs among confirmed
// DOWN targets for one vantage. It is the secondary "is it me?" heuristic from
// DESIGN.md §7.1: a handful of failures in one corner of the estate looks like
// a service or a region; failures spread across many sectors and networks at
// once are more likely to be this path.
func (s *Store) FailureSpread(ctx context.Context, vantageID string) (sectors, asns int, err error) {
	if err := s.reader.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT CASE WHEN t.sector <> '' THEN t.sector END),
		       COUNT(DISTINCT CASE WHEN t.asn > 0 THEN t.asn END)
		FROM target t
		JOIN target_state ts ON ts.target_id = t.id AND ts.vantage_id = ?
		WHERE t.enabled = 1 AND ts.state = 'down'`, vantageID).Scan(&sectors, &asns); err != nil {
		return 0, 0, fmt.Errorf("store: failure spread: %w", err)
	}
	return sectors, asns, nil
}

// MonitorPathEvidence is the reference guard's input: how the direct
// vantage's reference set looks, and whether a Tor vantage is still alive.
type MonitorPathEvidence struct {
	// ReferenceTotal and ReferenceFailing count enabled reference targets that
	// have a state on the direct vantage. Unknown and unmeasurable are failures
	// here because the guard is asking whether the direct path can see at all.
	ReferenceTotal   int
	ReferenceFailing int
	// TorTotal and TorAlive count target_state rows on Tor vantages updated in
	// the last fifteen minutes, and how many of those are up or up_reachability.
	TorTotal int
	TorAlive int
}

// ReferenceGuard decides whether the direct reference set is failing while Tor
// still sees life. It is a pure function so the rule is testable without a
// database. A missing Tor vantage never triggers the guard, which leaves only
// the resolve self check able to mark the monitor path blocked.
func ReferenceGuard(e MonitorPathEvidence) bool {
	if e.ReferenceTotal < 3 {
		return false
	}
	if e.ReferenceFailing*3 < e.ReferenceTotal*2 {
		return false
	}
	if e.TorTotal < 5 {
		return false
	}
	return e.TorAlive*2 >= e.TorTotal
}

// MonitorPathEvidence reads the reference guard's inputs. Reference targets
// need a target_state row on the direct vantage, which is what "confirmed or
// recent state" means in storage. Tor rows must have been refreshed within
// fifteen minutes, so an old Tor vantage cannot keep the guard alive.
func (s *Store) MonitorPathEvidence(ctx context.Context, vantageID string, now time.Time) (MonitorPathEvidence, error) {
	var out MonitorPathEvidence

	err := s.reader.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN ts.state IN ('down', 'unknown', 'unmeasurable')
		                         THEN 1 ELSE 0 END), 0)
		FROM target t
		JOIN target_state ts ON ts.target_id = t.id AND ts.vantage_id = ?
		WHERE t.enabled = 1 AND t.class = 'reference'`, vantageID).
		Scan(&out.ReferenceTotal, &out.ReferenceFailing)
	if err != nil {
		return out, fmt.Errorf("store: monitor path references: %w", err)
	}

	cutoff := now.Add(-15 * time.Minute).UnixMilli()
	err = s.reader.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN ts.state IN ('up', 'up_reachability')
		                         THEN 1 ELSE 0 END), 0)
		FROM target_state ts
		WHERE (ts.vantage_id = 'tor' OR ts.vantage_id LIKE 'tor-%')
		  AND ts.last_probe_at >= ?`, cutoff).
		Scan(&out.TorTotal, &out.TorAlive)
	if err != nil {
		return out, fmt.Errorf("store: monitor path tor: %w", err)
	}
	return out, nil
}
