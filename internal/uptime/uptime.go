// Package uptime turns daily rollup rows into the fixed 30-day window shown on
// a target page and exported by the API and CSV. One implementation keeps
// every surface on the same days, counts, and state words.
package uptime

import (
	"fmt"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

const (
	// DayCount is the strip length. It is the same span the target page and
	// the API use, so the cells and the 30-day percentage describe one window.
	DayCount = 30

	// DailyRetention is how long rollup_1d rows are kept (SCHEMA.md §11,
	// store.Prune). A day older than that cutoff is outside retention even if a
	// caller still has the bucket, and the strip must not draw it as up.
	DailyRetention = 365 * 24 * time.Hour

	// DayMillis is one UTC day in unix milliseconds.
	DayMillis = int64(86400000)
)

const (
	// DayUp, DayDegraded, DayDown, and DayNoData are the states a daily cell
	// can carry. DayNoData is the internal token; presentation layers render
	// it as "no data".
	DayUp       = "up"
	DayDegraded = "degraded"
	DayDown     = "down"
	DayNoData   = "nodata"
)

// Window is the span passed to the daily series read. It is the closed
// 30-day window, from now-30d up to but excluding now.
func Window() time.Duration {
	return time.Duration(DayCount) * 24 * time.Hour
}

// DayView is one UTC day in the strip. Label is the accessible name: the UTC
// date plus the judged percentage, or "no data". The same string is the title
// and the CSS tooltip, so hover, keyboard focus, and screen readers all get it
// without an inline script or an inline style.
type DayView struct {
	Date    string
	When    string
	State   string
	Class   string
	Percent string
	Label   string
	// Up, Degraded, Down, and Judged are the observations this cell classified.
	// Judged is their sum. Unknown, blocked, and missing observations are not
	// included, so a no-data day stays at zero.
	Up       int
	Degraded int
	Down     int
	Judged   int
}

// DayClass is the state and presentation class for one day's judged counts.
type DayClass struct {
	State   string
	Class   string
	Percent string
}

// Classify applies the same judged rule as the uptime window.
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
func Classify(up, degraded, down int, retained bool) DayClass {
	judged := int64(up) + int64(degraded) + int64(down)
	if !retained || judged <= 0 {
		return DayClass{State: DayNoData, Class: "uptime-day-nodata"}
	}
	healthy := int64(up) + int64(degraded)
	percent := fmt.Sprintf("%.1f%%", 100*float64(healthy)/float64(judged))
	switch {
	case down == 0:
		return DayClass{State: DayUp, Class: "uptime-day-up", Percent: percent}
	case healthy*2 < judged:
		return DayClass{State: DayDown, Class: "uptime-day-down", Percent: percent}
	default:
		return DayClass{State: DayDegraded, Class: "uptime-day-degraded", Percent: percent}
	}
}

// Label is the accessible text for a day cell.
func (c DayClass) Label(date string) string {
	if c.State == DayNoData || c.Percent == "" {
		return date + " UTC, no data"
	}
	return date + " UTC, " + c.State + ", " + c.Percent
}

// DayBounds is the UTC-day range Series returns for [now-30d, now) at 1d
// resolution. The bucket id is unix milliseconds divided by one day, which is
// what store.Series compares. The current UTC day is excluded because its
// bucket id is the exclusive end, matching the closed days the daily fold
// writes.
func DayBounds(now time.Time) (start time.Time, n int) {
	now = now.UTC()
	from := now.Add(-time.Duration(DayCount) * 24 * time.Hour)
	startID := from.UnixMilli() / DayMillis
	endID := now.UnixMilli() / DayMillis
	start = time.UnixMilli(startID * DayMillis).UTC()
	return start, int(endID - startID)
}

// RetentionStart is the oldest UTC day store.Prune still keeps. Rows with a
// bucket id below this midnight are deleted.
func RetentionStart(now time.Time) time.Time {
	cutoff := now.UTC().Add(-DailyRetention)
	id := cutoff.UnixMilli() / DayMillis
	return time.UnixMilli(id * DayMillis).UTC()
}

// DayID is the UTC day bucket id for a timestamp.
func DayID(t time.Time) int64 {
	return t.UTC().UnixMilli() / DayMillis
}

// Days builds one cell per UTC day in the 30-day series window. Points outside
// that window, or older than daily retention, are ignored. Several buckets on
// one UTC day are summed. The result is oldest first and always covers the
// whole window, including days the query did not return.
func Days(now time.Time, points []store.Rollup) []DayView {
	start, n := DayBounds(now)
	if n < 0 {
		n = 0
	}
	retainID := DayID(RetentionStart(now))
	startID := DayID(start)

	type counts struct {
		up, degraded, down int
	}
	byDay := make(map[int64]counts, len(points))
	for _, p := range points {
		id := DayID(p.Bucket)
		if id < startID || id >= startID+int64(n) || id < retainID {
			continue
		}
		c := byDay[id]
		c.up += p.Up
		c.degraded += p.Degraded
		c.down += p.Down
		byDay[id] = c
	}

	out := make([]DayView, 0, n)
	for i := 0; i < n; i++ {
		id := startID + int64(i)
		day := time.UnixMilli(id * DayMillis).UTC()
		c := byDay[id]
		class := Classify(c.up, c.degraded, c.down, id >= retainID)
		date := day.Format("2006-01-02")
		out = append(out, DayView{
			Date:     date,
			When:     day.Format(time.RFC3339),
			State:    class.State,
			Class:    class.Class,
			Percent:  class.Percent,
			Label:    class.Label(date),
			Up:       c.up,
			Degraded: c.degraded,
			Down:     c.down,
			Judged:   c.up + c.degraded + c.down,
		})
	}
	return out
}
