package store_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestSubscriptionLifecycle(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	if subs, err := s.Subscriptions(ctx, true, 10); err != nil || len(subs) != 0 {
		t.Fatalf("empty subscriptions = (%d, %v)", len(subs), err)
	}

	id, err := s.CreateSubscription(ctx, "token-1", "https://example.com/hook", now)
	if err != nil {
		t.Fatal(err)
	}
	subs, err := s.Subscriptions(ctx, true, 10)
	if err != nil || len(subs) != 1 {
		t.Fatalf("active subscriptions = (%d, %v)", len(subs), err)
	}
	if subs[0].ID != id || subs[0].Token != "token-1" || subs[0].URL != "https://example.com/hook" ||
		!subs[0].CreatedAt.Equal(now) || !subs[0].DisabledAt.IsZero() {
		t.Fatalf("subscription = %+v", subs[0])
	}

	fresh, err := s.MarkSubscriptionEvent(ctx, id, "incident_opened:inc-1")
	if err != nil || !fresh {
		t.Fatalf("first event = (%v, %v), want fresh", fresh, err)
	}
	fresh, err = s.MarkSubscriptionEvent(ctx, id, "incident_opened:inc-1")
	if err != nil || fresh {
		t.Fatalf("repeated event = (%v, %v), want suppressed", fresh, err)
	}
	fresh, err = s.MarkSubscriptionEvent(ctx, id, "incident_closed:inc-1")
	if err != nil || !fresh {
		t.Fatalf("new event = (%v, %v), want fresh", fresh, err)
	}

	disabledAt := now.Add(time.Hour)
	if err := s.DisableSubscription(ctx, "token-1", disabledAt); err != nil {
		t.Fatal(err)
	}
	if subs, err := s.Subscriptions(ctx, true, 10); err != nil || len(subs) != 0 {
		t.Fatalf("active after disable = (%d, %v)", len(subs), err)
	}
	all, err := s.Subscriptions(ctx, false, 10)
	if err != nil || len(all) != 1 {
		t.Fatalf("all after disable = (%d, %v)", len(all), err)
	}
	if !all[0].DisabledAt.Equal(disabledAt) || all[0].LastEvent != "incident_closed:inc-1" {
		t.Fatalf("disabled subscription = %+v", all[0])
	}

	// Repeating the unsubscribe keeps the original time and does not fail.
	if err := s.DisableSubscription(ctx, "token-1", disabledAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.Subscriptions(ctx, false, 10); !all[0].DisabledAt.Equal(disabledAt) {
		t.Fatalf("repeat unsubscribe changed time: %v", all[0].DisabledAt)
	}
	// A disabled subscriber is not marked fresh again.
	if fresh, err := s.MarkSubscriptionEvent(ctx, id, "incident_opened:inc-2"); err != nil || fresh {
		t.Fatalf("disabled event = (%v, %v), want suppressed", fresh, err)
	}

	if err := s.DisableSubscription(ctx, "missing", now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown unsubscribe = %v, want sql.ErrNoRows", err)
	}
}

func TestSubscriptionErrorsOnClosedStore(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := s.CreateSubscription(ctx, "t", "https://example.com", time.Now()); err == nil {
		t.Error("CreateSubscription on a closed store should fail")
	}
	if _, err := s.Subscriptions(ctx, true, 10); err == nil {
		t.Error("Subscriptions on a closed store should fail")
	}
	if err := s.DisableSubscription(ctx, "t", time.Now()); err == nil {
		t.Error("DisableSubscription on a closed store should fail")
	}
	if _, err := s.MarkSubscriptionEvent(ctx, 1, "event"); err == nil {
		t.Error("MarkSubscriptionEvent on a closed store should fail")
	}
}
