package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// LogoTarget is one enabled HTTP target that may need a favicon fetch. The
// fields are exactly what the fetcher needs to build the target's own origin
// URL; no path or second request is stored.
type LogoTarget struct {
	ID   string
	Host string
	Port int
}

// TargetLogo is the cached fetch state for one target. Status is "ok" for a
// usable image, or a small failure kind such as "no_icon", "too_large",
// "bad_type", "blocked", "timeout", or "redirect". Bytes and ContentType are
// set only when Status is "ok".
type TargetLogo struct {
	TargetID    string
	Status      string
	ContentType string
	Bytes       []byte
	FetchedAt   time.Time
	NextFetchAt time.Time
}

// TargetsNeedingLogo returns enabled HTTP targets whose logo cache is missing
// or due for a refresh. Country and network anchors are excluded because they
// are measurement infrastructure, not sites with a meaningful logo.
func (s *Store) TargetsNeedingLogo(ctx context.Context, now time.Time, limit int) ([]LogoTarget, error) {
	if limit <= 0 {
		limit = 1
	}
	rows, err := s.reader.QueryContext(ctx, `
		SELECT t.id, t.host, t.port
		FROM target t
		LEFT JOIN target_logo tl ON tl.target_id = t.id
		WHERE t.enabled = 1
		  AND t.probe = 'http'
		  AND t.host <> ''
		  AND t.class NOT IN ('country', 'network')
		  AND (tl.target_id IS NULL OR tl.next_fetch_at <= ?)
		ORDER BY COALESCE(tl.next_fetch_at, 0), t.id
		LIMIT ?`, now.UnixMilli(), limit)
	if err != nil {
		return nil, fmt.Errorf("store: targets needing logo: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []LogoTarget
	for rows.Next() {
		var t LogoTarget
		if err := rows.Scan(&t.ID, &t.Host, &t.Port); err != nil {
			return nil, fmt.Errorf("store: scan logo target: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: targets needing logo: %w", err)
	}
	return out, nil
}

// SaveTargetLogo inserts or replaces the cache row after a fetch attempt.
func (s *Store) SaveTargetLogo(ctx context.Context, logo TargetLogo) error {
	var content any
	var bytes any
	if logo.ContentType != "" {
		content = logo.ContentType
	}
	if len(logo.Bytes) > 0 {
		bytes = logo.Bytes
	}
	_, err := s.writer.ExecContext(ctx, `
		INSERT INTO target_logo (
			target_id, status, content_type, bytes, fetched_at, next_fetch_at
		) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (target_id) DO UPDATE SET
			status = excluded.status,
			content_type = excluded.content_type,
			bytes = excluded.bytes,
			fetched_at = excluded.fetched_at,
			next_fetch_at = excluded.next_fetch_at`,
		logo.TargetID, logo.Status, content, bytes,
		logo.FetchedAt.UnixMilli(), logo.NextFetchAt.UnixMilli())
	if err != nil {
		return fmt.Errorf("store: save logo %q: %w", logo.TargetID, err)
	}
	return nil
}

// TargetLogo returns the cached row for a target, including a negative one.
// The bool is false when no fetch has been recorded yet.
func (s *Store) TargetLogo(ctx context.Context, targetID string) (TargetLogo, bool, error) {
	var (
		row       TargetLogo
		content   sql.NullString
		data      []byte
		fetchedAt int64
		nextAt    int64
	)
	err := s.reader.QueryRowContext(ctx, `
		SELECT target_id, status, content_type, bytes, fetched_at, next_fetch_at
		FROM target_logo WHERE target_id = ?`, targetID).
		Scan(&row.TargetID, &row.Status, &content, &data, &fetchedAt, &nextAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TargetLogo{}, false, nil
	}
	if err != nil {
		return TargetLogo{}, false, fmt.Errorf("store: target logo %q: %w", targetID, err)
	}
	row.ContentType = content.String
	row.Bytes = data
	row.FetchedAt = time.UnixMilli(fetchedAt).UTC()
	row.NextFetchAt = time.UnixMilli(nextAt).UTC()
	return row, true, nil
}

// CachedLogo returns only a successful image, which is what the browser route
// serves. A negative cache row is reported as not found so the route falls back
// to the generated icon.
func (s *Store) CachedLogo(ctx context.Context, targetID string) (string, []byte, bool, error) {
	row, ok, err := s.TargetLogo(ctx, targetID)
	if err != nil || !ok {
		return "", nil, false, err
	}
	if row.Status != "ok" || row.ContentType == "" || len(row.Bytes) == 0 {
		return "", nil, false, nil
	}
	return row.ContentType, row.Bytes, true, nil
}
