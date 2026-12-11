package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestMaintenanceWindowLifecycle(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	if windows, err := s.MaintenanceWindows(ctx, 10); err != nil || len(windows) != 0 {
		t.Fatalf("empty windows = (%d, %v)", len(windows), err)
	}

	starts := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	ends := starts.Add(2 * time.Hour)
	id, err := s.CreateMaintenanceWindow(ctx, "dns, cdn=akamai", "planned core switch upgrade", starts, ends)
	if err != nil {
		t.Fatal(err)
	}
	if id <= 0 {
		t.Fatalf("id = %d, want a stored row id", id)
	}

	windows, err := s.MaintenanceWindows(ctx, 10)
	if err != nil || len(windows) != 1 {
		t.Fatalf("windows = (%d, %v)", len(windows), err)
	}
	w := windows[0]
	if w.ID != id || w.Components != "dns, cdn=akamai" || w.Reason != "planned core switch upgrade" ||
		!w.StartsAt.Equal(starts) || !w.EndsAt.Equal(ends) || !w.CompletedAt.IsZero() {
		t.Fatalf("window = %+v", w)
	}

	// Completing is idempotent and does not rewrite the completion time.
	done := ends.Add(time.Minute)
	if err := s.CompleteMaintenanceWindow(ctx, id, done); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteMaintenanceWindow(ctx, id, done.Add(time.Hour)); err != nil {
		t.Fatalf("repeat completion: %v", err)
	}
	windows, err = s.MaintenanceWindows(ctx, 10)
	if err != nil || len(windows) != 1 {
		t.Fatalf("windows = (%d, %v)", len(windows), err)
	}
	if got := windows[0].CompletedAt; !got.Equal(done) {
		t.Fatalf("completed_at = %v, want %v", got, done)
	}

	if err := s.CompleteMaintenanceWindow(ctx, id+99, done); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown id error = %v, want sql.ErrNoRows", err)
	}
}

func TestMaintenanceWindowsAreBoundedAndNewestFirst(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if _, err := s.CreateMaintenanceWindow(ctx, "dns", "work", start.Add(time.Duration(i)*time.Hour),
			start.Add(time.Duration(i)*time.Hour+30*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}

	windows, err := s.MaintenanceWindows(ctx, 2)
	if err != nil || len(windows) != 2 {
		t.Fatalf("limited windows = (%d, %v)", len(windows), err)
	}
	if !windows[0].StartsAt.After(windows[1].StartsAt) {
		t.Fatalf("not newest first: %v then %v", windows[0].StartsAt, windows[1].StartsAt)
	}

	// A caller asking for more than the hard cap still gets a bounded page.
	windows, err = s.MaintenanceWindows(ctx, 1000)
	if err != nil || len(windows) != 5 {
		t.Fatalf("all windows = (%d, %v)", len(windows), err)
	}
}

func TestMaintenanceCalendarSelection(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-30 * 24 * time.Hour)

	if windows, err := s.MaintenanceCalendar(ctx, now, 10); err != nil || len(windows) != 0 {
		t.Fatalf("empty calendar = (%d, %v)", len(windows), err)
	}

	addMaintenance := func(reason string, start, end, completed time.Time) {
		t.Helper()
		id, err := s.CreateMaintenanceWindow(ctx, "dns", reason, start, end)
		if err != nil {
			t.Fatal(err)
		}
		if !completed.IsZero() {
			if err := s.CompleteMaintenanceWindow(ctx, id, completed); err != nil {
				t.Fatal(err)
			}
		}
	}

	addMaintenance("upcoming", now.Add(24*time.Hour), now.Add(26*time.Hour), time.Time{})
	addMaintenance("active", now.Add(-time.Hour), now.Add(time.Hour), time.Time{})
	addMaintenance("ends-now", now.Add(-2*time.Hour), now, time.Time{})
	addMaintenance("ended", now.Add(-3*time.Hour), now.Add(-time.Hour), time.Time{})
	addMaintenance("done-recent", now.Add(-48*time.Hour), now.Add(-47*time.Hour), now.Add(-24*time.Hour))
	addMaintenance("done-boundary", now.Add(-40*24*time.Hour), now.Add(-40*24*time.Hour+time.Hour), cutoff)
	addMaintenance("done-old", now.Add(-40*24*time.Hour), now.Add(-40*24*time.Hour+time.Hour), cutoff.Add(-time.Second))
	// A later start that is already outside the completion window must not
	// take a slot from an older window that still qualifies.
	addMaintenance("done-future", now.Add(100*24*time.Hour), now.Add(101*24*time.Hour), cutoff.Add(-time.Hour))
	tie := now.Add(48 * time.Hour)
	addMaintenance("tie-low", tie, tie.Add(time.Hour), time.Time{})
	addMaintenance("tie-high", tie, tie.Add(time.Hour), time.Time{})
	addMaintenance("later", tie.Add(time.Hour), tie.Add(2*time.Hour), time.Time{})

	windows, err := s.MaintenanceCalendar(ctx, now, 50)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range windows {
		got = append(got, w.Reason)
	}
	want := []string{"later", "tie-high", "tie-low", "upcoming", "active", "done-recent", "done-boundary"}
	if stringsJoin(got) != stringsJoin(want) {
		t.Fatalf("calendar = %v, want %v", got, want)
	}

	one, err := s.MaintenanceCalendar(ctx, now, 1)
	if err != nil || len(one) != 1 || one[0].Reason != "later" {
		t.Fatalf("limit 1 = %+v, %v", one, err)
	}
}

func TestMaintenanceCalendarIsBounded(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 101; i++ {
		start := now.Add(time.Duration(i+1) * time.Hour)
		if _, err := s.CreateMaintenanceWindow(ctx, "dns", fmtMaintenance(i), start, start.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}

	windows, err := s.MaintenanceCalendar(ctx, now, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 100 {
		t.Fatalf("len = %d, want 100", len(windows))
	}
	if windows[0].Reason != fmtMaintenance(100) || windows[99].Reason != fmtMaintenance(1) {
		t.Fatalf("bounds = %s .. %s", windows[0].Reason, windows[99].Reason)
	}
	for _, w := range windows {
		if w.Reason == fmtMaintenance(0) {
			t.Fatal("the oldest start survived the cap")
		}
	}

	// A non-positive limit uses the same cap.
	again, err := s.MaintenanceCalendar(ctx, now, 0)
	if err != nil || len(again) != 100 {
		t.Fatalf("default limit = (%d, %v)", len(again), err)
	}
}

func fmtMaintenance(i int) string {
	return fmt.Sprintf("w-%03d", i)
}

func stringsJoin(parts []string) string {
	return strings.Join(parts, ",")
}
