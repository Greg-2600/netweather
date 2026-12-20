package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Subscription is one operator-created webhook subscriber. DisabledAt is zero
// while active; an unsubscribe sets it and never deletes the row, so the token
// cannot be silently reused. LastEvent is the most recent event key delivered
// to this subscriber, used to suppress a repeated update.
type Subscription struct {
	ID         int64
	Token      string
	URL        string
	CreatedAt  time.Time
	DisabledAt time.Time
	LastEvent  string
}

// CreateSubscription records an opt-in webhook subscriber and returns its id.
// The caller owns token generation and URL validation: this layer only persists
// what the operator supplied.
func (s *Store) CreateSubscription(ctx context.Context, token, url string, at time.Time) (int64, error) {
	res, err := s.writer.ExecContext(ctx, `
		INSERT INTO incident_subscription (token, url, created_at, disabled_at, last_event)
		VALUES (?, ?, ?, NULL, '')`, token, url, at.Unix())
	if err != nil {
		return 0, fmt.Errorf("store: create subscription: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("store: subscription id: %w", err)
	}
	return id, nil
}

// Subscriptions returns newest-first subscribers, active only when asked. A
// small hard cap keeps a delivery pass bounded even if the caller asks for more.
func (s *Store) Subscriptions(ctx context.Context, activeOnly bool, limit int) ([]Subscription, error) {
	if limit <= 0 {
		limit = 200
	}
	if limit > 200 {
		limit = 200
	}
	query := `
		SELECT id, token, url, created_at, disabled_at, last_event
		FROM incident_subscription`
	if activeOnly {
		query += ` WHERE disabled_at IS NULL`
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`

	rows, err := s.reader.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("store: subscriptions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Subscription, 0)
	for rows.Next() {
		var (
			sub      Subscription
			created  int64
			disabled sql.NullInt64
		)
		if err := rows.Scan(&sub.ID, &sub.Token, &sub.URL, &created, &disabled, &sub.LastEvent); err != nil {
			return nil, fmt.Errorf("store: scan subscription: %w", err)
		}
		sub.CreatedAt = time.Unix(created, 0).UTC()
		if disabled.Valid {
			sub.DisabledAt = time.Unix(disabled.Int64, 0).UTC()
		}
		out = append(out, sub)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: subscriptions rows: %w", err)
	}
	return out, nil
}

// DisableSubscription revokes a token. Repeating the call is a no-op that keeps
// the original disable time, while an unknown token returns sql.ErrNoRows so the
// API cannot silently discard it.
func (s *Store) DisableSubscription(ctx context.Context, token string, at time.Time) error {
	res, err := s.writer.ExecContext(ctx, `
		UPDATE incident_subscription SET disabled_at = ?
		WHERE token = ? AND disabled_at IS NULL`, at.Unix(), token)
	if err != nil {
		return fmt.Errorf("store: disable subscription: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: disable subscription rows: %w", err)
	}
	if n == 0 {
		var exists int
		err := s.reader.QueryRowContext(ctx, `SELECT 1 FROM incident_subscription WHERE token = ?`, token).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return sql.ErrNoRows
		}
		if err != nil {
			return fmt.Errorf("store: subscription exists: %w", err)
		}
	}
	return nil
}

// MarkSubscriptionEvent records event as the last delivery for one subscriber
// and reports whether it was new. A repeated key is not new, which is how a
// duplicate update is suppressed without a delivery table.
func (s *Store) MarkSubscriptionEvent(ctx context.Context, id int64, event string) (bool, error) {
	res, err := s.writer.ExecContext(ctx, `
		UPDATE incident_subscription SET last_event = ?
		WHERE id = ? AND disabled_at IS NULL AND last_event <> ?`, event, id, event)
	if err != nil {
		return false, fmt.Errorf("store: mark subscription event: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: mark subscription event rows: %w", err)
	}
	return n > 0, nil
}
