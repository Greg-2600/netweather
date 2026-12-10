package web

import (
	"fmt"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

// ageView is a ticking "how long ago" for the browser. The server renders the
// text once, so the page is correct without a script, and also gives the age in
// milliseconds as of render time. The script (static/age.js) adds the time the
// page has been open on the client's own clock, so a client whose clock is
// wrong never shows a wrong age and no per second request is made.
type ageView struct {
	// Show is true when the element belongs on the page at all.
	Show bool
	// Known is false when no timestamp is on record.
	Known bool
	Ago   string // "3h 12m", the text inside the time element
	AgeMS int64  // age at render time, in milliseconds
	ISO   string // RFC 3339 UTC, for the datetime attribute
	Title string // absolute time, for the hover title
}

// formatAge prints a duration at minute resolution: "under 1m", "42m",
// "3h 12m", "2d 4h". static/age.js uses the same rules.
func formatAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	minutes := int64(d / time.Minute)
	switch {
	case minutes < 1:
		return "under 1m"
	case minutes < 60:
		return fmt.Sprintf("%dm", minutes)
	case minutes < 24*60:
		return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
	default:
		return fmt.Sprintf("%dd %dh", minutes/(24*60), (minutes%(24*60))/60)
	}
}

func newAge(at, now time.Time) ageView {
	if at.IsZero() {
		return ageView{Show: true}
	}
	d := now.Sub(at)
	if d < 0 {
		d = 0
	}
	return ageView{
		Show: true, Known: true,
		Ago:   formatAge(d),
		AgeMS: d.Milliseconds(),
		ISO:   at.UTC().Format(time.RFC3339),
		Title: at.UTC().Format("2006-01-02 15:04:05 MST"),
	}
}

// lastUpAge is the "last seen up" timer for a target. It is shown only for a
// target whose confirmed state is down; every other state returns the zero
// value, which renders nothing.
func lastUpAge(t board.Target, now time.Time) ageView {
	if t.State != board.StateDown {
		return ageView{}
	}
	return newAge(t.LastUp, now)
}

// longestDown is the longest confirmed down duration among the indexed down
// members, from the time each went down. It returns the zero value when none is
// down. The caller passes indexes into targets rather than copying every
// target into a group slice.
func longestDown(targets []board.Target, members []int, now time.Time) ageView {
	var oldest time.Time
	for _, i := range members {
		t := targets[i]
		if t.State != board.StateDown || t.Since.IsZero() {
			continue
		}
		if oldest.IsZero() || t.Since.Before(oldest) {
			oldest = t.Since
		}
	}
	if oldest.IsZero() {
		return ageView{}
	}
	return newAge(oldest, now)
}
