package store //nolint:testpackage // foldSpans is deliberately unexported

import (
	"testing"
	"time"
)

// TestFoldSpansBoundsTheSelfHealWindow pins the two limits that keep a long
// outage or a clock jump from turning one maintenance tick into an unbounded
// catch-up query: the first pass folds the full 48h/7d window, a later pass
// folds at least the two buckets that can still change, and neither span ever
// exceeds the documented cap.
func TestFoldSpansBoundsTheSelfHealWindow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 11, 12, 30, 0, 0, time.UTC)
	hourNow := now.Truncate(time.Hour)
	dayNow := now.Truncate(24 * time.Hour)

	var fresh Store
	if hours, days := fresh.foldSpans(hourNow, dayNow); hours != 48 || days != 7 {
		t.Fatalf("no watermark = (%d, %d), want the full 48h/7d window", hours, days)
	}

	cases := []struct {
		name      string
		hourAge   time.Duration
		dayAge    time.Duration
		wantHours int
		wantDays  int
	}{
		{"same bucket", 0, 0, 2, 2},
		{"one closed hour", time.Hour, 0, 3, 2},
		{"partial hour", 30 * time.Minute, 0, 2, 2},
		{"three days", 72 * time.Hour, 72 * time.Hour, 48, 5},
		{"long outage", 100 * time.Hour, 10 * 24 * time.Hour, 48, 7},
		{"future watermark", -time.Hour, -24 * time.Hour, 2, 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := &Store{
				foldedHour: hourNow.Add(-tc.hourAge),
				foldedDay:  dayNow.Add(-tc.dayAge),
			}
			hours, days := s.foldSpans(hourNow, dayNow)
			if hours != tc.wantHours || days != tc.wantDays {
				t.Fatalf("foldSpans = (%d, %d), want (%d, %d)",
					hours, days, tc.wantHours, tc.wantDays)
			}
		})
	}
}
