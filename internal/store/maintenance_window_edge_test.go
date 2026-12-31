package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

func TestMaintenanceWindowEmptyStoreEdge(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	now := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)

	windows, err := s.MaintenanceWindows(ctx, 10)
	if err != nil {
		t.Fatalf("MaintenanceWindows on empty store: %v", err)
	}
	if windows == nil || len(windows) != 0 {
		t.Fatalf("MaintenanceWindows on empty store = %v, want empty non-nil slice", windows)
	}

	calendar, err := s.MaintenanceCalendar(ctx, now, 10)
	if err != nil {
		t.Fatalf("MaintenanceCalendar on empty store: %v", err)
	}
	if calendar == nil || len(calendar) != 0 {
		t.Fatalf("MaintenanceCalendar on empty store = %v, want empty non-nil slice", calendar)
	}
}

func TestMaintenanceWindowEdgeShapes(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	now := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)

	add := func(reason string, start, end time.Time) store.MaintenanceWindow {
		t.Helper()
		id, err := s.CreateMaintenanceWindow(ctx, "dns", reason, start, end)
		if err != nil {
			t.Fatal(err)
		}
		return store.MaintenanceWindow{
			ID:         id,
			Components: "dns",
			Reason:     reason,
			StartsAt:   start.UTC(),
			EndsAt:     end.UTC(),
		}
	}

	// Overlapping windows both remain listed and selected while their ends are
	// still after now.
	add("overlap-a", now.Add(-2*time.Hour), now.Add(time.Hour))
	add("overlap-b", now.Add(-time.Hour), now.Add(2*time.Hour))

	// A zero-length window whose end is still after now is selected. One whose
	// zero-length instant is now has an end equal to now and is excluded.
	add("zero-future", now.Add(3*time.Hour), now.Add(3*time.Hour))
	add("zero-now", now, now)

	// The store persists reversed windows as declared; selection uses the end
	// instant, so a reversed window with a future end is selected and one with
	// a past end is not.
	add("reversed-future-end", now.Add(4*time.Hour), now.Add(time.Hour))
	add("reversed-past-end", now.Add(time.Hour), now.Add(-time.Hour))

	cal, err := s.MaintenanceCalendar(ctx, now, 50)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(cal))
	for _, w := range cal {
		got = append(got, w.Reason)
	}
	want := []string{
		"reversed-future-end",
		"zero-future",
		"overlap-b",
		"overlap-a",
	}
	if stringsJoin(got) != stringsJoin(want) {
		t.Fatalf("calendar reasons = %v, want %v", got, want)
	}

	all, err := s.MaintenanceWindows(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 6 {
		t.Fatalf("stored windows = %d, want 6", len(all))
	}
	byReason := make(map[string]store.MaintenanceWindow, len(all))
	for _, w := range all {
		byReason[w.Reason] = w
	}
	if w := byReason["zero-future"]; !w.StartsAt.Equal(now.Add(3*time.Hour)) || !w.EndsAt.Equal(w.StartsAt) {
		t.Fatalf("zero-length window = %+v", w)
	}
	if w := byReason["reversed-future-end"]; !w.StartsAt.Equal(now.Add(4*time.Hour)) || !w.EndsAt.Equal(now.Add(time.Hour)) || !w.StartsAt.After(w.EndsAt) {
		t.Fatalf("reversed window = %+v", w)
	}
}

func TestMaintenanceWindowBoundaryInclusive(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	now := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-30 * 24 * time.Hour)

	add := func(reason string, start, end, completed time.Time) {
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

	// Planned/active windows are selected only while end is strictly after now.
	add("end-at-now", now.Add(-time.Hour), now, time.Time{})
	add("end-after-now", now.Add(-time.Hour), now.Add(time.Second), time.Time{})
	add("start-at-now", now, now.Add(time.Hour), time.Time{})

	// Completed windows are selected when completed_at is at or after the
	// 30-day cutoff; the cutoff instant itself is inclusive.
	add("completed-at-cutoff", now.Add(-40*24*time.Hour), now.Add(-40*24*time.Hour+time.Hour), cutoff)
	add("completed-before-cutoff", now.Add(-40*24*time.Hour), now.Add(-40*24*time.Hour+time.Hour), cutoff.Add(-time.Second))
	add("completed-at-now", now.Add(-2*time.Hour), now.Add(-time.Hour), now)

	cal, err := s.MaintenanceCalendar(ctx, now, 50)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(cal))
	for _, w := range cal {
		got = append(got, w.Reason)
	}
	want := []string{
		"start-at-now",
		"end-after-now",
		"completed-at-now",
		"completed-at-cutoff",
	}
	if stringsJoin(got) != stringsJoin(want) {
		t.Fatalf("calendar reasons = %v, want %v", got, want)
	}
}

func TestMaintenanceWindowTimeZones(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	nowUTC := time.Date(2027, 3, 1, 0, 30, 0, 0, time.UTC)
	plus := time.FixedZone("UTC+05:30", 5*60*60+30*60)
	minus := time.FixedZone("UTC-05:00", -5*60*60)

	start := time.Date(2027, 3, 1, 6, 0, 0, 0, plus) // 00:30 UTC, same instant as now
	end := time.Date(2027, 3, 1, 7, 0, 0, 0, plus)   // 01:30 UTC
	id, err := s.CreateMaintenanceWindow(ctx, "dns", "zone-shift", start, end)
	if err != nil {
		t.Fatal(err)
	}

	// Complete at an instant expressed in a negative-offset zone. The stored
	// value is the UTC instant, not the local wall clock.
	completedLocal := time.Date(2027, 2, 28, 19, 0, 0, 0, minus) // 2027-03-01 00:00 UTC
	if err := s.CompleteMaintenanceWindow(ctx, id, completedLocal); err != nil {
		t.Fatal(err)
	}

	// A completed window is exactly on the 30-day cutoff using instant math,
	// even though its local wall-clock date differs from nowUTC's date.
	cutoffLocal := time.Date(2027, 1, 29, 19, 30, 0, 0, minus) // 2027-01-30 00:30 UTC = nowUTC - 30d
	startOld := time.Date(2027, 1, 28, 0, 0, 0, 0, plus)
	endOld := time.Date(2027, 1, 28, 1, 0, 0, 0, plus)
	oldID, err := s.CreateMaintenanceWindow(ctx, "dns", "zone-cutoff", startOld, endOld)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteMaintenanceWindow(ctx, oldID, cutoffLocal); err != nil {
		t.Fatal(err)
	}

	windows, err := s.MaintenanceWindows(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 2 {
		t.Fatalf("stored windows = %d, want 2", len(windows))
	}
	for _, w := range windows {
		if w.StartsAt.Location() != time.UTC || w.EndsAt.Location() != time.UTC || w.CompletedAt.Location() != time.UTC {
			t.Fatalf("times not normalized to UTC: %+v", w)
		}
		if w.Reason == "zone-shift" {
			if !w.StartsAt.Equal(start) || !w.EndsAt.Equal(end) || !w.CompletedAt.Equal(completedLocal) {
				t.Fatalf("zone-shift window = %+v, want instants %v .. %v completed %v", w, start, end, completedLocal)
			}
			if w.StartsAt.Hour() != 0 || w.StartsAt.Minute() != 30 || w.CompletedAt.Day() != 1 {
				t.Fatalf("zone-shift window stored local wall clock instead of instant: %+v", w)
			}
		}
	}

	// Passing now in a non-UTC zone must select by the same instant.
	cal, err := s.MaintenanceCalendar(ctx, nowUTC.In(minus), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(cal) != 2 {
		t.Fatalf("calendar = %d windows, want 2", len(cal))
	}
	for _, w := range cal {
		if w.StartsAt.Location() != time.UTC || w.EndsAt.Location() != time.UTC || w.CompletedAt.Location() != time.UTC {
			t.Fatalf("calendar times not normalized to UTC: %+v", w)
		}
	}
}
