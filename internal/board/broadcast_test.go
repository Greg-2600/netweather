package board_test

import (
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

func TestBroadcast_ZeroSubscribers(t *testing.T) {
	t.Parallel()

	b := board.NewBroadcast()
	// Should not panic or block with zero subscribers.
	b.Notify()
	b.Notify()
}

func TestBroadcast_SlowOrClosedSubscribers(t *testing.T) {
	t.Parallel()

	b := board.NewBroadcast()
	ch1, cancel1 := b.Subscribe()
	ch2, cancel2 := b.Subscribe()
	defer cancel1()
	defer cancel2()

	// Fill ch1 buffer (capacity 1).
	b.Notify()

	// Subsequent Notify should not block even if ch1 is full.
	b.Notify()
	b.Notify()

	select {
	case <-ch1:
	default:
		t.Fatal("expected signal on ch1")
	}

	// Cancel ch1 (close subscriber channel).
	cancel1()

	// Notify should still succeed with closed/slow subscribers remaining.
	b.Notify()

	select {
	case <-ch2:
	case <-time.After(time.Second):
		t.Fatal("expected signal on ch2")
	}
}

func TestBroadcast_UnsubscribeDuringBroadcast(t *testing.T) {
	t.Parallel()

	b := board.NewBroadcast()
	ch, cancel := b.Subscribe()

	// Cancel immediately before or during operations.
	cancel()

	// Subsequent notify should handle removed subscriber gracefully without panic.
	b.Notify()

	// Channel should be closed.
	if _, ok := <-ch; ok {
		t.Fatal("expected channel to be closed")
	}
}

func TestBroadcast_OrderingAndCoalescing(t *testing.T) {
	t.Parallel()

	b := board.NewBroadcast()
	ch, cancel := b.Subscribe()
	defer cancel()

	// Multiple notifications while buffer is full (capacity 1) should coalesce to a single signal.
	b.Notify()
	b.Notify()
	b.Notify()

	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("expected signal")
	}

	// Ensure no extra queued signals beyond capacity 1.
	select {
	case <-ch:
		t.Fatal("unexpected second signal (coalescing failed)")
	default:
		// Expected: channel is empty now.
	}

	// Notify again, receive again.
	b.Notify()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("expected signal after second notify")
	}
}
