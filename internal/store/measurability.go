package store

import (
	"context"
	"fmt"
	"strings"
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

// timeoutClasses are the transport classes CLASSIFIER.md §3 treats as "no
// answer". rollup_5m has no timeout counter and raw probes are pruned at 72h,
// so the timeout share is the rollup's down share, qualified by the current
// confirmed state and the latest probe's error class (or, when that probe has
// aged out, the target_state last_error text). No migration or new column is
// needed for this.
var timeoutClasses = []string{
	"http_timeout",
	"tcp_timeout",
	"tls_timeout",
	"dns_timeout",
	"doh_timeout",
	"dot_timeout",
	"quic_timeout",
}

// MeasurabilityChange reports how many targets were marked blind or restored.
type MeasurabilityChange struct {
	Marked  int
	Cleared int
}

// RefreshAllMeasurability applies the calibration to every enabled vantage
// that has a target_state row. DESIGN.md §3.2 calls this the single most
// important decision in the product: a target whose probes were BLOCKED more
// than 80% of the time over the last seven days is UNMEASURABLE, because a
// permanent bot wall says nothing about the origin. The window rolls, so a
// target returns to 'ok' when the wall lifts.
//
// The share comes from rollup_5m, not raw probes: raw rows are pruned at 72
// hours, so a "seven-day" share computed from them would silently be a
// three-day share. Only the primary vantage updates target.measurability, in
// the same transaction as its target_state write.
func (s *Store) RefreshAllMeasurability(ctx context.Context, now time.Time) (MeasurabilityChange, error) {
	return s.refreshMeasurability(ctx, nil, now)
}

// RefreshMeasurability refreshes one vantage. It is kept for callers and tests
// that need to prove a non-primary vantage can never move the primary alias;
// cross-vantage corroboration still reads every enabled vantage.
func (s *Store) RefreshMeasurability(ctx context.Context, vantageID string, now time.Time) (MeasurabilityChange, error) {
	return s.refreshMeasurability(ctx, map[string]struct{}{vantageID: {}}, now)
}

// measurabilitySample is one (target, vantage) pair. confirmedState is the
// debounced target_state, not a single probe. The latest probe supplies the
// error class and stage that rollup_5m cannot carry.
type measurabilitySample struct {
	targetID       string
	alias          string
	vantageID      string
	current        string
	confirmedState string
	lastError      string
	errorClass     string
	stage          string
	n              int
	down           int
	blocked        int
}

func (m measurabilitySample) blockedShare() float64 {
	if m.n == 0 {
		return 0
	}
	return float64(m.blocked) / float64(m.n)
}

func (m measurabilitySample) downShare() float64 {
	if m.n == 0 {
		return 0
	}
	return float64(m.down) / float64(m.n)
}

func (m measurabilitySample) wall() bool {
	return m.n >= measurabilityMinSamples && m.blockedShare() > measurabilityBlockedShare
}

func (m measurabilitySample) timingOut() bool {
	return m.n >= measurabilityMinSamples && m.downShare() > measurabilityBlockedShare && m.hasTimeout()
}

func (m measurabilitySample) hasTimeout() bool {
	if isTimeoutClass(m.errorClass) {
		return true
	}
	for _, class := range timeoutClasses {
		if strings.Contains(m.lastError, class) {
			return true
		}
	}
	return false
}

// stall is the primary-only exception: a timeout after a completed TLS
// handshake with no first byte (CLASSIFIER.md §2.2). stage=="" covers an old
// probe whose stage has aged out but whose last_error still names http_timeout.
func (m measurabilitySample) stall() bool {
	class := m.errorClass
	if class == "" && strings.Contains(m.lastError, "http_timeout") {
		class = "http_timeout"
	}
	return class == "http_timeout" && (m.stage == "" || m.stage == "http")
}

func isTimeoutClass(class string) bool {
	for _, timeout := range timeoutClasses {
		if class == timeout {
			return true
		}
	}
	return false
}

type measurabilityGroup struct {
	rows []measurabilitySample
}

// upVantage returns another enabled vantage whose confirmed state is up or
// up_reachability. target_state is already debounced, so this is not a lone
// probe or a short streak.
func (g *measurabilityGroup) upVantage(exclude string) string {
	for _, row := range g.rows {
		if row.vantageID == exclude {
			continue
		}
		if row.confirmedState == "up" || row.confirmedState == "up_reachability" {
			return row.vantageID
		}
	}
	return ""
}

func (g *measurabilityGroup) desired(s measurabilitySample) (want, reason string) {
	want = s.current
	corroborator := g.upVantage(s.vantageID)
	isPrimary := s.vantageID == primaryVantageID

	switch {
	case s.wall():
		// A wall is unmeasurable on this vantage alone. When another vantage
		// is up, say so, because that is the corroboration an operator needs.
		want = "unmeasurable"
		reason = fmt.Sprintf("blocked share %.2f from %s over 7d", s.blockedShare(), s.vantageID)
		if !isPrimary && corroborator != "" {
			reason += fmt.Sprintf(" while %s is up", corroborator)
		}
	case s.timingOut() && corroborator != "" && (!isPrimary || s.stall()):
		// A corroborated timeout is a path problem at this vantage. The
		// primary is the exception: only a stall/wall earns unmeasurable.
		want = "unmeasurable"
		reason = fmt.Sprintf("timeout share %.2f from %s while %s is up",
			s.downShare(), s.vantageID, corroborator)
	case s.current == "unmeasurable" || s.current == "mostly_blocked":
		// The rolling share fell back and no corroboration or stall rule still
		// applies, so this vantage is measurable again.
		want = "ok"
		if s.timingOut() {
			reason = fmt.Sprintf("timeout share %.2f from %s over 7d", s.downShare(), s.vantageID)
		} else {
			reason = fmt.Sprintf("blocked share %.2f from %s over 7d", s.blockedShare(), s.vantageID)
		}
	default:
		reason = fmt.Sprintf("blocked share %.2f from %s over 7d", s.blockedShare(), s.vantageID)
	}
	return want, reason
}

type measurabilityUpdate struct {
	sample    measurabilitySample
	want      string
	reason    string
	isPrimary bool
}

func (s *Store) refreshMeasurability(ctx context.Context, writers map[string]struct{}, now time.Time) (MeasurabilityChange, error) {
	var change MeasurabilityChange

	cutoff := now.Add(-MeasurabilityWindow).UnixMilli() / 300000
	rows, err := s.reader.QueryContext(ctx, `
		SELECT t.id, t.measurability, v.id,
		       ts.measurability, ts.state, COALESCE(ts.last_error, ''),
		       COALESCE(p.error_class, ''), COALESCE(p.stage, ''),
		       COALESCE(SUM(r.n), 0), COALESCE(SUM(r.down), 0),
		       COALESCE(SUM(r.blocked), 0)
		FROM target t
		JOIN target_state ts ON ts.target_id = t.id
		JOIN vantage v ON v.id = ts.vantage_id AND v.enabled = 1
		LEFT JOIN rollup_5m r
		  ON r.target_id = t.id AND r.vantage_id = ts.vantage_id AND r.bucket >= ?
		LEFT JOIN probe p ON p.id = (
			SELECT p2.id FROM probe p2
			WHERE p2.target_id = t.id AND p2.vantage_id = ts.vantage_id
			ORDER BY p2.ts DESC, p2.id DESC LIMIT 1
		)
		WHERE t.enabled = 1
		GROUP BY t.id, t.measurability, v.id, ts.measurability, ts.state,
		         ts.last_error, p.error_class, p.stage
		ORDER BY t.id, v.id`, cutoff)
	if err != nil {
		return change, fmt.Errorf("store: measurability read: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var (
		groups []*measurabilityGroup
		byID   = make(map[string]*measurabilityGroup)
	)
	for rows.Next() {
		var sample measurabilitySample
		if err := rows.Scan(
			&sample.targetID, &sample.alias, &sample.vantageID,
			&sample.current, &sample.confirmedState, &sample.lastError,
			&sample.errorClass, &sample.stage,
			&sample.n, &sample.down, &sample.blocked,
		); err != nil {
			return change, fmt.Errorf("store: scan measurability: %w", err)
		}
		group := byID[sample.targetID]
		if group == nil {
			group = &measurabilityGroup{}
			byID[sample.targetID] = group
			groups = append(groups, group)
		}
		group.rows = append(group.rows, sample)
	}
	if err := rows.Err(); err != nil {
		return change, fmt.Errorf("store: measurability read: %w", err)
	}

	var updates []measurabilityUpdate
	for _, group := range groups {
		for _, sample := range group.rows {
			if writers != nil {
				if _, ok := writers[sample.vantageID]; !ok {
					continue
				}
			}
			want, reason := group.desired(sample)
			isPrimary := sample.vantageID == primaryVantageID
			// The primary alias can be out of step after the migration
			// backfill, so correct it even when the per-vantage flag is right.
			if want == sample.current && (!isPrimary || sample.alias == want) {
				continue
			}
			updates = append(updates, measurabilityUpdate{
				sample: sample, want: want, reason: reason, isPrimary: isPrimary,
			})
		}
	}
	if len(updates) == 0 {
		return change, nil
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return change, fmt.Errorf("store: measurability transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, u := range updates {
		if _, err := tx.ExecContext(ctx, `
			UPDATE target_state SET
				measurability = ?,
				measurability_reason = ?,
				measurability_at = CASE
					WHEN measurability <> ? THEN ?
					ELSE measurability_at
				END
			WHERE target_id = ? AND vantage_id = ?`,
			u.want, u.reason, u.want, now.UnixMilli(), u.sample.targetID, u.sample.vantageID); err != nil {
			return change, fmt.Errorf("store: measurability update %s/%s: %w",
				u.sample.targetID, u.sample.vantageID, err)
		}
		if u.want != u.sample.current {
			if u.want == "unmeasurable" {
				change.Marked++
			} else {
				change.Cleared++
			}
		}
		if u.isPrimary && u.sample.alias != u.want {
			if _, err := tx.ExecContext(ctx, `
				UPDATE target SET measurability = ? WHERE id = ?`,
				u.want, u.sample.targetID); err != nil {
				return change, fmt.Errorf("store: measurability alias %s: %w", u.sample.targetID, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return change, fmt.Errorf("store: measurability commit: %w", err)
	}
	return change, nil
}
