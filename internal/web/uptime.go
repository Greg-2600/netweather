package web

import (
	"fmt"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

const (
	// uptimeDayCount is the strip length. It is the same span buildTargetUptime
	// already passes to the daily series read, so the cells and the 30-day
	// percentage describe one window.
	uptimeDayCount = 30

	// dailyRollupRetention is how long rollup_1d rows are kept (SCHEMA.md §11,
	// store.Prune). A day older than that cutoff is outside retention even if a
	// caller still has the bucket, and the strip must not draw it as up.
	dailyRollupRetention = 365 * 24 * time.Hour

	dayMillis = int64(86400000)
)

const (
	uptimeDayUp       = "up"
	uptimeDayDegraded = "degraded"
	uptimeDayDown     = "down"
	uptimeDayNoData   = "nodata"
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
	return time.Duration(uptimeDayCount) * 24 * time.Hour
}

// targetPageNow is the clock for the target page strip and the CSV of that
// strip. Both call it so the window is chosen in one place.
func targetPageNow() time.Time {
	return time.Now().UTC()
}

// uptimeDayView is one UTC day on the target page strip. Label is the
// accessible name: the UTC date plus the judged percentage, or "no data".
// The same string is the title and the CSS tooltip, so hover, keyboard focus,
// and screen readers all get it without an inline script or an inline style.
type uptimeDayView struct {
	Date    string
	When    string
	State   string
	Class   string
	Percent string
	Label   string
	// Up, Degraded, Down, and Judged are the observations this cell classified.
	// Judged is their sum. Unknown, blocked, and missing observations are not
	// included, so a no-data day stays at zero. The CSV writes these counts
	// next to the same state the cell shows.
	Up       int
	Degraded int
	Down     int
	Judged   int
}

type uptimeDayClass struct {
	State   string
	Class   string
	Percent string
}

// classifyUptimeDay applies the same judged rule as uptimeWindow.
//
// Up and degraded observations are the healthy side. Down observations are the
// outage side. Unknown, blocked, and missing observations are not passed in,
// so they cannot move the percentage. A day is up only when every judged
// observation was on the healthy side. It is degraded when some were down but
// at least half were healthy. It is down when fewer than half were healthy:
// that is the "mostly down" threshold, and exactly half stays degraded because
// a tie is not a majority outage. The half comparison is integer so the
// boundary does not depend on float rounding. A day outside retention, or with
// no judged observations, is no data and never up.
func classifyUptimeDay(up, degraded, down int, retained bool) uptimeDayClass {
	judged := int64(up) + int64(degraded) + int64(down)
	if !retained || judged <= 0 {
		return uptimeDayClass{State: uptimeDayNoData, Class: "uptime-day-nodata"}
	}
	healthy := int64(up) + int64(degraded)
	percent := fmt.Sprintf("%.1f%%", 100*float64(healthy)/float64(judged))
	switch {
	case down == 0:
		return uptimeDayClass{State: uptimeDayUp, Class: "uptime-day-up", Percent: percent}
	case healthy*2 < judged:
		return uptimeDayClass{State: uptimeDayDown, Class: "uptime-day-down", Percent: percent}
	default:
		return uptimeDayClass{State: uptimeDayDegraded, Class: "uptime-day-degraded", Percent: percent}
	}
}

func (c uptimeDayClass) label(date string) string {
	if c.State == uptimeDayNoData || c.Percent == "" {
		return date + " UTC, no data"
	}
	return date + " UTC, " + c.State + ", " + c.Percent
}

// uptimeDayBounds is the UTC-day range Series returns for [now-30d, now) at
// 1d resolution. The bucket id is unix milliseconds divided by one day, which
// is what store.Series compares. The current UTC day is excluded because its
// bucket id is the exclusive end, matching the closed days the daily fold writes.
func uptimeDayBounds(now time.Time) (start time.Time, n int) {
	now = now.UTC()
	from := now.Add(-time.Duration(uptimeDayCount) * 24 * time.Hour)
	startID := from.UnixMilli() / dayMillis
	endID := now.UnixMilli() / dayMillis
	start = time.UnixMilli(startID * dayMillis).UTC()
	return start, int(endID - startID)
}

// dailyRollupRetentionStart is the oldest UTC day store.Prune still keeps.
// Rows with a bucket id below this midnight are deleted.
func dailyRollupRetentionStart(now time.Time) time.Time {
	cutoff := now.UTC().Add(-dailyRollupRetention)
	id := cutoff.UnixMilli() / dayMillis
	return time.UnixMilli(id * dayMillis).UTC()
}

func utcDayID(t time.Time) int64 {
	return t.UTC().UnixMilli() / dayMillis
}

// uptimeDays builds one cell per UTC day in the 30-day series window.
// Points outside that window, or older than daily retention, are ignored.
// Several buckets on one UTC day are summed. The result is oldest first and
// always covers the whole window, including days the query did not return.
func uptimeDays(now time.Time, points []store.Rollup) []uptimeDayView {
	start, n := uptimeDayBounds(now)
	if n < 0 {
		n = 0
	}
	retainID := utcDayID(dailyRollupRetentionStart(now))
	startID := utcDayID(start)

	type counts struct {
		up, degraded, down int
	}
	byDay := make(map[int64]counts, len(points))
	for _, p := range points {
		id := utcDayID(p.Bucket)
		if id < startID || id >= startID+int64(n) || id < retainID {
			continue
		}
		c := byDay[id]
		c.up += p.Up
		c.degraded += p.Degraded
		c.down += p.Down
		byDay[id] = c
	}

	out := make([]uptimeDayView, 0, n)
	for i := 0; i < n; i++ {
		id := startID + int64(i)
		day := time.UnixMilli(id * dayMillis).UTC()
		c := byDay[id]
		class := classifyUptimeDay(c.up, c.degraded, c.down, id >= retainID)
		date := day.Format("2006-01-02")
		out = append(out, uptimeDayView{
			Date:     date,
			When:     day.Format(time.RFC3339),
			State:    class.State,
			Class:    class.Class,
			Percent:  class.Percent,
			Label:    class.label(date),
			Up:       c.up,
			Degraded: c.degraded,
			Down:     c.down,
			Judged:   c.up + c.degraded + c.down,
		})
	}
	return out
}
