package web

import (
	"bytes"
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

// targetMaintenanceCSVSuffix is the per-target maintenance export under the
// target page route. It is a constant rather than a second mux registration so
// the request keeps the session gate already wrapped around /targets/.
const targetMaintenanceCSVSuffix = "/maintenance.csv"

// The target page and its maintenance export share one bounded read and the
// same failure wording, so the table and the download cannot disagree.
const (
	targetMaintenanceLimit             = 50
	targetMaintenanceNotConfiguredNote = "Maintenance windows are not configured on this instance."
	targetMaintenanceUnavailableNote   = "Maintenance windows are temporarily unavailable."
)

// handleTargetMaintenanceCSV writes the same active declared windows that match
// the target page, in page order, using the maintenance window CSV columns.
// It answers 404 for an unknown target and 503 when the maintenance reader is
// missing or the read fails, without writing a CSV.
func (s *server) handleTargetMaintenanceCSV(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id == "" || strings.Contains(id, "/") {
		http.Error(w, "no such target", http.StatusNotFound)
		return
	}

	t, found, err := s.lookupTarget(r.Context(), id)
	if err != nil {
		s.deps.Logger.Error("target lookup failed",
			"event", "target_lookup_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, "The target could not be read. The server log has the details for this request.",
			http.StatusServiceUnavailable)
		return
	}
	if !found {
		http.Error(w, "no such target", http.StatusNotFound)
		return
	}
	if s.deps.Maintenance == nil {
		http.Error(w, targetMaintenanceNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	now := s.now().UTC()
	windows, err := s.deps.Maintenance.MaintenanceWindows(r.Context(), targetMaintenanceLimit)
	if err != nil {
		s.deps.Logger.Warn("target maintenance csv failed",
			"event", "target_maintenance_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetMaintenanceUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeMaintenanceCSV(&buf, targetMaintenanceWindows(windows, t, now), now); err != nil {
		s.deps.Logger.Error("target maintenance csv failed",
			"event", "target_maintenance_csv_failed", "component", "http",
			"target_id", t.ID, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, targetMaintenanceUnavailableNote, http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+targetMaintenanceCSVFilename(t.ID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// targetMaintenanceWindows selects the same windows the target page shows:
// active, not completed, and named by a component token, in reader order.
func targetMaintenanceWindows(windows []store.MaintenanceWindow, t board.Target, now time.Time) []store.MaintenanceWindow {
	var matched []store.MaintenanceWindow
	for _, w := range windows {
		if maintenanceActive(w, now) && maintenanceMatchesTarget(w.Components, t) {
			matched = append(matched, w)
		}
	}
	return matched
}

// targetMaintenanceCSVFilename keeps the download name inside a quoted
// Content-Disposition parameter, using the same character replacement as the
// other target exports.
func targetMaintenanceCSVFilename(id string) string {
	return targetCSVFilename(id, "maintenance.csv")
}
