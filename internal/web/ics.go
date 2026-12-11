package web

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Greg-2600/netweather/internal/store"
)

const (
	// maintenanceFeedLimit is the most VEVENTs one calendar carries. A reader
	// refreshes the whole document, so a larger page is not a cursor.
	maintenanceFeedLimit = 100
	// maintenanceFeedReadLimit is how many rows the incidents-page list is
	// asked for when the reader cannot prefilter. The store caps that list at
	// 200; the calendar query is the path that sees every qualifying window.
	maintenanceFeedReadLimit = 200
	// maintenanceFeedCompletedFor is how long a completed window stays on the
	// calendar. Keep it in step with store.MaintenanceCalendar.
	maintenanceFeedCompletedFor = 30 * 24 * time.Hour

	// icsFoldOctets is the RFC 5545 content-line limit, excluding the CRLF.
	icsFoldOctets = 75
	icsProdID     = "-//netweather//maintenance//EN"
)

// handleMaintenanceFeed serves operator-declared maintenance windows as an
// RFC 5545 calendar. It is read only and mounted behind the same session gate
// as the incidents list and the Atom feed.
func (s *server) handleMaintenanceFeed(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	payload, err := s.buildMaintenanceFeed(r)
	if err != nil {
		if errors.Is(err, errMaintenanceNotConfigured) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		s.deps.Logger.Error("maintenance feed failed",
			"event", "maintenance_feed_failed", "component", "http", "error", err)
		http.Error(w, "maintenance windows unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Security-Policy", incidentPageCSP)
	// TEXT values are escaped by escapeICSText before this write.
	_, _ = w.Write(payload) //nolint:gosec // G705: escapeICSText escapes calendar text; this is not an HTML document.
}

// buildMaintenanceFeed reads declared windows and renders the ones a calendar
// subscriber should still see. The selection is applied again after the read
// so a reader that returns a superset cannot widen the feed.
func (s *server) buildMaintenanceFeed(r *http.Request) ([]byte, error) {
	now := s.now().UTC()
	rows, err := s.maintenanceFeedWindows(r.Context(), now)
	if err != nil {
		return nil, err
	}
	return renderMaintenanceICS(rows, now), nil
}

func (s *server) maintenanceFeedWindows(ctx context.Context, now time.Time) ([]store.MaintenanceWindow, error) {
	if s.deps.Maintenance == nil {
		return nil, errMaintenanceNotConfigured
	}
	var (
		rows []store.MaintenanceWindow
		err  error
	)
	if cal, ok := s.deps.Maintenance.(maintenanceCalendarReader); ok {
		rows, err = cal.MaintenanceCalendar(ctx, now, maintenanceFeedLimit)
	} else {
		rows, err = s.deps.Maintenance.MaintenanceWindows(ctx, maintenanceFeedReadLimit)
	}
	if err != nil {
		return nil, err
	}
	return selectMaintenanceFeed(rows, now, maintenanceFeedLimit), nil
}

// selectMaintenanceFeed keeps upcoming and active windows, plus windows
// completed in the last 30 days, newest start first. The end instant is
// exclusive, matching maintenanceActive. Times are compared at Unix-second
// resolution because that is what the table stores.
func selectMaintenanceFeed(rows []store.MaintenanceWindow, now time.Time, limit int) []store.MaintenanceWindow {
	if limit <= 0 || limit > maintenanceFeedLimit {
		limit = maintenanceFeedLimit
	}
	now = now.UTC()
	cutoff := now.Add(-maintenanceFeedCompletedFor).Unix()
	nowSec := now.Unix()
	out := make([]store.MaintenanceWindow, 0, len(rows))
	for _, w := range rows {
		if !maintenanceOnFeed(w, nowSec, cutoff) {
			continue
		}
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartsAt.Equal(out[j].StartsAt) {
			return out[i].StartsAt.After(out[j].StartsAt)
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func maintenanceOnFeed(w store.MaintenanceWindow, nowSec, completedCutoff int64) bool {
	if w.CompletedAt.IsZero() {
		return w.EndsAt.UTC().Unix() > nowSec
	}
	return w.CompletedAt.UTC().Unix() >= completedCutoff
}

func renderMaintenanceICS(windows []store.MaintenanceWindow, now time.Time) []byte {
	stamp := formatICSTime(now)
	lines := []string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:" + icsProdID,
		"CALSCALE:GREGORIAN",
		"METHOD:PUBLISH",
	}
	for _, w := range windows {
		lines = append(lines, maintenanceEventLines(w, stamp)...)
	}
	lines = append(lines, "END:VCALENDAR")

	var b strings.Builder
	for _, line := range lines {
		b.WriteString(foldICS(line))
		b.WriteString("\r\n")
	}
	return []byte(b.String())
}

func maintenanceEventLines(w store.MaintenanceWindow, stamp string) []string {
	return []string{
		"BEGIN:VEVENT",
		"UID:" + escapeICSText(maintenanceUID(w.ID)),
		"DTSTAMP:" + stamp,
		"DTSTART:" + formatICSTime(w.StartsAt),
		"DTEND:" + formatICSTime(w.EndsAt),
		"SUMMARY:" + escapeICSText(maintenanceSummary(w)),
		"DESCRIPTION:" + escapeICSText(maintenanceDescription(w)),
		"STATUS:" + maintenanceICSStatus(w),
		"END:VEVENT",
	}
}

// maintenanceUID is stable for the life of the row. 2026 names the tag
// namespace, not the window's date, so completing the window does not mint a
// new event. The comma is escaped later with the other TEXT values.
func maintenanceUID(id int64) string {
	return "tag:netweather,2026:maintenance:" + strconv.FormatInt(id, 10)
}

func maintenanceSummary(w store.MaintenanceWindow) string {
	reason := strings.TrimSpace(w.Reason)
	if reason == "" {
		return "Maintenance"
	}
	return reason
}

func maintenanceDescription(w store.MaintenanceWindow) string {
	components := w.Components
	if strings.TrimSpace(components) == "" {
		components = "none recorded"
	}
	return "Affected: " + components
}

// maintenanceICSStatus is the RFC 5545 STATUS value.
//
// A planned or active window is a definite declaration, so it is CONFIRMED.
// A completed window is not cancelled and was not tentative. RFC 5545
// §3.8.1.11 defines COMPLETED for VTODO and limits a VEVENT to TENTATIVE,
// CONFIRMED, and CANCELLED. CANCELLED would mean the work was called off, so
// this feed uses COMPLETED on the VEVENT: that is the status value that means
// the declared work is finished.
func maintenanceICSStatus(w store.MaintenanceWindow) string {
	if !w.CompletedAt.IsZero() {
		return "COMPLETED"
	}
	return "CONFIRMED"
}

func formatICSTime(t time.Time) string {
	return t.UTC().Format("20060102T150405Z")
}

// escapeICSText applies RFC 5545 TEXT escaping. Comma, semicolon, and
// backslash are escaped; a newline becomes \n; a carriage return is dropped
// so a CRLF in the source does not become a content line break. Other
// controls are dropped because TEXT has no escape for them.
func escapeICSText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case ';':
			b.WriteString(`\;`)
		case ',':
			b.WriteString(`\,`)
		case '\r':
			continue
		case '\n':
			b.WriteString(`\n`)
		default:
			if r < 0x20 || r == 0x7f {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

// foldICS splits a content line at 75 octets. A continuation begins with a
// single space, which counts toward that limit, and a fold never splits a
// UTF-8 sequence. The caller writes the trailing CRLF.
func foldICS(line string) string {
	b := []byte(line)
	if len(b) <= icsFoldOctets {
		return line
	}
	var out strings.Builder
	out.Grow(len(b) + len(b)/icsFoldOctets*3)
	width := icsFoldOctets
	for len(b) > 0 {
		n := width
		if n > len(b) {
			n = len(b)
		}
		n = trimICSFold(b, n)
		if n == 0 {
			_, n = utf8.DecodeRune(b)
		}
		if out.Len() > 0 {
			out.WriteString("\r\n ")
		}
		out.Write(b[:n])
		b = b[n:]
		// The leading space on a continuation consumes one of the 75 octets.
		width = icsFoldOctets - 1
	}
	return out.String()
}

// trimICSFold shortens n until b[:n] is valid UTF-8. A Go string is valid, so
// this only pulls back a rune that straddled the fold.
func trimICSFold(b []byte, n int) int {
	for n > 0 && !utf8.Valid(b[:n]) {
		n--
	}
	return n
}
