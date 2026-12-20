package web

import (
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

func TestClassifyUptimeDay(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name                  string
		up, degraded, down    int
		retained              bool
		state, class, percent string
	}{
		{name: "all up", up: 4, retained: true, state: uptimeDayUp, class: "uptime-day-up", percent: "100.0%"},
		{name: "degraded observations count as up", degraded: 5, retained: true, state: uptimeDayUp, class: "uptime-day-up", percent: "100.0%"},
		{name: "some down, not a majority", up: 7, down: 3, retained: true, state: uptimeDayDegraded, class: "uptime-day-degraded", percent: "70.0%"},
		{name: "exactly half is degraded", up: 1, down: 1, retained: true, state: uptimeDayDegraded, class: "uptime-day-degraded", percent: "50.0%"},
		{name: "mostly down", up: 1, down: 2, retained: true, state: uptimeDayDown, class: "uptime-day-down", percent: "33.3%"},
		{name: "all down", down: 4, retained: true, state: uptimeDayDown, class: "uptime-day-down", percent: "0.0%"},
		{name: "no judged observations", retained: true, state: uptimeDayNoData, class: "uptime-day-nodata"},
		{name: "outside retention is never up", up: 10, retained: false, state: uptimeDayNoData, class: "uptime-day-nodata"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := classifyUptimeDay(tc.up, tc.degraded, tc.down, tc.retained)
			if got.State != tc.state || got.Class != tc.class || got.Percent != tc.percent {
				t.Fatalf("classify(%d, %d, %d, retained=%v) = %+v, want state %s class %s percent %q",
					tc.up, tc.degraded, tc.down, tc.retained, got, tc.state, tc.class, tc.percent)
			}
			label := got.label("2026-12-10")
			if tc.state == uptimeDayNoData {
				if label != "2026-12-10 UTC, no data" || strings.Contains(label, "%") {
					t.Fatalf("label = %q, want a no-data label with no percentage", label)
				}
				return
			}
			want := "2026-12-10 UTC, " + tc.state + ", " + tc.percent
			if label != want {
				t.Fatalf("label = %q, want %q", label, want)
			}
		})
	}
}

func TestUptimeDayWindowMatchesSeriesBuckets(t *testing.T) {
	t.Parallel()

	est := time.FixedZone("EST", -5*3600)
	cases := []struct {
		now         time.Time
		first, last string
	}{
		{time.Date(2026, 12, 11, 15, 4, 0, 0, time.UTC), "2026-11-11", "2026-12-10"},
		{time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), "2026-11-11", "2026-12-10"},
		{time.Date(2026, 12, 11, 23, 59, 59, 0, time.UTC), "2026-11-11", "2026-12-10"},
		// 2024-03-01 minus 30 UTC days includes the leap day as the last cell.
		{time.Date(2024, 3, 1, 12, 0, 0, 0, time.UTC), "2024-01-31", "2024-02-29"},
		// 20:00 EST is 01:00 UTC the next day, so the window moves with UTC.
		{time.Date(2026, 12, 11, 20, 0, 0, 0, est), "2026-11-12", "2026-12-11"},
	}
	for _, tc := range cases {
		t.Run(tc.now.Format(time.RFC3339), func(t *testing.T) {
			t.Parallel()
			start, n := uptimeDayBounds(tc.now)
			from := tc.now.UTC().Add(-time.Duration(uptimeDayCount) * 24 * time.Hour)
			startID := from.UnixMilli() / dayMillis
			endID := tc.now.UTC().UnixMilli() / dayMillis
			if n != uptimeDayCount || int64(n) != endID-startID {
				t.Fatalf("window length = %d, series buckets = %d, want %d", n, endID-startID, uptimeDayCount)
			}
			days := uptimeDays(tc.now, nil)
			if len(days) != uptimeDayCount {
				t.Fatalf("cells = %d, want %d", len(days), uptimeDayCount)
			}
			if !start.Equal(time.UnixMilli(startID * dayMillis).UTC()) {
				t.Fatalf("start = %s, want the series bucket midnight", start.Format(time.RFC3339))
			}
			if days[0].Date != tc.first || days[len(days)-1].Date != tc.last {
				t.Fatalf("window = %s .. %s, want %s .. %s", days[0].Date, days[len(days)-1].Date, tc.first, tc.last)
			}
			for _, day := range days {
				if day.State != uptimeDayNoData || strings.Contains(day.Label, "%") || !strings.Contains(day.Label, "no data") {
					t.Fatalf("empty day %+v was not no data", day)
				}
			}
		})
	}
}

func TestUptimeDaysBucketing(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	est := time.FixedZone("EST", -5*3600)
	start := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	last := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	days := uptimeDays(now, []store.Rollup{
		// 23:30 UTC stays on the 10th. 00:30 UTC the next day is the open day
		// and must not be attributed to the 10th.
		{Bucket: time.Date(2026, 12, 10, 23, 30, 0, 0, time.UTC), N: 4, Up: 4},
		{Bucket: time.Date(2026, 12, 11, 0, 30, 0, 0, time.UTC), N: 9, Up: 9},
		// One millisecond before the window must not fill the first cell.
		{Bucket: start.Add(-time.Millisecond), N: 8, Up: 8},
		// The first included midnight does.
		{Bucket: start, N: 2, Up: 1, Down: 1},
		// Two buckets on one day are summed: 1 up + 2 down is mostly down.
		{Bucket: time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC), N: 1, Up: 1},
		{Bucket: time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), N: 2, Down: 2},
		// Unknown and blocked are excluded, so this stays 8/9 rather than 8/109.
		{Bucket: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC), N: 109, Up: 8, Down: 1, Unknown: 80, Blocked: 20},
		// Unknown and blocked on Dec 7, plus a local time that has already crossed
		// into Dec 7 UTC. The excluded bucket must not hide those down observations.
		{Bucket: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC), N: 6, Unknown: 4, Blocked: 2},
		{Bucket: time.Date(2026, 12, 6, 18, 30, 0, 0, est), N: 3, Degraded: 3},
		{Bucket: time.Date(2026, 12, 6, 20, 30, 0, 0, est), N: 3, Down: 3},
		// Older than the one-year daily retention, and 100% up. It must not
		// paint any cell, including the days that are actually on the strip.
		{Bucket: time.Date(2025, 12, 10, 0, 0, 0, 0, time.UTC), N: 10, Up: 10},
	})

	if len(days) != uptimeDayCount {
		t.Fatalf("cells = %d, want %d", len(days), uptimeDayCount)
	}
	assertDay := func(at time.Time, state, percent string) {
		t.Helper()
		date := at.UTC().Format("2006-01-02")
		var got uptimeDayView
		found := false
		for _, day := range days {
			if day.Date == date {
				got = day
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("no cell for %s", date)
		}
		if got.State != state || got.Percent != percent {
			t.Fatalf("%s = state %s percent %q, want %s %q", date, got.State, got.Percent, state, percent)
		}
		if state == uptimeDayNoData {
			if got.Label != date+" UTC, no data" || got.Class != "uptime-day-nodata" {
				t.Fatalf("%s no-data cell = %+v", date, got)
			}
			return
		}
		if got.Label != date+" UTC, "+state+", "+percent {
			t.Fatalf("%s label = %q", date, got.Label)
		}
		if got.When != at.UTC().Format(time.RFC3339) && got.When != time.Date(at.UTC().Year(), at.UTC().Month(), at.UTC().Day(), 0, 0, 0, 0, time.UTC).Format(time.RFC3339) {
			t.Fatalf("%s when = %q", date, got.When)
		}
	}

	assertDay(last, uptimeDayUp, "100.0%")
	assertDay(start, uptimeDayDegraded, "50.0%")
	assertDay(time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), uptimeDayDown, "33.3%")
	assertDay(time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), uptimeDayDegraded, "88.9%")
	// 18:30 EST on Dec 6 is 23:30 UTC that same UTC day. 20:30 EST is 01:30 UTC
	// on Dec 7, so it must not turn Dec 6 into a down day. On Dec 7 the three
	// down observations are the only judged ones; the unknown and blocked
	// bucket does not dilute them and does not erase them.
	assertDay(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), uptimeDayUp, "100.0%")
	assertDay(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), uptimeDayDown, "0.0%")

	upDays := 0
	for _, day := range days {
		if day.Date == "2025-12-10" {
			t.Fatalf("out-of-retention day was given a cell: %+v", day)
		}
		if day.State == uptimeDayUp {
			upDays++
		}
	}
	if upDays != 2 {
		t.Fatalf("up cells = %d, want the two in-window healthy days and not the ancient rollup", upDays)
	}
}

func TestDailyRetentionBoundary(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	start := dailyRollupRetentionStart(now)
	want := time.Date(2025, 12, 11, 0, 0, 0, 0, time.UTC)
	if !start.Equal(want) {
		t.Fatalf("retention start = %s, want %s", start.Format(time.RFC3339), want.Format(time.RFC3339))
	}
	// The day prune keeps can be up. The day before it cannot, even at 100%.
	if got := classifyUptimeDay(10, 0, 0, true); got.State != uptimeDayUp {
		t.Fatalf("retained day = %+v, want up", got)
	}
	if got := classifyUptimeDay(10, 0, 0, false); got.State != uptimeDayNoData || got.Percent != "" {
		t.Fatalf("dropped day = %+v, want no data and no percentage", got)
	}
}
