package web

import (
	"time"

	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/uptime"
)

// The daily strip is computed by internal/uptime so the target page, its CSV
// export, and the API's history endpoint all describe the same 30 UTC days.
const (
	uptimeDayCount       = uptime.DayCount
	dailyRollupRetention = uptime.DailyRetention
	dayMillis            = uptime.DayMillis
)

const (
	uptimeDayUp       = uptime.DayUp
	uptimeDayDegraded = uptime.DayDegraded
	uptimeDayDown     = uptime.DayDown
	uptimeDayNoData   = uptime.DayNoData
)

const (
	// uptimeNotConfiguredNote and uptimeUnavailableNote are the sentences the
	// target page shows when the strip cannot be drawn. The CSV of that strip
	// uses the same sentences, so a download and the page do not disagree.
	uptimeNotConfiguredNote = "Historical uptime is not configured on this instance."
	uptimeUnavailableNote   = "Historical uptime is temporarily unavailable."
)

// dailyUptimeWindow is the span buildTargetUptime passes to the daily series
// read and the span the CSV export reads. One value keeps the strip and the
// file on the same closed window.
func dailyUptimeWindow() time.Duration {
	return uptime.Window()
}

// targetPageNow is the clock for the target page strip and the CSV of that
// strip. Both call it so the window is chosen in one place.
func targetPageNow() time.Time {
	return time.Now().UTC()
}

// uptimeDayView is one UTC day on the target page strip. It is the shared
// type, so the page, the CSV, and the API cannot drift.
type uptimeDayView = uptime.DayView

// uptimeDayClass is the shared state and presentation class for one day. It
// is a local copy so page tests keep the lowercase label helper, while the
// rule itself still comes from internal/uptime.
type uptimeDayClass struct {
	State   string
	Class   string
	Percent string
}

func (c uptimeDayClass) label(date string) string {
	return uptime.DayClass(c).Label(date)
}

// classifyUptimeDay applies the shared judged rule for one day.
func classifyUptimeDay(up, degraded, down int, retained bool) uptimeDayClass {
	c := uptime.Classify(up, degraded, down, retained)
	return uptimeDayClass{State: c.State, Class: c.Class, Percent: c.Percent}
}

// uptimeDayBounds is the UTC-day range Series returns for the strip window.
func uptimeDayBounds(now time.Time) (start time.Time, n int) {
	return uptime.DayBounds(now)
}

// dailyRollupRetentionStart is the oldest UTC day store.Prune still keeps.
func dailyRollupRetentionStart(now time.Time) time.Time {
	return uptime.RetentionStart(now)
}

// uptimeDays builds one cell per UTC day in the 30-day series window.
func uptimeDays(now time.Time, points []store.Rollup) []uptimeDayView {
	return uptime.Days(now, points)
}
