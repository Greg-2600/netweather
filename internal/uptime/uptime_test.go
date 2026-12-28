package uptime_test

import (
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/uptime"
)

func TestClassifyUsesJudgedCountsAndTheMajorityThreshold(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                  string
		up, degraded, down    int
		retained              bool
		state, class, percent string
	}{
		{name: "none judged", retained: true, state: uptime.DayNoData, class: "uptime-day-nodata"},
		{name: "outside retention", up: 4, retained: false, state: uptime.DayNoData, class: "uptime-day-nodata"},
		{name: "all healthy", up: 2, degraded: 1, retained: true, state: uptime.DayUp, class: "uptime-day-up", percent: "100.0%"},
		{name: "exactly half healthy stays degraded", up: 1, down: 1, retained: true, state: uptime.DayDegraded, class: "uptime-day-degraded", percent: "50.0%"},
		{name: "mostly down", down: 2, degraded: 1, retained: true, state: uptime.DayDown, class: "uptime-day-down", percent: "33.3%"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := uptime.Classify(tc.up, tc.degraded, tc.down, tc.retained)
			if got.State != tc.state || got.Class != tc.class || got.Percent != tc.percent {
				t.Fatalf("Classify(%d,%d,%d,%v) = %+v, want state=%q class=%q percent=%q",
					tc.up, tc.degraded, tc.down, tc.retained, got, tc.state, tc.class, tc.percent)
			}
		})
	}
}

func TestLabelNamesDateAndNoData(t *testing.T) {
	t.Parallel()

	if got := (uptime.DayClass{State: uptime.DayUp, Percent: "100.0%"}).Label("2026-12-12"); got != "2026-12-12 UTC, up, 100.0%" {
		t.Fatalf("label = %q", got)
	}
	if got := (uptime.DayClass{State: uptime.DayNoData}).Label("2026-12-12"); got != "2026-12-12 UTC, no data" {
		t.Fatalf("no-data label = %q", got)
	}
}

func TestWindowAndBoundsCoverClosedDays(t *testing.T) {
	t.Parallel()

	if got := uptime.Window(); got != 30*24*time.Hour {
		t.Fatalf("Window = %s", got)
	}

	now := time.Date(2026, 12, 13, 23, 59, 59, 0, time.UTC)
	start, n := uptime.DayBounds(now)
	if n != uptime.DayCount {
		t.Fatalf("days = %d, want %d", n, uptime.DayCount)
	}
	wantStart := time.Date(2026, 11, 13, 0, 0, 0, 0, time.UTC)
	if !start.Equal(wantStart) {
		t.Fatalf("start = %s, want %s", start, wantStart)
	}
}

func TestDaysFillsEveryBucketAndDropsOldOrFutureRows(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	yesterday := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	twoDaysAgo := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	empty := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	days := uptime.Days(now, []store.Rollup{
		{Bucket: yesterday, N: 4, Up: 3, Degraded: 1},
		{Bucket: yesterday.Add(time.Hour), N: 1, Up: 1},
		{Bucket: twoDaysAgo, N: 2, Up: 1, Down: 1},
		{Bucket: empty, N: 6, Unknown: 4, Blocked: 2},
		{Bucket: now, Up: 9},                                        // current day is excluded
		{Bucket: now.AddDate(0, 0, -40), Up: 9},                     // before the window
		{Bucket: uptime.RetentionStart(now).Add(-time.Hour), Up: 9}, // outside retention
	})
	if len(days) != uptime.DayCount {
		t.Fatalf("days = %d, want %d", len(days), uptime.DayCount)
	}
	if days[0].Date != "2026-11-13" || days[len(days)-1].Date != "2026-12-12" {
		t.Fatalf("window = %s .. %s", days[0].Date, days[len(days)-1].Date)
	}

	gotYesterday := days[len(days)-1]
	if gotYesterday.State != uptime.DayUp || gotYesterday.Judged != 5 || gotYesterday.Up != 4 || gotYesterday.Degraded != 1 {
		t.Fatalf("yesterday = %+v", gotYesterday)
	}
	gotTwo := days[len(days)-2]
	if gotTwo.State != uptime.DayDegraded || gotTwo.Judged != 2 || gotTwo.Down != 1 {
		t.Fatalf("two days ago = %+v", gotTwo)
	}
	gotEmpty := days[len(days)-3]
	if gotEmpty.State != uptime.DayNoData || gotEmpty.Judged != 0 {
		t.Fatalf("empty day = %+v", gotEmpty)
	}
}

func TestDaysWithoutHistoryIsStillTheFullWindow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	days := uptime.Days(now, nil)
	if len(days) != uptime.DayCount {
		t.Fatalf("days = %d, want %d", len(days), uptime.DayCount)
	}
	for _, day := range days {
		if day.State != uptime.DayNoData || day.Judged != 0 || day.Percent != "" {
			t.Fatalf("day %s = %+v", day.Date, day)
		}
	}
}

func TestRetentionAndDayIDsAlignToUTCMidnight(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 12, 30, 0, 0, time.UTC)
	start := uptime.RetentionStart(now)
	if start.Hour() != 0 || start.Minute() != 0 || start.Second() != 0 {
		t.Fatalf("retention start is not midnight: %s", start)
	}
	if got, want := uptime.DayID(start), start.UnixMilli()/uptime.DayMillis; got != want {
		t.Fatalf("DayID = %d, want %d", got, want)
	}
	if got := uptime.DayID(start.Add(-time.Hour)); got >= uptime.DayID(start) {
		t.Fatalf("an hour before retention was not older: %d >= %d", got, uptime.DayID(start))
	}
}

func TestClassifyAroundHalfHealthyBoundary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		up, down   int
		state      string
		percentage string
	}{
		{name: "just below half", up: 49, down: 51, state: uptime.DayDown, percentage: "49.0%"},
		{name: "exactly half", up: 50, down: 50, state: uptime.DayDegraded, percentage: "50.0%"},
		{name: "just above half", up: 51, down: 49, state: uptime.DayDegraded, percentage: "51.0%"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := uptime.Classify(tc.up, 0, tc.down, true)
			if got.State != tc.state || got.Percent != tc.percentage {
				t.Fatalf("Classify(%d,0,%d,true) = %+v, want state=%q percent=%q",
					tc.up, tc.down, got, tc.state, tc.percentage)
			}
		})
	}
}

func TestDayBoundsAtZeroTime(t *testing.T) {
	t.Parallel()

	start, n := uptime.DayBounds(time.Time{})
	wantStart := time.Date(0, time.December, 2, 0, 0, 0, 0, time.UTC)
	if !start.Equal(wantStart) {
		t.Fatalf("start = %s, want %s", start, wantStart)
	}
	if n != uptime.DayCount {
		t.Fatalf("days = %d, want %d", n, uptime.DayCount)
	}
}

func TestDaysDoesNotRetainPreviousCallSamples(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	withSamples := uptime.Days(now, []store.Rollup{{Bucket: now.AddDate(0, 0, -1), Up: 3}})
	withoutSamples := uptime.Days(now, nil)

	lastWithSamples := withSamples[len(withSamples)-1]
	if lastWithSamples.State != uptime.DayUp || lastWithSamples.Up != 3 || lastWithSamples.Judged != 3 {
		t.Fatalf("last day with samples = %+v", lastWithSamples)
	}
	lastWithoutSamples := withoutSamples[len(withoutSamples)-1]
	if lastWithoutSamples.State != uptime.DayNoData || lastWithoutSamples.Up != 0 || lastWithoutSamples.Judged != 0 {
		t.Fatalf("last day without samples = %+v", lastWithoutSamples)
	}
}
